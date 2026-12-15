// Package printersim is a network receipt printer for tests and demos: it takes a job on a raw TCP connection (port
// 9100 style) and answers the ESC/POS real-time status queries (DLE EOT 1 to 4) that come before it, with the paper,
// cover and error state it is set to. `rangka-edge printer-sim` and the Go tests use it.
package printersim

import (
	"bufio"
	"io"
	"net"
	"sync"
	"time"
)

// Paper states.
const (
	PaperOK      = "ok"
	PaperNearEnd = "near_end"
	PaperOut     = "out"
)

// Printer is the simulated printer's state. The zero value is a ready printer with paper that answers status queries.
type Printer struct {
	mu        sync.Mutex
	paper     string
	coverOpen bool
	err       bool
	silent    bool
	queries   int
}

// SetPaper sets the paper sensor: PaperOK, PaperNearEnd or PaperOut.
func (p *Printer) SetPaper(s string) { p.mu.Lock(); p.paper = s; p.mu.Unlock() }

// SetCoverOpen opens or closes the cover.
func (p *Printer) SetCoverOpen(v bool) { p.mu.Lock(); p.coverOpen = v; p.mu.Unlock() }

// SetError raises or clears an error (reported as auto-recoverable, as a print head that is too hot).
func (p *Printer) SetError(v bool) { p.mu.Lock(); p.err = v; p.mu.Unlock() }

// SetSilent makes the printer ignore status queries, as a printer without a back channel.
func (p *Printer) SetSilent(v bool) { p.mu.Lock(); p.silent = v; p.mu.Unlock() }

// Queries is how many status queries it answered.
func (p *Printer) Queries() int { p.mu.Lock(); defer p.mu.Unlock(); return p.queries }

// Answer is the byte a real printer in this state sends for DLE EOT n, and false when it stays silent.
func (p *Printer) Answer(n byte) (byte, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.silent || n < 1 || n > 4 {
		return 0, false
	}
	p.queries++
	out := p.paper == PaperOut
	b := byte(0x12)
	switch n {
	case 1:
		if out || p.coverOpen || p.err {
			b |= 0x08 // offline
		}
	case 2:
		if p.coverOpen {
			b |= 0x04
		}
		if out {
			b |= 0x20
		}
		if p.err {
			b |= 0x40
		}
	case 3:
		if p.err {
			b |= 0x40
		}
	case 4:
		if out || p.paper == PaperNearEnd {
			b |= 0x0c
		}
		if out {
			b |= 0x60
		}
	}
	return b, true
}

// Serve reads one connection until the client closes its side (or idle passes without a byte), answers every DLE EOT
// before the job, and returns the job: the bytes after the status queries, with the leading NUL wake preamble kept.
// Queries inside the job are not looked for (a raster image may hold the same bytes).
func (p *Printer) Serve(conn net.Conn, idle time.Duration) ([]byte, error) {
	r := bufio.NewReader(conn)
	var job []byte
	inPrefix := true
	var pend []byte // a DLE or DLE EOT seen in the prefix, waiting for its next byte
	for {
		if idle > 0 {
			_ = conn.SetReadDeadline(time.Now().Add(idle))
		}
		c, err := r.ReadByte()
		if err != nil {
			job = append(job, pend...)
			if err == io.EOF {
				return job, nil
			}
			return job, err
		}
		if !inPrefix {
			job = append(job, c)
			continue
		}
		switch {
		case len(pend) == 0 && c == 0x10:
			pend = append(pend, c)
		case len(pend) == 1 && c == 0x04:
			pend = append(pend, c)
		case len(pend) == 2:
			pend = pend[:0]
			if b, ok := p.Answer(c); ok {
				if _, err := conn.Write([]byte{b}); err != nil {
					return job, err
				}
			}
		case len(pend) == 0 && c == 0:
			job = append(job, c)
		default:
			job = append(append(job, pend...), c)
			pend = pend[:0]
			inPrefix = false
		}
	}
}
