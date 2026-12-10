package update

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"
)

// States of State.State.
const (
	StateNone       = ""
	StateInstalled  = "installed"   // the new binary is in place and has not proved itself yet
	StateCommitted  = "committed"   // the new binary ran healthy; the old one is gone
	StateRolledBack = "rolled_back" // the new binary failed; the old one is back
)

// State is <dir>/update/state.json.
type State struct {
	State       string            `json:"state"`
	From        string            `json:"from,omitempty"`
	To          string            `json:"to,omitempty"`
	Exe         string            `json:"exe,omitempty"`      // the binary that was replaced
	Previous    string            `json:"previous,omitempty"` // where the replaced binary waits (exe + ".old")
	InstalledAt time.Time         `json:"installed_at,omitempty"`
	Boots       int               `json:"boots,omitempty"`   // starts of To without a commit
	Refused     map[string]string `json:"refused,omitempty"` // version -> why it is never tried again here
	Error       string            `json:"error,omitempty"`   // the last check's or install's error
	CheckedAt   time.Time         `json:"checked_at,omitempty"`
	Available   string            `json:"available,omitempty"` // the newest signed version seen that is not installed
}

func statePath(dir string) string { return filepath.Join(dir, "update", "state.json") }

// LoadState reads the state; a missing file is the zero state.
func LoadState(dir string) (State, error) {
	var s State
	b, err := os.ReadFile(statePath(dir))
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return s, err
	}
	err = json.Unmarshal(b, &s)
	return s, err
}

// SaveState writes the state through a temporary file, fsynced and renamed.
func SaveState(dir string, s State) error {
	p := statePath(dir)
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	return writeFileSync(p, append(b, '\n'), 0o600)
}

func writeFileSync(p string, b []byte, mode os.FileMode) error {
	tmp := p + ".tmp"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, mode)
	if err != nil {
		return err
	}
	if _, err := f.Write(b); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp, p); err != nil {
		return err
	}
	syncDir(filepath.Dir(p))
	return nil
}

// syncDir makes a rename durable where the OS allows fsync on a directory (not Windows).
func syncDir(dir string) {
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		d.Close()
	}
}
