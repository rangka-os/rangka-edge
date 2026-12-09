package escpos

import (
	"bytes"
	"image"
	"image/color"
	"strings"
	"testing"

	"github.com/rangka-os/rangka-edge/internal/qrcode"
)

func TestRasterBytes(t *testing.T) {
	m := Bitmap{Width: 10, Height: 2, Pix: make([]bool, 20)}
	m.Pix[0], m.Pix[9], m.Pix[10] = true, true, true
	got := New(Cols58).Raster(m).Bytes()
	want := []byte{esc, '@', esc, 'a', 1, gs, 'v', '0', 0, 2, 0, 2, 0, 0x80, 0x40, 0x80, 0x00, esc, 'a', 0}
	if !bytes.Equal(got, want) {
		t.Fatalf("raster = % x\nwant     % x", got, want)
	}
	if New(Cols58).Raster(Bitmap{}).Bytes()[2:] != nil && len(New(Cols58).Raster(Bitmap{}).Bytes()) != 2 {
		t.Fatal("an empty bitmap prints nothing")
	}
}

func TestRasterBandsAndWidth(t *testing.T) {
	m := Bitmap{Width: 500, Height: 300, Pix: make([]bool, 500*300)}
	raw := New(Cols58).Raster(m).Bytes()
	if got := Decode(raw); got != "[GAMBAR 384x300]\n" {
		t.Fatalf("decode = %q", got)
	}
	if n := bytes.Count(raw, []byte{gs, 'v', '0', 0, 48, 0}); n != 3 {
		t.Fatalf("%d bands, want 3", n)
	}
}

func TestImageScaleThresholdAlpha(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 800, 100))
	for y := 0; y < 100; y++ {
		for x := 0; x < 800; x++ {
			switch {
			case x < 400:
				img.Set(x, y, color.NRGBA{0, 0, 0, 255}) // black
			case x < 600:
				img.Set(x, y, color.NRGBA{0, 0, 0, 0}) // transparent: white
			default:
				img.Set(x, y, color.NRGBA{200, 200, 200, 255}) // light grey: white
			}
		}
	}
	m := ToBitmap(img, 384)
	if m.Width != 384 || m.Height != 48 {
		t.Fatalf("size %dx%d", m.Width, m.Height)
	}
	if !m.At(0, 0) || !m.At(190, 47) || m.At(200, 10) || m.At(383, 10) {
		t.Fatal("black stays black, transparent and light grey print white")
	}
	small := ToBitmap(image.NewGray(image.Rect(0, 0, 40, 20)), 384)
	if small.Width != 40 || small.Height != 20 {
		t.Fatal("never scaled up")
	}
}

// The raster QR is the qrcode symbol, module for module, with a 4-module quiet zone.
func TestQRImageMatchesSymbol(t *testing.T) {
	data := "STRK-BTR-K1-2611-00042"
	c, _ := qrcode.Encode([]byte(data), qrcode.M)
	b := New(Cols58).QRImage(data).Bytes()
	var px []byte
	bw, h := 0, 0
	for i := bytes.Index(b, []byte{gs, 'v', '0', 0}); i >= 0; {
		bw = int(b[i+4]) + int(b[i+5])*256
		bh := int(b[i+6]) + int(b[i+7])*256
		px = append(px, b[i+8:i+8+bw*bh]...)
		h += bh
		b = b[i+8+bw*bh:]
		i = bytes.Index(b, []byte{gs, 'v', '0', 0})
	}
	span := c.Size + 8
	mod := h / span
	if mod < 3 || h != span*mod {
		t.Fatalf("module %d dots, height %d", mod, h)
	}
	dark := func(x, y int) bool { return px[y*bw+x/8]&(0x80>>uint(x%8)) != 0 }
	for my := -4; my < c.Size+4; my++ {
		for mx := -4; mx < c.Size+4; mx++ {
			if dark((mx+4)*mod+mod/2, (my+4)*mod+mod/2) != c.Dark(mx, my) {
				t.Fatalf("module %d,%d", mx, my)
			}
		}
	}
	if New(Cols58).QRImage(strings.Repeat("x", 4000)).Bytes()[2:] != nil && len(New(Cols58).QRImage(strings.Repeat("x", 4000)).Bytes()) != 2 {
		t.Fatal("data too long prints nothing")
	}
}

func TestCodePage(t *testing.T) {
	b := New(Cols58)
	b.Line("Creme")
	if err := b.CodePage("pc858", 19); err != nil {
		t.Fatal(err)
	}
	b.Line("Crème brûlée 🍮 拉")
	want := []byte("\x1b@Creme\n\x1bt\x13Cr\x8ame br\x96l\x82e ?\n")
	if got := b.Bytes(); !bytes.Equal(got, want) {
		t.Fatalf("got % x\nwant % x", got, want)
	}
	if err := New(Cols58).CodePage("cp437", 0); err == nil {
		t.Fatal("unknown code page accepted")
	}
	// each page against bytes read off its chart; a letter a page lacks still folds
	for _, c := range []struct {
		page, text string
		n          byte
		want       string
	}{
		{"pc437", "é ñ ü € ã", 0, "\x82 \xa4 \x81 ? a"},
		{"pc850", "é ñ ü € ã Ø", 2, "\x82 \xa4 \x81 ? \xc6 \x9d"},
		{"pc858", "é € ı", 19, "\x82 \xd5 ?"},
		{"wpc1252", "é ñ € ã “ok” – Ø", 16, "\xe9 \xf1 \x80 \xe3 \x93ok\x94 \x96 \xd8"},
	} {
		n, ok := CodePageNumber(c.page)
		if !ok || n != c.n {
			t.Errorf("%s: ESC t %d %v, want %d", c.page, n, ok, c.n)
		}
		b := New(Cols80)
		if err := b.CodePage(c.page, n); err != nil {
			t.Fatal(err)
		}
		b.Line(c.text)
		if got, want := string(b.Bytes()[5:]), c.want+"\n"; got != want {
			t.Errorf("%s: % x, want % x", c.page, got, want)
		}
	}
	if _, ok := CodePageNumber("cp999"); ok {
		t.Error("CodePageNumber of an unknown page")
	}
	if got := strings.Join(CodePages(), ","); got != "pc437,pc850,pc858,wpc1252" {
		t.Errorf("CodePages %s", got)
	}
	for name, p := range codePages {
		seen := map[byte]bool{}
		for r, c := range p.runes {
			if r < 0x80 || c < 0x80 || seen[c] {
				t.Errorf("%s: %U -> %#x", name, r, c)
			}
			seen[c] = true
		}
	}
	if got := Decode([]byte("\x1bt\x13ok\n")); got != "ok\n" {
		t.Fatalf("decode skips ESC t: %q", got)
	}
}

func TestImageSemiTransparent(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 2, 1))
	img.Set(0, 0, color.NRGBA{128, 128, 128, 128}) // half-transparent mid grey over white: light, prints white
	img.Set(1, 0, color.NRGBA{0, 0, 0, 200})       // mostly opaque black: prints black
	m := ToBitmap(img, 0)
	if m.At(0, 0) || !m.At(1, 0) {
		t.Fatalf("semi-transparent: %v", m.Pix)
	}
}

func TestQRFits(t *testing.T) {
	if QRFits("") || !QRFits("abc") || !QRFits(strings.Repeat("x", 701)) || !QRFits(strings.Repeat("x", 2331)) || QRFits(strings.Repeat("x", 2332)) {
		t.Fatal("QRFits")
	}
}

func TestDecodeNeverHangs(t *testing.T) {
	if got := Decode([]byte{gs, 'v', '1', 0, 0, 0, 0, 0, 'A'}); !strings.Contains(got, "[GS 'v']") {
		t.Fatalf("GS v 1: %q", got)
	}
}

func FuzzDecode(f *testing.F) {
	f.Add([]byte{gs, 'v', '1', 0, 0, 0, 0, 0, 'A'})
	f.Add(New(Cols58).QRImage("STRK-1").Bytes())
	f.Fuzz(func(t *testing.T, b []byte) { Decode(b) })
}
