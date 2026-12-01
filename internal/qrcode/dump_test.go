package qrcode

import (
	"encoding/json"
	"fmt"
	"math/rand"
	"os"
	"strings"
	"testing"
)

func TestDumpForDecoder(t *testing.T) {
	out := os.Getenv("QR_DUMP")
	if out == "" {
		t.Skip()
	}
	r := rand.New(rand.NewSource(7))
	var cases []map[string]any
	add := func(data []byte, l Level) {
		c, err := Encode(data, l)
		if err != nil {
			return
		}
		rows := make([]string, c.Size)
		for y := 0; y < c.Size; y++ {
			var b strings.Builder
			for x := 0; x < c.Size; x++ {
				if c.Dark(x, y) {
					b.WriteByte('1')
				} else {
					b.WriteByte('0')
				}
			}
			rows[y] = b.String()
		}
		cases = append(cases, map[string]any{"data": fmt.Sprintf("%x", data), "level": int(l), "version": c.Version, "mask": c.Mask, "rows": rows})
	}
	if os.Getenv("QR_GOLDEN") != "" {
		qris := "00020101021126610016ID.CO.SHOPEE.WWW01189360091800000000000208000000000303UME51440014ID.CO.QRIS.WWW0215ID10200000000000303UME520458145303360540412005802ID5910Kopi Senja6007Bandung61054028662070703A016304ABCD"
		add([]byte("STRK-BTR-K1-2611-00042"), M)
		add([]byte(qris), M)
		add([]byte(qris), L)
		add([]byte("https://contoh.test/struk/STRK-BTR-K1-2611-00042"), Q)
		add([]byte(strings.Repeat("0123456789", 40)), H)
		raw, _ := json.MarshalIndent(cases, "", " ")
		os.WriteFile(out, raw, 0o644)
		return
	}
	for n := 1; n <= 1200; n += 1 + n/9 {
		for l := L; l <= H; l++ {
			d := make([]byte, n)
			for i := range d {
				d[i] = byte(32 + r.Intn(95))
			}
			add(d, l)
		}
	}
	raw, _ := json.Marshal(cases)
	os.WriteFile(out, raw, 0o644)
}
