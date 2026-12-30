// Package sim simulates an Airios RF bridge for tests and offline development:
// sparse holding registers per unit, exception 2 for undefined addresses,
// exception 5 for "no value yet" registers and exception 10 for absent units.
package sim

import (
	"bufio"
	"encoding/binary"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"

	"github.com/kacpergolasz/kermid/kermid/internal/mbserver"
)

// Device is a simulated bridge.
type Device struct {
	mu     sync.Mutex
	Regs   map[byte]map[uint16]uint16
	Ack    map[byte]map[uint16]bool // answer exception 5
	Writes []string                 // log of writes "unit:addr=value"
}

// New returns an empty simulator.
func New() *Device {
	return &Device{Regs: map[byte]map[uint16]uint16{}, Ack: map[byte]map[uint16]bool{}}
}

// Set defines registers starting at addr.
func (d *Device) Set(unit byte, addr uint16, values ...uint16) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.Regs[unit] == nil {
		d.Regs[unit] = map[uint16]uint16{}
	}
	for i, v := range values {
		d.Regs[unit][addr+uint16(i)] = v
	}
}

// SetAck marks registers that answer exception 5.
func (d *Device) SetAck(unit byte, addrs ...uint16) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.Ack[unit] == nil {
		d.Ack[unit] = map[uint16]bool{}
	}
	if d.Regs[unit] == nil {
		d.Regs[unit] = map[uint16]uint16{}
	}
	for _, a := range addrs {
		d.Ack[unit][a] = true
	}
}

// Get returns a register value.
func (d *Device) Get(unit byte, addr uint16) uint16 {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.Regs[unit][addr]
}

// LoadScan loads "unit,addr,value|EXCn" lines (the format of kermid scan).
func (d *Device) LoadScan(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		p := strings.Split(strings.TrimSpace(sc.Text()), ",")
		if len(p) != 3 {
			continue
		}
		u, err1 := strconv.Atoi(p[0])
		a, err2 := strconv.Atoi(p[1])
		if err1 != nil || err2 != nil {
			continue
		}
		if p[2] == "EXC5" {
			d.SetAck(byte(u), uint16(a))
		} else if v, err := strconv.Atoi(p[2]); err == nil {
			d.Set(byte(u), uint16(a), uint16(v))
		}
	}
	return sc.Err()
}

// Handle implements mbserver.Handler.
func (d *Device) Handle(unit byte, pdu []byte) []byte {
	d.mu.Lock()
	defer d.mu.Unlock()
	fc := pdu[0]
	regs, ok := d.Regs[unit]
	if !ok {
		return mbserver.ExceptionPDU(fc, 10)
	}
	switch fc {
	case 3:
		if len(pdu) < 5 {
			return mbserver.ExceptionPDU(fc, 3)
		}
		addr := binary.BigEndian.Uint16(pdu[1:])
		n := int(binary.BigEndian.Uint16(pdu[3:]))
		if n < 1 || n > 125 {
			return mbserver.ExceptionPDU(fc, 3)
		}
		out := []byte{3, byte(2 * n)}
		for i := 0; i < n; i++ {
			a := addr + uint16(i)
			if d.Ack[unit][a] {
				return mbserver.ExceptionPDU(fc, 5)
			}
			v, ok := regs[a]
			if !ok {
				return mbserver.ExceptionPDU(fc, 2)
			}
			out = binary.BigEndian.AppendUint16(out, v)
		}
		return out
	case 6:
		addr := binary.BigEndian.Uint16(pdu[1:])
		if _, ok := regs[addr]; !ok {
			return mbserver.ExceptionPDU(fc, 2)
		}
		v := binary.BigEndian.Uint16(pdu[3:])
		regs[addr] = v
		d.Writes = append(d.Writes, fmt.Sprintf("%d:%d=%d", unit, addr, v))
		return append([]byte(nil), pdu[:5]...)
	case 16:
		addr := binary.BigEndian.Uint16(pdu[1:])
		n := int(binary.BigEndian.Uint16(pdu[3:]))
		if len(pdu) < 6+2*n {
			return mbserver.ExceptionPDU(fc, 3)
		}
		for i := 0; i < n; i++ {
			if _, ok := regs[addr+uint16(i)]; !ok {
				return mbserver.ExceptionPDU(fc, 2)
			}
		}
		for i := 0; i < n; i++ {
			v := binary.BigEndian.Uint16(pdu[6+2*i:])
			regs[addr+uint16(i)] = v
			d.Writes = append(d.Writes, fmt.Sprintf("%d:%d=%d", unit, addr+uint16(i), v))
		}
		return append([]byte(nil), pdu[:5]...)
	}
	return mbserver.ExceptionPDU(fc, 1)
}

// D275 returns a simulator preloaded with the BRDG-02EM23 + VMD-17RPS01 values
// observed on 2026-12-01.
func D275() *Device {
	d := New()
	// bridge, unit 1
	d.Set(1, 40000, 4660, 120, 51272, 1, 65331, 102, 65278, 65535, 65535, 2023, 3846,
		16978, 17479, 11568, 12869, 19762, 13056, 0, 0, 0, 0)
	d.Set(1, 40023, 51272)
	d.Set(1, 40100, 0, 0, 65535, 0)
	d.Set(1, 41015, 48277, 27406, 48278, 27406, 3177, 0, 0, 0)
	d.Set(1, 41101, 102)
	d.Set(1, 41103, 3)
	d.Set(1, 42100, 3224, 0, 26815, 16244, 0, 0)
	d.Set(1, 43900, 0, 1, 2, 0)
	// ventilation unit, unit 2
	d.Set(2, 40000, 22136, 128, 51258, 1, 3865, 102, 65535, 65535, 65535, 65535, 65535,
		22093, 17453, 12599, 21072, 21296, 12544, 0, 0, 0, 0, 51258, 1)
	d.Set(2, 40100, 21, 0, 65535, 0, 0)
	d.Set(2, 40109, 65490)
	d.SetAck(2, 41000, 41002, 41500)
	d.Set(2, 41001, 0, 0, 24, 0, 39, 39, 41943, 16806, 26214, 16804, 55050, 16793,
		57672, 16658, 7864, 16721, 55050, 16793, 0, 0, 0, 0, 0)
	d.SetAck(2, 41002)
	d.Set(2, 42000, 215)
	d.Set(2, 42003, 30, 25, 45, 60, 235, 0, 0x4190, 0, 0xC040, 0, 0x4130, 365, 275, 20, 25, 70, 75)
	return d
}
