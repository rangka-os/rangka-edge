package escpos

import (
	"fmt"
	"strings"
)

// Decode renders an ESC/POS byte stream as plain text, the way the paper would read: commands it knows are dropped or
// shown as markers ([POTONG], [LACI], [QR ...], [GAMBAR wxh] per image), double width text is shown as is. It is what the printer simulator shows
// and what tests compare. Unknown ESC or GS commands become [ESC x] / [GS x] so nothing is silently lost.
func Decode(b []byte) string {
	var out strings.Builder
	for i := 0; i < len(b); i++ {
		c := b[i]
		switch c {
		case esc:
			if i+1 >= len(b) {
				return out.String()
			}
			switch b[i+1] {
			case '@':
				i++
			case 'a', 'E', '!', 'M', '-', 'd', 't':
				i += 2
			case 'p':
				out.WriteString("[LACI]\n")
				i += 4
			default:
				fmt.Fprintf(&out, "[ESC %q]", b[i+1])
				i++
			}
		case gs:
			if i+1 >= len(b) {
				return out.String()
			}
			switch b[i+1] {
			case '!':
				i += 2
			case 'v':
				// GS v 0 m xL xH yL yH [data]: a raster image band
				if i+7 >= len(b) {
					return out.String()
				}
				if b[i+2] != '0' { // not GS v 0: shown as unknown, as any other GS command
					fmt.Fprintf(&out, "[GS %q]", b[i+1])
					i++
					continue
				}
				// consecutive bands of the same width are one image
				w, h := int(b[i+4])+int(b[i+5])*256, 0
				for i+7 < len(b) && b[i] == gs && b[i+1] == 'v' && b[i+2] == '0' && int(b[i+4])+int(b[i+5])*256 == w {
					bh := int(b[i+6]) + int(b[i+7])*256
					h += bh
					i += 8 + w*bh
				}
				fmt.Fprintf(&out, "[GAMBAR %dx%d]\n", w*8, h)
				i = min(i, len(b)) - 1
			case 'V':
				out.WriteString("[POTONG]\n")
				if i+2 < len(b) && (b[i+2] == 65 || b[i+2] == 66) {
					i += 3
				} else {
					i += 2
				}
			case '(':
				// GS ( k pL pH cn fn [data]
				if i+4 >= len(b) {
					return out.String()
				}
				n := int(b[i+3]) + int(b[i+4])*256
				end := i + 5 + n
				if end > len(b) {
					end = len(b)
				}
				body := b[i+5 : end]
				if len(body) >= 3 && body[0] == 49 && body[1] == 80 {
					fmt.Fprintf(&out, "[QR %s]", string(body[3:]))
				}
				i = end - 1
			default:
				fmt.Fprintf(&out, "[GS %q]", b[i+1])
				i++
			}
		case lf:
			out.WriteByte('\n')
		default:
			out.WriteByte(c)
		}
	}
	return out.String()
}
