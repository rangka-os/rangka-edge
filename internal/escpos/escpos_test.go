package escpos

import (
	"bytes"
	"strings"
	"testing"
)

func TestBytesOfCommands(t *testing.T) {
	b := New(Cols80).Align(Center).Bold(true).Line("Tahu").Bold(false).Cut().OpenDrawer().Bytes()
	want := []byte{0x1b, '@', 0x1b, 'a', 1, 0x1b, 'E', 1, 'T', 'a', 'h', 'u', '\n', 0x1b, 'E', 0, 0x1d, 'V', 66, 3, 0x1b, 'p', 0, 25, 250}
	if !bytes.Equal(b, want) {
		t.Fatalf("bytes\n got %v\nwant %v", b, want)
	}
}

func TestPairFitsAndWraps(t *testing.T) {
	got := Decode(New(32).Pair("Total", "Rp 48.000").Bytes())
	if got != "Total                  Rp 48.000\n" || len(strings.TrimSuffix(got, "\n")) != 32 {
		t.Fatalf("pair: %q", got)
	}
	got = Decode(New(20).Pair("Tahu goreng original pedas", "Rp 30.000").Bytes())
	want := "Tahu goreng original\npedas\n           Rp 30.000\n"
	if got != want {
		t.Fatalf("wrapped pair:\n%q\nwant\n%q", got, want)
	}
}

func TestPairWrapsLongRight(t *testing.T) {
	got := Decode(New(16).Pair("Pembeli", "Ibu Contoh Panjang Sekali").Bytes())
	want := "Pembeli\n      Ibu Contoh\n  Panjang Sekali\n"
	if got != want {
		t.Fatalf("%q want %q", got, want)
	}
}

func TestDoubleWidthHalvesColumns(t *testing.T) {
	b := New(Cols80).Size(true, false)
	if b.Cols() != 24 {
		t.Fatalf("cols %d", b.Cols())
	}
	got := Decode(b.Rule('-').Bytes())
	if got != strings.Repeat("-", 24)+"\n" {
		t.Fatalf("rule %q", got)
	}
}

func TestCleanFoldsToASCII(t *testing.T) {
	for in, want := range map[string]string{
		"Café Ñusa":          "Cafe Nusa",
		"Kopi\tsusu\n":       "Kopi susu ",
		"Es teh – manis":     "Es teh - manis",
		"Nasi 🍚 goreng":      "Nasi goreng",
		"🍮 Puding karamel 🍮": "Puding karamel", "Es teh 🧊🍋 manis": "Es teh manis", "Kopi ☕️ susu": "Kopi susu",
		"Keluarga 👨‍👩‍👧 paket": "Keluarga paket", "Ramen 拉麺": "Ramen ??",
		"‘Spesial’ “ok”": "'Spesial' \"ok\"",
	} {
		if got := Clean(in); got != want {
			t.Errorf("Clean(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestWrapLongWord(t *testing.T) {
	got := Wrap("ABCDEFGHIJKLMNOP", 6)
	if strings.Join(got, "|") != "ABCDEF|GHIJKL|MNOP" {
		t.Fatalf("%q", got)
	}
}

func TestQRRoundTrip(t *testing.T) {
	data := "00020101021226670016COM.CONTOH.WWW"
	got := Decode(New(Cols80).QR(data).Bytes())
	if !strings.Contains(got, "[QR "+data+"]") {
		t.Fatalf("qr not decoded: %q", got)
	}
	// past the native limit the code still prints, as a raster image
	if got := Decode(New(Cols80).QR(strings.Repeat("x", 701)).Bytes()); strings.Contains(got, "[QR ") || !strings.Contains(got, "[GAMBAR ") {
		t.Fatalf("over-long QR not drawn as an image: %q", got)
	}
	if out := New(Cols80).QR(strings.Repeat("x", 3000)).Bytes(); len(out) != 2 {
		t.Fatalf("QR beyond any version printed %d bytes", len(out))
	}
	if out := New(Cols80).QR("").Bytes(); len(out) != 2 {
		t.Fatalf("empty QR printed %d bytes", len(out))
	}
}

// The native module size keeps the symbol and its quiet zone on the paper: a dynamic QRIS of about 300 bytes is a
// version 13 symbol (69 modules), 6 dots a module on 80 mm paper (462 of 576 dots) but 4 on 58 mm (308 of 384).
func TestQRNativeModuleFitsPaper(t *testing.T) {
	data := strings.Repeat("0123456789", 30)
	module := func(cols int) byte {
		b := New(cols).QR(data).Bytes()
		i := bytes.Index(b, []byte{gs, '(', 'k', 3, 0, 49, 67})
		if i < 0 {
			t.Fatalf("no module size command in % x", b)
		}
		return b[i+7]
	}
	if m := module(Cols80); m != 6 {
		t.Errorf("80 mm module %d, want 6", m)
	}
	if m := module(Cols58); m != 4 {
		t.Errorf("58 mm module %d, want 4", m)
	}
	if m := module(Cols58); int(m)*(69+8) > 384 {
		t.Errorf("58 mm symbol %d dots wider than the paper", int(m)*(69+8))
	}
	for _, c := range []struct{ size, dots, want int }{{21, 384, 6}, {57, 384, 5}, {177, 384, 2}, {400, 384, 1}, {177, 576, 3}} {
		if got := NativeQRModule(c.size, c.dots); got != c.want {
			t.Errorf("NativeQRModule(%d, %d) = %d, want %d", c.size, c.dots, got, c.want)
		}
	}
}

func TestDecodeMarksUnknownCommands(t *testing.T) {
	if got := Decode([]byte{0x1b, 'Z', 'a'}); got != "[ESC 'Z']a" {
		t.Fatalf("%q", got)
	}
}
