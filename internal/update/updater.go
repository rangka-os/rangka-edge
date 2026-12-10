package update

import (
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"time"
)

// Check outcomes.
const (
	CheckCurrent     = "current"   // nothing newer (or the kernel holds this outlet at its version)
	CheckNotYet      = "available" // newer, signed, but this device is not in the rollout yet
	CheckEligible    = "eligible"  // newer, signed, for this device: Install it
	CheckRefusedHere = "refused"   // newer, but it failed on this device before
)

// Updater checks for and installs releases.
type Updater struct {
	Dir      string // data directory; state in Dir/update
	Exe      string // the running binary
	Current  string // its version
	DeviceID string
	Outlet   string
	Platform string // GOOS/GOARCH, runtime's by default
	Keys     []ed25519.PublicKey
	Fetch    Fetcher
	// Pin, when set (the kernel's config names a version for this outlet), is the only version installed.
	Pin string
	// Preflight checks the downloaded binary (Preflight by default).
	Preflight func(ctx context.Context, bin, want string) error
	Now       func() time.Time
}

func (u *Updater) now() time.Time {
	if u.Now != nil {
		return u.Now()
	}
	return time.Now().UTC()
}

func (u *Updater) platform() string {
	if u.Platform != "" {
		return u.Platform
	}
	return runtime.GOOS + "/" + runtime.GOARCH
}

// note records a check outcome in the state (for status and the heartbeat).
func (u *Updater) note(available string, err error) {
	st, lerr := LoadState(u.Dir)
	if lerr != nil {
		return
	}
	st.CheckedAt, st.Available, st.Error = u.now(), available, ""
	if err != nil {
		st.Error = err.Error()
	}
	_ = SaveState(u.Dir, st)
}

// Check fetches and verifies the manifest at manifestURL and says what it means for this device.
func (u *Updater) Check(ctx context.Context, manifestURL string) (Manifest, string, error) {
	m, outcome, err := u.check(ctx, manifestURL)
	avail := ""
	if outcome == CheckEligible || outcome == CheckNotYet {
		avail = m.Version
	}
	u.note(avail, err)
	return m, outcome, err
}

func (u *Updater) check(ctx context.Context, manifestURL string) (Manifest, string, error) {
	if len(u.Keys) == 0 {
		return Manifest{}, "", ErrNoKey
	}
	data, err := u.Fetch.Manifest(ctx, manifestURL)
	if err != nil {
		return Manifest{}, "", err
	}
	m, err := Verify(data, u.Keys)
	if err != nil {
		return Manifest{}, "", err
	}
	newer, err := Newer(m.Version, u.Current)
	if err != nil {
		return m, "", err
	}
	if !newer {
		return m, CheckCurrent, nil
	}
	st, err := LoadState(u.Dir)
	if err != nil {
		return m, "", err
	}
	if why, ok := st.Refused[canon(m.Version)]; ok {
		return m, CheckRefusedHere, fmt.Errorf("update: %s failed on this device before (%s)", m.Version, why)
	}
	if u.Pin != "" && !sameVersion(u.Pin, m.Version) {
		return m, CheckCurrent, nil
	}
	if !m.Eligible(u.DeviceID, u.Outlet) {
		return m, CheckNotYet, nil
	}
	if _, ok := m.Artifacts[u.platform()]; !ok {
		return m, "", fmt.Errorf("update: release %s has no binary for %s", m.Version, u.platform())
	}
	return m, CheckEligible, nil
}

// Install downloads, verifies, preflights and swaps in the release; after it the caller restarts the agent.
func (u *Updater) Install(ctx context.Context, manifestURL string, m Manifest) error {
	err := u.install(ctx, manifestURL, m)
	if err != nil {
		u.note(m.Version, err)
	}
	return err
}

func (u *Updater) install(ctx context.Context, manifestURL string, m Manifest) error {
	a, ok := m.Artifacts[u.platform()]
	if !ok {
		return fmt.Errorf("update: release %s has no binary for %s", m.Version, u.platform())
	}
	src, err := Resolve(manifestURL, a.URL)
	if err != nil {
		return err
	}
	name := "rangka-edge"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	work := filepath.Join(u.Dir, "update", "download")
	_ = os.RemoveAll(work)
	defer os.RemoveAll(work)
	bin := filepath.Join(work, name)
	if err := u.Fetch.Download(ctx, src, a, bin); err != nil {
		return err
	}
	pre := u.Preflight
	if pre == nil {
		pre = Preflight
	}
	if err := pre(ctx, bin, m.Version); err != nil {
		u.refuse(m.Version, err.Error())
		return err
	}
	st, err := LoadState(u.Dir)
	if err != nil {
		return err
	}
	if st.State == StateInstalled {
		return errors.New("update: an installed version has not committed yet; restart the agent first")
	}
	prev, err := Swap(u.Exe, bin)
	if err != nil {
		return err
	}
	st.State, st.From, st.To, st.Exe, st.Previous = StateInstalled, u.Current, m.Version, u.Exe, prev
	st.InstalledAt, st.Boots, st.Error, st.Available = u.now(), 0, "", ""
	if err := SaveState(u.Dir, st); err != nil {
		// without the state the new binary would never commit or roll back: undo
		if rerr := Restore(u.Exe, prev); rerr != nil {
			return fmt.Errorf("update: %v; restoring the previous binary failed too: %v", err, rerr)
		}
		return err
	}
	return nil
}

func (u *Updater) refuse(version, why string) {
	st, err := LoadState(u.Dir)
	if err != nil {
		return
	}
	if st.Refused == nil {
		st.Refused = map[string]string{}
	}
	st.Refused[canon(version)] = why
	_ = SaveState(u.Dir, st)
}

func canon(v string) string {
	if p, err := ParseVersion(v); err == nil {
		s := fmt.Sprintf("%d.%d.%d", p.Major, p.Minor, p.Patch)
		for i, id := range p.Pre {
			if i == 0 {
				s += "-" + id
			} else {
				s += "." + id
			}
		}
		return s
	}
	return v
}

func sameVersion(a, b string) bool { return canon(a) == canon(b) }

// Trial is a start of a freshly installed version: Commit once it is healthy, Fail if it cannot run.
type Trial struct {
	dir string
	st  State
}

// MaxBoots is how many starts a new version gets without committing: the second start without a commit means the
// first one crashed or was killed, so it rolls back.
const MaxBoots = 1

// Boot is the first thing serve and run do. It finishes an install's bookkeeping:
//   - running the version just installed: counts the start and answers a Trial (or, past MaxBoots, restores the
//     previous binary, refuses the version and answers restart true: the caller starts the restored binary);
//   - running the version it replaced (someone put it back by hand): the install is marked rolled back and refused;
//   - otherwise leftovers of an earlier update (.old, .failed) are removed.
func Boot(dir, exe, current string) (*Trial, bool, error) {
	st, err := LoadState(dir)
	if err != nil {
		return nil, false, err
	}
	switch st.State {
	case StateInstalled:
		switch {
		case sameVersion(current, st.To):
			st.Boots++
			if st.Boots > MaxBoots {
				t := &Trial{dir: dir, st: st}
				if err := t.Fail("it stopped before it was healthy for a minute (crash or kill)"); err != nil {
					return nil, false, err
				}
				return nil, true, nil
			}
			if err := SaveState(dir, st); err != nil {
				return nil, false, err
			}
			return &Trial{dir: dir, st: st}, false, nil
		case sameVersion(current, st.From):
			st.State = StateRolledBack
			if st.Refused == nil {
				st.Refused = map[string]string{}
			}
			st.Refused[canon(st.To)] = "the previous version was started again"
			return nil, false, SaveState(dir, st)
		}
	case StateCommitted, StateRolledBack:
		for _, p := range []string{oldPath(exe), exe + ".failed"} {
			_ = os.Remove(p)
		}
	}
	return nil, false, nil
}

// Version is the version on trial.
func (t *Trial) Version() string { return t.st.To }

// Commit marks the version good and removes the previous binary.
func (t *Trial) Commit() error {
	t.st.State, t.st.Boots, t.st.Error = StateCommitted, 0, ""
	if err := SaveState(t.dir, t.st); err != nil {
		return err
	}
	if t.st.Previous != "" {
		_ = os.Remove(t.st.Previous) // on Windows the old process may still hold it: Boot removes it next time
	}
	return nil
}

// Pause undoes this start's count: the agent was stopped on purpose before the health window, so the next start is
// a fresh trial rather than a sign of a crash.
func (t *Trial) Pause() error {
	if t.st.Boots > 0 {
		t.st.Boots--
	}
	return SaveState(t.dir, t.st)
}

// Fail restores the previous binary and refuses this version; the caller then starts the restored binary.
func (t *Trial) Fail(why string) error {
	if err := Restore(t.st.Exe, t.st.Previous); err != nil {
		t.st.Error = err.Error()
		_ = SaveState(t.dir, t.st)
		return err
	}
	if t.st.Refused == nil {
		t.st.Refused = map[string]string{}
	}
	t.st.Refused[canon(t.st.To)] = why
	t.st.State, t.st.Error = StateRolledBack, why
	return SaveState(t.dir, t.st)
}

// RollBack undoes the last install by hand (rangka-edge update rollback), committed or not, while the previous
// binary is still there.
func RollBack(dir string) (State, error) {
	st, err := LoadState(dir)
	if err != nil {
		return st, err
	}
	if st.State != StateInstalled && st.State != StateCommitted || st.Previous == "" {
		return st, errors.New("update: nothing to roll back")
	}
	t := &Trial{dir: dir, st: st}
	if err := t.Fail("rolled back by hand"); err != nil {
		return st, err
	}
	return t.st, nil
}
