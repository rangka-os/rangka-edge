//go:build darwin

package serial

import "syscall"

const (
	ioctlGet = syscall.TIOCGETA
	ioctlSet = syscall.TIOCSETA
	crtscts  = 0x00030000 // CCTS_OFLOW | CRTS_IFLOW
)

// setSpeed: macOS keeps the rate as a number in c_ispeed and c_ospeed.
func setSpeed(t *syscall.Termios, baud int) error {
	t.Ispeed, t.Ospeed = uint64(baud), uint64(baud)
	return nil
}

func flushInput(fd uintptr) error {
	which := int32(1) // FREAD
	return ioctl(fd, syscall.TIOCFLUSH, unsafePointer(&which))
}
