package devices

import (
	"fmt"
	"strings"
)

// Scanner protocols.
const (
	// ProtoLine is a serial (or TCP) scanner: the code followed by CR, LF or both, the factory suffix of every
	// common scanner (Honeywell, Zebra, Datalogic, Netum, Eyoyo, Panda). A code without a suffix is taken once the
	// line has been quiet for 100 ms.
	ProtoLine = "line"
	// ProtoHIDKeyboard is a USB scanner in keyboard mode read through its HID device (Linux hidraw): boot keyboard
	// reports, US layout, Enter ends the code. The keys also reach the focused window; switch the scanner to HID POS
	// mode where it has one.
	ProtoHIDKeyboard = "hid-keyboard"
	// ProtoHIDPOS is a USB scanner in HID POS mode (usage page 0x8C, e.g. Honeywell "USB HID POS"): input report 2 =
	// [2, length, data..., ..., flags], bit 0 of the last byte meaning more reports of the same code follow.
	ProtoHIDPOS = "hid-pos"
)

// ScannerProtocols are the protocols a scanner device can name.
var ScannerProtocols = []string{ProtoLine, ProtoHIDKeyboard, ProtoHIDPOS}

// Scan is one code read by a scanner.
type Scan struct {
	Code      string `json:"code"`                // as sent, without the suffix; a GS1 code keeps its ]C1 or ]d2 prefix
	Symbology string `json:"symbology,omitempty"` // from an AIM identifier prefix (]E0 ean13, ]C0 code128, ...), else ""
}

// maxCode bounds a code (a QR code with a long URL fits; noise does not grow without end).
const maxCode = 2048

type scanDecoder interface {
	feed(b []byte) []Scan
	// idle is called after a quiet period; a decoder holding a code without its suffix gives it up then
	idle() []Scan
}

func newScanDecoder(proto string) (scanDecoder, error) {
	switch proto {
	case ProtoLine, "":
		return &lineScan{}, nil
	case ProtoHIDKeyboard:
		return &kbdScan{}, nil
	case ProtoHIDPOS:
		return &posScan{}, nil
	}
	return nil, fmt.Errorf("scanner protocol %q: want one of %s", proto, strings.Join(ScannerProtocols, ", "))
}

// aim names the AIM symbology identifiers of common retail codes.
var aim = map[string]string{"]E0": "ean13", "]E4": "ean8", "]E3": "ean13", "]C0": "code128", "]C1": "gs1-128",
	"]A0": "code39", "]I0": "itf", "]Q1": "qr", "]Q3": "qr", "]d1": "datamatrix", "]d2": "gs1-datamatrix",
	"]e0": "gs1-databar", "]F0": "codabar", "]X0": "upc"}

// newScan cleans a code: control characters other than GS (the GS1 separator) are dropped, an AIM prefix becomes the
// symbology. GS1 prefixes stay in the code because the screen parses them (scan.js parseGS1).
func newScan(raw string) (Scan, bool) {
	var b strings.Builder
	for _, r := range raw {
		if r < 0x20 && r != 0x1d || r == 0x7f {
			continue
		}
		b.WriteRune(r)
	}
	code := strings.TrimSpace(b.String())
	if code == "" {
		return Scan{}, false
	}
	s := Scan{Code: code}
	if len(code) > 3 && code[0] == ']' {
		if sym, ok := aim[code[:3]]; ok {
			s.Symbology = sym
			if !strings.HasPrefix(sym, "gs1") {
				s.Code = code[3:]
			}
		}
	}
	return s, s.Code != ""
}

type lineScan struct{ buf []byte }

func (s *lineScan) feed(b []byte) []Scan {
	var out []Scan
	for _, c := range b {
		if c == '\r' || c == '\n' {
			out = append(out, s.flush()...)
			continue
		}
		if len(s.buf) < maxCode {
			s.buf = append(s.buf, c)
		}
	}
	return out
}

func (s *lineScan) flush() []Scan {
	raw := string(s.buf)
	s.buf = s.buf[:0]
	if sc, ok := newScan(raw); ok {
		return []Scan{sc}
	}
	return nil
}

func (s *lineScan) idle() []Scan { return s.flush() }

// kbdScan decodes boot keyboard reports [modifiers, 0, k1..k6], optionally with report ID 1 in front.
type kbdScan struct {
	prev [6]byte
	buf  []byte
}

const (
	keyEnter       = 0x28
	keyKeypadEnter = 0x58
)

var kbdPlain = map[byte]byte{0x2c: ' ', 0x2d: '-', 0x2e: '=', 0x2f: '[', 0x30: ']', 0x31: '\\', 0x33: ';', 0x34: '\'',
	0x35: '`', 0x36: ',', 0x37: '.', 0x38: '/', 0x54: '/', 0x55: '*', 0x56: '-', 0x57: '+', 0x63: '.'}
var kbdShift = map[byte]byte{0x1e: '!', 0x1f: '@', 0x20: '#', 0x21: '$', 0x22: '%', 0x23: '^', 0x24: '&', 0x25: '*',
	0x26: '(', 0x27: ')', 0x2c: ' ', 0x2d: '_', 0x2e: '+', 0x2f: '{', 0x30: '}', 0x31: '|', 0x33: ':', 0x34: '"',
	0x35: '~', 0x36: '<', 0x37: '>', 0x38: '?'}

func kbdChar(k byte, shift bool) (byte, bool) {
	switch {
	case k >= 0x04 && k <= 0x1d:
		c := 'a' + k - 0x04
		if shift {
			c -= 'a' - 'A'
		}
		return c, true
	case k >= 0x1e && k <= 0x27 && !shift:
		return "1234567890"[k-0x1e], true
	case k >= 0x59 && k <= 0x62: // keypad 1-9, 0
		return "1234567890"[k-0x59], true
	}
	if shift {
		c, ok := kbdShift[k]
		return c, ok
	}
	c, ok := kbdPlain[k]
	return c, ok
}

func (s *kbdScan) feed(r []byte) []Scan {
	if len(r) == 9 && r[0] == 0x01 {
		r = r[1:]
	}
	if len(r) != 8 {
		return nil
	}
	shift := r[0]&0x22 != 0
	var out []Scan
	var keys [6]byte
	copy(keys[:], r[2:8])
	for _, k := range keys {
		if k == 0 || k == 1 { // none, or roll-over error
			continue
		}
		held := false
		for _, p := range s.prev {
			held = held || p == k
		}
		if held {
			continue
		}
		if k == keyEnter || k == keyKeypadEnter {
			raw := string(s.buf)
			s.buf = s.buf[:0]
			if sc, ok := newScan(raw); ok {
				out = append(out, sc)
			}
			continue
		}
		if c, ok := kbdChar(k, shift); ok && len(s.buf) < maxCode {
			s.buf = append(s.buf, c)
		}
	}
	s.prev = keys
	return out
}

func (s *kbdScan) idle() []Scan {
	raw := string(s.buf)
	s.buf = s.buf[:0]
	if sc, ok := newScan(raw); ok {
		return []Scan{sc}
	}
	return nil
}

// posScan decodes HID POS scanner reports.
type posScan struct{ buf []byte }

func (s *posScan) feed(r []byte) []Scan {
	if len(r) < 3 || r[0] != 0x02 {
		return nil
	}
	n := int(r[1])
	if n > len(r)-2 {
		n = len(r) - 2
	}
	if len(s.buf)+n <= maxCode {
		s.buf = append(s.buf, r[2:2+n]...)
	}
	if len(r) > 2+n && r[len(r)-1]&0x01 != 0 { // more of this code follows
		return nil
	}
	raw := string(s.buf)
	s.buf = s.buf[:0]
	if sc, ok := newScan(raw); ok {
		return []Scan{sc}
	}
	return nil
}

func (s *posScan) idle() []Scan {
	raw := string(s.buf)
	s.buf = s.buf[:0]
	if sc, ok := newScan(raw); ok {
		return []Scan{sc}
	}
	return nil
}
