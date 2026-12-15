package transport

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sync"
	"time"
)

// Real-time status (ESC/POS DLE EOT n, rangka-edge#12). A printer that speaks it answers each query with one byte at
// once, even while it prints or is offline; bits 1 and 4 of every answer are set and bit 7 is clear. One that does not
// answer (a printer without a back channel, a converter that only forwards bytes) is reported as unknown and still
// gets its jobs: status never blocks printing.
var (
	dleEOT2 = []byte{0x10, 0x04, 0x02} // offline cause
	dleEOT3 = []byte{0x10, 0x04, 0x03} // error cause
)

// Status is a printer's answer to DLE EOT 1 to 4. Answered counts the queries it answered, in order; a field that comes
// from a query it did not answer is false (Paper and Cover then say "").
type Status struct {
	Answered     int  // 1..4; QueryStatus fails when the printer does not answer the first
	Offline      bool // DLE EOT 1 bit 3
	CoverOpen    bool // DLE EOT 2 bit 2
	PaperStop    bool // DLE EOT 2 bit 5: printing stopped because the paper ran out
	Error        bool // DLE EOT 2 bit 6: an error occurred (DLE EOT 3 says which)
	CutterError  bool // DLE EOT 3 bit 3
	Unrecovered  bool // DLE EOT 3 bit 5: an unrecoverable error
	AutoRecover  bool // DLE EOT 3 bit 6: an auto-recoverable error (the head is too hot ...)
	PaperNearEnd bool // DLE EOT 4 bits 2 and 3
	PaperEnd     bool // DLE EOT 4 bits 5 and 6
	Bytes        [4]byte
}

// Paper is "ok", "near_end" or "out", or "" when the printer did not answer the queries that say it.
func (s Status) Paper() string {
	switch {
	case s.PaperEnd || s.PaperStop:
		return "out"
	case s.Answered >= 4 && s.PaperNearEnd:
		return "near_end"
	case s.Answered >= 4:
		return "ok"
	}
	return ""
}

// Cover is "open" or "closed", or "" when the printer did not answer DLE EOT 2.
func (s Status) Cover() string {
	switch {
	case s.Answered < 2:
		return ""
	case s.CoverOpen:
		return "open"
	}
	return "closed"
}

// Problem is the reason the printer cannot print now, or nil: paper out first, then the cover, an error, offline.
// Paper near its end still prints.
func (s Status) Problem() error {
	switch {
	case s.Paper() == "out":
		return ErrPaperOut
	case s.CoverOpen:
		return ErrCoverOpen
	case s.CutterError:
		return fmt.Errorf("%w: the auto cutter is jammed", ErrPrinterError)
	case s.Unrecovered:
		return fmt.Errorf("%w: unrecoverable, switch the printer off and on", ErrPrinterError)
	case s.AutoRecover:
		return fmt.Errorf("%w: the print head is too hot, it resumes by itself", ErrPrinterError)
	case s.Error:
		return ErrPrinterError
	case s.Offline:
		return ErrOffline
	}
	return nil
}

var (
	// ErrCoverOpen is a printer whose cover is open.
	ErrCoverOpen = errors.New("printer cover is open")
	// ErrPrinterError is a printer that reports an error.
	ErrPrinterError = errors.New("printer reports an error")
	// ErrOffline is a printer that says it is offline (the feed button held, or a cause it does not name).
	ErrOffline = errors.New("printer is offline")
	// ErrStatusUnsupported is a printer address that cannot be asked for its status (a plain file, ?status=0).
	ErrStatusUnsupported = errors.New("printer status is not available on this address")
)

// StatusReader is a printer that can be asked for its real-time status outside a job.
type StatusReader interface {
	Status(ctx context.Context) (Status, error)
}

// QueryStatus asks DLE EOT 1, 2, 3 and 4 in turn, each answered within timeout. A printer that does not answer DLE EOT
// 1 (or answers a byte that is not a status) fails with ErrNoAnswer; one that stops answering after it is reported
// with what it said so far, and no further query is sent (a late answer would be read as the next one's).
func QueryStatus(ctx context.Context, rw io.ReadWriter, timeout time.Duration) (Status, error) {
	var s Status
	for i, q := range [][]byte{dleEOT1, dleEOT2, dleEOT3, dleEOT4} {
		b, err := query(ctx, rw, q, timeout)
		if err == nil && (b&0x12 != 0x12 || b&0x80 != 0) {
			err = fmt.Errorf("printer answered 0x%02x, not an ESC/POS status: %w", b, ErrNoAnswer)
		}
		if err != nil {
			if i == 0 {
				return s, err
			}
			return s, nil
		}
		s.Bytes[i], s.Answered = b, i+1
		switch i {
		case 0:
			s.Offline = b&0x08 != 0
		case 1:
			s.CoverOpen, s.PaperStop, s.Error = b&0x04 != 0, b&0x20 != 0, b&0x40 != 0
		case 2:
			s.CutterError, s.Unrecovered, s.AutoRecover = b&0x08 != 0, b&0x20 != 0, b&0x40 != 0
		case 3:
			s.PaperNearEnd, s.PaperEnd = b&0x0c == 0x0c, b&0x60 == 0x60
		}
	}
	return s, nil
}

// silentFor is how long a network printer that did not answer DLE EOT 1 before a job gets its next jobs without
// being asked (each ask costs the status timeout); the status poll asks it again meanwhile and clears it on an answer.
const silentFor = 5 * time.Minute

var silent sync.Map // tcp address -> time.Time until which jobs skip the status query

func markSilent(addr string, now time.Time) { silent.Store(addr, now.Add(silentFor)) }
func clearSilent(addr string)               { silent.Delete(addr) }
func isSilent(addr string, now time.Time) bool {
	v, ok := silent.Load(addr)
	return ok && now.Before(v.(time.Time))
}
