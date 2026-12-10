package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rangka-os/rangka-edge/internal/devices/sim"
	"github.com/rangka-os/rangka-edge/internal/edgesync"
	"github.com/rangka-os/rangka-edge/internal/edgesync/kernelstub"
	"github.com/rangka-os/rangka-edge/internal/refdata"
)

// simListen serves a simulated device on a TCP port, the way a serial-to-network converter would.
func simListen(t *testing.T, serve func(net.Conn)) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go serve(c)
		}
	}()
	return "tcp://" + ln.Addr().String()
}

// TestWeighedItemEntersCart is the acceptance test of rangka-edge#10 on simulators: a registered Edge serves a
// scanner and a scale (no printer); the cashier screen scans a weighed item's barcode, finds it in the pulled
// reference data, takes the scale's settled weight as the line's qty and prices the line; the weight read and the
// scan reach the kernel as device.read events.
func TestWeighedItemEntersCart(t *testing.T) {
	stub := kernelstub.New()
	stub.AddPairingCode("K7Q2M9XD", "outlet-1")
	stub.SetData("item", map[string]any{
		"BRG-APEL":  map[string]any{"item_name": "Apel Fuji", "barcode": "2000000000015", "sales_uom": "Kg", "stock_uom": "Kg", "rate": 45000},
		"BRG-SABUN": map[string]any{"item_name": "Sabun", "barcode": "8991234567890", "stock_uom": "Pcs", "rate": 5000},
	})
	ks := httptest.NewServer(stub.Handler())
	defer ks.Close()
	dir := t.TempDir()
	if c, _, e := exec(t, "", "register", "--dir", dir, "--kernel", ks.URL, "--code", "K7Q2M9XD"); c != 0 {
		t.Fatalf("register: %s", e)
	}
	if c, _, e := exec(t, "", "pull", "--dir", dir); c != 0 {
		t.Fatalf("pull: %s", e)
	}

	scale := &sim.Scale{Protocol: "ascii", Every: 50 * time.Millisecond}
	scaleAddr := simListen(t, func(c net.Conn) { defer c.Close(); scale.Serve(c, nil) })
	scanner := &sim.Scanner{}
	scanAddr := simListen(t, func(c net.Conn) {
		scanner.Attach(c)
		io.Copy(io.Discard, c)
	})
	free, _ := net.Listen("tcp", "127.0.0.1:0")
	addr := free.Addr().String()
	free.Close()
	errb := &syncBuffer{}
	go run([]string{"serve", "--dir", dir, "--listen", addr, "--device", "timbangan=scale:" + scaleAddr,
		"--device", "pemindai=scanner:" + scanAddr}, strings.NewReader(""), io.Discard, errb)

	var tok string
	call := func(method, path, body string, out any) int {
		t.Helper()
		r, _ := http.NewRequest(method, "http://"+addr+path, strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+tok)
		resp, err := http.DefaultClient.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		if out != nil {
			d := json.NewDecoder(bytes.NewReader(b))
			d.UseNumber()
			if err := d.Decode(out); err != nil {
				t.Fatalf("%s %s: %v %s", method, path, err, b)
			}
		}
		return resp.StatusCode
	}
	// wait until serve is up and both devices are connected
	var st struct {
		Devices []struct{ Name, Status, Error string }
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		if b, err := os.ReadFile(filepath.Join(dir, "print-token")); err == nil {
			tok = strings.TrimSpace(string(b))
			if c, err := net.Dial("tcp", addr); err == nil {
				c.Close()
				if call("GET", "/v1/devices", "", &st) == 200 && len(st.Devices) == 2 && st.Devices[0].Status == "ok" && st.Devices[1].Status == "ok" {
					break
				}
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("devices not up: %+v %s", st, errb.String())
		}
		time.Sleep(50 * time.Millisecond)
	}

	// the screen opens its device feed, then the cashier scans the apples' barcode
	var feed struct {
		Events []struct {
			Kind, Device string
			Scan         struct{ Code string }
		}
		Next json.Number
	}
	if c := call("GET", "/v1/devices/events", "", &feed); c != 200 {
		t.Fatalf("events: %d", c)
	}
	if err := scanner.Scan("2000000000015"); err != nil {
		t.Fatal(err)
	}
	if c := call("GET", "/v1/devices/events?wait=5&after="+feed.Next.String(), "", &feed); c != 200 || len(feed.Events) != 1 ||
		feed.Events[0].Kind != "scanner.scanned" || feed.Events[0].Scan.Code != "2000000000015" {
		t.Fatalf("scan event: %d %+v", c, feed)
	}
	// the screen finds the item by barcode in the reference data on this PC (as counter.js does with its catalogue)
	var set struct {
		Items []struct {
			Name string
			Row  struct {
				Barcode string
				Rate    json.Number
			}
		}
	}
	if c := call("GET", "/v1/refdata/item", "", &set); c != 200 {
		t.Fatalf("refdata: %d", c)
	}
	item, rate := "", json.Number("")
	for _, it := range set.Items {
		if it.Row.Barcode == feed.Events[0].Scan.Code {
			item, rate = it.Name, it.Row.Rate
		}
	}
	if item != "BRG-APEL" {
		t.Fatalf("barcode not found: %+v", set)
	}
	// the apples go on the scale; while it still moves the read says so, once settled the line takes the weight
	scale.Set("1.236", false)
	var fail struct {
		Error struct{ Code, Message string }
	}
	if c := call("POST", "/v1/devices/timbangan/read", `{"item":"BRG-APEL"}`, &fail); c != 409 || fail.Error.Code != "weight_unstable" {
		t.Fatalf("moving: %d %+v", c, fail)
	}
	scale.Set("1.234", true)
	var got struct {
		Weight struct {
			MG     int64
			Stable bool
		}
		Line struct {
			Item     string
			Qty      json.Number
			UOM      string
			WeightMG int64 `json:"weight_mg"`
		}
	}
	if c := call("POST", "/v1/devices/timbangan/read", `{"item":"BRG-APEL"}`, &got); c != 200 {
		t.Fatalf("read: %d %s", c, errb.String())
	}
	if got.Weight.MG != 1234000 || !got.Weight.Stable || got.Line.Item != "BRG-APEL" || got.Line.Qty != "1.234" || got.Line.UOM != "Kg" {
		t.Fatalf("line: %+v", got)
	}
	// the cart line: qty is the read weight, the amount whole rupiah (45 000 × 1.234 = 55 530)
	cart := []map[string]any{}
	cart = append(cart, map[string]any{"item": got.Line.Item, "qty": got.Line.Qty, "price": rate})
	q, _ := new(big.Rat).SetString(string(cart[0]["qty"].(json.Number)))
	p, _ := new(big.Rat).SetString(rate.String())
	amount := new(big.Rat).Mul(q, p)
	if len(cart) != 1 || !amount.IsInt() || amount.Num().Int64() != 55530 {
		t.Fatalf("cart %+v amount %s", cart, amount)
	}
	// an item not sold by weight is refused before the scale is read
	if c := call("POST", "/v1/devices/timbangan/read", `{"item":"BRG-SABUN"}`, &fail); c != 422 || fail.Error.Code != "uom_not_weight" {
		t.Fatalf("pcs item: %d %+v", c, fail)
	}
	if c := call("POST", "/v1/devices/timbangan/read", `{"item":"BRG-APEL","set":"../x"}`, &fail); c != 400 {
		t.Fatalf("bad set: %d %+v", c, fail)
	}

	// the kernel receives the scan and the weight as device.read events
	deadline = time.Now().Add(15 * time.Second)
	for {
		var reads []edgesync.Event
		for _, e := range stub.Events() {
			if e.Kind == edgesync.KindDeviceRead {
				reads = append(reads, e)
			}
		}
		if len(reads) == 2 {
			var scan, weigh map[string]any
			json.Unmarshal(reads[0].Payload, &scan)
			json.Unmarshal(reads[1].Payload, &weigh)
			if scan["connector"] != "barcode_scanner" || scan["trigger"] != "scanner.scanned" ||
				weigh["connector"] != "weighing_scale" || weigh["trigger"] != "scale.weighed" {
				t.Fatalf("payloads %s %s", reads[0].Payload, reads[1].Payload)
			}
			data := weigh["data"].(map[string]any)
			if data["item"] != "BRG-APEL" || fmt.Sprint(data["qty"]) != "1.234" || fmt.Sprint(data["mg"]) != "1.234e+06" {
				t.Fatalf("weight read %s", reads[1].Payload)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("device.read events: %+v\n%s", reads, errb.String())
		}
		time.Sleep(100 * time.Millisecond)
	}
	// the heartbeat lists both devices (the first one goes out at start; a slow disk can hold it back)
	for deadline = time.Now().Add(20 * time.Second); ; time.Sleep(100 * time.Millisecond) {
		hb, ok := stub.LastHeartbeat(stub.DeviceIDs()[0])
		if ok && len(hb.Devices) == 2 && hb.Devices[0].Name == "pemindai" && hb.Devices[1].Driver == "scale" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("heartbeat devices: %+v\n%s", hb, errb.String())
		}
	}
}

func TestDevicesListAndConnectorGate(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "devices.json"), []byte(`{"devices": {"timbangan": {"driver": "scale", "address": "serial:/dev/ttyUSB0?mode=9600-7E1", "protocol": "toledo"}}}`), 0o600)
	c, o, e := exec(t, "", "devices", "list", "--dir", dir, "--device", "pemindai=scanner:hid:/dev/hidraw0")
	if c != 0 || !strings.Contains(o, "timbangan\tscale\ttoledo\tserial:/dev/ttyUSB0?mode=9600-7E1") || !strings.Contains(o, "pemindai\tscanner\thid-pos\thid:/dev/hidraw0") {
		t.Fatalf("list: %d %q %s", c, o, e)
	}
	if c, _, e := exec(t, "", "devices", "list", "--dir", dir, "--device", "x=scale:tcp://nohost"); c != 2 || !strings.Contains(e, "tcp://host:port") {
		t.Fatalf("bad flag: %d %s", c, e)
	}
	if c, _, _ := exec(t, "", "devices", "bogus", "--dir", dir); c != 2 {
		t.Fatalf("bogus: %d", c)
	}
	cfg, _ := loadDeviceConfig(dir, []string{"pemindai=scanner:hid:/dev/hidraw0"})
	ref := writeConfig(t, dir, `{"version":"cfg_1"}`)
	if g := connectorGate(ref, cfg); len(g) != 0 {
		t.Fatalf("no connectors list: %v", g)
	}
	ref = writeConfig(t, dir, `{"version":"cfg_2","connectors":[{"name":"barcode_scanner","version":"0.1.0"}]}`)
	if g := connectorGate(ref, cfg); len(g) != 1 || !strings.Contains(g["timbangan"], "weighing_scale") {
		t.Fatalf("gate: %v", g)
	}
}

func TestDeviceSimAndRead(t *testing.T) {
	scale := &sim.Scale{Protocol: "mt-sics"}
	addr := simListen(t, func(c net.Conn) { defer c.Close(); scale.Serve(c, nil) })
	scale.Set("0.250", true)
	c, o, e := exec(t, "", "devices", "read", "timbangan", "--dir", t.TempDir(), "--device", "timbangan=scale:"+addr+",protocol=mt-sics", "--timeout", "5s")
	if c != 0 || !strings.Contains(o, `"mg":250000`) {
		t.Fatalf("read: %d %q %s", c, o, e)
	}
}

func writeConfig(t *testing.T, dir, cfg string) *refdata.Store {
	t.Helper()
	ref, err := refdata.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "refdata", "config.json"), []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	return ref
}

// syncBuffer is a bytes.Buffer for the log of a serve that writes from several goroutines.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}
