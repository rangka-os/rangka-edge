package devices

import (
	"fmt"
	"math/big"
	"strings"
)

// Weight is one reading of a scale.
type Weight struct {
	MG     int64  `json:"mg"`     // milligrams, negative under zero
	Value  string `json:"value"`  // the number as the scale sent it, e.g. "1.234" or "-0.005"
	Unit   string `json:"unit"`   // kg | g | lb | oz
	Stable bool   `json:"stable"` // the scale says the weight has settled
	Status string `json:"status"` // ok | motion | overload | underload | error
}

// Weight statuses.
const (
	StatusOK        = "ok"
	StatusMotion    = "motion"
	StatusOverload  = "overload"
	StatusUnderload = "underload"
	StatusError     = "error"
)

// mgPerUnit is how many milligrams one unit holds, exactly (1 lb = 0.45359237 kg, 1 oz = 1/16 lb).
var mgPerUnit = map[string]*big.Rat{
	"kg": big.NewRat(1000000, 1),
	"g":  big.NewRat(1000, 1),
	"lb": big.NewRat(45359237, 100),
	"oz": big.NewRat(45359237, 1600),
}

// normUnit maps the unit spellings scales send to kg, g, lb or oz ("" when unknown).
func normUnit(u string) string {
	switch strings.ToLower(strings.TrimSpace(u)) {
	case "kg", "kgs", "k":
		return "kg"
	case "g", "gr", "gm", "grm":
		return "g"
	case "lb", "lbs", "l":
		return "lb"
	case "oz", "o":
		return "oz"
	}
	return ""
}

// toMG converts a decimal text ("1.234", "-0,5", "+  12") in unit to milligrams, rounded half away from zero.
func toMG(value, unit string) (int64, string, error) {
	v := strings.ReplaceAll(strings.TrimSpace(value), " ", "")
	v = strings.Replace(v, ",", ".", 1)
	v = strings.TrimPrefix(v, "+")
	f, ok := mgPerUnit[unit]
	if !ok {
		return 0, "", fmt.Errorf("unknown unit %q", unit)
	}
	r, ok := new(big.Rat).SetString(v)
	if !ok || v == "" || strings.ContainsAny(v, "eE/") {
		return 0, "", fmt.Errorf("not a weight: %q", value)
	}
	r.Mul(r, f)
	// round half away from zero
	num, den := new(big.Int).Set(r.Num()), r.Denom()
	neg := num.Sign() < 0
	num.Abs(num)
	q, m := new(big.Int).QuoRem(num, den, new(big.Int))
	if new(big.Int).Mul(m, big.NewInt(2)).Cmp(den) >= 0 {
		q.Add(q, big.NewInt(1))
	}
	if neg {
		q.Neg(q)
	}
	if !q.IsInt64() {
		return 0, "", fmt.Errorf("weight out of range: %q", value)
	}
	clean := v
	if strings.HasPrefix(clean, ".") {
		clean = "0" + clean
	} else if strings.HasPrefix(clean, "-.") {
		clean = "-0" + clean[1:]
	}
	return q.Int64(), clean, nil
}
