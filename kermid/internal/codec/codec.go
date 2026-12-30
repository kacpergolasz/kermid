// Package codec converts between Modbus holding registers and typed values.
//
// Built-in types (word = one 16-bit register):
//
//	u16 s16            one register, unsigned/signed
//	u8h u8l            high/low byte of one register
//	u32le s32le        two registers, low word first  (Airios convention)
//	u32be s32be        two registers, high word first
//	f32le f32be        IEEE754 float32 across two registers (le = low word first)
//	bf16               upper 16 bits of a float32 in one register (Airios 420xx setpoints)
//	strN               N registers of ASCII, 2 chars per register, big-endian, NUL padded
//	bits:O[:L]         L bits (default 1) starting at bit O of one register
package codec

import (
	"encoding/binary"
	"fmt"
	"math"
	"strconv"
	"strings"
)

// Kind identifies a base data type.
type Kind int

const (
	U16 Kind = iota
	S16
	U8H
	U8L
	U32LE
	S32LE
	U32BE
	S32BE
	F32LE
	F32BE
	BF16
	STR
	BITS
)

// Type is a parsed base type.
type Type struct {
	Kind   Kind
	Regs   int // number of registers
	BitOff int // for BITS
	BitLen int // for BITS
	Spec   string
}

// IsFloat reports whether the type carries fractional values.
func (t Type) IsFloat() bool { return t.Kind == F32LE || t.Kind == F32BE || t.Kind == BF16 }

// IsString reports whether the type decodes to a string.
func (t Type) IsString() bool { return t.Kind == STR }

// Parse parses a built-in type spec such as "f32le", "str10" or "bits:3:2".
func Parse(spec string) (Type, error) {
	s := strings.ToLower(strings.TrimSpace(spec))
	simple := map[string]Type{
		"u16": {Kind: U16, Regs: 1}, "s16": {Kind: S16, Regs: 1},
		"u8h": {Kind: U8H, Regs: 1}, "u8l": {Kind: U8L, Regs: 1},
		"u32le": {Kind: U32LE, Regs: 2}, "s32le": {Kind: S32LE, Regs: 2},
		"u32be": {Kind: U32BE, Regs: 2}, "s32be": {Kind: S32BE, Regs: 2},
		"f32le": {Kind: F32LE, Regs: 2}, "f32be": {Kind: F32BE, Regs: 2},
		"bf16": {Kind: BF16, Regs: 1},
	}
	if t, ok := simple[s]; ok {
		t.Spec = s
		return t, nil
	}
	if strings.HasPrefix(s, "str") {
		n, err := strconv.Atoi(s[3:])
		if err != nil || n < 1 || n > 120 {
			return Type{}, fmt.Errorf("bad string length in %q", spec)
		}
		return Type{Kind: STR, Regs: n, Spec: s}, nil
	}
	if strings.HasPrefix(s, "bits:") {
		parts := strings.Split(s[5:], ":")
		off, err := strconv.Atoi(parts[0])
		if err != nil || off < 0 || off > 15 {
			return Type{}, fmt.Errorf("bad bit offset in %q", spec)
		}
		ln := 1
		if len(parts) > 1 {
			ln, err = strconv.Atoi(parts[1])
			if err != nil || ln < 1 || off+ln > 16 {
				return Type{}, fmt.Errorf("bad bit length in %q", spec)
			}
		}
		return Type{Kind: BITS, Regs: 1, BitOff: off, BitLen: ln, Spec: s}, nil
	}
	return Type{}, fmt.Errorf("unknown type %q", spec)
}

// Decode converts registers to a raw value: float64 for numbers, string for strings.
// A float NaN is returned as NaN; callers treat it as "unavailable".
func (t Type) Decode(regs []uint16) (any, error) {
	if len(regs) < t.Regs {
		return nil, fmt.Errorf("%s needs %d registers, got %d", t.Spec, t.Regs, len(regs))
	}
	r := regs[:t.Regs]
	switch t.Kind {
	case U16:
		return float64(r[0]), nil
	case S16:
		return float64(int16(r[0])), nil
	case U8H:
		return float64(r[0] >> 8), nil
	case U8L:
		return float64(r[0] & 0xFF), nil
	case U32LE:
		return float64(uint32(r[1])<<16 | uint32(r[0])), nil
	case S32LE:
		return float64(int32(uint32(r[1])<<16 | uint32(r[0]))), nil
	case U32BE:
		return float64(uint32(r[0])<<16 | uint32(r[1])), nil
	case S32BE:
		return float64(int32(uint32(r[0])<<16 | uint32(r[1]))), nil
	case F32LE:
		return float64(math.Float32frombits(uint32(r[1])<<16 | uint32(r[0]))), nil
	case F32BE:
		return float64(math.Float32frombits(uint32(r[0])<<16 | uint32(r[1]))), nil
	case BF16:
		return float64(math.Float32frombits(uint32(r[0]) << 16)), nil
	case BITS:
		return float64((r[0] >> t.BitOff) & (1<<t.BitLen - 1)), nil
	case STR:
		b := make([]byte, 0, 2*len(r))
		for _, w := range r {
			b = binary.BigEndian.AppendUint16(b, w)
		}
		if i := strings.IndexByte(string(b), 0); i >= 0 {
			b = b[:i]
		}
		return strings.TrimRight(string(b), " "), nil
	}
	return nil, fmt.Errorf("unhandled kind")
}

// Encode converts a raw value (float64 or string) to registers.
// For BITS the result is the value shifted into place; merging with the
// current register content is the caller's job (see MergeBits).
func (t Type) Encode(v any) ([]uint16, error) {
	if t.Kind == STR {
		s, ok := v.(string)
		if !ok {
			return nil, fmt.Errorf("string expected")
		}
		if len(s) > 2*t.Regs {
			return nil, fmt.Errorf("string longer than %d chars", 2*t.Regs)
		}
		b := make([]byte, 2*t.Regs)
		copy(b, s)
		out := make([]uint16, t.Regs)
		for i := range out {
			out[i] = binary.BigEndian.Uint16(b[2*i:])
		}
		return out, nil
	}
	f, ok := v.(float64)
	if !ok {
		return nil, fmt.Errorf("number expected")
	}
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return nil, fmt.Errorf("not a finite number")
	}
	rng := func(lo, hi float64) error {
		if f < lo || f > hi || (f != math.Trunc(f)) {
			return fmt.Errorf("value %v out of range for %s", f, t.Spec)
		}
		return nil
	}
	switch t.Kind {
	case U16:
		if err := rng(0, 65535); err != nil {
			return nil, err
		}
		return []uint16{uint16(f)}, nil
	case S16:
		if err := rng(-32768, 32767); err != nil {
			return nil, err
		}
		return []uint16{uint16(int16(f))}, nil
	case U8H, U8L:
		if err := rng(0, 255); err != nil {
			return nil, err
		}
		if t.Kind == U8H {
			return []uint16{uint16(f) << 8}, nil
		}
		return []uint16{uint16(f)}, nil
	case U32LE, U32BE, S32LE, S32BE:
		var u uint32
		if t.Kind == U32LE || t.Kind == U32BE {
			if err := rng(0, math.MaxUint32); err != nil {
				return nil, err
			}
			u = uint32(f)
		} else {
			if err := rng(math.MinInt32, math.MaxInt32); err != nil {
				return nil, err
			}
			u = uint32(int32(f))
		}
		if t.Kind == U32LE || t.Kind == S32LE {
			return []uint16{uint16(u), uint16(u >> 16)}, nil
		}
		return []uint16{uint16(u >> 16), uint16(u)}, nil
	case F32LE, F32BE:
		u := math.Float32bits(float32(f))
		if t.Kind == F32LE {
			return []uint16{uint16(u), uint16(u >> 16)}, nil
		}
		return []uint16{uint16(u >> 16), uint16(u)}, nil
	case BF16:
		u := math.Float32bits(float32(f))
		// round to nearest even on the dropped half
		r := u + 0x7FFF + ((u >> 16) & 1)
		out := uint16(r >> 16)
		// reject values bf16 cannot represent closely (e.g. 18.3 -> 18.25)
		back := float64(math.Float32frombits(uint32(out) << 16))
		if math.Abs(back-f) > 1e-6*math.Max(1, math.Abs(f)) {
			return nil, fmt.Errorf("value %v not representable as bf16 (nearest %v)", f, back)
		}
		return []uint16{out}, nil
	case BITS:
		if err := rng(0, float64(int(1)<<t.BitLen-1)); err != nil {
			return nil, err
		}
		return []uint16{uint16(f) << t.BitOff}, nil
	}
	return nil, fmt.Errorf("unhandled kind")
}

// MergeBits merges an encoded BITS value into the current register value.
func (t Type) MergeBits(current, encoded uint16) uint16 {
	mask := uint16((1<<t.BitLen - 1) << t.BitOff)
	return current&^mask | encoded&mask
}
