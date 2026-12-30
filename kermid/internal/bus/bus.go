// Package bus provides a serialized Modbus master over RTU (serial) or TCP.
//
// All requests go through one Bus, one at a time, with a minimum gap between
// them. Lost connections are reopened lazily with exponential backoff.
package bus

import (
	"encoding/binary"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"
)

// Exception is a Modbus exception response.
type Exception struct {
	FC   byte
	Code byte
}

var exceptionNames = map[byte]string{
	1: "illegal function", 2: "illegal data address", 3: "illegal data value",
	4: "server device failure", 5: "acknowledge (no value yet)", 6: "server device busy",
	8: "memory parity error", 10: "gateway path unavailable (no such node)",
	11: "gateway target failed to respond",
}

func (e *Exception) Error() string {
	if n, ok := exceptionNames[e.Code]; ok {
		return fmt.Sprintf("exception %d: %s", e.Code, n)
	}
	return fmt.Sprintf("exception %d", e.Code)
}

// IsException reports whether err is a Modbus exception with one of the given codes
// (any code if none given).
func IsException(err error, codes ...byte) bool {
	var e *Exception
	if !errors.As(err, &e) {
		return false
	}
	if len(codes) == 0 {
		return true
	}
	for _, c := range codes {
		if e.Code == c {
			return true
		}
	}
	return false
}

// ErrTimeout is returned when no (complete) response arrived in time.
var ErrTimeout = errors.New("timeout")

// transport sends one request PDU and returns the response PDU (which may be an exception PDU).
type transport interface {
	request(unit byte, pdu []byte, timeout time.Duration) ([]byte, error)
	close() error
}

// Options configure a Bus.
type Options struct {
	Serial  string        // "19200,8E1" for RTU devices
	Gap     time.Duration // minimum pause between requests
	Timeout time.Duration // per request
	Retries int           // extra attempts after timeouts / I/O errors
	Log     *slog.Logger
}

// Stats are cumulative counters.
type Stats struct {
	Requests, Exceptions, Timeouts, Errors, Reconnects uint64
}

// Bus is a serialized Modbus master.
type Bus struct {
	device string
	opt    Options

	mu       sync.Mutex
	t        transport
	last     time.Time
	backoff  time.Duration
	nextOpen time.Time
	up       bool
	stats    Stats
	onState  func(up bool)
}

// New creates a Bus for device, which is a serial device path (globs allowed,
// resolved at each open), "tcp:host:port" (Modbus TCP) or "ctl:host:port"
// (a running kermid's command port). Nothing is opened yet.
func New(device string, opt Options) (*Bus, error) {
	if opt.Gap == 0 {
		opt.Gap = 30 * time.Millisecond
	}
	if opt.Timeout == 0 {
		opt.Timeout = 1500 * time.Millisecond
	}
	if opt.Serial == "" {
		opt.Serial = "19200,8E1"
	}
	if opt.Log == nil {
		opt.Log = slog.Default()
	}
	if !strings.HasPrefix(device, "tcp:") && !strings.HasPrefix(device, "ctl:") {
		if _, err := parseSerial(opt.Serial); err != nil {
			return nil, err
		}
	}
	return &Bus{device: device, opt: opt}, nil
}

// OnState registers a callback invoked when the connection goes up or down.
func (b *Bus) OnState(f func(up bool)) { b.mu.Lock(); b.onState = f; b.mu.Unlock() }

// Device returns the configured device string.
func (b *Bus) Device() string { return b.device }

// Up reports whether the transport is currently open and last request worked.
func (b *Bus) Up() bool { b.mu.Lock(); defer b.mu.Unlock(); return b.up }

// Stats returns a copy of the counters.
func (b *Bus) Stats() Stats { b.mu.Lock(); defer b.mu.Unlock(); return b.stats }

func (b *Bus) setUp(up bool) {
	if b.up != up {
		b.up = up
		if up {
			b.opt.Log.Info("bus up", "device", b.device)
		} else {
			b.opt.Log.Warn("bus down", "device", b.device)
		}
		if b.onState != nil {
			go b.onState(up)
		}
	}
}

func (b *Bus) open() error {
	if b.t != nil {
		return nil
	}
	if now := time.Now(); now.Before(b.nextOpen) {
		return fmt.Errorf("reconnect backoff (%s left)", b.nextOpen.Sub(now).Round(time.Second))
	}
	var t transport
	var err error
	switch {
	case strings.HasPrefix(b.device, "tcp:"):
		t, err = openTCP(strings.TrimPrefix(b.device, "tcp:"), b.opt.Timeout)
	case strings.HasPrefix(b.device, "ctl:"):
		t, err = openCtl(strings.TrimPrefix(b.device, "ctl:"), b.opt.Timeout)
	default:
		t, err = openSerial(b.device, b.opt.Serial)
	}
	if err != nil {
		if b.backoff == 0 {
			b.backoff = time.Second
		} else if b.backoff < time.Minute {
			b.backoff *= 2
		}
		b.nextOpen = time.Now().Add(b.backoff)
		b.setUp(false)
		return fmt.Errorf("open %s: %w", b.device, err)
	}
	b.t = t
	b.stats.Reconnects++
	b.opt.Log.Debug("transport opened", "device", b.device)
	return nil
}

func (b *Bus) drop() {
	if b.t != nil {
		b.t.close()
		b.t = nil
	}
}

// Close closes the transport.
func (b *Bus) Close() { b.mu.Lock(); b.drop(); b.mu.Unlock() }

// Raw sends a request PDU and returns the response PDU, exception responses included.
func (b *Bus) Raw(unit byte, pdu []byte) ([]byte, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	var lastErr error
	for attempt := 0; attempt <= b.opt.Retries; attempt++ {
		if err := b.open(); err != nil {
			return nil, err
		}
		if wait := b.opt.Gap - time.Since(b.last); wait > 0 {
			time.Sleep(wait)
		}
		b.stats.Requests++
		resp, err := b.t.request(unit, pdu, b.opt.Timeout)
		b.last = time.Now()
		if err == nil {
			b.backoff = 0
			b.setUp(true)
			if len(resp) >= 2 && resp[0]&0x80 != 0 {
				b.stats.Exceptions++
			}
			return resp, nil
		}
		lastErr = err
		if errors.Is(err, ErrTimeout) {
			b.stats.Timeouts++
		} else {
			b.stats.Errors++
		}
		b.opt.Log.Debug("request failed", "unit", unit, "fc", pdu[0], "attempt", attempt+1, "err", err)
		// I/O errors (and repeated timeouts) invalidate the transport
		if !errors.Is(err, ErrTimeout) || attempt == b.opt.Retries {
			b.drop()
		}
	}
	b.setUp(false)
	return nil, lastErr
}

// Do sends a request and converts exception responses to *Exception errors.
func (b *Bus) Do(unit byte, pdu []byte) ([]byte, error) {
	resp, err := b.Raw(unit, pdu)
	if err != nil {
		return nil, err
	}
	if len(resp) == 0 {
		return nil, errors.New("empty response")
	}
	if resp[0]&0x80 != 0 {
		code := byte(0)
		if len(resp) > 1 {
			code = resp[1]
		}
		return nil, &Exception{FC: resp[0] & 0x7F, Code: code}
	}
	if resp[0] != pdu[0] {
		return nil, fmt.Errorf("function code mismatch: sent %d got %d", pdu[0], resp[0])
	}
	return resp, nil
}

// ReadHolding reads count holding registers (FC03).
func (b *Bus) ReadHolding(unit byte, addr uint16, count int) ([]uint16, error) {
	if count < 1 || count > 125 {
		return nil, fmt.Errorf("bad register count %d", count)
	}
	pdu := []byte{3, 0, 0, 0, 0}
	binary.BigEndian.PutUint16(pdu[1:], addr)
	binary.BigEndian.PutUint16(pdu[3:], uint16(count))
	resp, err := b.Do(unit, pdu)
	if err != nil {
		return nil, err
	}
	if len(resp) < 2 || int(resp[1]) != 2*count || len(resp) < 2+2*count {
		return nil, fmt.Errorf("short FC03 response (%d bytes)", len(resp))
	}
	out := make([]uint16, count)
	for i := range out {
		out[i] = binary.BigEndian.Uint16(resp[2+2*i:])
	}
	return out, nil
}

// WriteSingle writes one register (FC06).
func (b *Bus) WriteSingle(unit byte, addr, value uint16) error {
	pdu := []byte{6, 0, 0, 0, 0}
	binary.BigEndian.PutUint16(pdu[1:], addr)
	binary.BigEndian.PutUint16(pdu[3:], value)
	resp, err := b.Do(unit, pdu)
	if err != nil {
		return err
	}
	if len(resp) < 5 || binary.BigEndian.Uint16(resp[1:]) != addr || binary.BigEndian.Uint16(resp[3:]) != value {
		return fmt.Errorf("FC06 echo mismatch")
	}
	return nil
}

// WriteMultiple writes registers (FC16).
func (b *Bus) WriteMultiple(unit byte, addr uint16, values []uint16) error {
	if len(values) < 1 || len(values) > 123 {
		return fmt.Errorf("bad register count %d", len(values))
	}
	pdu := make([]byte, 6, 6+2*len(values))
	pdu[0] = 16
	binary.BigEndian.PutUint16(pdu[1:], addr)
	binary.BigEndian.PutUint16(pdu[3:], uint16(len(values)))
	pdu[5] = byte(2 * len(values))
	for _, v := range values {
		pdu = binary.BigEndian.AppendUint16(pdu, v)
	}
	resp, err := b.Do(unit, pdu)
	if err != nil {
		return err
	}
	if len(resp) < 5 || binary.BigEndian.Uint16(resp[1:]) != addr {
		return fmt.Errorf("FC16 echo mismatch")
	}
	return nil
}

// Write writes values using FC06 for one register and FC16 otherwise.
func (b *Bus) Write(unit byte, addr uint16, values []uint16) error {
	if len(values) == 1 {
		return b.WriteSingle(unit, addr, values[0])
	}
	return b.WriteMultiple(unit, addr, values)
}
