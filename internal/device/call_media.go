package device

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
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
	readBuf    []byte
	aligner    pcmAligner
	writeMu    sync.Mutex
	closeOnce  sync.Once
	closedCh   chan struct{}
	onClose    func()
	pcmEnabled bool
}

// pcmAligner repairs 16-bit sample boundary shifts on USB NMEA PCM streams
// when the modem occasionally emits an odd byte count, turning speech into
// loud static noise.
type pcmAligner struct {
	misses    int
	realigned int
}

const (
	pcmAlignMinRMS  = 1000.0
	pcmAlignBadAt   = 0.7
	pcmAlignGoodAt  = 0.45
	pcmAlignConfirm = 3
)

func (a *pcmAligner) check(p []byte) bool {
	if len(p) < cellularPCMFrameBytes+1 {
		return false
	}
	now, rms := pcmRoughness(p[:cellularPCMFrameBytes])
	later, _ := pcmRoughness(p[1 : cellularPCMFrameBytes+1])
	if rms < pcmAlignMinRMS || now <= pcmAlignBadAt || later >= pcmAlignGoodAt {
		a.misses = 0
		return false
	}
	a.misses++
	if a.misses < pcmAlignConfirm {
		return false
	}
	a.misses = 0
	a.realigned++
	return true
}

func pcmRoughness(frame []byte) (ratio, rms float64) {
	n := len(frame) / 2
	if n < 2 {
		return 0, 0
	}
	var sum, steps float64
	prev := 0.0
	for i := 0; i < n; i++ {
		v := float64(int16(uint16(frame[2*i]) | uint16(frame[2*i+1])<<8))
		sum += v * v
		if i > 0 {
			steps += math.Abs(v - prev)
		}
		prev = v
	}
	rms = math.Sqrt(sum / float64(n))
	if rms == 0 {
		return 0, 0
	}
	return steps / float64(n-1) / rms, rms
}

var (
	activeCallMediaMu sync.Mutex
	activeCallMedia   = map[string]*cellularCallMedia{}
)

// PrepareCellularCallAudio pre-configures Quectel USB audio settings and
// enables AT+QPCMV=1,0 before ATA/ATD establishes a call. Quectel EC20
// requires QPCMV to be active prior to call connect so VoLTE/cellular DSP
// downlink routes cleanly to the USB NMEA port instead of emitting silence.
func (manager *Manager) PrepareCellularCallAudio(ctx context.Context, id string) {
	if manager == nil {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	state, err := manager.lookup(id)
	if err != nil {
		return
	}
	candidate := manager.candidateFor(state)
	if candidate.HardwareKind == "pcsc" || modem.ChipsetForCandidate(candidate) == modem.ChipsetZXIC || findNMEAPortPath(candidate) == "" {
		return
	}
	configureCellularUSBAudio(ctx, func(execCtx context.Context, cmd string) error {
		_, err := manager.ExecuteAT(execCtx, id, cmd)
		return err
	})
	if resp, qErr := manager.ExecuteAT(ctx, id, "AT+QPCMV?"); qErr == nil &&
		strings.Contains(strings.ToUpper(resp.Text()), "+QPCMV: 1,0") {
		return
	}
	_, _ = manager.ExecuteAT(ctx, id, "AT+QPCMV=1,0")
}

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
		configureCellularUSBAudio(ctx, func(execCtx context.Context, cmd string) error {
			_, err := manager.ExecuteAT(execCtx, id, cmd)
			return err
		})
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

var cellularUSBAudioInitCommands = []string{
	`AT+QGPSCFG="outport","none"`,
	"AT+QSIDET=0",
	"AT+QMIC=0,0",
}

// configureCellularUSBAudio applies best-effort Quectel AT settings before
// opening the USB NMEA PCM port: silence GPS output on usbnmea, disable
// sidetone, and zero the analog microphone gain to prevent RF/USB hum.
func configureCellularUSBAudio(ctx context.Context, exec func(context.Context, string) error) {
	if exec == nil {
		return
	}
	for _, cmd := range cellularUSBAudioInitCommands {
		_ = exec(ctx, cmd)
	}
}

func (m *cellularCallMedia) ReadPCM(ctx context.Context) ([]int16, error) {
	tmp := make([]byte, 1024)
	for {
		for len(m.readBuf) < cellularPCMFrameBytes+1 {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-m.closedCh:
				return nil, io.EOF
			default:
			}
			n, err := m.port.Read(tmp)
			if n > 0 {
				m.readBuf = append(m.readBuf, tmp[:n]...)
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
		if m.aligner.check(m.readBuf) {
			m.readBuf = append(m.readBuf[:0], m.readBuf[1:]...)
			continue
		}
		break
	}
	samples := make([]int16, cellularPCMFrameSamples)
	for i := range samples {
		samples[i] = int16(binary.LittleEndian.Uint16(m.readBuf[i*2:]))
	}
	rem := copy(m.readBuf, m.readBuf[cellularPCMFrameBytes:])
	m.readBuf = m.readBuf[:rem]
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
