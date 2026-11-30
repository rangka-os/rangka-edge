package kernelstub

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"sort"
	"strconv"
	"strings"

	"github.com/rangka-os/rangka-edge/internal/edgesync"
)

// Reference data as the kernel serves it (contract 0058 §7): /edge/config with an ETag and /edge/data/<set> in pages.

// PageSize is the rows per /edge/data page of the stub (small, so tests cross pages).
var PageSize = 2

// SetData replaces the rows of a data set ({name: row}) and adds the set to the config.
func (s *Stub) SetData(set string, rows map[string]any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.data == nil {
		s.data = map[string]map[string]any{}
	}
	s.data[set] = rows
}

// FailDataNext makes the next n /edge/data calls answer status (a line cut in the middle of a pull).
func (s *Stub) FailDataNext(n, status int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.dataFailN, s.dataFailCode = n, status
}

// DataCalls counts /edge/data calls.
func (s *Stub) DataCalls() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.dataCalls
}

func (s *Stub) device(w http.ResponseWriter, r *http.Request) bool {
	if !checkVersion(w, r) {
		return false
	}
	tok := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	if id, ok := s.tokens[tok]; !ok || s.revoked[id] {
		writeErr(w, 401, "device_revoked", "device token is revoked or unknown")
		return false
	}
	return true
}

func (s *Stub) sets() []string {
	out := make([]string, 0, len(s.data))
	for k := range s.data {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func (s *Stub) config(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.device(w, r) {
		return
	}
	body := map[string]any{"outlet": map[string]any{"code": "DEV"}, "data_sets": s.sets(),
		"sync": edgesync.SyncSettings{PushMaxItems: maxItems, PullIntervalS: 60}}
	raw, _ := json.Marshal(body)
	sum := sha256.Sum256(raw)
	version := "cfg_" + hex.EncodeToString(sum[:])[:20]
	w.Header().Set("ETag", `"`+version+`"`)
	if strings.Trim(r.Header.Get("If-None-Match"), `"`) == version {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	body["version"] = version
	writeJSON(w, 200, body)
}

func (s *Stub) dataSet(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.device(w, r) {
		return
	}
	s.dataCalls++
	if s.dataFailN > 0 {
		s.dataFailN--
		writeErr(w, s.dataFailCode, "stub_failure", "injected failure")
		return
	}
	rows, ok := s.data[r.PathValue("set")]
	if !ok {
		writeErr(w, 404, "not_found", "Data ini tidak dikirim ke perangkat ini.")
		return
	}
	names := make([]string, 0, len(rows))
	for n := range rows {
		names = append(names, n)
	}
	sort.Strings(names)
	from := 0
	if c := r.URL.Query().Get("cursor"); c != "" {
		n, err := strconv.Atoi(strings.TrimPrefix(c, "c1."))
		if err != nil || n < 0 || n > len(names) {
			writeErr(w, 400, "bad_cursor", "Penanda halaman tidak dikenal; mulai salin ulang tanpa cursor.")
			return
		}
		from = n
	}
	to := min(from+PageSize, len(names))
	page := edgesync.DataPage{Items: []edgesync.DataItem{}, Done: to == len(names)}
	for _, n := range names[from:to] {
		b, _ := json.Marshal(rows[n])
		page.Items = append(page.Items, edgesync.DataItem{Name: n, Row: b})
	}
	if !page.Done {
		page.NextCursor = "c1." + strconv.Itoa(to)
	}
	writeJSON(w, 200, page)
}

// RemoveData drops a set from the config.
func (s *Stub) RemoveData(set string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.data, set)
}

// DeviceIDs lists the registered devices.
func (s *Stub) DeviceIDs() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []string{}
	for _, id := range s.tokens {
		out = append(out, id)
	}
	return out
}
