package printsvc

import (
	"context"
	"errors"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/rangka-os/rangka-edge/internal/printersim"
)

func TestHealthReportsTheLastOutcomePerPrinter(t *testing.T) {
	s := &Service{Config: Config{Printers: map[string]string{"dapur": "tcp://10.0.0.2:9100", "kasir": "tcp://10.0.0.1:9100"},
		Layouts: map[string]string{"receipt": "kasir", "kitchen": "dapur"}}}
	h := s.Health()
	if len(h) != 2 || h[0].Name != "dapur" || h[0].Status != "unknown" || h[1].Status != "unknown" {
		t.Fatalf("before printing: %+v", h)
	}
	s.noteOutcome(Job{Request: Request{Layout: "receipt"}}, errors.New("Bluetooth terputus"))
	s.noteOutcome(Job{Request: Request{Layout: "kitchen"}}, nil)
	h = s.Health()
	if h[0].Status != "ok" || h[1].Status != "error" || h[1].Error != "Bluetooth terputus" {
		t.Fatalf("after printing: %+v", h)
	}
	s.noteOutcome(Job{Request: Request{Layout: "receipt"}}, nil) // paper back in: the next good print clears the error
	if h = s.Health(); h[1].Status != "ok" || h[1].Error != "" {
		t.Fatalf("after a good print: %+v", h)
	}
}

// simTCP runs a network printer that answers DLE EOT and returns its tcp:// address.
func simTCP(t *testing.T, sp *printersim.Printer) string {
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

// The acceptance of rangka-edge#12: a network printer out of paper shows on the device status (the heartbeat's
// printers), before and after a receipt is tried, and clears when the paper is back.
func TestPaperOutShowsInHealth(t *testing.T) {
	kasir, dapur := &printersim.Printer{}, &printersim.Printer{}
	dapur.SetSilent(true) // a printer without a back channel
	s, err := New(t.TempDir(), Config{Printers: map[string]string{"kasir": simTCP(t, kasir), "dapur": simTCP(t, dapur)},
		Layouts: map[string]string{"receipt": "kasir", "kitchen": "dapur"}}, token)
	if err != nil {
		t.Fatal(err)
	}
	s.Retry = func(int) time.Duration { return 0 }
	ctx := context.Background()

	kasir.SetPaper(printersim.PaperOut)
	s.PollStatus(ctx)
	h := s.Health()
	if h[1].Name != "kasir" || h[1].Status != "error" || !strings.Contains(h[1].Error, "paper is out") || h[1].Paper != "out" ||
		h[1].Cover != "closed" || h[1].Online == nil || *h[1].Online || h[1].CheckedAt == nil {
		t.Fatalf("paper out: %+v", h[1])
	}
	if h[0].Name != "dapur" || h[0].Status != "unknown" || h[0].Paper != "" || h[0].Online != nil {
		t.Fatalf("a silent printer stays unknown: %+v", h[0])
	}

	// the kitchen printer does not answer and still prints
	if _, _, err := s.Submit(req("k1", "kitchen")); err != nil {
		t.Fatal(err)
	}
	s.next(ctx)
	if j, _ := s.Lookup("k1"); j.State != "done" {
		t.Fatalf("kitchen ticket: %+v", j)
	}

	// a receipt tried meanwhile fails before it goes out and says why
	if _, _, err := s.Submit(req("r1", "receipt")); err != nil {
		t.Fatal(err)
	}
	s.next(ctx)
	if j, _ := s.Lookup("r1"); j.State != "queued" || !strings.Contains(j.Error, "paper is out") {
		t.Fatalf("job: %+v", j)
	}
	if h = s.Health(); h[1].Status != "error" || !strings.Contains(h[1].Error, "paper is out") {
		t.Fatalf("after the try: %+v", h[1])
	}

	// paper near end prints, and the poll says so
	kasir.SetPaper(printersim.PaperNearEnd)
	s.PollStatus(ctx)
	if h = s.Health(); h[1].Status != "ok" || h[1].Error != "" || h[1].Paper != "near_end" || !*h[1].Online {
		t.Fatalf("near end: %+v", h[1])
	}
	drain(s)
	if j, _ := s.Lookup("r1"); j.State != "done" {
		t.Fatalf("receipt after paper is back: %+v", j)
	}

	// cover open
	kasir.SetCoverOpen(true)
	s.PollStatus(ctx)
	if h = s.Health(); h[1].Status != "error" || !strings.Contains(h[1].Error, "cover is open") || h[1].Cover != "open" {
		t.Fatalf("cover open: %+v", h[1])
	}
}

func TestPollStatusUnreachableAndSkipped(t *testing.T) {
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	gone := "tcp://" + ln.Addr().String()
	ln.Close()
	s, err := New(t.TempDir(), Config{Printers: map[string]string{"kasir": gone, "arsip": "file:" + t.TempDir() + "/jobs.bin"}}, token)
	if err != nil {
		t.Fatal(err)
	}
	s.PollStatus(context.Background())
	h := s.Health()
	if h[0].Name != "arsip" || h[0].Status != "unknown" {
		t.Fatalf("a file printer is not polled: %+v", h[0])
	}
	if h[1].Status != "error" || !strings.Contains(h[1].Error, "unreachable") {
		t.Fatalf("unreachable printer: %+v", h[1])
	}
	// a print that succeeds later wins over the older poll
	s.noteOutcome(Job{Request: Request{Layout: "receipt", Printer: "kasir"}}, nil)
	if h = s.Health(); h[1].Status != "ok" {
		t.Fatalf("newer print outcome: %+v", h[1])
	}
	// a printer busy with a job is skipped
	l := s.addrLock(gone)
	l.Lock()
	s.noteOutcome(Job{Request: Request{Layout: "receipt", Printer: "kasir"}}, errors.New("x"))
	s.PollStatus(context.Background())
	l.Unlock()
	if h = s.Health(); h[1].Error != "x" {
		t.Fatalf("busy printer polled: %+v", h[1])
	}
}
