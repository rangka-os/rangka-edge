// Package printdoc lays out the documents an outlet prints on a thermal printer: the cashier receipt (struk) and the
// kitchen ticket (tiket dapur). A layout reads the record as the kernel returns it (GET /api/v1/r/pos_sale/<name>,
// module pos in rangka-apps) and writes ESC/POS through package escpos. Layouts are deterministic: the same record
// prints the same bytes, so a reprint after a paper jam is the same receipt.
//
// The receipt follows the 80 mm HTML print format pos_receipt of module pos (same order, same words), so a sale reads
// the same whether it was printed from the browser or through Edge.
package printdoc

import (
	"encoding/json"
	"fmt"
	"image"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/rangka-os/rangka-edge/internal/escpos"
)

// Header is the business block at the top of a receipt (the site's letterhead: legal name, address, phone, NPWP).
type Header struct {
	Name    string `json:"name"`
	Address string `json:"address"`
	Phone   string `json:"phone"`
	NPWP    string `json:"npwp"`
	Footer  string `json:"footer"`
}

// Job is what `rangka-edge print` reads: the record plus what the layout needs around it. A bare pos_sale record (no
// "doc" key) is read as {"doc": record}.
type Job struct {
	Layout     string         `json:"layout"`      // receipt | kitchen
	Doc        map[string]any `json:"doc"`         // the pos_sale record
	Header     Header         `json:"header"`      // receipt only
	OutletName string         `json:"outlet_name"` // shown under the header (receipt) or at the top (kitchen)
	Station    string         `json:"station"`     // kitchen: the station the ticket is for (Dapur, Bar)
	PrintedAt  string         `json:"printed_at"`  // RFC3339; kitchen prints its time
	Cashier    string         `json:"cashier"`     // receipt: the cashier's name (the person unlocked on the device)
	Time       string         `json:"time"`        // receipt: the sale's local time "12.41"; else read from doc.sold_at
	Table      string         `json:"table"`       // receipt: the table's label; else doc.table
	Drawer     bool           `json:"drawer"`      // receipt: kick the cash drawer (a cash payment)
	QR         string         `json:"qr"`          // receipt: a code to scan (a QRIS payload to pay a bill), printed after the payments
	QRLabel    string         `json:"qr_label"`    // receipt: the line above the code ("Scan untuk bayar")
	Copy       bool           `json:"copy"`        // a reprint: prints SALINAN
}

// ParseJob reads a job; a JSON object without "doc" is taken as the record itself.
func ParseJob(raw []byte) (Job, error) {
	var probe map[string]json.RawMessage
	if err := json.Unmarshal(raw, &probe); err != nil || probe == nil {
		return Job{}, fmt.Errorf("print job must be a JSON object")
	}
	var j Job
	if _, ok := probe["doc"]; ok {
		if err := json.Unmarshal(raw, &j); err != nil {
			return Job{}, fmt.Errorf("print job: %v", err)
		}
	} else {
		var rec map[string]any
		if err := json.Unmarshal(raw, &rec); err != nil {
			return Job{}, err
		}
		if r, ok := rec["record"].(map[string]any); ok { // the kernel's {record: ...} envelope
			rec = r
		}
		j.Doc = rec
	}
	if j.Doc == nil || str(j.Doc["name"]) == "" {
		return Job{}, fmt.Errorf("print job has no record name")
	}
	return j, nil
}

// Options are what a printer brings to a layout, set where the printer is configured (rangka-edge serve, print
// flags): never by the job, so a screen cannot make a printer do what it cannot.
type Options struct {
	Logo      image.Image // receipt: printed above the business name, at most half the paper wide
	QRImage   bool        // draw QR codes as raster images (printers without the native GS ( k command)
	CodePage  string      // a code page the printer holds ("pc858"); empty folds letters to ASCII
	CodePageN byte        // the printer's ESC t number for CodePage (19 for PC858 on Epson and most compatibles)
}

// Render lays out the job for a printer with cols columns and no options.
func Render(j Job, cols int) ([]byte, error) { return RenderWith(j, cols, Options{}) }

// RenderWith lays out the job for a printer with cols columns and the printer's options.
func RenderWith(j Job, cols int, o Options) ([]byte, error) {
	switch j.Layout {
	case "", "receipt":
		return ReceiptWith(j, cols, o)
	case "kitchen":
		return KitchenWith(j, cols, o)
	}
	return nil, fmt.Errorf("unknown layout %q (receipt, kitchen)", j.Layout)
}

func start(cols int, o Options) (*escpos.Builder, error) {
	b := escpos.New(cols)
	if o.CodePage != "" {
		if err := b.CodePage(o.CodePage, o.CodePageN); err != nil {
			return nil, err
		}
	}
	return b, nil
}

// Receipt is the cashier receipt of a pos_sale with no printer options.
func Receipt(j Job, cols int) []byte {
	b, _ := ReceiptWith(j, cols, Options{})
	return b
}

// Kitchen is the kitchen ticket of a pos_sale with no printer options.
func Kitchen(j Job, cols int) []byte {
	b, _ := KitchenWith(j, cols, Options{})
	return b
}

// ReceiptWith is the cashier receipt of a pos_sale. Its amounts follow the HTML print format pos_receipt of module pos
// (same lines, same words, same order): line options and promos under each line, then subtotal, bill promos and
// discounts, service charge, PBJT, rounding, the total, payments and change, so the paper adds up to the total.
func ReceiptWith(j Job, cols int, o Options) ([]byte, error) {
	d := j.Doc
	b, err := start(cols, o)
	if err != nil {
		return nil, err
	}
	if o.Logo != nil {
		b.Image(o.Logo, b.Dots()/2)
	}
	b.Align(escpos.Center)
	if j.Header.Name != "" {
		b.Bold(true).Size(true, false).Line(j.Header.Name).Size(false, false).Bold(false)
	}
	for _, l := range strings.Split(j.Header.Address, "\n") {
		if strings.TrimSpace(l) != "" {
			b.Line(strings.TrimSpace(l))
		}
	}
	if j.Header.Phone != "" {
		b.Line(j.Header.Phone)
	}
	if j.Header.NPWP != "" {
		b.Line("NPWP " + j.Header.NPWP)
	}
	if j.OutletName != "" {
		b.Line(j.OutletName)
	}
	if j.Copy {
		b.Bold(true).Line("SALINAN").Bold(false)
	}
	b.Align(escpos.Left).Rule('-')
	b.Pair("Struk", str(d["name"]))
	when := Date(str(d["date"]))
	if t := j.Time; t != "" {
		when += " " + t
	} else if t := ClockOf(str(d["sold_at"])); t != "" {
		when += " " + t
	}
	b.Pair("Tanggal", when)
	if j.Cashier != "" {
		b.Pair("Kasir", j.Cashier)
	}
	tableLine(b, j, "Pesanan")
	if v := str(d["buyer"]); v != "" {
		b.Pair("Pembeli", v)
	}
	b.Rule('-')
	opts := rows(d["options"])
	// every amount on a line is its own price and the amounts column adds up to the subtotal (owner's call, F&B pilot
	// G1): the item at its base price (rate less its options' extras), each paid option with its own amount, the line
	// discount as its own row, then the line promo; nothing on the paper is a total of other rows above the subtotal
	for _, row := range rows(d["items"]) {
		name := str(row["description"])
		if name == "" {
			name = str(row["item"])
		}
		b.Line(name)
		qty, rate := num(row["qty"]), num(row["rate"])
		los := lineOptions(opts, str(row["line_key"]))
		extra := num(row["option_delta"])
		if _, ok := row["option_delta"]; !ok {
			for _, o := range los {
				extra += num(o["price_delta"])
			}
		}
		gift := truthy(row["is_gift"])
		if gift {
			b.Pair("  "+Number(qty)+" x "+Rupiah(rate-extra), "Gratis")
			for _, o := range los {
				b.Line("  + " + optLabel(o))
			}
			continue
		}
		// rows rounded to the rupiah as printed; the discount row takes what is left so the line's rows add up to its
		// amount exactly (amount is net of the line discount and the promo; subtotal is the sum of amounts)
		baseAmt := math.Round(qty * (rate - extra))
		b.Pair("  "+Number(qty)+" x "+Rupiah(rate-extra), Rupiah(baseAmt)) // the note goes to the kitchen ticket
		printed := baseAmt
		for _, o := range los {
			label, v := optLabel(o), num(o["price_delta"])
			if v == 0 {
				b.Line("  + " + label)
				continue
			}
			if qty != 1 {
				label += " (" + Number(qty) + "x)"
			}
			b.Pair("  + "+label, Rupiah(math.Round(v*qty)))
			printed += math.Round(v * qty)
		}
		promo := math.Round(num(row["promo_discount"]))
		if off := math.Round(num(row["amount"])) - printed + promo; off != 0 {
			label := "  Diskon"
			if p := num(row["discount_pct"]); p != 0 {
				label += " " + Number(p) + "%"
			}
			b.Pair(label, Rupiah(off))
		}
		if promo != 0 {
			b.Pair("  Promo "+str(row["promo_name"]), "-"+Rupiah(promo))
		}
	}
	b.Rule('-')
	adds := false
	for _, f := range []string{"discount_amount", "bill_promo", "member_discount", "points_discount", "service_charge", "pbjt", "rounding"} {
		if num(d[f]) != 0 {
			adds = true
		}
	}
	if adds {
		b.Pair("Subtotal", Rupiah(num(d["subtotal"])))
	}
	if v := num(d["bill_promo"]); v != 0 {
		b.Pair(strings.TrimSpace("Promo nota "+str(d["promo_name"])), "-"+Rupiah(v))
	}
	if v := num(d["member_discount"]); v != 0 {
		b.Pair("Diskon member", "-"+Rupiah(v))
	}
	if v := num(d["points_discount"]); v != 0 {
		b.Pair("Tukar "+Number(num(d["points_redeemed"]))+" poin", "-"+Rupiah(v))
	}
	if v := num(d["discount_amount"]); v != 0 {
		b.Pair("Diskon nota", "-"+Rupiah(v))
	}
	if v := num(d["promo_total"]); v != 0 {
		b.Pair("Hemat dari promo", Rupiah(v))
	}
	if v := num(d["service_charge"]); v != 0 {
		b.Pair("Service charge "+Number(num(d["service_pct"]))+"%", Rupiah(v))
	}
	if v := num(d["pbjt"]); v != 0 {
		b.Pair("PBJT "+Number(num(d["pbjt_pct"]))+"%", Rupiah(v))
	}
	if v := num(d["rounding"]); v != 0 {
		b.Pair("Pembulatan", Rupiah(v))
	}
	b.Bold(true).Pair("TOTAL", Rupiah(num(d["grand_total"]))).Bold(false)
	if v := num(d["ppn_in_sales"]); v != 0 {
		b.Pair("Termasuk PPN", Rupiah(v))
	}
	if v := num(d["deposit_used"]); v != 0 {
		b.Pair("Deposit", Rupiah(v))
	}
	pays := rows(d["payments"])
	split := num(d["parties"]) > 1
	for _, p := range pays {
		label := "Tunai"
		if str(p["method"]) == "qris" {
			label = "QRIS"
			if r := str(p["ref"]); r != "" {
				label += " " + r
			}
		}
		if split {
			label = "Bagian " + str(p["party"]) + ": " + label
		}
		b.Pair(label, Rupiah(num(p["amount"])))
	}
	if len(pays) == 0 {
		// pos_receipt prints the amount due (the total less a member's deposit); a record without it, the total
		if _, ok := d["amount_due"]; ok {
			if v := num(d["amount_due"]); v != 0 {
				b.Pair("Tunai", Rupiah(v))
			}
		} else {
			b.Pair("Tunai", Rupiah(num(d["grand_total"])))
		}
	}
	if v := num(d["change_amount"]); v != 0 {
		b.Pair("Kembalian", Rupiah(v))
	}
	if escpos.QRFits(j.QR, o.QRImage) {
		b.Align(escpos.Center)
		if j.QRLabel != "" {
			b.Line(j.QRLabel)
		}
		if o.QRImage {
			b.QRImage(j.QR)
		} else {
			b.QR(j.QR)
		}
	}
	b.Align(escpos.Center).Bold(true)
	switch str(d["docstatus"]) {
	case "0":
		b.Line("DRAF, BELUM DIBAYAR")
	case "2":
		b.Line("BATAL")
	default:
		b.Line("LUNAS")
	}
	b.Bold(false).Rule('-')
	footer := j.Header.Footer
	if footer == "" {
		footer = "Terima kasih"
	}
	b.Line(footer)
	b.Feed(3).Cut()
	// the cash drawer opens only for a paid receipt printed the first time: never for a draft, a void or a copy
	if j.Drawer && str(d["docstatus"]) == "1" && !j.Copy {
		b.OpenDrawer()
	}
	return b.Bytes(), nil
}

// optLabel is an option's name on paper: its label, else its record name.
func optLabel(o map[string]any) string {
	if l := str(o["label"]); l != "" {
		return l
	}
	return str(o["option"])
}

// tableLine prints the table and the order type ("Meja  A3 (Makan di sini)"), or the order type alone under label
// when the sale has no table ("Bawa pulang"); nothing when it has neither.
func tableLine(b *escpos.Builder, j Job, label string) {
	table := j.Table
	if table == "" {
		table = str(j.Doc["table"])
	}
	kind := orderTypes[str(j.Doc["order_type"])]
	switch {
	case table != "" && kind != "":
		b.Pair("Meja", table+" ("+kind+")")
	case table != "":
		b.Pair("Meja", table)
	case kind != "":
		b.Pair(label, kind)
	}
}

// lineOptions are the options rows of one line (pos_sale.options names its line by line_key); a line without a key,
// or an option whose line is gone, prints none.
func lineOptions(opts []map[string]any, key string) []map[string]any {
	var out []map[string]any
	if key == "" {
		return out
	}
	for _, o := range opts {
		if str(o["line"]) == key {
			out = append(out, o)
		}
	}
	return out
}

// orderTypes are the words of pos_sale.order_type (module pos).
var orderTypes = map[string]string{"dine_in": "Makan di sini", "takeaway": "Bawa pulang", "online": "Online"}

// ClockOf reads the wall-clock time written in a timestamp ("2026-11-30T12:41:05+07:00" -> "12.41"): the hour and
// minute as written, in the timestamp's own offset, never converted; anything else gives "".
func ClockOf(s string) string {
	if len(s) < 16 || (s[10] != 'T' && s[10] != ' ') {
		return ""
	}
	if _, err := time.Parse("2006-01-02", s[:10]); err != nil {
		return ""
	}
	h, m := s[11:13], s[14:16]
	if s[13] != ':' || !digits(h) || !digits(m) || h > "23" || m > "59" {
		return ""
	}
	return h + "." + m
}

func digits(s string) bool {
	for _, c := range s {
		if c < '0' || c > '9' {
			return false
		}
	}
	return s != ""
}

// truthy is a check field as a record carries it: true, a non-zero number, or "1"/"true".
func truthy(v any) bool {
	switch x := v.(type) {
	case bool:
		return x
	case string:
		return x == "1" || x == "true"
	}
	return num(v) != 0
}

// KitchenWith is the kitchen ticket of a pos_sale: what to make, big enough to read from the stove, no prices.
func KitchenWith(j Job, cols int, o Options) ([]byte, error) {
	d := j.Doc
	b, err := start(cols, o)
	if err != nil {
		return nil, err
	}
	b.Align(escpos.Center).Bold(true).Size(true, true)
	station := j.Station
	if station == "" {
		station = "DAPUR"
	}
	b.Line(strings.ToUpper(station))
	b.Size(false, false).Bold(false)
	if j.OutletName != "" {
		b.Line(j.OutletName)
	}
	if j.Copy {
		b.Bold(true).Line("SALINAN").Bold(false)
	}
	b.Align(escpos.Left).Rule('=')
	b.Pair("Pesanan", str(d["name"]))
	tableLine(b, j, "Jenis")
	if v := str(d["buyer"]); v != "" {
		b.Pair("Atas nama", v)
	}
	if t, err := time.Parse(time.RFC3339, j.PrintedAt); err == nil {
		b.Pair("Jam", t.Format("15.04")) // the Indonesian clock, as the receipt
	}
	b.Rule('=')
	opts := rows(d["options"])
	for _, row := range rows(d["items"]) {
		name := str(row["description"])
		if name == "" {
			name = str(row["item"])
		}
		b.Bold(true).Size(false, true).Line(Number(num(row["qty"]))+" x "+name).Size(false, false).Bold(false)
		for _, o := range lineOptions(opts, str(row["line_key"])) {
			label := str(o["label"])
			if label == "" {
				label = str(o["option"])
			}
			b.Bold(true).Line("   + " + label).Bold(false)
		}
		if n := str(row["note"]); n != "" {
			b.Line("   * " + n)
		}
	}
	b.Rule('=')
	b.Feed(3).Cut()
	return b.Bytes(), nil
}

func rows(v any) []map[string]any {
	list, _ := v.([]any)
	out := make([]map[string]any, 0, len(list))
	for _, x := range list {
		if m, ok := x.(map[string]any); ok {
			out = append(out, m)
		}
	}
	return out
}

func str(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	case bool:
		return strconv.FormatBool(x)
	case json.Number:
		return x.String()
	}
	return fmt.Sprint(v)
}

func num(v any) float64 {
	switch x := v.(type) {
	case float64:
		return x
	case int:
		return float64(x)
	case string:
		f, _ := strconv.ParseFloat(strings.TrimSpace(x), 64)
		return f
	case json.Number:
		f, _ := x.Float64()
		return f
	}
	return 0
}

// Rupiah formats a whole-rupiah amount the way the kernel's print helper does: "Rp 1.250.000", "-Rp 5.000"
// (rounded half away from zero).
func Rupiah(n float64) string {
	r := math.Round(n)
	if r < 0 {
		return "-Rp " + thousands(int64(-r))
	}
	return "Rp " + thousands(int64(r))
}

// Number formats a quantity with Indonesian separators, dropping trailing zeros: 2 -> "2", 1.5 -> "1,5".
func Number(n float64) string {
	neg := n < 0
	if neg {
		n = -n
	}
	s := strconv.FormatFloat(n, 'f', 3, 64)
	whole, frac, _ := strings.Cut(s, ".")
	frac = strings.TrimRight(frac, "0")
	w, _ := strconv.ParseInt(whole, 10, 64)
	out := thousands(w)
	if frac != "" {
		out += "," + frac
	}
	if neg {
		out = "-" + out
	}
	return out
}

func thousands(n int64) string {
	s := strconv.FormatInt(n, 10)
	var out []byte
	for i, c := range []byte(s) {
		if i > 0 && (len(s)-i)%3 == 0 {
			out = append(out, '.')
		}
		out = append(out, c)
	}
	return string(out)
}

var months = []string{"Jan", "Feb", "Mar", "Apr", "Mei", "Jun", "Jul", "Agu", "Sep", "Okt", "Nov", "Des"}

// Date prints YYYY-MM-DD as "27 Okt 2026" (the kernel's date helper); anything else as is.
func Date(s string) string {
	if len(s) < 10 {
		return s
	}
	t, err := time.Parse("2006-01-02", s[:10])
	if err != nil {
		return s
	}
	return fmt.Sprintf("%d %s %d", t.Day(), months[t.Month()-1], t.Year())
}
