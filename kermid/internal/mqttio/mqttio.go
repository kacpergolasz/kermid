// Package mqttio publishes engine values to MQTT (ebusd conventions) and
// handles get/set requests and Home Assistant discovery.
//
// Topics (with the default template "kermid/%circuit/%name"):
//
//	kermid/<circuit>/<name>          value (plain or JSON), on change + periodically
//	kermid/<circuit>/<name>/get      any payload: read now and publish
//	kermid/<circuit>/<name>/set      payload = new value: validated write, read back, publish
//	kermid/<circuit>/<name>/error    error text of a failed get/set
//	kermid/<circuit>/_info           JSON node info
//	kermid/global/running            true/false (last will)
//	kermid/global/version|signal|uptime|scan
package mqttio

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	paho "github.com/eclipse/paho.mqtt.golang"

	"github.com/kacpergolasz/kermid/kermid/internal/engine"
)

// Options configure the MQTT side.
type Options struct {
	Host, User, Pass, ClientID string
	Port                       int
	CA, Cert, Key              string
	Insecure                   bool
	QoS                        byte
	Retain                     bool
	JSON                       bool
	Topic                      string // template with %circuit %name %unit %product
	Republish                  time.Duration
	Hass                       bool
	HassPrefix                 string
	Version                    string
	Log                        *slog.Logger
}

// Client is the MQTT bridge.
type Client struct {
	opt    Options
	eng    *engine.Engine
	cli    paho.Client
	log    *slog.Logger
	prefix string
	start  time.Time

	mu      sync.RWMutex
	byTopic map[string]*engine.Entry
	nodes   []*engine.Node
}

var varRe = regexp.MustCompile(`%[a-z]+`)

// New prepares a client; call Start to connect.
func New(eng *engine.Engine, opt Options) (*Client, error) {
	if opt.Topic == "" {
		opt.Topic = "kermid/%circuit/%name"
	}
	if !strings.Contains(opt.Topic, "%name") {
		return nil, fmt.Errorf("--mqtttopic must contain %%name")
	}
	if opt.Port == 0 {
		opt.Port = 1883
	}
	if opt.ClientID == "" {
		h, _ := os.Hostname()
		opt.ClientID = "kermid-" + h
	}
	if opt.HassPrefix == "" {
		opt.HassPrefix = "homeassistant"
	}
	if opt.Republish == 0 {
		opt.Republish = 10 * time.Minute
	}
	if opt.Log == nil {
		opt.Log = slog.Default()
	}
	prefix := opt.Topic
	if i := strings.Index(prefix, "%"); i >= 0 {
		prefix = prefix[:i]
	}
	prefix = strings.TrimRight(prefix, "/")
	if prefix == "" {
		prefix = "kermid"
	}
	c := &Client{opt: opt, eng: eng, log: opt.Log, prefix: prefix, start: time.Now(), byTopic: map[string]*engine.Entry{}}
	return c, nil
}

func (c *Client) global(name string) string { return c.prefix + "/global/" + name }

// TopicFor expands the template for an entry (or a pseudo name like "_info").
func (c *Client) topicFor(n *engine.Node, circuit, name string) string {
	return varRe.ReplaceAllStringFunc(c.opt.Topic, func(v string) string {
		switch v {
		case "%circuit":
			return circuit
		case "%name":
			return name
		case "%unit":
			return strconv.Itoa(int(n.Unit))
		case "%product":
			return strings.ToLower(n.ProductName)
		}
		return v
	})
}

// Topic returns an entry's value topic.
func (c *Client) Topic(en *engine.Entry) string { return c.topicFor(en.Node, en.Circuit, en.Msg.Name) }

func (c *Client) tlsConfig() (*tls.Config, error) {
	if c.opt.CA == "" && c.opt.Cert == "" && !c.opt.Insecure {
		return nil, nil
	}
	t := &tls.Config{InsecureSkipVerify: c.opt.Insecure}
	if c.opt.CA != "" {
		pem, err := os.ReadFile(c.opt.CA)
		if err != nil {
			return nil, err
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(pem) {
			return nil, fmt.Errorf("no certificates in %s", c.opt.CA)
		}
		t.RootCAs = pool
	}
	if c.opt.Cert != "" {
		cert, err := tls.LoadX509KeyPair(c.opt.Cert, c.opt.Key)
		if err != nil {
			return nil, err
		}
		t.Certificates = []tls.Certificate{cert}
	}
	return t, nil
}

// Start connects (retrying in the background) and hooks into the engine.
func (c *Client) Start() error {
	tc, err := c.tlsConfig()
	if err != nil {
		return err
	}
	scheme := "tcp"
	if tc != nil {
		scheme = "ssl"
	}
	o := paho.NewClientOptions().
		AddBroker(fmt.Sprintf("%s://%s:%d", scheme, c.opt.Host, c.opt.Port)).
		SetClientID(c.opt.ClientID).
		SetUsername(c.opt.User).SetPassword(c.opt.Pass).
		SetAutoReconnect(true).SetConnectRetry(true).SetConnectRetryInterval(10*time.Second).
		SetMaxReconnectInterval(time.Minute).
		SetKeepAlive(30*time.Second).SetOrderMatters(false).
		SetWill(c.global("running"), "false", 1, true).
		SetOnConnectHandler(c.onConnect).
		SetConnectionLostHandler(func(_ paho.Client, err error) { c.log.Warn("mqtt connection lost", "err", err) })
	if tc != nil {
		o.SetTLSConfig(tc)
	}
	c.cli = paho.NewClient(o)
	c.eng.OnNodes(c.onNodes)
	c.eng.OnValue(func(en *engine.Entry, changed bool) {
		if changed {
			c.publishValue(en)
		}
	})
	c.eng.Bus().OnState(func(up bool) { c.pub(c.global("signal"), strconv.FormatBool(up), true) })
	c.cli.Connect() // retries in background
	go c.loop()
	return nil
}

// Stop publishes running=false and disconnects.
func (c *Client) Stop() {
	if c.cli != nil && c.cli.IsConnected() {
		c.cli.Publish(c.global("running"), 1, true, "false").WaitTimeout(2 * time.Second)
		c.cli.Disconnect(500)
	}
}

func (c *Client) pub(topic, payload string, retain bool) {
	if c.cli == nil || !c.cli.IsConnected() {
		return
	}
	c.cli.Publish(topic, c.opt.QoS, retain, payload)
}

func (c *Client) onConnect(cl paho.Client) {
	c.log.Info("mqtt connected", "broker", fmt.Sprintf("%s:%d", c.opt.Host, c.opt.Port), "prefix", c.prefix)
	c.pub(c.global("running"), "true", true)
	c.pub(c.global("version"), c.opt.Version, true)
	c.pub(c.global("signal"), strconv.FormatBool(c.eng.Bus().Up()), true)
	wild := varRe.ReplaceAllString(c.opt.Topic, "+")
	for _, suffix := range []string{"/get", "/set"} {
		cl.Subscribe(wild+suffix, 1, c.onRequest)
	}
	if c.opt.Hass {
		cl.Subscribe(c.opt.HassPrefix+"/status", 1, func(_ paho.Client, m paho.Message) {
			if string(m.Payload()) == "online" {
				c.log.Info("home assistant came online, republishing discovery")
				go func() { time.Sleep(2 * time.Second); c.publishAll(true) }()
			}
		})
	}
	go c.publishAll(c.opt.Hass)
}

func (c *Client) onNodes(nodes []*engine.Node) {
	m := map[string]*engine.Entry{}
	for _, n := range nodes {
		for _, en := range n.Entries {
			if !secret(en) {
				m[c.Topic(en)] = en
			}
		}
	}
	c.mu.Lock()
	c.byTopic, c.nodes = m, nodes
	c.mu.Unlock()
	go c.publishAll(c.opt.Hass)
}

func (c *Client) publishAll(discovery bool) {
	c.mu.RLock()
	nodes := c.nodes
	c.mu.RUnlock()
	scan := []map[string]any{}
	for _, n := range nodes {
		info := c.nodeInfo(n)
		scan = append(scan, info)
		b, _ := json.Marshal(info)
		c.pub(c.topicFor(n, n.Circuit, "_info"), string(b), true)
		if discovery {
			c.publishDiscovery(n)
		}
		for _, en := range n.Entries {
			if en.Snapshot().HasValue {
				c.publishValue(en)
			}
		}
	}
	if len(nodes) > 0 {
		b, _ := json.Marshal(scan)
		c.pub(c.global("scan"), string(b), true)
	}
}

func (c *Client) nodeInfo(n *engine.Node) map[string]any {
	return map[string]any{
		"unit": n.Unit, "circuit": n.Circuit, "product_id": fmt.Sprintf("0x%08X", n.ProductID),
		"product": n.ProductName, "rf_address": fmt.Sprintf("0x%08X", n.RFAddress), "file": n.File,
		"status": n.FileStatus, "comment": n.Comment, "messages": len(n.Entries),
	}
}

// Payload renders an entry value.
func (c *Client) Payload(en *engine.Entry) string {
	s := en.Snapshot()
	str := s.Value.String(en.Msg)
	if !c.opt.JSON {
		return str
	}
	obj := map[string]any{}
	switch {
	case !s.Value.Valid:
		obj["value"] = nil
	case s.Value.IsStr:
		obj["value"] = str
	default:
		f, _ := strconv.ParseFloat(str, 64)
		obj["value"] = f
	}
	if !s.LastRead.IsZero() {
		obj["read"] = s.LastRead.UTC().Format(time.RFC3339)
	}
	if s.HasStatus {
		obj["age"] = int(engine.StatusAge(s.Status).Seconds())
	}
	b, _ := json.Marshal(obj)
	return string(b)
}

func secret(en *engine.Entry) bool {
	flags, _ := en.Msg.HassFlags()
	return flags["secret"]
}

func (c *Client) publishValue(en *engine.Entry) {
	if secret(en) {
		return
	}
	c.pub(c.Topic(en), c.Payload(en), c.opt.Retain)
}

func (c *Client) onRequest(_ paho.Client, m paho.Message) {
	topic := m.Topic()
	var base, op string
	switch {
	case strings.HasSuffix(topic, "/get"):
		base, op = strings.TrimSuffix(topic, "/get"), "get"
	case strings.HasSuffix(topic, "/set"):
		base, op = strings.TrimSuffix(topic, "/set"), "set"
	default:
		return
	}
	c.mu.RLock()
	en := c.byTopic[base]
	c.mu.RUnlock()
	if en == nil {
		c.log.Debug("request for unknown topic", "topic", topic)
		return
	}
	var err error
	if op == "get" {
		_, err = c.eng.Read(en, true)
	} else {
		payload := strings.TrimSpace(string(m.Payload()))
		if c.opt.JSON && strings.HasPrefix(payload, "{") {
			var obj map[string]any
			if json.Unmarshal([]byte(payload), &obj) == nil {
				payload = fmt.Sprint(obj["value"])
			}
		}
		c.log.Info("mqtt set", "entry", en.Key(), "value", payload)
		_, err = c.eng.Write(en, payload)
	}
	if err != nil {
		c.log.Warn("mqtt "+op+" failed", "entry", en.Key(), "err", err)
		c.pub(base+"/error", err.Error(), false)
		return
	}
	c.publishValue(en) // always answer, even if unchanged
}

func (c *Client) loop() {
	rep := time.NewTicker(c.opt.Republish)
	up := time.NewTicker(time.Minute)
	for {
		select {
		case <-rep.C:
			c.publishAll(false)
		case <-up.C:
			c.pub(c.global("uptime"), strconv.Itoa(int(time.Since(c.start).Seconds())), true)
		}
	}
}
