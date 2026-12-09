package printdoc

import (
	"image"
	"strings"
	"testing"

	"github.com/rangka-os/rangka-edge/internal/escpos"
)

func TestWithCRC(t *testing.T) {
	// CRC-16/CCITT-FALSE check value: "123456789" -> 29B1; with "6304" appended, as EMVCo frames it
	if got := WithCRC("12345"); got[:9] != "123456304" || len(got) != 13 {
		t.Fatalf("frame %q", got)
	}
	// the CRC of the sample, worked out apart with Python's binascii.crc_hqx(payload, 0xFFFF)
	if !strings.HasSuffix(SampleQRIS, "63043CAE") {
		t.Fatalf("sample CRC %q", SampleQRIS[len(SampleQRIS)-8:])
	}
	if !strings.HasPrefix(SampleQRIS, "000201010212") || !strings.Contains(SampleQRIS, "5910RANGKA TES") ||
		!strings.Contains(SampleQRIS, "5405300005802ID") || SampleQRIS[len(SampleQRIS)-8:len(SampleQRIS)-4] != "6304" {
		t.Fatalf("sample %q", SampleQRIS)
	}
	if WithCRC(SampleQRIS[:len(SampleQRIS)-8]) != SampleQRIS {
		t.Fatal("sample CRC")
	}
}

func TestTestPage(t *testing.T) {
	logo := image.NewGray(image.Rect(0, 0, 100, 20))
	b, err := TestPage(escpos.Cols58, Options{Logo: logo, CodePage: "pc858", CodePageN: 19}, "", "2026-12-09 14.05")
	if err != nil {
		t.Fatal(err)
	}
	got := escpos.Decode(b)
	for _, want := range []string{
		"[GAMBAR 104x20]\nTES PRINTER\nrangka-edge\n2026-12-09 14.05\n",
		"Kertas           58 mm, 32 kolom\nCode page: pc858, ESC t 19\n",
		"QR 1: perintah printer\n[QR " + SampleQRIS + "]\nQR 2: gambar\n[GAMBAR ",
		"Hanya QR 2 terbaca: \"qr\":\n\"image\".",
		"[POTONG]\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("test page lacks %q\n%s", want, got)
		}
	}
	if !strings.Contains(string(b), "Cr\x8ame br\x96l\x82e") {
		t.Error("accents printed in PC858")
	}
	plain, err := TestPage(escpos.Cols80, Options{}, "HELLO", "")
	if err != nil {
		t.Fatal(err)
	}
	got = escpos.Decode(plain)
	if !strings.Contains(got, "80 mm, 48 kolom") || !strings.Contains(got, "Creme brulee") || !strings.Contains(got, "Code page: tidak") ||
		!strings.Contains(got, "[QR HELLO]") || !strings.Contains(got, "5 karakter, berakhir HELLO") {
		t.Errorf("plain test page:\n%s", got)
	}
	if _, err := TestPage(escpos.Cols80, Options{}, strings.Repeat("x", 3000), ""); err == nil {
		t.Error("a payload no QR code holds is an error")
	}
	if _, err := TestPage(escpos.Cols80, Options{CodePage: "cp999"}, "", ""); err == nil {
		t.Error("an unknown code page is an error")
	}
}
