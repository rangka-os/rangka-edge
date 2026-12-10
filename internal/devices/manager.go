// Package devices runs barcode scanners and weighing scales at the outlet (rangka-edge#10): it opens each device on
// its transport (serial, USB HID or a serial-to-network converter), decodes what it sends with the protocol of its
// make, keeps the last reading, hands reads to the cashier screen on this PC and records them as device.read events
// for the kernel (contract 0058 §4, 0006 §3).
package devices

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sort"
	"sync"
	"time"
)

// Event kinds a screen sees.
const (
	KindScan   = "scanner.scanned"
	KindWeight = "scale.weighed"
)

// Event is a read the screen on this PC can take.
type Event struct {
	Seq    int64     `json:"seq"`
	Device string    `json:"device"`
	Kind   string    `json:"kind"`
	At     time.Time `json:"at"`
	Scan   *Scan     `json:"scan,omitempty"`
	Weight *Weight   `json:"weight,omitempty"`
}

// Read is a device read to record as a device.read event (payload below); OnRead queues it.
type Read struct {
	Device    string         `json:"device"`
	Connector string         `json:"connector"`
	Trigger   string         `json:"trigger"`
	At        time.Time      `json:"-"`
	Data      map[string]any `json:"data"`
}

// Status of one device.
type Status struct {
	Name       string     `json:"name"`
	Driver     string     `json:"driver"`
	Protocol   string     `json:"protocol"`
	Address    string     `json:"address"`
	Status     string     `json:"status"` // ok | error | unknown (not opened yet) | disabled
	Error      string     `json:"error"`
	LastReadAt *time.Time `json:"last_read_at"`
	Weight     *Weight    `json:"weight,omitempty"` // scale: the last reading
}

// Errors of ReadWeight.
var (
	ErrUnknownDevice = errors.New("no such device")
	ErrNotScale      = errors.New("device is not a scale")
	ErrOffline       = errors.New("scale is not connected")
	ErrNoReading     = errors.New("scale sent no weight")
	ErrUnstable      = errors.New("weight did not settle")
	ErrNoWeight      = errors.New("nothing on the scale")
	ErrOverload      = errors.New("scale is over capacity")
	ErrScaleFault    = errors.New("scale reports an error")
)

const (
	ringSize   = 256
	idleFlush  = 100 * time.Millisecond
	noAnswer   = 3 * time.Second
	maxBackoff = 30 * time.Second
)

type device struct {
	name     string
	spec     Spec
	addr     Address
	status   string
	err      string
	lastAt   time.Time
	last     *Weight
	readings int64 // count of readings, so a read takes one that arrived after it was asked
	emitted  int64 // the stable weight last sent to the screen (mg), -1 none
}

// Manager runs the configured devices.
type Manager struct {
	// Open opens a device (Open by default); tests pass fakes.
	Open func(Address) (Conn, error)
	// OnRead records a read as a device.read event; nil drops it (an unregistered device).
	OnRead func(Read)
	Logf   func(string, ...any)
	Now    func() time.Time

	mu      sync.Mutex
	devs    map[string]*device
	order   []string
	ring    []Event
	seq     int64
	changed chan struct{} // closed and replaced on each event and reading
}

// New checks the config and prepares a manager; disabled maps a device name to the reason it must not run (its
// connector is not installed on the site).
func New(cfg Config, disabled map[string]string) (*Manager, error) {
	m := &Manager{devs: map[string]*device{}, changed: make(chan struct{})}
	for name, s := range cfg.Devices {
		ns, a, err := s.Normalize(name)
		if err != nil {
			return nil, err
		}
		d := &device{name: name, spec: ns, addr: a, status: "unknown", emitted: -1}
		if s.Disabled {
			d.status, d.err = "disabled", "disabled in devices.json"
		} else if why, ok := disabled[name]; ok {
			d.status, d.err = "disabled", why
		}
		m.devs[name] = d
		m.order = append(m.order, name)
	}
	sort.Strings(m.order)
	return m, nil
}

func (m *Manager) now() time.Time {
	if m.Now != nil {
		return m.Now()
	}
	return time.Now().UTC()
}

func (m *Manager) logf(f string, a ...any) {
	if m.Logf != nil {
		m.Logf(f, a...)
	}
}

// Len is the number of configured devices.
func (m *Manager) Len() int { return len(m.order) }

// Run opens every enabled device and keeps it open (reopening after an unplug or error with backoff) until ctx ends.
func (m *Manager) Run(ctx context.Context) {
	var wg sync.WaitGroup
	for _, n := range m.order {
		d := m.devs[n]
		if d.status == "disabled" {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			m.runDevice(ctx, d)
		}()
	}
	wg.Wait()
}

func (m *Manager) setStatus(d *device, status, msg string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if d.status != status || d.err != msg {
		if status == "error" {
			m.logf("device %s: %s", d.name, msg)
		}
	}
	d.status, d.err = status, msg
	if status != "ok" {
		d.last = nil
	}
	m.notifyLocked()
}

func (m *Manager) notifyLocked() {
	close(m.changed)
	m.changed = make(chan struct{})
}

func (m *Manager) runDevice(ctx context.Context, d *device) {
	open := m.Open
	if open == nil {
		open = Open
	}
	wait := time.Second
	for ctx.Err() == nil {
		conn, err := open(d.addr)
		if err != nil {
			m.setStatus(d, "error", "cannot open "+d.spec.Address+": "+err.Error())
		} else {
			m.setStatus(d, "ok", "")
			start := time.Now()
			err = m.serve(ctx, d, conn)
			conn.Close()
			if ctx.Err() != nil {
				return
			}
			m.setStatus(d, "error", err.Error())
			if time.Since(start) > 10*time.Second {
				wait = time.Second
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		wait = min(wait*2, maxBackoff)
	}
}

// serve reads one open device until it fails or ctx ends.
func (m *Manager) serve(ctx context.Context, d *device, conn Conn) error {
	var scan scanDecoder
	var scale scaleDecoder
	var err error
	if d.spec.Driver == DriverScanner {
		scan, err = newScanDecoder(d.spec.Protocol)
	} else {
		scale, err = newScaleDecoder(d.spec.Protocol, d.spec.Unit)
	}
	if err != nil {
		return err
	}
	chunks := make(chan []byte, 16)
	errc := make(chan error, 1)
	stop := make(chan struct{})
	defer close(stop)
	go func() {
		buf := make([]byte, 4096)
		quick := 0
		for {
			t0 := time.Now()
			n, err := conn.Read(buf)
			if n > 0 {
				quick = 0
				b := append([]byte(nil), buf[:n]...)
				select {
				case chunks <- b:
				case <-stop:
					return
				}
			}
			if err == nil {
				continue
			}
			// a serial read that waited without bytes answers EOF on some systems: idle, unless it keeps coming back
			// at once, which is how a hung-up (unplugged) port answers
			if errors.Is(err, io.EOF) && d.addr.Kind != "tcp" {
				if time.Since(t0) < 5*time.Millisecond {
					quick++
					if quick > 50 {
						errc <- errors.New("device disconnected")
						return
					}
					time.Sleep(10 * time.Millisecond)
				} else {
					quick = 0
				}
				continue
			}
			if errors.Is(err, io.EOF) {
				err = errors.New("connection closed")
			}
			errc <- err
			return
		}
	}()
	var pollC <-chan time.Time
	if scale != nil && scale.poll() != nil {
		every := pollEvery
		if d.spec.PollMS > 0 {
			every = time.Duration(d.spec.PollMS) * time.Millisecond
		}
		t := time.NewTicker(every)
		defer t.Stop()
		pollC = t.C
		if _, err := conn.Write(scale.poll()); err != nil {
			return fmt.Errorf("write: %w", err)
		}
	}
	idle := time.NewTimer(time.Hour) // armed only after a scanner's bytes
	idle.Stop()
	defer idle.Stop()
	lastBytes := time.Now()
	answering := true
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case err := <-errc:
			return err
		case b := <-chunks:
			lastBytes = time.Now()
			if !answering {
				answering = true
				m.setStatus(d, "ok", "")
			}
			if scan != nil {
				for _, s := range scan.feed(b) {
					m.scanned(d, s)
				}
				idle.Reset(idleFlush)
			} else {
				for _, w := range scale.feed(b) {
					m.weighed(d, w)
				}
			}
		case <-idle.C:
			if scan == nil {
				continue
			}
			for _, s := range scan.idle() {
				m.scanned(d, s)
			}
		case <-pollC:
			if _, err := conn.Write(scale.poll()); err != nil {
				return fmt.Errorf("write: %w", err)
			}
			if answering && time.Since(lastBytes) > noAnswer {
				answering = false
				m.setStatus(d, "error", "no answer from the scale (check the protocol and baud rate)")
			}
		}
	}
}

func (m *Manager) addLocked(e Event) {
	m.seq++
	e.Seq = m.seq
	m.ring = append(m.ring, e)
	if len(m.ring) > ringSize {
		m.ring = append([]Event(nil), m.ring[len(m.ring)-ringSize:]...)
	}
	m.notifyLocked()
}

func (m *Manager) scanned(d *device, s Scan) {
	at := m.now()
	m.mu.Lock()
	d.lastAt = at
	sc := s
	m.addLocked(Event{Device: d.name, Kind: KindScan, At: at, Scan: &sc})
	m.mu.Unlock()
	data := map[string]any{"code": s.Code}
	if s.Symbology != "" {
		data["symbology"] = s.Symbology
	}
	m.record(Read{Device: d.name, Connector: Connectors[DriverScanner], Trigger: Triggers[DriverScanner], At: at, Data: data})
}

// weighed keeps the reading and tells the screen when a new stable, positive weight is on the scale (one event per
// placed item, not one per reading).
func (m *Manager) weighed(d *device, w Weight) {
	at := m.now()
	m.mu.Lock()
	defer m.mu.Unlock()
	wc := w
	d.last, d.lastAt = &wc, at
	d.readings++
	switch {
	case w.Stable && w.Status == StatusOK && w.MG > 0:
		if d.emitted != w.MG {
			d.emitted = w.MG
			m.addLocked(Event{Device: d.name, Kind: KindWeight, At: at, Weight: &wc})
			return
		}
	case w.Status == StatusOK && w.MG <= 0:
		d.emitted = -1 // back to zero: the same weight again is a new item
	}
	m.notifyLocked()
}

func (m *Manager) record(r Read) {
	if m.OnRead != nil {
		m.OnRead(r)
	}
}

// Since answers the events after seq and the newest seq; with seq < 0 only the newest seq (a screen that just
// opened starts there and does not replay old scans). A seq beyond the newest is one from before this agent
// restarted (seqs start again at 1): the screen gets every event since the restart.
func (m *Manager) Since(seq int64) ([]Event, int64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []Event{}
	if seq > m.seq {
		seq = 0
	}
	if seq >= 0 {
		for _, e := range m.ring {
			if e.Seq > seq {
				out = append(out, e)
			}
		}
	}
	return out, m.seq
}

// Wait is Since that waits up to d for an event after seq.
func (m *Manager) Wait(ctx context.Context, seq int64, d time.Duration) ([]Event, int64) {
	t := time.NewTimer(d)
	defer t.Stop()
	for {
		m.mu.Lock()
		ch := m.changed
		m.mu.Unlock()
		ev, next := m.Since(seq)
		if len(ev) > 0 || seq < 0 {
			return ev, next
		}
		select {
		case <-ctx.Done():
			return ev, next
		case <-t.C:
			return ev, next
		case <-ch:
		}
	}
}

// Statuses lists the devices.
func (m *Manager) Statuses() []Status {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []Status{}
	for _, n := range m.order {
		d := m.devs[n]
		s := Status{Name: n, Driver: d.spec.Driver, Protocol: d.spec.Protocol, Address: d.spec.Address, Status: d.status, Error: d.err}
		if !d.lastAt.IsZero() {
			t := d.lastAt
			s.LastReadAt = &t
		}
		if d.last != nil {
			w := *d.last
			s.Weight = &w
		}
		out = append(out, s)
	}
	return out
}

// Driver answers the driver of a device ("" when unknown).
func (m *Manager) Driver(name string) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	if d, ok := m.devs[name]; ok {
		return d.spec.Driver
	}
	return ""
}

// ReadWeight waits up to timeout for a stable, positive weight on scale name that arrived after the call (a reading
// from before could be the previous item's). A continuous scale sends several a second and a polled one is asked
// every poll_ms; a scale that sends only when its print key is pressed gives none here, and the screen takes its
// scale.weighed events instead.
func (m *Manager) ReadWeight(ctx context.Context, name string, timeout time.Duration) (Weight, error) {
	t := time.NewTimer(timeout)
	defer t.Stop()
	from := int64(-1)
	for {
		m.mu.Lock()
		d, ok := m.devs[name]
		if !ok {
			m.mu.Unlock()
			return Weight{}, ErrUnknownDevice
		}
		if d.spec.Driver != DriverScale {
			m.mu.Unlock()
			return Weight{}, ErrNotScale
		}
		if d.status != "ok" {
			m.mu.Unlock()
			return Weight{}, fmt.Errorf("%w: %s", ErrOffline, d.err)
		}
		if from < 0 {
			from = d.readings
		}
		var why error = ErrNoReading
		if w := d.last; w != nil && d.readings > from {
			switch {
			case w.Status == StatusOverload:
				why = ErrOverload
			case w.Status == StatusError:
				why = ErrScaleFault
			case w.Status == StatusUnderload:
				why = ErrNoWeight
			case !w.Stable:
				why = ErrUnstable
			case w.MG <= 0:
				why = ErrNoWeight
			default:
				got := *w
				m.mu.Unlock()
				return got, nil
			}
		}
		ch := m.changed
		m.mu.Unlock()
		select {
		case <-ctx.Done():
			return Weight{}, ctx.Err()
		case <-t.C:
			return Weight{}, why
		case <-ch:
		}
	}
}

// RecordWeight records a weight the screen took (into a sale line) as a device.read event; extra carries the line.
func (m *Manager) RecordWeight(name string, w Weight, extra map[string]any) {
	data := map[string]any{"mg": w.MG, "value": w.Value, "unit": w.Unit, "stable": w.Stable}
	for k, v := range extra {
		data[k] = v
	}
	m.record(Read{Device: name, Connector: Connectors[DriverScale], Trigger: Triggers[DriverScale], At: m.now(), Data: data})
}
