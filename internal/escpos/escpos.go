// Package escpos builds ESC/POS byte streams for thermal receipt printers (Epson TM, and the common 58 mm and 80 mm
// printers that follow the same command set) and decodes them back to text for the printer simulator and tests.
//
// The commands used are those every ESC/POS printer understands: initialise, alignment, emphasis, character size,
// line feeds, QR code (GS ( k, model 2), raster images (GS v 0, for a logo, and a QR code on printers without the
// native command or too long for it), code page selection (ESC t), partial cut and the drawer kick. Text goes out as
// printable ASCII by default: the printer's default code page differs between models, so letters outside ASCII are
// folded to their base letter and anything else becomes '?'. Receipts in Bahasa Indonesia need nothing more; a
// printer known to hold PC437, PC850, PC858 or WPC1252 can take CodePage to print accents (crème brûlée) as they are.
package escpos

import (
	"bytes"
	"strings"

	"github.com/rangka-os/rangka-edge/internal/qrcode"
)

// Columns per line in font A: 48 on 80 mm paper (576 dots / 12), 32 on 58 mm (384 dots / 12).
const (
	Cols80 = 48
	Cols58 = 32
)

// Align is a justification for ESC a.
type Align byte

const (
	Left   Align = 0
	Center Align = 1
	Right  Align = 2
)

const (
	esc = 0x1b
	gs  = 0x1d
	lf  = 0x0a
)

// Builder accumulates one print job. The zero value is not usable: use New.
type Builder struct {
	buf  bytes.Buffer
	cols int
	wide bool
	enc  map[rune]byte // the selected code page's letters above ASCII; nil folds them to ASCII
}

// New starts a job for a printer with cols columns in font A and initialises the printer (ESC @).
func New(cols int) *Builder {
	if cols <= 0 {
		cols = Cols80
	}
	b := &Builder{cols: cols}
	b.buf.Write([]byte{esc, '@'})
	return b
}

// Cols is the number of characters that fit on one line at the current size.
func (b *Builder) Cols() int {
	if b.wide {
		return b.cols / 2
	}
	return b.cols
}

// Align sets the justification of the following lines.
func (b *Builder) Align(a Align) *Builder {
	b.buf.Write([]byte{esc, 'a', byte(a)})
	return b
}

// Bold turns emphasis on or off.
func (b *Builder) Bold(on bool) *Builder {
	b.buf.Write([]byte{esc, 'E', boolByte(on)})
	return b
}

// Size sets double width and/or double height (GS !). Double width halves the columns per line.
func (b *Builder) Size(doubleWidth, doubleHeight bool) *Builder {
	var n byte
	if doubleWidth {
		n |= 0x10
	}
	if doubleHeight {
		n |= 0x01
	}
	b.wide = doubleWidth
	b.buf.Write([]byte{gs, '!', n})
	return b
}

// Line prints text and a line feed. Text longer than a line wraps at spaces (or hard, for one long word).
func (b *Builder) Line(text string) *Builder {
	for _, l := range Wrap(cleanWith(text, b.enc), b.Cols()) {
		b.buf.WriteString(l)
		b.buf.WriteByte(lf)
	}
	return b
}

// Pair prints left and right on one line, right flush to the margin (an amount next to its label). When both do not
// fit, left wraps and right goes on its own line(s), flush right.
func (b *Builder) Pair(left, right string) *Builder {
	left, right = cleanWith(left, b.enc), cleanWith(right, b.enc)
	w := b.Cols()
	if len(left)+1+len(right) <= w {
		b.buf.WriteString(left + strings.Repeat(" ", w-len(left)-len(right)) + right)
		b.buf.WriteByte(lf)
		return b
	}
	for _, l := range Wrap(left, w) {
		b.buf.WriteString(l)
		b.buf.WriteByte(lf)
	}
	for _, r := range Wrap(right, w) {
		if r == "" {
			continue
		}
		b.buf.WriteString(strings.Repeat(" ", w-len(r)) + r)
		b.buf.WriteByte(lf)
	}
	return b
}

// Rule prints a full-width line of ch ('-' or '=').
func (b *Builder) Rule(ch byte) *Builder {
	b.buf.WriteString(strings.Repeat(string(ch), b.Cols()))
	b.buf.WriteByte(lf)
	return b
}

// Feed prints n empty lines.
func (b *Builder) Feed(n int) *Builder {
	for i := 0; i < n; i++ {
		b.buf.WriteByte(lf)
	}
	return b
}

// QR prints data as a QR code with the printer's own command (GS ( k: model 2, error correction M), centred. Modules
// are 6 dots, or as many as let the symbol and its 4-module quiet zone fit the paper (a long QRIS payload on 58 mm
// paper), at least 1. Data over 700 bytes, which overruns the receive buffer of common 58 mm printers, prints as a
// raster image instead (QRImage). Empty data or data too long for any QR code prints nothing.
func (b *Builder) QR(data string) *Builder {
	if data == "" {
		return b
	}
	if len(data) > nativeQRMax {
		return b.QRImage(data)
	}
	c, err := qrcode.Encode([]byte(data), qrcode.M)
	if err != nil {
		return b
	}
	n := len(data) + 3
	b.Align(Center)
	b.buf.Write([]byte{gs, '(', 'k', 4, 0, 49, 65, 50, 0})                                  // model 2
	b.buf.Write([]byte{gs, '(', 'k', 3, 0, 49, 67, byte(NativeQRModule(c.Size, b.Dots()))}) // module size
	b.buf.Write([]byte{gs, '(', 'k', 3, 0, 49, 69, 49})                                     // error correction M
	b.buf.Write([]byte{gs, '(', 'k', byte(n % 256), byte(n / 256), 49, 80, 48})
	b.buf.WriteString(data)
	b.buf.Write([]byte{gs, '(', 'k', 3, 0, 49, 81, 48}) // print
	b.buf.WriteByte(lf)
	return b
}

// NativeQRModule is the module size (dots) QR asks the printer for: 6, or the largest that fits a symbol of size
// modules plus its quiet zone in dots, at least 1. The printer may pick a smaller symbol than this package's
// byte-mode encoder for the same data (alphanumeric mode), never a larger one, so the code always fits.
func NativeQRModule(size, dots int) int {
	return max(1, min(6, dots/(size+8)))
}

// Cut feeds past the tear bar and cuts the paper, leaving a small hinge (GS V 66 n).
func (b *Builder) Cut() *Builder {
	b.buf.Write([]byte{gs, 'V', 66, 3})
	return b
}

// OpenDrawer kicks the cash drawer on pin 2 (ESC p 0, 25 ms on, 250 ms off).
func (b *Builder) OpenDrawer() *Builder {
	b.buf.Write([]byte{esc, 'p', 0, 25, 250})
	return b
}

// Bytes is the job so far.
func (b *Builder) Bytes() []byte { return b.buf.Bytes() }

func boolByte(on bool) byte {
	if on {
		return 1
	}
	return 0
}

// fold maps the Latin letters with accents that show up in names and menus to their base letter.
var fold = map[rune]byte{}

func init() {
	for base, set := range map[byte]string{
		'a': "àáâãäåā", 'A': "ÀÁÂÃÄÅĀ", 'c': "çć", 'C': "ÇĆ", 'e': "èéêëē", 'E': "ÈÉÊËĒ", 'i': "ìíîïī", 'I': "ÌÍÎÏĪ",
		'n': "ñ", 'N': "Ñ", 'o': "òóôõöøō", 'O': "ÒÓÔÕÖØŌ", 'u': "ùúûüū", 'U': "ÙÚÛÜŪ", 'y': "ýÿ", 'Y': "Ý",
	} {
		for _, r := range set {
			fold[r] = base
		}
	}
}

// Clean folds text to printable ASCII: accents dropped (é -> e), tabs and newlines become spaces, emoji and their
// joiners dropped with the space they leave ("Nasi 🍚 goreng" prints "Nasi goreng"), other runes '?'.
func Clean(s string) string { return cleanWith(s, nil) }

// cleanWith is Clean with the letters of a selected code page kept as their byte in that page.
func cleanWith(s string, enc map[rune]byte) string {
	out := make([]byte, 0, len(s))
	dropped := false // the last rune was an emoji: the space it leaves behind is not doubled
	for _, r := range s {
		if emoji(r) {
			if n := len(out); n > 0 && out[n-1] == ' ' {
				out = out[:n-1]
			}
			dropped = true
			continue
		}
		var c byte
		if e, ok := enc[r]; ok {
			c = e
		} else if f, ok := fold[r]; ok {
			c = f
		} else {
			switch {
			case r == '\t' || r == '\n' || r == '\r':
				c = ' '
			case r == '–' || r == '—':
				c = '-'
			case r == '‘' || r == '’':
				c = '\''
			case r == '“' || r == '”':
				c = '"'
			case r >= 0x20 && r < 0x7f:
				c = byte(r)
			default:
				c = '?'
			}
		}
		if c == ' ' && dropped && len(out) == 0 {
			continue
		}
		dropped = false
		out = append(out, c)
	}
	return string(out)
}

// emoji reports the pictographs a thermal printer cannot draw and a reader does not miss: the emoji planes
// U+1F000-U+1FAFF, misc symbols and dingbats U+2600-U+27BF, variation selectors U+FE00-U+FE0F, the zero-width joiner,
// skin tones and tags (U+E0000-U+E007F). Ranges, not Unicode categories, so printer-escpos.js matches byte for byte.
func emoji(r rune) bool {
	return (r >= 0x1F000 && r <= 0x1FAFF) || (r >= 0x2600 && r <= 0x27BF) || (r >= 0xFE00 && r <= 0xFE0F) ||
		r == 0x200D || (r >= 0xE0000 && r <= 0xE007F)
}

// Wrap splits ASCII text into lines of at most w characters, breaking at spaces where it can.
func Wrap(s string, w int) []string {
	if w <= 0 {
		return []string{s}
	}
	if s == "" {
		return []string{""}
	}
	var out []string
	for len(s) > w {
		cut := strings.LastIndexByte(s[:w+1], ' ')
		if cut <= 0 {
			out = append(out, s[:w])
			s = s[w:]
			continue
		}
		out = append(out, strings.TrimRight(s[:cut], " "))
		s = strings.TrimLeft(s[cut:], " ")
	}
	return append(out, s)
}
