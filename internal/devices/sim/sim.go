// Package sim stands in for a weighing scale and a serial barcode scanner: `rangka-edge device-sim` serves them on
// TCP for manual tests, and the tests run them over in-memory pipes.
package sim

import (
	"bufio"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"
)

// Scale is a simulated scale speaking one protocol (ascii continuous, mt-sics, toledo or nci polled).
type Scale struct {
	Protocol string        // ascii | mt-sics | toledo | nci
	Every    time.Duration // ascii: how often it sends a line (100 ms by default)

	mu     sync.Mutex
	kg     string // decimal kg, e.g. "1.234"
	stable bool
}

// Set puts a weight (kg as decimal text) on the scale; stable false makes it read as still moving.
func (s *Scale) Set(kg string, stable bool) {
	s.mu.Lock()
	s.kg, s.stable = kg, stable
	s.mu.Unlock()
}

func (s *Scale) get() (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.kg == "" {
		return "0.000", true
	}
	return s.kg, s.stable
}

// Frame is what the scale sends for its current weight.
func (s *Scale) Frame() []byte {
	kg, stable := s.get()
	switch s.Protocol {
	case "mt-sics":
		st := "S"
		if !stable {
			st = "D"
		}
		return []byte(fmt.Sprintf("S %s %10s kg\r\n", st, kg))
	case "toledo":
		if !stable {
			return []byte("\x02?A\r")
		}
		return []byte(fmt.Sprintf("\x02%06s\r", kg))
	case "nci":
		st := "0"
		if !stable {
			st = "1"
		}
		return []byte(fmt.Sprintf("\n%07skg\r\n%s0\r\x03", kg, st))
	}
	st := "ST"
	if !stable {
		st = "US"
	}
	return []byte(fmt.Sprintf("%s,GS,+%8skg\r\n", st, kg))
}

// Serve talks to one connection until it fails or stop closes: an ascii scale sends every Every; a polled one
// answers each request (SI, W or W CR).
func (s *Scale) Serve(rw io.ReadWriter, stop <-chan struct{}) error {
	if s.Protocol == "" || s.Protocol == "ascii" {
		every := s.Every
		if every == 0 {
			every = 100 * time.Millisecond
		}
		t := time.NewTicker(every)
		defer t.Stop()
		for {
			select {
			case <-stop:
				return nil
			case <-t.C:
				if _, err := rw.Write(s.Frame()); err != nil {
					return err
				}
			}
		}
	}
	buf := make([]byte, 64)
	pending := ""
	for {
		n, err := rw.Read(buf)
		if err != nil {
			return err
		}
		pending += string(buf[:n])
		for {
			var req string
			switch s.Protocol {
			case "toledo":
				i := strings.IndexByte(pending, 'W')
				if i < 0 {
					pending = ""
				} else {
					req, pending = "W", pending[i+1:]
				}
			default: // mt-sics and nci end requests in CR (LF)
				i := strings.IndexByte(pending, '\r')
				if i >= 0 {
					req, pending = strings.TrimSpace(pending[:i]), strings.TrimLeft(pending[i+1:], "\n")
				}
			}
			if req == "" {
				break
			}
			if _, err := rw.Write(s.Frame()); err != nil {
				return err
			}
		}
	}
}

// Scanner writes codes as a serial scanner does: the code and CR LF.
type Scanner struct {
	mu sync.Mutex
	w  io.Writer
}

// Attach sets the connection the codes go to.
func (s *Scanner) Attach(w io.Writer) {
	s.mu.Lock()
	s.w = w
	s.mu.Unlock()
}

// Scan sends one code.
func (s *Scanner) Scan(code string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.w == nil {
		return io.ErrClosedPipe
	}
	_, err := io.WriteString(s.w, code+"\r\n")
	return err
}

// ReadLines calls fn for each line of r (the device-sim prompt).
func ReadLines(r io.Reader, fn func(string)) {
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		fn(strings.TrimSpace(sc.Text()))
	}
}
