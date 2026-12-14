package device

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	"go.bug.st/serial"

	"vocat/internal/modem"
)

const (
	// 320 samples @ 8 kHz = 40 ms per frame (640 bytes of signed 16-bit LE PCM).
	cellularPCMFrameSamples = 320
	cellularPCMFrameBytes   = cellularPCMFrameSamples * 2
)

// CallMediaSession is a bidirectional 8 kHz mono 16-bit signed PCM stream.
type CallMediaSession interface {
	ReadPCM(ctx context.Context) ([]int16, error)
	WritePCM(samples []int16) error
	Close() error
}

// CallMediaHandoff releases the underlying serial port without disabling modem
// PCM audio (AT+QPCMV=0), allowing another consumer (such as browser WebSocket
// audio) to seamlessly take over an active call.
type CallMediaHandoff interface {
	ClosePortOnly() error
}

type cellularCallMedia struct {
	manager    *Manager
	deviceID   string
	port       serial.Port
	writeMu    sync.Mutex
	closeOnce  sync.Once
	closedCh   chan struct{}
	onClose    func()
	pcmEnabled bool
}

var (
	activeCallMediaMu sync.Mutex
	activeCallMedia   = map[string]*cellularCallMedia{}
)

// OpenCellularCallMedia enables Quectel USB NMEA PCM audio (AT+QPCMV=1,0) and
// opens the device's NMEA serial port for bidirectional 8 kHz 16-bit LE PCM.
func (manager *Manager) OpenCellularCallMedia(ctx context.Context, id string) (CallMediaSession, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	state, err := manager.lookup(id)
	if err != nil {
		return nil, err
	}
	candidate := manager.candidateFor(state)
	if candidate.HardwareKind == "pcsc" || modem.ChipsetForCandidate(candidate) == modem.ChipsetZXIC {
		return nil, fmt.Errorf("%w: device does not support USB PCM call audio", ErrUnsupportedCapability)
	}
	nmeaPath := findNMEAPortPath(candidate)
	if nmeaPath == "" {
		return nil, fmt.Errorf("%w: no NMEA serial port available for USB PCM audio", ErrUnsupportedCapability)
	}

	// Close any stale session on this device before reopening the NMEA port.
	activeCallMediaMu.Lock()
	prev := activeCallMedia[id]
	activeCallMediaMu.Unlock()
	if prev != nil {
		_ = prev.closePortOnly()
	}

	qpcMVEnabled := false
	if resp, qErr := manager.ExecuteAT(ctx, id, "AT+QPCMV?"); qErr == nil &&
		strings.Contains(strings.ToUpper(resp.Text()), "+QPCMV: 1,0") {
		qpcMVEnabled = true
	}
	if !qpcMVEnabled {
		if _, err := manager.ExecuteAT(ctx, id, "AT+QPCMV=1,0"); err != nil {
			return nil, fmt.Errorf("enable USB NMEA PCM audio (AT+QPCMV=1,0): %w", err)
		}
	}

	port, err := serial.Open(nmeaPath, &serial.Mode{
		BaudRate: 115200,
		DataBits: 8,
		Parity:   serial.NoParity,
		StopBits: serial.OneStopBit,
	})
	if err != nil {
		_, _ = manager.ExecuteAT(context.Background(), id, "AT+QPCMV=0")
		return nil, fmt.Errorf("open NMEA PCM audio port %s: %w", nmeaPath, err)
	}
	_ = port.SetReadTimeout(100 * time.Millisecond)
	_ = port.ResetInputBuffer()
	_ = port.ResetOutputBuffer()

	session := &cellularCallMedia{
		manager:    manager,
		deviceID:   id,
		port:       port,
		closedCh:   make(chan struct{}),
		pcmEnabled: true,
	}
	session.onClose = func() {
		activeCallMediaMu.Lock()
		if activeCallMedia[id] == session {
			delete(activeCallMedia, id)
		}
		activeCallMediaMu.Unlock()
	}
	activeCallMediaMu.Lock()
	activeCallMedia[id] = session
	activeCallMediaMu.Unlock()
	return session, nil
}

func findNMEAPortPath(candidate modem.Candidate) string {
	for _, port := range candidate.Ports {
		if port.Role == modem.PortRoleNMEA && port.Path != "" {
			return port.Path
		}
	}
	return ""
}

func (m *cellularCallMedia) ReadPCM(ctx context.Context) ([]int16, error) {
	buf := make([]byte, cellularPCMFrameBytes)
	offset := 0
	for offset < len(buf) {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-m.closedCh:
			return nil, io.EOF
		default:
		}
		n, err := m.port.Read(buf[offset:])
		if n > 0 {
			offset += n
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				return nil, io.EOF
			}
			select {
			case <-m.closedCh:
				return nil, io.EOF
			case <-ctx.Done():
				return nil, ctx.Err()
			default:
				return nil, err
			}
		}
	}
	samples := make([]int16, cellularPCMFrameSamples)
	for i := range samples {
		samples[i] = int16(binary.LittleEndian.Uint16(buf[i*2:]))
	}
	return samples, nil
}

func (m *cellularCallMedia) WritePCM(samples []int16) error {
	if len(samples) == 0 {
		return nil
	}
	select {
	case <-m.closedCh:
		return io.ErrClosedPipe
	default:
	}
	buf := make([]byte, len(samples)*2)
	for i, s := range samples {
		binary.LittleEndian.PutUint16(buf[i*2:], uint16(s))
	}
	m.writeMu.Lock()
	defer m.writeMu.Unlock()
	written := 0
	for written < len(buf) {
		n, err := m.port.Write(buf[written:])
		if n > 0 {
			written += n
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// ClosePortOnly releases the NMEA serial port without sending AT+QPCMV=0.
func (m *cellularCallMedia) ClosePortOnly() error {
	return m.closePortOnly()
}

func (m *cellularCallMedia) closePortOnly() error {
	var closeErr error
	m.closeOnce.Do(func() {
		close(m.closedCh)
		if m.port != nil {
			closeErr = m.port.Close()
		}
		if m.onClose != nil {
			m.onClose()
		}
	})
	return closeErr
}

func (m *cellularCallMedia) Close() error {
	var closeErr error
	m.closeOnce.Do(func() {
		close(m.closedCh)
		if m.port != nil {
			closeErr = m.port.Close()
		}
		if m.pcmEnabled && m.manager != nil {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			_, _ = m.manager.ExecuteAT(ctx, m.deviceID, "AT+QPCMV=0")
			cancel()
		}
		if m.onClose != nil {
			m.onClose()
		}
	})
	return closeErr
}
