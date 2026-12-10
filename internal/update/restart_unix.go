//go:build !windows

package update

import (
	"os"
	"syscall"
)

// Restart replaces this process with exe and the same arguments (same PID, so a service manager keeps tracking
// it). It returns only on failure.
func Restart(exe string, args []string) error {
	return syscall.Exec(exe, append([]string{exe}, args...), os.Environ())
}
