package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func shipped(t *testing.T) *Config {
	t.Helper()
	c, err := Load("../../configs")
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestShippedConfigsLoad(t *testing.T) {
	c := shipped(t)
	files, err := c.AllFiles()
	if err != nil {
		t.Fatal(err)
	}
	if len(files) < 5 {
		t.Fatalf("expected shipped files, got %v", files)
	}
	for _, f := range files {
		if _, err := c.LoadFile(f); err != nil {
			t.Errorf("%s: %v", f, err)
		}
	}
	for _, p := range c.Products {
		if _, err := os.Stat(filepath.Join(c.Dir, p.File)); err != nil {
			t.Errorf("products.csv references missing %s", p.File)
		}
	}
}

func TestMatch(t *testing.T) {
	c := shipped(t)
	if p := c.Match(0x0001C83A, "VMD-17RPS01"); p == nil || p.File != "vasco/vmd-17rps01.csv" {
		t.Errorf("D275 match: %+v", p)
	}
	if p := c.Match(0x0001FFFF, "BRDG-99XX00"); p == nil || p.File != "airios/bridge-generic.csv" {
		t.Errorf("generic bridge match: %+v", p)
	}
	if p := c.Match(0x0001FFFF, "VMD-00XX00"); p != nil {
		t.Errorf("unexpected match %+v", p)
	}
}

func find(t *testing.T, f *File, name string) *Message {
	t.Helper()
	for _, m := range f.Messages {
		if m.Name == name {
			return m
		}
	}
	t.Fatalf("%s not found", name)
	return nil
}

func TestD275Values(t *testing.T) {
	c := shipped(t)
	f, err := c.LoadFile("vasco/vmd-17rps01.csv")
	if err != nil {
		t.Fatal(err)
	}
	if f.DefaultCircuit() != "vmd" {
		t.Errorf("circuit %q", f.DefaultCircuit())
	}
	cases := []struct {
		name string
		regs []uint16
		want string
	}{
		{"temp_outdoor", []uint16{57672, 16658}, "9.18"},
		{"fan_supply", []uint16{78}, "78"},
		{"chimney_mode", []uint16{1}, "on"},
		{"preheater_on_temp", []uint16{0xC040}, "-3.00"},
		{"bypass_temp", []uint16{0x4190}, "18.00"},
		{"rf_signal", []uint16{65490}, "-46"},
	}
	for _, cs := range cases {
		m := find(t, f, cs.name)
		v, err := m.Decode(cs.regs)
		if err != nil {
			t.Fatal(err)
		}
		if got := v.String(m); got != cs.want {
			t.Errorf("%s: got %q want %q", cs.name, got, cs.want)
		}
	}
	m := find(t, f, "preheater_on_temp")
	if r, err := m.Encode("-5"); err != nil || r[0] != 0xC0A0 {
		t.Errorf("encode -5: %v %v", r, err)
	}
	if _, err := m.Encode("0"); err == nil {
		t.Error("expected range error")
	}
	m = find(t, f, "low_exhaust")
	if r, err := m.Encode("30"); err != nil || r[0] != 30 {
		t.Errorf("encode 30: %v %v", r, err)
	}
	if _, err := m.Encode("101"); err == nil {
		t.Error("expected range error")
	}
}

func TestEnumAndInvalid(t *testing.T) {
	c := shipped(t)
	m := find(t, c.Common, "battery_status")
	v, _ := m.Decode([]uint16{0xFFFF})
	if v.Valid {
		t.Error("0xFFFF should be unavailable")
	}
	v, _ = m.Decode([]uint16{1})
	if v.String(m) != "low" {
		t.Errorf("got %q", v.String(m))
	}
	v, _ = m.Decode([]uint16{7})
	if v.String(m) != "7" {
		t.Errorf("unknown enum value: %q", v.String(m))
	}
}

func writeTree(t *testing.T, files map[string]string) string {
	dir := t.TempDir()
	for name, body := range files {
		p := filepath.Join(dir, name)
		os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestLoaderErrors(t *testing.T) {
	bad := map[string]string{
		"rw without min/max": ",x,40000,u16,rw\n",
		"duplicate":          ",x,40000,u16\n,x,40001,u16\n",
		"bad type":           ",x,40000,u17\n",
		"bad access":         ",x,40000,u16,rx\n",
		"bad address":        ",x,70000,u16\n",
		"bad name":           ",x y,40000,u16\n",
		"min>max":            ",x,40000,u16,rw,,,,5,1\n",
		"bad poll":           ",x,40000,u16,r,soon\n",
		"bad values":         ",x,40000,u16,r,,a=b\n",
	}
	for label, body := range bad {
		dir := writeTree(t, map[string]string{"p.csv": body})
		c, err := Load(dir)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := c.LoadFile("p.csv"); err == nil {
			t.Errorf("%s: expected error", label)
		}
	}
}

func TestIncludeMetaTypes(t *testing.T) {
	dir := writeTree(t, map[string]string{
		"_types.csv":  "deci,s16,,/10,°C,,\n",
		"v/main.csv":  "#@ circuit=heat status=x\n!include extra.csv\n,t,40000,deci\n",
		"v/extra.csv": "#@ circuit=ignored\n,comment_commas,40001,u16,r,5,,,,,,,a, b, c\n",
	})
	c, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	f, err := c.LoadFile("v/main.csv")
	if err != nil {
		t.Fatal(err)
	}
	if f.DefaultCircuit() != "heat" || len(f.Messages) != 2 {
		t.Fatalf("meta/include: %q %d", f.DefaultCircuit(), len(f.Messages))
	}
	cm := find(t, f, "comment_commas")
	if cm.Comment != "a,b,c" && !strings.Contains(cm.Comment, "b") {
		t.Errorf("comment %q", cm.Comment)
	}
	m := find(t, f, "t")
	v, _ := m.Decode([]uint16{0xFFF6}) // -10 -> -1.0
	if v.String(m) != "-1.0" || m.UOM != "°C" {
		t.Errorf("deci: %q %q", v.String(m), m.UOM)
	}
	if r, err := m.Encode("-1.5"); err != nil || int16(r[0]) != -15 {
		t.Errorf("encode -1.5: %v %v", r, err)
	}
}

func TestHassRules(t *testing.T) {
	c := shipped(t)
	f, _ := c.LoadFile("vasco/vmd-17rps01.csv")
	ev := func(name string) map[string]string {
		return Evaluate(c.Hass, HassInput{Msg: find(t, f, name), Circuit: "vmd"})
	}
	if h := ev("temp_outdoor"); h["component"] != "sensor" || h["device_class"] != "temperature" {
		t.Errorf("temp: %v", h)
	}
	if h := ev("chimney_mode"); h["component"] != "binary_sensor" {
		t.Errorf("chimney: %v", h)
	}
	if h := ev("bypass_temp"); h["component"] != "number" || h["entity_category"] != "config" || h["step"] != "1" {
		t.Errorf("bypass: %v", h)
	}
	if h := ev("r41001"); h["entity_category"] != "diagnostic" || h["enabled_by_default"] != "false" {
		t.Errorf("diag: %v", h)
	}
	if h := ev("rf_signal"); h["device_class"] != "signal_strength" {
		t.Errorf("rf_signal: %v", h)
	}
}
