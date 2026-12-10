//go:build linux

package serial

import (
	"fmt"
	"syscall"
)

const (
	ioctlGet = syscall.TCGETS
	ioctlSet = syscall.TCSETS
	cbaud    = 0o010017   // CBAUD of asm-generic/termbits.h (same on every Linux architecture Go builds for but ppc, alpha)
	crtscts  = 0x80000000 // CRTSCTS
)

var speeds = map[int]uint32{1200: syscall.B1200, 2400: syscall.B2400, 4800: syscall.B4800, 9600: syscall.B9600,
	19200: syscall.B19200, 38400: syscall.B38400, 57600: syscall.B57600, 115200: syscall.B115200}

func setSpeed(t *syscall.Termios, baud int) error {
	s, ok := speeds[baud]
	if !ok {
		return fmt.Errorf("baud %d not supported", baud)
	}
	t.Cflag = t.Cflag&^cbaud | s
	t.Ispeed, t.Ospeed = s, s
	return nil
}

// flushInput is TCFLSH TCIFLUSH: input that arrived before the port was set up is dropped.
func flushInput(fd uintptr) error {
	if _, _, e := syscall.Syscall(syscall.SYS_IOCTL, fd, tcflsh, 0); e != 0 {
		return e
	}
	return nil
}
