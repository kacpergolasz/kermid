//go:build !linux

package bus

import "errors"

func openPort(path string, p serialParams) (serialPort, error) {
	return nil, errors.New("serial devices are only supported on Linux; use tcp:host:port")
}
