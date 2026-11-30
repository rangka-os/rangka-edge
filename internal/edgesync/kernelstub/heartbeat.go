package kernelstub

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/rangka-os/rangka-edge/internal/edgesync"
)

// heartbeat stores the last heartbeat per device and answers as the kernel does (contract 0058 §11).
func (s *Stub) heartbeat(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.device(w, r) {
		return
	}
	var hb edgesync.Heartbeat
	if err := json.NewDecoder(r.Body).Decode(&hb); err != nil || hb.Queue.Pending < 0 {
		writeErr(w, 400, "payload_invalid", "Isi heartbeat tidak sah.")
		return
	}
	if s.beats == nil {
		s.beats = map[string]edgesync.Heartbeat{}
	}
	s.beats[s.tokens[strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")]] = hb
	writeJSON(w, 200, edgesync.HeartbeatResponse{OK: true, ServerTime: "2026-11-30T05:00:00Z", OfflineAfterS: 900})
}

// LastHeartbeat returns the last heartbeat of a device.
func (s *Stub) LastHeartbeat(deviceID string) (edgesync.Heartbeat, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	hb, ok := s.beats[deviceID]
	return hb, ok
}
