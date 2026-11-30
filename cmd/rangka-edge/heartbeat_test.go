package main

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/rangka-os/rangka-edge/internal/edgesync"
	"github.com/rangka-os/rangka-edge/internal/edgesync/kernelstub"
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
