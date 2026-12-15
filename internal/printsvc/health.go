package printsvc

import (
	"context"
	"errors"
	"sort"
	"sync"
	"time"

	"github.com/rangka-os/rangka-edge/internal/transport"
)

// DefaultStatusEvery is how often serve asks its printers for their real-time status.
const DefaultStatusEvery = 30 * time.Second

// PrinterHealth is a printer's state on this Edge, for the heartbeat (contract 0058 §11): the last print's outcome,
// overridden by a newer status poll when the printer answers DLE EOT (rangka-edge#12) or cannot be reached.
type PrinterHealth struct {
	Name   string `json:"name"`
	Status string `json:"status"` // ok | error | unknown (configured, nothing printed or answered yet)
	Error  string `json:"error"`
	// From the last status poll the printer answered; empty when it does not speak DLE EOT.
	Paper     string     `json:"paper,omitempty"` // ok | near_end | out
	Cover     string     `json:"cover,omitempty"` // closed | open
	Online    *bool      `json:"online,omitempty"`
	CheckedAt *time.Time `json:"checked_at,omitempty"`
}

type outcome struct {
	h  PrinterHealth
	at time.Time
}

type probe struct {
	st  transport.Status
	err error
	at  time.Time
}

func (s *Service) noteOutcome(j Job, err error) {
	name, _, perr := s.Config.PrinterFor(j.Layout, j.Printer)
	if perr != nil {
		return
	}
	h := PrinterHealth{Name: name, Status: "ok"}
	if err != nil {
		h.Status, h.Error = "error", err.Error()
	}
	s.healthMu.Lock()
	defer s.healthMu.Unlock()
	if s.health == nil {
		s.health = map[string]outcome{}
	}
	s.health[name] = outcome{h: h, at: s.now()}
}

// Health lists every configured printer with its state, sorted by name.
func (s *Service) Health() []PrinterHealth {
	s.healthMu.Lock()
	defer s.healthMu.Unlock()
	names := make([]string, 0, len(s.Config.Printers))
	for n := range s.Config.Printers {
		names = append(names, n)
	}
	sort.Strings(names)
	out := make([]PrinterHealth, 0, len(names))
	for _, n := range names {
		h, at := PrinterHealth{Name: n, Status: "unknown"}, time.Time{}
		if o, ok := s.health[n]; ok {
			h, at = o.h, o.at
		}
		if pr, ok := s.probes[n]; ok {
			newer := !pr.at.Before(at)
			switch {
			case pr.err == nil:
				t, online := pr.at.UTC(), !pr.st.Offline
				h.Paper, h.Cover, h.Online, h.CheckedAt = pr.st.Paper(), pr.st.Cover(), &online, &t
				if newer {
					h.Status, h.Error = "ok", ""
					if e := pr.st.Problem(); e != nil {
						h.Status, h.Error = "error", e.Error()
					}
				}
			case errors.Is(pr.err, transport.ErrNoAnswer):
				// no back channel: the last print decides, as before status polls
			case newer:
				h.Status, h.Error = "error", pr.err.Error() // unreachable: switched off or unplugged
			}
		}
		out = append(out, h)
	}
	return out
}

func (s *Service) addrLock(addr string) *sync.Mutex {
	s.locksMu.Lock()
	defer s.locksMu.Unlock()
	if s.locks == nil {
		s.locks = map[string]*sync.Mutex{}
	}
	l, ok := s.locks[addr]
	if !ok {
		l = &sync.Mutex{}
		s.locks[addr] = l
	}
	return l
}

func (s *Service) statusLoop(ctx context.Context) {
	every := s.StatusEvery
	if every == 0 {
		every = DefaultStatusEvery
	}
	if every < 0 {
		return
	}
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		s.PollStatus(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// PollStatus asks every printer that can answer for its real-time status, each address once and all at the same
// time. A printer busy with a job is skipped this round (the job's own check covers it); one whose address cannot
// be asked (a plain file, ?status=0) keeps its last print outcome only.
func (s *Service) PollStatus(ctx context.Context) {
	open := s.Open
	if open == nil {
		open = transport.OpenPrinter
	}
	byAddr := map[string][]string{}
	for n, a := range s.Config.Printers {
		byAddr[a] = append(byAddr[a], n)
	}
	var wg sync.WaitGroup
	for addr, names := range byAddr {
		p, err := open(addr)
		if err != nil {
			continue
		}
		sr, ok := p.(transport.StatusReader)
		if !ok {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			l := s.addrLock(addr)
			if !l.TryLock() {
				return
			}
			pctx, cancel := context.WithTimeout(ctx, 10*time.Second)
			st, err := sr.Status(pctx)
			cancel()
			l.Unlock()
			if errors.Is(err, transport.ErrStatusUnsupported) || ctx.Err() != nil {
				return
			}
			s.healthMu.Lock()
			defer s.healthMu.Unlock()
			if s.probes == nil {
				s.probes = map[string]probe{}
			}
			for _, n := range names {
				s.probes[n] = probe{st: st, err: err, at: s.now()}
			}
		}()
	}
	wg.Wait()
}
