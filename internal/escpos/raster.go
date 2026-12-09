package escpos

import (
	"image"

	"github.com/rangka-os/rangka-edge/internal/qrcode"
)

// Dots per line: 576 on 80 mm paper, 384 on 58 mm (8 dots per mm, 203 dpi), font A being 12 dots wide.
func (b *Builder) Dots() int { return b.cols * 12 }

// Bitmap is a one-bit image: Width x Height dots, true for black, row by row.
type Bitmap struct {
	Width, Height int
	Pix           []bool
}

// At reports whether the dot at x, y is black.
func (m Bitmap) At(x, y int) bool { return m.Pix[y*m.Width+x] }

// rasterBand is the largest number of rows sent in one GS v 0 command: some 58 mm printers drop a raster whose
// data overruns their receive buffer, so a tall image goes out in bands.
const rasterBand = 128

// Raster prints a bitmap with GS v 0 (raster bit image, normal density), centred on the line. A bitmap wider than the
// paper is cut at the right margin; an empty one prints nothing.
func (b *Builder) Raster(m Bitmap) *Builder {
	if m.Width <= 0 || m.Height <= 0 || len(m.Pix) < m.Width*m.Height {
		return b
	}
	w := min(m.Width, b.Dots())
	bw := (w + 7) / 8
	b.Align(Center)
	for top := 0; top < m.Height; top += rasterBand {
		h := min(rasterBand, m.Height-top)
		b.buf.Write([]byte{gs, 'v', '0', 0, byte(bw), byte(bw >> 8), byte(h), byte(h >> 8)})
		row := make([]byte, bw)
		for y := top; y < top+h; y++ {
			clear(row)
			for x := 0; x < w; x++ {
				if m.At(x, y) {
					row[x>>3] |= 0x80 >> uint(x&7)
				}
			}
			b.buf.Write(row)
		}
	}
	b.Align(Left)
	return b
}

// Image prints img scaled down (never up) to at most maxDots wide (0: the paper's width), each dot black when the
// image is darker than mid-grey there; transparent counts as white. A logo prints as crisp lines this way, and the
// same file always prints the same bytes.
func (b *Builder) Image(img image.Image, maxDots int) *Builder {
	return b.Raster(ToBitmap(img, min(maxOr(maxDots, b.Dots()), b.Dots())))
}

func maxOr(v, d int) int {
	if v <= 0 {
		return d
	}
	return v
}

// ToBitmap converts img to a one-bit bitmap at most maxW dots wide (area-averaged when scaled down, mid-grey
// threshold, transparent as white).
func ToBitmap(img image.Image, maxW int) Bitmap {
	r := img.Bounds()
	sw, sh := r.Dx(), r.Dy()
	if sw <= 0 || sh <= 0 {
		return Bitmap{}
	}
	w, h := sw, sh
	if maxW > 0 && sw > maxW {
		w, h = maxW, max(1, sh*maxW/sw)
	}
	out := Bitmap{Width: w, Height: h, Pix: make([]bool, w*h)}
	for y := 0; y < h; y++ {
		y0, y1 := y*sh/h, max((y+1)*sh/h, y*sh/h+1)
		for x := 0; x < w; x++ {
			x0, x1 := x*sw/w, max((x+1)*sw/w, x*sw/w+1)
			var sum, n uint64
			for sy := y0; sy < y1; sy++ {
				for sx := x0; sx < x1; sx++ {
					// RGBA is alpha-premultiplied: over white, a channel is c + (1 - a)
					cr, cg, cb, a := img.At(r.Min.X+sx, r.Min.Y+sy).RGBA()
					lum := (19595*uint64(cr) + 38470*uint64(cg) + 7471*uint64(cb) + 1<<15) >> 16
					lum += 0xffff - uint64(a)
					sum += lum
					n++
				}
			}
			out.Pix[y*w+x] = sum/n < 0x8000
		}
	}
	return out
}

// QRImage prints data as a QR code drawn as a raster image (error correction M, quiet zone of 4 modules), for
// printers without the native QR command and for data too long for it. Modules are as large as fit in about half the paper width, at least 3
// dots. Data too long for a QR code prints nothing.
func (b *Builder) QRImage(data string) *Builder {
	if data == "" {
		return b
	}
	c, err := qrcode.Encode([]byte(data), qrcode.M)
	if err != nil {
		return b
	}
	span := c.Size + 8
	mod := max(3, b.Dots()/2/span)
	if span*mod > b.Dots() {
		mod = max(1, b.Dots()/span)
	}
	m := Bitmap{Width: span * mod, Height: span * mod, Pix: make([]bool, span*mod*span*mod)}
	for y := 0; y < m.Height; y++ {
		for x := 0; x < m.Width; x++ {
			m.Pix[y*m.Width+x] = c.Dark(x/mod-4, y/mod-4)
		}
	}
	return b.Raster(m)
}

// nativeQRMax is the most data QR sends to the printer's own QR command (GS ( k): longer payloads overrun the
// buffer of common 58 mm printers.
const nativeQRMax = 700

// QRFits reports whether data prints as a QR code at all (QR falls back to an image past the native limit, so both
// print the same payloads: up to the capacity of a QR code at level M), so a caller prints the code's label only
// when the code itself prints.
func QRFits(data string) bool {
	if data == "" {
		return false
	}
	_, err := qrcode.Encode([]byte(data), qrcode.M)
	return err == nil
}
