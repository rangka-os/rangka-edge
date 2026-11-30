//go:build darwin || linux

package transport

import (
	"syscall"
	"unsafe"
)

func ioctlPtr(fd, req, arg uintptr) error {
	if _, _, e := syscall.Syscall(syscall.SYS_IOCTL, fd, req, arg); e != 0 {
		return e
	}
	return nil
}

func uintptrOf[T any](p *T) uintptr { return uintptr(unsafe.Pointer(p)) }

// rawTTY puts a serial or Bluetooth device file in raw mode (cfmakeraw): no line editing, so a one-byte status answer
// is readable at once instead of waiting for a newline, and no output processing, so ESC/POS bytes go out unchanged
// (a cooked tty turns LF into CR LF). Then it drops input left from before. A device that is not a tty is left as is.
func rawTTY(fd uintptr) error {
	var t syscall.Termios
	if err := ioctlPtr(fd, ioctlGet, uintptrOf(&t)); err != nil {
		return nil // not a terminal device (a printer class device such as /dev/usb/lp0): nothing to set
	}
	t.Iflag &^= syscall.IGNBRK | syscall.BRKINT | syscall.PARMRK | syscall.ISTRIP | syscall.INLCR | syscall.IGNCR |
		syscall.ICRNL | syscall.IXON | syscall.IXOFF
	t.Oflag &^= syscall.OPOST
	t.Lflag &^= syscall.ECHO | syscall.ECHONL | syscall.ICANON | syscall.ISIG | syscall.IEXTEN
	t.Cflag &^= syscall.CSIZE | syscall.PARENB
	t.Cflag |= syscall.CS8 | syscall.CREAD | syscall.CLOCAL
	t.Cc[syscall.VMIN] = 1
	t.Cc[syscall.VTIME] = 0
	if err := ioctlPtr(fd, ioctlSet, uintptrOf(&t)); err != nil {
		return err
	}
	return flushInput(fd)
}
