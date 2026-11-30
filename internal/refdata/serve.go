package refdata

import (
	"encoding/json"
	"net/http"
	"strings"
)

// Gate checks origin, method and token of a local request (printsvc.Service.Gate); false means it already answered.
type Gate func(w http.ResponseWriter, r *http.Request, method string) bool

// Register adds the read-only local endpoints to mux, so a screen on this PC reads the last complete pull while the
// kernel cannot be reached:
//
//	GET /v1/refdata          {config, state}: the kernel's config answer as pulled and when each set arrived
//	GET /v1/refdata/<set>    {set, pulled_at, items: [{name, row}]}
//
// 404 data_not_pulled means the device never received that set completely.
func (s *Store) Register(mux *http.ServeMux, gate Gate) {
	mux.HandleFunc("/v1/refdata", func(w http.ResponseWriter, r *http.Request) {
		if !gate(w, r, http.MethodGet) {
			return
		}
		cfg, err := s.Config()
		if err != nil {
			reply(w, 500, errBody("read_failed", err.Error()))
			return
		}
		st, err := s.State()
		if err != nil {
			reply(w, 500, errBody("read_failed", err.Error()))
			return
		}
		if cfg == nil {
			cfg = json.RawMessage("null")
		}
		reply(w, 200, map[string]any{"config": cfg, "state": st})
	})
	mux.HandleFunc("/v1/refdata/", func(w http.ResponseWriter, r *http.Request) {
		if !gate(w, r, http.MethodGet) {
			return
		}
		set, ok, err := s.Set(strings.TrimPrefix(r.URL.Path, "/v1/refdata/"))
		if err != nil {
			reply(w, 500, errBody("read_failed", err.Error()))
			return
		}
		if !ok {
			reply(w, 404, errBody("data_not_pulled", "Data ini belum pernah diterima lengkap dari pusat."))
			return
		}
		reply(w, 200, set)
	})
}

func errBody(code, msg string) map[string]any {
	return map[string]any{"error": map[string]string{"code": code, "message": msg}}
}

func reply(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}
