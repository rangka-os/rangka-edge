package transport

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestTCPPrinterSendsWholeJob(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	got := make(chan []byte, 1)
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		b, _ := io.ReadAll(c)
		c.Close()
		got <- b
	}()
	// ?status=0: exactly the bytes of a job as before status queries (TestTCPStatus covers a printer that is asked)
	p, err := OpenPrinter("tcp://" + ln.Addr().String() + "?status=0")
	if err != nil {
		t.Fatal(err)
	}
	job := make([]byte, 200000) // bigger than one socket buffer
	for i := range job {
		job[i] = byte(i)
	}
	if err := p.Print(context.Background(), job); err != nil {
		t.Fatal(err)
	}
	select {
	case b := <-got:
		// the wake preamble, then the whole job
		if len(b) != len(Wake)+len(job) || !bytes.Equal(b[:len(Wake)], Wake) || !bytes.Equal(b[len(Wake):], job) {
			t.Fatalf("got %d bytes", len(b))
		}
	case <-time.After(5 * time.Second):
		t.Fatal("printer got nothing")
	}
}

func TestTCPPrinterUnreachable(t *testing.T) {
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	addr := ln.Addr().String()
	ln.Close()
	p, _ := OpenPrinter("tcp://" + addr)
	if err := p.Print(context.Background(), []byte("x")); err == nil {
		t.Fatal("a closed port printed")
	}
}

func TestFilePrinterAppends(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lp0")
	p, err := OpenPrinter("file:" + path)
	if err != nil {
		t.Fatal(err)
	}
	_ = p.Print(context.Background(), []byte("a"))
	_ = p.Print(context.Background(), []byte("b"))
	b, _ := os.ReadFile(path)
	if string(b) != "ab" {
		t.Fatalf("%q", b)
	}
}

func TestOpenPrinterAddresses(t *testing.T) {
	p, err := OpenPrinter("tcp://192.168.1.50")
	if err != nil || p.String() != "tcp://192.168.1.50:9100" {
		t.Fatalf("default port: %v %v", p, err)
	}
	if p, err := OpenPrinter("file:///dev/usb/lp0"); err != nil || p.String() != "file:/dev/usb/lp0" {
		t.Fatalf("file url: %v %v", p, err)
	}
	for _, bad := range []string{"", "192.168.1.50", "usb://x", "tcp://", "file:"} {
		if _, err := OpenPrinter(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

// fakePrinter answers ESC/POS status queries on one end of a pipe: status for DLE EOT 1, paper for DLE EOT 4; silent
// answers nothing (a printer that is off while the OS still takes the bytes).
func fakePrinter(t *testing.T, status, paper byte, silent bool) net.Conn {
	t.Helper()
	a, b := net.Pipe()
	go func() {
		buf := make([]byte, 3)
		for {
			if _, err := io.ReadFull(b, buf); err != nil {
				return
			}
			if silent || buf[0] != 0x10 || buf[1] != 0x04 {
				continue
			}
			ans := status
			if buf[2] == 4 {
				ans = paper
			}
			if _, err := b.Write([]byte{ans}); err != nil {
				return
			}
		}
	}()
	t.Cleanup(func() { a.Close(); b.Close() })
	return a
}

func TestReadyStatus(t *testing.T) {
	ctx := context.Background()
	if err := Ready(ctx, fakePrinter(t, 0x12, 0x12, false), time.Second); err != nil {
		t.Fatalf("a ready printer: %v", err)
	}
	if err := Ready(ctx, fakePrinter(t, 0x12, 0x72, false), time.Second); !errors.Is(err, ErrPaperOut) {
		t.Fatalf("paper out: %v", err)
	}
	if err := Ready(ctx, fakePrinter(t, 0x41, 0x12, false), time.Second); !errors.Is(err, ErrNoAnswer) {
		t.Fatalf("a byte that is not a status: %v", err)
	}
	start := time.Now()
	if err := Ready(ctx, fakePrinter(t, 0, 0, true), 200*time.Millisecond); !errors.Is(err, ErrNoAnswer) {
		t.Fatalf("a printer that is off: %v", err)
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("gave up after %v", d)
	}
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	if err := Ready(cctx, fakePrinter(t, 0, 0, true), time.Minute); !errors.Is(err, ErrNoAnswer) {
		t.Fatalf("a cancelled context: %v", err)
	}
}

func TestFilePrinterStatusParam(t *testing.T) {
	p, err := OpenPrinter("file:/dev/cu.RPP210A-1ECB")
	if err != nil {
		t.Fatal(err)
	}
	if fp := p.(*filePrinter); !fp.status || fp.path != "/dev/cu.RPP210A-1ECB" {
		t.Fatalf("status check on by default: %+v", fp)
	}
	p, _ = OpenPrinter("file:///dev/rfcomm0?status=0")
	if fp := p.(*filePrinter); fp.status || fp.path != "/dev/rfcomm0" {
		t.Fatalf("?status=0 turns it off: %+v", fp)
	}
	// a plain file is never asked (tests and archives keep working)
	f := filepath.Join(t.TempDir(), "jobs.bin")
	p, _ = OpenPrinter("file:" + f)
	if err := p.Print(context.Background(), []byte("abc")); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(f); string(b) != "abc" {
		t.Fatalf("file = %q", b)
	}
}

// fakeAnswers answers the first n status queries (status 0x12, paper paper) and then nothing: a printer that went off
// or out of range while the receipt was going out.
func fakeAnswers(t *testing.T, n int, paper byte) net.Conn {
	t.Helper()
	a, b := net.Pipe()
	go func() {
		buf := make([]byte, 1)
		var q []byte
		for {
			if _, err := b.Read(buf); err != nil {
				return
			}
			q = append(q, buf[0])
			if len(q) >= 3 && q[len(q)-3] == 0x10 && q[len(q)-2] == 0x04 {
				which := q[len(q)-1]
				q = q[:0]
				if n == 0 {
					continue
				}
				n--
				ans := byte(0x12)
				if which == 4 {
					ans = paper
				}
				if _, err := b.Write([]byte{ans}); err != nil {
					return
				}
			}
		}
	}()
	t.Cleanup(func() { a.Close(); b.Close() })
	return a
}

func TestPrintChecked(t *testing.T) {
	ctx := context.Background()
	job := []byte("\x1b@struk\n")
	if err := PrintChecked(ctx, fakeAnswers(t, 3, 0x12), job, time.Second); err != nil {
		t.Fatalf("a printer that answers: %v", err)
	}
	// paper near end (bits 2, 3) still prints
	if err := PrintChecked(ctx, fakeAnswers(t, 3, 0x1e), job, time.Second); err != nil {
		t.Fatalf("paper near end: %v", err)
	}
	// answered before, silent after the job: it may be on paper
	err := PrintChecked(ctx, fakeAnswers(t, 2, 0x12), job, 200*time.Millisecond)
	if !errors.Is(err, ErrMayHavePrinted) || !strings.Contains(err.Error(), "check the paper") {
		t.Fatalf("silent after the job: %v", err)
	}
	// silent from the start: never printed, a plain no answer
	if err := PrintChecked(ctx, fakeAnswers(t, 0, 0x12), job, 200*time.Millisecond); !errors.Is(err, ErrNoAnswer) || errors.Is(err, ErrMayHavePrinted) {
		t.Fatalf("silent from the start: %v", err)
	}
}

func TestStatusOffValues(t *testing.T) {
	for _, v := range []string{"0", "false", "OFF", "no"} {
		p, _ := OpenPrinter("file:/dev/cu.x?status=" + v)
		if p.(*filePrinter).status {
			t.Errorf("status=%s keeps the check on", v)
		}
	}
	p, _ := OpenPrinter("file:/dev/cu.x?status=1")
	if !p.(*filePrinter).status {
		t.Error("status=1 turns the check off")
	}
}

// PrintChecked wakes the printer before it asks for status; a plain file gets the job without the preamble.
func TestWakePreamble(t *testing.T) {
	if len(Wake) != 128 || bytes.Count(Wake, []byte{0}) != 128 {
		t.Fatal("Wake is 128 NUL bytes")
	}
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	first := make(chan []byte, 1)
	go func() {
		buf := make([]byte, 131)
		io.ReadFull(b, buf)
		first <- buf
	}()
	go PrintChecked(context.Background(), a, []byte("x"), 100*time.Millisecond)
	got := <-first
	if !bytes.Equal(got[:128], Wake) || !bytes.Equal(got[128:], dleEOT1) {
		t.Fatalf("first bytes % x", got)
	}
}
