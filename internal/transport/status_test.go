package transport

import (
	"bytes"
	"context"
	"errors"
	"net"
	"testing"
	"time"

	"github.com/rangka-os/rangka-edge/internal/printersim"
)

// simPrinter runs a fake network printer that answers DLE EOT; every job it took comes out of the channel.
func simPrinter(t *testing.T, sp *printersim.Printer) (string, <-chan []byte) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	jobs := make(chan []byte, 16)
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				b, _ := sp.Serve(c, 5*time.Second)
				jobs <- b
			}()
		}
	}()
	return ln.Addr().String(), jobs
}

func openTCP(t *testing.T, addr string) *tcpPrinter {
	t.Helper()
	p, err := OpenPrinter("tcp://" + addr)
	if err != nil {
		t.Fatal(err)
	}
	tp := p.(*tcpPrinter)
	tp.statusTimeout = 200 * time.Millisecond
	return tp
}

func TestQueryStatusBits(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name          string
		set           func(*printersim.Printer)
		paper, cover  string
		problem       error
		offline, errb bool
	}{
		{"ready", func(*printersim.Printer) {}, "ok", "closed", nil, false, false},
		{"near end", func(p *printersim.Printer) { p.SetPaper(printersim.PaperNearEnd) }, "near_end", "closed", nil, false, false},
		{"paper out", func(p *printersim.Printer) { p.SetPaper(printersim.PaperOut) }, "out", "closed", ErrPaperOut, true, false},
		{"cover open", func(p *printersim.Printer) { p.SetCoverOpen(true) }, "ok", "open", ErrCoverOpen, true, false},
		{"error", func(p *printersim.Printer) { p.SetError(true) }, "ok", "closed", ErrPrinterError, true, true},
	}
	for _, c := range cases {
		sp := &printersim.Printer{}
		c.set(sp)
		addr, _ := simPrinter(t, sp)
		st, err := openTCP(t, addr).Status(ctx)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if st.Answered != 4 || st.Paper() != c.paper || st.Cover() != c.cover || st.Offline != c.offline || st.Error != c.errb ||
			!errors.Is(st.Problem(), c.problem) || (c.problem == nil) != (st.Problem() == nil) {
			t.Errorf("%s: %+v paper %q cover %q problem %v", c.name, st, st.Paper(), st.Cover(), st.Problem())
		}
	}
}

func TestQueryStatusPartialAndSilent(t *testing.T) {
	ctx := context.Background()
	// answers DLE EOT 1 only: known online, paper and cover unknown
	st, err := QueryStatus(ctx, fakeAnswers(t, 1, 0x12), 100*time.Millisecond)
	if err != nil || st.Answered != 1 || st.Paper() != "" || st.Cover() != "" || st.Problem() != nil {
		t.Fatalf("partial: %+v %v", st, err)
	}
	// paper out seen on DLE EOT 2 even without DLE EOT 4
	if st, err := QueryStatus(ctx, fakePrinter(t, 0x32, 0x12, false), time.Second); err != nil || st.Answered != 4 || !st.PaperStop ||
		st.Paper() != "out" || !errors.Is(st.Problem(), ErrPaperOut) {
		t.Fatalf("status bytes: %+v %v", st, err)
	}
	start := time.Now()
	if _, err := QueryStatus(ctx, fakePrinter(t, 0, 0, true), 100*time.Millisecond); !errors.Is(err, ErrNoAnswer) {
		t.Fatalf("silent: %v", err)
	}
	if time.Since(start) > time.Second {
		t.Fatal("a silent printer is asked more than once")
	}
	if _, err := QueryStatus(ctx, fakePrinter(t, 0x41, 0x41, false), time.Second); !errors.Is(err, ErrNoAnswer) {
		t.Fatalf("not a status byte: %v", err)
	}
}

func TestTCPPrinterPaperOutFailsBeforeTheJob(t *testing.T) {
	sp := &printersim.Printer{}
	sp.SetPaper(printersim.PaperOut)
	addr, jobs := simPrinter(t, sp)
	p := openTCP(t, addr)
	err := p.Print(context.Background(), []byte("\x1b@struk\n"))
	if !errors.Is(err, ErrPaperOut) {
		t.Fatalf("paper out printed: %v", err)
	}
	if b := <-jobs; !bytes.Equal(b, Wake) {
		t.Fatalf("job bytes went out with the paper out: % x", b)
	}
	// paper back in: the same job prints, the preamble, then the job (the queries are not part of it)
	sp.SetPaper(printersim.PaperOK)
	if err := p.Print(context.Background(), []byte("\x1b@struk\n")); err != nil {
		t.Fatal(err)
	}
	if b := <-jobs; !bytes.Equal(b, append(append([]byte(nil), Wake...), "\x1b@struk\n"...)) {
		t.Fatalf("job = % x", b)
	}
	if sp.Queries() != 8 {
		t.Fatalf("queries = %d, want 4 per job", sp.Queries())
	}
}

func TestTCPPrinterSilentStillPrints(t *testing.T) {
	sp := &printersim.Printer{}
	sp.SetSilent(true)
	addr, jobs := simPrinter(t, sp)
	p := openTCP(t, addr)
	defer clearSilent(p.addr)
	job := []byte("\x1b@struk\n")
	if err := p.Print(context.Background(), job); err != nil {
		t.Fatalf("a printer without status refused a job: %v", err)
	}
	if b := <-jobs; !bytes.Equal(b, append(append([]byte(nil), Wake...), job...)) {
		t.Fatalf("job = % x", b)
	}
	if !isSilent(p.addr, time.Now()) {
		t.Fatal("a silent printer is asked before every job")
	}
	// the next job is not held up by the status timeout
	start := time.Now()
	if err := p.Print(context.Background(), job); err != nil {
		t.Fatal(err)
	}
	<-jobs
	if d := time.Since(start); d >= p.statusTimeout {
		t.Fatalf("second job waited %v", d)
	}
	if _, err := p.Status(context.Background()); !errors.Is(err, ErrNoAnswer) {
		t.Fatalf("status of a silent printer: %v", err)
	}
	// once it answers the status poll, jobs are checked again
	sp.SetSilent(false)
	if _, err := p.Status(context.Background()); err != nil || isSilent(p.addr, time.Now()) {
		t.Fatalf("answer clears silent: %v", err)
	}
}

func TestTCPStatusUnreachableAndOff(t *testing.T) {
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	addr := ln.Addr().String()
	ln.Close()
	if _, err := openTCP(t, addr).Status(context.Background()); err == nil || errors.Is(err, ErrNoAnswer) {
		t.Fatalf("unreachable: %v", err)
	}
	p, _ := OpenPrinter("tcp://" + addr + "?status=0")
	if _, err := p.(StatusReader).Status(context.Background()); !errors.Is(err, ErrStatusUnsupported) {
		t.Fatalf("status=0: %v", err)
	}
	f, _ := OpenPrinter("file:" + t.TempDir() + "/jobs.bin")
	_ = f.Print(context.Background(), []byte("x"))
	if _, err := f.(StatusReader).Status(context.Background()); !errors.Is(err, ErrStatusUnsupported) {
		t.Fatalf("plain file: %v", err)
	}
}
