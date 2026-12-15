//go:build !linux

package device

import (
	"time"

	"go.bug.st/serial"
)

func openNMEAPCMPort(nmeaPath string) (pcmSerialPort, error) {
	port, err := serial.Open(nmeaPath, &serial.Mode{
		BaudRate: 115200,
		DataBits: 8,
		Parity:   serial.NoParity,
		StopBits: serial.OneStopBit,
	})
	if err != nil {
		return nil, err
	}
	_ = port.SetReadTimeout(100 * time.Millisecond)
	_ = port.ResetInputBuffer()
	_ = port.ResetOutputBuffer()
	return port, nil
}
