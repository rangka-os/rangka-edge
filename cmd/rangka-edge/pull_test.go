package main

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/rangka-os/rangka-edge/internal/edgesync/kernelstub"
)

func TestCLIPull(t *testing.T) {
	stub := kernelstub.New()
	stub.AddPairingCode("K7Q2M9XD", "outlet-1")
	stub.SetData("item", map[string]any{"BRG-0001": map[string]any{"rate": 38000}, "BRG-0002": map[string]any{"rate": 8000}, "BRG-0003": map[string]any{"rate": 1}})
	srv := httptest.NewServer(stub.Handler())
	dir := t.TempDir()
	if c, _, e := exec(t, "", "pull", "--dir", dir); c != 1 || !strings.Contains(e, "not registered") {
		t.Fatalf("pull before register: %d %s", c, e)
	}
	if c, _, e := exec(t, "", "register", "--dir", dir, "--kernel", srv.URL, "--code", "K7Q2M9XD"); c != 0 {
		t.Fatalf("register: %d %s", c, e)
	}
	_, so, _ := exec(t, "", "status", "--dir", dir)
	if !strings.Contains(so, "last pull: never") {
		t.Fatalf("status before pull: %s", so)
	}
	c, o, e := exec(t, "", "pull", "--dir", dir)
	if c != 0 || !strings.Contains(o, "config changed") || !strings.Contains(o, "item: 3 rows") {
		t.Fatalf("pull: %d %q %q", c, o, e)
	}
	srv.Close() // the internet is gone
	c, _, e = exec(t, "", "pull", "--dir", dir)
	if c != 1 || !strings.Contains(e, "last complete copy is kept") {
		t.Fatalf("pull offline: %d %q", c, e)
	}
	var st struct {
		LastPullAt string `json:"last_pull_at"`
		PullError  string `json:"pull_error"`
	}
	_, so, _ = exec(t, "", "status", "--dir", dir, "--json")
	if err := json.Unmarshal([]byte(so), &st); err != nil || st.LastPullAt == "" || st.PullError == "" {
		t.Fatalf("status after a failed pull: %v %s", err, so)
	}
}
