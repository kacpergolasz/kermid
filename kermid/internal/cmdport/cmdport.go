// Package cmdport implements kermid's line-based TCP command interface
// (the equivalent of ebusd's port 8888 / ebusctl). Each response ends with an
// empty line.
//
//	read [-f] [-c circuit] name        value (cached unless -f or stale)
//	write -c circuit name value        write, read back, print new value
//	find [-v] [-c circuit] [name]      list "circuit name = value"
//	info                               daemon, bus and node summary
//	scan                               rescan nodes (runs on the next poll pass)
//	scan result                        list discovered nodes
//	raw <unit> <hexpdu>                send a raw Modbus PDU, print the response PDU
//	help | quit
package cmdport

import (
	"bufio"
	"encoding/hex"
	"fmt"
	"log/slog"
	"net"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/kacpergolasz/kermid/kermid/internal/engine"
	"github.com/kacpergolasz/kermid/kermid/internal/mbserver"
)

// Server serves the command port.
type Server struct {
	eng     *engine.Engine
	version string
	log     *slog.Logger
	ln      net.Listener
	start   time.Time
	wg      sync.WaitGroup
}

// Listen starts the command port.
func Listen(addr string, eng *engine.Engine, version string, log *slog.Logger) (*Server, error) {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, err
	}
	s := &Server{eng: eng, version: version, log: log, ln: ln, start: time.Now()}
	s.wg.Add(1)
	go s.accept()
	return s, nil
}

// Addr returns the listen address.
func (s *Server) Addr() string { return s.ln.Addr().String() }

// Close stops the server.
func (s *Server) Close() { s.ln.Close(); s.wg.Wait() }

func (s *Server) accept() {
	defer s.wg.Done()
	for {
		c, err := s.ln.Accept()
		if err != nil {
			return
		}
		go s.serve(c)
	}
}

func (s *Server) serve(c net.Conn) {
	defer c.Close()
	sc := bufio.NewScanner(c)
	w := bufio.NewWriter(c)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		if line == "quit" || line == "q" {
			return
		}
		out := s.Exec(line)
		w.WriteString(strings.TrimRight(out, "\n") + "\n\n")
		w.Flush()
	}
}

// Exec runs one command and returns its output (without the final empty line).
func (s *Server) Exec(line string) string {
	args := strings.Fields(line)
	if len(args) == 0 {
		return ""
	}
	cmd, args := strings.ToLower(args[0]), args[1:]
	s.log.Debug("command", "cmd", line)
	switch cmd {
	case "r", "read":
		return s.read(args)
	case "w", "write":
		return s.write(args)
	case "f", "find":
		return s.find(args)
	case "i", "info":
		return s.info()
	case "scan":
		if len(args) > 0 && args[0] == "result" {
			return s.nodes()
		}
		s.eng.RequestScan()
		return "scan requested"
	case "raw":
		return s.raw(args)
	case "h", "help", "?":
		return strings.TrimSpace(helpText)
	}
	return "ERR: unknown command " + cmd + " (try help)"
}

const helpText = `
read [-f] [-c circuit] name      read a value (-f: force a bus read)
write -c circuit name value      write a value (needs --allow-write)
find [-v] [-c circuit] [name]    list values (-v: verbose)
info                             daemon, bus and node summary
scan | scan result               rescan nodes | list nodes
raw <unit> <hexpdu>              send a raw Modbus PDU (e.g. raw 2 039c4b0006)
quit
`

type opts struct {
	force, verbose bool
	circuit        string
	rest           []string
}

func parse(args []string) (opts, error) {
	var o opts
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "-f":
			o.force = true
		case "-v":
			o.verbose = true
		case "-c":
			if i+1 >= len(args) {
				return o, fmt.Errorf("-c needs a circuit")
			}
			o.circuit = args[i+1]
			i++
		default:
			o.rest = append(o.rest, args[i:]...)
			return o, nil
		}
	}
	return o, nil
}

func (s *Server) read(args []string) string {
	o, err := parse(args)
	if err != nil || len(o.rest) != 1 {
		return "ERR: usage: read [-f] [-c circuit] name"
	}
	en, err := s.eng.Lookup(o.circuit, o.rest[0])
	if err != nil {
		return "ERR: " + err.Error()
	}
	v, err := s.eng.Read(en, o.force)
	if err != nil {
		return "ERR: " + err.Error()
	}
	if !v.Valid {
		return "-"
	}
	return v.String(en.Msg)
}

func (s *Server) write(args []string) string {
	o, err := parse(args)
	if err != nil || len(o.rest) < 2 {
		return "ERR: usage: write -c circuit name value"
	}
	en, err := s.eng.Lookup(o.circuit, o.rest[0])
	if err != nil {
		return "ERR: " + err.Error()
	}
	v, err := s.eng.Write(en, strings.Join(o.rest[1:], " "))
	if err != nil {
		return "ERR: " + err.Error()
	}
	return v.String(en.Msg)
}

// FormatEntry renders one find line.
func FormatEntry(en *engine.Entry, verbose bool) string {
	sn := en.Snapshot()
	val := "-"
	switch {
	case sn.HasValue && sn.Value.Valid:
		val = sn.Value.String(en.Msg)
	case sn.Disabled != "":
		val = "(disabled: " + sn.Disabled + ")"
	case sn.LastErr != nil:
		val = "(" + sn.LastErr.Error() + ")"
	case !en.Msg.Readable():
		val = "(write-only)"
	}
	if en.Msg.UOM != "" && sn.HasValue && sn.Value.Valid && !sn.Value.IsStr {
		val += " " + en.Msg.UOM
	}
	line := fmt.Sprintf("%s %s = %s", en.Circuit, en.Msg.Name, val)
	if verbose {
		age := "never read"
		if !sn.LastRead.IsZero() {
			age = "read " + time.Since(sn.LastRead).Round(time.Second).String() + " ago"
		}
		line += fmt.Sprintf("  [unit %d addr %d %s %s poll %s %s", en.Node.Unit, en.Msg.Address,
			en.Msg.TypeName, en.Msg.Access, pollString(en), age)
		if sn.HasStatus {
			line += fmt.Sprintf(" status-age %s", engine.StatusAge(sn.Status))
		}
		if sn.Acks > 0 {
			line += fmt.Sprintf(" ack5 %d", sn.Acks)
		}
		line += "]"
		if en.Msg.Comment != "" {
			line += " " + en.Msg.Comment
		}
	}
	return line
}

func pollString(en *engine.Entry) string {
	switch p := en.Msg.Poll; {
	case p == -1:
		return "never"
	case p == -2:
		return "default"
	case p == 0:
		return "once"
	default:
		return p.String()
	}
}

func (s *Server) find(args []string) string {
	o, err := parse(args)
	if err != nil {
		return "ERR: " + err.Error()
	}
	name := ""
	if len(o.rest) > 0 {
		name = o.rest[0]
	}
	var lines []string
	for _, en := range s.eng.Find(o.circuit, name) {
		lines = append(lines, FormatEntry(en, o.verbose))
	}
	if len(lines) == 0 {
		return "ERR: nothing found"
	}
	return strings.Join(lines, "\n")
}

func (s *Server) nodes() string {
	var lines []string
	for _, n := range s.eng.Nodes() {
		file := n.File
		if file == "" {
			file = "(common block only: unsupported product)"
		}
		lines = append(lines, fmt.Sprintf("unit %d: %s product 0x%08X %s rf 0x%08X file %s status %s messages %d",
			n.Unit, n.Circuit, n.ProductID, n.ProductName, n.RFAddress, file, n.FileStatus, len(n.Entries)))
	}
	if len(lines) == 0 {
		return "no nodes (scan pending or failed)"
	}
	return strings.Join(lines, "\n")
}

func (s *Server) info() string {
	b := s.eng.Bus()
	st := b.Stats()
	o := s.eng.Options()
	lines := []string{
		"version: kermid " + s.version,
		"device: " + b.Device(),
		"signal: " + strconv.FormatBool(b.Up()),
		fmt.Sprintf("uptime: %s", time.Since(s.start).Round(time.Second)),
		fmt.Sprintf("requests: %d exceptions: %d timeouts: %d errors: %d reconnects: %d",
			st.Requests, st.Exceptions, st.Timeouts, st.Errors, st.Reconnects),
		fmt.Sprintf("writes: %s", writeMode(o)),
		"config: " + s.eng.Config().Dir,
	}
	ns := s.eng.Nodes()
	sort.Slice(ns, func(i, j int) bool { return ns[i].Unit < ns[j].Unit })
	lines = append(lines, fmt.Sprintf("nodes: %d", len(ns)))
	lines = append(lines, s.nodes())
	return strings.Join(lines, "\n")
}

func writeMode(o engine.Options) string {
	if !o.AllowWrite {
		return "disabled"
	}
	if len(o.WriteAllow) == 0 {
		return "enabled (all writable rows)"
	}
	return "enabled for " + strings.Join(o.WriteAllow, ",")
}

func (s *Server) raw(args []string) string {
	if len(args) != 2 {
		return "ERR: usage: raw <unit> <hexpdu>"
	}
	u, err := strconv.Atoi(args[0])
	if err != nil || u < 0 || u > 247 {
		return "ERR: bad unit"
	}
	pdu, err := hex.DecodeString(args[1])
	if err != nil || len(pdu) == 0 {
		return "ERR: bad hex PDU"
	}
	if mbserver.IsWrite(pdu[0]) {
		o := s.eng.Options()
		if !o.AllowWrite {
			return "ERR: " + engine.ErrWriteDisabled.Error()
		}
		// a raw write bypasses all CSV checks: with a --write-allow list it must be listed as "raw"
		if len(o.WriteAllow) > 0 && !contains(o.WriteAllow, "raw") {
			return "ERR: raw writes are not in --write-allow (add \"raw\" to allow them)"
		}
	}
	if mbserver.IsWrite(pdu[0]) {
		s.log.Warn("RAW WRITE", "unit", u, "pdu", args[1])
	}
	resp, err := s.eng.Bus().Raw(byte(u), pdu)
	if err != nil {
		return "ERR: " + err.Error()
	}
	return hex.EncodeToString(resp)
}

// Client sends one command to a running daemon and returns the response.
func Client(addr, command string, timeout time.Duration) (string, error) {
	c, err := net.DialTimeout("tcp", addr, timeout)
	if err != nil {
		return "", fmt.Errorf("cannot reach kermid at %s: %w", addr, err)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(timeout))
	if _, err := fmt.Fprintf(c, "%s\n", command); err != nil {
		return "", err
	}
	sc := bufio.NewScanner(c)
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	var lines []string
	for sc.Scan() {
		if sc.Text() == "" {
			break
		}
		lines = append(lines, sc.Text())
	}
	return strings.Join(lines, "\n"), sc.Err()
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}
