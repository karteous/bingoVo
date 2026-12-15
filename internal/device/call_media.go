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
	"sync/atomic"
	"time"

	"vocat/internal/modem"
)

const (
	// 320 samples @ 8 kHz = 40 ms per frame (640 bytes of signed 16-bit LE PCM).
	cellularPCMFrameSamples = 320
	cellularPCMFrameBytes   = cellularPCMFrameSamples * 2

	cellularPCMStallTimeout     = 1500 * time.Millisecond
	cellularPCMMaxRecoveries    = 3
	cellularPCMMinWriteInterval = 32 * time.Millisecond
)

var errPCMWriteTimeout = errors.New("cellular PCM serial write timed out")

type pcmSerialPort interface {
	Read(p []byte) (int, error)
	Write(p []byte) (int, error)
	Close() error
}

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
	manager         *Manager
	deviceID        string
	nmeaPath        string
	portMu          sync.RWMutex
	port            pcmSerialPort
	readBuf         []byte
	aligner         pcmAligner
	writeMu          sync.Mutex
	minWriteInterval time.Duration
	lastWriteAt      time.Time
	writeStallSince  time.Time
	writeTimeouts    int
	writeOKLogged    bool
	closeOnce       sync.Once
	closedCh        chan struct{}
	onClose         func()
	pcmEnabled      bool
	recoverMu       sync.Mutex
	recovering      atomic.Bool
	recoveries      int
	stallTimeout    time.Duration
	recoverFn       func(context.Context, string) error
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
	if resp, qErr := manager.ExecuteAT(ctx, id, "AT+QPCMV?"); qErr == nil &&
		strings.Contains(strings.ToUpper(resp.Text()), "+QPCMV: 1,0") {
		return
	}
	configureCellularUSBAudio(ctx, func(execCtx context.Context, cmd string) error {
		_, err := manager.ExecuteAT(execCtx, id, cmd)
		return err
	})
	_, _ = manager.ExecuteAT(ctx, id, "AT+QPCMV=1,0")
	select {
	case <-ctx.Done():
	case <-time.After(50 * time.Millisecond):
	}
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

	port, err := openNMEAPCMPort(nmeaPath)
	if err != nil {
		return nil, fmt.Errorf("open NMEA PCM audio port %s: %w", nmeaPath, err)
	}

	session := &cellularCallMedia{
		manager:          manager,
		deviceID:         id,
		nmeaPath:         nmeaPath,
		port:             port,
		closedCh:         make(chan struct{}),
		pcmEnabled:       true,
		stallTimeout:     cellularPCMStallTimeout,
		minWriteInterval: cellularPCMMinWriteInterval,
	}
	session.recoverFn = session.recoverPCMStream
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

func (m *cellularCallMedia) currentPort() pcmSerialPort {
	m.portMu.RLock()
	p := m.port
	m.portMu.RUnlock()
	return p
}

func (m *cellularCallMedia) replacePort(next pcmSerialPort) pcmSerialPort {
	m.portMu.Lock()
	old := m.port
	m.port = next
	m.portMu.Unlock()
	return old
}

func (m *cellularCallMedia) recoverPCMStream(ctx context.Context, reason string) error {
	if m.manager == nil || m.nmeaPath == "" {
		return nil
	}
	select {
	case <-m.closedCh:
		return io.EOF
	default:
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}

	opCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	if resp, err := m.manager.ExecuteAT(opCtx, m.deviceID, "AT+CLCC"); err == nil && resp.OK() {
		if !hasActiveVoiceCLCC(resp.Text()) {
			return io.EOF
		}
	}

	qpcmvState := ""
	if resp, err := m.manager.ExecuteAT(opCtx, m.deviceID, "AT+QPCMV?"); err == nil {
		qpcmvState = strings.ReplaceAll(strings.TrimSpace(resp.Text()), "\n", " ")
	}
	if m.manager.logger != nil {
		m.manager.logger.Warn("cellular PCM stream stalled; reopening NMEA port to recover",
			"category", "call", "device_id", m.deviceID, "reason", reason, "attempt", m.recoveries, "qpcmv", qpcmvState)
	}

	if old := m.replacePort(nil); old != nil {
		_ = old.Close()
	}

	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-m.closedCh:
		return io.EOF
	case <-time.After(50 * time.Millisecond):
	}
	var err error
	if !strings.Contains(strings.ToUpper(qpcmvState), "+QPCMV: 1,0") {
		_, err = m.manager.ExecuteAT(opCtx, m.deviceID, "AT+QPCMV=1,0")
	}

	select {
	case <-m.closedCh:
		return io.EOF
	default:
	}

	newPort, openErr := openNMEAPCMPort(m.nmeaPath)
	if openErr != nil {
		if m.manager.logger != nil {
			m.manager.logger.Warn("reopen NMEA PCM port after stall failed",
				"category", "call", "device_id", m.deviceID, "reason", reason, "attempt", m.recoveries, "error", openErr)
		}
		return openErr
	}

	select {
	case <-m.closedCh:
		_ = newPort.Close()
		return io.EOF
	default:
		m.replacePort(newPort)
	}

	if m.manager.logger != nil {
		m.manager.logger.Info("cellular PCM stream recovered",
			"category", "call", "device_id", m.deviceID, "reason", reason, "attempt", m.recoveries, "qpcmv_err", err)
	}
	return nil
}

func (m *cellularCallMedia) triggerStallRecovery(ctx context.Context, reason string) {
	select {
	case <-m.closedCh:
		return
	case <-ctx.Done():
		return
	default:
	}
	m.recoverMu.Lock()
	if m.recoverFn == nil || m.recoveries >= cellularPCMMaxRecoveries {
		m.recoverMu.Unlock()
		return
	}
	m.recoveries++
	m.recovering.Store(true)
	recErr := m.recoverFn(ctx, reason)
	m.recovering.Store(false)
	m.recoverMu.Unlock()

	if errors.Is(recErr, io.EOF) {
		_ = m.closePortOnly()
	}
}

func (m *cellularCallMedia) ReadPCM(ctx context.Context) ([]int16, error) {
	tmp := make([]byte, 1024)
	stallTimeout := m.stallTimeout
	if stallTimeout <= 0 {
		stallTimeout = cellularPCMStallTimeout
	}
	stallTimer := time.AfterFunc(stallTimeout, func() {
		m.triggerStallRecovery(ctx, "read_stall")
	})
	defer stallTimer.Stop()

	for {
		for len(m.readBuf) < cellularPCMFrameBytes+1 {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-m.closedCh:
				return nil, io.EOF
			default:
			}
			port := m.currentPort()
			if port == nil {
				select {
				case <-ctx.Done():
					return nil, ctx.Err()
				case <-m.closedCh:
					return nil, io.EOF
				case <-time.After(20 * time.Millisecond):
				}
				continue
			}
			n, err := port.Read(tmp)
			if n > 0 {
				m.readBuf = append(m.readBuf, tmp[:n]...)
				stallTimer.Reset(stallTimeout)
			}
			if err != nil {
				if m.recovering.Load() || m.currentPort() != port {
					m.readBuf = m.readBuf[:0]
					m.aligner = pcmAligner{}
					for m.recovering.Load() {
						select {
						case <-ctx.Done():
							return nil, ctx.Err()
						case <-m.closedCh:
							return nil, io.EOF
						case <-time.After(20 * time.Millisecond):
						}
					}
					stallTimer.Reset(stallTimeout)
					continue
				}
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
	if m.minWriteInterval > 0 && !m.lastWriteAt.IsZero() {
		minInterval := m.minWriteInterval * time.Duration(len(samples)) / cellularPCMFrameSamples
		if wait := minInterval - time.Since(m.lastWriteAt); wait > 0 {
			timer := time.NewTimer(wait)
			select {
			case <-m.closedCh:
				timer.Stop()
				return io.ErrClosedPipe
			case <-timer.C:
			}
		}
	}
	port := m.currentPort()
	if port == nil {
		return nil
	}
	stallTimeout := m.stallTimeout
	if stallTimeout <= 0 {
		stallTimeout = cellularPCMStallTimeout
	}
	writeTimer := time.AfterFunc(stallTimeout, func() {
		m.triggerStallRecovery(context.Background(), "write_stall")
	})
	defer writeTimer.Stop()
	written := 0
	for written < len(buf) {
		n, err := port.Write(buf[written:])
		if n > 0 {
			written += n
			writeTimer.Reset(stallTimeout)
		}
		if err != nil {
			if m.recovering.Load() || m.currentPort() != port {
				m.writeStallSince = time.Time{}
				m.writeTimeouts = 0
				return nil
			}
			if errors.Is(err, errPCMWriteTimeout) {
				m.writeTimeouts++
				if m.writeStallSince.IsZero() {
					m.writeStallSince = time.Now()
				}
				elapsed := time.Since(m.writeStallSince)
				if m.manager != nil && m.manager.logger != nil && (m.writeTimeouts == 1 || m.writeTimeouts%20 == 0) {
					m.manager.logger.Warn("cellular PCM uplink write timed out; flushed TX buffer",
						"category", "call", "device_id", m.deviceID, "timeouts", m.writeTimeouts, "elapsed_ms", elapsed.Milliseconds())
				}
				if elapsed >= stallTimeout {
					m.writeStallSince = time.Time{}
					writeTimer.Stop()
					m.triggerStallRecovery(context.Background(), "write_stall")
				}
				m.lastWriteAt = time.Now()
				return nil
			}
			m.lastWriteAt = time.Now()
			return err
		}
	}
	m.lastWriteAt = time.Now()
	m.writeStallSince = time.Time{}
	m.writeTimeouts = 0
	if !m.writeOKLogged && m.manager != nil && m.manager.logger != nil {
		m.writeOKLogged = true
		m.manager.logger.Info("cellular PCM uplink stream active",
			"category", "call", "device_id", m.deviceID, "nmea_path", m.nmeaPath)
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
		if p := m.replacePort(nil); p != nil {
			closeErr = p.Close()
		}
		if m.onClose != nil {
			m.onClose()
		}
	})
	return closeErr
}

func hasActiveVoiceCLCC(text string) bool {
	for _, rawLine := range strings.Split(text, "\n") {
		line := strings.TrimSpace(rawLine)
		idx := strings.Index(strings.ToUpper(line), "+CLCC:")
		if idx < 0 {
			continue
		}
		fields := strings.Split(line[idx+len("+CLCC:"):], ",")
		if len(fields) >= 4 && strings.TrimSpace(fields[3]) == "0" {
			return true
		}
	}
	return false
}

func (m *cellularCallMedia) Close() error {
	return m.closePortOnly()
}
