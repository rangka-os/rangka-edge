package escpos

import (
	"fmt"
	"sort"
	"strings"
)

//go:generate sh -c "python3 testdata/gen_codepages.py > codepages.go && gofmt -w codepages.go"

// codePage is one code page: its ESC t number on Epson-compatible printers and the runes it holds above ASCII.
type codePage struct {
	n     byte
	runes map[rune]byte
}

// CodePages are the names CodePage knows, sorted.
func CodePages() []string {
	out := make([]string, 0, len(codePages))
	for name := range codePages {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

// CodePageNumber is the ESC t number of a code page on Epson and the printers that copy its table (0 for PC437, 2 for
// PC850, 16 for WPC1252, 19 for PC858); ok is false for a name CodePage does not know.
func CodePageNumber(name string) (n byte, ok bool) {
	p, ok := codePages[name]
	return p.n, ok
}

// CodePage selects a code page on the printer (ESC t n: n is the printer's own number for it, see CodePageNumber) and
// prints the runes that page holds as their byte in it from here on; other letters still fold to ASCII. An unknown
// name is an error and changes nothing.
func (b *Builder) CodePage(name string, n byte) error {
	p, ok := codePages[name]
	if !ok {
		return fmt.Errorf("escpos: unknown code page %q (%s)", name, strings.Join(CodePages(), ", "))
	}
	b.buf.Write([]byte{esc, 't', n})
	b.enc = p.runes
	return nil
}
