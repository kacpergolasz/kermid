package engine

import (
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/kacpergolasz/kermid/kermid/internal/bus"
	"github.com/kacpergolasz/kermid/kermid/internal/config"
	"github.com/kacpergolasz/kermid/kermid/internal/mbserver"
	"github.com/kacpergolasz/kermid/kermid/internal/sim"
)

func quiet() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func setup(t *testing.T, opt Options) (*sim.Device, *Engine) {
	t.Helper()
	d := sim.D275()
	srv, err := mbserver.Listen("127.0.0.1:0", d.Handle, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { srv.Close() })
	b, _ := bus.New("tcp:"+srv.Addr(), bus.Options{Gap: time.Millisecond, Timeout: time.Second, Log: quiet()})
	t.Cleanup(b.Close)
	cfg, err := config.Load("../../configs")
	if err != nil {
		t.Fatal(err)
	}
	opt.Log = quiet()
	return d, New(b, cfg, opt)
}

func TestScanAutoUsesBridgeNodeList(t *testing.T) {
	_, e := setup(t, Options{})
	nodes, err := e.Scan()
	if err != nil {
		t.Fatal(err)
	}
	if len(nodes) != 2 || nodes[0].Circuit != "bridge" || nodes[1].Circuit != "vmd" {
		t.Fatalf("nodes: %+v", nodes)
	}
	if nodes[1].ProductName != "VMD-17RPS01" || nodes[1].File != "vasco/vmd-17rps01.csv" || nodes[1].RFAddress != 0x00805678 {
		t.Errorf("vmd node: %+v", nodes[1])
	}
	if e.Entry("vmd.temp_outdoor") == nil || e.Entry("vmd.rf_last_seen") == nil || e.Entry("bridge.uptime") == nil {
		t.Error("missing entries")
	}
}

func TestPollValuesAndBlocks(t *testing.T) {
	_, e := setup(t, Options{})
	if _, err := e.Scan(); err != nil {
		t.Fatal(err)
	}
	changed := map[string]string{}
	e.OnValue(func(en *Entry, ch bool) {
		if ch {
			changed[en.Key()] = en.Snapshot().Value.String(en.Msg)
		}
	})
	e.PollOnce()
	want := map[string]string{
		"vmd.temp_outdoor":      "9.18",
		"vmd.temp_extract":      "19.23",
		"vmd.fan_supply":        "39",
		"vmd.chimney_mode":      "off",
		"vmd.bypass_temp":       "18.00",
		"vmd.preheater_on_temp": "-3.00",
		"vmd.product_name":      "VMD-17RPS01",
		"vmd.battery_status":    "",
		"bridge.node_count":     "1",
	}
	for k, w := range want {
		if got, ok := changed[k]; !ok || got != w {
			t.Errorf("%s = %q (present %v), want %q", k, got, ok, w)
		}
	}
	// second pass: nothing due yet
	n := len(changed)
	e.PollOnce()
	if len(changed) != n {
		t.Error("unexpected re-read")
	}
}

func TestWriteGuards(t *testing.T) {
	d, e := setup(t, Options{})
	e.Scan()
	en := e.Entry("vmd.low_exhaust")
	if _, err := e.Write(en, "30"); err != ErrWriteDisabled {
		t.Errorf("want disabled, got %v", err)
	}
	e.opt.AllowWrite = true
	e.opt.WriteAllow = []string{"vmd.bypass_*"}
	if _, err := e.Write(en, "30"); err == nil {
		t.Error("allow-list not enforced")
	}
	e.opt.WriteAllow = []string{"vmd.low_*", "vmd.preheater_on_temp"}
	if _, err := e.Write(en, "130"); err == nil {
		t.Error("range not enforced")
	}
	v, err := e.Write(en, "30")
	if err != nil || v.String(en.Msg) != "30" || d.Get(2, 42004) != 30 {
		t.Errorf("write: %v %v", v, err)
	}
	ph := e.Entry("vmd.preheater_on_temp")
	if _, err := e.Write(ph, "-5"); err != nil || d.Get(2, 42011) != 0xC0A0 {
		t.Errorf("bf16 write: %v %#x", err, d.Get(2, 42011))
	}
	if _, err := e.Write(e.Entry("vmd.temp_outdoor"), "1"); err == nil {
		t.Error("read-only row written")
	}
}

func TestExceptionHandling(t *testing.T) {
	d, e := setup(t, Options{})
	e.Scan()
	// make 41005 unreadable as part of a block -> entries go solo, others still read
	d.SetAck(2, 41005)
	e.PollOnce()
	if s := e.Entry("vmd.fan_supply").Snapshot(); !s.HasValue {
		t.Error("fan_supply should be read solo")
	}
	if s := e.Entry("vmd.fan_exhaust").Snapshot(); s.HasValue || s.Acks == 0 {
		t.Errorf("fan_exhaust: %+v", s)
	}
	// lookups
	if _, err := e.Lookup("", "temp_outdoor"); err != nil {
		t.Error(err)
	}
	if _, err := e.Lookup("", "rf_address"); err == nil {
		t.Error("rf_address exists on both nodes and must be ambiguous")
	}
	if got := len(e.Find("vmd", "temp_")); got < 6 {
		t.Errorf("find: %d", got)
	}
}

func TestFullScanAndUnsupported(t *testing.T) {
	d, e := setup(t, Options{Scan: "full", ScanTo: 5})
	d.Set(4, 40000, 1, 2, 0xFFFF, 0x0001, 0, 0, 0, 0, 0, 0, 0, 0x5858, 0, 0, 0, 0, 0, 0, 0, 0, 0)
	nodes, err := e.Scan()
	if err != nil || len(nodes) != 3 {
		t.Fatalf("full scan: %v %d", err, len(nodes))
	}
	if nodes[2].Circuit != "unit4" || nodes[2].File != "" || len(nodes[2].Entries) == 0 {
		t.Errorf("unsupported node: %+v", nodes[2])
	}
}
