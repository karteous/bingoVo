//go:build linux

package device

import (
	"errors"
	"fmt"
	"io"
	"os"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

const (
	linuxPCMReadTimeout      = 100 * time.Millisecond
	linuxPCMWriteTimeout     = 120 * time.Millisecond
	linuxPCMPollSliceReadMs  = 25
	linuxPCMPollSliceWriteMs = 20
)

type linuxPCMPort struct {
	mu sync.RWMutex
	fd atomic.Int64
}

func openNMEAPCMPort(nmeaPath string) (pcmSerialPort, error) {
	fd, err := unix.Open(nmeaPath, unix.O_RDWR|unix.O_NOCTTY|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	if err := configureLinuxPCMSerial(fd); err != nil {
		_ = unix.Close(fd)
		return nil, err
	}
	if bits, err := unix.IoctlGetInt(fd, unix.TIOCMGET); err == nil {
		_ = unix.IoctlSetPointerInt(fd, unix.TIOCMSET, bits|unix.TIOCM_DTR|unix.TIOCM_RTS)
	}
	_ = unix.IoctlSetInt(fd, unix.TCFLSH, unix.TCIOFLUSH)

	port := &linuxPCMPort{}
	port.fd.Store(int64(fd))
	return port, nil
}

func configureLinuxPCMSerial(fd int) error {
	settings, err := unix.IoctlGetTermios(fd, unix.TCGETS)
	if err != nil {
		return fmt.Errorf("read serial settings: %w", err)
	}
	settings.Iflag &^= unix.IGNBRK | unix.BRKINT | unix.PARMRK | unix.ISTRIP |
		unix.INLCR | unix.IGNCR | unix.ICRNL | unix.IXON | unix.IXOFF
	settings.Oflag &^= unix.OPOST
	settings.Lflag &^= unix.ECHO | unix.ECHONL | unix.ICANON | unix.ISIG | unix.IEXTEN
	settings.Cflag &^= unix.CSIZE | unix.PARENB | unix.PARODD | unix.CSTOPB | unix.CRTSCTS | unix.CBAUD
	settings.Cflag |= unix.CS8 | unix.CREAD | unix.CLOCAL | unix.B115200
	settings.Ispeed = unix.B115200
	settings.Ospeed = unix.B115200
	settings.Cc[unix.VMIN] = 0
	settings.Cc[unix.VTIME] = 0
	if err := unix.IoctlSetTermios(fd, unix.TCSETS, settings); err != nil {
		return fmt.Errorf("apply serial settings: %w", err)
	}
	return nil
}

func (p *linuxPCMPort) currentFD() (int, error) {
	fd := int(p.fd.Load())
	if fd < 0 {
		return -1, os.ErrClosed
	}
	return fd, nil
}

func (p *linuxPCMPort) Read(buf []byte) (int, error) {
	if len(buf) == 0 {
		return 0, nil
	}
	p.mu.RLock()
	defer p.mu.RUnlock()
	fd, err := p.currentFD()
	if err != nil {
		return 0, err
	}
	deadline := time.Now().Add(linuxPCMReadTimeout)
	for {
		if p.fd.Load() < 0 {
			return 0, os.ErrClosed
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return 0, nil
		}
		waitMs := int((remaining + time.Millisecond - 1) / time.Millisecond)
		if waitMs > linuxPCMPollSliceReadMs {
			waitMs = linuxPCMPollSliceReadMs
		}
		fds := []unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN | unix.POLLERR | unix.POLLHUP}}
		_, err = unix.Poll(fds, waitMs)
		if errors.Is(err, unix.EINTR) {
			continue
		}
		if err != nil {
			return 0, err
		}
		if p.fd.Load() < 0 {
			return 0, os.ErrClosed
		}
		if fds[0].Revents == 0 {
			continue
		}
		if fds[0].Revents&unix.POLLNVAL != 0 {
			return 0, os.ErrClosed
		}
		n, readErr := unix.Read(fd, buf)
		if errors.Is(readErr, unix.EINTR) || errors.Is(readErr, unix.EAGAIN) ||
			errors.Is(readErr, unix.EWOULDBLOCK) {
			continue
		}
		if n == 0 && readErr == nil && fds[0].Revents&(unix.POLLHUP|unix.POLLERR) != 0 {
			return 0, io.EOF
		}
		return max(n, 0), readErr
	}
}

func (p *linuxPCMPort) Write(buf []byte) (int, error) {
	if len(buf) == 0 {
		return 0, nil
	}
	p.mu.RLock()
	defer p.mu.RUnlock()
	fd, err := p.currentFD()
	if err != nil {
		return 0, err
	}
	deadline := time.Now().Add(linuxPCMWriteTimeout)
	written := 0
	for written < len(buf) {
		if p.fd.Load() < 0 {
			return written, os.ErrClosed
		}
		n, writeErr := unix.Write(fd, buf[written:])
		if n > 0 {
			written += n
		}
		if written >= len(buf) {
			return written, nil
		}
		if errors.Is(writeErr, unix.EINTR) {
			continue
		}
		if writeErr == nil || errors.Is(writeErr, unix.EAGAIN) || errors.Is(writeErr, unix.EWOULDBLOCK) {
			remaining := time.Until(deadline)
			if remaining <= 0 {
				_ = unix.IoctlSetInt(fd, unix.TCFLSH, unix.TCOFLUSH)
				return written, errPCMWriteTimeout
			}
			waitMs := int((remaining + time.Millisecond - 1) / time.Millisecond)
			if waitMs > linuxPCMPollSliceWriteMs {
				waitMs = linuxPCMPollSliceWriteMs
			}
			fds := []unix.PollFd{{Fd: int32(fd), Events: unix.POLLOUT | unix.POLLERR | unix.POLLHUP}}
			_, pollErr := unix.Poll(fds, waitMs)
			if errors.Is(pollErr, unix.EINTR) {
				continue
			}
			if pollErr != nil {
				return written, pollErr
			}
			if p.fd.Load() < 0 {
				return written, os.ErrClosed
			}
			if fds[0].Revents&unix.POLLNVAL != 0 {
				return written, os.ErrClosed
			}
			if fds[0].Revents&(unix.POLLERR|unix.POLLHUP) != 0 {
				return written, io.EOF
			}
			continue
		}
		return written, writeErr
	}
	return written, nil
}

func (p *linuxPCMPort) Close() error {
	fd := int(p.fd.Swap(-1))
	p.mu.Lock()
	defer p.mu.Unlock()
	if fd < 0 {
		return nil
	}
	_ = unix.IoctlSetInt(fd, unix.TCFLSH, unix.TCIOFLUSH)
	if err := unix.Close(fd); err != nil && !errors.Is(err, syscall.EBADF) {
		return err
	}
	return nil
}
