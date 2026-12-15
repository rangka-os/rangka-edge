package main

import (
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func TestServiceArgs(t *testing.T) {
	dir := t.TempDir()
	got, err := serviceArgs(dir, []string{"--printer", "kasir=tcp://192.168.1.50:9100", "--cols", "32"})
	want := []string{"serve", "--dir", dir, "--printer", "kasir=tcp://192.168.1.50:9100", "--cols", "32"}
	if err != nil || !slices.Equal(got, want) {
		t.Fatalf("got %q %v", got, err)
	}
	// a relative directory is made absolute: the service runs elsewhere, as another account
	got, err = serviceArgs("data", nil)
	if err != nil || !filepath.IsAbs(got[2]) || filepath.Base(got[2]) != "data" {
		t.Fatalf("relative dir: %q %v", got, err)
	}
	for _, bad := range [][]string{{"--dir", "x"}, {"--dir=x"}, {"--no-such-flag"}, {"--cols", "x"}, {"stray"}} {
		if _, err := serviceArgs(dir, bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestServiceCommandUsage(t *testing.T) {
	for _, args := range [][]string{{"service"}, {"service", "nope"}, {"service", "start", "--", "--cols", "32"},
		{"service", "install", "stray"}, {"service", "install", "--", "--dir", "x"}} {
		if c, _, _ := exec(t, "", args...); c != 2 {
			t.Errorf("%q: exit %d, want 2", args, c)
		}
	}
	if runtime.GOOS != "windows" {
		c, _, e := exec(t, "", "service", "status")
		if c != 1 || !strings.Contains(e, "for Windows") {
			t.Fatalf("status off Windows: %d %s", c, e)
		}
	}
}
