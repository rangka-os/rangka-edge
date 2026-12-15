package main

import (
	"context"
	"encoding/json"
	"net"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/rangka-os/rangka-edge/internal/edgesync"
	"github.com/rangka-os/rangka-edge/internal/edgesync/kernelstub"
	"github.com/rangka-os/rangka-edge/internal/printersim"
	"github.com/rangka-os/rangka-edge/internal/printsvc"
	"github.com/rangka-os/rangka-edge/internal/refdata"
)

// rangka-edge#8: the heartbeat carries the queue, the last push and pull, and the printers.
func TestHeartbeatReportsQueuePullAndPrinters(t *testing.T) {
	stub := kernelstub.New()
	stub.AddPairingCode("K7Q2M9XD", "outlet-1")
	stub.SetData("item", map[string]any{"BRG-0001": map[string]any{"rate": 38000}})
	srv := httptest.NewServer(stub.Handler())
	defer srv.Close()
	dir := t.TempDir()
	if c, _, e := exec(t, "", "register", "--dir", dir, "--kernel", srv.URL, "--code", "K7Q2M9XD"); c != 0 {
		t.Fatalf("register: %d %s", c, e)
	}
	for _, k := range []string{"a", "b"} {
		if c, _, e := exec(t, "", "enqueue", "--dir", dir, "--kind", "print.done", "--key", k, "--payload", `{}`); c != 0 {
			t.Fatalf("enqueue: %s", e)
		}
	}
	if c, _, e := exec(t, "", "pull", "--dir", dir); c != 0 {
		t.Fatalf("pull: %s", e)
	}
	d, err := loadDevice(dir)
	if err != nil {
		t.Fatal(err)
	}
	q, err := openQueue(dir, d)
	if err != nil {
		t.Fatal(err)
	}
	defer q.Close()
	ref, _ := refdata.Open(dir)
	rn := newRunner(d, q, nil)
	printers := func() []edgesync.PrinterStatus {
		return []edgesync.PrinterStatus{{Name: "kasir", Status: "error", Error: "dial tcp: connection refused"}}
	}
	hb := beat(q, rn, ref, printers)
	if hb.Queue.Pending != 2 || hb.Queue.OldestPendingAt == nil || hb.LastPull == nil || hb.LastPush != nil {
		t.Fatalf("before a push: %+v", hb)
	}
	if _, err := rn.Flush(context.Background()); err != nil {
		t.Fatal(err)
	}
	hb = beat(q, rn, ref, printers)
	if hb.Queue.Pending != 0 || hb.LastPush == nil || time.Since(*hb.LastPush) > time.Minute {
		t.Fatalf("after a push: %+v", hb)
	}
	c := &edgesync.Client{BaseURL: srv.URL, Token: d.Token}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { heartbeatLoop(ctx, c, func() edgesync.Heartbeat { return hb }, t.Logf); close(done) }()
	deadline := time.Now().Add(5 * time.Second)
	var got edgesync.Heartbeat
	for ok := false; !ok && time.Now().Before(deadline); {
		got, ok = stub.LastHeartbeat(d.DeviceID)
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	<-done
	b, _ := json.Marshal(got)
	if got.Printers == nil || got.Printers[0].Status != "error" || got.Version == "" || got.Platform == "" {
		t.Fatalf("kernel got %s", b)
	}
}

// rangka-edge#12: a network printer out of paper is in the heartbeat as the kernel reads it today (status error and
// the reason) plus the real-time fields; a printer without a back channel keeps exactly the old three keys.
func TestHeartbeatPrinterPaperOut(t *testing.T) {
	kasir, dapur := &printersim.Printer{}, &printersim.Printer{}
	kasir.SetPaper(printersim.PaperOut)
	dapur.SetSilent(true)
	svc, err := printsvc.New(t.TempDir(), printsvc.Config{Printers: map[string]string{
		"kasir": simAddr(t, kasir), "dapur": simAddr(t, dapur)}}, strings.Repeat("t", 32))
	if err != nil {
		t.Fatal(err)
	}
	svc.PollStatus(context.Background())
	b, _ := json.Marshal(printerStatuses(svc))
	var got []map[string]any
	_ = json.Unmarshal(b, &got)
	if len(got) != 2 || len(got[0]) != 3 || got[0]["name"] != "dapur" || got[0]["status"] != "unknown" || got[0]["error"] != "" {
		t.Fatalf("silent printer: %s", b)
	}
	k := got[1]
	if k["status"] != "error" || !strings.Contains(k["error"].(string), "paper is out") || k["paper"] != "out" ||
		k["cover"] != "closed" || k["online"] != false || k["checked_at"] == nil {
		t.Fatalf("paper out: %s", b)
	}
}

func simAddr(t *testing.T, sp *printersim.Printer) string {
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
			go func() { defer c.Close(); _, _ = sp.Serve(c, 5*time.Second) }()
		}
	}()
	return "tcp://" + ln.Addr().String()
}
