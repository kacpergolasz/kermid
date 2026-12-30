package mqttio

import (
	"encoding/json"
	"fmt"
	"path"
	"strconv"
	"strings"

	"github.com/kacpergolasz/kermid/kermid/internal/config"
	"github.com/kacpergolasz/kermid/kermid/internal/engine"
)

func nodeID(n *engine.Node) string {
	if n.RFAddress != 0 && n.RFAddress != 0xFFFFFFFF {
		return fmt.Sprintf("kermid_%08x", n.RFAddress)
	}
	return fmt.Sprintf("kermid_unit%d", n.Unit)
}

func manufacturer(n *engine.Node) string {
	if n.File == "" {
		return "Airios"
	}
	v := path.Dir(n.File)
	if v == "." || v == "" {
		return "Airios"
	}
	return strings.ToUpper(v[:1]) + v[1:]
}

func humanize(s string) string {
	s = strings.ReplaceAll(s, "_", " ")
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

// jsonValue turns rule strings into JSON booleans/numbers where appropriate.
func jsonValue(s string) any {
	switch s {
	case "true":
		return true
	case "false":
		return false
	}
	if f, err := strconv.ParseFloat(s, 64); err == nil {
		return f
	}
	return s
}

// Discovery builds the HA discovery topic and payload for an entry, or "" to skip.
func (c *Client) Discovery(en *engine.Entry, bridge *engine.Node) (string, map[string]any) {
	m := en.Msg
	n := en.Node
	fields := config.Evaluate(c.eng.Config().Hass, config.HassInput{Msg: m, Circuit: en.Circuit, Product: n.ProductName})
	comp := fields["component"]
	delete(fields, "component")
	if comp == "skip" || comp == "" || secret(en) {
		return "", nil
	}
	if !m.Readable() && comp != "button" && comp != "number" {
		return "", nil
	}
	nid := nodeID(n)
	oid := strings.ReplaceAll(nid+"_"+en.Circuit+"_"+m.Name, ".", "_")
	topic := c.Topic(en)
	dev := map[string]any{
		"identifiers":  []string{nid},
		"name":         deviceName(n),
		"model":        n.ProductName,
		"manufacturer": manufacturer(n),
	}
	if n.RFAddress != 0 {
		dev["serial_number"] = fmt.Sprintf("%08X", n.RFAddress)
	}
	if bridge != nil && bridge != n {
		dev["via_device"] = nodeID(bridge)
	}
	p := map[string]any{
		"name":      humanize(m.Name),
		"unique_id": oid,
		"device":    dev,
		"availability": []map[string]string{{
			"topic": c.global("running"), "payload_available": "true", "payload_not_available": "false",
		}},
		"origin": map[string]string{"name": "kermid", "sw_version": c.opt.Version},
	}
	if m.Readable() {
		p["state_topic"] = topic
		if c.opt.JSON {
			p["value_template"] = "{{ value_json.value }}"
		} else if comp == "sensor" {
			p["value_template"] = "{{ value if value != '' else None }}"
		}
	}
	if m.UOM != "" && !m.Values.IsEnum() && !m.Type.IsString() {
		p["unit_of_measurement"] = m.UOM
	}
	if m.Writable() {
		p["command_topic"] = topic + "/set"
	}
	enumName := func(v int64, def string) string {
		if m.Values.IsEnum() {
			if s, ok := m.Values.ByVal[v]; ok {
				return s
			}
		}
		return def
	}
	switch comp {
	case "binary_sensor":
		p["payload_on"] = enumName(1, "1")
		p["payload_off"] = enumName(0, "0")
	case "switch":
		p["payload_on"], p["state_on"] = enumName(1, "1"), enumName(1, "1")
		p["payload_off"], p["state_off"] = enumName(0, "0"), enumName(0, "0")
	case "select":
		p["options"] = m.Values.Names()
	case "number":
		if m.Min != nil {
			p["min"] = *m.Min
		}
		if m.Max != nil {
			p["max"] = *m.Max
		}
		step := 1.0
		if m.Factor != 0 && m.Factor < 1 {
			step = m.Factor
		} else if m.Type.IsFloat() {
			step = 0.1
		}
		p["step"] = step
		if !m.Readable() {
			p["optimistic"] = true // write-only: HA keeps the last value it sent
		}
	case "button":
		delete(p, "state_topic")
		p["payload_press"] = "1"
		if m.Values.IsEnum() {
			p["payload_press"] = m.Values.Names()[0]
		}
	}
	_, explicit := m.HassFlags()
	for k, v := range fields {
		if _, own := explicit[k]; !own {
			// keys only some platforms accept
			if k == "state_class" && comp != "sensor" {
				continue
			}
			if k == "device_class" && comp != "sensor" && comp != "number" {
				continue
			}
			if k == "mode" && comp != "number" {
				continue
			}
		}
		p[k] = jsonValue(v)
	}
	return fmt.Sprintf("%s/%s/%s/config", c.opt.HassPrefix, comp, oid), p
}

func deviceName(n *engine.Node) string {
	if n.Comment != "" {
		name := n.Comment
		if i := strings.Index(name, "("); i > 0 {
			name = strings.TrimSpace(name[:i])
		}
		return name
	}
	if n.ProductName != "" {
		return n.ProductName
	}
	return fmt.Sprintf("Airios unit %d", n.Unit)
}

func (c *Client) publishDiscovery(n *engine.Node) {
	var bridge *engine.Node
	c.mu.RLock()
	for _, x := range c.nodes {
		if x.Circuit == "bridge" || strings.HasPrefix(strings.ToUpper(x.ProductName), "BRDG") {
			bridge = x
			break
		}
	}
	c.mu.RUnlock()
	for _, en := range n.Entries {
		topic, payload := c.Discovery(en, bridge)
		if topic == "" {
			continue
		}
		b, err := json.Marshal(payload)
		if err != nil {
			continue
		}
		c.pub(topic, string(b), true)
	}
}
