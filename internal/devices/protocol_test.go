package devices

import (
	"reflect"
	"testing"
)

func TestToMG(t *testing.T) {
	for _, tc := range []struct {
		v, u string
		mg   int64
		val  string
	}{
		{"1.234", "kg", 1234000, "1.234"},
		{"+  0.500", "kg", 500000, "0.500"},
		{"-0,005", "kg", -5000, "-0.005"},
		{".25", "kg", 250000, "0.25"},
		{"250", "g", 250000, "250"},
		{"0.5", "g", 500, "0.5"},
		{"1", "lb", 453592, "1"},
		{"1.00", "oz", 28350, "1.00"},
	} {
		mg, val, err := toMG(tc.v, tc.u)
		if err != nil || mg != tc.mg || val != tc.val {
			t.Errorf("%q %s: %d %q %v, want %d %q", tc.v, tc.u, mg, val, err, tc.mg, tc.val)
		}
	}
	for _, bad := range []string{"", "abc", "1e3", "1/2"} {
		if _, _, err := toMG(bad, "kg"); err == nil {
			t.Errorf("%q: no error", bad)
		}
	}
}

func feedScale(t *testing.T, proto, unit string, chunks ...string) []Weight {
	t.Helper()
	d, err := newScaleDecoder(proto, unit)
	if err != nil {
		t.Fatal(err)
	}
	var out []Weight
	for _, c := range chunks {
		out = append(out, d.feed([]byte(c))...)
	}
	return out
}

func TestScaleASCII(t *testing.T) {
	got := feedScale(t, ProtoASCII, "", "ST,GS,+  1.2", "34kg\r\nUS,GS,+  1.240kg\r\n", "OL,GS,+ --.---kg\r\n",
		"ST,NT,-  0.010 kg\r\n", "   250 g\n", "1,ST,GS,  0.750kg\r\n", "garbage\r\n")
	want := []Weight{
		{MG: 1234000, Value: "1.234", Unit: "kg", Stable: true, Status: StatusOK},
		{MG: 1240000, Value: "1.240", Unit: "kg", Stable: false, Status: StatusMotion},
		{Unit: "kg", Status: StatusOverload},
		{MG: -10000, Value: "-0.010", Unit: "kg", Stable: true, Status: StatusOK},
		{MG: 250000, Value: "250", Unit: "g", Stable: true, Status: StatusOK},
		{MG: 750000, Value: "0.750", Unit: "kg", Stable: true, Status: StatusOK},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got  %+v\nwant %+v", got, want)
	}
}

func TestScaleSICS(t *testing.T) {
	d, _ := newScaleDecoder(ProtoSICS, "")
	if string(d.poll()) != "SI\r\n" {
		t.Fatalf("poll %q", d.poll())
	}
	got := feedScale(t, ProtoSICS, "", "S S      1.234 kg\r\n", "S D      1.236 kg\r\nS +\r\nS -\r\nES\r\nS I\r\n")
	want := []Weight{
		{MG: 1234000, Value: "1.234", Unit: "kg", Stable: true, Status: StatusOK},
		{MG: 1236000, Value: "1.236", Unit: "kg", Status: StatusMotion},
		{Unit: "kg", Status: StatusOverload},
		{Unit: "kg", Status: StatusUnderload},
		{Unit: "kg", Status: StatusError},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got  %+v\nwant %+v", got, want)
	}
}

func TestScaleToledo(t *testing.T) {
	got := feedScale(t, ProtoToledo, "kg", "\x0201.234\r", "\x02?A\r\x02?B\r", "noise\x0201234\r", "\x02?D\r")
	want := []Weight{
		{MG: 1234000, Value: "01.234", Unit: "kg", Stable: true, Status: StatusOK},
		{Unit: "kg", Status: StatusMotion},
		{Unit: "kg", Status: StatusOverload},
		{MG: 1234000, Value: "01.234", Unit: "kg", Stable: true, Status: StatusOK},
		{Unit: "kg", Status: StatusUnderload},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got  %+v\nwant %+v", got, want)
	}
	if got := feedScale(t, ProtoToledo, "lb", "\x0201234\r"); len(got) != 1 || got[0].Value != "012.34" || got[0].Unit != "lb" {
		t.Fatalf("lb: %+v", got)
	}
}

func TestScaleNCI(t *testing.T) {
	got := feedScale(t, ProtoNCI, "", "\n001.234kg\r\n\x30\x30\r\x03", "\n001.240kg\r\n\x31\x30\r\x03", "\n999.999kg\r\n\x30\x32\r\x03")
	want := []Weight{
		{MG: 1234000, Value: "001.234", Unit: "kg", Stable: true, Status: StatusOK},
		{MG: 1240000, Value: "001.240", Unit: "kg", Status: StatusMotion},
		{Unit: "kg", Status: StatusOverload},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got  %+v\nwant %+v", got, want)
	}
}

func TestScaleHID(t *testing.T) {
	d, _ := newScaleDecoder(ProtoHIDScale, "")
	cases := []struct {
		r    []byte
		want []Weight
	}{
		{[]byte{3, 4, 2, 0, 0xD2, 0x04}, []Weight{{MG: 1234000, Value: "1234", Unit: "g", Stable: true, Status: StatusOK}}},
		{[]byte{3, 4, 3, 0xFD, 0xD2, 0x04}, []Weight{{MG: 1234000, Value: "1.234", Unit: "kg", Stable: true, Status: StatusOK}}},
		{[]byte{3, 3, 0x0B, 0xFF, 10, 0}, []Weight{{MG: 28350, Value: "1.0", Unit: "oz", Status: StatusMotion}}},
		{[]byte{3, 2, 2, 0, 5, 0}, []Weight{{MG: 0, Value: "0", Unit: "g", Stable: true, Status: StatusOK}}},
		{[]byte{3, 6, 2, 0, 0, 0}, []Weight{{Unit: "g", Status: StatusOverload}}},
		{[]byte{4, 4, 2, 0, 0, 0}, nil},
	}
	for _, c := range cases {
		if got := d.feed(c.r); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%v: %+v, want %+v", c.r, got, c.want)
		}
	}
}

func TestScaleProtocolErrors(t *testing.T) {
	if _, err := newScaleDecoder("weird", ""); err == nil {
		t.Fatal("unknown protocol accepted")
	}
	if _, err := newScaleDecoder(ProtoASCII, "stone"); err == nil {
		t.Fatal("unknown unit accepted")
	}
}

func TestScanLine(t *testing.T) {
	d, _ := newScanDecoder(ProtoLine)
	got := d.feed([]byte("8991234567890\r\n]E04006381333931\r]C1\x1d0109501101530003\r\n\r\n"))
	want := []Scan{{Code: "8991234567890"}, {Code: "4006381333931", Symbology: "ean13"},
		{Code: "]C1\x1d0109501101530003", Symbology: "gs1-128"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v want %+v", got, want)
	}
	if got := d.feed([]byte("ABC-123")); got != nil {
		t.Fatalf("no suffix yet: %+v", got)
	}
	if got := d.idle(); !reflect.DeepEqual(got, []Scan{{Code: "ABC-123"}}) {
		t.Fatalf("idle: %+v", got)
	}
}

func TestScanHIDKeyboard(t *testing.T) {
	d, _ := newScanDecoder(ProtoHIDKeyboard)
	press := func(mod, k byte) [][]byte { return [][]byte{{mod, 0, k, 0, 0, 0, 0, 0}, {0, 0, 0, 0, 0, 0, 0, 0}} }
	var reps [][]byte
	reps = append(reps, press(0x02, 0x04)...)                                                 // A
	reps = append(reps, press(0, 0x1e)...)                                                    // 1
	reps = append(reps, press(0, 0x2d)...)                                                    // -
	reps = append(reps, press(0, 0x27)...)                                                    // 0
	reps = append(reps, []byte{0, 0, 0x27, 0, 0, 0, 0, 0}, []byte{0, 0, 0x27, 0, 0, 0, 0, 0}) // held: one 0
	reps = append(reps, []byte{1, 0, 0, 0, 0, 0, 0, 0, 0})                                    // report ID 1, release
	reps = append(reps, press(0, 0x28)...)                                                    // Enter
	var got []Scan
	for _, r := range reps {
		got = append(got, d.feed(r)...)
	}
	if !reflect.DeepEqual(got, []Scan{{Code: "A1-00"}}) {
		t.Fatalf("got %+v", got)
	}
}

func TestScanHIDPOS(t *testing.T) {
	d, _ := newScanDecoder(ProtoHIDPOS)
	r1 := make([]byte, 64)
	r1[0], r1[1] = 2, 4
	copy(r1[2:], "8991")
	r1[63] = 1 // more follows
	r2 := make([]byte, 64)
	r2[0], r2[1] = 2, 9
	copy(r2[2:], "234567890")
	if got := d.feed(r1); got != nil {
		t.Fatalf("first part: %+v", got)
	}
	if got := d.feed(r2); !reflect.DeepEqual(got, []Scan{{Code: "8991234567890"}}) {
		t.Fatalf("got %+v", got)
	}
	if got := d.feed([]byte{1, 2, 3}); got != nil {
		t.Fatalf("other report: %+v", got)
	}
}
