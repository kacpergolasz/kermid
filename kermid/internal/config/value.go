package config

import (
	"fmt"
	"math"
	"strconv"
	"strings"
)

// Value is a decoded message value.
type Value struct {
	Valid bool // false: sensor reports "not available" (NaN, invalid marker)
	IsStr bool // Str holds the value (strings and enum names)
	Str   string
	Num   float64 // scaled numeric value (also set for enums: the raw number)
	Raw   []uint16
}

// String renders the value as published on MQTT / the command port.
func (v Value) String(m *Message) string {
	if !v.Valid {
		return ""
	}
	if v.IsStr {
		return v.Str
	}
	return strconv.FormatFloat(v.Num, 'f', m.Decimals(), 64)
}

// Equal compares two values for change detection.
func (v Value) Equal(o Value) bool {
	return v.Valid == o.Valid && v.IsStr == o.IsStr && v.Str == o.Str && v.Num == o.Num
}

// Decode converts registers to a Value.
func (m *Message) Decode(regs []uint16) (Value, error) {
	raw, err := m.Type.Decode(regs)
	if err != nil {
		return Value{}, err
	}
	v := Value{Valid: true, Raw: append([]uint16(nil), regs[:m.Type.Regs]...)}
	switch r := raw.(type) {
	case string:
		v.IsStr, v.Str = true, r
		return v, nil
	case float64:
		if math.IsNaN(r) || math.IsInf(r, 0) {
			v.Valid = false
			return v, nil
		}
		if m.Values != nil && r == math.Trunc(r) {
			iv := int64(r)
			if m.Values.Invalid[iv] {
				v.Valid = false
				return v, nil
			}
			if m.Values.IsEnum() {
				v.Num = r
				v.IsStr = true
				if name, ok := m.Values.ByVal[iv]; ok {
					v.Str = name
				} else {
					v.Str = strconv.FormatInt(iv, 10)
				}
				return v, nil
			}
		}
		f := m.Factor
		if f == 0 {
			f = 1
		}
		p := math.Pow(10, float64(m.Decimals()))
		v.Num = math.Round(r*f*p) / p
		return v, nil
	}
	return Value{}, fmt.Errorf("unexpected decoded type %T", raw)
}

// Encode validates a user-supplied value (as text) and converts it to registers.
func (m *Message) Encode(input string) ([]uint16, error) {
	input = strings.TrimSpace(input)
	if m.Type.IsString() {
		return m.Type.Encode(input)
	}
	if m.Values.IsEnum() {
		n, ok := m.Values.ByName[input]
		if !ok {
			k, err := strconv.ParseInt(input, 0, 64)
			if err != nil {
				return nil, fmt.Errorf("%q is not one of %s", input, strings.Join(m.Values.Names(), ", "))
			}
			if _, known := m.Values.ByVal[k]; !known {
				return nil, fmt.Errorf("%d is not one of the defined values", k)
			}
			n = k
		}
		return m.Type.Encode(float64(n))
	}
	f, err := strconv.ParseFloat(input, 64)
	if err != nil {
		return nil, fmt.Errorf("%q is not a number", input)
	}
	if m.Min != nil && f < *m.Min {
		return nil, fmt.Errorf("%v below minimum %v", f, *m.Min)
	}
	if m.Max != nil && f > *m.Max {
		return nil, fmt.Errorf("%v above maximum %v", f, *m.Max)
	}
	raw := f
	if m.Factor != 0 && m.Factor != 1 {
		raw = f / m.Factor
	}
	if !m.Type.IsFloat() {
		r := math.Round(raw)
		if math.Abs(r-raw) > 1e-6 {
			return nil, fmt.Errorf("%v is not a multiple of the factor %v", f, m.Factor)
		}
		raw = r
	}
	return m.Type.Encode(raw)
}
