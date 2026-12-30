// Package mbserver is a minimal Modbus TCP server: it frames MBAP requests and
// hands each PDU to a Handler. Used for the pass-through port and the simulator.
package mbserver

import (
	"encoding/binary"
	"io"
	"log/slog"
	"net"
	"sync"
)

// Handler answers one request PDU with a response PDU (exceptions included).
type Handler func(unit byte, pdu []byte) []byte

// Server serves a Handler on a listener.
type Server struct {
	ln      net.Listener
	handler Handler
	log     *slog.Logger
	wg      sync.WaitGroup
	mu      sync.Mutex
	conns   map[net.Conn]struct{}
}

// Listen starts serving on addr (e.g. ":5020").
func Listen(addr string, h Handler, log *slog.Logger) (*Server, error) {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, err
	}
	if log == nil {
		log = slog.Default()
	}
	s := &Server{ln: ln, handler: h, log: log, conns: map[net.Conn]struct{}{}}
	s.wg.Add(1)
	go s.accept()
	return s, nil
}

// Addr returns the listening address.
func (s *Server) Addr() string { return s.ln.Addr().String() }

// Close stops the server and drops all clients.
func (s *Server) Close() error {
	err := s.ln.Close()
	s.mu.Lock()
	for c := range s.conns {
		c.Close()
	}
	s.mu.Unlock()
	s.wg.Wait()
	return err
}

func (s *Server) accept() {
	defer s.wg.Done()
	for {
		c, err := s.ln.Accept()
		if err != nil {
			return
		}
		s.mu.Lock()
		s.conns[c] = struct{}{}
		s.mu.Unlock()
		s.wg.Add(1)
		go s.serve(c)
	}
}

func (s *Server) serve(c net.Conn) {
	defer s.wg.Done()
	defer func() {
		s.mu.Lock()
		delete(s.conns, c)
		s.mu.Unlock()
		c.Close()
	}()
	s.log.Debug("modbus client connected", "peer", c.RemoteAddr())
	for {
		hdr := make([]byte, 7)
		if _, err := io.ReadFull(c, hdr); err != nil {
			return
		}
		ln := int(binary.BigEndian.Uint16(hdr[4:]))
		if ln < 2 || ln > 260 {
			return
		}
		pdu := make([]byte, ln-1)
		if _, err := io.ReadFull(c, pdu); err != nil {
			return
		}
		resp := s.handler(hdr[6], pdu)
		out := make([]byte, 7, 7+len(resp))
		copy(out, hdr[:4])
		binary.BigEndian.PutUint16(out[4:], uint16(len(resp)+1))
		out[6] = hdr[6]
		out = append(out, resp...)
		if _, err := c.Write(out); err != nil {
			return
		}
	}
}

// ExceptionPDU builds an exception response.
func ExceptionPDU(fc, code byte) []byte { return []byte{fc | 0x80, code} }

// IsWrite reports whether a function code modifies the device.
func IsWrite(fc byte) bool {
	switch fc {
	case 5, 6, 15, 16, 22, 23:
		return true
	}
	return false
}
