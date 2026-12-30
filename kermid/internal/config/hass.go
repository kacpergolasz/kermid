package config

import (
	"bufio"
	"fmt"
	"os"
	"path"
	"strings"
)

// HassRule is one line of hass.cfg:
//
//	<condition> [<condition> ...] => <key>=<value> [<key>=<value> ...]
//
// Conditions are key=value pairs that must all hold (value "*" = non-empty,
// "-" = empty, otherwise a case-insensitive glob). Keys:
//
//	type      type name as written in the CSV (named or built-in)
//	base      built-in base type (u16, f32le, ...)
//	uom       unit of measurement
//	access    r, rw, w
//	flag      a flag token in the row's hass column (binary, diag, ...)
//	values    enum present (*) or not (-)
//	name, circuit, product   globs
//
// An empty condition list ("=> ...") matches everything. All matching rules
// apply in file order; later assignments override earlier ones. The special
// key "component" selects the HA platform (sensor, binary_sensor, switch,
// number, select, text, button). A value of "-" removes a key. Values may be quoted.
type HassRule struct {
	Conds  [][2]string
	Assign [][2]string
	Src    string
}

// HassInput describes the message a rule is evaluated against.
type HassInput struct {
	Msg     *Message
	Circuit string
	Product string
}

func tokenize(s string) ([]string, error) {
	var out []string
	var cur strings.Builder
	inQ := false
	has := false
	for _, r := range s {
		switch {
		case r == '"':
			inQ = !inQ
			has = true
		case (r == ' ' || r == '\t') && !inQ:
			if has {
				out = append(out, cur.String())
				cur.Reset()
				has = false
			}
		default:
			cur.WriteRune(r)
			has = true
		}
	}
	if inQ {
		return nil, fmt.Errorf("unterminated quote")
	}
	if has {
		out = append(out, cur.String())
	}
	return out, nil
}

// LoadHass reads hass.cfg; a missing file yields no rules.
func LoadHass(file string) ([]HassRule, error) {
	fh, err := os.Open(file)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer fh.Close()
	var rules []HassRule
	sc := bufio.NewScanner(fh)
	n := 0
	for sc.Scan() {
		n++
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		where := fmt.Sprintf("hass.cfg:%d", n)
		lhs, rhs, ok := strings.Cut(line, "=>")
		if !ok {
			return nil, fmt.Errorf("%s: missing =>", where)
		}
		r := HassRule{Src: where}
		for i, side := range []string{lhs, rhs} {
			toks, err := tokenize(side)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", where, err)
			}
			for _, t := range toks {
				k, v, ok := strings.Cut(t, "=")
				if !ok || k == "" {
					return nil, fmt.Errorf("%s: expected key=value, got %q", where, t)
				}
				if i == 0 {
					r.Conds = append(r.Conds, [2]string{k, v})
				} else {
					r.Assign = append(r.Assign, [2]string{k, v})
				}
			}
		}
		for _, c := range r.Conds {
			switch c[0] {
			case "type", "base", "uom", "access", "flag", "values", "name", "circuit", "product":
			default:
				return nil, fmt.Errorf("%s: unknown condition %q", where, c[0])
			}
		}
		if len(r.Assign) == 0 {
			return nil, fmt.Errorf("%s: no assignments", where)
		}
		rules = append(rules, r)
	}
	return rules, sc.Err()
}

func condMatch(want, have string) bool {
	switch want {
	case "*":
		return have != ""
	case "-":
		return have == ""
	}
	ok, _ := path.Match(strings.ToLower(want), strings.ToLower(have))
	return ok
}

func (r HassRule) matches(in HassInput) bool {
	m := in.Msg
	flags, _ := m.HassFlags()
	for _, c := range r.Conds {
		var have string
		switch c[0] {
		case "type":
			have = m.TypeName
		case "base":
			have = m.Type.Spec
		case "uom":
			have = m.UOM
		case "access":
			have = m.Access
		case "values":
			if m.Values.IsEnum() {
				have = "yes"
			}
		case "name":
			have = m.Name
		case "circuit":
			have = in.Circuit
		case "product":
			have = in.Product
		case "flag":
			if !flags[c[1]] {
				return false
			}
			continue
		}
		if !condMatch(c[1], have) {
			return false
		}
	}
	return true
}

// Evaluate applies all rules plus the row's own hass column (which wins) and
// returns the resulting discovery fields. "component" is always set.
func Evaluate(rules []HassRule, in HassInput) map[string]string {
	out := map[string]string{"component": "sensor"}
	for _, r := range rules {
		if !r.matches(in) {
			continue
		}
		for _, a := range r.Assign {
			if a[1] == "-" {
				delete(out, a[0])
			} else {
				out[a[0]] = a[1]
			}
		}
	}
	flags, kv := in.Msg.HassFlags()
	for _, comp := range []string{"sensor", "binary_sensor", "switch", "number", "select", "text", "button"} {
		if flags[comp] {
			out["component"] = comp
		}
	}
	if flags["binary"] {
		if in.Msg.Writable() {
			out["component"] = "switch"
		} else {
			out["component"] = "binary_sensor"
		}
	}
	if flags["skip"] {
		out["component"] = "skip"
	}
	for k, v := range kv {
		if v == "-" {
			delete(out, k)
		} else {
			out[k] = v
		}
	}
	return out
}
