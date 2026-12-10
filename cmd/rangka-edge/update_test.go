package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"os"
	osexec "os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/rangka-os/rangka-edge/internal/update"
)

// fakeInstall leaves dir as an update would: exe is the new binary (Version), exe.old the previous one.
func fakeInstall(t *testing.T, boots int) (dir, exe string) {
	t.Helper()
	dir = t.TempDir()
	exe = filepath.Join(dir, "bin", "rangka-edge")
	os.MkdirAll(filepath.Dir(exe), 0o755)
	os.WriteFile(exe, []byte("new"), 0o755)
	os.WriteFile(exe+".old", []byte("old"), 0o755)
	if err := update.SaveState(dir, update.State{State: update.StateInstalled, From: "0.0.0-old", To: Version, Exe: exe,
		Previous: exe + ".old", Boots: boots}); err != nil {
		t.Fatal(err)
	}
	old := exePath
	exePath = func() (string, error) { return exe, nil }
	t.Cleanup(func() { exePath = old; takeRestart() })
	return dir, exe
}

func trialCLI(dir string) *cli {
	return &cli{stdout: os.Stdout, stderr: os.Stderr, dirFlag: &dir}
}

func TestWithUpdateRollsBackAFailedStart(t *testing.T) {
	dir, exe := fakeInstall(t, 0)
	code := trialCLI(dir).withUpdate(func([]string) int { return 1 })(nil)
	if code != 1 {
		t.Fatalf("code %d", code)
	}
	if b, _ := os.ReadFile(exe); string(b) != "old" {
		t.Fatalf("exe is %q", b)
	}
	if r := takeRestart(); r != exe {
		t.Fatalf("restart %q", r)
	}
	st, _ := update.LoadState(dir)
	if st.State != update.StateRolledBack || !strings.Contains(st.Refused[Version], "code 1") {
		t.Fatalf("state %+v", st)
	}
}

func TestWithUpdateCommitsWhenHealthy(t *testing.T) {
	old := healthWindow
	healthWindow = 50 * time.Millisecond
	defer func() { healthWindow = old }()
	dir, exe := fakeInstall(t, 0)
	code := trialCLI(dir).withUpdate(func([]string) int { time.Sleep(300 * time.Millisecond); return 1 })(nil)
	if code != 1 {
		t.Fatalf("code %d", code)
	}
	if b, _ := os.ReadFile(exe); string(b) != "new" {
		t.Fatalf("exe is %q", b)
	}
	if _, err := os.Stat(exe + ".old"); !os.IsNotExist(err) {
		t.Fatal("old kept after commit")
	}
	if st, _ := update.LoadState(dir); st.State != update.StateCommitted {
		t.Fatalf("state %+v", st)
	}
	if r := takeRestart(); r != "" {
		t.Fatalf("restart after commit: %q", r)
	}
}

func TestWithUpdateStopBeforeWindowIsNotACrash(t *testing.T) {
	dir, _ := fakeInstall(t, 0)
	trialCLI(dir).withUpdate(func([]string) int { return 0 })(nil)
	if st, _ := update.LoadState(dir); st.State != update.StateInstalled || st.Boots != 0 {
		t.Fatalf("state %+v", st)
	}
}

func TestWithUpdateCrashLoopRestartsPrevious(t *testing.T) {
	dir, exe := fakeInstall(t, 1) // started once already, never committed
	ran := false
	if code := trialCLI(dir).withUpdate(func([]string) int { ran = true; return 0 })(nil); code != 0 || ran {
		t.Fatalf("code %d ran %v", code, ran)
	}
	if b, _ := os.ReadFile(exe); string(b) != "old" {
		t.Fatalf("exe is %q", b)
	}
	if r := takeRestart(); r != exe {
		t.Fatalf("restart %q", r)
	}
}

func TestUpdateSource(t *testing.T) {
	dir := t.TempDir()
	if u, _, auto, _, err := updateSource(dir, "", nil); err != nil || u != update.DefaultManifestURL || auto != (u != "") {
		t.Fatalf("default: %q %v %v", u, auto, err)
	}
	ref := writeConfig(t, dir, `{"version":"cfg_1","update":{"manifest_url":"https://kernel.example/m.json","version":"1.4.0"}}`)
	if u, pin, _, _, _ := updateSource(dir, "", ref); u != "https://kernel.example/m.json" || pin != "1.4.0" {
		t.Fatalf("kernel: %q %q", u, pin)
	}
	os.WriteFile(filepath.Join(dir, "update.json"), []byte(`{"manifest_url":"file:///media/usb/manifest.json","auto":false,"check_hours":1}`), 0o600)
	if u, pin, auto, every, _ := updateSource(dir, "", ref); u != "file:///media/usb/manifest.json" || pin != "1.4.0" || auto || every != time.Hour {
		t.Fatalf("update.json: %q %q %v %v", u, pin, auto, every)
	}
	if u, _, _, _, _ := updateSource(dir, "https://flag.example/m.json", ref); u != "https://flag.example/m.json" {
		t.Fatalf("flag: %q", u)
	}
}

// TestSelfUpdateEndToEnd builds two real binaries (1.1.0 and 1.2.0, both carrying a test release key), signs a
// manifest for 1.2.0 and lets 1.1.0 update itself from it; a tampered 1.3.0 is then refused.
func TestSelfUpdateEndToEnd(t *testing.T) {
	if testing.Short() || runtime.GOOS == "windows" {
		t.Skip("builds binaries")
	}
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	key := base64.StdEncoding.EncodeToString(pub)
	work := t.TempDir()
	build := func(version, out string) {
		t.Helper()
		cmd := osexec.Command("go", "build", "-o", out, "-ldflags",
			"-X main.Version="+version+" -X github.com/rangka-os/rangka-edge/internal/update.releaseKeys="+key, ".")
		cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
		if b, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("build %s: %v %s", version, err, b)
		}
	}
	exe := filepath.Join(work, "bin", "rangka-edge")
	os.MkdirAll(filepath.Dir(exe), 0o755)
	rel := filepath.Join(work, "release")
	os.MkdirAll(rel, 0o755)
	build("1.1.0", exe)
	build("1.2.0", filepath.Join(rel, "rangka-edge-1.2.0"))
	sign := func(version, file string) {
		t.Helper()
		b, _ := os.ReadFile(file)
		m := update.Manifest{Product: update.Product, Version: version, PublishedAt: time.Now().UTC(),
			Artifacts: map[string]update.Artifact{runtime.GOOS + "/" + runtime.GOARCH: {URL: filepath.Base(file), SHA256: update.SHA256Hex(b), Size: int64(len(b))}}}
		env, err := update.Sign(m, priv)
		if err != nil {
			t.Fatal(err)
		}
		os.WriteFile(filepath.Join(rel, "manifest.json"), env, 0o644)
	}
	sign("1.2.0", filepath.Join(rel, "rangka-edge-1.2.0"))
	data := filepath.Join(work, "data")
	cli := func(args ...string) (string, error) {
		out, err := osexec.Command(exe, append(args, "--dir", data)...).CombinedOutput()
		return string(out), err
	}
	if out, err := cli("update", "check", "--manifest", filepath.Join(rel, "manifest.json")); err != nil || !strings.Contains(out, "1.2.0 available") {
		t.Fatalf("check: %v %s", err, out)
	}
	if out, err := cli("update", "apply", "--manifest", filepath.Join(rel, "manifest.json")); err != nil || !strings.Contains(out, "installed 1.2.0") {
		t.Fatalf("apply: %v %s", err, out)
	}
	if out, _ := osexec.Command(exe, "version").Output(); strings.TrimSpace(string(out)) != "1.2.0" {
		t.Fatalf("after apply the binary says %q", out)
	}
	if _, err := os.Stat(exe + ".old"); err != nil {
		t.Fatalf("previous binary not kept for rollback: %v", err)
	}

	// a 1.3.0 whose binary was swapped for another file after signing (here: the 1.1.0 build) is refused
	build("1.3.0", filepath.Join(rel, "rangka-edge-1.3.0"))
	sign("1.3.0", filepath.Join(rel, "rangka-edge-1.3.0"))
	good, _ := os.ReadFile(filepath.Join(rel, "rangka-edge-1.3.0"))
	evil := append([]byte(nil), good...)
	evil[len(evil)/2] ^= 0xff
	os.WriteFile(filepath.Join(rel, "rangka-edge-1.3.0"), evil, 0o755)
	os.Remove(exe + ".old")
	update.SaveState(data, update.State{State: update.StateCommitted, From: "1.1.0", To: "1.2.0"})
	out, err := cli("update", "apply", "--manifest", filepath.Join(rel, "manifest.json"))
	if err == nil || !strings.Contains(out, "does not match the signed manifest") {
		t.Fatalf("tampered apply: %v %s", err, out)
	}
	if out, _ := osexec.Command(exe, "version").Output(); strings.TrimSpace(string(out)) != "1.2.0" {
		t.Fatalf("tampered binary installed: %q", out)
	}
	// and an older signed manifest (1.2.0 again, or a replayed 1.1.0) never downgrades
	sign("1.1.0", filepath.Join(rel, "rangka-edge-1.2.0"))
	if out, err := cli("update", "check", "--manifest", filepath.Join(rel, "manifest.json")); err != nil || !strings.Contains(out, "up to date") {
		t.Fatalf("downgrade: %v %s", err, out)
	}
}
