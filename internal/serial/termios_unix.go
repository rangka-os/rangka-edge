//go:build darwin || linux

package serial

import (
	"fmt"
	"os"
	"syscall"
	"unsafe"
)

func ioctl(fd, req uintptr, arg unsafe.Pointer) error {
	if _, _, e := syscall.Syscall(syscall.SYS_IOCTL, fd, req, uintptr(arg)); e != 0 {
		return e
	}
	return nil
}

// open opens the device without making it the controlling terminal, sets raw mode (no echo, no line editing, no
// CR/LF translation, no flow control) with the line setting, and drops input that arrived before.
func open(path string, c Config) (Port, error) {
	f, err := os.OpenFile(path, os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		return nil, err
	}
	if err := configure(f.Fd(), c); err != nil {
		f.Close()
		return nil, fmt.Errorf("serial %s: %w", path, err)
	}
	return f, nil
}

func configure(fd uintptr, c Config) error {
	var t syscall.Termios
	if err := ioctl(fd, ioctlGet, unsafe.Pointer(&t)); err != nil {
		return fmt.Errorf("not a serial port: %w", err)
	}
	if err := apply(&t, c); err != nil {
		return err
	}
	if err := ioctl(fd, ioctlSet, unsafe.Pointer(&t)); err != nil {
		return err
	}
	return flushInput(fd)
}

// apply sets raw mode and the line setting on t.
func apply(t *syscall.Termios, c Config) error {
	t.Iflag &^= syscall.IGNBRK | syscall.BRKINT | syscall.PARMRK | syscall.ISTRIP | syscall.INLCR | syscall.IGNCR |
		syscall.ICRNL | syscall.IXON | syscall.IXOFF | syscall.IXANY | syscall.INPCK
	t.Oflag &^= syscall.OPOST
	t.Lflag &^= syscall.ECHO | syscall.ECHONL | syscall.ICANON | syscall.ISIG | syscall.IEXTEN
	t.Cflag &^= syscall.CSIZE | syscall.PARENB | syscall.PARODD | syscall.CSTOPB | crtscts
	t.Cflag |= syscall.CREAD | syscall.CLOCAL
	if c.DataBits == 7 {
		t.Cflag |= syscall.CS7
	} else {
		t.Cflag |= syscall.CS8
	}
	switch c.Parity {
	case 'E':
		t.Cflag |= syscall.PARENB
	case 'O':
		t.Cflag |= syscall.PARENB | syscall.PARODD
	}
	if c.StopBits == 2 {
		t.Cflag |= syscall.CSTOPB
	}
	// a read waits at most 100 ms for the first byte, so a reader can notice a closed or unplugged port
	t.Cc[syscall.VMIN] = 0
	t.Cc[syscall.VTIME] = 1
	return setSpeed(t, c.Baud)
}
