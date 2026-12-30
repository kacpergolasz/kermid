// Command kermid is an ebusd-style daemon for ventilation units behind an
// Airios RF bridge (Kermi/Vasco, Siber, ClimaRad, ...). It talks Modbus RTU
// (USB) or Modbus TCP to the bridge, takes device knowledge from CSV files,
// and publishes to MQTT with Home Assistant discovery.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/kacpergolasz/kermid/kermid/internal/bus"
	"github.com/kacpergolasz/kermid/kermid/internal/cmdport"
	"github.com/kacpergolasz/kermid/kermid/internal/config"
	"github.com/kacpergolasz/kermid/kermid/internal/engine"
	"github.com/kacpergolasz/kermid/kermid/internal/logx"
	"github.com/kacpergolasz/kermid/kermid/internal/mbserver"
	"github.com/kacpergolasz/kermid/kermid/internal/mqttio"
)

var version = "dev"

type flags struct {
	fs *flag.FlagSet
	// bus
	device, serial string
	gap, timeout   time.Duration
	retries        int
	// config / discovery
	configpath, scan, units, scanrange, unitconfig string
	// polling
	pollinterval, polldefault time.Duration
	maxblock                  int
	status                    bool
	// writes
	allowWrite bool
	writeAllow string
	// command port / passthrough
	port         int
	localhost    bool
	modbusListen string
	modbusRW     bool
	// mqtt
	mqtthost, mqttuser, mqttpass, mqttclientid, mqtttopic string
	mqttca, mqttcert, mqttkey, mqtthassprefix             string
	mqttport, mqttqos                                     int
	mqttinsecure, mqttretain, mqttjson, mqtthass          bool
	mqttrepublish                                         time.Duration
	// logging
	loglevel, logareas, logfile string
	logjson                     bool
	// scan subcommand
	unit, from, to int
	out            string
	all            bool
	full           bool
	dump           bool
}

func defineFlags(name string) *flags {
	f := &flags{fs: flag.NewFlagSet(name, flag.ContinueOnError)}
	fs := f.fs
	fs.StringVar(&f.device, "device", "/dev/ttyACM0", "serial device (glob allowed, e.g. /dev/serial/by-id/usb-Honeywell_Modbus_*) or tcp:host:port")
	fs.StringVar(&f.serial, "serial", "19200,8E1", "serial settings: baud,<databits><parity><stopbits>")
	fs.DurationVar(&f.gap, "gap", 30*time.Millisecond, "minimum pause between bus requests")
	fs.DurationVar(&f.timeout, "timeout", 1500*time.Millisecond, "response timeout per request")
	fs.IntVar(&f.retries, "retries", 1, "extra attempts after a timeout or I/O error")

	fs.StringVar(&f.configpath, "configpath", "/etc/kermid", "configuration directory (CSV files, products.csv, hass.cfg)")
	fs.StringVar(&f.scan, "scan", "auto", "node discovery: auto (identify --units, follow the bridge node list, else scan range), full (scan range), off (only --units)")
	fs.StringVar(&f.units, "units", "1", "comma list of Modbus units to identify first")
	fs.StringVar(&f.scanrange, "scanrange", "1-32", "unit range for full scans")
	fs.StringVar(&f.unitconfig, "unitconfig", "", "force files/circuits: unit=file[:circuit],... (e.g. 2=vasco/vmd-17rps01.csv:vent)")

	fs.DurationVar(&f.pollinterval, "pollinterval", time.Second, "scheduler resolution")
	fs.DurationVar(&f.polldefault, "polldefault", time.Minute, "poll period for rows with an empty poll column")
	fs.IntVar(&f.maxblock, "maxblock", 32, "maximum registers per block read (1 disables block reads)")
	fs.BoolVar(&f.status, "status", false, "also read Airios value status registers (+10000) and publish their age")

	fs.BoolVar(&f.allowWrite, "allow-write", false, "allow writes (MQTT /set, command port write/raw)")
	fs.StringVar(&f.writeAllow, "write-allow", "", "comma list of circuit.name globs that may be written (empty: all writable rows)")

	fs.IntVar(&f.port, "port", 8888, "command port (0 disables)")
	fs.BoolVar(&f.localhost, "localhost", true, "bind the command port to 127.0.0.1 only")
	fs.StringVar(&f.modbusListen, "modbus-listen", "", "serve a Modbus TCP pass-through on this address (e.g. :5020), read-only unless --modbus-listen-rw")
	fs.BoolVar(&f.modbusRW, "modbus-listen-rw", false, "allow write function codes on the pass-through (also needs --allow-write)")

	fs.StringVar(&f.mqtthost, "mqtthost", "", "MQTT broker host (empty disables MQTT)")
	fs.IntVar(&f.mqttport, "mqttport", 1883, "MQTT broker port")
	fs.StringVar(&f.mqttuser, "mqttuser", "", "MQTT user")
	fs.StringVar(&f.mqttpass, "mqttpass", "", "MQTT password")
	fs.StringVar(&f.mqttclientid, "mqttclientid", "", "MQTT client id (default kermid-<hostname>)")
	fs.StringVar(&f.mqttca, "mqttca", "", "CA file for MQTT over TLS")
	fs.StringVar(&f.mqttcert, "mqttcert", "", "client certificate for MQTT over TLS")
	fs.StringVar(&f.mqttkey, "mqttkey", "", "client key for MQTT over TLS")
	fs.BoolVar(&f.mqttinsecure, "mqttinsecure", false, "use TLS without verifying the broker certificate")
	fs.IntVar(&f.mqttqos, "mqttqos", 0, "MQTT QoS for published values (0-2)")
	fs.BoolVar(&f.mqttretain, "mqttretain", true, "retain published values")
	fs.BoolVar(&f.mqttjson, "mqttjson", false, "publish JSON {\"value\":...,\"read\":...} instead of plain values")
	fs.StringVar(&f.mqtttopic, "mqtttopic", "kermid/%circuit/%name", "topic template (%circuit %name %unit %product)")
	fs.BoolVar(&f.mqtthass, "mqtthass", true, "publish Home Assistant MQTT discovery")
	fs.StringVar(&f.mqtthassprefix, "mqtthassprefix", "homeassistant", "Home Assistant discovery prefix")
	fs.DurationVar(&f.mqttrepublish, "mqttrepublish", 10*time.Minute, "republish all values this often")

	fs.StringVar(&f.loglevel, "loglevel", "info", "debug, info, notice, error")
	fs.StringVar(&f.logareas, "logareas", "all", "areas logged at --loglevel: all or main,bus,engine,mqtt,cmd (others: warnings only)")
	fs.StringVar(&f.logfile, "logfile", "", "log file (default stderr)")
	fs.BoolVar(&f.logjson, "logjson", false, "log as JSON")

	if name == "scan" {
		fs.IntVar(&f.unit, "unit", 0, "unit to sweep (0: list nodes via the bridge node list)")
		fs.BoolVar(&f.full, "full", false, "without --unit: probe every unit in --scanrange instead of asking the bridge")
		fs.IntVar(&f.from, "from", 40000, "first register")
		fs.IntVar(&f.to, "to", 49999, "last register")
		fs.StringVar(&f.out, "out", "", "output file (default stdout)")
		fs.BoolVar(&f.all, "all", false, "also print exception 2 (illegal address) results")
	}
	if name == "identify" {
		fs.BoolVar(&f.dump, "dump", false, "also read and print every value once")
	}
	return f
}

// applyEnv sets flags that were not given on the command line from
// KERMID_<NAME> environment variables (dashes become underscores).
func (f *flags) applyEnv() error {
	set := map[string]bool{}
	f.fs.Visit(func(fl *flag.Flag) { set[fl.Name] = true })
	var err error
	f.fs.VisitAll(func(fl *flag.Flag) {
		if set[fl.Name] || err != nil {
			return
		}
		env := "KERMID_" + strings.ToUpper(strings.ReplaceAll(fl.Name, "-", "_"))
		if v, ok := os.LookupEnv(env); ok {
			if e := fl.Value.Set(v); e != nil {
				err = fmt.Errorf("%s: %w", env, e)
			}
		}
	})
	return err
}

const usage = `kermid %s: Modbus/MQTT daemon for Airios RF bridge ventilation units (Kermi/Vasco, Siber, ClimaRad, ...)

Usage:
  kermid [run] [options]           run the daemon (default)
  kermid identify [options]        find nodes and their config files, then exit (--dump: read all values)
  kermid scan [options]            list nodes (bridge node list; --full probes --scanrange),
                                   or sweep registers: --unit N --from A --to B [--out f.csv]
  kermid check [--configpath DIR]  validate configuration files
  kermid read [-f] [-c circuit] name | write -c circuit name value | find [-v] [-c c] [name]
         info | raw <unit> <hexpdu> | ctl "<command>"    talk to a running daemon (KERMID_CTL=host:port)
  kermid version

Every option can also be set as an environment variable KERMID_<OPTION>
(e.g. KERMID_MQTTHOST=broker). Run "kermid run -h" for all options.
`

func main() {
	args := os.Args[1:]
	cmd := "run"
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		cmd, args = args[0], args[1:]
	}
	var err error
	switch cmd {
	case "run", "daemon":
		err = runDaemon(args)
	case "identify":
		err = runIdentify(args)
	case "scan":
		err = runScan(args)
	case "check":
		err = runCheck(args)
	case "read", "write", "find", "info", "raw", "ctl":
		err = runClient(cmd, args)
	case "version":
		fmt.Println("kermid", version)
	case "help", "-h", "--help":
		fmt.Printf(usage, version)
	default:
		fmt.Fprintf(os.Stderr, usage, version)
		err = fmt.Errorf("unknown command %q", cmd)
	}
	if err != nil {
		if err != flag.ErrHelp {
			fmt.Fprintln(os.Stderr, "kermid:", err)
		}
		os.Exit(1)
	}
}

func parseFlags(name string, args []string) (*flags, error) {
	f := defineFlags(name)
	if err := f.fs.Parse(args); err != nil {
		return nil, err
	}
	if f.fs.NArg() > 0 {
		return nil, fmt.Errorf("unexpected argument %q", f.fs.Arg(0))
	}
	return f, f.applyEnv()
}

func (f *flags) logs() (*logx.Factory, error) {
	lvl, err := logx.ParseLevel(f.loglevel)
	if err != nil {
		return nil, err
	}
	var w io.Writer = os.Stderr
	if f.logfile != "" {
		fh, err := os.OpenFile(f.logfile, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o640)
		if err != nil {
			return nil, err
		}
		w = fh
	}
	return logx.New(w, lvl, f.logareas, f.logjson)
}

func parseUnitList(s string) ([]byte, error) {
	var out []byte
	for _, p := range strings.Split(s, ",") {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 || n > 247 {
			return nil, fmt.Errorf("bad unit %q", p)
		}
		out = append(out, byte(n))
	}
	return out, nil
}

func parseRange(s string) (byte, byte, error) {
	a, b, ok := strings.Cut(s, "-")
	if !ok {
		b = a
	}
	x, err1 := strconv.Atoi(strings.TrimSpace(a))
	y, err2 := strconv.Atoi(strings.TrimSpace(b))
	if err1 != nil || err2 != nil || x < 0 || y > 247 || x > y {
		return 0, 0, fmt.Errorf("bad range %q", s)
	}
	return byte(x), byte(y), nil
}

func parseUnitConfig(s string) (map[byte]engine.UnitOverride, error) {
	out := map[byte]engine.UnitOverride{}
	for _, p := range strings.Split(s, ",") {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		u, spec, ok := strings.Cut(p, "=")
		n, err := strconv.Atoi(u)
		if !ok || err != nil || n < 0 || n > 247 {
			return nil, fmt.Errorf("bad --unitconfig entry %q", p)
		}
		file, circuit, _ := strings.Cut(spec, ":")
		out[byte(n)] = engine.UnitOverride{File: file, Circuit: circuit}
	}
	return out, nil
}

// useDaemon switches a tool (scan, identify) to a running daemon's command
// port when --device was not given explicitly, so the tool does not fight
// the daemon for the serial port.
func (f *flags) useDaemon() {
	explicit := false
	f.fs.Visit(func(fl *flag.Flag) { explicit = explicit || fl.Name == "device" })
	if _, env := os.LookupEnv("KERMID_DEVICE"); explicit || env {
		return
	}
	addr := os.Getenv("KERMID_CTL")
	if addr == "" {
		addr = "127.0.0.1:8888"
	}
	if c, err := net.DialTimeout("tcp", addr, 500*time.Millisecond); err == nil {
		c.Close()
		f.device = "ctl:" + addr
		fmt.Fprintf(os.Stderr, "using the running kermid at %s (pass --device to open a device directly)\n", addr)
	}
}

// fatal reports whether a bus error means the device itself is unusable
// (as opposed to a Modbus exception or a single timeout).
func fatal(err error) bool {
	return err != nil && !errors.As(err, new(*bus.Exception)) && !errors.Is(err, bus.ErrTimeout)
}

func (f *flags) openBus(log *slog.Logger) (*bus.Bus, error) {
	return bus.New(f.device, bus.Options{Serial: f.serial, Gap: f.gap, Timeout: f.timeout, Retries: f.retries, Log: log})
}

func (f *flags) engine(lf *logx.Factory) (*engine.Engine, *bus.Bus, error) {
	cfg, err := config.Load(f.configpath)
	if err != nil {
		return nil, nil, err
	}
	b, err := f.openBus(lf.For("bus"))
	if err != nil {
		return nil, nil, err
	}
	units, err := parseUnitList(f.units)
	if err != nil {
		return nil, nil, err
	}
	lo, hi, err := parseRange(f.scanrange)
	if err != nil {
		return nil, nil, err
	}
	uc, err := parseUnitConfig(f.unitconfig)
	if err != nil {
		return nil, nil, err
	}
	switch f.scan {
	case "auto", "full", "off":
	default:
		return nil, nil, fmt.Errorf("--scan must be auto, full or off")
	}
	var allow []string
	for _, p := range strings.Split(f.writeAllow, ",") {
		if p = strings.TrimSpace(p); p != "" {
			allow = append(allow, p)
		}
	}
	e := engine.New(b, cfg, engine.Options{
		Tick: f.pollinterval, DefaultPoll: f.polldefault, MaxBlock: f.maxblock, Scan: f.scan,
		Units: units, ScanFrom: lo, ScanTo: hi, UnitConfig: uc, Status: f.status,
		AllowWrite: f.allowWrite, WriteAllow: allow, Log: lf.For("engine"),
	})
	return e, b, nil
}

func runDaemon(args []string) error {
	f, err := parseFlags("run", args)
	if err != nil {
		return err
	}
	lf, err := f.logs()
	if err != nil {
		return err
	}
	log := lf.For("main")
	eng, b, err := f.engine(lf)
	if err != nil {
		return err
	}
	defer b.Close()
	log.Info("starting kermid", "version", version, "device", f.device, "config", f.configpath, "writes", f.allowWrite)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	var mq *mqttio.Client
	if f.mqtthost != "" {
		if f.mqttqos < 0 || f.mqttqos > 2 {
			return fmt.Errorf("--mqttqos must be 0..2")
		}
		mq, err = mqttio.New(eng, mqttio.Options{
			Host: f.mqtthost, Port: f.mqttport, User: f.mqttuser, Pass: f.mqttpass, ClientID: f.mqttclientid,
			CA: f.mqttca, Cert: f.mqttcert, Key: f.mqttkey, Insecure: f.mqttinsecure,
			QoS: byte(f.mqttqos), Retain: f.mqttretain, JSON: f.mqttjson, Topic: f.mqtttopic,
			Republish: f.mqttrepublish, Hass: f.mqtthass, HassPrefix: f.mqtthassprefix,
			Version: version, Log: lf.For("mqtt"),
		})
		if err != nil {
			return err
		}
		if err := mq.Start(); err != nil {
			return err
		}
		defer mq.Stop()
	} else {
		log.Info("MQTT disabled (no --mqtthost)")
	}
	if f.port > 0 {
		host := ""
		if f.localhost {
			host = "127.0.0.1"
		}
		cp, err := cmdport.Listen(fmt.Sprintf("%s:%d", host, f.port), eng, version, lf.For("cmd"))
		if err != nil {
			return fmt.Errorf("command port: %w", err)
		}
		defer cp.Close()
		log.Info("command port listening", "addr", cp.Addr())
	}
	if f.modbusListen != "" {
		rw := f.modbusRW && f.allowWrite
		cmdLog := lf.For("cmd")
		srv, err := mbserver.Listen(f.modbusListen, func(unit byte, pdu []byte) []byte {
			if mbserver.IsWrite(pdu[0]) {
				if !rw {
					cmdLog.Warn("pass-through write blocked", "unit", unit, "fc", pdu[0])
					return mbserver.ExceptionPDU(pdu[0], 1)
				}
				cmdLog.Warn("PASS-THROUGH WRITE", "unit", unit, "pdu", fmt.Sprintf("%x", pdu))
			}
			resp, err := b.Raw(unit, pdu)
			if err != nil {
				return mbserver.ExceptionPDU(pdu[0], 11)
			}
			return resp
		}, cmdLog)
		if err != nil {
			return fmt.Errorf("modbus pass-through: %w", err)
		}
		defer srv.Close()
		log.Info("modbus pass-through listening", "addr", srv.Addr(), "writes", rw)
	}
	eng.Run(ctx)
	log.Info("stopping")
	return nil
}

func runIdentify(args []string) error {
	f, err := parseFlags("identify", args)
	if err != nil {
		return err
	}
	if !f.fs.Parsed() || f.loglevel == "info" {
		f.loglevel = "notice"
	}
	f.useDaemon()
	lf, err := f.logs()
	if err != nil {
		return err
	}
	eng, b, err := f.engine(lf)
	if err != nil {
		return err
	}
	defer b.Close()
	nodes, err := eng.Scan()
	if err != nil {
		return err
	}
	for _, n := range nodes {
		file := n.File
		if file == "" {
			file = "(none: unsupported product, common block only)"
		}
		fmt.Printf("unit %d  circuit %-8s  product 0x%08X  %-12s rf 0x%08X  file %s %s\n",
			n.Unit, n.Circuit, n.ProductID, n.ProductName, n.RFAddress, file, n.FileStatus)
	}
	if f.dump {
		for i := 0; i < 3; i++ { // a few passes so exception-5 rows get a second chance
			eng.PollOnce()
			if i < 2 {
				time.Sleep(2 * time.Second)
			}
		}
		for _, n := range nodes {
			fmt.Println()
			for _, en := range n.Entries {
				fmt.Println(cmdport.FormatEntry(en, true))
			}
		}
	}
	return nil
}

func runScan(args []string) error {
	f, err := parseFlags("scan", args)
	if err != nil {
		return err
	}
	f.loglevel = "error"
	f.useDaemon()
	if f.full && !strings.HasPrefix(f.device, "ctl:") {
		explicit := false
		f.fs.Visit(func(fl *flag.Flag) { explicit = explicit || fl.Name == "timeout" || fl.Name == "retries" })
		if !explicit {
			f.timeout, f.retries = 300*time.Millisecond, 0
		}
	}
	lf, err := f.logs()
	if err != nil {
		return err
	}
	b, err := f.openBus(lf.For("bus"))
	if err != nil {
		return err
	}
	defer b.Close()
	var out io.Writer = os.Stdout
	if f.out != "" {
		fh, err := os.Create(f.out)
		if err != nil {
			return err
		}
		defer fh.Close()
		out = fh
	}
	if f.unit == 0 {
		return scanUnits(f, b, out)
	}
	if f.from < 0 || f.to > 65535 || f.from > f.to {
		return fmt.Errorf("bad register range")
	}
	start := time.Now()
	for a := f.from; a <= f.to; a++ {
		r, err := b.ReadHolding(byte(f.unit), uint16(a), 1)
		var ex *bus.Exception
		if fatal(err) {
			return fmt.Errorf("register %d: %w", a, err)
		}
		switch {
		case err == nil:
			fmt.Fprintf(out, "%d,%d,%d\n", f.unit, a, r[0])
		case bus.IsException(err, 2) && !f.all:
		case asException(err, &ex):
			fmt.Fprintf(out, "%d,%d,EXC%d\n", f.unit, a, ex.Code)
		default:
			fmt.Fprintf(out, "%d,%d,ERR %v\n", f.unit, a, err)
		}
		if (a-f.from)%500 == 499 && f.out != "" {
			fmt.Fprintf(os.Stderr, "\rscan unit %d: %d/%d (%s)", f.unit, a-f.from+1, f.to-f.from+1, time.Since(start).Round(time.Second))
		}
	}
	if f.out != "" {
		fmt.Fprintln(os.Stderr)
	}
	return nil
}

// scanUnits lists nodes: via the bridge node list (43901+) of each --units
// entry, or with --full by probing every unit in --scanrange. Over USB the
// bridge does not answer for absent units, so a timeout means "no node".
func scanUnits(f *flags, b *bus.Bus, out io.Writer) error {
	ident := func(u byte) (bool, error) {
		r, err := b.ReadHolding(u, 40002, 2)
		switch {
		case err == nil:
		case bus.IsException(err, 10, 11), errors.Is(err, bus.ErrTimeout):
			return false, nil
		case fatal(err):
			return false, err
		default:
			fmt.Fprintf(out, "unit %d: %v\n", u, err)
			return false, nil
		}
		name := ""
		if n, err := b.ReadHolding(u, 40011, 6); err == nil {
			for _, w := range n {
				name += string([]byte{byte(w >> 8), byte(w)})
			}
		}
		fmt.Fprintf(out, "unit %d: product 0x%08X %s\n", u, uint32(r[1])<<16|uint32(r[0]), strings.Trim(name, "\x00 "))
		return true, nil
	}
	if f.full {
		lo, hi, err := parseRange(f.scanrange)
		if err != nil {
			return err
		}
		silent := 0
		for u := int(lo); u <= int(hi); u++ {
			ok, err := ident(byte(u))
			if err != nil {
				return err
			}
			if !ok {
				silent++
			}
		}
		fmt.Fprintf(os.Stderr, "%d unit(s) in %d-%d did not answer\n", silent, lo, hi)
		return nil
	}
	units, err := parseUnitList(f.units)
	if err != nil {
		return err
	}
	seen := map[byte]bool{}
	found := 0
	for _, u := range units {
		if seen[u] {
			continue
		}
		seen[u] = true
		ok, err := ident(u)
		if err != nil {
			return err
		}
		if !ok {
			continue
		}
		found++
		cnt, err := b.ReadHolding(u, 43901, 1)
		if err != nil || cnt[0] == 0 || cnt[0] > 32 {
			continue
		}
		for i := 0; i < int(cnt[0]); i++ {
			r, err := b.ReadHolding(u, 43902+uint16(i), 1)
			if err != nil || r[0] == 0 || r[0] > 247 || seen[byte(r[0])] {
				continue
			}
			seen[byte(r[0])] = true
			if ok, err := ident(byte(r[0])); err != nil {
				return err
			} else if ok {
				found++
			} else {
				fmt.Fprintf(out, "unit %d: listed by the bridge but not answering\n", r[0])
			}
		}
	}
	if found == 0 {
		return fmt.Errorf("no node answered at units %s (try --full)", f.units)
	}
	return nil
}

func asException(err error, ex **bus.Exception) bool {
	e, ok := err.(*bus.Exception)
	if ok {
		*ex = e
	}
	return ok
}

func runCheck(args []string) error {
	f, err := parseFlags("check", args)
	if err != nil {
		return err
	}
	cfg, err := config.Load(f.configpath)
	if err != nil {
		return err
	}
	files, err := cfg.AllFiles()
	if err != nil {
		return err
	}
	bad := 0
	fmt.Printf("config %s: %d named types, %d product mappings, %d hass rules\n", cfg.Dir, len(cfg.Types), len(cfg.Products), len(cfg.Hass))
	for _, file := range files {
		fl, err := cfg.LoadFile(file)
		if err != nil {
			fmt.Printf("  ERROR %v\n", err)
			bad++
			continue
		}
		rw := 0
		for _, m := range fl.Messages {
			if m.Writable() {
				rw++
			}
		}
		fmt.Printf("  ok    %-28s circuit %-8s messages %3d writable %3d status %s\n", file, fl.DefaultCircuit(), len(fl.Messages), rw, fl.Meta["status"])
	}
	var missing []string
	for _, p := range cfg.Products {
		if _, err := os.Stat(filepath.Join(cfg.Dir, p.File)); err != nil {
			missing = append(missing, p.File)
		}
	}
	sort.Strings(missing)
	for _, m := range missing {
		fmt.Printf("  ERROR products.csv references missing file %s\n", m)
		bad++
	}
	if bad > 0 {
		return fmt.Errorf("%d error(s)", bad)
	}
	return nil
}

func runClient(cmd string, args []string) error {
	addr := os.Getenv("KERMID_CTL")
	if addr == "" {
		addr = "127.0.0.1:8888"
	}
	line := cmd + " " + strings.Join(args, " ")
	if cmd == "ctl" {
		line = strings.Join(args, " ")
	}
	resp, err := cmdport.Client(addr, strings.TrimSpace(line), 30*time.Second)
	if err != nil {
		return err
	}
	fmt.Println(resp)
	if strings.HasPrefix(resp, "ERR") {
		os.Exit(2)
	}
	return nil
}
