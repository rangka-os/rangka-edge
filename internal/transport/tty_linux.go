//go:build linux

package transport

import "syscall"

const (
	ioctlGet = syscall.TCGETS
	ioctlSet = syscall.TCSETS
)

// flushInput drops bytes the device sent before this job (a late status answer of an earlier one): TCFLSH TCIFLUSH.
func flushInput(fd uintptr) error {
	_, _, e := syscall.Syscall(syscall.SYS_IOCTL, fd, syscall.TCFLSH, 0)
	if e != 0 {
		return e
	}
	return nil
}
