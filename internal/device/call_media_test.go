package device

import (
	"bytes"
	"context"
	"errors"
	"io"
	"math"
	"reflect"
	"sync"
	"testing"
	"time"
)

func TestPCMAlignerRepairsOddByteShift(t *testing.T) {
	// Generate smooth 400 Hz sine wave at 8 kHz (16-bit LE PCM).
	totalSamples := cellularPCMFrameSamples * 5
	pcm := make([]byte, 0, totalSamples*2)
	for i := range totalSamples {
		v := int16(8000 * math.Sin(2*math.Pi*400*float64(i)/8000))
		pcm = append(pcm, byte(v), byte(uint16(v)>>8))
	}

	// Shift by 1 byte to simulate Quectel NMEA USB odd-byte glitch.
	shifted := append([]byte{0x00}, pcm...)

	var a pcmAligner
	realigned := false
	offset := 0
	for range 5 {
		if offset+cellularPCMFrameBytes+1 > len(shifted) {
			break
		}
		if a.check(shifted[offset : offset+cellularPCMFrameBytes+1]) {
			offset++ // drop 1 misaligned byte
			realigned = true
			break
		}
		offset += cellularPCMFrameBytes
	}
	if !realigned || a.realigned != 1 {
		t.Fatalf("expected pcmAligner to realign within 3 frames, realigned=%v count=%d", realigned, a.realigned)
	}
	ratio, rms := pcmRoughness(shifted[offset : offset+cellularPCMFrameBytes])
	if rms < 4000 || ratio >= pcmAlignGoodAt {
		t.Fatalf("expected smooth waveform after realignment, got ratio=%.3f rms=%.1f", ratio, rms)
	}
}

func TestConfigureCellularUSBAudio(t *testing.T) {
	var sent []string
	configureCellularUSBAudio(context.Background(), func(_ context.Context, cmd string) error {
		sent = append(sent, cmd)
		if cmd == "AT+QSIDET=0" {
			return errors.New("unsupported")
		}
		return nil
	})
	want := []string{
		`AT+QGPSCFG="outport","none"`,
		"AT+QSIDET=0",
		"AT+QMIC=0,0",
	}
	if !reflect.DeepEqual(sent, want) {
		t.Fatalf("commands = %v, want %v", sent, want)
	}
}

type fakeSerialPort struct {
	data   []byte
	offset int
	closed bool
}

func (f *fakeSerialPort) Read(p []byte) (int, error) {
	if f.offset >= len(f.data) {
		time.Sleep(5 * time.Millisecond)
		return 0, nil
	}
	n := copy(p, f.data[f.offset:])
	f.offset += n
	return n, nil
}
func (f *fakeSerialPort) Write(p []byte) (int, error) { return len(p), nil }
func (f *fakeSerialPort) Close() error                { f.closed = true; return nil }

func TestCellularCallMediaRecoversFromReadStall(t *testing.T) {
	stalledPort := &fakeSerialPort{}
	pcm := bytes.Repeat([]byte{0x34, 0x12}, cellularPCMFrameSamples+1)
	freshPort := &fakeSerialPort{data: pcm}

	m := &cellularCallMedia{
		deviceID:     "ec20",
		port:         stalledPort,
		closedCh:     make(chan struct{}),
		stallTimeout: 30 * time.Millisecond,
	}
	recovers := 0
	m.recoverFn = func(_ context.Context, reason string) error {
		if reason != "read_stall" {
			t.Errorf("recover reason = %q, want read_stall", reason)
		}
		recovers++
		if old := m.replacePort(freshPort); old != nil {
			_ = old.Close()
		}
		return nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	samples, err := m.ReadPCM(ctx)
	if err != nil {
		t.Fatalf("ReadPCM failed after stall recovery: %v", err)
	}
	if recovers != 1 {
		t.Fatalf("expected 1 recovery attempt, got %d", recovers)
	}
	if !stalledPort.closed {
		t.Fatal("expected stalled port to be closed on recovery")
	}
	if len(samples) != cellularPCMFrameSamples || samples[0] != 0x1234 {
		t.Fatalf("unexpected recovered samples: len=%d first=0x%x", len(samples), samples[0])
	}
}

type blockingSerialPort struct {
	closeOnce sync.Once
	closedCh  chan struct{}
}

func newBlockingSerialPort() *blockingSerialPort {
	return &blockingSerialPort{closedCh: make(chan struct{})}
}

func (b *blockingSerialPort) Read([]byte) (int, error) {
	<-b.closedCh
	return 0, io.ErrClosedPipe
}
func (b *blockingSerialPort) Write(p []byte) (int, error) {
	<-b.closedCh
	return 0, io.ErrClosedPipe
}
func (b *blockingSerialPort) Close() error {
	b.closeOnce.Do(func() { close(b.closedCh) })
	return nil
}

func TestCellularCallMediaRecoversFromBlockingReadStall(t *testing.T) {
	stalledPort := newBlockingSerialPort()
	pcm := bytes.Repeat([]byte{0x56, 0x34}, cellularPCMFrameSamples+1)
	freshPort := &fakeSerialPort{data: pcm}

	m := &cellularCallMedia{
		deviceID:     "ec20",
		port:         stalledPort,
		closedCh:     make(chan struct{}),
		stallTimeout: 30 * time.Millisecond,
	}
	recovers := 0
	m.recoverFn = func(_ context.Context, reason string) error {
		if reason != "read_stall" {
			t.Errorf("recover reason = %q, want read_stall", reason)
		}
		recovers++
		if old := m.replacePort(nil); old != nil {
			_ = old.Close()
		}
		m.replacePort(freshPort)
		return nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	samples, err := m.ReadPCM(ctx)
	if err != nil {
		t.Fatalf("ReadPCM failed on blocking stall recovery: %v", err)
	}
	if recovers != 1 {
		t.Fatalf("expected 1 recovery attempt, got %d", recovers)
	}
	if len(samples) != cellularPCMFrameSamples || samples[0] != 0x3456 {
		t.Fatalf("unexpected recovered samples: len=%d first=0x%x", len(samples), samples[0])
	}
}

func TestCellularCallMediaRecoversFromBlockingWriteStall(t *testing.T) {
	stalledPort := newBlockingSerialPort()
	freshPort := &fakeSerialPort{}

	m := &cellularCallMedia{
		deviceID:     "ec20",
		port:         stalledPort,
		closedCh:     make(chan struct{}),
		stallTimeout: 30 * time.Millisecond,
	}
	recovers := 0
	m.recoverFn = func(_ context.Context, reason string) error {
		if reason != "write_stall" {
			t.Errorf("recover reason = %q, want write_stall", reason)
		}
		recovers++
		if old := m.replacePort(nil); old != nil {
			_ = old.Close()
		}
		m.replacePort(freshPort)
		return nil
	}

	done := make(chan error, 1)
	go func() {
		done <- m.WritePCM(make([]int16, cellularPCMFrameSamples))
	}()

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("expected nil after write_stall recovery, got %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("WritePCM deadlocked on blocking serial port")
	}
	if recovers != 1 {
		t.Fatalf("expected 1 write recovery attempt, got %d", recovers)
	}
	if err := m.WritePCM(make([]int16, cellularPCMFrameSamples)); err != nil {
		t.Fatalf("subsequent WritePCM after recovery failed: %v", err)
	}
}

type timeoutSerialPort struct {
	closed bool
}

func (p *timeoutSerialPort) Read([]byte) (int, error)  { return 0, nil }
func (p *timeoutSerialPort) Write([]byte) (int, error) { return 0, errPCMWriteTimeout }
func (p *timeoutSerialPort) Close() error              { p.closed = true; return nil }

func TestCellularCallMediaHandlesWriteTimeoutsAndRecovers(t *testing.T) {
	stalledPort := &timeoutSerialPort{}
	freshPort := &fakeSerialPort{}

	m := &cellularCallMedia{
		deviceID:     "ec20",
		port:         stalledPort,
		closedCh:     make(chan struct{}),
		stallTimeout: 40 * time.Millisecond,
	}
	recovers := 0
	m.recoverFn = func(_ context.Context, reason string) error {
		if reason != "write_stall" {
			t.Errorf("recover reason = %q, want write_stall", reason)
		}
		recovers++
		if old := m.replacePort(freshPort); old != nil {
			_ = old.Close()
		}
		return nil
	}

	frame := make([]int16, cellularPCMFrameSamples)
	if err := m.WritePCM(frame); err != nil {
		t.Fatalf("expected transient write timeout to return nil, got %v", err)
	}
	if recovers != 0 {
		t.Fatalf("expected no recovery on first timeout, got %d", recovers)
	}

	time.Sleep(50 * time.Millisecond)
	if err := m.WritePCM(frame); err != nil {
		t.Fatalf("expected write timeout triggering recovery to return nil, got %v", err)
	}
	if recovers != 1 {
		t.Fatalf("expected 1 recovery after sustained timeout, got %d", recovers)
	}
	if !stalledPort.closed {
		t.Fatal("expected stalled port to be closed on recovery")
	}
	if err := m.WritePCM(frame); err != nil {
		t.Fatalf("subsequent WritePCM after recovery failed: %v", err)
	}
}

func TestCellularCallMediaWritePacingPreventsBurst(t *testing.T) {
	port := &fakeSerialPort{}
	m := &cellularCallMedia{
		deviceID:         "ec20",
		port:             port,
		closedCh:         make(chan struct{}),
		minWriteInterval: 25 * time.Millisecond,
	}
	frame := make([]int16, cellularPCMFrameSamples)
	start := time.Now()
	for i := range 3 {
		if err := m.WritePCM(frame); err != nil {
			t.Fatalf("WritePCM[%d] failed: %v", i, err)
		}
	}
	if elapsed := time.Since(start); elapsed < 45*time.Millisecond {
		t.Fatalf("expected 3 paced writes (>=45ms), took %v", elapsed)
	}
}

func TestHasActiveVoiceCLCC(t *testing.T) {
	dataOnly := "+CLCC: 1,1,0,1,0,\"\",128\n+CLCC: 2,1,0,1,0,\"\",128\nOK"
	if hasActiveVoiceCLCC(dataOnly) {
		t.Fatalf("expected mode=1 data bearers not to count as active voice call")
	}
	withVoice := "+CLCC: 1,1,0,1,0,\"\",128\n+CLCC: 3,1,0,0,0,\"13148325767\",129\nOK"
	if !hasActiveVoiceCLCC(withVoice) {
		t.Fatalf("expected mode=0 voice call to return true")
	}
}

func TestCellularCallMediaWritePacingScalesWithFrameSize(t *testing.T) {
	port := &fakeSerialPort{}
	m := &cellularCallMedia{
		deviceID:         "ec20",
		port:             port,
		closedCh:         make(chan struct{}),
		minWriteInterval: 40 * time.Millisecond,
	}
	frame20ms := make([]int16, 160) // 20 ms @ 8 kHz (e.g. YakPhone RTP) -> scaled min interval 20 ms
	start := time.Now()
	for i := range 3 {
		if err := m.WritePCM(frame20ms); err != nil {
			t.Fatalf("WritePCM[%d] failed: %v", i, err)
		}
	}
	elapsed := time.Since(start)
	if elapsed < 35*time.Millisecond || elapsed >= 80*time.Millisecond {
		t.Fatalf("expected 3 paced 20ms writes (~40ms total, <80ms), took %v", elapsed)
	}
}
