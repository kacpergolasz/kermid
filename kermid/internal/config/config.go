// Package config loads kermid's CSV device definitions (ebusd-style).
//
// Layout of a configuration directory:
//
//	_types.csv     named field types:   name,type,values,factor,uom,hass,comment
//	_common.csv    rows applied to every node (Airios common block)
//	products.csv   product_id,name,file,circuit,comment
//	hass.cfg       Home Assistant discovery rules
//	<vendor>/<product>.csv  register rows
//
// Register row columns:
//
//	circuit,name,address,type,access,poll,values,factor,min,max,uom,hass,comment
//
// Lines starting with '#' are comments, '#@ key=value' sets file metadata
// (circuit, status, source, ...), '!include <file>' includes another file
// relative to the including one.
package config

import (
	"bufio"
	"encoding/csv"
	"fmt"
	"math"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/kacpergolasz/kermid/kermid/internal/codec"
)

// Poll special values.
const (
	PollOnce    time.Duration = 0
	PollNever   time.Duration = -1
	PollDefault time.Duration = -2
)

// Enum maps raw integer values to names. Entries named "-" mark invalid raw
// values (published as unavailable) without turning the field into an enum.
type Enum struct {
	ByVal   map[int64]string
	ByName  map[string]int64
	Invalid map[int64]bool
	Order   []int64
}

// IsEnum reports whether the field decodes to names.
func (e *Enum) IsEnum() bool { return e != nil && len(e.ByVal) > 0 }

// Names returns the enum names in definition order.
func (e *Enum) Names() []string {
	var out []string
	for _, v := range e.Order {
		out = append(out, e.ByVal[v])
	}
	return out
}

// FieldType is a named type from _types.csv.
type FieldType struct {
	Name   string
	Base   codec.Type
	Values *Enum
	Factor float64
	UOM    string
	Hass   string
}

// Message is one register definition.
type Message struct {
	Circuit  string // empty: file default
	Name     string
	Address  uint16
	TypeName string
	Type     codec.Type
	Access   string // r, rw, w
	Poll     time.Duration
	Values   *Enum
	Factor   float64 // 0 means 1
	Min, Max *float64
	UOM      string
	Hass     string
	Comment  string
	Src      string // file:line
}

// Readable/Writable helpers.
func (m *Message) Readable() bool { return strings.Contains(m.Access, "r") }
func (m *Message) Writable() bool { return strings.Contains(m.Access, "w") }

// HassFlags returns the flag tokens and raw key=value pairs of the hass column.
func (m *Message) HassFlags() (map[string]bool, map[string]string) {
	flags := map[string]bool{}
	kv := map[string]string{}
	for _, tok := range strings.Split(m.Hass, ";") {
		tok = strings.TrimSpace(tok)
		if tok == "" {
			continue
		}
		if k, v, ok := strings.Cut(tok, "="); ok {
			kv[strings.TrimSpace(k)] = strings.TrimSpace(v)
		} else {
			flags[tok] = true
		}
	}
	return flags, kv
}

// File is a parsed register file.
type File struct {
	Path     string
	Meta     map[string]string
	Messages []*Message
}

// DefaultCircuit returns the file's circuit metadata, or the file base name.
func (f *File) DefaultCircuit() string {
	if c := f.Meta["circuit"]; c != "" {
		return c
	}
	b := path.Base(f.Path)
	return strings.TrimSuffix(b, path.Ext(b))
}

// ProductMatch is one line of products.csv.
type ProductMatch struct {
	ID      uint32
	HasID   bool
	Name    string // glob, case-insensitive
	File    string
	Circuit string
	Comment string
}

// Config is a loaded configuration directory.
type Config struct {
	Dir      string
	Types    map[string]*FieldType
	Common   *File
	Products []ProductMatch
	Hass     []HassRule
}

var nameRe = regexp.MustCompile(`^[A-Za-z0-9_.-]+$`)

// Load reads _types.csv, _common.csv, products.csv and hass.cfg from dir.
// Missing optional files are fine; product files are loaded on demand.
func Load(dir string) (*Config, error) {
	c := &Config{Dir: dir, Types: map[string]*FieldType{}}
	if st, err := os.Stat(dir); err != nil || !st.IsDir() {
		return nil, fmt.Errorf("config path %s is not a directory", dir)
	}
	if err := c.loadTypes(filepath.Join(dir, "_types.csv")); err != nil {
		return nil, err
	}
	if _, err := os.Stat(filepath.Join(dir, "_common.csv")); err == nil {
		f, err := c.LoadFile("_common.csv")
		if err != nil {
			return nil, err
		}
		c.Common = f
	}
	if err := c.loadProducts(filepath.Join(dir, "products.csv")); err != nil {
		return nil, err
	}
	rules, err := LoadHass(filepath.Join(dir, "hass.cfg"))
	if err != nil {
		return nil, err
	}
	c.Hass = rules
	return c, nil
}

// lines yields CSV records with their line numbers, handling comments, meta and includes.
type rawLine struct {
	file   string
	line   int
	fields []string
}

func (c *Config) readLines(rel string, meta map[string]string, depth int) ([]rawLine, error) {
	if depth > 8 {
		return nil, fmt.Errorf("%s: include depth exceeded", rel)
	}
	full := filepath.Join(c.Dir, filepath.FromSlash(rel))
	fh, err := os.Open(full)
	if err != nil {
		return nil, err
	}
	defer fh.Close()
	var out []rawLine
	sc := bufio.NewScanner(fh)
	n := 0
	for sc.Scan() {
		n++
		line := strings.TrimSpace(sc.Text())
		if n == 1 {
			line = strings.TrimPrefix(line, "\uFEFF")
		}
		switch {
		case line == "":
			continue
		case strings.HasPrefix(line, "#@"):
			if meta != nil {
				for _, kv := range strings.Fields(line[2:]) {
					if k, v, ok := strings.Cut(kv, "="); ok {
						meta[k] = v
					}
				}
			}
			continue
		case strings.HasPrefix(line, "#"):
			continue
		case strings.HasPrefix(line, "!include"):
			inc := strings.TrimSpace(strings.TrimPrefix(line, "!include"))
			incRel := path.Join(path.Dir(rel), inc)
			sub, err := c.readLines(incRel, nil, depth+1)
			if err != nil {
				return nil, fmt.Errorf("%s:%d: %w", rel, n, err)
			}
			out = append(out, sub...)
			continue
		}
		r := csv.NewReader(strings.NewReader(line))
		r.FieldsPerRecord = -1
		r.LazyQuotes = true
		rec, err := r.Read()
		if err != nil {
			return nil, fmt.Errorf("%s:%d: %w", rel, n, err)
		}
		for i := range rec {
			rec[i] = strings.TrimSpace(rec[i])
		}
		out = append(out, rawLine{file: rel, line: n, fields: rec})
	}
	return out, sc.Err()
}

func col(rec []string, i int) string {
	if i < len(rec) {
		return rec[i]
	}
	return ""
}

func (c *Config) loadTypes(full string) error {
	if _, err := os.Stat(full); err != nil {
		return nil
	}
	lines, err := c.readLines(filepath.Base(full), nil, 0)
	if err != nil {
		return err
	}
	for _, l := range lines {
		where := fmt.Sprintf("%s:%d", l.file, l.line)
		name := col(l.fields, 0)
		if !nameRe.MatchString(name) {
			return fmt.Errorf("%s: bad type name %q", where, name)
		}
		if _, err := codec.Parse(name); err == nil {
			return fmt.Errorf("%s: type name %q shadows a built-in type", where, name)
		}
		base, err := c.resolveBase(col(l.fields, 1))
		if err != nil {
			return fmt.Errorf("%s: %w", where, err)
		}
		ft := &FieldType{Name: name, Base: base.Base, Values: base.Values, Factor: base.Factor, UOM: base.UOM, Hass: base.Hass}
		if v := col(l.fields, 2); v != "" {
			if ft.Values, err = ParseValues(v); err != nil {
				return fmt.Errorf("%s: %w", where, err)
			}
		}
		if v := col(l.fields, 3); v != "" {
			if ft.Factor, err = ParseFactor(v); err != nil {
				return fmt.Errorf("%s: %w", where, err)
			}
		}
		if v := col(l.fields, 4); v != "" {
			ft.UOM = v
		}
		if v := col(l.fields, 5); v != "" {
			ft.Hass = v
		}
		c.Types[strings.ToLower(name)] = ft
	}
	return nil
}

// resolveBase returns a FieldType for a built-in or named type.
func (c *Config) resolveBase(spec string) (*FieldType, error) {
	if ft, ok := c.Types[strings.ToLower(spec)]; ok {
		return ft, nil
	}
	b, err := codec.Parse(spec)
	if err != nil {
		return nil, err
	}
	return &FieldType{Name: b.Spec, Base: b}, nil
}

func (c *Config) loadProducts(full string) error {
	if _, err := os.Stat(full); err != nil {
		return nil
	}
	lines, err := c.readLines(filepath.Base(full), nil, 0)
	if err != nil {
		return err
	}
	for _, l := range lines {
		where := fmt.Sprintf("%s:%d", l.file, l.line)
		p := ProductMatch{Name: col(l.fields, 1), File: col(l.fields, 2), Circuit: col(l.fields, 3), Comment: col(l.fields, 4)}
		if id := col(l.fields, 0); id != "" {
			v, err := strconv.ParseUint(id, 0, 32)
			if err != nil {
				return fmt.Errorf("%s: bad product id %q", where, id)
			}
			p.ID, p.HasID = uint32(v), true
		}
		if !p.HasID && p.Name == "" {
			return fmt.Errorf("%s: product id or name required", where)
		}
		if p.File == "" {
			return fmt.Errorf("%s: file required", where)
		}
		c.Products = append(c.Products, p)
	}
	return nil
}

// Match finds the products.csv entry for a node. ID matches win over name matches.
func (c *Config) Match(id uint32, name string) *ProductMatch {
	for i := range c.Products {
		p := &c.Products[i]
		if p.HasID && p.ID == id && (p.Name == "" || globMatch(p.Name, name)) {
			return p
		}
	}
	for i := range c.Products {
		p := &c.Products[i]
		if !p.HasID && globMatch(p.Name, name) {
			return p
		}
	}
	return nil
}

func globMatch(pattern, s string) bool {
	ok, _ := path.Match(strings.ToLower(pattern), strings.ToLower(s))
	return ok
}

// LoadFile parses a register file relative to the config dir.
func (c *Config) LoadFile(rel string) (*File, error) {
	f := &File{Path: filepath.ToSlash(rel), Meta: map[string]string{}}
	lines, err := c.readLines(f.Path, f.Meta, 0)
	if err != nil {
		return nil, err
	}
	seen := map[string]string{}
	for _, l := range lines {
		m, err := c.parseMessage(l)
		if err != nil {
			return nil, err
		}
		key := m.Circuit + "/" + m.Name
		if prev, dup := seen[key]; dup {
			return nil, fmt.Errorf("%s: duplicate name %q (first at %s)", m.Src, m.Name, prev)
		}
		seen[key] = m.Src
		f.Messages = append(f.Messages, m)
	}
	return f, nil
}

func (c *Config) parseMessage(l rawLine) (*Message, error) {
	where := fmt.Sprintf("%s:%d", l.file, l.line)
	rec := l.fields
	if len(rec) < 4 {
		return nil, fmt.Errorf("%s: need at least circuit,name,address,type", where)
	}
	if len(rec) > 13 { // unquoted commas in the trailing comment
		rec = append(rec[:12:12], strings.Join(rec[12:], ","))
	}
	m := &Message{Circuit: col(rec, 0), Name: col(rec, 1), Src: where, Comment: col(rec, 12)}
	if m.Circuit != "" && !nameRe.MatchString(m.Circuit) {
		return nil, fmt.Errorf("%s: bad circuit %q", where, m.Circuit)
	}
	if !nameRe.MatchString(m.Name) {
		return nil, fmt.Errorf("%s: bad name %q", where, m.Name)
	}
	addr, err := strconv.ParseUint(col(rec, 2), 0, 16)
	if err != nil {
		return nil, fmt.Errorf("%s: bad address %q", where, col(rec, 2))
	}
	m.Address = uint16(addr)
	ft, err := c.resolveBase(col(rec, 3))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", where, err)
	}
	m.TypeName, m.Type = ft.Name, ft.Base
	m.Values, m.Factor, m.UOM, m.Hass = ft.Values, ft.Factor, ft.UOM, ft.Hass
	if int(m.Address)+m.Type.Regs > 65536 {
		return nil, fmt.Errorf("%s: address range overflows", where)
	}
	m.Access = strings.ToLower(col(rec, 4))
	if m.Access == "" {
		m.Access = "r"
	}
	if m.Access != "r" && m.Access != "rw" && m.Access != "w" {
		return nil, fmt.Errorf("%s: access must be r, rw or w", where)
	}
	if m.Poll, err = ParsePoll(col(rec, 5)); err != nil {
		return nil, fmt.Errorf("%s: %w", where, err)
	}
	if v := col(rec, 6); v != "" {
		if m.Values, err = ParseValues(v); err != nil {
			return nil, fmt.Errorf("%s: %w", where, err)
		}
	}
	if v := col(rec, 7); v != "" {
		if m.Factor, err = ParseFactor(v); err != nil {
			return nil, fmt.Errorf("%s: %w", where, err)
		}
	}
	for i, dst := range []**float64{&m.Min, &m.Max} {
		if v := col(rec, 8+i); v != "" {
			f, err := strconv.ParseFloat(v, 64)
			if err != nil {
				return nil, fmt.Errorf("%s: bad min/max %q", where, v)
			}
			*dst = &f
		}
	}
	if v := col(rec, 10); v != "" {
		m.UOM = v
	}
	if v := col(rec, 11); v != "" {
		m.Hass = v
	}
	if m.Writable() && !m.Type.IsString() && !m.Values.IsEnum() && (m.Min == nil || m.Max == nil) {
		return nil, fmt.Errorf("%s: writable numeric row %q needs min and max", where, m.Name)
	}
	if m.Min != nil && m.Max != nil && *m.Min > *m.Max {
		return nil, fmt.Errorf("%s: min > max", where)
	}
	if !m.Readable() && m.Poll != PollNever && m.Poll != PollDefault {
		return nil, fmt.Errorf("%s: write-only row cannot be polled", where)
	}
	if !m.Readable() {
		m.Poll = PollNever
	}
	return m, nil
}

// ParsePoll parses the poll column: "" default, "-" never, "0" once, "30" seconds, "5m" duration.
func ParsePoll(s string) (time.Duration, error) {
	switch s {
	case "":
		return PollDefault, nil
	case "-":
		return PollNever, nil
	}
	if n, err := strconv.Atoi(s); err == nil && n >= 0 {
		return time.Duration(n) * time.Second, nil
	}
	d, err := time.ParseDuration(s)
	if err != nil || d < 0 {
		return 0, fmt.Errorf("bad poll %q", s)
	}
	return d, nil
}

// ParseValues parses "0=off;1=on;0xEF=-".
func ParseValues(s string) (*Enum, error) {
	e := &Enum{ByVal: map[int64]string{}, ByName: map[string]int64{}, Invalid: map[int64]bool{}}
	for _, part := range strings.Split(s, ";") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		k, v, ok := strings.Cut(part, "=")
		if !ok {
			return nil, fmt.Errorf("bad values entry %q", part)
		}
		n, err := strconv.ParseInt(strings.TrimSpace(k), 0, 64)
		if err != nil {
			return nil, fmt.Errorf("bad values key %q", k)
		}
		v = strings.TrimSpace(v)
		if v == "-" {
			e.Invalid[n] = true
			continue
		}
		if _, dup := e.ByName[v]; dup {
			return nil, fmt.Errorf("duplicate values name %q", v)
		}
		e.ByVal[n] = v
		e.ByName[v] = n
		e.Order = append(e.Order, n)
	}
	return e, nil
}

// ParseFactor parses "0.1" or "/10".
func ParseFactor(s string) (float64, error) {
	if strings.HasPrefix(s, "/") {
		d, err := strconv.ParseFloat(s[1:], 64)
		if err != nil || d == 0 {
			return 0, fmt.Errorf("bad divider %q", s)
		}
		return 1 / d, nil
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil || f == 0 {
		return 0, fmt.Errorf("bad factor %q", s)
	}
	return f, nil
}

// AllFiles lists every register CSV below the config dir (for `kermid check`).
func (c *Config) AllFiles() ([]string, error) {
	var out []string
	err := filepath.WalkDir(c.Dir, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(p, ".csv") {
			return nil
		}
		rel, _ := filepath.Rel(c.Dir, p)
		base := filepath.Base(rel)
		if base == "_types.csv" || base == "products.csv" {
			return nil
		}
		out = append(out, filepath.ToSlash(rel))
		return nil
	})
	sort.Strings(out)
	return out, err
}

// Decimals returns how many decimals to print for a message's values.
func (m *Message) Decimals() int {
	d := 0
	if m.Type.IsFloat() {
		d = 2
	}
	if m.Factor != 0 && m.Factor != 1 {
		fd := int(math.Ceil(-math.Log10(math.Abs(m.Factor)) - 1e-9))
		if fd > d {
			d = fd
		}
	}
	return d
}
