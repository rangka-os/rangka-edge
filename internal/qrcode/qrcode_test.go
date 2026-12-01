package qrcode

import (
	"encoding/hex"
	"encoding/json"
	"os"
	"testing"
)

// testdata/decoded.json holds symbols this encoder made that zxing-cpp 2.3.0 (an independent decoder) read back to
// their data (testdata/verify_decode.py); the encoder must keep making them module for module.
func TestMatchesDecodedSymbols(t *testing.T) {
	raw, err := os.ReadFile("testdata/decoded.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Data    string   `json:"data"`
		Level   int      `json:"level"`
		Version int      `json:"version"`
		Mask    int      `json:"mask"`
		Rows    []string `json:"rows"`
	}
	if err := json.Unmarshal(raw, &cases); err != nil || len(cases) == 0 {
		t.Fatalf("%v %d", err, len(cases))
	}
	for _, k := range cases {
		data, _ := hex.DecodeString(k.Data)
		c, err := Encode(data, Level(k.Level))
		if err != nil {
			t.Fatal(err)
		}
		if c.Version != k.Version || c.Mask != k.Mask || c.Size != len(k.Rows) {
			t.Errorf("%.20q: version %d mask %d, want %d %d", data, c.Version, c.Mask, k.Version, k.Mask)
			continue
		}
		for y, row := range k.Rows {
			for x, ch := range row {
				if c.Dark(x, y) != (ch == '1') {
					t.Fatalf("%.20q: module %d,%d differs", data, x, y)
				}
			}
		}
	}
}

func TestTooLong(t *testing.T) {
	if _, err := Encode(make([]byte, 3000), H); err != ErrTooLong {
		t.Fatalf("err = %v", err)
	}
}
