package sipgateway

import (
	"context"
	cryptorand "crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	rtpSampleRate    = 8000
	rtpPacketSamples = 160 // 20 ms @ 8 kHz
)

type sdpMediaLine struct {
	Media           string
	Proto           string
	Formats         []string
	IsSelectedAudio bool
}

type rtpSession struct {
	conn *net.UDPConn

	mu            sync.RWMutex
	remote        *net.UDPAddr
	codec         string
	payloadType   byte
	dtmfPT        byte
	mediaProto    string
	offerIPFamily string
	offerMedias   []sdpMediaLine
	localOffers   []sdpCrypto
	txCrypto      *sdpCrypto
	txSRTP        *srtpContext
	rxSRTP        *srtpContext

	writeMu   sync.Mutex
	pending   []int16
	sequence  uint16
	timestamp uint32
	ssrc      uint32

	dtmfMu       sync.Mutex
	lastDTMFTS   uint32
	lastDTMFDone bool

	rawRxPackets      atomic.Int64
	srtpFailPackets   atomic.Int64
	ptMismatchPackets atomic.Int64

	downlink chan []int16
	dtmfCh   chan byte
	closed   chan struct{}
	close    sync.Once
}

func newRTPSession(localIP net.IP, portMin, portMax int) (*rtpSession, error) {
	network := "udp4"
	if localIP != nil && localIP.To4() == nil {
		network = "udp6"
	}
	if localIP == nil {
		localIP = net.IPv6zero
		network = "udp6"
	}

	conn, err := listenRTPUDP(network, localIP, portMin, portMax)
	if err != nil {
		return nil, fmt.Errorf("sipgateway: open RTP socket: %w", err)
	}

	seed := make([]byte, 10)
	if _, err := io.ReadFull(cryptorand.Reader, seed); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("sipgateway: init RTP random state: %w", err)
	}

	s := &rtpSession{
		conn:      conn,
		dtmfPT:    101,
		sequence:  binary.BigEndian.Uint16(seed[:2]),
		timestamp: binary.BigEndian.Uint32(seed[2:6]),
		ssrc:      binary.BigEndian.Uint32(seed[6:]),
		downlink:  make(chan []int16, 64),
		dtmfCh:    make(chan byte, 32),
		closed:    make(chan struct{}),
	}
	go s.receiveLoop()
	return s, nil
}

func listenRTPUDP(network string, localIP net.IP, portMin, portMax int) (*net.UDPConn, error) {
	if portMin <= 0 || portMax < portMin {
		return net.ListenUDP(network, &net.UDPAddr{IP: localIP, Port: 0})
	}
	// Prefer even RTP ports first, then fall back to odd ports in range.
	for _, parity := range []int{0, 1} {
		for port := portMin; port <= portMax; port++ {
			if port%2 != parity {
				continue
			}
			conn, err := net.ListenUDP(network, &net.UDPAddr{IP: localIP, Port: port})
			if err == nil {
				return conn, nil
			}
		}
	}
	return nil, fmt.Errorf("no available UDP port in range %d-%d", portMin, portMax)
}

func (s *rtpSession) LocalPort() int {
	if s == nil || s.conn == nil {
		return 0
	}
	if addr, ok := s.conn.LocalAddr().(*net.UDPAddr); ok {
		return addr.Port
	}
	return 0
}

func (s *rtpSession) DTMF() <-chan byte {
	if s == nil {
		return nil
	}
	return s.dtmfCh
}

func (s *rtpSession) enableOfferSRTP() error {
	c1, err := generateSDPCrypto(1, srtpSuiteAESCM128HMACSHA180)
	if err != nil {
		return err
	}
	c2, err := generateSDPCrypto(2, srtpSuiteAESCM128HMACSHA132)
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.localOffers = []sdpCrypto{c1, c2}
	s.mediaProto = "RTP/SAVP"
	s.mu.Unlock()
	return nil
}

func (s *rtpSession) offerSDP(advertiseIP net.IP) []byte {
	s.mu.RLock()
	offers := append([]sdpCrypto(nil), s.localOffers...)
	proto := s.mediaProto
	s.mu.RUnlock()

	attrs := []string{
		"a=rtpmap:8 PCMA/8000",
		"a=rtpmap:0 PCMU/8000",
		"a=rtpmap:101 telephone-event/8000",
		"a=fmtp:101 0-15",
	}
	if len(offers) > 0 {
		if proto == "" {
			proto = "RTP/SAVP"
		}
		for _, c := range offers {
			attrs = append(attrs, c.AttributeLine())
		}
	} else {
		proto = "RTP/AVP"
	}
	return s.buildSDP(advertiseIP, proto, "8 0 101", attrs)
}

func (s *rtpSession) answerSDP(advertiseIP net.IP) []byte {
	s.mu.RLock()
	codec, pt, dtmfPT := s.codec, s.payloadType, s.dtmfPT
	proto, txCrypto := s.mediaProto, s.txCrypto
	offerMedias := append([]sdpMediaLine(nil), s.offerMedias...)
	s.mu.RUnlock()
	if codec == "" {
		return s.offerSDP(advertiseIP)
	}
	if proto == "" {
		proto = "RTP/AVP"
	}
	formats := strconv.Itoa(int(pt))
	attrs := []string{fmt.Sprintf("a=rtpmap:%d %s/8000", pt, codec)}
	if dtmfPT != 0 {
		formats += " " + strconv.Itoa(int(dtmfPT))
		attrs = append(attrs,
			fmt.Sprintf("a=rtpmap:%d telephone-event/8000", dtmfPT),
			fmt.Sprintf("a=fmtp:%d 0-15", dtmfPT),
		)
	}
	if txCrypto != nil {
		attrs = append(attrs, txCrypto.AttributeLine())
	}
	return s.buildAnswerSDP(advertiseIP, proto, formats, attrs, offerMedias)
}

func (s *rtpSession) buildSDP(advertiseIP net.IP, proto, formats string, attrs []string) []byte {
	return s.buildAnswerSDP(advertiseIP, proto, formats, attrs, nil)
}

func (s *rtpSession) resolveSDPAddress(advertiseIP net.IP) (family, ipStr string) {
	ip := advertiseIP
	if ip == nil || ip.IsUnspecified() {
		if addr, ok := s.conn.LocalAddr().(*net.UDPAddr); ok {
			ip = addr.IP
		}
	}
	if ip == nil || ip.IsUnspecified() {
		ip = net.IPv4zero
	}
	if ip.To4() == nil {
		return "IP6", ip.String()
	}
	return "IP4", ip.To4().String()
}

func (s *rtpSession) buildAnswerSDP(advertiseIP net.IP, proto, formats string, attrs []string, offerMedias []sdpMediaLine) []byte {
	if proto == "" {
		proto = "RTP/AVP"
	}
	family, ipStr := s.resolveSDPAddress(advertiseIP)
	port := s.LocalPort()
	sid := time.Now().UnixNano()
	lines := []string{
		"v=0",
		fmt.Sprintf("o=VoCat %d %d IN %s %s", sid, sid, family, ipStr),
		"s=VoCat",
		fmt.Sprintf("c=IN %s %s", family, ipStr),
		"t=0 0",
	}
	if len(offerMedias) <= 1 {
		lines = append(lines, fmt.Sprintf("m=audio %d %s %s", port, proto, formats))
		lines = append(lines, attrs...)
		lines = append(lines, "a=ptime:20", "a=sendrecv")
	} else {
		for _, m := range offerMedias {
			if m.IsSelectedAudio {
				lines = append(lines, fmt.Sprintf("m=audio %d %s %s", port, proto, formats))
				lines = append(lines, attrs...)
				lines = append(lines, "a=ptime:20", "a=sendrecv")
			} else {
				firstFmt := "0"
				if len(m.Formats) > 0 && m.Formats[0] != "" {
					firstFmt = m.Formats[0]
				}
				lines = append(lines, fmt.Sprintf("m=%s 0 %s %s", m.Media, m.Proto, firstFmt))
			}
		}
	}
	lines = append(lines, "")
	return []byte(strings.Join(lines, "\r\n"))
}

func (s *rtpSession) answerSummary(advertiseIP net.IP) (offerFamily, offerProto string, offerMedias []string, answerFamily, answerProto, codec string, srtp bool) {
	s.mu.RLock()
	offerFamily = s.offerIPFamily
	answerProto = s.mediaProto
	codec = s.codec
	srtp = s.txSRTP != nil
	medias := append([]sdpMediaLine(nil), s.offerMedias...)
	s.mu.RUnlock()

	if answerProto == "" {
		answerProto = "RTP/AVP"
	}
	for _, m := range medias {
		offerMedias = append(offerMedias, m.Media)
		if m.IsSelectedAudio && offerProto == "" {
			offerProto = m.Proto
		}
	}
	answerFamily, _ = s.resolveSDPAddress(advertiseIP)
	return offerFamily, offerProto, offerMedias, answerFamily, answerProto, codec, srtp
}

func (s *rtpSession) endpointSummary(advertiseIP net.IP) (localAddr, remoteAddr, proto, codec string, srtp bool) {
	s.mu.RLock()
	if s.remote != nil {
		remoteAddr = s.remote.String()
	}
	proto = s.mediaProto
	codec = s.codec
	srtp = s.txSRTP != nil
	s.mu.RUnlock()
	if proto == "" {
		proto = "RTP/AVP"
	}
	_, ipStr := s.resolveSDPAddress(advertiseIP)
	localAddr = net.JoinHostPort(ipStr, strconv.Itoa(s.LocalPort()))
	return localAddr, remoteAddr, proto, codec, srtp
}

func (s *rtpSession) configureRemote(sdp []byte) error {
	parsed, err := parseAudioSDP(sdp)
	if err != nil {
		return err
	}
	var codec string
	var payload byte
	var dtmfPT byte

	for _, f := range parsed.Formats {
		pt, parseErr := strconv.Atoi(f)
		if parseErr != nil || pt < 0 || pt > 127 {
			continue
		}
		name := strings.ToUpper(parsed.Mappings[pt])
		if name == "" {
			switch pt {
			case 0:
				name = "PCMU"
			case 8:
				name = "PCMA"
			}
		}
		if name == "TELEPHONE-EVENT" {
			dtmfPT = byte(pt)
			continue
		}
		if codec == "" && (name == "PCMA" || name == "PCMU") {
			codec = name
			payload = byte(pt)
		}
	}
	if codec == "" {
		return errors.New("sipgateway: remote SDP has no supported audio codec (PCMA/PCMU)")
	}

	var rxSRTP *srtpContext
	var txSRTP *srtpContext
	var txCrypto *sdpCrypto
	isSecure := strings.HasPrefix(parsed.Proto, "RTP/SAVP")
	if isSecure {
		if len(parsed.Cryptos) == 0 {
			return fmt.Errorf("sipgateway: %s requires SDES a=crypto line", parsed.Proto)
		}
		s.mu.RLock()
		offers := append([]sdpCrypto(nil), s.localOffers...)
		s.mu.RUnlock()

		var selectedRemote *sdpCrypto
		var matchedLocal *sdpCrypto
		if len(offers) > 0 {
			for i := range parsed.Cryptos {
				rc := &parsed.Cryptos[i]
				for j := range offers {
					if offers[j].Tag == rc.Tag && strings.EqualFold(offers[j].Suite, rc.Suite) {
						selectedRemote = rc
						matchedLocal = &offers[j]
						break
					}
				}
				if selectedRemote != nil {
					break
				}
			}
			if selectedRemote == nil {
				for i := range parsed.Cryptos {
					rc := &parsed.Cryptos[i]
					for j := range offers {
						if strings.EqualFold(offers[j].Suite, rc.Suite) {
							selectedRemote = rc
							matchedLocal = &offers[j]
							break
						}
					}
					if selectedRemote != nil {
						break
					}
				}
			}
		} else {
			selectedRemote = &parsed.Cryptos[0]
			gen, genErr := generateSDPCrypto(selectedRemote.Tag, selectedRemote.Suite)
			if genErr != nil {
				return genErr
			}
			matchedLocal = &gen
		}
		if selectedRemote == nil || matchedLocal == nil {
			return errors.New("sipgateway: no matching SRTP crypto suite")
		}
		var srtpErr error
		rxSRTP, srtpErr = newSRTPContext(selectedRemote.Suite, selectedRemote.MasterKey, selectedRemote.MasterSalt)
		if srtpErr != nil {
			return srtpErr
		}
		txSRTP, srtpErr = newSRTPContext(matchedLocal.Suite, matchedLocal.MasterKey, matchedLocal.MasterSalt)
		if srtpErr != nil {
			return srtpErr
		}
		txCrypto = matchedLocal
	}

	s.mu.Lock()
	s.remote = &net.UDPAddr{IP: parsed.IP, Port: parsed.Port}
	s.codec = codec
	s.payloadType = payload
	if dtmfPT != 0 {
		s.dtmfPT = dtmfPT
	}
	s.mediaProto = parsed.Proto
	if parsed.IP.To4() != nil {
		s.offerIPFamily = "IP4"
	} else {
		s.offerIPFamily = "IP6"
	}
	s.offerMedias = append([]sdpMediaLine(nil), parsed.Medias...)
	s.rxSRTP = rxSRTP
	s.txSRTP = txSRTP
	s.txCrypto = txCrypto
	s.mu.Unlock()
	return nil
}

type parsedAudioSDP struct {
	IP       net.IP
	Port     int
	Proto    string
	Formats  []string
	Mappings map[int]string
	Cryptos  []sdpCrypto
	Medias   []sdpMediaLine
}

func parseAudioSDP(body []byte) (parsedAudioSDP, error) {
	var sessionIP, mediaIP net.IP
	var port int
	var proto string
	var unsupportedProto string
	var formats []string
	var cryptos []sdpCrypto
	var medias []sdpMediaLine
	mappings := make(map[int]string)
	inAudio := false
	audioSelected := false

	for _, raw := range strings.Split(strings.ReplaceAll(string(body), "\r\n", "\n"), "\n") {
		line := strings.TrimSpace(raw)
		switch {
		case strings.HasPrefix(line, "m="):
			fields := strings.Fields(strings.TrimPrefix(line, "m="))
			inAudio = false
			if len(fields) >= 4 {
				ml := sdpMediaLine{
					Media:   strings.ToLower(fields[0]),
					Proto:   fields[2],
					Formats: append([]string(nil), fields[3:]...),
				}
				candPort, _ := strconv.Atoi(strings.Split(fields[1], "/")[0])
				candProto := strings.ToUpper(fields[2])
				if !audioSelected && ml.Media == "audio" && candPort > 0 {
					switch candProto {
					case "RTP/AVP", "RTP/AVPF", "RTP/SAVP", "RTP/SAVPF":
						inAudio = true
						audioSelected = true
						ml.IsSelectedAudio = true
						proto = candProto
						port = candPort
						formats = append([]string(nil), fields[3:]...)
					default:
						unsupportedProto = candProto
					}
				}
				medias = append(medias, ml)
			}
		case strings.HasPrefix(line, "c="):
			fields := strings.Fields(strings.TrimPrefix(line, "c="))
			if len(fields) >= 3 {
				ip := net.ParseIP(strings.Split(fields[2], "/")[0])
				if inAudio {
					mediaIP = ip
				} else if sessionIP == nil {
					sessionIP = ip
				}
			}
		case inAudio && strings.HasPrefix(strings.ToLower(line), "a=rtpmap:"):
			fields := strings.Fields(strings.TrimPrefix(line, "a=rtpmap:"))
			if len(fields) >= 2 {
				if pt, err := strconv.Atoi(fields[0]); err == nil {
					mappings[pt] = strings.Split(fields[1], "/")[0]
				}
			}
		case inAudio && strings.HasPrefix(strings.ToLower(line), "a=crypto:"):
			if c, ok := parseSDPCryptoLine(line); ok {
				cryptos = append(cryptos, c)
			}
		}
	}
	if mediaIP == nil {
		mediaIP = sessionIP
	}
	if mediaIP == nil || port < 1 || port > 65535 || len(formats) == 0 {
		if unsupportedProto != "" {
			return parsedAudioSDP{}, fmt.Errorf("sipgateway: unsupported audio transport %q (only RTP/AVP, RTP/AVPF, RTP/SAVP, RTP/SAVPF supported)", unsupportedProto)
		}
		return parsedAudioSDP{}, errors.New("sipgateway: remote SDP has no usable audio endpoint")
	}
	return parsedAudioSDP{
		IP:       mediaIP,
		Port:     port,
		Proto:    proto,
		Formats:  formats,
		Mappings: mappings,
		Cryptos:  cryptos,
		Medias:   medias,
	}, nil
}

// SendPunch transmits two silent RTP frames so stateful firewalls/NATs open the return path.
func (s *rtpSession) SendPunch() {
	silence := make([]int16, rtpPacketSamples*2)
	_ = s.WritePCM(silence)
}

func (s *rtpSession) ReadPCM(ctx context.Context) ([]int16, error) {
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-s.closed:
		return nil, io.EOF
	case samples := <-s.downlink:
		return samples, nil
	}
}

func (s *rtpSession) WritePCM(samples []int16) error {
	if len(samples) == 0 {
		return nil
	}
	select {
	case <-s.closed:
		return io.ErrClosedPipe
	default:
	}

	s.mu.RLock()
	var remote *net.UDPAddr
	if s.remote != nil {
		cp := *s.remote
		remote = &cp
	}
	codec, pt := s.codec, s.payloadType
	txSRTP := s.txSRTP
	s.mu.RUnlock()
	if remote == nil || codec == "" {
		return errors.New("sipgateway: RTP media is not negotiated")
	}

	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	s.pending = append(s.pending, samples...)
	for len(s.pending) >= rtpPacketSamples {
		pkt := make([]byte, 12+rtpPacketSamples)
		pkt[0] = 0x80
		pkt[1] = pt
		binary.BigEndian.PutUint16(pkt[2:4], s.sequence)
		binary.BigEndian.PutUint32(pkt[4:8], s.timestamp)
		binary.BigEndian.PutUint32(pkt[8:12], s.ssrc)
		for i, sample := range s.pending[:rtpPacketSamples] {
			if codec == "PCMA" {
				pkt[12+i] = linearToALaw(sample)
			} else {
				pkt[12+i] = linearToMuLaw(sample)
			}
		}
		wire := pkt
		if txSRTP != nil {
			protected, srtpErr := txSRTP.Protect(pkt)
			if srtpErr != nil {
				return srtpErr
			}
			wire = protected
		}
		if _, err := s.conn.WriteToUDP(wire, remote); err != nil {
			return fmt.Errorf("sipgateway: send RTP: %w", err)
		}
		s.pending = s.pending[rtpPacketSamples:]
		s.sequence++
		s.timestamp += rtpPacketSamples
	}
	return nil
}

func (s *rtpSession) receiveLoop() {
	buf := make([]byte, 2048)
	for {
		n, src, err := s.conn.ReadFromUDP(buf)
		if err != nil {
			return
		}
		if n < 12 || buf[0]>>6 != 2 {
			continue
		}
		s.rawRxPackets.Add(1)

		s.mu.Lock()
		remote := s.remote
		codec := s.codec
		expectedPT := s.payloadType
		dtmfPT := s.dtmfPT
		rxSRTP := s.rxSRTP
		if remote != nil && remote.IP.Equal(src.IP) && remote.Port != src.Port {
			// Symmetric RTP: learn the remote NAT/relay source port.
			remote.Port = src.Port
		}
		s.mu.Unlock()

		if remote == nil {
			continue
		}

		rawPkt := buf[:n]
		if rxSRTP != nil {
			plain, unprotectErr := rxSRTP.Unprotect(rawPkt)
			if unprotectErr != nil {
				s.srtpFailPackets.Add(1)
				continue
			}
			rawPkt = plain
		}

		pt := rawPkt[1] & 0x7f
		ts := binary.BigEndian.Uint32(rawPkt[4:8])

		headerLen := 12 + int(rawPkt[0]&0x0f)*4
		if rawPkt[0]&0x10 != 0 {
			if len(rawPkt) < headerLen+4 {
				continue
			}
			extWords := int(binary.BigEndian.Uint16(rawPkt[headerLen+2 : headerLen+4]))
			headerLen += 4 + extWords*4
		}
		if headerLen >= len(rawPkt) {
			continue
		}
		payload := rawPkt[headerLen:]

		if dtmfPT != 0 && pt == dtmfPT {
			s.handleDTMFPacket(ts, payload)
			continue
		}
		if pt != expectedPT {
			s.ptMismatchPackets.Add(1)
			continue
		}

		samples := make([]int16, len(payload))
		for i, encoded := range payload {
			if codec == "PCMA" {
				samples[i] = aLawToLinear(encoded)
			} else {
				samples[i] = muLawToLinear(encoded)
			}
		}
		select {
		case s.downlink <- samples:
		default:
			// Drop oldest frame under backpressure to preserve low latency.
			select {
			case <-s.downlink:
			default:
			}
			select {
			case s.downlink <- samples:
			default:
			}
		}
	}
}

func (s *rtpSession) handleDTMFPacket(ts uint32, payload []byte) {
	if len(payload) < 4 {
		return
	}
	event := payload[0]
	endBit := (payload[1] & 0x80) != 0
	if !endBit {
		return
	}
	s.dtmfMu.Lock()
	duplicate := s.lastDTMFDone && s.lastDTMFTS == ts
	if !duplicate {
		s.lastDTMFTS = ts
		s.lastDTMFDone = true
	}
	s.dtmfMu.Unlock()
	if duplicate {
		return
	}
	digit := rfc4733EventToDigit(event)
	if digit == 0 {
		return
	}
	select {
	case s.dtmfCh <- digit:
	default:
	}
}

func rfc4733EventToDigit(event byte) byte {
	switch {
	case event <= 9:
		return '0' + event
	case event == 10:
		return '*'
	case event == 11:
		return '#'
	case event >= 12 && event <= 15:
		return 'A' + (event - 12)
	default:
		return 0
	}
}

func (s *rtpSession) rxDiagnostics() (rawPkts, srtpFail, ptMismatch int64) {
	if s == nil {
		return 0, 0, 0
	}
	return s.rawRxPackets.Load(), s.srtpFailPackets.Load(), s.ptMismatchPackets.Load()
}

func (s *rtpSession) Close() error {
	var err error
	s.close.Do(func() {
		close(s.closed)
		if s.conn != nil {
			err = s.conn.Close()
		}
	})
	return err
}

// GenerateTonePCM synthesizes a sine-wave tone at 8 kHz for audio feedback.
func GenerateTonePCM(freqHz float64, durationMs int) []int16 {
	count := (rtpSampleRate * durationMs) / 1000
	if count <= 0 {
		return nil
	}
	out := make([]int16, count)
	for i := range out {
		t := float64(i) / float64(rtpSampleRate)
		out[i] = int16(4000 * math.Sin(2*math.Pi*freqHz*t))
	}
	return out
}

// GenerateDTMFPCM synthesizes an 8 kHz in-band DTMF tone for VoWiFi injection.
func GenerateDTMFPCM(digit byte, durationMs int) []int16 {
	var f1, f2 float64
	switch digit {
	case '1':
		f1, f2 = 697, 1209
	case '2':
		f1, f2 = 697, 1336
	case '3':
		f1, f2 = 697, 1477
	case 'A', 'a':
		f1, f2 = 697, 1633
	case '4':
		f1, f2 = 770, 1209
	case '5':
		f1, f2 = 770, 1336
	case '6':
		f1, f2 = 770, 1477
	case 'B', 'b':
		f1, f2 = 770, 1633
	case '7':
		f1, f2 = 852, 1209
	case '8':
		f1, f2 = 852, 1336
	case '9':
		f1, f2 = 852, 1477
	case 'C', 'c':
		f1, f2 = 852, 1633
	case '*':
		f1, f2 = 941, 1209
	case '0':
		f1, f2 = 941, 1336
	case '#':
		f1, f2 = 941, 1477
	case 'D', 'd':
		f1, f2 = 941, 1633
	default:
		return nil
	}
	if durationMs <= 0 {
		durationMs = 160
	}
	count := (rtpSampleRate * durationMs) / 1000
	out := make([]int16, count)
	for i := range out {
		t := float64(i) / float64(rtpSampleRate)
		v := 0.5 * (math.Sin(2*math.Pi*f1*t) + math.Sin(2*math.Pi*f2*t))
		out[i] = int16(5000 * v)
	}
	return out
}

func linearToALaw(sample int16) byte {
	pcm := int(sample)
	mask := 0xD5
	if pcm < 0 {
		pcm = -pcm
		if pcm > 32767 {
			pcm = 32767
		}
		mask = 0x55
	}
	if pcm < 256 {
		return byte((pcm >> 4) ^ mask)
	}
	seg := 1
	for val := pcm >> 9; val > 0 && seg < 7; val >>= 1 {
		seg++
	}
	mantissa := (pcm >> (seg + 3)) & 0x0f
	return byte(((seg << 4) | mantissa) ^ mask)
}

func aLawToLinear(alaw byte) int16 {
	v := int(alaw ^ 0x55)
	sign := v & 0x80
	seg := (v & 0x70) >> 4
	val := ((v & 0x0f) << 4) + 8
	if seg > 0 {
		val += 0x100
		if seg > 1 {
			val <<= seg - 1
		}
	}
	if sign != 0 {
		return int16(val)
	}
	return int16(-val)
}

func linearToMuLaw(sample int16) byte {
	const bias = 0x84
	const clip = 32635
	pcm := int(sample)
	sign := 0
	if pcm < 0 {
		pcm = -pcm
		sign = 0x80
	}
	if pcm > clip {
		pcm = clip
	}
	pcm += bias
	exp := 7
	for mask := 0x4000; (pcm&mask) == 0 && exp > 0; mask >>= 1 {
		exp--
	}
	mantissa := (pcm >> (exp + 3)) & 0x0f
	return ^byte(sign | (exp << 4) | mantissa)
}

func muLawToLinear(ulaw byte) int16 {
	v := ^ulaw
	sign := v & 0x80
	exp := (v >> 4) & 0x07
	mantissa := v & 0x0f
	sample := ((int(mantissa) << 3) + 0x84) << exp
	sample -= 0x84
	if sign != 0 {
		return int16(-sample)
	}
	return int16(sample)
}
