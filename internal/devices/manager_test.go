package devices

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rangka-os/rangka-edge/internal/devices/sim"
)

// rig runs a manager whose devices are simulators on in-memory pipes.
type rig struct {
	m     *Manager
	scale *sim.Scale
	scan  *sim.Scanner
	mu    sync.Mutex
	reads []Read
	fails int // Open fails this many times first
}

func newRig(t *testing.T, cfg Config, proto string, fails ...int) *rig {
	t.Helper()
	r := &rig{scale: &sim.Scale{Protocol: proto, Every: 20 * time.Millisecond}, scan: &sim.Scanner{}}
	if len(fails) > 0 {
		r.fails = fails[0]
	}
	m, err := New(cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	stop := make(chan struct{})
	m.Open = func(a Address) (Conn, error) {
		r.mu.Lock()
		if r.fails > 0 {
			r.fails--
			r.mu.Unlock()
			return nil, errors.New("no such port")
		}
		r.mu.Unlock()
		dev, host := net.Pipe()
		if strings.Contains(a.Path, "scale") {
			go r.scale.Serve(host, stop)
		} else {
			r.scan.Attach(host)
			go func() { // drain anything written to the scanner
				b := make([]byte, 64)
				for {
					if _, err := host.Read(b); err != nil {
						return
					}
				}
			}()
		}
		return dev, nil
	}
	m.OnRead = func(rd Read) {
		r.mu.Lock()
		r.reads = append(r.reads, rd)
		r.mu.Unlock()
	}
	r.m = m
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { m.Run(ctx); close(done) }()
	t.Cleanup(func() { cancel(); close(stop); <-done })
	return r
}

func (r *rig) waitStatus(t *testing.T, name, status string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		for _, s := range r.m.Statuses() {
			if s.Name == name && s.Status == status {
				return
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("%s never %s: %+v", name, status, r.m.Statuses())
}

func scaleCfg(proto string) Config {
	return Config{Devices: map[string]Spec{"timbangan": {Driver: DriverScale, Address: "tcp://scale:1", Protocol: proto, PollMS: 50}}}
}

func TestScannerEvents(t *testing.T) {
	r := newRig(t, Config{Devices: map[string]Spec{"pemindai": {Driver: DriverScanner, Address: "tcp://scanner:1"}}}, "")
	r.waitStatus(t, "pemindai", "ok")
	_, start := r.m.Since(-1)
	if err := r.scan.Scan("8991234567890"); err != nil {
		t.Fatal(err)
	}
	ev, next := r.m.Wait(context.Background(), start, 3*time.Second)
	if len(ev) != 1 || ev[0].Kind != KindScan || ev[0].Scan.Code != "8991234567890" || ev[0].Device != "pemindai" || next != ev[0].Seq {
		t.Fatalf("events %+v next %d", ev, next)
	}
	// a screen that kept its seq across an agent restart (seqs start again) still gets the new scans
	if ev, _ := r.m.Since(next + 1000); len(ev) != 1 || ev[0].Scan.Code != "8991234567890" {
		t.Fatalf("stale seq: %+v", ev)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.reads) != 1 || r.reads[0].Connector != "barcode_scanner" || r.reads[0].Trigger != "scanner.scanned" || r.reads[0].Data["code"] != "8991234567890" {
		t.Fatalf("reads %+v", r.reads)
	}
}

func TestScaleReadWeightProtocols(t *testing.T) {
	for _, proto := range []string{"ascii", "mt-sics", "toledo", "nci"} {
		t.Run(proto, func(t *testing.T) {
			r := newRig(t, scaleCfg(proto), proto)
			r.waitStatus(t, "timbangan", "ok")
			r.scale.Set("1.234", true)
			w, err := r.m.ReadWeight(context.Background(), "timbangan", 3*time.Second)
			if err != nil || w.MG != 1234000 || !w.Stable || w.Unit != "kg" {
				t.Fatalf("%+v %v", w, err)
			}
		})
	}
}

func TestScaleReadWeightRefusals(t *testing.T) {
	r := newRig(t, scaleCfg("ascii"), "ascii")
	r.waitStatus(t, "timbangan", "ok")
	r.scale.Set("0.000", true)
	if _, err := r.m.ReadWeight(context.Background(), "timbangan", 300*time.Millisecond); !errors.Is(err, ErrNoWeight) {
		t.Fatalf("empty scale: %v", err)
	}
	r.scale.Set("0.870", false)
	if _, err := r.m.ReadWeight(context.Background(), "timbangan", 300*time.Millisecond); !errors.Is(err, ErrUnstable) {
		t.Fatalf("moving: %v", err)
	}
	// settles while the read waits
	go func() { time.Sleep(150 * time.Millisecond); r.scale.Set("0.870", true) }()
	if w, err := r.m.ReadWeight(context.Background(), "timbangan", 2*time.Second); err != nil || w.MG != 870000 {
		t.Fatalf("settled: %+v %v", w, err)
	}
	if _, err := r.m.ReadWeight(context.Background(), "nope", time.Second); !errors.Is(err, ErrUnknownDevice) {
		t.Fatalf("unknown: %v", err)
	}
}

// TestScaleEventsOncePerItem: one scale.weighed event per placed item, again after the scale went back to zero.
func TestScaleEventsOncePerItem(t *testing.T) {
	r := newRig(t, scaleCfg("ascii"), "ascii")
	r.waitStatus(t, "timbangan", "ok")
	_, seq := r.m.Since(-1)
	r.scale.Set("0.500", true)
	time.Sleep(200 * time.Millisecond)
	r.scale.Set("0.000", true)
	time.Sleep(100 * time.Millisecond)
	r.scale.Set("0.500", true)
	time.Sleep(200 * time.Millisecond)
	ev, _ := r.m.Since(seq)
	if len(ev) != 2 || ev[0].Weight.MG != 500000 || ev[1].Weight.MG != 500000 {
		t.Fatalf("events %+v", ev)
	}
}

// TestReconnect: a port that cannot be opened shows as error and is opened again after a second.
func TestReconnect(t *testing.T) {
	r := newRig(t, scaleCfg("ascii"), "ascii", 1)
	r.waitStatus(t, "timbangan", "error")
	if st := r.m.Statuses(); !strings.Contains(st[0].Error, "no such port") {
		t.Fatalf("%+v", st)
	}
	r.waitStatus(t, "timbangan", "ok")
	r.scale.Set("2.000", true)
	if w, err := r.m.ReadWeight(context.Background(), "timbangan", 2*time.Second); err != nil || w.MG != 2000000 {
		t.Fatalf("%+v %v", w, err)
	}
}

func TestDisabledByConnector(t *testing.T) {
	m, err := New(scaleCfg("ascii"), map[string]string{"timbangan": "connector weighing_scale is not installed"})
	if err != nil {
		t.Fatal(err)
	}
	st := m.Statuses()
	if len(st) != 1 || st[0].Status != "disabled" || !strings.Contains(st[0].Error, "weighing_scale") {
		t.Fatalf("%+v", st)
	}
}

func openGate(w http.ResponseWriter, r *http.Request, method string) bool {
	if r.Method != method {
		w.WriteHeader(405)
		return false
	}
	return true
}

func TestHTTPRead(t *testing.T) {
	r := newRig(t, scaleCfg("ascii"), "ascii")
	r.waitStatus(t, "timbangan", "ok")
	items := map[string]string{
		"APEL":  `{"item_name":"Apel Fuji","sales_uom":"Kg","stock_uom":"Kg","rate":45000}`,
		"CABAI": `{"item_name":"Cabai","sales_uom":"Ons","rate":9000}`,
		"TELUR": `{"item_name":"Telur","stock_uom":"Gram","rate":30}`,
		"SABUN": `{"item_name":"Sabun","stock_uom":"Pcs","rate":5000}`,
	}
	lookup := func(set, name string) (json.RawMessage, bool, error) {
		if set != "item" {
			return nil, false, nil
		}
		v, ok := items[name]
		return json.RawMessage(v), ok, nil
	}
	mux := http.NewServeMux()
	r.m.Register(mux, openGate, lookup)
	srv := httptest.NewServer(mux)
	defer srv.Close()
	post := func(path, body string) (int, map[string]any) {
		resp, err := http.Post(srv.URL+path, "application/json", bytes.NewBufferString(body))
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var out map[string]any
		json.NewDecoder(resp.Body).Decode(&out)
		return resp.StatusCode, out
	}
	r.scale.Set("1.2345", true)
	for item, want := range map[string]string{"APEL": "1.235", "CABAI": "12.35", "TELUR": "1235"} {
		code, out := post("/v1/devices/timbangan/read", `{"item":"`+item+`"}`)
		line, _ := out["line"].(map[string]any)
		if code != 200 || line == nil || line["qty"] != json.Number(want) && line["qty"] != mustFloat(want) || line["item"] != item {
			t.Fatalf("%s: %d %v", item, code, out)
		}
	}
	if code, out := post("/v1/devices/timbangan/read", `{"item":"SABUN"}`); code != 422 || !strings.Contains(out["error"].(map[string]any)["message"].(string), "Pcs") {
		t.Fatalf("pcs item: %d %v", code, out)
	}
	if code, _ := post("/v1/devices/timbangan/read", `{"item":"NOPE"}`); code != 404 {
		t.Fatalf("unknown item: %d", code)
	}
	if code, _ := post("/v1/devices/kasir/read", ``); code != 404 {
		t.Fatalf("unknown device: %d", code)
	}
	r.scale.Set("0.000", true)
	if code, out := post("/v1/devices/timbangan/read", ``); code != 409 || out["error"].(map[string]any)["code"] != "weight_zero" {
		t.Fatalf("empty: %d %v", code, out)
	}
	r.mu.Lock()
	n := len(r.reads)
	last := r.reads[n-1]
	r.mu.Unlock()
	if n != 3 || last.Trigger != "scale.weighed" || last.Data["item"] == nil || last.Data["mg"] != int64(1234500) {
		t.Fatalf("reads %d %+v", n, last)
	}
	resp, err := http.Get(srv.URL + "/v1/devices")
	if err != nil {
		t.Fatal(err)
	}
	var st struct{ Devices []Status }
	json.NewDecoder(resp.Body).Decode(&st)
	resp.Body.Close()
	if len(st.Devices) != 1 || st.Devices[0].Status != "ok" || st.Devices[0].Weight == nil {
		t.Fatalf("status %+v", st)
	}
	resp, _ = http.Get(srv.URL + "/v1/devices/events?after=x")
	resp.Body.Close()
	if resp.StatusCode != 400 {
		t.Fatalf("bad after: %d", resp.StatusCode)
	}
}

func mustFloat(s string) float64 {
	var f float64
	json.Unmarshal([]byte(s), &f)
	return f
}

func TestSpecs(t *testing.T) {
	for _, bad := range []struct{ name, flag string }{
		{"Bad Name", "Bad Name=scale:tcp://h:1"},
		{"x", "x=printer:tcp://h:1"},
		{"x", "x=scale:hid:/dev/hidraw0,protocol=ascii"},
		{"x", "x=scanner:serial:/dev/ttyUSB0,protocol=hid-pos"},
		{"x", "x=scale:serial:/dev/ttyUSB0?baud=1234"},
		{"x", "x=scale:usb:/dev/x"},
		{"x", "x=scale:tcp://nohost"},
		{"x", "x=scale:tcp://h:1,poll_ms=5"},
		{"x", "x=scale:tcp://h:1,color=red"},
	} {
		if _, _, err := ParseFlag(bad.flag); err == nil {
			t.Errorf("%q accepted", bad.flag)
		}
	}
	n, s, err := ParseFlag("timbangan=scale:serial:COM3?mode=9600-7E1,protocol=toledo,unit=kg,poll_ms=200")
	if err != nil || n != "timbangan" || s.Protocol != "toledo" || s.PollMS != 200 || s.Address != "serial:COM3?mode=9600-7E1" {
		t.Fatalf("%s %+v %v", n, s, err)
	}
	a, err := ParseAddress(`hid:\\?\hid#vid_0922&pid_8003#7&1&0000#{4d1e55b2-f16f-11cf-88cb-001111000030}`)
	if err != nil || a.Kind != "hid" || !strings.HasPrefix(a.Path, `\\?\hid#vid_0922&pid_8003#`) {
		t.Fatalf("windows hid path: %+v %v", a, err)
	}
	ns, _, _ := Spec{Driver: DriverScanner, Address: "hid:/dev/hidraw1"}.Normalize("p")
	if ns.Protocol != ProtoHIDPOS {
		t.Fatalf("hid scanner default %q", ns.Protocol)
	}
}
