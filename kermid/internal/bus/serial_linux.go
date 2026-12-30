//go:build linux

package bus

import (
	"fmt"

	"golang.org/x/sys/unix"
)

type linuxPort struct{ fd int }

var baudRates = map[int]uint32{
	1200: unix.B1200, 2400: unix.B2400, 4800: unix.B4800, 9600: unix.B9600,
	19200: unix.B19200, 38400: unix.B38400, 57600: unix.B57600, 115200: unix.B115200,
	230400: unix.B230400,
}

func openPort(path string, p serialParams) (serialPort, error) {
	speed, ok := baudRates[p.Baud]
	if !ok {
		return nil, fmt.Errorf("unsupported baud rate %d", p.Baud)
	}
	fd, err := unix.Open(path, unix.O_RDWR|unix.O_NOCTTY|unix.O_CLOEXEC, 0)
	if err != nil {
		if err == unix.EBUSY {
			return nil, fmt.Errorf("%s is in use by another process (a running kermid? use its command port: --device ctl:127.0.0.1:8888)", path)
		}
		return nil, err
	}
	// claim the port exclusively: a second opener gets EBUSY instead of
	// silently stealing response bytes
	if _, _, e := unix.Syscall(unix.SYS_IOCTL, uintptr(fd), uintptr(unix.TIOCEXCL), 0); e != 0 {
		unix.Close(fd)
		return nil, fmt.Errorf("TIOCEXCL: %w", e)
	}
	t, err := unix.IoctlGetTermios(fd, unix.TCGETS)
	if err != nil {
		unix.Close(fd)
		return nil, fmt.Errorf("%s is not a serial port: %w", path, err)
	}
	t.Iflag = 0
	t.Oflag = 0
	t.Lflag = 0
	csize := map[int]uint32{5: unix.CS5, 6: unix.CS6, 7: unix.CS7, 8: unix.CS8}[p.DataBits]
	t.Cflag = csize | unix.CREAD | unix.CLOCAL | speed
	switch p.Parity {
	case 'E':
		t.Cflag |= unix.PARENB
	case 'O':
		t.Cflag |= unix.PARENB | unix.PARODD
	}
	if p.StopBits == 2 {
		t.Cflag |= unix.CSTOPB
	}
	t.Ispeed = speed
	t.Ospeed = speed
	t.Cc[unix.VMIN] = 0
	t.Cc[unix.VTIME] = 1 // read() returns after 100 ms without data
	if err := unix.IoctlSetTermios(fd, unix.TCSETS, t); err != nil {
		unix.Close(fd)
		return nil, err
	}
	lp := &linuxPort{fd: fd}
	lp.flush()
	return lp, nil
}

func (l *linuxPort) write(b []byte) error {
	for len(b) > 0 {
		n, err := unix.Write(l.fd, b)
		if err != nil {
			if err == unix.EINTR {
				continue
			}
			return err
		}
		b = b[n:]
	}
	return nil
}

func (l *linuxPort) read(b []byte) (int, error) {
	for {
		n, err := unix.Read(l.fd, b)
		if err == unix.EINTR {
			continue
		}
		if err != nil {
			return 0, err
		}
		return n, nil
	}
}

func (l *linuxPort) flush() error { return unix.IoctlSetInt(l.fd, unix.TCFLSH, unix.TCIOFLUSH) }

func (l *linuxPort) close() error { return unix.Close(l.fd) }
