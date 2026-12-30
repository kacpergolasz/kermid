package bus

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"time"
)

type tcpTransport struct {
	conn net.Conn
	tid  uint16
}

func openTCP(addr string, timeout time.Duration) (transport, error) {
	c, err := net.DialTimeout("tcp", addr, timeout+2*time.Second)
	if err != nil {
		return nil, err
	}
	if tc, ok := c.(*net.TCPConn); ok {
		tc.SetKeepAlive(true)
		tc.SetKeepAlivePeriod(30 * time.Second)
		tc.SetNoDelay(true)
	}
	return &tcpTransport{conn: c}, nil
}

func (t *tcpTransport) request(unit byte, pdu []byte, timeout time.Duration) ([]byte, error) {
	t.tid++
	frame := make([]byte, 7, 7+len(pdu))
	binary.BigEndian.PutUint16(frame[0:], t.tid)
	binary.BigEndian.PutUint16(frame[4:], uint16(len(pdu)+1))
	frame[6] = unit
	frame = append(frame, pdu...)
	t.conn.SetDeadline(time.Now().Add(timeout))
	if _, err := t.conn.Write(frame); err != nil {
		return nil, err
	}
	for {
		hdr := make([]byte, 7)
		if _, err := io.ReadFull(t.conn, hdr); err != nil {
			return nil, mapNetErr(err)
		}
		ln := int(binary.BigEndian.Uint16(hdr[4:]))
		if ln < 2 || ln > 260 {
			return nil, fmt.Errorf("bad MBAP length %d", ln)
		}
		body := make([]byte, ln-1)
		if _, err := io.ReadFull(t.conn, body); err != nil {
			return nil, mapNetErr(err)
		}
		if binary.BigEndian.Uint16(hdr[0:]) == t.tid {
			return body, nil
		}
		// stale response from an earlier timed-out request: skip it
	}
}

func mapNetErr(err error) error {
	if errors.Is(err, os.ErrDeadlineExceeded) {
		return ErrTimeout
	}
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		return ErrTimeout
	}
	return err
}

func (t *tcpTransport) close() error { return t.conn.Close() }
