package printdoc

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"strings"
	"testing"

	"github.com/rangka-os/rangka-edge/internal/escpos"
)

// A printer set up before code pages and paper-sized QR codes (no code_page, qr native, no logo) gets the same bytes
// as before, to the byte: receipts with and without a QRIS that fits the native command, kitchen tickets, both paper
// widths, and letters outside ASCII still folded; a printer that had PC858 prints its letters as before. The hashes
// were taken from the renderer before the change.
func TestDefaultPrintBytesUnchanged(t *testing.T) {
	full, err := os.ReadFile("testdata/fnb-full.json")
	if err != nil {
		t.Fatal(err)
	}
	accented := strings.Replace(saleJSON, "Tahu goreng original", "Crème brûlée — café", 1)
	// a static QRIS (134 bytes) keeps 6-dot modules on both papers; a long dynamic one (194 bytes) keeps them on 80 mm,
	// while on 58 mm its modules now shrink so the quiet zone fits the paper (escpos.NativeQRModule)
	qris := "00020101021226670016COM.NOBUBANK.WWW01189360050300000879140214" + strings.Repeat("0123456789", 6) + "6304ABCD"
	long := "00020101021226670016COM.NOBUBANK.WWW01189360050300000879140214" + strings.Repeat("0123456789", 12) + "6304ABCD"
	for _, c := range []struct {
		name, raw, layout, qr string
		cols                  int
		want                  string
		opts                  Options
	}{
		{"full-58", string(full), "", "", escpos.Cols58, "d15427920fe8f3cfa5b2d413f91af8f7ece35e7f93bf562139f0675fae55cb8a", Options{}},
		{"full-80", string(full), "", "", escpos.Cols80, "c8ee27d94e8f878cf04768c40aa26efbce05c3cdce5894d5672f05977cc9efb5", Options{}},
		{"sale-80", saleJSON, "", "", escpos.Cols80, "ec69c27c5212d57e7c4dd16665a42ad2a9cd281c6ca58e1898a2494fa3d1cec2", Options{}},
		{"accented-58", accented, "", "", escpos.Cols58, "fc34012ab7a2779d0b00c06bcc5db7417afe0c674654bdcdb6ec03d7cb2c4de5", Options{}},
		{"accented-80", accented, "", "", escpos.Cols80, "579ae6794d0d0de354e9c1f28c0b2b38843e8fdc6c388a5c839b04c5c2e0c6c9", Options{}},
		{"qris-58", saleJSON, "", qris, escpos.Cols58, "2d9dd32d34dd39ab7e233b9da08782e39f4f6510993035c189ea9a6ba99487b2", Options{}},
		{"qris-80", saleJSON, "", qris, escpos.Cols80, "8697c2e63564738ba3d0c9f3c48a97fcca9f8c6e8b35125a7e0301bd12f2187d", Options{}},
		{"long-qris-80", saleJSON, "", long, escpos.Cols80, "61b7dda6266d10823ce5b7cd35d9cb5346893841be3a904dc6cfc389ddab831b", Options{}},
		{"kitchen-58", saleJSON, "kitchen", "", escpos.Cols58, "0c4401339b64afa7c82ccaf5ba140b7ceb01d1c7e5454f4923903541276af11c", Options{}},
		{"kitchen-80", accented, "kitchen", "", escpos.Cols80, "aaf1b497fef5f7800b46c43cbbdfc87716afbee3d95f42ec787d265e037dc620", Options{}},
		// a printer that already had code_page "pc858:19": the PC858 letters it printed before still print the same
		{"pc858-80", accented, "", "", escpos.Cols80, "64c481e3009273c4818dd59c123055a96dc3ca696a8b3fdcc3f0c62c5257cea3", Options{CodePage: "pc858", CodePageN: 19}},
	} {
		j, err := ParseJob([]byte(c.raw))
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		j.Layout, j.QR, j.QRLabel = c.layout, c.qr, "Scan QRIS untuk bayar"
		out, err := RenderWith(j, c.cols, c.opts)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		sum := sha256.Sum256(out)
		if got := hex.EncodeToString(sum[:]); got != c.want {
			t.Errorf("%s: bytes changed: sha256 %s, want %s\n%s", c.name, got, c.want, escpos.Decode(out))
		}
	}
}
