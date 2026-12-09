package printdoc

import (
	"image"
	"image/color"
	"strings"
	"testing"

	"github.com/rangka-os/rangka-edge/internal/escpos"
)

const qrJob = `{"doc": {"name": "STRK-BTR-K1-2612-00009", "date": "2026-12-01", "docstatus": 0,
 "items": [{"description": "Crème brûlée", "qty": 1, "rate": 30000, "amount": 30000}], "subtotal": 30000, "grand_total": 30000},
 "header": {"name": "Kopi Senja"}, "qr": "00020101021226610016ID.CO.QRIS.WWW6304ABCD", "qr_label": "Scan QRIS untuk bayar"}`

func TestReceiptPrinterOptions(t *testing.T) {
	j, err := ParseJob([]byte(qrJob))
	if err != nil {
		t.Fatal(err)
	}
	// no options: the native QR after the payments, under its label, before the status; accents folded
	plain := escpos.Decode(Receipt(j, escpos.Cols58))
	for _, want := range []string{"Creme brulee\n", "Scan QRIS untuk bayar\n[QR 00020101021226610016ID.CO.QRIS.WWW6304ABCD]\nDRAF, BELUM DIBAYAR\n"} {
		if !strings.Contains(plain, want) {
			t.Errorf("plain receipt lacks %q\n%s", want, plain)
		}
	}
	logo := image.NewGray(image.Rect(0, 0, 400, 100))
	for x := 0; x < 400; x++ {
		logo.Set(x, 50, color.Black)
	}
	b, err := ReceiptWith(j, escpos.Cols58, Options{Logo: logo, QRImage: true, CodePage: "pc858", CodePageN: 19})
	if err != nil {
		t.Fatal(err)
	}
	got := escpos.Decode(b)
	if !strings.HasPrefix(got, "[GAMBAR 192x48]\nKopi Senja\n") {
		t.Errorf("logo half the paper wide above the name:\n%s", got)
	}
	if strings.Contains(got, "[QR ") || !strings.Contains(got, "Scan QRIS untuk bayar\n[GAMBAR ") {
		t.Errorf("QR drawn as an image under its label:\n%s", got)
	}
	if !strings.Contains(string(b), "\x1bt\x13") || !strings.Contains(string(b), "Cr\x8ame br\x96l\x82e") {
		t.Error("code page selected and accents printed as PC858")
	}
	if _, err := ReceiptWith(j, escpos.Cols58, Options{CodePage: "cp999"}); err == nil {
		t.Error("an unknown code page is an error")
	}
	j.QR = strings.Repeat("x", 800)
	if got := escpos.Decode(Receipt(j, escpos.Cols58)); !strings.Contains(got, "Scan QRIS untuk bayar\n[GAMBAR ") {
		t.Errorf("a code too long for the native command prints as an image under its label:\n%s", got)
	}
	j.QR = strings.Repeat("x", 3000)
	if got := escpos.Decode(Receipt(j, escpos.Cols58)); strings.Contains(got, "Scan QRIS") {
		t.Error("a code too long to print leaves no label behind")
	}
	k, _ := KitchenWith(j, escpos.Cols58, Options{Logo: logo})
	if strings.Contains(escpos.Decode(k), "[GAMBAR") || strings.Contains(escpos.Decode(k), "[QR") {
		t.Error("the kitchen ticket prints no logo and no QR")
	}
}
