//go:build windows

package queue

import (
	"errors"
	"os"

	"golang.org/x/sys/windows"
)

const lockSupported = true

// lockFile takes an exclusive, non-blocking lock on the first byte of f (LockFileEx). Windows releases it when the
// handle is closed, or when the process ends, as flock does on unix.
func lockFile(f *os.File) error {
	ol := new(windows.Overlapped)
	err := windows.LockFileEx(windows.Handle(f.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, ol)
	if errors.Is(err, windows.ERROR_LOCK_VIOLATION) || errors.Is(err, windows.ERROR_IO_PENDING) {
		return ErrLocked
	}
	return err
}
