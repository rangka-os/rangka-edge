//go:build darwin

package transport

import "syscall"

const (
	ioctlGet   = syscall.TIOCGETA
	ioctlSet   = syscall.TIOCSETA
	ioctlFlush = syscall.TIOCFLUSH
)

// flushInput drops bytes the device sent before this job (a late status answer of an earlier one).
func flushInput(fd uintptr) error {
	which := int32(1) // FREAD (sys/fcntl.h): the input queue
	return ioctlPtr(fd, ioctlFlush, uintptrOf(&which))
}
