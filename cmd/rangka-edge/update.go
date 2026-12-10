package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/rangka-os/rangka-edge/internal/edgesync"
	"github.com/rangka-os/rangka-edge/internal/refdata"
	"github.com/rangka-os/rangka-edge/internal/update"
)

// Self-update (rangka-edge#9). serve and run start through withUpdate, which finishes or undoes the last install,
// and check for releases in the background; `rangka-edge update` does the same by hand.

// healthWindow is how long a freshly installed version must stay up before it commits.
var healthWindow = time.Minute

// updateConfig is <dir>/update.json.
type updateConfig struct {
	ManifestURL string `json:"manifest_url"`
	Auto        *bool  `json:"auto"`        // check and install in serve and run (default true)
	CheckHours  int    `json:"check_hours"` // how often (default 6)
}

// updateSource answers where releases come from and whether serve and run install them by themselves: --update-url,
// else update.json, else the kernel's config (update: {manifest_url, version}, version pinning this outlet), else the
// URL built into a release build. pin is the version the kernel holds this outlet at ("" any newest).
func updateSource(dir, flagURL string, ref *refdata.Store) (url, pin string, auto bool, every time.Duration, err error) {
	auto, every = true, 6*time.Hour
	var uc updateConfig
	b, rerr := os.ReadFile(filepath.Join(dir, "update.json"))
	if rerr == nil {
		if err := json.Unmarshal(b, &uc); err != nil {
			return "", "", false, 0, fmt.Errorf("update.json: %v", err)
		}
		if uc.Auto != nil {
			auto = *uc.Auto
		}
		if uc.CheckHours > 0 {
			every = time.Duration(uc.CheckHours) * time.Hour
		}
	} else if !errors.Is(rerr, os.ErrNotExist) {
		return "", "", false, 0, rerr
	}
	var kc struct {
		Update struct {
			ManifestURL string `json:"manifest_url"`
			Version     string `json:"version"`
		} `json:"update"`
	}
	if ref != nil {
		if raw, err := ref.Config(); err == nil && raw != nil {
			_ = json.Unmarshal(raw, &kc)
		}
	}
	pin = kc.Update.Version
	for _, u := range []string{flagURL, uc.ManifestURL, kc.Update.ManifestURL, update.DefaultManifestURL} {
		if u != "" {
			return u, pin, auto, every, nil
		}
	}
	return "", pin, false, every, nil
}

// exePath finds the running binary (a variable so tests point it at a stand-in file).
var exePath = runningExe

// runningExe is the running binary, resolved through symlinks (an update replaces the file the link points at).
func runningExe() (string, error) {
	p, err := os.Executable()
	if err != nil {
		return "", err
	}
	if r, err := filepath.EvalSymlinks(p); err == nil {
		p = r
	}
	return p, nil
}

var restartMu sync.Mutex
var restartExe string

// requestRestart makes main start exe again with the same arguments once the command has returned (and closed the
// queue and the listener).
func requestRestart(exe string) {
	restartMu.Lock()
	restartExe = exe
	restartMu.Unlock()
}

func takeRestart() string {
	restartMu.Lock()
	defer restartMu.Unlock()
	e := restartExe
	restartExe = ""
	return e
}

// withUpdate wraps serve and run: before them, update.Boot (a crash-looping new version is rolled back and the old
// one restarted); during them, the trial of a new version commits after healthWindow; if they exit with an error
// before that, the previous binary comes back.
func (c *cli) withUpdate(inner func([]string) int) func([]string) int {
	return func(args []string) int {
		dir, err := dataDir(*c.dirFlag)
		if err != nil {
			return inner(args)
		}
		exe, err := exePath()
		if err != nil {
			return inner(args)
		}
		c.exe = exe
		trial, restart, err := update.Boot(dir, exe, Version)
		if err != nil {
			fmt.Fprintf(c.stderr, "update: %v\n", err)
		}
		if restart {
			fmt.Fprintln(c.stderr, "update: the new version did not stay up; the previous one is back and starts now")
			requestRestart(exe)
			return 0
		}
		if trial == nil {
			return inner(args)
		}
		fmt.Fprintf(c.stderr, "update: running %s on trial; it commits after %s up\n", trial.Version(), healthWindow)
		var mu sync.Mutex
		committed, finished := false, false
		timer := time.AfterFunc(healthWindow, func() {
			mu.Lock()
			defer mu.Unlock()
			if finished {
				return
			}
			if err := trial.Commit(); err != nil {
				fmt.Fprintf(c.stderr, "update: commit: %v\n", err)
				return
			}
			committed = true
			fmt.Fprintf(c.stderr, "update: %s committed\n", trial.Version())
		})
		code := inner(args)
		timer.Stop()
		mu.Lock()
		finished = true
		ok := committed
		mu.Unlock()
		switch {
		case ok:
		case code != 0:
			if err := trial.Fail(fmt.Sprintf("exited with code %d before it was up for %s", code, healthWindow)); err != nil {
				fmt.Fprintf(c.stderr, "update: rollback: %v\n", err)
				return code
			}
			fmt.Fprintf(c.stderr, "update: %s failed; the previous version is back and starts now\n", trial.Version())
			requestRestart(exe)
		default:
			// stopped on purpose before the window: the next start is a fresh trial, not a crash
			if err := trial.Pause(); err != nil {
				fmt.Fprintf(c.stderr, "update: %v\n", err)
			}
		}
		return code
	}
}

// autoUpdate checks for a release at start (after the health window, so a version on trial commits first) and then
// every so often; once one is installed it asks for a restart and calls stop.
func (c *cli) autoUpdate(ctx context.Context, dir string, d device, ref *refdata.Store, flagURL string, logf func(string, ...any), stop func()) {
	keys, err := update.Keys()
	if err != nil || c.exe == "" {
		return // a development build (no release key) or a binary that cannot find itself never updates
	}
	wait := healthWindow + 30*time.Second
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		url, pin, auto, every, err := updateSource(dir, flagURL, ref)
		wait = every
		if err != nil {
			logf("update: %v", err)
			continue
		}
		if !auto || url == "" {
			continue
		}
		u := &update.Updater{Dir: dir, Exe: c.exe, Current: Version, DeviceID: d.DeviceID, Outlet: d.Outlet, Keys: keys, Pin: pin}
		cctx, cancel := context.WithTimeout(ctx, 30*time.Minute)
		m, outcome, err := u.Check(cctx, url)
		if err == nil && outcome == update.CheckEligible {
			logf("update: installing %s", m.Version)
			if err = u.Install(cctx, url, m); err == nil {
				cancel()
				logf("update: %s installed; restarting", m.Version)
				requestRestart(c.exe)
				stop()
				return
			}
		}
		cancel()
		if err != nil {
			logf("update: %v", err)
		}
	}
}

// updateHeartbeat is the heartbeat's update field.
func updateHeartbeat(dir string) *edgesync.UpdateStatus {
	st, err := update.LoadState(dir)
	if err != nil || (st.State == "" && st.CheckedAt.IsZero()) {
		return nil
	}
	out := &edgesync.UpdateStatus{Error: st.Error}
	if !st.CheckedAt.IsZero() {
		t := st.CheckedAt
		out.CheckedAt = &t
	}
	switch {
	case st.State == update.StateInstalled:
		out.State, out.Version = st.State, st.To
	case st.Error != "":
		out.State = "error"
	case st.Available != "":
		out.State, out.Version = "available", st.Available
	case st.State == update.StateRolledBack:
		out.State, out.Version = st.State, st.To
	default:
		out.State, out.Version = "current", Version
	}
	return out
}

// updateCmd is `rangka-edge update [status|check|apply|rollback]`.
func (c *cli) updateCmd() func([]string) int {
	manifest := c.fs.String("manifest", "", "manifest URL or file (default: update.json, the kernel's config or the built-in URL)")
	asJSON := c.fs.Bool("json", false, "status: print the state as JSON")
	return func(args []string) int {
		sub := "status"
		if len(args) > 0 {
			var err error
			sub = args[0]
			if args, err = parseInterleaved(c.fs, args[1:]); err != nil {
				return 2
			}
		}
		if len(args) > 0 {
			return c.usage("unexpected %q", args[0])
		}
		dir, err := dataDir(*c.dirFlag)
		if err != nil {
			return c.fail("%v", err)
		}
		switch sub {
		case "status":
			st, err := update.LoadState(dir)
			if err != nil {
				return c.fail("%v", err)
			}
			if *asJSON {
				b, _ := json.Marshal(map[string]any{"version": Version, "state": st})
				fmt.Fprintln(c.stdout, string(b))
				return 0
			}
			fmt.Fprintf(c.stdout, "version: %s\n", Version)
			if _, err := update.Keys(); err != nil {
				fmt.Fprintln(c.stdout, "release key: none (this build never updates itself)")
			}
			if st.State != "" {
				fmt.Fprintf(c.stdout, "last install: %s %s -> %s\n", st.State, st.From, st.To)
			}
			if st.Available != "" {
				fmt.Fprintf(c.stdout, "available: %s\n", st.Available)
			}
			if !st.CheckedAt.IsZero() {
				fmt.Fprintf(c.stdout, "checked: %s\n", st.CheckedAt.Format(time.RFC3339))
			}
			if st.Error != "" {
				fmt.Fprintf(c.stdout, "error: %s\n", st.Error)
			}
			for v, why := range st.Refused {
				fmt.Fprintf(c.stdout, "refused: %s (%s)\n", v, why)
			}
			return 0
		case "rollback":
			st, err := update.RollBack(dir)
			if err != nil {
				return c.fail("%v", err)
			}
			fmt.Fprintf(c.stdout, "rolled back to %s; restart rangka-edge\n", st.From)
			return 0
		case "check", "apply":
		default:
			return c.usage("unknown subcommand %q (status, check, apply, rollback)", sub)
		}
		keys, err := update.Keys()
		if err != nil {
			return c.fail("%v", err)
		}
		ref, _ := refdata.Open(dir)
		url, pin, _, _, err := updateSource(dir, *manifest, ref)
		if err != nil {
			return c.fail("%v", err)
		}
		if url == "" {
			return c.usage("no manifest: pass --manifest or set manifest_url in %s", filepath.Join(dir, "update.json"))
		}
		exe, err := exePath()
		if err != nil {
			return c.fail("%v", err)
		}
		d, _ := loadDevice(dir) // an unregistered device takes releases rolled out to everyone
		u := &update.Updater{Dir: dir, Exe: exe, Current: Version, DeviceID: d.DeviceID, Outlet: d.Outlet, Keys: keys, Pin: pin}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
		defer cancel()
		m, outcome, err := u.Check(ctx, url)
		if err != nil {
			return c.fail("%v", err)
		}
		switch outcome {
		case update.CheckCurrent:
			fmt.Fprintf(c.stdout, "up to date (%s; newest signed release %s)\n", Version, m.Version)
			return 0
		case update.CheckNotYet:
			fmt.Fprintf(c.stdout, "%s is out, not yet for this device (staged rollout)\n", m.Version)
			return 0
		}
		if sub == "check" {
			fmt.Fprintf(c.stdout, "%s available (running %s)\n", m.Version, Version)
			return 0
		}
		if err := u.Install(ctx, url, m); err != nil {
			return c.fail("%v", err)
		}
		fmt.Fprintf(c.stdout, "installed %s; restart rangka-edge serve (or run): it commits after %s up, or the previous version comes back\n", m.Version, healthWindow)
		return 0
	}
}
