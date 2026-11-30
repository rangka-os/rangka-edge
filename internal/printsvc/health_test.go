package printsvc

import (
	"errors"
	"testing"
)

func TestHealthReportsTheLastOutcomePerPrinter(t *testing.T) {
	s := &Service{Config: Config{Printers: map[string]string{"dapur": "tcp://10.0.0.2:9100", "kasir": "tcp://10.0.0.1:9100"},
		Layouts: map[string]string{"receipt": "kasir", "kitchen": "dapur"}}}
	h := s.Health()
	if len(h) != 2 || h[0].Name != "dapur" || h[0].Status != "unknown" || h[1].Status != "unknown" {
		t.Fatalf("before printing: %+v", h)
	}
	s.noteOutcome(Job{Request: Request{Layout: "receipt"}}, errors.New("Bluetooth terputus"))
	s.noteOutcome(Job{Request: Request{Layout: "kitchen"}}, nil)
	h = s.Health()
	if h[0].Status != "ok" || h[1].Status != "error" || h[1].Error != "Bluetooth terputus" {
		t.Fatalf("after printing: %+v", h)
	}
	s.noteOutcome(Job{Request: Request{Layout: "receipt"}}, nil) // paper back in: the next good print clears the error
	if h = s.Health(); h[1].Status != "ok" || h[1].Error != "" {
		t.Fatalf("after a good print: %+v", h)
	}
}
