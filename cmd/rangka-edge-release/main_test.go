package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestKeygenSignVerify(t *testing.T) {
	dir := t.TempDir()
	key := filepath.Join(dir, "release.key")
	var out, errb bytes.Buffer
	if c := run([]string{"keygen", "--out", key}, &out, &errb); c != 0 {
		t.Fatalf("keygen: %s", errb.String())
	}
	pub := strings.TrimSpace(out.String())
	if st, _ := os.Stat(key); st.Mode().Perm() != 0o600 {
		t.Fatalf("key mode %v", st.Mode())
	}
	if c := run([]string{"keygen", "--out", key}, &out, &errb); c != 1 {
		t.Fatal("keygen overwrote a key")
	}
	out.Reset()
	if c := run([]string{"pubkey", "--key", key}, &out, &errb); c != 0 || strings.TrimSpace(out.String()) != pub {
		t.Fatalf("pubkey: %q", out.String())
	}
	bin := filepath.Join(dir, "rangka-edge-linux-amd64")
	os.WriteFile(bin, []byte("binary"), 0o755)
	man := filepath.Join(dir, "manifest.json")
	out.Reset()
	if c := run([]string{"sign", "--key", key, "--version", "1.2.0", "--percent", "25", "--outlet", "OUT-02",
		"--base-url", "https://example.test/download/v1.2.0/", "--out", man, "linux/amd64=" + bin}, &out, &errb); c != 0 {
		t.Fatalf("sign: %s", errb.String())
	}
	out.Reset()
	if c := run([]string{"verify", "--pubkey", pub, man}, &out, &errb); c != 0 || !strings.Contains(out.String(), "1.2.0, 1 artifacts") {
		t.Fatalf("verify: %q %s", out.String(), errb.String())
	}
	b, _ := os.ReadFile(man)
	os.WriteFile(man, bytes.Replace(b, []byte(`"payload": "`), []byte(`"payload": "x`), 1), 0o644)
	if c := run([]string{"verify", "--pubkey", pub, man}, &out, &errb); c != 1 {
		t.Fatal("edited manifest verified")
	}
	t.Setenv("RANGKA_EDGE_SIGNING_KEY", "")
	if c := run([]string{"pubkey"}, &out, &errb); c != 1 {
		t.Fatal("no key accepted")
	}
}
