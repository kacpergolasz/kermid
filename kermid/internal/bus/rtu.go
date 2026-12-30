package bus

import (
	"encoding/binary"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// serialParams is a parsed "19200,8E1".
type serialParams struct {
	Baud     int
	DataBits int
	Parity   byte // 'N', 'E', 'O'
	StopBits int
}

func parseSerial(s string) (serialParams, error) {
	var p serialParams
	baud, frame, ok := strings.Cut(strings.ReplaceAll(s, " ", ""), ",")
	if !ok {
		frame = "8E1"
	}
	b, err := strconv.Atoi(baud)
	if err != nil {
		return p, fmt.Errorf("bad serial settings %q (want e.g. 19200,8E1)", s)
	}
	frame = strings.ToUpper(frame)
	if len(frame) != 3 || frame[0] < '5' || frame[0] > '8' || !strings.ContainsRune("NEO", rune(frame[1])) || (frame[2] != '1' && frame[2] != '2') {
		return p, fmt.Errorf("bad serial frame %q (want e.g. 8E1)", frame)
	}
	return serialParams{Baud: b, DataBits: int(frame[0] - '0'), Parity: frame[1], StopBits: int(frame[2] - '0')}, nil
}

// resolveDevice expands a glob such as /dev/serial/by-id/usb-Honeywell_Modbus_*-if00.
func resolveDevice(dev string) (string, error) {
	if !strings.ContainsAny(dev, "*?[") {
		return dev, nil
	}
	m, err := filepath.Glob(dev)
	if err != nil {
		return "", err
	}
	if len(m) == 0 {
		return "", fmt.Errorf("no device matches %s", dev)
	}
	return m[0], nil
}

// CRC16 computes the Modbus RTU CRC.
func CRC16(data []byte) uint16 {
	crc := uint16(0xFFFF)
	for _, b := range data {
		crc ^= uint16(b)
		for i := 0; i < 8; i++ {
			if crc&1 != 0 {
				crc = crc>>1 ^ 0xA001
			} else {
				crc >>= 1
			}
		}
	}
	return crc
}

// rtuFrame builds unit+pdu+crc.
func rtuFrame(unit byte, pdu []byte) []byte {
	f := append([]byte{unit}, pdu...)
	return binary.LittleEndian.AppendUint16(f, CRC16(f))
}

// rtuExpected returns the full frame length once enough bytes are known,
// 0 if more bytes are needed to decide, or -1 if unknown (read until idle).
func rtuExpected(buf []byte) int {
	if len(buf) < 2 {
		return 0
	}
	fc := buf[1]
	switch {
	case fc&0x80 != 0:
		return 5
	case fc >= 1 && fc <= 4, fc == 23:
		if len(buf) < 3 {
			return 0
		}
		return 3 + int(buf[2]) + 2
	case fc == 5 || fc == 6 || fc == 15 || fc == 16:
		return 8
	}
	return -1
}

// rtuParse checks a response frame and returns its PDU.
func rtuParse(unit byte, frame []byte) ([]byte, error) {
	if len(frame) < 4 {
		return nil, fmt.Errorf("short RTU frame % x", frame)
	}
	n := len(frame)
	if CRC16(frame[:n-2]) != binary.LittleEndian.Uint16(frame[n-2:]) {
		return nil, fmt.Errorf("RTU CRC error % x", frame)
	}
	if frame[0] != unit {
		return nil, fmt.Errorf("RTU reply from unit %d, expected %d", frame[0], unit)
	}
	return frame[1 : n-2], nil
}

// serialPort is implemented per OS.
type serialPort interface {
	write([]byte) error
	// read returns available bytes, waiting at most ~100ms; 0 bytes is not an error
	read([]byte) (int, error)
	flush() error
	close() error
}

type rtuTransport struct {
	port serialPort
}

func openSerial(dev, settings string) (transport, error) {
	p, err := parseSerial(settings)
	if err != nil {
		return nil, err
	}
	path, err := resolveDevice(dev)
	if err != nil {
		return nil, err
	}
	port, err := openPort(path, p)
	if err != nil {
		return nil, err
	}
	return &rtuTransport{port: port}, nil
}

func (t *rtuTransport) request(unit byte, pdu []byte, timeout time.Duration) ([]byte, error) {
	t.port.flush()
	if err := t.port.write(rtuFrame(unit, pdu)); err != nil {
		return nil, err
	}
	deadline := time.Now().Add(timeout)
	var buf []byte
	chunk := make([]byte, 256)
	lastRx := time.Time{}
	for time.Now().Before(deadline) {
		n, err := t.port.read(chunk)
		if err != nil {
			return nil, err
		}
		if n > 0 {
			buf = append(buf, chunk[:n]...)
			lastRx = time.Now()
		}
		want := rtuExpected(buf)
		if want > 0 && len(buf) >= want {
			return rtuParse(unit, buf[:want])
		}
		if want < 0 && n == 0 && !lastRx.IsZero() && time.Since(lastRx) > 50*time.Millisecond {
			return rtuParse(unit, buf)
		}
		if len(buf) > 300 {
			return nil, fmt.Errorf("RTU garbage % x", buf[:16])
		}
	}
	if len(buf) > 0 {
		return nil, fmt.Errorf("%w (partial frame % x)", ErrTimeout, buf)
	}
	return nil, ErrTimeout
}

func (t *rtuTransport) close() error { return t.port.close() }
