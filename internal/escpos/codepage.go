package escpos

import "fmt"

// codePages are the code pages CodePage knows: the letters above ASCII each one holds, by byte.
var codePages = map[string]map[rune]byte{
	// PC858 (PC850 with the euro sign): the Western European letters of menus and names
	"pc858": {
		'À': 0xB7, 'Á': 0xB5, 'Â': 0xB6, 'Ã': 0xC7, 'Ä': 0x8E, 'Å': 0x8F, 'Ç': 0x80, 'È': 0xD4, 'É': 0x90, 'Ê': 0xD2,
		'Ë': 0xD3, 'Ì': 0xDE, 'Í': 0xD6, 'Î': 0xD7, 'Ï': 0xD8, 'Ñ': 0xA5, 'Ò': 0xE3, 'Ó': 0xE0, 'Ô': 0xE2, 'Õ': 0xE5,
		'Ö': 0x99, 'Ø': 0x9D, 'Ù': 0xEB, 'Ú': 0xE9, 'Û': 0xEA, 'Ü': 0x9A, 'Ý': 0xED, 'à': 0x85, 'á': 0xA0, 'â': 0x83,
		'ã': 0xC6, 'ä': 0x84, 'å': 0x86, 'ç': 0x87, 'è': 0x8A, 'é': 0x82, 'ê': 0x88, 'ë': 0x89, 'ì': 0x8D, 'í': 0xA1,
		'î': 0x8C, 'ï': 0x8B, 'ñ': 0xA4, 'ò': 0x95, 'ó': 0xA2, 'ô': 0x93, 'õ': 0xE4, 'ö': 0x94, 'ø': 0x9B, 'ù': 0x97,
		'ú': 0xA3, 'û': 0x96, 'ü': 0x81, 'ý': 0xEC, 'ÿ': 0x98, 'ß': 0xE1, '€': 0xD5, '£': 0x9C, '°': 0xF8,
	},
}

// CodePage selects a code page on the printer (ESC t n: n is the printer's own number for it, 19 for PC858 on Epson
// and most compatible printers) and prints the letters that page holds as they are from here on; other letters
// still fold to ASCII. An unknown name is an error and changes nothing.
func (b *Builder) CodePage(name string, n byte) error {
	enc, ok := codePages[name]
	if !ok {
		return fmt.Errorf("escpos: unknown code page %q (pc858)", name)
	}
	b.buf.Write([]byte{esc, 't', n})
	b.enc = enc
	return nil
}
