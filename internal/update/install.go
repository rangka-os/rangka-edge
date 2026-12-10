package update

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// Preflight runs `<bin> version` and wants want back: a binary that does not start on this computer, or that is not
// the version the manifest promised, is never swapped in.
func Preflight(ctx context.Context, bin, want string) error {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, bin, "version").Output()
	if err != nil {
		return fmt.Errorf("update: new binary does not run here: %w", err)
	}
	got := strings.TrimSpace(string(out))
	g, err1 := ParseVersion(got)
	w, err2 := ParseVersion(want)
	if err1 != nil || err2 != nil || g.Compare(w) != 0 {
		return fmt.Errorf("update: new binary says it is %q, the manifest says %q", got, want)
	}
	return nil
}

// oldPath is where the replaced binary waits until the new one commits.
func oldPath(exe string) string { return exe + ".old" }

// Swap puts newBin in exe's place: newBin is copied next to exe (same directory, so the renames below stay on one
// file system), exe is renamed to exe.old and the copy to exe. If the second rename fails the first is undone. The
// copy keeps exe's permission bits.
func Swap(exe, newBin string) (string, error) {
	st, err := os.Stat(exe)
	if err != nil {
		return "", err
	}
	staged := exe + ".new"
	if err := copyFile(newBin, staged, st.Mode().Perm()|0o100); err != nil {
		os.Remove(staged)
		return "", err
	}
	old := oldPath(exe)
	_ = os.Remove(old) // a leftover of an earlier update (on Windows it is free once that process has exited)
	if err := os.Rename(exe, old); err != nil {
		os.Remove(staged)
		return "", fmt.Errorf("update: cannot move the running binary aside: %w", err)
	}
	if err := os.Rename(staged, exe); err != nil {
		if rerr := os.Rename(old, exe); rerr != nil {
			return "", fmt.Errorf("update: %v, and putting the old binary back failed: %v", err, rerr)
		}
		os.Remove(staged)
		return "", fmt.Errorf("update: cannot put the new binary in place: %w", err)
	}
	syncDir(filepath.Dir(exe))
	return old, nil
}

// Restore puts the previous binary back: exe (the failed one) moves to exe.failed, previous to exe.
func Restore(exe, previous string) error {
	if _, err := os.Stat(previous); err != nil {
		return fmt.Errorf("update: no previous binary to go back to: %w", err)
	}
	failed := exe + ".failed"
	_ = os.Remove(failed)
	if err := os.Rename(exe, failed); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("update: cannot move the failed binary aside: %w", err)
	}
	if err := os.Rename(previous, exe); err != nil {
		_ = os.Rename(failed, exe)
		return fmt.Errorf("update: cannot put the previous binary back: %w", err)
	}
	syncDir(filepath.Dir(exe))
	return nil
}

func copyFile(src, dst string, mode os.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, mode)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	if err := out.Sync(); err != nil {
		out.Close()
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	return os.Chmod(dst, mode)
}
