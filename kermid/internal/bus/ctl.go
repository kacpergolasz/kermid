package bus

import (
	"bufio"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"strings"
	"time"
)

// ctlTransport tunnels requests through a running kermid's command port
// ("raw <unit> <hexpdu>"), so tools can share the daemon's bus instead of
// opening the device a second time. Device syntax: ctl:host:port.
type ctlTransport struct {
	conn net.Conn
	rd   *bufio.Reader
}

func openCtl(addr string, timeout time.Duration) (transport, error) {
	c, err := net.DialTimeout("tcp", addr, timeout+2*time.Second)
	if err != nil {
		return nil, err
	}
	return &ctlTransport{conn: c, rd: bufio.NewReader(c)}, nil
}

func (t *ctlTransport) request(unit byte, pdu []byte, timeout time.Duration) ([]byte, error) {
	// the daemon applies its own timeout and retries; allow for them
	t.conn.SetDeadline(time.Now().Add(3*timeout + 2*time.Second))
	if _, err := fmt.Fprintf(t.conn, "raw %d %s\n", unit, hex.EncodeToString(pdu)); err != nil {
		return nil, err
	}
	var lines []string
	for {
		l, err := t.rd.ReadString('\n')
		if err != nil {
			return nil, mapNetErr(err)
		}
		l = strings.TrimRight(l, "\r\n")
		if l == "" {
			break
		}
		lines = append(lines, l)
	}
	resp := strings.Join(lines, " ")
	if strings.HasPrefix(resp, "ERR: ") {
		msg := strings.TrimPrefix(resp, "ERR: ")
		if strings.Contains(msg, "timeout") {
			return nil, ErrTimeout
		}
		return nil, errors.New("daemon: " + msg)
	}
	b, err := hex.DecodeString(resp)
	if err != nil || len(b) == 0 {
		return nil, fmt.Errorf("bad response from daemon: %q", resp)
	}
	return b, nil
}

func (t *ctlTransport) close() error { return t.conn.Close() }
