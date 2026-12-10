package devices

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

// Line is the sale line a weighed item becomes: qty is the weight in the item's selling unit, as a decimal text
// (never a float), so the screen's engine prices it like a typed qty.
type Line struct {
	Item     string      `json:"item"`
	Qty      json.Number `json:"qty"` // 1.234 (Kg), 1234 (Gram), 12.34 (Ons): exact decimals, never a float
	UOM      string      `json:"uom"`
	WeightMG int64       `json:"weight_mg"`
	perG     int64       // grams per unit of UOM: 1000 kg, 100 ons, 1 g
}

// weightUnits maps unit names an item may sell in to grams per unit (catalogue's defaults are Kg and Gram; "ons" is
// 100 g as Indonesian markets weigh).
var weightUnits = map[string]int64{"kg": 1000, "kilogram": 1000, "kilo": 1000, "g": 1, "gr": 1, "gram": 1,
	"ons": 100, "hg": 100}

// lineFor reads the item's selling unit (sales_uom, else stock_uom) and refuses one that is not a weight.
func lineFor(name string, row json.RawMessage) (Line, error) {
	var it struct {
		SalesUOM any `json:"sales_uom"`
		StockUOM any `json:"stock_uom"`
	}
	if err := json.Unmarshal(row, &it); err != nil {
		return Line{}, fmt.Errorf("data barang %s tidak terbaca", name)
	}
	uom := linkName(it.SalesUOM)
	if uom == "" {
		uom = linkName(it.StockUOM)
	}
	g, ok := weightUnits[strings.ToLower(strings.TrimSpace(uom))]
	if !ok {
		if uom == "" {
			uom = "(kosong)"
		}
		return Line{}, fmt.Errorf("Barang %s dijual per %s, bukan satuan berat (Kg, Gram, Ons).", name, uom)
	}
	return Line{Item: name, UOM: uom, perG: g}, nil
}

// linkName is a link value as the kernel sends it: the name, or {name, title}.
func linkName(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case map[string]any:
		if s, ok := x["name"].(string); ok {
			return s
		}
	}
	return ""
}

// withWeight sets qty from milligrams: whole grams (rounded half up), then divided by the unit, with as many
// decimals as a gram needs (kg 3, ons 2, gram 0).
func (l Line) withWeight(mg int64) Line {
	l.WeightMG = mg
	g := (mg + 500) / 1000
	dec := len(strconv.FormatInt(l.perG, 10)) - 1
	whole, frac := g/l.perG, g%l.perG
	if dec == 0 {
		l.Qty = json.Number(strconv.FormatInt(whole, 10))
		return l
	}
	l.Qty = json.Number(fmt.Sprintf("%d.%0*d", whole, dec, frac))
	return l
}
