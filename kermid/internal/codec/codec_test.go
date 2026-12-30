package codec

import (
	"math"
	"testing"
)

func mustParse(t *testing.T, s string) Type {
	t.Helper()
	ty, err := Parse(s)
	if err != nil {
		t.Fatal(err)
	}
	return ty
}

// Vectors captured from a live BRDG-02EM23 + VMD-17RPS01 (Vasco D275), 2026-12-01.
func TestDecodeLiveVectors(t *testing.T) {
	cases := []struct {
		typ  string
		regs []uint16
		want any
	}{
		{"f32le", []uint16{57672, 16658}, 9.18},             // 41013 outdoor
		{"f32le", []uint16{55050, 16793}, 19.23},            // 41011 extract
		{"bf16", []uint16{0xC040}, -3.0},                    // 42011 pre-heater threshold
		{"bf16", []uint16{0x4190}, 18.0},                    // 42009 bypass temperature
		{"bf16", []uint16{16688}, 11.0},                     // 42013 min supply temperature
		{"u32le", []uint16{51258, 1}, float64(0x0001C83A)},  // 40002 product id
		{"u32le", []uint16{4660, 120}, float64(0x00781234)}, // 40000 RF address
		{"s16", []uint16{65490}, -46.0},
		{"str10", []uint16{22093, 17453, 12599, 21072, 21296, 12544, 0, 0, 0, 0}, "VMD-17RPS01"},
		{"str6", []uint16{16978, 17479, 11568, 12869, 19762, 13056}, "BRDG-02EM23"},
		{"u8h", []uint16{0x1234}, float64(0x12)},
		{"u8l", []uint16{0x1234}, float64(0x34)},
		{"bits:4:4", []uint16{0x00F0}, 15.0},
		{"u32be", []uint16{1, 2}, float64(65538)},
		{"s32le", []uint16{0xFFFF, 0xFFFF}, -1.0},
	}
	for _, c := range cases {
		ty := mustParse(t, c.typ)
		got, err := ty.Decode(c.regs)
		if err != nil {
			t.Fatalf("%s: %v", c.typ, err)
		}
		switch w := c.want.(type) {
		case float64:
			if math.Abs(got.(float64)-w) > 0.005 {
				t.Errorf("%s %v: got %v want %v", c.typ, c.regs, got, w)
			}
		case string:
			if got != w {
				t.Errorf("%s: got %q want %q", c.typ, got, w)
			}
		}
	}
}

func TestRoundTrip(t *testing.T) {
	cases := []struct {
		typ string
		v   any
	}{
		{"u16", 30.0}, {"s16", -5.0}, {"u32le", 123456.0}, {"s32be", -7.0},
		{"f32le", 21.5}, {"f32be", -0.25}, {"bf16", -5.0}, {"bf16", 18.0}, {"bf16", 11.0},
		{"str4", "AB-1"}, {"u8h", 7.0}, {"u8l", 200.0},
	}
	for _, c := range cases {
		ty := mustParse(t, c.typ)
		regs, err := ty.Encode(c.v)
		if err != nil {
			t.Fatalf("%s encode %v: %v", c.typ, c.v, err)
		}
		got, err := ty.Decode(regs)
		if err != nil || got != c.v {
			t.Errorf("%s: %v -> %v -> %v (%v)", c.typ, c.v, regs, got, err)
		}
	}
	// the exact register images the D275 uses
	r, _ := mustParse(t, "bf16").Encode(-3.0)
	if r[0] != 0xC040 {
		t.Errorf("bf16(-3) = %#x", r[0])
	}
}

func TestEncodeErrors(t *testing.T) {
	bad := []struct {
		typ string
		v   any
	}{
		{"u16", -1.0}, {"u16", 70000.0}, {"u16", 1.5}, {"s16", 40000.0},
		{"bf16", 18.3}, {"str2", "toolong"}, {"u16", "x"}, {"bits:0:2", 4.0},
	}
	for _, c := range bad {
		if _, err := mustParse(t, c.typ).Encode(c.v); err == nil {
			t.Errorf("%s %v: expected error", c.typ, c.v)
		}
	}
}

func TestParseErrors(t *testing.T) {
	for _, s := range []string{"x", "str0", "str", "bits:16", "bits:10:8", "f64"} {
		if _, err := Parse(s); err == nil {
			t.Errorf("%q: expected error", s)
		}
	}
}

func TestMergeBits(t *testing.T) {
	ty := mustParse(t, "bits:4:2")
	enc, _ := ty.Encode(2.0)
	if got := ty.MergeBits(0xFFFF, enc[0]); got != 0xFFEF {
		t.Errorf("merge = %#x", got)
	}
}
