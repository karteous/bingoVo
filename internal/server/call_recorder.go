package server

import (
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

const (
	wavSampleRate     = 8000
	wavChannels       = 1
	wavBitsPerSample  = 16
	wavHeaderSize     = 44
	maxUplinkBufCount = wavSampleRate * 2 // cap buffered uplink at 2s
)

type wavCallRecorder struct {
	mu        sync.Mutex
	file      *os.File
	path      string
	filename  string
	dataBytes int64
	uplink    []int16
	closed    bool
}

func newWavCallRecorder(dir string, recordID int64) (*wavCallRecorder, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	filename := fmt.Sprintf("call_%d_%d.wav", recordID, time.Now().Unix())
	fullPath := filepath.Join(dir, filename)
	f, err := os.OpenFile(fullPath, os.O_CREATE|os.O_RDWR|os.O_TRUNC, 0o600)
	if err != nil {
		return nil, err
	}
	placeholder := make([]byte, wavHeaderSize)
	if _, err := f.Write(placeholder); err != nil {
		_ = f.Close()
		_ = os.Remove(fullPath)
		return nil, err
	}
	return &wavCallRecorder{
		file:     f,
		path:     fullPath,
		filename: filename,
	}, nil
}

func (r *wavCallRecorder) AddUplink(samples []int16) {
	if r == nil || len(samples) == 0 {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return
	}
	if len(r.uplink)+len(samples) > maxUplinkBufCount {
		drop := len(r.uplink) + len(samples) - maxUplinkBufCount
		if drop >= len(r.uplink) {
			r.uplink = r.uplink[:0]
		} else {
			r.uplink = append(r.uplink[:0], r.uplink[drop:]...)
		}
	}
	r.uplink = append(r.uplink, samples...)
}

func (r *wavCallRecorder) AddDownlink(samples []int16) {
	if r == nil || len(samples) == 0 {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed || r.file == nil {
		return
	}
	buf := make([]byte, len(samples)*2)
	upAvail := len(r.uplink)
	usedUp := 0
	for i, down := range samples {
		mixed := int32(down) * 3 / 5
		if i < upAvail {
			mixed += int32(r.uplink[i])
			usedUp++
		}
		if mixed > 32767 {
			mixed = 32767
		} else if mixed < -32768 {
			mixed = -32768
		}
		binary.LittleEndian.PutUint16(buf[i*2:], uint16(int16(mixed)))
	}
	if usedUp > 0 {
		if usedUp >= len(r.uplink) {
			r.uplink = r.uplink[:0]
		} else {
			r.uplink = append(r.uplink[:0], r.uplink[usedUp:]...)
		}
	}
	n, err := r.file.Write(buf)
	if n > 0 {
		r.dataBytes += int64(n)
	}
	_ = err
}

func (r *wavCallRecorder) Finish() (filename string, totalBytes int64, durationSeconds int, err error) {
	if r == nil {
		return "", 0, 0, nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return r.filename, r.dataBytes + wavHeaderSize, int(r.dataBytes / (wavSampleRate * 2)), nil
	}
	r.closed = true
	if r.file == nil {
		return "", 0, 0, nil
	}
	if r.dataBytes == 0 {
		_ = r.file.Close()
		_ = os.Remove(r.path)
		r.file = nil
		return "", 0, 0, nil
	}

	header := buildWAVHeader(uint32(r.dataBytes))
	if _, seekErr := r.file.Seek(0, 0); seekErr != nil {
		_ = r.file.Close()
		r.file = nil
		return r.filename, r.dataBytes + wavHeaderSize, int(r.dataBytes / (wavSampleRate * 2)), seekErr
	}
	if _, writeErr := r.file.Write(header); writeErr != nil {
		_ = r.file.Close()
		r.file = nil
		return r.filename, r.dataBytes + wavHeaderSize, int(r.dataBytes / (wavSampleRate * 2)), writeErr
	}
	closeErr := r.file.Close()
	r.file = nil
	return r.filename, r.dataBytes + wavHeaderSize, int(r.dataBytes / (wavSampleRate * 2)), closeErr
}

func buildWAVHeader(dataSize uint32) []byte {
	byteRate := uint32(wavSampleRate * wavChannels * wavBitsPerSample / 8)
	blockAlign := uint16(wavChannels * wavBitsPerSample / 8)
	buf := make([]byte, wavHeaderSize)
	copy(buf[0:4], "RIFF")
	binary.LittleEndian.PutUint32(buf[4:8], 36+dataSize)
	copy(buf[8:12], "WAVE")
	copy(buf[12:16], "fmt ")
	binary.LittleEndian.PutUint32(buf[16:20], 16)
	binary.LittleEndian.PutUint16(buf[20:22], 1) // PCM
	binary.LittleEndian.PutUint16(buf[22:24], wavChannels)
	binary.LittleEndian.PutUint32(buf[24:28], wavSampleRate)
	binary.LittleEndian.PutUint32(buf[28:32], byteRate)
	binary.LittleEndian.PutUint16(buf[32:34], blockAlign)
	binary.LittleEndian.PutUint16(buf[34:36], wavBitsPerSample)
	copy(buf[36:40], "data")
	binary.LittleEndian.PutUint32(buf[40:44], dataSize)
	return buf
}
