package refdata

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/rangka-os/rangka-edge/internal/edgesync"
	"github.com/rangka-os/rangka-edge/internal/edgesync/kernelstub"
)

func paired(t *testing.T) (*kernelstub.Stub, *httptest.Server, *edgesync.Client) {
	t.Helper()
	stub := kernelstub.New()
	stub.AddPairingCode("PAIR1234", "BTR")
	srv := httptest.NewServer(stub.Handler())
	t.Cleanup(srv.Close)
	c := &edgesync.Client{BaseURL: srv.URL}
	reg, err := c.Register(context.Background(), "PAIR1234", edgesync.DeviceInfo{Name: "kasir 1"})
	if err != nil {
		t.Fatal(err)
	}
	c.Token = reg.Token
	stub.SetData("item", map[string]any{
		"BRG-0001": map[string]any{"item_name": "Nasi goreng", "rate": 38000},
		"BRG-0002": map[string]any{"item_name": "Es teh", "rate": 8000},
		"BRG-0003": map[string]any{"item_name": "Kopi susu", "rate": 28000},
	})
	stub.SetData("tax", map[string]any{"tax": map[string]any{"pkp": false}})
	return stub, srv, c
}

func rate(t *testing.T, s *Store, name string) float64 {
	t.Helper()
	set, ok, err := s.Set("item")
	if err != nil || !ok {
		t.Fatalf("item set: ok=%v err=%v", ok, err)
	}
	for _, r := range set.Items {
		if r.Name == name {
			var row map[string]any
			_ = json.Unmarshal(r.Row, &row)
			return row["rate"].(float64)
		}
	}
	t.Fatalf("%s not in the item set", name)
	return 0
}

func TestPullCopiesEverySetAcrossPages(t *testing.T) {
	_, _, c := paired(t)
	s, _ := Open(t.TempDir())
	rep, err := s.Pull(context.Background(), c)
	if err != nil {
		t.Fatal(err)
	}
	if !rep.ConfigChanged || rep.Sets["item"] != 3 || rep.Sets["tax"] != 1 {
		t.Fatalf("report %+v", rep)
	}
	st, _ := s.State()
	if st.PulledAt.IsZero() || st.ConfigVersion == "" || st.PullIntervalS != 60 || st.LastError != "" {
		t.Fatalf("state %+v", st)
	}
	if got := rate(t, s, "BRG-0003"); got != 28000 {
		t.Fatalf("rate %v", got)
	}
}

// Acceptance (rangka-edge#7): a price change reaches the device at the next pull; an unchanged config is a 304.
func TestPriceChangeReachesTheDeviceAtTheNextPull(t *testing.T) {
	stub, _, c := paired(t)
	s, _ := Open(t.TempDir())
	if _, err := s.Pull(context.Background(), c); err != nil {
		t.Fatal(err)
	}
	stub.SetData("item", map[string]any{
		"BRG-0001": map[string]any{"item_name": "Nasi goreng", "rate": 40000},
		"BRG-0002": map[string]any{"item_name": "Es teh", "rate": 8000},
		"BRG-0003": map[string]any{"item_name": "Kopi susu", "rate": 28000},
	})
	rep, err := s.Pull(context.Background(), c)
	if err != nil {
		t.Fatal(err)
	}
	if rep.ConfigChanged {
		t.Fatal("config did not change, want a 304")
	}
	if got := rate(t, s, "BRG-0001"); got != 40000 {
		t.Fatalf("rate after the change %v, want 40000", got)
	}
}

// A line cut in the middle of a set keeps the whole previous copy and the time of the last complete pull.
func TestCutMidPullKeepsTheLastCompleteCopy(t *testing.T) {
	stub, _, c := paired(t)
	s, _ := Open(t.TempDir())
	if _, err := s.Pull(context.Background(), c); err != nil {
		t.Fatal(err)
	}
	before, _ := s.State()
	stub.SetData("item", map[string]any{
		"BRG-0001": map[string]any{"rate": 1},
		"BRG-0002": map[string]any{"rate": 1},
		"BRG-0003": map[string]any{"rate": 1},
	})
	stub.FailDataNext(1, 503) // the first page of "item" fails
	if _, err := s.Pull(context.Background(), c); err == nil {
		t.Fatal("want an error")
	}
	if got := rate(t, s, "BRG-0001"); got != 38000 {
		t.Fatalf("rate %v: a failed pull replaced the copy", got)
	}
	after, _ := s.State()
	if !after.PulledAt.Equal(before.PulledAt) || after.LastError == "" {
		t.Fatalf("state after a failed pull %+v", after)
	}
}

// Acceptance (rangka-edge#7): with the kernel gone, the device still has yesterday's catalogue.
func TestKernelGoneTheCopyStays(t *testing.T) {
	_, srv, c := paired(t)
	dir := t.TempDir()
	s, _ := Open(dir)
	if _, err := s.Pull(context.Background(), c); err != nil {
		t.Fatal(err)
	}
	srv.Close()
	if _, err := s.Pull(context.Background(), c); err == nil || !edgesync.Retryable(err) {
		t.Fatalf("want a retryable error, got %v", err)
	}
	s2, _ := Open(dir) // a restart while offline
	if got := rate(t, s2, "BRG-0002"); got != 8000 {
		t.Fatalf("rate %v", got)
	}
}

func TestSetNoLongerNamedIsDropped(t *testing.T) {
	stub, _, c := paired(t)
	s, _ := Open(t.TempDir())
	if _, err := s.Pull(context.Background(), c); err != nil {
		t.Fatal(err)
	}
	stub.SetData("dining_table", map[string]any{"T1": map[string]any{"label": "Meja 1"}})
	if _, err := s.Pull(context.Background(), c); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := s.Set("dining_table"); !ok {
		t.Fatal("new set not stored")
	}
	stub.RemoveData("dining_table")
	if _, err := s.Pull(context.Background(), c); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := s.Set("dining_table"); ok {
		t.Fatal("a set the config no longer names is still served")
	}
}

func TestRevokedDeviceStops(t *testing.T) {
	stub, _, c := paired(t)
	s, _ := Open(t.TempDir())
	for _, id := range stub.DeviceIDs() {
		stub.Revoke(id)
	}
	if _, err := s.Pull(context.Background(), c); !errors.Is(err, edgesync.ErrRevoked) {
		t.Fatalf("want ErrRevoked, got %v", err)
	}
}

func TestLocalEndpoints(t *testing.T) {
	_, _, c := paired(t)
	s, _ := Open(t.TempDir())
	mux := http.NewServeMux()
	allow := func(w http.ResponseWriter, r *http.Request, method string) bool { return r.Method == method }
	s.Register(mux, allow)
	srv := httptest.NewServer(mux)
	defer srv.Close()
	get := func(path string) (int, map[string]any) {
		resp, err := http.Get(srv.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var v map[string]any
		_ = json.NewDecoder(resp.Body).Decode(&v)
		return resp.StatusCode, v
	}
	if code, _ := get("/v1/refdata/item"); code != 404 {
		t.Fatalf("before any pull: %d, want 404", code)
	}
	if _, err := s.Pull(context.Background(), c); err != nil {
		t.Fatal(err)
	}
	code, v := get("/v1/refdata/item")
	if code != 200 || len(v["items"].([]any)) != 3 {
		t.Fatalf("item set: %d %v", code, v)
	}
	code, v = get("/v1/refdata")
	if code != 200 || v["config"] == nil || v["state"].(map[string]any)["config_version"] == "" {
		t.Fatalf("refdata: %d %v", code, v)
	}
	for _, bad := range []string{"/v1/refdata/..%2Fstate", "/v1/refdata/state.json", "/v1/refdata/"} {
		if code, _ := get(bad); code != 404 {
			t.Fatalf("%s: %d, want 404", bad, code)
		}
	}
}

// QA finding 1: `pull` next to `serve` writes the same files at once; every write must finish whole.
func TestConcurrentPullsNeverTearAFile(t *testing.T) {
	_, _, c := paired(t)
	dir := t.TempDir()
	errs := make(chan error, 8)
	for i := 0; i < 8; i++ {
		go func() {
			s, _ := Open(dir) // separate stores: separate processes share only the files
			_, err := s.Pull(context.Background(), c)
			errs <- err
		}()
	}
	for i := 0; i < 8; i++ {
		if err := <-errs; err != nil {
			t.Fatalf("concurrent pull: %v", err)
		}
	}
	s, _ := Open(dir)
	if got := rate(t, s, "BRG-0001"); got != 38000 {
		t.Fatalf("rate %v", got)
	}
	left, _ := filepath.Glob(filepath.Join(dir, "refdata", "*", "*.tmp"))
	more, _ := filepath.Glob(filepath.Join(dir, "refdata", "*.tmp"))
	if len(left)+len(more) != 0 {
		t.Fatalf("temporary files left: %v %v", left, more)
	}
}
