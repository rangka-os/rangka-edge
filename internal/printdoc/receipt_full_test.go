package printdoc

import (
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/rangka-os/rangka-edge/internal/escpos"
)

// The full F&B receipt (G1 of the pilot plan, approved on paper by the owner): options under their line, subtotal,
// service charge, PBJT, rounding, then the total; cashier, local time and table in the head.
func TestReceiptFullFnB(t *testing.T) {
	raw, err := os.ReadFile("testdata/fnb-full.json")
	if err != nil {
		t.Fatal(err)
	}
	j, err := ParseJob(raw)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		cols int
		file string
	}{{escpos.Cols58, "testdata/fnb-full-58.txt"}, {escpos.Cols80, "testdata/fnb-full-80.txt"}} {
		want, _ := os.ReadFile(c.file)
		got := escpos.Decode(Receipt(j, c.cols))
		if got != string(want) {
			t.Errorf("%d cols: receipt differs from %s\n%s", c.cols, c.file, got)
		}
		for _, l := range strings.Split(got, "\n") {
			if len(l) > c.cols {
				t.Errorf("%d cols: line too long %q", c.cols, l)
			}
		}
	}
}

// The paper adds up: subtotal + service + PBJT + rounding - discounts = TOTAL, read back from the printed lines.
func TestReceiptFullAddsUp(t *testing.T) {
	raw, _ := os.ReadFile("testdata/fnb-full.json")
	j, _ := ParseJob(raw)
	got := escpos.Decode(Receipt(j, escpos.Cols58))
	amount := func(label string) int64 {
		for _, l := range strings.Split(got, "\n") {
			if strings.HasPrefix(l, label) {
				f := strings.Fields(l)
				v := strings.ReplaceAll(f[len(f)-1], ".", "")
				n := int64(0)
				for _, c := range v {
					n = n*10 + int64(c-'0')
				}
				if strings.Contains(l, "-Rp") {
					n = -n
				}
				return n
			}
		}
		t.Fatalf("no line %q in\n%s", label, got)
		return 0
	}
	sum := amount("Subtotal") + amount("Service charge") + amount("PBJT") + amount("Pembulatan")
	if total := amount("TOTAL"); sum != total {
		t.Fatalf("printed lines add to %d, TOTAL is %d\n%s", sum, total, got)
	}
}

func TestReceiptHardCases(t *testing.T) {
	j, err := ParseJob([]byte(`{"doc": {"name": "STRK-BTR-K2-2612-00001", "date": "2026-12-01", "sold_at": "2026-12-01T03:05:00Z",
	 "docstatus": 1, "order_type": "takeaway", "parties": 2, "promo_name": "Hemat Akhir Bulan",
	 "options": [{"line": "A", "option": "OPT-X", "price_delta": -2000}, {"line": "GONE", "label": "Tidak tercetak", "price_delta": 9000}],
	 "items": [
	  {"line_key": "A", "description": "Mie Ayam Jamur Bakso Pangsit Komplit Super Pedas Level Lima Extra Topping", "qty": 1, "rate": 30000, "amount": 30000,
	   "promo_name": "Beli 2 gratis 1", "promo_discount": 3000},
	  {"description": "Crème brûlée — édition spéciale 🍮", "qty": 1, "rate": 25000, "amount": 0, "is_gift": true}],
	 "subtotal": 52000, "bill_promo": 4000, "member_discount": 1000, "points_redeemed": 100, "points_discount": 500,
	 "promo_total": 7000, "grand_total": 46500, "deposit_used": 6500, "amount_due": 40000,
	 "payments": [{"method": "cash", "amount": 20000, "party": 1}, {"method": "qris", "ref": "QR-998877665544", "amount": 20000, "party": 2}]},
	 "cashier": "Siti Nurhaliza Binti Abdullah Rahman", "copy": true}`))
	if err != nil {
		t.Fatal(err)
	}
	got := escpos.Decode(Receipt(j, escpos.Cols58))
	for _, want := range []string{
		"SALINAN\n", "Tanggal         1 Des 2026 03.05\n", "Kasir\n   Siti Nurhaliza Binti Abdullah\n                          Rahman\n",
		"Pesanan              Bawa pulang\n", "  1 x Rp 32.000        Rp 32.000\n  + OPT-X              -Rp 2.000\n", "  Promo Beli 2 gratis 1\n                       -Rp 3.000\n",
		"Creme brulee - edition speciale\n  1 x Rp 25.000           Gratis\n",
		"Subtotal               Rp 52.000\n", "Promo nota Hemat Akhir Bulan\n                       -Rp 4.000\n", "Diskon member          -Rp 1.000\n",
		"Tukar 100 poin           -Rp 500\n", "Hemat dari promo        Rp 7.000\n", "TOTAL                  Rp 46.500\n",
		"Deposit                 Rp 6.500\n", "Bagian 1: Tunai        Rp 20.000\n", "Bagian 2: QRIS QR-998877665544\n                       Rp 20.000\n", "LUNAS\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("receipt lacks %q\n%s", want, got)
		}
	}
	if strings.Contains(got, "Tidak tercetak") || strings.Contains(got, "[LACI]") {
		t.Errorf("an option of a removed line or a drawer kick on a copy printed\n%s", got)
	}
	for _, l := range strings.Split(got, "\n") {
		if len(l) > escpos.Cols58 {
			t.Errorf("line over 32 columns: %q", l)
		}
	}
}

func TestReceiptAmountDueZeroPrintsNoCash(t *testing.T) {
	j, _ := ParseJob([]byte(`{"name": "S-1", "docstatus": 1, "items": [], "grand_total": 10000, "deposit_used": 10000, "amount_due": 0}`))
	got := escpos.Decode(Receipt(j, escpos.Cols58))
	if strings.Contains(got, "Tunai") || !strings.Contains(got, "Deposit                Rp 10.000\n") {
		t.Fatalf("a sale paid by deposit prints no cash line\n%s", got)
	}
}

func TestClockOf(t *testing.T) {
	for in, want := range map[string]string{
		"2026-11-30T12:41:05+07:00": "12.41", "2026-11-30 07:05:00": "07.05", "2026-11-30T23:59:59Z": "23.59",
		"2026-11-30": "", "2026-11-30T24:00:00Z": "", "2026-02-30T10:00:00Z": "", "garbage-string-x": "", "2026-11-30T1a:00": "",
	} {
		if got := ClockOf(in); got != want {
			t.Errorf("ClockOf(%q) = %q, want %q", in, got, want)
		}
	}
}

// The kitchen ticket shows each line's options (Less sugar, Oat milk) and where the order goes (table, dine in or
// take away), never prices.
func TestKitchenOptionsAndTable(t *testing.T) {
	raw, _ := os.ReadFile("testdata/fnb-full.json")
	j, _ := ParseJob(raw)
	j.PrintedAt = "2026-11-30T12:41:30+07:00"
	got := escpos.Decode(Kitchen(j, escpos.Cols58))
	for _, want := range []string{
		"Meja          A3 (Makan di sini)\n", "Jam                        12.41\n",
		"Dobel\n   + Pedas level 5\n   * telur matang\n", "1 x Es Kopi Susu Gula Aren\n   + Less sugar\n   + Oat milk\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("kitchen ticket lacks %q\n%s", want, got)
		}
	}
	if strings.Contains(got, "Rp") {
		t.Errorf("kitchen ticket shows a price\n%s", got)
	}
	j.Doc["order_type"], j.Doc["table"], j.Table = "takeaway", "", ""
	if got := escpos.Decode(Kitchen(j, escpos.Cols58)); !strings.Contains(got, "Jenis                Bawa pulang\n") {
		t.Errorf("a take-away ticket says so\n%s", got)
	}
}

// The amounts column of the lines adds up to the subtotal: base price rows, paid options, line discounts and promos
// are each their own amount, never a total of other rows (owner's call on paper, 1 Dec 2026).
func TestReceiptLinesAddUpToSubtotal(t *testing.T) {
	j, err := ParseJob([]byte(`{"doc": {"name": "S-2", "date": "2026-12-01", "docstatus": 1,
	 "options": [{"line": "A", "label": "Oat milk", "price_delta": 5000}, {"line": "A", "label": "Less sugar", "price_delta": 0},
	             {"line": "B", "label": "Extra shot", "price_delta": 6000}, {"line": "C", "label": "Vanilla", "price_delta": 4000}],
	 "items": [
	  {"line_key": "A", "description": "Es Kopi Susu Gula Aren", "qty": 2, "rate": 28000, "option_delta": 5000, "amount": 56000},
	  {"line_key": "B", "description": "Americano", "qty": 3, "rate": 26000, "discount_pct": 10, "amount": 70200},
	  {"description": "Air mineral", "qty": 1, "rate": 5000, "amount": 5000},
	  {"description": "Croissant", "qty": 3, "rate": 27000, "promo_name": "Hemat 10%", "promo_discount": 8100, "amount": 72900},
	  {"line_key": "C", "description": "Latte", "qty": 1.5, "rate": 31000, "option_delta": 4000, "discount_pct": 12.5,
	   "promo_name": "Happy hour", "promo_discount": 6975, "amount": 33713}],
	 "subtotal": 237813, "grand_total": 237813, "payments": [{"method": "cash", "amount": 237813}]}}`))
	if err != nil {
		t.Fatal(err)
	}
	got := escpos.Decode(Receipt(j, escpos.Cols58))
	for _, want := range []string{
		"Es Kopi Susu Gula Aren\n  2 x Rp 23.000        Rp 46.000\n  + Oat milk (2x)      Rp 10.000\n  + Less sugar\n",
		"Americano\n  3 x Rp 20.000        Rp 60.000\n  + Extra shot (3x)    Rp 18.000\n  Diskon 10%           -Rp 7.800\n",
		"Croissant\n  3 x Rp 27.000        Rp 81.000\n  Promo Hemat 10%      -Rp 8.100\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("receipt lacks %q\n%s", want, got)
		}
	}
	// the lines section is between the second and the third rule
	parts := strings.Split(got, strings.Repeat("-", escpos.Cols58)+"\n")
	sum := int64(0)
	for _, l := range strings.Split(parts[2], "\n") {
		i := strings.LastIndex(l, "Rp ")
		if i < 0 {
			continue
		}
		n, _ := strconv.ParseInt(strings.ReplaceAll(l[i+3:], ".", ""), 10, 64)
		if strings.HasSuffix(l[:i], "-") {
			n = -n
		}
		sum += n
	}
	if sum != 237813 {
		t.Fatalf("line amounts add to %d, subtotal is 237813\n%s", sum, got)
	}
}
