package mqttio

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

func setup(t *testing.T, opt Options) (*engine.Engine, *Client) {
	t.Helper()
	q := slog.New(slog.NewTextHandler(io.Discard, nil))
	srv, err := mbserver.Listen("127.0.0.1:0", sim.D275().Handle, q)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { srv.Close() })
	b, _ := bus.New("tcp:"+srv.Addr(), bus.Options{Gap: time.Millisecond, Log: q})
	cfg, err := config.Load("../../configs")
	if err != nil {
		t.Fatal(err)
	}
	e := engine.New(b, cfg, engine.Options{Log: q})
	if _, err := e.Scan(); err != nil {
		t.Fatal(err)
	}
	e.PollOnce()
	opt.Log = q
	opt.Version = "test"
	c, err := New(e, opt)
	if err != nil {
		t.Fatal(err)
	}
	c.nodes = e.Nodes()
	return e, c
}

func TestTopicsAndPayloads(t *testing.T) {
	e, c := setup(t, Options{Topic: "vent/%unit/%circuit/%name"})
	en := e.Entry("vmd.temp_outdoor")
	if got := c.Topic(en); got != "vent/2/vmd/temp_outdoor" {
		t.Errorf("topic %q", got)
	}
	if c.prefix != "vent" || c.global("running") != "vent/global/running" {
		t.Errorf("prefix %q", c.prefix)
	}
	if p := c.Payload(en); p != "9.18" {
		t.Errorf("plain payload %q", p)
	}
	c.opt.JSON = true
	if p := c.Payload(en); !strings.HasPrefix(p, `{"read":`) || !strings.Contains(p, `"value":9.18`) {
		t.Errorf("json payload %q", p)
	}
	if p := c.Payload(e.Entry("vmd.battery_status")); !strings.Contains(p, `"value":null`) {
		t.Errorf("unavailable payload %q", p)
	}
	if _, err := New(e, Options{Topic: "x/%circuit"}); err == nil {
		t.Error("template without %name accepted")
	}
}

func TestDiscovery(t *testing.T) {
	e, c := setup(t, Options{})
	bridge := e.Nodes()[0]
	cases := []struct {
		key, comp string
		check     func(map[string]any) string
	}{
		{"vmd.temp_outdoor", "sensor", func(p map[string]any) string {
			if p["unit_of_measurement"] != "°C" || p["device_class"] != "temperature" {
				return "uom/device_class"
			}
			if p["device"].(map[string]any)["via_device"] != "kermid_00781234" {
				return "via_device"
			}
			return ""
		}},
		{"vmd.bypass_temp", "number", func(p map[string]any) string {
			if p["min"] != 18.0 || p["max"] != 30.0 || p["command_topic"] != "kermid/vmd/bypass_temp/set" {
				return "number fields"
			}
			if _, ok := p["state_class"]; ok {
				return "state_class on number"
			}
			return ""
		}},
		{"vmd.chimney_mode", "binary_sensor", func(p map[string]any) string {
			if p["payload_on"] != "on" || p["payload_off"] != "off" {
				return "payloads"
			}
			return ""
		}},
		{"vmd.rf_comm_status", "sensor", func(p map[string]any) string {
			if p["entity_category"] != "diagnostic" || p["enabled_by_default"] != false {
				return "diag"
			}
			if _, ok := p["unit_of_measurement"]; ok {
				return "enum with unit"
			}
			return ""
		}},
	}
	for _, cs := range cases {
		topic, p := c.Discovery(e.Entry(cs.key), bridge)
		if !strings.HasPrefix(topic, "homeassistant/"+cs.comp+"/") {
			t.Errorf("%s: topic %q", cs.key, topic)
			continue
		}
		if msg := cs.check(p); msg != "" {
			t.Errorf("%s: %s: %v", cs.key, msg, p)
		}
	}
}

func TestSecretNeverPublished(t *testing.T) {
	e, c := setup(t, Options{})
	en := e.Entry("bridge.cloud_url")
	if en == nil {
		t.Fatal("cloud_url missing")
	}
	if !secret(en) {
		t.Fatal("cloud_url should be secret")
	}
	if topic, _ := c.Discovery(en, nil); topic != "" {
		t.Error("secret row has discovery")
	}
	c.onNodes(e.Nodes())
	if _, ok := c.byTopic[c.Topic(en)]; ok {
		t.Error("secret row accepts get/set")
	}
}
