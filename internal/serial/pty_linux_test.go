//go:build linux

package serial

import (
	"errors"
	"io"
	"os"
	"strconv"
	"syscall"
	"testing"
	"time"
	"unsafe"
)

// openPTY gives a pseudo terminal pair: the test writes to master as a scale would, the port opens the slave.
func openPTY(t *testing.T) (*os.File, string) {
	t.Helper()
	m, err := os.OpenFile("/dev/ptmx", os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		t.Skipf("no pty: %v", err)
	}
	t.Cleanup(func() { m.Close() })
	var unlock int32
	if err := ioctl(m.Fd(), syscall.TIOCSPTLCK, unsafe.Pointer(&unlock)); err != nil {
		t.Skipf("unlockpt: %v", err)
	}
	var n uint32
	if err := ioctl(m.Fd(), syscall.TIOCGPTN, unsafe.Pointer(&n)); err != nil {
		t.Skipf("ptsname: %v", err)
	}
	return m, "/dev/pts/" + strconv.Itoa(int(n))
}

// TestOpenPTY sets 2400 7E1 raw on a pty and reads what the other side wrote, CR and LF unchanged.
func TestOpenPTY(t *testing.T) {
	m, slave := openPTY(t)
	p, err := Open(slave, Config{Baud: 2400, DataBits: 7, Parity: 'E', StopBits: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	f := p.(*os.File)
	var tio syscall.Termios
	if err := ioctl(f.Fd(), ioctlGet, unsafe.Pointer(&tio)); err != nil {
		t.Fatal(err)
	}
	// a pty keeps CS8 without parity whatever is set (TestApply checks those bits)
	if tio.Cflag&cbaud != syscall.B2400 || tio.Lflag&(syscall.ICANON|syscall.ECHO) != 0 || tio.Iflag&syscall.ICRNL != 0 ||
		tio.Oflag&syscall.OPOST != 0 {
		t.Fatalf("termios not applied: %+v", tio)
	}
	if _, err := m.Write([]byte("ST,GS,+  1.234kg\r\n")); err != nil {
		t.Fatal(err)
	}
	got := []byte{}
	deadline := time.Now().Add(3 * time.Second)
	buf := make([]byte, 64)
	for len(got) < 18 && time.Now().Before(deadline) {
		n, err := p.Read(buf)
		got = append(got, buf[:n]...)
		if err != nil && !errors.Is(err, io.EOF) {
			t.Fatal(err)
		}
	}
	if string(got) != "ST,GS,+  1.234kg\r\n" {
		t.Fatalf("read %q", got)
	}
	if _, err := p.Write([]byte("S\r\n")); err != nil {
		t.Fatal(err)
	}
	back := make([]byte, 8)
	n, _ := m.Read(back)
	if string(back[:n]) != "S\r\n" {
		t.Fatalf("master read %q", back[:n])
	}
}

func TestApply(t *testing.T) {
	var tio syscall.Termios
	tio.Cflag = syscall.CS8 | syscall.CSTOPB | crtscts
	if err := apply(&tio, Config{Baud: 4800, DataBits: 7, Parity: 'O', StopBits: 1}); err != nil {
		t.Fatal(err)
	}
	if tio.Cflag&cbaud != syscall.B4800 || tio.Cflag&syscall.CSIZE != syscall.CS7 || tio.Cflag&syscall.PARENB == 0 ||
		tio.Cflag&syscall.PARODD == 0 || tio.Cflag&syscall.CSTOPB != 0 || tio.Cflag&crtscts != 0 {
		t.Fatalf("7O1: cflag %#x", tio.Cflag)
	}
	if err := apply(&tio, Config{Baud: 9600, DataBits: 8, Parity: 'E', StopBits: 2}); err != nil {
		t.Fatal(err)
	}
	if tio.Cflag&cbaud != syscall.B9600 || tio.Cflag&syscall.CSIZE != syscall.CS8 || tio.Cflag&syscall.PARODD != 0 ||
		tio.Cflag&syscall.PARENB == 0 || tio.Cflag&syscall.CSTOPB == 0 {
		t.Fatalf("8E2: cflag %#x", tio.Cflag)
	}
}

func TestOpenNotATTY(t *testing.T) {
	f, _ := os.CreateTemp(t.TempDir(), "x")
	f.Close()
	if _, err := Open(f.Name(), Default); err == nil {
		t.Fatal("a regular file opened as a serial port")
	}
}
