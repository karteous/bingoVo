package device

import (
	"context"
	"errors"
	"math"
	"reflect"
	"testing"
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
