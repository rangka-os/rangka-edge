package transport

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"strings"
	"time"
)

// Wake goes out before every job to a printer (not to a plain file): 128 NUL bytes, which ESC/POS printers ignore.
// A Panda PRJ-58B (Rongta RPP210A) on USB drops the first packet it receives after being idle (about 64 bytes): a
// receipt lost its first lines, and a logo whose GS v 0 header was in that packet printed as stray characters. The
// preamble is what gets lost instead (F&B pilot printer test, 1 Dec 2026).
var Wake = make([]byte, 128)

// Printer sends one print job (raw ESC/POS bytes) to a device.
type Printer interface {
	Print(ctx context.Context, job []byte) error
	String() string
}

// OpenPrinter parses a printer address:
//   - tcp://host[:port]  a network printer's raw port (default 9100, the port Epson, Xprinter and most LAN printers
//     listen on). Before a job the printer is asked for its real-time status (DLE EOT): paper out, cover open or an
//     error fails the job before any byte of it goes out; a printer that does not answer gets the job anyway.
//     ?status=0 never asks (a printer that is not ESC/POS);
//   - file:/dev/usb/lp0, file:///dev/cu.usbserial-1  a USB or serial printer the OS exposes as a device file, or any
//     file (tests, archiving the bytes). On a character device the printer must answer a status query before and
//     after the job; ?status=0 (or false, off, no) turns that off for a printer that never answers. A path with a
//     literal '?' writes it as %3F.
func OpenPrinter(addr string) (Printer, error) {
	u, err := url.Parse(addr)
	if err != nil || u.Scheme == "" {
		return nil, fmt.Errorf("printer %q: want tcp://host[:9100] or file:/path", addr)
	}
	switch u.Scheme {
	case "tcp":
		host := u.Host
		if host == "" {
			return nil, fmt.Errorf("printer %q: no host", addr)
		}
		if _, _, err := net.SplitHostPort(host); err != nil {
			host = net.JoinHostPort(host, "9100")
		}
		return &tcpPrinter{addr: host, timeout: 10 * time.Second, status: !off(u.Query().Get("status")), statusTimeout: time.Second}, nil
	case "file":
		p := u.Path
		if p == "" {
			p = u.Opaque
		}
		if p == "" {
			return nil, fmt.Errorf("printer %q: no path", addr)
		}
		return &filePrinter{path: p, status: !off(u.Query().Get("status")), timeout: 3 * time.Second}, nil
	}
	return nil, fmt.Errorf("printer %q: unknown scheme %q (tcp, file)", addr, u.Scheme)
}

type tcpPrinter struct {
	addr          string
	timeout       time.Duration
	status        bool          // ask DLE EOT before each job and on Status
	statusTimeout time.Duration // how long the printer has to answer one status query
}

func (p *tcpPrinter) String() string { return "tcp://" + p.addr }

// Print opens one connection per job, writes the whole job and closes: a printer that drops the link mid-job fails
// the job (the caller records print.failed and may retry the same job; a receipt printed twice says SALINAN only when
// the caller marks it a copy).
func (p *tcpPrinter) Print(ctx context.Context, job []byte) error {
	d := net.Dialer{Timeout: p.timeout}
	conn, err := d.DialContext(ctx, "tcp", p.addr)
	if err != nil {
		return fmt.Errorf("printer %s unreachable: %w", p.addr, err)
	}
	defer conn.Close()
	deadline := time.Now().Add(p.timeout)
	if dl, ok := ctx.Deadline(); ok && dl.Before(deadline) {
		deadline = dl
	}
	_ = conn.SetWriteDeadline(deadline)
	if p.status && !isSilent(p.addr, time.Now()) {
		if _, err := conn.Write(Wake); err != nil {
			return fmt.Errorf("printer %s: %w", p.addr, err)
		}
		st, err := QueryStatus(ctx, conn, p.statusTimeout)
		switch {
		case err != nil:
			// no back channel: print as before, and do not ask again for a while
			markSilent(p.addr, time.Now())
		case st.Problem() != nil:
			return fmt.Errorf("printer %s: %w", p.addr, st.Problem())
		}
	} else {
		job = append(append([]byte(nil), Wake...), job...)
	}
	for len(job) > 0 {
		n, err := conn.Write(job)
		if err != nil {
			return fmt.Errorf("printer %s: %w", p.addr, err)
		}
		job = job[n:]
	}
	if tc, ok := conn.(*net.TCPConn); ok {
		if err := tc.CloseWrite(); err != nil && !errors.Is(err, net.ErrClosed) {
			return fmt.Errorf("printer %s: %w", p.addr, err)
		}
	}
	return nil
}

// Status asks the printer for its real-time status on a connection of its own (no job, no wake preamble). A printer
// that cannot be reached fails with the dial error; one that does not answer with ErrNoAnswer.
func (p *tcpPrinter) Status(ctx context.Context) (Status, error) {
	if !p.status {
		return Status{}, ErrStatusUnsupported
	}
	d := net.Dialer{Timeout: min(p.timeout, 3*time.Second)}
	conn, err := d.DialContext(ctx, "tcp", p.addr)
	if err != nil {
		return Status{}, fmt.Errorf("printer %s unreachable: %w", p.addr, err)
	}
	defer conn.Close()
	_ = conn.SetWriteDeadline(time.Now().Add(p.statusTimeout * 4))
	st, err := QueryStatus(ctx, conn, p.statusTimeout)
	if err == nil {
		clearSilent(p.addr)
	}
	return st, err
}

type filePrinter struct {
	path    string
	status  bool          // ask the printer for its status around the job (a serial or Bluetooth device file)
	timeout time.Duration // how long the printer has to answer a status query
}

func (p *filePrinter) String() string { return "file:" + p.path }

// Print appends the job to the file (a device file takes it as a stream; a plain file collects jobs).
//
// A serial or Bluetooth device file (a character device, e.g. /dev/cu.RPP210A-1ECB or /dev/rfcomm0) accepts writes
// even when the printer is off or the link is gone: the bytes wait in the OS buffer and the write "succeeds" (F&B
// pilot finding F-P1). So on a character device the printer is asked first (ESC/POS DLE EOT 1, real-time status) and
// must answer within the timeout, its paper sensor (DLE EOT 4) must not say the roll is out, and it is asked again
// after the job, so a printer that died mid-receipt fails the job. A printer that never answers status queries takes
// file:/dev/...?status=0.
func (p *filePrinter) Print(ctx context.Context, job []byte) error {
	if fi, err := os.Stat(p.path); err == nil && fi.Mode()&os.ModeCharDevice != 0 {
		if p.status {
			return p.printChecked(ctx, job)
		}
		job = append(append([]byte(nil), Wake...), job...) // a device, not an archive file
	}
	f, err := os.OpenFile(p.path, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o644)
	if err != nil {
		return fmt.Errorf("printer %s: %w", p.path, err)
	}
	if _, err := f.Write(job); err != nil {
		f.Close()
		return fmt.Errorf("printer %s: %w", p.path, err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("printer %s: %w", p.path, err)
	}
	return nil
}

func (p *filePrinter) printChecked(ctx context.Context, job []byte) error {
	f, err := os.OpenFile(p.path, os.O_RDWR, 0)
	if err != nil {
		return fmt.Errorf("printer %s: %w", p.path, err)
	}
	defer f.Close()
	// raw mode through the raw conn: f.Fd() would switch the file to blocking mode, and Close could no longer end a
	// read that waits for an answer that never comes
	if rc, err := f.SyscallConn(); err == nil {
		var terr error
		if cerr := rc.Control(func(fd uintptr) { terr = rawTTY(fd) }); cerr == nil && terr != nil {
			return fmt.Errorf("printer %s: raw mode: %w", p.path, terr)
		}
	}
	if err := PrintChecked(ctx, f, job, p.timeout); err != nil {
		return fmt.Errorf("printer %s: %w", p.path, err)
	}
	return nil
}

// Status asks a serial or Bluetooth printer (a character device, ?status not off) for its real-time status; a plain
// file has none.
func (p *filePrinter) Status(ctx context.Context) (Status, error) {
	if !p.status {
		return Status{}, ErrStatusUnsupported
	}
	fi, err := os.Stat(p.path)
	if err != nil {
		// a plain file not written yet, or a device that is gone: the next job decides
		return Status{}, fmt.Errorf("printer %s: %w (%v)", p.path, ErrNoAnswer, err)
	}
	if fi.Mode()&os.ModeCharDevice == 0 {
		return Status{}, ErrStatusUnsupported
	}
	f, err := os.OpenFile(p.path, os.O_RDWR, 0)
	if err != nil {
		return Status{}, fmt.Errorf("printer %s: %w", p.path, err)
	}
	defer f.Close()
	if rc, err := f.SyscallConn(); err == nil {
		var terr error
		if cerr := rc.Control(func(fd uintptr) { terr = rawTTY(fd) }); cerr == nil && terr != nil {
			return Status{}, fmt.Errorf("printer %s: raw mode: %w", p.path, terr)
		}
	}
	if _, err := f.Write(Wake); err != nil {
		return Status{}, fmt.Errorf("printer %s: %w", p.path, err)
	}
	return QueryStatus(ctx, f, p.timeout)
}

// PrintChecked sends a job over a two-way printer link: Ready first, the job, then one more status query. A printer
// that stops answering after the bytes went out fails with ErrMayHavePrinted: the receipt may be on paper, so the
// caller must not send it again on its own (a second receipt), only on the cashier's say, as a copy.
func PrintChecked(ctx context.Context, rw io.ReadWriter, job []byte, timeout time.Duration) error {
	if _, err := rw.Write(Wake); err != nil {
		return err
	}
	if err := Ready(ctx, rw, timeout); err != nil {
		return err
	}
	if _, err := rw.Write(job); err != nil {
		return fmt.Errorf("%w: %v", ErrMayHavePrinted, err)
	}
	// still there after the bytes went out: a link that dropped or a printer switched off during the write does not
	// answer (a real-time query is answered at once, so this proves the link, not the paper)
	if _, err := query(ctx, rw, dleEOT1, timeout); err != nil {
		return fmt.Errorf("%w: %v", ErrMayHavePrinted, err)
	}
	return nil
}

// ErrMayHavePrinted is a link that failed during or after the job: part or all of the receipt may be on paper.
var ErrMayHavePrinted = errors.New("printer stopped answering during the receipt; it may have printed, check the paper before printing a copy")

// ESC/POS real-time status queries (DLE EOT n).
var (
	dleEOT1 = []byte{0x10, 0x04, 0x01} // printer status
	dleEOT4 = []byte{0x10, 0x04, 0x04} // paper roll sensor
)

// ErrNoAnswer is a printer that did not answer a status query in time: off, out of range, or the link is gone.
var ErrNoAnswer = errors.New("printer does not answer (off, out of range, or Bluetooth not connected)")

// ErrPaperOut is a printer whose paper sensor says the roll is out.
var ErrPaperOut = errors.New("printer paper is out")

// Ready asks a printer on a two-way link whether it can print: it must answer DLE EOT 1 with a status byte (bits 1
// and 4 set, bit 7 clear) and its paper sensor (DLE EOT 4) must not report the roll out (bits 5 and 6).
func Ready(ctx context.Context, rw io.ReadWriter, timeout time.Duration) error {
	b, err := query(ctx, rw, dleEOT1, timeout)
	if err != nil {
		return err
	}
	if b&0x12 != 0x12 || b&0x80 != 0 {
		return fmt.Errorf("printer answered 0x%02x, not an ESC/POS status: %w", b, ErrNoAnswer)
	}
	if b, err = query(ctx, rw, dleEOT4, timeout); err != nil {
		return err
	}
	if b&0x60 == 0x60 {
		return ErrPaperOut
	}
	return nil
}

// query writes a status query and reads the one-byte answer, giving up after timeout (or when ctx ends).
func query(ctx context.Context, rw io.ReadWriter, q []byte, timeout time.Duration) (byte, error) {
	if _, err := rw.Write(q); err != nil {
		return 0, err
	}
	type res struct {
		b   byte
		err error
	}
	ch := make(chan res, 1)
	go func() {
		var buf [1]byte
		for {
			n, err := rw.Read(buf[:])
			if n == 1 {
				ch <- res{b: buf[0]}
				return
			}
			if err != nil {
				ch <- res{err: err}
				return
			}
		}
	}()
	t := time.NewTimer(timeout)
	defer t.Stop()
	select {
	case r := <-ch:
		if r.err != nil {
			return 0, fmt.Errorf("%w: %v", ErrNoAnswer, r.err)
		}
		return r.b, nil
	case <-t.C:
	case <-ctx.Done():
	}
	// a reader blocked on the device ends when the caller closes it
	return 0, ErrNoAnswer
}

// off reports a query value that turns a check off: 0, false, off or no (any case).
func off(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "0", "false", "off", "no":
		return true
	}
	return false
}

// IsAddr reports whether s looks like a printer address OpenPrinter takes.
func IsAddr(s string) bool { return strings.HasPrefix(s, "tcp://") || strings.HasPrefix(s, "file:") }
