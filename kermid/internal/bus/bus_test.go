package bus

import (
	"testing"
	"time"

	"github.com/kacpergolasz/kermid/kermid/internal/mbserver"
	"github.com/kacpergolasz/kermid/kermid/internal/sim"
)

func startSim(t *testing.T) (*sim.Device, *Bus) {
	t.Helper()
	d := sim.D275()
	srv, err := mbserver.Listen("127.0.0.1:0", d.Handle, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { srv.Close() })
	b, err := New("tcp:"+srv.Addr(), Options{Gap: time.Millisecond, Timeout: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(b.Close)
	return d, b
}

func TestTCPReadWriteExceptions(t *testing.T) {
	d, b := startSim(t)
	regs, err := b.ReadHolding(2, 40011, 6)
	if err != nil || regs[0] != 22093 {
		t.Fatalf("read: %v %v", regs, err)
	}
	if _, err := b.ReadHolding(2, 41000, 1); !IsException(err, 5) {
		t.Errorf("want exception 5, got %v", err)
	}
	if _, err := b.ReadHolding(2, 40023, 1); !IsException(err, 2) {
		t.Errorf("want exception 2, got %v", err)
	}
	if _, err := b.ReadHolding(9, 40000, 1); !IsException(err, 10) {
		t.Errorf("want exception 10, got %v", err)
	}
	if err := b.WriteSingle(2, 42004, 30); err != nil || d.Get(2, 42004) != 30 {
		t.Errorf("write: %v", err)
	}
	if err := b.WriteMultiple(2, 42009, []uint16{1, 2}); err != nil || d.Get(2, 42010) != 2 {
		t.Errorf("write multiple: %v", err)
	}
	if !b.Up() {
		t.Error("bus should be up")
	}
}

func TestReconnectBackoff(t *testing.T) {
	b, _ := New("tcp:127.0.0.1:1", Options{Timeout: 200 * time.Millisecond})
	if _, err := b.ReadHolding(1, 40000, 1); err == nil {
		t.Fatal("expected error")
	}
	// second call inside the backoff window fails fast
	start := time.Now()
	_, err := b.ReadHolding(1, 40000, 1)
	if err == nil || time.Since(start) > 100*time.Millisecond {
		t.Errorf("expected fast backoff error, got %v after %v", err, time.Since(start))
	}
}

func TestRTUFraming(t *testing.T) {
	// read holding 40011 x6 on unit 2, as sent by the Python reference
	f := rtuFrame(2, []byte{3, 0x9C, 0x4B, 0, 6})
	if CRC16(f[:len(f)-2]) != uint16(f[len(f)-2])|uint16(f[len(f)-1])<<8 {
		t.Fatal("crc")
	}
	resp := rtuFrame(2, []byte{3, 4, 0x56, 0x4D, 0x44, 0x2D})
	if n := rtuExpected(resp[:3]); n != len(resp) {
		t.Errorf("expected len %d got %d", len(resp), n)
	}
	if pdu, err := rtuParse(2, resp); err != nil || pdu[0] != 3 {
		t.Errorf("parse: %v", err)
	}
	exc := rtuFrame(2, []byte{0x83, 5})
	if rtuExpected(exc[:2]) != 5 {
		t.Error("exception length")
	}
	bad := append([]byte(nil), resp...)
	bad[3] ^= 1
	if _, err := rtuParse(2, bad); err == nil {
		t.Error("crc error not detected")
	}
	if _, err := parseSerial("19200,8X1"); err == nil {
		t.Error("bad parity accepted")
	}
	if p, err := parseSerial("9600,7O2"); err != nil || p.Parity != 'O' || p.StopBits != 2 || p.DataBits != 7 {
		t.Errorf("parse serial: %+v %v", p, err)
	}
}
