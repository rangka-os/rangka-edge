// Package qrcode encodes bytes as a QR code symbol (ISO/IEC 18004, byte mode, versions 1-40), standard library only.
// It exists for printers without the native ESC/POS QR command (GS ( k): the symbol is printed as a raster image.
// The encoder follows the reference algorithm (data and error correction codewords, block interleaving, function
// patterns, the mask with the lowest penalty) and is checked against an independent encoder in the tests.
package qrcode

import "errors"

// Level is the error correction level.
type Level int

// Error correction levels: about 7%, 15%, 25% and 30% of the codewords can be restored.
const (
	L Level = iota
	M
	Q
	H
)

// formatBits is the level as the format information writes it.
func (l Level) formatBits() int { return [...]int{1, 0, 3, 2}[l] }

// ErrTooLong is data that fits no version at the level.
var ErrTooLong = errors.New("qrcode: data too long")

// Code is an encoded symbol: Size x Size modules, true for dark.
type Code struct {
	Version int
	Size    int
	Level   Level
	Mask    int
	modules [][]bool
	isFunc  [][]bool
}

// Dark reports whether the module at column x, row y is dark.
func (c *Code) Dark(x, y int) bool {
	return x >= 0 && y >= 0 && x < c.Size && y < c.Size && c.modules[y][x]
}

var eccPerBlock = [4][41]int{
	{-1, 7, 10, 15, 20, 26, 18, 20, 24, 30, 18, 20, 24, 26, 30, 22, 24, 28, 30, 28, 28, 28, 28, 30, 30, 26, 28, 30, 30, 30, 30, 30, 30, 30, 30, 30, 30, 30, 30, 30, 30},
	{-1, 10, 16, 26, 18, 24, 16, 18, 22, 22, 26, 30, 22, 22, 24, 24, 28, 28, 26, 26, 26, 26, 28, 28, 28, 28, 28, 28, 28, 28, 28, 28, 28, 28, 28, 28, 28, 28, 28, 28, 28},
	{-1, 13, 22, 18, 26, 18, 24, 18, 22, 20, 24, 28, 26, 24, 20, 30, 24, 28, 28, 26, 30, 28, 30, 30, 30, 30, 28, 30, 30, 30, 30, 30, 30, 30, 30, 30, 30, 30, 30, 30, 30},
	{-1, 17, 28, 22, 16, 22, 28, 26, 26, 24, 28, 24, 28, 22, 24, 24, 30, 28, 28, 26, 28, 30, 24, 30, 30, 30, 30, 30, 30, 30, 30, 30, 30, 30, 30, 30, 30, 30, 30, 30, 30},
}

var numBlocks = [4][41]int{
	{-1, 1, 1, 1, 1, 1, 2, 2, 2, 2, 4, 4, 4, 4, 4, 6, 6, 6, 6, 7, 8, 8, 9, 9, 10, 12, 12, 12, 13, 14, 15, 16, 17, 18, 19, 19, 20, 21, 22, 24, 25},
	{-1, 1, 1, 1, 2, 2, 4, 4, 4, 5, 5, 5, 8, 9, 9, 10, 10, 11, 13, 14, 16, 17, 17, 18, 20, 21, 23, 25, 26, 28, 29, 31, 33, 35, 37, 38, 40, 43, 45, 47, 49},
	{-1, 1, 1, 2, 2, 4, 4, 6, 6, 8, 8, 8, 10, 12, 16, 12, 17, 16, 18, 21, 20, 23, 23, 25, 27, 29, 34, 34, 35, 38, 40, 43, 45, 48, 51, 53, 56, 59, 62, 65, 68},
	{-1, 1, 1, 2, 4, 4, 4, 5, 6, 8, 8, 11, 11, 16, 16, 18, 16, 19, 21, 25, 25, 25, 34, 30, 32, 35, 37, 40, 42, 45, 48, 51, 54, 57, 60, 63, 66, 70, 74, 77, 81},
}

// rawModules is the number of data and error correction bits a version holds (all modules less function patterns).
func rawModules(ver int) int {
	r := (16*ver+128)*ver + 64
	if ver >= 2 {
		align := ver/7 + 2
		r -= (25*align-10)*align - 55
		if ver >= 7 {
			r -= 36
		}
	}
	return r
}

func dataCodewords(ver int, l Level) int {
	return rawModules(ver)/8 - eccPerBlock[l][ver]*numBlocks[l][ver]
}

// Encode encodes data in byte mode at level l in the smallest version that holds it, with the mask of the lowest
// penalty. The same input always gives the same symbol.
func Encode(data []byte, l Level) (*Code, error) {
	ver := 0
	for v := 1; v <= 40; v++ {
		ccBits := 8
		if v >= 10 {
			ccBits = 16
		}
		if len(data) < 1<<ccBits && 4+ccBits+8*len(data) <= dataCodewords(v, l)*8 {
			ver = v
			break
		}
	}
	if ver == 0 {
		return nil, ErrTooLong
	}
	ccBits := 8
	if ver >= 10 {
		ccBits = 16
	}
	var bits []bool
	put := func(v, n int) {
		for i := n - 1; i >= 0; i-- {
			bits = append(bits, (v>>i)&1 == 1)
		}
	}
	put(4, 4) // byte mode
	put(len(data), ccBits)
	for _, b := range data {
		put(int(b), 8)
	}
	capBits := dataCodewords(ver, l) * 8
	put(0, min(4, capBits-len(bits)))
	put(0, (8-len(bits)%8)%8)
	for pad := 0xEC; len(bits) < capBits; pad ^= 0xEC ^ 0x11 {
		put(pad, 8)
	}
	words := make([]byte, len(bits)/8)
	for i, b := range bits {
		if b {
			words[i>>3] |= 1 << (7 - uint(i&7))
		}
	}
	c := &Code{Version: ver, Size: ver*4 + 17, Level: l}
	c.modules = grid(c.Size)
	c.isFunc = grid(c.Size)
	c.drawFunctionPatterns()
	c.drawCodewords(c.addECCAndInterleave(words))
	best, bestPenalty := 0, -1
	for m := 0; m < 8; m++ {
		c.applyMask(m)
		c.drawFormatBits(m)
		if p := c.penalty(); bestPenalty < 0 || p < bestPenalty {
			best, bestPenalty = m, p
		}
		c.applyMask(m) // undo (XOR)
	}
	c.Mask = best
	c.applyMask(best)
	c.drawFormatBits(best)
	return c, nil
}

func grid(n int) [][]bool {
	g := make([][]bool, n)
	for i := range g {
		g[i] = make([]bool, n)
	}
	return g
}

func (c *Code) set(x, y int, dark bool) {
	c.modules[y][x] = dark
	c.isFunc[y][x] = true
}

func (c *Code) drawFunctionPatterns() {
	for i := 0; i < c.Size; i++ {
		c.set(6, i, i%2 == 0)
		c.set(i, 6, i%2 == 0)
	}
	c.drawFinder(3, 3)
	c.drawFinder(c.Size-4, 3)
	c.drawFinder(3, c.Size-4)
	pos := c.alignmentPositions()
	n := len(pos)
	for i := 0; i < n; i++ {
		for j := 0; j < n; j++ {
			if (i == 0 && j == 0) || (i == 0 && j == n-1) || (i == n-1 && j == 0) {
				continue
			}
			for dy := -2; dy <= 2; dy++ {
				for dx := -2; dx <= 2; dx++ {
					c.set(pos[i]+dx, pos[j]+dy, max(abs(dx), abs(dy)) != 1)
				}
			}
		}
	}
	c.drawFormatBits(0) // reserve; rewritten with the chosen mask
	if c.Version >= 7 {
		rem := c.Version
		for i := 0; i < 12; i++ {
			rem = (rem << 1) ^ ((rem >> 11) * 0x1F25)
		}
		bits := c.Version<<12 | rem
		for i := 0; i < 18; i++ {
			dark := (bits>>i)&1 == 1
			a, b := c.Size-11+i%3, i/3
			c.set(a, b, dark)
			c.set(b, a, dark)
		}
	}
}

func (c *Code) drawFinder(x, y int) {
	for dy := -4; dy <= 4; dy++ {
		for dx := -4; dx <= 4; dx++ {
			d := max(abs(dx), abs(dy))
			xx, yy := x+dx, y+dy
			if xx >= 0 && xx < c.Size && yy >= 0 && yy < c.Size {
				c.set(xx, yy, d != 2 && d != 4)
			}
		}
	}
}

func (c *Code) alignmentPositions() []int {
	if c.Version == 1 {
		return nil
	}
	n := c.Version/7 + 2
	step := 26
	if c.Version != 32 {
		step = (c.Version*4 + n*2 + 1) / (n*2 - 2) * 2
	}
	out := make([]int, n)
	out[0] = 6
	for i, p := n-1, c.Size-7; i >= 1; i, p = i-1, p-step {
		out[i] = p
	}
	return out
}

func (c *Code) drawFormatBits(mask int) {
	data := c.Level.formatBits()<<3 | mask
	rem := data
	for i := 0; i < 10; i++ {
		rem = (rem << 1) ^ ((rem >> 9) * 0x537)
	}
	bits := (data<<10 | rem) ^ 0x5412
	bit := func(i int) bool { return (bits>>i)&1 == 1 }
	for i := 0; i <= 5; i++ {
		c.set(8, i, bit(i))
	}
	c.set(8, 7, bit(6))
	c.set(8, 8, bit(7))
	c.set(7, 8, bit(8))
	for i := 9; i < 15; i++ {
		c.set(14-i, 8, bit(i))
	}
	for i := 0; i < 8; i++ {
		c.set(c.Size-1-i, 8, bit(i))
	}
	for i := 8; i < 15; i++ {
		c.set(8, c.Size-15+i, bit(i))
	}
	c.set(8, c.Size-8, true) // the dark module
}

func (c *Code) addECCAndInterleave(data []byte) []byte {
	nb, ecLen := numBlocks[c.Level][c.Version], eccPerBlock[c.Level][c.Version]
	raw := rawModules(c.Version) / 8
	short := nb - raw%nb
	shortLen := raw / nb
	div := rsDivisor(ecLen)
	var blocks [][]byte
	k := 0
	for i := 0; i < nb; i++ {
		n := shortLen - ecLen
		if i >= short {
			n++
		}
		dat := append([]byte(nil), data[k:k+n]...)
		k += n
		ecc := rsRemainder(dat, div)
		if i < short {
			dat = append(dat, 0)
		}
		blocks = append(blocks, append(dat, ecc...))
	}
	var out []byte
	for i := range blocks[0] {
		for j, b := range blocks {
			if i != shortLen-ecLen || j >= short {
				out = append(out, b[i])
			}
		}
	}
	return out
}

func (c *Code) drawCodewords(words []byte) {
	i := 0
	for right := c.Size - 1; right >= 1; right -= 2 {
		if right == 6 {
			right = 5
		}
		for vert := 0; vert < c.Size; vert++ {
			for j := 0; j < 2; j++ {
				x := right - j
				upward := (right+1)&2 == 0
				y := vert
				if upward {
					y = c.Size - 1 - vert
				}
				if !c.isFunc[y][x] && i < len(words)*8 {
					c.modules[y][x] = (words[i>>3]>>(7-uint(i&7)))&1 == 1
					i++
				}
			}
		}
	}
}

func (c *Code) applyMask(m int) {
	for y := 0; y < c.Size; y++ {
		for x := 0; x < c.Size; x++ {
			var inv bool
			switch m {
			case 0:
				inv = (x+y)%2 == 0
			case 1:
				inv = y%2 == 0
			case 2:
				inv = x%3 == 0
			case 3:
				inv = (x+y)%3 == 0
			case 4:
				inv = (x/3+y/2)%2 == 0
			case 5:
				inv = x*y%2+x*y%3 == 0
			case 6:
				inv = (x*y%2+x*y%3)%2 == 0
			case 7:
				inv = ((x+y)%2+x*y%3)%2 == 0
			}
			if inv && !c.isFunc[y][x] {
				c.modules[y][x] = !c.modules[y][x]
			}
		}
	}
}

// penalty scores a masked symbol by the four rules of the standard (runs, 2x2 blocks, finder-like patterns, balance).
func (c *Code) penalty() int {
	n := c.Size
	res := 0
	for pass := 0; pass < 2; pass++ {
		for a := 0; a < n; a++ {
			color, run := false, 0
			hist := [7]int{}
			for b := 0; b < n; b++ {
				dark := c.modules[a][b]
				if pass == 1 {
					dark = c.modules[b][a]
				}
				if dark == color {
					run++
					if run == 5 {
						res += 3
					} else if run > 5 {
						res++
					}
				} else {
					finderAddHistory(run, &hist, n)
					if !color {
						res += finderCount(&hist) * 40
					}
					color, run = dark, 1
				}
			}
			res += finderTerminate(color, run, &hist, n) * 40
		}
	}
	for y := 0; y < n-1; y++ {
		for x := 0; x < n-1; x++ {
			v := c.modules[y][x]
			if v == c.modules[y][x+1] && v == c.modules[y+1][x] && v == c.modules[y+1][x+1] {
				res += 3
			}
		}
	}
	dark := 0
	for y := 0; y < n; y++ {
		for x := 0; x < n; x++ {
			if c.modules[y][x] {
				dark++
			}
		}
	}
	total := n * n
	k := (abs(dark*20-total*10)+total-1)/total - 1
	return res + k*10
}

func finderAddHistory(run int, h *[7]int, size int) {
	if h[0] == 0 {
		run += size // light border before the first run
	}
	copy(h[1:], h[:6])
	h[0] = run
}

func finderCount(h *[7]int) int {
	n := h[1]
	core := n > 0 && h[2] == n && h[3] == n*3 && h[4] == n && h[5] == n
	r := 0
	if core && h[0] >= n*4 && h[6] >= n {
		r++
	}
	if core && h[6] >= n*4 && h[0] >= n {
		r++
	}
	return r
}

func finderTerminate(color bool, run int, h *[7]int, size int) int {
	if color {
		finderAddHistory(run, h, size)
		run = 0
	}
	run += size
	finderAddHistory(run, h, size)
	return finderCount(h)
}

func rsDivisor(degree int) []byte {
	res := make([]byte, degree)
	res[degree-1] = 1
	root := byte(1)
	for i := 0; i < degree; i++ {
		for j := 0; j < degree; j++ {
			res[j] = gfMul(res[j], root)
			if j+1 < degree {
				res[j] ^= res[j+1]
			}
		}
		root = gfMul(root, 0x02)
	}
	return res
}

func rsRemainder(data, div []byte) []byte {
	res := make([]byte, len(div))
	for _, b := range data {
		f := b ^ res[0]
		copy(res, res[1:])
		res[len(res)-1] = 0
		for i := range res {
			res[i] ^= gfMul(div[i], f)
		}
	}
	return res
}

func gfMul(x, y byte) byte {
	z := 0
	for i := 7; i >= 0; i-- {
		z = (z << 1) ^ ((z >> 7) * 0x11D)
		z ^= int((y>>uint(i))&1) * int(x)
	}
	return byte(z)
}

func abs(v int) int {
	if v < 0 {
		return -v
	}
	return v
}
