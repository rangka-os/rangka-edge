//go:build windows

package update

import (
	"os"
	"os/exec"
)

// Restart starts exe with the same arguments and exits this process (Windows has no exec in place). A service
// wrapper that restarts a stopped agent sees it exit with 0.
func Restart(exe string, args []string) error {
	cmd := exec.Command(exe, args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := cmd.Start(); err != nil {
		return err
	}
	os.Exit(0)
	return nil
}
