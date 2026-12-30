package cmdport

import (
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/kacpergolasz/kermid/kermid/internal/bus"
	"github.com/kacpergolasz/kermid/kermid/internal/config"
	"github.com/kacpergolasz/kermid/kermid/internal/engine"
	"github.com/kacpergolasz/kermid/kermid/internal/mbserver"
	"github.com/kacpergolasz/kermid/kermid/internal/sim"
)

func TestCommands(t *testing.T) {
	q := slog.New(slog.NewTextHandler(io.Discard, nil))
	d := sim.D275()
	srv, _ := mbserver.Listen("127.0.0.1:0", d.Handle, q)
	defer srv.Close()
	b, _ := bus.New("tcp:"+srv.Addr(), bus.Options{Gap: time.Millisecond, Log: q})
	cfg, _ := config.Load("../../configs")
	e := engine.New(b, cfg, engine.Options{Log: q, AllowWrite: true, WriteAllow: []string{"vmd.low_exhaust"}})
	if _, err := e.Scan(); err != nil {
		t.Fatal(err)
	}
	e.PollOnce()
	s, err := Listen("127.0.0.1:0", e, "test", q)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	run := func(cmd string) string {
		out, err := Client(s.Addr(), cmd, 5*time.Second)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	cases := map[string]string{
		"read -c vmd temp_outdoor":     "9.18",
		"read -f temp_supply":          "19.23",
		"read rf_address":              "ERR: rf_address is ambiguous",
		"write -c vmd low_exhaust 30":  "30",
		"write -c vmd high_supply 200": "ERR: vmd.high_supply is not in --write-allow",
		"write -c vmd temp_outdoor 1":  "ERR: vmd.temp_outdoor is read-only",
		"raw 2 039c4b0001":             "0302564d",
		"raw 2 0646f4001e":             "ERR: raw writes are not in --write-allow",
		"bogus":                        "ERR: unknown command",
	}
	for cmd, want := range cases {
		got := run(cmd)
		if want == "" {
			continue
		}
		if !strings.HasPrefix(got, want) {
			t.Errorf("%q: got %q want prefix %q", cmd, got, want)
		}
	}
	if d.Get(2, 42004) != 30 {
		t.Error("write did not reach the device")
	}
	if out := run("find -c vmd fan"); !strings.Contains(out, "vmd fan_supply = 39 %") {
		t.Errorf("find: %q", out)
	}
	if out := run("info"); !strings.Contains(out, "nodes: 2") || !strings.Contains(out, "enabled for vmd.low_exhaust") {
		t.Errorf("info: %q", out)
	}
}
