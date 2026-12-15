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

	"go.bug.st/serial"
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
		`AT+QAUDCFG="decgain",4096`,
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

func (f *fakeSerialPort) SetMode(*serial.Mode) error { return nil }
func (f *fakeSerialPort) Read(p []byte) (int, error) {
	if f.offset >= len(f.data) {
		time.Sleep(5 * time.Millisecond)
		return 0, nil
	}
	n := copy(p, f.data[f.offset:])
	f.offset += n
	return n, nil
}
func (f *fakeSerialPort) Write(p []byte) (int, error)             { return len(p), nil }
func (f *fakeSerialPort) Drain() error                            { return nil }
func (f *fakeSerialPort) ResetInputBuffer() error                 { return nil }
func (f *fakeSerialPort) ResetOutputBuffer() error                { return nil }
func (f *fakeSerialPort) SetDTR(bool) error                       { return nil }
func (f *fakeSerialPort) SetRTS(bool) error                       { return nil }
func (f *fakeSerialPort) GetModemStatusBits() (*serial.ModemStatusBits, error) {
	return &serial.ModemStatusBits{}, nil
}
func (f *fakeSerialPort) SetReadTimeout(time.Duration) error { return nil }
func (f *fakeSerialPort) Close() error                       { f.closed = true; return nil }
func (f *fakeSerialPort) Break(time.Duration) error          { return nil }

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

func (b *blockingSerialPort) SetMode(*serial.Mode) error { return nil }
func (b *blockingSerialPort) Read([]byte) (int, error) {
	<-b.closedCh
	return 0, io.ErrClosedPipe
}
func (b *blockingSerialPort) Write(p []byte) (int, error) {
	<-b.closedCh
	return 0, io.ErrClosedPipe
}
func (b *blockingSerialPort) Drain() error                 { return nil }
func (b *blockingSerialPort) ResetInputBuffer() error      { return nil }
func (b *blockingSerialPort) ResetOutputBuffer() error     { return nil }
func (b *blockingSerialPort) SetDTR(bool) error            { return nil }
func (b *blockingSerialPort) SetRTS(bool) error            { return nil }
func (b *blockingSerialPort) GetModemStatusBits() (*serial.ModemStatusBits, error) {
	return &serial.ModemStatusBits{}, nil
}
func (b *blockingSerialPort) SetReadTimeout(time.Duration) error { return nil }
func (b *blockingSerialPort) Close() error {
	b.closeOnce.Do(func() { close(b.closedCh) })
	return nil
}
func (b *blockingSerialPort) Break(time.Duration) error { return nil }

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
