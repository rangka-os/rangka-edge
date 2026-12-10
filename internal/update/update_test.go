package update

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestVersionCompare(t *testing.T) {
	order := []string{"0.0.0-dev", "0.9.0", "1.0.0-alpha", "1.0.0-alpha.1", "1.0.0-alpha.beta", "1.0.0-beta.2",
		"1.0.0-beta.11", "1.0.0-rc.1", "1.0.0", "v1.0.1", "rangka-edge 1.2.0", "1.10.0", "2.0.0"}
	for i := 1; i < len(order); i++ {
		a, err1 := ParseVersion(order[i-1])
		b, err2 := ParseVersion(order[i])
		if err1 != nil || err2 != nil || a.Compare(b) != -1 || b.Compare(a) != 1 {
			t.Errorf("%s < %s: %v %v", order[i-1], order[i], err1, err2)
		}
	}
	for _, bad := range []string{"", "1.2", "1.2.x", "01.2.3", "1.2.3-", "1.2.3-a..b", "dev"} {
		if _, err := ParseVersion(bad); err == nil {
			t.Errorf("%q parsed", bad)
		}
	}
	if n, err := Newer("1.0.0", "1.0.0+build.5"); err != nil || n {
		t.Errorf("same version newer: %v %v", n, err)
	}
	if _, err := Newer("1.0.0", "custom"); err == nil {
		t.Error("unparseable running version allowed an update")
	}
}

func TestBucketAndRollout(t *testing.T) {
	in := 0
	for i := 0; i < 1000; i++ {
		if Bucket("1.2.0", "dev_"+string(rune('a'+i%26))+strings.Repeat("x", i)) < 25 {
			in++
		}
	}
	if in < 180 || in > 320 {
		t.Fatalf("25%% rollout took %d of 1000", in)
	}
	if Bucket("1.2.0", "dev_a") != Bucket("1.2.0", "dev_a") {
		t.Fatal("bucket not stable")
	}
	p0, p100 := 0, 100
	m := Manifest{Version: "1.2.0"}
	if !m.Eligible("d", "o") {
		t.Fatal("no rollout: everyone")
	}
	m.Rollout = &Rollout{Outlets: []string{"OUT-02"}}
	if m.Eligible("d", "OUT-01") || !m.Eligible("d", "OUT-02") {
		t.Fatal("outlets only")
	}
	m.Rollout = &Rollout{Outlets: []string{"OUT-02"}, Percent: &p0}
	if m.Eligible("d", "OUT-01") || !m.Eligible("d", "OUT-02") {
		t.Fatal("outlets and 0%")
	}
	m.Rollout = &Rollout{Percent: &p100}
	if !m.Eligible("d", "OUT-01") {
		t.Fatal("100%")
	}
}

// release is a signed release served over https by a test server.
type release struct {
	t        *testing.T
	priv     ed25519.PrivateKey
	pub      ed25519.PublicKey
	srv      *httptest.Server
	manifest []byte
	binary   []byte
}

func newRelease(t *testing.T, version string, binary []byte, edit func(*Manifest)) *release {
	t.Helper()
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	r := &release{t: t, priv: priv, pub: pub, binary: binary}
	mux := http.NewServeMux()
	mux.HandleFunc("/v/manifest.json", func(w http.ResponseWriter, _ *http.Request) { w.Write(r.manifest) })
	mux.HandleFunc("/v/bin", func(w http.ResponseWriter, _ *http.Request) { w.Write(r.binary) })
	r.srv = httptest.NewTLSServer(mux)
	t.Cleanup(r.srv.Close)
	m := Manifest{Product: Product, Version: version, PublishedAt: time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC),
		Artifacts: map[string]Artifact{runtime.GOOS + "/" + runtime.GOARCH: {URL: "bin", SHA256: SHA256Hex(binary), Size: int64(len(binary))}}}
	if edit != nil {
		edit(&m)
	}
	b, err := Sign(m, priv)
	if err != nil {
		t.Fatal(err)
	}
	r.manifest = b
	return r
}

func (r *release) url() string { return r.srv.URL + "/v/manifest.json" }

// rig is an installed agent in a temp dir: exe is a file standing in for the running binary.
func rig(t *testing.T, r *release, current string) (*Updater, string) {
	t.Helper()
	dir := t.TempDir()
	bindir := filepath.Join(dir, "bin")
	os.MkdirAll(bindir, 0o755)
	exe := filepath.Join(bindir, "rangka-edge")
	os.WriteFile(exe, []byte("old binary "+current), 0o755)
	u := &Updater{Dir: dir, Exe: exe, Current: current, DeviceID: "dev_1", Outlet: "OUT-01", Keys: []ed25519.PublicKey{r.pub},
		Fetch: Fetcher{Client: r.srv.Client()},
		Preflight: func(_ context.Context, bin, want string) error {
			b, _ := os.ReadFile(bin)
			if !strings.Contains(string(b), want) {
				return errors.New("update: new binary says it is something else")
			}
			return nil
		}}
	return u, exe
}

func read(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		return "<" + err.Error() + ">"
	}
	return string(b)
}

func TestInstallCommit(t *testing.T) {
	r := newRelease(t, "1.2.0", []byte("new binary 1.2.0"), nil)
	u, exe := rig(t, r, "1.1.0")
	m, outcome, err := u.Check(context.Background(), r.url())
	if err != nil || outcome != CheckEligible || m.Version != "1.2.0" {
		t.Fatalf("check: %s %v", outcome, err)
	}
	if err := u.Install(context.Background(), r.url(), m); err != nil {
		t.Fatal(err)
	}
	if read(t, exe) != "new binary 1.2.0" || read(t, exe+".old") != "old binary 1.1.0" {
		t.Fatalf("swap: %q %q", read(t, exe), read(t, exe+".old"))
	}
	if st, _ := LoadState(u.Dir); st.State != StateInstalled || st.From != "1.1.0" || st.To != "1.2.0" {
		t.Fatalf("state %+v", st)
	}
	// the new binary starts, is healthy, commits
	trial, restart, err := Boot(u.Dir, exe, "1.2.0")
	if err != nil || restart || trial == nil || trial.Version() != "1.2.0" {
		t.Fatalf("boot: %v %v %v", trial, restart, err)
	}
	if err := trial.Commit(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(exe + ".old"); !os.IsNotExist(err) {
		t.Fatal("old binary kept after commit")
	}
	if st, _ := LoadState(u.Dir); st.State != StateCommitted {
		t.Fatalf("state %+v", st)
	}
	// the same manifest again: nothing to do
	u.Current = "1.2.0"
	if _, outcome, err := u.Check(context.Background(), r.url()); err != nil || outcome != CheckCurrent {
		t.Fatalf("after: %s %v", outcome, err)
	}
}

// TestTamperedBinaryRefused is the acceptance test of rangka-edge#9: a binary that is not the one the signed manifest
// names is never installed, and a manifest changed after signing or signed by another key is refused.
func TestTamperedBinaryRefused(t *testing.T) {
	r := newRelease(t, "1.2.0", []byte("new binary 1.2.0"), nil)
	u, exe := rig(t, r, "1.1.0")
	m, _, err := u.Check(context.Background(), r.url())
	if err != nil {
		t.Fatal(err)
	}
	r.binary = []byte("new binary 1.2.0 with a backdoor")
	if err := u.Install(context.Background(), r.url(), m); !errors.Is(err, ErrTampered) {
		t.Fatalf("longer binary: %v", err)
	}
	r.binary = []byte("NEW BINARY 1.2.0") // same size, other bytes
	if err := u.Install(context.Background(), r.url(), m); !errors.Is(err, ErrTampered) {
		t.Fatalf("same size: %v", err)
	}
	if read(t, exe) != "old binary 1.1.0" {
		t.Fatalf("binary replaced: %q", read(t, exe))
	}
	if _, err := os.Stat(exe + ".old"); !os.IsNotExist(err) {
		t.Fatal("swap started")
	}
	if left, _ := filepath.Glob(filepath.Join(u.Dir, "update", "download", "*")); len(left) != 0 {
		t.Fatalf("download left: %v", left)
	}
	if st, _ := LoadState(u.Dir); st.State != StateNone || !strings.Contains(st.Error, "does not match") {
		t.Fatalf("state %+v", st)
	}

	// the manifest changed after signing (another sha256 for a tampered binary)
	var env Envelope
	json.Unmarshal(r.manifest, &env)
	payload, _ := base64.StdEncoding.DecodeString(env.Payload)
	evil := strings.Replace(string(payload), SHA256Hex([]byte("new binary 1.2.0")), SHA256Hex([]byte("NEW BINARY 1.2.0")), 1)
	env.Payload = base64.StdEncoding.EncodeToString([]byte(evil))
	r.manifest, _ = json.Marshal(env)
	if _, _, err := u.Check(context.Background(), r.url()); !errors.Is(err, ErrBadSignature) {
		t.Fatalf("edited manifest: %v", err)
	}
	// signed by a key this build does not trust
	_, other, _ := ed25519.GenerateKey(rand.Reader)
	m.Artifacts[runtime.GOOS+"/"+runtime.GOARCH] = Artifact{URL: "bin", SHA256: SHA256Hex(r.binary), Size: int64(len(r.binary))}
	r.manifest, _ = Sign(m, other)
	if _, _, err := u.Check(context.Background(), r.url()); !errors.Is(err, ErrBadSignature) {
		t.Fatalf("other key: %v", err)
	}
	// no signature at all
	r.manifest, _ = json.Marshal(m)
	if _, _, err := u.Check(context.Background(), r.url()); err == nil {
		t.Fatal("unsigned manifest accepted")
	}
	if read(t, exe) != "old binary 1.1.0" {
		t.Fatalf("binary replaced: %q", read(t, exe))
	}
}

func TestNoDowngradeAndNoKey(t *testing.T) {
	r := newRelease(t, "1.1.0", []byte("binary 1.1.0"), nil)
	for _, cur := range []string{"1.1.0", "1.2.0", "1.1.1-rc.1"} {
		u, _ := rig(t, r, cur)
		if _, outcome, err := u.Check(context.Background(), r.url()); err != nil || outcome != CheckCurrent {
			t.Errorf("running %s, manifest 1.1.0: %s %v", cur, outcome, err)
		}
	}
	u, _ := rig(t, r, "1.0.0")
	u.Keys = nil
	if _, _, err := u.Check(context.Background(), r.url()); !errors.Is(err, ErrNoKey) {
		t.Fatalf("no key: %v", err)
	}
	if _, err := ParseKeys(""); !errors.Is(err, ErrNoKey) {
		t.Fatalf("empty keys: %v", err)
	}
	if _, err := ParseKeys("bm90IGEga2V5"); err == nil {
		t.Fatal("short key accepted")
	}
}

func TestRolloutPinAndPlatform(t *testing.T) {
	p0 := 0
	r := newRelease(t, "1.2.0", []byte("new binary 1.2.0"), func(m *Manifest) { m.Rollout = &Rollout{Percent: &p0, Outlets: []string{"OUT-09"}} })
	u, _ := rig(t, r, "1.1.0")
	if _, outcome, err := u.Check(context.Background(), r.url()); err != nil || outcome != CheckNotYet {
		t.Fatalf("not in rollout: %s %v", outcome, err)
	}
	if st, _ := LoadState(u.Dir); st.Available != "1.2.0" {
		t.Fatalf("available not noted: %+v", st)
	}
	u.Outlet = "OUT-09"
	u.Pin = "1.1.5"
	if _, outcome, _ := u.Check(context.Background(), r.url()); outcome != CheckCurrent {
		t.Fatalf("pinned elsewhere: %s", outcome)
	}
	u.Pin = "v1.2.0"
	if _, outcome, _ := u.Check(context.Background(), r.url()); outcome != CheckEligible {
		t.Fatalf("pinned to it: %s", outcome)
	}
	u.Platform = "plan9/mips"
	if _, _, err := u.Check(context.Background(), r.url()); err == nil || !strings.Contains(err.Error(), "plan9/mips") {
		t.Fatalf("no artifact: %v", err)
	}
}

func TestPreflightFailureRefusesVersion(t *testing.T) {
	r := newRelease(t, "1.2.0", []byte("new binary that says 9.9.9"), nil)
	u, exe := rig(t, r, "1.1.0")
	m, _, _ := u.Check(context.Background(), r.url())
	if err := u.Install(context.Background(), r.url(), m); err == nil {
		t.Fatal("preflight passed")
	}
	if read(t, exe) != "old binary 1.1.0" {
		t.Fatal("swapped despite preflight")
	}
	if _, outcome, err := u.Check(context.Background(), r.url()); outcome != CheckRefusedHere || err == nil {
		t.Fatalf("again: %s %v", outcome, err)
	}
}

// TestRollbackOnFailedHealth: a new version whose start fails, or that starts twice without committing (it crashed),
// is replaced by the previous binary and never tried again.
func TestRollbackOnFailedHealth(t *testing.T) {
	r := newRelease(t, "1.2.0", []byte("new binary 1.2.0"), nil)
	install := func() (*Updater, string) {
		u, exe := rig(t, r, "1.1.0")
		m, _, _ := u.Check(context.Background(), r.url())
		if err := u.Install(context.Background(), r.url(), m); err != nil {
			t.Fatal(err)
		}
		return u, exe
	}
	// health check fails: serve could not start
	u, exe := install()
	trial, _, _ := Boot(u.Dir, exe, "1.2.0")
	if err := trial.Fail("serve did not start: address in use"); err != nil {
		t.Fatal(err)
	}
	if read(t, exe) != "old binary 1.1.0" || read(t, exe+".failed") != "new binary 1.2.0" {
		t.Fatalf("restore: %q %q", read(t, exe), read(t, exe+".failed"))
	}
	st, _ := LoadState(u.Dir)
	if st.State != StateRolledBack || !strings.Contains(st.Refused["1.2.0"], "address in use") {
		t.Fatalf("state %+v", st)
	}
	if _, outcome, _ := u.Check(context.Background(), r.url()); outcome != CheckRefusedHere {
		t.Fatalf("retried: %s", outcome)
	}
	if trial, restart, err := Boot(u.Dir, exe, "1.1.0"); trial != nil || restart || err != nil {
		t.Fatalf("old boot: %v %v %v", trial, restart, err)
	}
	if _, err := os.Stat(exe + ".failed"); !os.IsNotExist(err) {
		t.Fatal("failed binary left after the next start")
	}

	// crash loop: the first start never commits, the second rolls back and asks for a restart
	u, exe = install()
	if trial, restart, err := Boot(u.Dir, exe, "1.2.0"); trial == nil || restart || err != nil {
		t.Fatalf("first start: %v %v %v", trial, restart, err)
	}
	trial, restart, err := Boot(u.Dir, exe, "1.2.0")
	if trial != nil || !restart || err != nil {
		t.Fatalf("second start: %v %v %v", trial, restart, err)
	}
	if read(t, exe) != "old binary 1.1.0" {
		t.Fatalf("not restored: %q", read(t, exe))
	}
	if st, _ := LoadState(u.Dir); st.State != StateRolledBack || st.Refused["1.2.0"] == "" {
		t.Fatalf("state %+v", st)
	}

	// put back by hand: the old version starts while the state says installed
	u, exe = install()
	os.Rename(exe+".old", exe)
	if trial, restart, err := Boot(u.Dir, exe, "1.1.0"); trial != nil || restart || err != nil {
		t.Fatalf("manual: %v %v %v", trial, restart, err)
	}
	if st, _ := LoadState(u.Dir); st.State != StateRolledBack || st.Refused["1.2.0"] == "" {
		t.Fatalf("state %+v", st)
	}
}

func TestManualRollBack(t *testing.T) {
	r := newRelease(t, "1.2.0", []byte("new binary 1.2.0"), nil)
	u, exe := rig(t, r, "1.1.0")
	if _, err := RollBack(u.Dir); err == nil {
		t.Fatal("nothing installed, rolled back")
	}
	m, _, _ := u.Check(context.Background(), r.url())
	u.Install(context.Background(), r.url(), m)
	if st, err := RollBack(u.Dir); err != nil || st.State != StateRolledBack || read(t, exe) != "old binary 1.1.0" {
		t.Fatalf("%+v %v %q", st, err, read(t, exe))
	}
}

func TestFetchRules(t *testing.T) {
	for _, bad := range []string{"http://example.com/m.json", "ftp://x/m.json"} {
		if _, err := (Fetcher{}).Manifest(context.Background(), bad); err == nil {
			t.Errorf("%s fetched", bad)
		}
	}
	dir := t.TempDir()
	p := filepath.Join(dir, "manifest.json")
	os.WriteFile(p, []byte("{}"), 0o600)
	if b, err := (Fetcher{}).Manifest(context.Background(), p); err != nil || string(b) != "{}" {
		t.Fatalf("file: %q %v", b, err)
	}
	if got, _ := Resolve(p, "bin/rangka-edge"); got != filepath.Join(dir, "bin", "rangka-edge") {
		t.Fatalf("resolve file: %s", got)
	}
	if got, _ := Resolve("https://h/releases/download/v1.2.0/manifest.json", "rangka-edge-linux-amd64"); got != "https://h/releases/download/v1.2.0/rangka-edge-linux-amd64" {
		t.Fatalf("resolve https: %s", got)
	}
	if got, _ := Resolve("https://h/m.json", "https://cdn/x"); got != "https://cdn/x" {
		t.Fatalf("absolute: %s", got)
	}
}

// TestPreflightRunsBinary runs a real executable (a shell script) as the new binary.
func TestPreflightRunsBinary(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script")
	}
	p := filepath.Join(t.TempDir(), "rangka-edge")
	os.WriteFile(p, []byte("#!/bin/sh\necho 1.2.0\n"), 0o755)
	if err := Preflight(context.Background(), p, "v1.2.0"); err != nil {
		t.Fatal(err)
	}
	if err := Preflight(context.Background(), p, "1.3.0"); err == nil {
		t.Fatal("wrong version passed")
	}
	os.WriteFile(p, []byte("not a program"), 0o755)
	if err := Preflight(context.Background(), p, "1.2.0"); err == nil {
		t.Fatal("broken binary passed")
	}
}
