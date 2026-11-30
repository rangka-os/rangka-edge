//go:build !darwin && !linux

package transport

// rawTTY is a no-op where device files are not POSIX terminals (Windows COM ports are not opened through file:).
func rawTTY(uintptr) error { return nil }
