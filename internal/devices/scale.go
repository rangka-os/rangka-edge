package devices

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Scale protocols. Every one is deterministic text or a fixed HID report; a reading that does not parse is dropped,
// never guessed.
const (
	// ProtoASCII is the line protocol most retail and bench scales speak (CAS, A&D, Excell, Sonic, AND, many
	// Chinese indicators): "ST,GS,+  1.234kg", "US,NT,- 0.010 kg", "OL,GS,...", or a bare "  1.234 kg" line, sent
	// continuously or after a print key. ST stable, US unstable, OL overload; GS gross, NT net. Lines end in CR, LF
	// or both.
	ProtoASCII = "ascii"
	// ProtoSICS is Mettler Toledo MT-SICS: the agent sends "SI" (send immediate) and the scale answers
	// "S S      1.234 kg" (stable), "S D ..." (dynamic), "S +" (overload) or "S -" (underload).
	ProtoSICS = "mt-sics"
	// ProtoToledo is the Toledo 8217 protocol (also Mettler Toledo Ariva and many POS scales in "Toledo mode"): the
	// agent sends "W", the scale answers STX + weight (e.g. "01.234") + CR, or STX "?" + a status byte + CR while
	// the weight is moving (bit 0), over capacity (bit 1) or under zero (bit 2); the status byte is printable (bit 6
	// set: "A" moving, "B" over), so it never reads as STX. The unit is the scale's setting (unit, kg by default).
	ProtoToledo = "toledo"
	// ProtoNCI is the NCI / Weigh-Tronix protocol (also Avery Berkel and Brecknell POS scales): the agent sends
	// "W" CR, the scale answers LF + weight + unit + CR LF + two status bytes + CR ETX. Status byte 1: bit 0 motion,
	// bit 1 at zero; byte 2: bit 0 under capacity, bit 1 over capacity.
	ProtoNCI = "nci"
	// ProtoHIDScale is a USB HID scale (HID point of sale usage page 0x8D, e.g. Dymo, Stamps.com, Fairbanks): input
	// report 3 = [3, status, unit, exponent, weight low, weight high].
	ProtoHIDScale = "hid-scale"
)

// ScaleProtocols are the protocols a scale device can name.
var ScaleProtocols = []string{ProtoASCII, ProtoSICS, ProtoToledo, ProtoNCI, ProtoHIDScale}

// scaleDecoder turns bytes from a scale into readings.
type scaleDecoder interface {
	feed(b []byte) []Weight
	// poll is the request sent every poll interval (nil: the scale sends on its own)
	poll() []byte
}

func newScaleDecoder(proto, unit string) (scaleDecoder, error) {
	u := normUnit(unit)
	if unit != "" && u == "" {
		return nil, fmt.Errorf("unit %q: want kg, g, lb or oz", unit)
	}
	if u == "" {
		u = "kg"
	}
	switch proto {
	case ProtoASCII, "":
		return &lineScale{parse: parseASCII, unit: u}, nil
	case ProtoSICS:
		return &lineScale{parse: parseSICS, unit: u, req: []byte("SI\r\n")}, nil
	case ProtoToledo:
		return &frameScale{start: 0x02, end: '\r', parse: parseToledo, unit: u, req: []byte("W")}, nil
	case ProtoNCI:
		return &frameScale{start: '\n', end: 0x03, parse: parseNCI, unit: u, req: []byte("W\r")}, nil
	case ProtoHIDScale:
		return hidScale{}, nil
	}
	return nil, fmt.Errorf("scale protocol %q: want one of %s", proto, strings.Join(ScaleProtocols, ", "))
}

// maxFrame bounds a frame without its end byte (noise on a line at the wrong baud rate).
const maxFrame = 256

// lineScale splits on CR and LF.
type lineScale struct {
	buf   []byte
	parse func(line, unit string) (Weight, bool)
	unit  string
	req   []byte
}

func (s *lineScale) poll() []byte { return s.req }

func (s *lineScale) feed(b []byte) []Weight {
	var out []Weight
	for _, c := range b {
		if c == '\r' || c == '\n' {
			if len(s.buf) > 0 {
				if w, ok := s.parse(string(s.buf), s.unit); ok {
					out = append(out, w)
				}
			}
			s.buf = s.buf[:0]
			continue
		}
		if len(s.buf) >= maxFrame {
			s.buf = s.buf[:0]
		}
		s.buf = append(s.buf, c)
	}
	return out
}

// frameScale collects bytes from start to end.
type frameScale struct {
	start, end byte
	in         bool
	buf        []byte
	parse      func(frame []byte, unit string) (Weight, bool)
	unit       string
	req        []byte
}

func (s *frameScale) poll() []byte { return s.req }

func (s *frameScale) feed(b []byte) []Weight {
	var out []Weight
	for _, c := range b {
		switch {
		case c == s.start && (!s.in || s.start != '\n'):
			s.in, s.buf = true, s.buf[:0]
		case !s.in:
		case c == s.end:
			if w, ok := s.parse(s.buf, s.unit); ok {
				out = append(out, w)
			}
			s.in, s.buf = false, s.buf[:0]
		default:
			if len(s.buf) >= maxFrame {
				s.in, s.buf = false, s.buf[:0]
				continue
			}
			s.buf = append(s.buf, c)
		}
	}
	return out
}

var (
	reNumber = regexp.MustCompile(`([+-])?\s*([0-9]+(?:[.,][0-9]+)?|[.,][0-9]+)\s*(kg|KG|Kg|g|G|gr|lb|LB|lbs|oz|OZ)?`)
	reStatus = regexp.MustCompile(`\b(ST|US|OL|QT)\b`)
)

func weight(sign, num, unit string, stable bool, status string) (Weight, bool) {
	mg, val, err := toMG(sign+num, unit)
	if err != nil {
		return Weight{}, false
	}
	return Weight{MG: mg, Value: val, Unit: unit, Stable: stable && status == StatusOK, Status: status}, true
}

// parseASCII reads "ST,GS,+  1.234kg" and its relatives; without ST/US a line counts as stable (scales that send
// only on the print key or on a settled weight).
func parseASCII(line, unit string) (Weight, bool) {
	stable, status := true, StatusOK
	if m := reStatus.FindString(line); m != "" {
		switch m {
		case "US":
			stable, status = false, StatusMotion
		case "OL":
			return Weight{Unit: unit, Status: StatusOverload}, true
		}
	}
	if strings.Contains(line, "----") || strings.Contains(strings.ToUpper(line), "OVER") {
		return Weight{Unit: unit, Status: StatusOverload}, true
	}
	// the number is the last one on the line (an ID such as "1," or "No.12" may come first)
	all := reNumber.FindAllStringSubmatch(line, -1)
	if len(all) == 0 {
		return Weight{}, false
	}
	m := all[len(all)-1]
	u := unit
	if m[3] != "" {
		u = normUnit(m[3])
	}
	return weight(m[1], m[2], u, stable, status)
}

// parseSICS reads an MT-SICS answer to S or SI.
func parseSICS(line, unit string) (Weight, bool) {
	f := strings.Fields(line)
	if len(f) < 2 || (f[0] != "S" && f[0] != "SI") {
		return Weight{}, false
	}
	switch f[1] {
	case "+":
		return Weight{Unit: unit, Status: StatusOverload}, true
	case "-":
		return Weight{Unit: unit, Status: StatusUnderload}, true
	case "I":
		return Weight{Unit: unit, Status: StatusError}, true
	case "S", "D":
	default:
		return Weight{}, false
	}
	if len(f) < 3 {
		return Weight{}, false
	}
	u := unit
	if len(f) >= 4 {
		if n := normUnit(f[3]); n != "" {
			u = n
		}
	}
	stable := f[1] == "S"
	status := StatusOK
	if !stable {
		status = StatusMotion
	}
	return weight("", f[2], u, stable, status)
}

// parseToledo reads the 8217 answer between STX and CR.
func parseToledo(frame []byte, unit string) (Weight, bool) {
	s := strings.TrimSpace(string(frame))
	if strings.HasPrefix(s, "?") {
		if len(s) < 2 {
			return Weight{}, false
		}
		st := s[1]
		switch {
		case st&0x02 != 0:
			return Weight{Unit: unit, Status: StatusOverload}, true
		case st&0x04 != 0:
			return Weight{Unit: unit, Status: StatusUnderload}, true
		case st&0x01 != 0:
			return Weight{Unit: unit, Status: StatusMotion}, true
		}
		return Weight{Unit: unit, Status: StatusError}, true
	}
	if s == "" {
		return Weight{}, false
	}
	if !strings.Contains(s, ".") && len(s) == 5 { // 5 digits without a point: 3 decimals for kg, 2 for lb
		d := 3
		if unit == "lb" {
			d = 2
		}
		s = s[:5-d] + "." + s[5-d:]
	}
	if _, err := strconv.ParseFloat(s, 64); err != nil {
		return Weight{}, false
	}
	return weight("", s, unit, true, StatusOK)
}

// parseNCI reads "xxx.xxxkg\r\n" + status bytes + "\r" (the frame between LF and ETX).
func parseNCI(frame []byte, unit string) (Weight, bool) {
	lines := bytes.Split(bytes.TrimRight(frame, "\r"), []byte("\r\n"))
	if len(lines) < 2 {
		return Weight{}, false
	}
	st := lines[len(lines)-1]
	if len(st) < 2 {
		return Weight{}, false
	}
	switch {
	case st[1]&0x02 != 0:
		return Weight{Unit: unit, Status: StatusOverload}, true
	case st[1]&0x01 != 0:
		return Weight{Unit: unit, Status: StatusUnderload}, true
	case st[0]&0x0C != 0: // RAM or EEPROM error
		return Weight{Unit: unit, Status: StatusError}, true
	}
	m := reNumber.FindStringSubmatch(string(lines[0]))
	if m == nil {
		return Weight{}, false
	}
	u := unit
	if m[3] != "" {
		u = normUnit(m[3])
	}
	stable, status := st[0]&0x01 == 0, StatusOK
	if !stable {
		status = StatusMotion
	}
	return weight(m[1], m[2], u, stable, status)
}

// hidScale decodes HID POS scale report 3.
type hidScale struct{}

func (hidScale) poll() []byte { return nil }

// hidUnits are the HID POS weight unit codes this agent reads (others are dropped).
var hidUnits = map[byte]string{0x02: "g", 0x03: "kg", 0x0B: "oz", 0x0C: "lb"}

func (hidScale) feed(r []byte) []Weight {
	if len(r) < 6 || r[0] != 0x03 {
		return nil
	}
	unit := hidUnits[r[2]]
	if r[2] == 0x01 { // milligram
		unit = "g"
	}
	w := Weight{Unit: unit}
	switch r[1] {
	case 0x01, 0x07, 0x08: // fault, calibrate, re-zero
		w.Status = StatusError
		return []Weight{w}
	case 0x03:
		w.Status = StatusMotion
	case 0x05:
		w.Status = StatusUnderload
		return []Weight{w}
	case 0x06:
		w.Status = StatusOverload
		return []Weight{w}
	case 0x02, 0x04:
		w.Status, w.Stable = StatusOK, true
	default:
		return nil
	}
	if unit == "" {
		return nil
	}
	raw := int64(binary.LittleEndian.Uint16(r[4:6]))
	exp := int(int8(r[3]))
	if r[2] == 0x01 {
		exp -= 3
	}
	if r[1] == 0x02 {
		raw = 0
	}
	val := strconv.FormatInt(raw, 10)
	if exp < 0 {
		for len(val) <= -exp {
			val = "0" + val
		}
		val = val[:len(val)+exp] + "." + val[len(val)+exp:]
	} else if exp > 0 {
		val += strings.Repeat("0", exp)
	}
	mg, v, err := toMG(val, unit)
	if err != nil || math.Abs(float64(mg)) > 1e12 {
		return nil
	}
	w.MG, w.Value = mg, v
	return []Weight{w}
}

// pollEvery is the default poll interval of a polled scale.
const pollEvery = 250 * time.Millisecond
