package devices

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Gate checks origin, method and token of a local request (printsvc.Service.Gate); false means it already answered.
type Gate func(w http.ResponseWriter, r *http.Request, method string) bool

// Lookup finds a record of the device's reference data (refdata): the row of name in set, ok false when absent.
type Lookup func(set, name string) (json.RawMessage, bool, error)

// Longest wait of an events request; the server's write timeout (30 s) must stay above it.
const maxWait = 25 * time.Second

// Register adds the device endpoints to the local endpoint of serve, behind the same origin and token check as
// printing:
//
//	GET  /v1/devices                       {devices: [Status]}
//	GET  /v1/devices/events?after=N&wait=S {events: [Event], next}: reads after seq N, waiting up to S seconds
//	                                       (default 20, at most 25); without after: {events: [], next} at once
//	POST /v1/devices/<scale>/read          {item?, set?} → {device, weight, line?}: a fresh, stable weight; with item,
//	                                       the sale line's qty in the item's unit (see WeighedLine)
func (m *Manager) Register(mux *http.ServeMux, gate Gate, lookup Lookup) {
	mux.HandleFunc("/v1/devices", func(w http.ResponseWriter, r *http.Request) {
		if !gate(w, r, http.MethodGet) {
			return
		}
		reply(w, 200, map[string]any{"devices": m.Statuses()})
	})
	mux.HandleFunc("/v1/devices/events", func(w http.ResponseWriter, r *http.Request) {
		if !gate(w, r, http.MethodGet) {
			return
		}
		after := int64(-1)
		if v := r.URL.Query().Get("after"); v != "" {
			n, err := strconv.ParseInt(v, 10, 64)
			if err != nil || n < 0 {
				reply(w, 400, errBody("bad_request", "after must be a seq (0 or more)"))
				return
			}
			after = n
		}
		wait := 20 * time.Second
		if v := r.URL.Query().Get("wait"); v != "" {
			n, err := strconv.Atoi(v)
			if err != nil || n < 0 {
				reply(w, 400, errBody("bad_request", "wait must be seconds"))
				return
			}
			wait = min(time.Duration(n)*time.Second, maxWait)
		}
		ev, next := m.Wait(r.Context(), after, wait)
		reply(w, 200, map[string]any{"events": ev, "next": next})
	})
	mux.HandleFunc("/v1/devices/", func(w http.ResponseWriter, r *http.Request) {
		name, action, ok := strings.Cut(strings.TrimPrefix(r.URL.Path, "/v1/devices/"), "/")
		if !ok || action != "read" {
			if !gate(w, r, r.Method) {
				return
			}
			reply(w, 404, errBody("not_found", "unknown device endpoint"))
			return
		}
		if !gate(w, r, http.MethodPost) {
			return
		}
		var in struct {
			Item string `json:"item"`
			Set  string `json:"set"`
		}
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 4096))
		if err != nil {
			reply(w, 413, errBody("too_large", "body too large"))
			return
		}
		if len(strings.TrimSpace(string(body))) > 0 {
			if err := json.Unmarshal(body, &in); err != nil {
				reply(w, 400, errBody("bad_request", "body must be {item?, set?}"))
				return
			}
		}
		m.serveRead(w, r.Context(), name, in.Item, in.Set, lookup)
	})
}

var reSet = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)

// readTimeout is how long a read waits for the weight to settle.
const readTimeout = 3 * time.Second

func (m *Manager) serveRead(w http.ResponseWriter, ctx context.Context, name, item, set string, lookup Lookup) {
	switch m.Driver(name) {
	case "":
		reply(w, 404, errBody("device_not_found", "Perangkat "+name+" tidak ada di komputer ini."))
		return
	case DriverScanner:
		reply(w, 400, errBody("not_a_scale", "Pemindai mengirim kode sendiri saat memindai; yang bisa dibaca hanya timbangan."))
		return
	}
	var line *Line
	if item != "" {
		if set == "" {
			set = "item"
		}
		if !reSet.MatchString(set) {
			reply(w, 400, errBody("bad_request", "set must be a data set name"))
			return
		}
		if lookup == nil {
			reply(w, 404, errBody("data_not_pulled", "Data barang belum pernah diterima lengkap dari pusat."))
			return
		}
		row, ok, err := lookup(set, item)
		if err != nil {
			reply(w, 500, errBody("read_failed", err.Error()))
			return
		}
		if !ok {
			reply(w, 404, errBody("item_not_found", "Barang "+item+" tidak ada di data perangkat ini."))
			return
		}
		l, err := lineFor(item, row)
		if err != nil {
			reply(w, 422, errBody("uom_not_weight", err.Error()))
			return
		}
		line = &l
	}
	wt, err := m.ReadWeight(ctx, name, readTimeout)
	if err != nil {
		code, status, msg := readError(err)
		reply(w, status, errBody(code, msg))
		return
	}
	out := map[string]any{"device": name, "weight": wt}
	extra := map[string]any{}
	if line != nil {
		l := line.withWeight(wt.MG)
		if (wt.MG+500)/1000 == 0 {
			reply(w, 409, errBody("weight_zero", "Berat terlalu kecil untuk satuan "+l.UOM+"."))
			return
		}
		out["line"] = l
		extra = map[string]any{"item": l.Item, "qty": l.Qty, "uom": l.UOM}
	}
	m.RecordWeight(name, wt, extra)
	reply(w, 200, out)
}

func readError(err error) (string, int, string) {
	switch {
	case errors.Is(err, ErrOffline):
		return "device_offline", 503, "Timbangan tidak tersambung. Periksa kabel dan nyalakan timbangan."
	case errors.Is(err, ErrNoReading):
		return "no_reading", 504, "Timbangan tidak mengirim berat. Periksa protokol dan baud rate di pengaturan."
	case errors.Is(err, ErrUnstable):
		return "weight_unstable", 409, "Berat belum stabil. Tunggu sebentar lalu coba lagi."
	case errors.Is(err, ErrNoWeight):
		return "weight_zero", 409, "Belum ada barang di timbangan."
	case errors.Is(err, ErrOverload):
		return "weight_overload", 409, "Barang melebihi kapasitas timbangan."
	case errors.Is(err, ErrScaleFault):
		return "scale_error", 409, "Timbangan melaporkan kesalahan. Nolkan (tare) atau nyalakan ulang timbangan."
	}
	return "read_failed", 500, err.Error()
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
