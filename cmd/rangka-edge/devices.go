package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/rangka-os/rangka-edge/internal/devices"
	"github.com/rangka-os/rangka-edge/internal/devices/sim"
	"github.com/rangka-os/rangka-edge/internal/edgesync"
	"github.com/rangka-os/rangka-edge/internal/queue"
	"github.com/rangka-os/rangka-edge/internal/refdata"
)

// loadDeviceConfig reads <dir>/devices.json (a missing file is no device) and adds the --device flags.
func loadDeviceConfig(dir string, flags []string) (devices.Config, error) {
	cfg := devices.Config{Devices: map[string]devices.Spec{}}
	b, err := os.ReadFile(filepath.Join(dir, "devices.json"))
	switch {
	case errors.Is(err, os.ErrNotExist):
	case err != nil:
		return cfg, err
	default:
		if err := json.Unmarshal(b, &cfg); err != nil {
			return cfg, fmt.Errorf("devices.json: %v", err)
		}
		if cfg.Devices == nil {
			cfg.Devices = map[string]devices.Spec{}
		}
	}
	for _, f := range flags {
		n, s, err := devices.ParseFlag(f)
		if err != nil {
			return cfg, err
		}
		cfg.Devices[n] = s
	}
	for n, s := range cfg.Devices {
		if _, _, err := s.Normalize(n); err != nil {
			return cfg, err
		}
	}
	return cfg, nil
}

// connectorGate answers the devices that must not run because the kernel's config lists the site's device connectors
// (0006 §4 "connectors") and their driver's connector is not among them. A config without the list (a kernel before
// device connectors, or no pull yet) runs every configured device.
func connectorGate(ref *refdata.Store, cfg devices.Config) map[string]string {
	out := map[string]string{}
	if ref == nil {
		return out
	}
	raw, err := ref.Config()
	if err != nil || raw == nil {
		return out
	}
	var c struct {
		Connectors *[]struct {
			Name string `json:"name"`
		} `json:"connectors"`
	}
	if json.Unmarshal(raw, &c) != nil || c.Connectors == nil {
		return out
	}
	installed := map[string]bool{}
	for _, k := range *c.Connectors {
		installed[k.Name] = true
	}
	for n, s := range cfg.Devices {
		if k := devices.Connectors[s.Driver]; !installed[k] {
			out[n] = "connector " + k + " is not installed on the site"
		}
	}
	return out
}

// queueReads records device reads as device.read events on a registered device.
func queueReads(q *queue.Queue, deviceID string, logf func(string, ...any)) func(devices.Read) {
	return func(r devices.Read) {
		b, _ := json.Marshal(r)
		key := fmt.Sprintf("%s:device:%s:%d", deviceID, r.Device, r.At.UnixNano())
		if _, _, err := q.Enqueue(queue.NewItem{Key: key, Kind: edgesync.KindDeviceRead, OccurredAt: r.At, Payload: b}); err != nil {
			logf("device read not queued: %v", err)
		}
	}
}

// refLookup finds a row of a reference data set by name.
func refLookup(ref *refdata.Store) devices.Lookup {
	return func(set, name string) (json.RawMessage, bool, error) {
		s, ok, err := ref.Set(set)
		if err != nil || !ok {
			return nil, false, err
		}
		for _, r := range s.Items {
			if r.Name == name {
				return r.Row, true, nil
			}
		}
		return nil, false, nil
	}
}

// devicesCmd is `rangka-edge devices [list|ports|watch|read <name>]`.
func (c *cli) devicesCmd() func([]string) int {
	var flags listFlag
	c.fs.Var(&flags, "device", "name=scanner|scale:<address>[,protocol=..] (repeat)")
	timeout := c.fs.Duration("timeout", 5*time.Second, "read: how long to wait for a settled weight or a scan")
	return func(args []string) int {
		sub := "list"
		if len(args) > 0 {
			// flags may follow the subcommand and its name (devices read timbangan --timeout 10s)
			var err error
			sub = args[0]
			if args, err = parseInterleaved(c.fs, args[1:]); err != nil {
				return 2
			}
		}
		if sub == "ports" {
			for _, p := range candidatePorts() {
				fmt.Fprintln(c.stdout, p)
			}
			return 0
		}
		dir, err := dataDir(*c.dirFlag)
		if err != nil {
			return c.fail("%v", err)
		}
		cfg, err := loadDeviceConfig(dir, flags)
		if err != nil {
			return c.usage("%v", err)
		}
		switch sub {
		case "list":
			names := make([]string, 0, len(cfg.Devices))
			for n := range cfg.Devices {
				names = append(names, n)
			}
			sort.Strings(names)
			if len(names) == 0 {
				fmt.Fprintf(c.stdout, "no device: add one to %s or pass --device\n", filepath.Join(dir, "devices.json"))
			}
			for _, n := range names {
				s, _, _ := cfg.Devices[n].Normalize(n)
				off := ""
				if s.Disabled {
					off = " (disabled)"
				}
				fmt.Fprintf(c.stdout, "%s\t%s\t%s\t%s%s\n", n, s.Driver, s.Protocol, s.Address, off)
			}
			return 0
		case "watch", "read":
		default:
			return c.usage("unknown subcommand %q (list, ports, watch, read <name>)", sub)
		}
		if sub == "read" {
			if len(args) != 1 {
				return c.usage("read takes one device name")
			}
			s, ok := cfg.Devices[args[0]]
			if !ok {
				return c.fail("no device %q", args[0])
			}
			s.Disabled = false
			cfg = devices.Config{Devices: map[string]devices.Spec{args[0]: s}}
		}
		m, err := devices.New(cfg, nil)
		if err != nil {
			return c.usage("%v", err)
		}
		if m.Len() == 0 {
			return c.usage("no device: add one to %s or pass --device", filepath.Join(dir, "devices.json"))
		}
		m.Logf = func(f string, a ...any) { fmt.Fprintf(c.stderr, f+"\n", a...) }
		ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
		defer stop()
		go m.Run(ctx)
		if sub == "read" {
			return c.readOnce(ctx, m, args[0], *timeout)
		}
		_, seq := m.Since(-1)
		for ctx.Err() == nil {
			var ev []devices.Event
			ev, seq = m.Wait(ctx, seq, time.Second)
			for _, e := range ev {
				b, _ := json.Marshal(e)
				fmt.Fprintln(c.stdout, string(b))
			}
		}
		return 0
	}
}

// parseInterleaved parses flags that come between and after positional arguments and answers the positionals.
func parseInterleaved(fs *flag.FlagSet, args []string) ([]string, error) {
	var pos []string
	for {
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		args = fs.Args()
		if len(args) == 0 {
			return pos, nil
		}
		pos, args = append(pos, args[0]), args[1:]
	}
}

// readOnce prints one settled weight of a scale, or the next code of a scanner.
func (c *cli) readOnce(ctx context.Context, m *devices.Manager, name string, timeout time.Duration) int {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if m.Driver(name) == devices.DriverScale {
		// give the port a moment to open
		for ctx.Err() == nil {
			st := m.Statuses()[0]
			if st.Status == "ok" {
				break
			}
			time.Sleep(50 * time.Millisecond)
		}
		w, err := m.ReadWeight(ctx, name, timeout)
		if err != nil {
			if st := m.Statuses()[0]; st.Error != "" {
				return c.fail("%v (%s)", err, st.Error)
			}
			return c.fail("%v", err)
		}
		b, _ := json.Marshal(w)
		fmt.Fprintln(c.stdout, string(b))
		return 0
	}
	_, seq := m.Since(-1)
	fmt.Fprintln(c.stderr, "scan a code...")
	ev, _ := m.Wait(ctx, seq, timeout)
	if len(ev) == 0 {
		if st := m.Statuses()[0]; st.Error != "" {
			return c.fail("no scan (%s)", st.Error)
		}
		return c.fail("no scan within %s", timeout)
	}
	b, _ := json.Marshal(ev[0].Scan)
	fmt.Fprintln(c.stdout, string(b))
	return 0
}

// candidatePorts lists device files a scanner or scale may be on.
func candidatePorts() []string {
	var out []string
	for _, g := range portGlobs {
		m, _ := filepath.Glob(g)
		for _, p := range m {
			if strings.Contains(p, "hidraw") {
				out = append(out, "hid:"+p)
			} else {
				out = append(out, "serial:"+p)
			}
		}
	}
	return append(out, windowsPorts()...)
}

// deviceSim is `rangka-edge device-sim`: a scale or serial scanner on TCP for manual tests. Lines on stdin set the
// scale's weight ("1.234" settled, "~1.234" still moving) or are scanned as codes.
func (c *cli) deviceSim() func([]string) int {
	listen := c.fs.String("listen", "127.0.0.1:9200", "listen address")
	driver := c.fs.String("driver", "scale", "scale or scanner")
	proto := c.fs.String("protocol", "ascii", "scale protocol: ascii, mt-sics, toledo, nci")
	return func([]string) int {
		if *driver != "scale" && *driver != "scanner" {
			return c.usage("--driver: scale or scanner")
		}
		ln, err := net.Listen("tcp", *listen)
		if err != nil {
			return c.fail("%v", err)
		}
		defer ln.Close()
		scale := &sim.Scale{Protocol: *proto}
		scanner := &sim.Scanner{}
		go func() {
			for {
				conn, err := ln.Accept()
				if err != nil {
					return
				}
				go func() {
					defer conn.Close()
					if *driver == "scanner" {
						scanner.Attach(conn)
						b := make([]byte, 64)
						for {
							if _, err := conn.Read(b); err != nil {
								return
							}
						}
					}
					scale.Serve(conn, nil)
				}()
			}
		}()
		addr := "tcp://" + ln.Addr().String()
		if *driver == "scale" {
			fmt.Fprintf(c.stdout, "scale (%s) on %s: type a weight in kg (1.234 settled, ~1.234 moving)\n", *proto, addr)
		} else {
			fmt.Fprintf(c.stdout, "scanner on %s: type a code and Enter\n", addr)
		}
		sim.ReadLines(c.stdin, func(l string) {
			if l == "" {
				return
			}
			if *driver == "scanner" {
				if err := scanner.Scan(l); err != nil {
					fmt.Fprintln(c.stderr, "no connection yet")
				}
				return
			}
			scale.Set(strings.TrimPrefix(l, "~"), !strings.HasPrefix(l, "~"))
		})
		return 0
	}
}

// deviceStatuses is the heartbeat's devices list.
func deviceStatuses(m *devices.Manager) []edgesync.DeviceStatus {
	out := []edgesync.DeviceStatus{}
	for _, s := range m.Statuses() {
		out = append(out, edgesync.DeviceStatus{Name: s.Name, Driver: s.Driver, Status: s.Status, Error: s.Error, LastReadAt: s.LastReadAt})
	}
	return out
}
