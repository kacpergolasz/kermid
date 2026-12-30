// Package engine discovers Airios nodes, loads their register files and keeps
// their values up to date. It is transport and output agnostic: MQTT, the
// command port and the CLI all sit on top of it.
package engine

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/kacpergolasz/kermid/kermid/internal/bus"
	"github.com/kacpergolasz/kermid/kermid/internal/codec"
	"github.com/kacpergolasz/kermid/kermid/internal/config"
)

// Airios common block addresses used for identification and discovery.
const (
	regRFAddress   = 40000
	regProductID   = 40002
	regProductName = 40011
	regNodeCount   = 43901
	regNodeList    = 43902
	maxNodeList    = 32
	statusOffset   = 10000
)

// Options configure the engine.
type Options struct {
	Tick        time.Duration // scheduler resolution (--pollinterval)
	DefaultPoll time.Duration // rows with an empty poll column
	MaxBlock    int           // max registers per block read
	Scan        string        // auto | full | off
	Units       []byte        // units to identify first (auto/off)
	ScanFrom    byte          // full scan range
	ScanTo      byte
	UnitConfig  map[byte]UnitOverride
	Status      bool // also read value status registers (+10000)
	AllowWrite  bool
	WriteAllow  []string // circuit.name globs; empty = all writable rows
	Log         *slog.Logger
}

// UnitOverride forces the file and/or circuit of a unit.
type UnitOverride struct {
	File    string
	Circuit string
}

// Node is one discovered Airios node (bridge or RF device).
type Node struct {
	Unit        byte
	Circuit     string
	ProductID   uint32
	ProductName string
	RFAddress   uint32
	File        string
	FileStatus  string
	Comment     string
	Entries     []*Entry
}

// Entry is a message bound to a node, with its runtime state.
type Entry struct {
	Node    *Node
	Msg     *config.Message
	Circuit string

	mu         sync.Mutex
	value      config.Value
	hasValue   bool
	lastRead   time.Time
	lastChange time.Time
	lastTry    time.Time
	lastErr    error
	status     uint16
	hasStatus  bool
	acks       int
	errors     int
	solo       bool
	disabled   string // reason the row is no longer polled
}

// Key returns "circuit.name".
func (e *Entry) Key() string { return e.Circuit + "." + e.Msg.Name }

// Snapshot is a consistent copy of an entry's state.
type Snapshot struct {
	Value      config.Value
	HasValue   bool
	LastRead   time.Time
	LastChange time.Time
	LastErr    error
	Status     uint16
	HasStatus  bool
	Acks       int
	Errors     int
	Disabled   string
}

// Snapshot returns the entry state.
func (e *Entry) Snapshot() Snapshot {
	e.mu.Lock()
	defer e.mu.Unlock()
	return Snapshot{e.value, e.hasValue, e.lastRead, e.lastChange, e.lastErr, e.status, e.hasStatus, e.acks, e.errors, e.disabled}
}

// StatusAge decodes the Airios value status register age.
func StatusAge(s uint16) time.Duration {
	age := time.Duration(s&0x7F) * time.Second
	if s&0x80 != 0 {
		age *= 3600
	}
	return age
}

// Listener is notified after every successful read.
type Listener func(e *Entry, changed bool)

// Engine ties bus, config and nodes together.
type Engine struct {
	bus *bus.Bus
	cfg *config.Config
	opt Options
	log *slog.Logger

	mu        sync.RWMutex
	nodes     []*Node
	byKey     map[string]*Entry
	listeners []Listener
	onNodes   []func([]*Node)
	scanned   time.Time
	rescan    chan struct{}
}

// New creates an engine.
func New(b *bus.Bus, cfg *config.Config, opt Options) *Engine {
	if opt.Tick == 0 {
		opt.Tick = time.Second
	}
	if opt.DefaultPoll == 0 {
		opt.DefaultPoll = time.Minute
	}
	if opt.MaxBlock == 0 {
		opt.MaxBlock = 32
	}
	if opt.Scan == "" {
		opt.Scan = "auto"
	}
	if opt.ScanFrom == 0 {
		opt.ScanFrom = 1
	}
	if opt.ScanTo == 0 {
		opt.ScanTo = 32
	}
	if len(opt.Units) == 0 {
		opt.Units = []byte{1}
	}
	if opt.Log == nil {
		opt.Log = slog.Default()
	}
	return &Engine{bus: b, cfg: cfg, opt: opt, log: opt.Log, byKey: map[string]*Entry{}, rescan: make(chan struct{}, 1)}
}

// Bus returns the underlying bus.
func (e *Engine) Bus() *bus.Bus { return e.bus }

// Config returns the loaded configuration.
func (e *Engine) Config() *config.Config { return e.cfg }

// Options returns the engine options.
func (e *Engine) Options() Options { return e.opt }

// OnValue registers a value listener.
func (e *Engine) OnValue(l Listener) {
	e.mu.Lock()
	e.listeners = append(e.listeners, l)
	e.mu.Unlock()
}

// OnNodes registers a callback run after each (re)scan.
func (e *Engine) OnNodes(f func([]*Node)) {
	e.mu.Lock()
	e.onNodes = append(e.onNodes, f)
	e.mu.Unlock()
}

// Nodes returns the current node list.
func (e *Engine) Nodes() []*Node {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return append([]*Node(nil), e.nodes...)
}

// Entry looks up "circuit.name".
func (e *Engine) Entry(key string) *Entry {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.byKey[key]
}

// Lookup finds an entry by circuit (optional) and name.
func (e *Engine) Lookup(circuit, name string) (*Entry, error) {
	if circuit != "" {
		if en := e.Entry(circuit + "." + name); en != nil {
			return en, nil
		}
		return nil, fmt.Errorf("%s.%s not found", circuit, name)
	}
	var found []*Entry
	for _, en := range e.Find("", name) {
		if en.Msg.Name == name {
			found = append(found, en)
		}
	}
	switch len(found) {
	case 0:
		return nil, fmt.Errorf("%s not found", name)
	case 1:
		return found[0], nil
	}
	return nil, fmt.Errorf("%s is ambiguous, give a circuit (-c)", name)
}

// Find returns entries whose circuit and name match the globs (empty = any).
func (e *Engine) Find(circuit, name string) []*Entry {
	var out []*Entry
	for _, n := range e.Nodes() {
		for _, en := range n.Entries {
			if circuit != "" && !glob(circuit, en.Circuit) {
				continue
			}
			if name != "" && !glob(name, en.Msg.Name) && !strings.Contains(en.Msg.Name, name) {
				continue
			}
			out = append(out, en)
		}
	}
	return out
}

func glob(p, s string) bool { ok, _ := path.Match(p, s); return ok }

// RequestScan triggers a rescan on the next scheduler pass.
func (e *Engine) RequestScan() {
	select {
	case e.rescan <- struct{}{}:
	default:
	}
}

// ---- discovery ----

// Identity is what a unit reports about itself.
type Identity struct {
	Unit      byte
	ProductID uint32
	Name      string
	RFAddress uint32
}

// Identify reads product id, name and RF address of a unit. Returns (nil, nil)
// if the bridge reports there is no such node.
func (e *Engine) Identify(unit byte) (*Identity, error) {
	regs, err := e.bus.ReadHolding(unit, regProductID, 2)
	if err != nil {
		if bus.IsException(err, 10, 11) {
			return nil, nil
		}
		return nil, err
	}
	id := &Identity{Unit: unit, ProductID: uint32(regs[1])<<16 | uint32(regs[0])}
	if r, err := e.bus.ReadHolding(unit, regRFAddress, 2); err == nil {
		id.RFAddress = uint32(r[1])<<16 | uint32(r[0])
	}
	for _, n := range []int{10, 6} {
		if r, err := e.bus.ReadHolding(unit, regProductName, n); err == nil {
			b := make([]byte, 0, 2*n)
			for _, w := range r {
				b = append(b, byte(w>>8), byte(w))
			}
			id.Name = strings.TrimRight(strings.SplitN(string(b), "\x00", 2)[0], " ")
			break
		}
	}
	return id, nil
}

// bridgeNodes reads the bridge node list (43901 count, 43902.. addresses).
func (e *Engine) bridgeNodes(unit byte) []byte {
	cnt, err := e.bus.ReadHolding(unit, regNodeCount, 1)
	if err != nil || cnt[0] == 0 || cnt[0] > maxNodeList {
		return nil
	}
	var out []byte
	for i := 0; i < int(cnt[0]); i++ {
		r, err := e.bus.ReadHolding(unit, regNodeList+uint16(i), 1)
		if err != nil {
			break
		}
		if r[0] > 0 && r[0] < 248 {
			out = append(out, byte(r[0]))
		}
	}
	return out
}

// Scan discovers nodes according to the scan mode and rebuilds the entry table.
func (e *Engine) Scan() ([]*Node, error) {
	var ids []*Identity
	seen := map[byte]bool{}
	var firstErr error
	try := func(u byte) {
		if seen[u] {
			return
		}
		seen[u] = true
		id, err := e.Identify(u)
		if err != nil {
			e.log.Debug("identify failed", "unit", u, "err", err)
			if firstErr == nil {
				firstErr = err
			}
			return
		}
		if id != nil {
			e.log.Info("found node", "unit", u, "product", fmt.Sprintf("0x%08X", id.ProductID), "name", id.Name)
			ids = append(ids, id)
		}
	}
	switch e.opt.Scan {
	case "full":
		for u := int(e.opt.ScanFrom); u <= int(e.opt.ScanTo); u++ {
			try(byte(u))
		}
	case "off":
		for _, u := range e.opt.Units {
			try(u)
		}
	default: // auto
		for _, u := range e.opt.Units {
			try(u)
		}
		for _, id := range append([]*Identity(nil), ids...) {
			for _, u := range e.bridgeNodes(id.Unit) {
				try(u)
			}
		}
		if len(ids) == 0 && firstErr == nil {
			e.log.Info("no node at configured units, scanning range", "from", e.opt.ScanFrom, "to", e.opt.ScanTo)
			for u := int(e.opt.ScanFrom); u <= int(e.opt.ScanTo); u++ {
				try(byte(u))
			}
		}
	}
	for u, ov := range e.opt.UnitConfig {
		if !seen[u] && ov.File != "" {
			try(u)
		}
	}
	if len(ids) == 0 {
		if firstErr != nil {
			return nil, firstErr
		}
		return nil, errors.New("no Airios nodes found")
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i].Unit < ids[j].Unit })
	nodes, err := e.buildNodes(ids)
	if err != nil {
		return nil, err
	}
	e.install(nodes)
	return nodes, nil
}

func (e *Engine) buildNodes(ids []*Identity) ([]*Node, error) {
	used := map[string]bool{}
	var nodes []*Node
	for _, id := range ids {
		n := &Node{Unit: id.Unit, ProductID: id.ProductID, ProductName: id.Name, RFAddress: id.RFAddress}
		ov := e.opt.UnitConfig[id.Unit]
		file := ov.File
		circuit := ov.Circuit
		if file == "" {
			if m := e.cfg.Match(id.ProductID, id.Name); m != nil {
				file = m.File
				if circuit == "" {
					circuit = m.Circuit
				}
				n.Comment = m.Comment
			}
		}
		var f *config.File
		if file != "" {
			var err error
			if f, err = e.cfg.LoadFile(file); err != nil {
				return nil, fmt.Errorf("unit %d: %w", id.Unit, err)
			}
			n.File, n.FileStatus = file, f.Meta["status"]
			if circuit == "" {
				circuit = f.DefaultCircuit()
			}
		} else {
			e.log.Warn("unsupported product: only the common block is available; run `kermid scan` and add a CSV",
				"unit", id.Unit, "product", fmt.Sprintf("0x%08X", id.ProductID), "name", id.Name)
		}
		if circuit == "" {
			circuit = "unit" + strconv.Itoa(int(id.Unit))
		}
		if used[circuit] {
			circuit = circuit + "." + strconv.Itoa(int(id.Unit))
		}
		used[circuit] = true
		n.Circuit = circuit
		names := map[string]bool{}
		add := func(m *config.Message) {
			c := circuit
			if m.Circuit != "" && f != nil && m.Circuit != f.DefaultCircuit() {
				c = m.Circuit // explicit sub-circuit inside a product file
			}
			if names[c+"."+m.Name] {
				return
			}
			names[c+"."+m.Name] = true
			n.Entries = append(n.Entries, &Entry{Node: n, Msg: m, Circuit: c})
		}
		if f != nil {
			for _, m := range f.Messages {
				add(m)
			}
		}
		if e.cfg.Common != nil {
			for _, m := range e.cfg.Common.Messages {
				add(m)
			}
		}
		sort.SliceStable(n.Entries, func(i, j int) bool { return n.Entries[i].Msg.Address < n.Entries[j].Msg.Address })
		nodes = append(nodes, n)
	}
	return nodes, nil
}

func (e *Engine) install(nodes []*Node) {
	e.mu.Lock()
	old := e.byKey
	e.nodes = nodes
	e.byKey = map[string]*Entry{}
	for _, n := range nodes {
		for _, en := range n.Entries {
			if prev, ok := old[en.Key()]; ok && prev.Msg.Address == en.Msg.Address {
				// keep values across rescans
				p := prev.Snapshot()
				en.value, en.hasValue, en.lastRead, en.lastChange = p.Value, p.HasValue, p.LastRead, p.LastChange
			}
			e.byKey[en.Key()] = en
		}
	}
	e.scanned = time.Now()
	cbs := append([]func([]*Node){}, e.onNodes...)
	e.mu.Unlock()
	for _, cb := range cbs {
		cb(nodes)
	}
}

// ---- polling ----

func (e *Engine) pollPeriod(en *Entry) time.Duration {
	switch p := en.Msg.Poll; p {
	case config.PollDefault:
		return e.opt.DefaultPoll
	default:
		return p
	}
}

// due reports whether an entry should be read now.
func (e *Engine) due(en *Entry, now time.Time) bool {
	en.mu.Lock()
	defer en.mu.Unlock()
	if en.disabled != "" || !en.Msg.Readable() {
		return false
	}
	p := e.pollPeriod(en)
	switch {
	case p == config.PollNever:
		return false
	case p == config.PollOnce:
		if en.hasValue {
			return false
		}
		return en.lastTry.IsZero() || now.Sub(en.lastTry) >= time.Minute
	}
	ref := en.lastRead
	if en.lastTry.After(ref) {
		ref = en.lastTry
	}
	return now.Sub(ref) >= p
}

// PollOnce reads all due entries; returns the number of bus errors.
func (e *Engine) PollOnce() int {
	now := time.Now()
	errs := 0
	for _, n := range e.Nodes() {
		var due []*Entry
		for _, en := range n.Entries {
			if e.due(en, now) {
				due = append(due, en)
			}
		}
		for _, blk := range e.blocks(due) {
			if err := e.readBlock(n.Unit, blk); err != nil && !bus.IsException(err) {
				errs++
				if !e.bus.Up() {
					return errs
				}
			}
		}
	}
	return errs
}

// blocks groups address-contiguous entries.
func (e *Engine) blocks(entries []*Entry) [][]*Entry {
	var out [][]*Entry
	var cur []*Entry
	regs := 0
	for _, en := range entries {
		en.mu.Lock()
		solo := en.solo
		en.mu.Unlock()
		if len(cur) > 0 {
			last := cur[len(cur)-1]
			lastSolo := func() bool { last.mu.Lock(); defer last.mu.Unlock(); return last.solo }()
			contiguous := int(last.Msg.Address)+last.Msg.Type.Regs == int(en.Msg.Address)
			if !contiguous || solo || lastSolo || regs+en.Msg.Type.Regs > e.opt.MaxBlock {
				out = append(out, cur)
				cur, regs = nil, 0
			}
		}
		cur = append(cur, en)
		regs += en.Msg.Type.Regs
	}
	if len(cur) > 0 {
		out = append(out, cur)
	}
	return out
}

func (e *Engine) readBlock(unit byte, blk []*Entry) error {
	start := blk[0].Msg.Address
	count := 0
	for _, en := range blk {
		count += en.Msg.Type.Regs
	}
	regs, err := e.bus.ReadHolding(unit, start, count)
	if err != nil && len(blk) > 1 && bus.IsException(err) {
		// a register in the block is not readable as part of a block: go solo
		for _, en := range blk {
			en.mu.Lock()
			en.solo = true
			en.mu.Unlock()
		}
		var firstErr error
		for _, en := range blk {
			if err := e.readBlock(unit, []*Entry{en}); err != nil && firstErr == nil {
				firstErr = err
			}
		}
		return firstErr
	}
	now := time.Now()
	if err != nil {
		en := blk[0]
		for _, en := range blk {
			en.mu.Lock()
			en.lastTry = now
			en.lastErr = err
			en.mu.Unlock()
		}
		switch {
		case bus.IsException(err, 5):
			en.mu.Lock()
			en.acks++
			en.mu.Unlock()
			e.log.Debug("no value yet (exception 5)", "entry", en.Key())
		case bus.IsException(err, 2, 1):
			en.mu.Lock()
			en.errors++
			en.disabled = err.Error()
			en.mu.Unlock()
			e.log.Warn("register not available, polling disabled", "entry", en.Key(), "address", en.Msg.Address, "err", err)
		default:
			en.mu.Lock()
			en.errors++
			en.mu.Unlock()
			e.log.Debug("read failed", "entry", en.Key(), "err", err)
		}
		return err
	}
	off := 0
	for _, en := range blk {
		n := en.Msg.Type.Regs
		e.store(en, regs[off:off+n], now)
		off += n
	}
	if e.opt.Status {
		for _, en := range blk {
			if int(en.Msg.Address) >= 41000 && int(en.Msg.Address)+statusOffset < 65536 {
				if s, err := e.bus.ReadHolding(unit, en.Msg.Address+statusOffset, 1); err == nil {
					en.mu.Lock()
					en.status, en.hasStatus = s[0], true
					en.mu.Unlock()
				}
			}
		}
	}
	return nil
}

func (e *Engine) store(en *Entry, regs []uint16, now time.Time) {
	v, err := en.Msg.Decode(regs)
	en.mu.Lock()
	en.lastTry = now
	if err != nil {
		en.lastErr = err
		en.errors++
		en.mu.Unlock()
		e.log.Warn("decode failed", "entry", en.Key(), "err", err)
		return
	}
	changed := !en.hasValue || !en.value.Equal(v)
	en.value, en.hasValue, en.lastRead, en.lastErr = v, true, now, nil
	if changed {
		en.lastChange = now
	}
	en.mu.Unlock()
	if changed {
		e.log.Debug("value", "entry", en.Key(), "value", v.String(en.Msg))
	}
	e.mu.RLock()
	ls := append([]Listener(nil), e.listeners...)
	e.mu.RUnlock()
	for _, l := range ls {
		l(en, changed)
	}
}

// Read returns an entry's value, reading it from the bus if force is set or
// no fresh value is cached.
func (e *Engine) Read(en *Entry, force bool) (config.Value, error) {
	if !en.Msg.Readable() {
		return config.Value{}, errors.New("write-only")
	}
	s := en.Snapshot()
	p := e.pollPeriod(en)
	fresh := s.HasValue && (p <= 0 || time.Since(s.LastRead) < p)
	if !force && fresh {
		return s.Value, nil
	}
	if err := e.readBlock(en.Node.Unit, []*Entry{en}); err != nil {
		return config.Value{}, err
	}
	return en.Snapshot().Value, nil
}

// ---- writing ----

// ErrWriteDisabled is returned when writes are not enabled.
var ErrWriteDisabled = errors.New("writes are disabled (start with --allow-write)")

// WriteAllowed reports whether an entry may be written.
func (e *Engine) WriteAllowed(en *Entry) error {
	if !en.Msg.Writable() {
		return fmt.Errorf("%s is read-only", en.Key())
	}
	if !e.opt.AllowWrite {
		return ErrWriteDisabled
	}
	if len(e.opt.WriteAllow) == 0 {
		return nil
	}
	for _, p := range e.opt.WriteAllow {
		if glob(p, en.Key()) {
			return nil
		}
	}
	return fmt.Errorf("%s is not in --write-allow", en.Key())
}

// Write validates and writes a value, then reads it back.
func (e *Engine) Write(en *Entry, input string) (config.Value, error) {
	if err := e.WriteAllowed(en); err != nil {
		return config.Value{}, err
	}
	regs, err := en.Msg.Encode(input)
	if err != nil {
		return config.Value{}, err
	}
	unit, addr := en.Node.Unit, en.Msg.Address
	old := "?"
	if en.Msg.Readable() {
		if v, err := e.Read(en, true); err == nil {
			old = v.String(en.Msg)
		}
	}
	if en.Msg.Type.Kind == codec.BITS {
		cur, err := e.bus.ReadHolding(unit, addr, 1)
		if err != nil {
			return config.Value{}, fmt.Errorf("read before bit write: %w", err)
		}
		regs[0] = en.Msg.Type.MergeBits(cur[0], regs[0])
	}
	e.log.Warn("WRITE", "entry", en.Key(), "unit", unit, "address", addr, "old", old, "new", input, "regs", regs)
	if err := e.bus.Write(unit, addr, regs); err != nil {
		return config.Value{}, err
	}
	if !en.Msg.Readable() {
		return config.Value{Valid: true, IsStr: true, Str: input}, nil
	}
	v, err := e.Read(en, true)
	if err != nil {
		return config.Value{}, fmt.Errorf("written, but read back failed: %w", err)
	}
	return v, nil
}

// ---- main loop ----

// Run scans and polls until ctx is done.
func (e *Engine) Run(ctx context.Context) {
	retry := 5 * time.Second
	for ctx.Err() == nil {
		if _, err := e.Scan(); err != nil {
			e.log.Warn("scan failed, retrying", "err", err, "in", retry)
			select {
			case <-ctx.Done():
				return
			case <-time.After(retry):
			}
			if retry < time.Minute {
				retry *= 2
			}
			continue
		}
		break
	}
	t := time.NewTicker(e.opt.Tick)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-e.rescan:
			if _, err := e.Scan(); err != nil {
				e.log.Warn("rescan failed", "err", err)
			}
		case <-t.C:
			e.PollOnce()
		}
	}
}
