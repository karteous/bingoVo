package sipgateway

import (
	"bufio"
	"bytes"
	"context"
	"crypto/md5"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestDigestChallengeSelectionAndCalculation(t *testing.T) {
	resp := &sipMessage{
		IsResponse: true,
		StatusCode: 401,
		Headers: map[string][]string{
			"www-authenticate": {
				`Digest realm="sip.linphone.org", nonce="abc123", algorithm=MD5, qop="auth"`,
				`Digest realm="sip.linphone.org", nonce="abc123", opaque="op1", algorithm=SHA-256, qop="auth"`,
			},
		},
	}
	ch, ok := selectDigestChallenge(resp)
	if !ok {
		t.Fatal("expected digest challenge")
	}
	if !strings.EqualFold(ch.Algorithm, "SHA-256") {
		t.Fatalf("expected SHA-256 preferred over MD5, got %q", ch.Algorithm)
	}

	hdr := buildDigestAuthorizationHeader(ch, "gwuser", "secret", "REGISTER", "sip:sip.linphone.org", "cnonce1", 1)
	if !strings.HasPrefix(hdr, "Authorization: Digest ") {
		t.Fatalf("unexpected header prefix: %q", hdr)
	}

	ha1Sum := sha256.Sum256([]byte("gwuser:sip.linphone.org:secret"))
	ha2Sum := sha256.Sum256([]byte("REGISTER:sip:sip.linphone.org"))
	expectedRaw := hex.EncodeToString(ha1Sum[:]) + ":abc123:00000001:cnonce1:auth:" + hex.EncodeToString(ha2Sum[:])
	expectedSum := sha256.Sum256([]byte(expectedRaw))
	expectedResp := hex.EncodeToString(expectedSum[:])
	if !strings.Contains(hdr, `response="`+expectedResp+`"`) {
		t.Fatalf("SHA-256 digest mismatch, got %s", hdr)
	}

	// Verify MD5 path as well.
	chMD5, err := parseDigestChallenge(`Digest realm="test", nonce="n1", algorithm=MD5, qop="auth"`, true)
	if err != nil {
		t.Fatalf("parse MD5 challenge: %v", err)
	}
	proxyHdr := buildDigestAuthorizationHeader(chMD5, "u", "p", "INVITE", "sip:bob@test", "c1", 1)
	if !strings.HasPrefix(proxyHdr, "Proxy-Authorization: Digest ") {
		t.Fatalf("expected Proxy-Authorization for proxy challenge, got %q", proxyHdr)
	}
	m1 := md5.Sum([]byte("u:test:p"))
	m2 := md5.Sum([]byte("INVITE:sip:bob@test"))
	m3 := md5.Sum([]byte(hex.EncodeToString(m1[:]) + ":n1:00000001:c1:auth:" + hex.EncodeToString(m2[:])))
	if !strings.Contains(proxyHdr, `response="`+hex.EncodeToString(m3[:])+`"`) {
		t.Fatalf("MD5 digest mismatch, got %s", proxyHdr)
	}
}

func TestReadSIPMessageStreamAndCompactHeaders(t *testing.T) {
	raw := "\r\n\r\n" +
		"MESSAGE sip:gw@[2001:db8::1]:5061 SIP/2.0\r\n" +
		"v: SIP/2.0/TLS [2001:db8::2]:5061;branch=z9hG4bK1\r\n" +
		"f: <sip:me@sip.linphone.org>;tag=t1\r\n" +
		"t: <sip:gw@sip.linphone.org>\r\n" +
		"i: call-1\r\n" +
		"CSeq: 1 MESSAGE\r\n" +
		"c: text/plain\r\n" +
		"l: 5\r\n" +
		"\r\n" +
		"10086"

	br := bufio.NewReader(strings.NewReader(raw))
	msg, err := readSIPMessage(br)
	if err != nil {
		t.Fatalf("readSIPMessage: %v", err)
	}
	if msg.Method != "MESSAGE" || msg.value("Call-ID") != "call-1" || string(msg.Body) != "10086" {
		t.Fatalf("unexpected parsed message: %+v body=%q", msg, string(msg.Body))
	}
}

func TestIPv6FormattingAndSDPRTP(t *testing.T) {
	if got := formatHostPort("2001:db8::1", 5061); got != "[2001:db8::1]:5061" {
		t.Fatalf("formatHostPort IPv6 = %q", got)
	}
	if got := formatURIHost("2001:db8::1"); got != "[2001:db8::1]" {
		t.Fatalf("formatURIHost IPv6 = %q", got)
	}
	if got := formatURIHost("sip.linphone.org"); got != "sip.linphone.org" {
		t.Fatalf("formatURIHost domain = %q", got)
	}

	// Test G.711 round-trip and SDP IN IP6 generation.
	ip := net.ParseIP("127.0.0.1")
	s1, err := newRTPSession(ip, 0, 0)
	if err != nil {
		t.Fatalf("newRTPSession s1: %v", err)
	}
	defer s1.Close()

	s2, err := newRTPSession(ip, 0, 0)
	if err != nil {
		t.Fatalf("newRTPSession s2: %v", err)
	}
	defer s2.Close()

	sdpIPv6 := s1.offerSDP(net.ParseIP("2001:db8::10"))
	if !bytes.Contains(sdpIPv6, []byte("c=IN IP6 2001:db8::10\r\n")) {
		t.Fatalf("expected IN IP6 in SDP, got:\n%s", string(sdpIPv6))
	}

	if err := s1.configureRemote(s2.offerSDP(ip)); err != nil {
		t.Fatalf("s1 configureRemote: %v", err)
	}
	if err := s2.configureRemote(s1.answerSDP(ip)); err != nil {
		t.Fatalf("s2 configureRemote: %v", err)
	}

	pcm := GenerateTonePCM(440, 20)
	if err := s1.WritePCM(pcm); err != nil {
		t.Fatalf("s1 WritePCM: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	got, err := s2.ReadPCM(ctx)
	if err != nil {
		t.Fatalf("s2 ReadPCM: %v", err)
	}
	if len(got) != rtpPacketSamples {
		t.Fatalf("expected %d samples, got %d", rtpPacketSamples, len(got))
	}

	// Verify RFC 4733 DTMF parsing.
	pkt := make([]byte, 16)
	pkt[0] = 0x80
	pkt[1] = 101
	binary.BigEndian.PutUint16(pkt[2:4], 1)
	binary.BigEndian.PutUint32(pkt[4:8], 1600)
	binary.BigEndian.PutUint32(pkt[8:12], 0x1234)
	pkt[12] = 11   // '#'
	pkt[13] = 0x80 // End bit
	if _, err := s1.conn.WriteToUDP(pkt, &net.UDPAddr{IP: ip, Port: s2.LocalPort()}); err != nil {
		t.Fatalf("send DTMF packet: %v", err)
	}
	select {
	case digit := <-s2.DTMF():
		if digit != '#' {
			t.Fatalf("expected DTMF '#', got %q", digit)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for RFC 4733 DTMF")
	}
}

type mockCallMedia struct {
	mu      sync.Mutex
	inCh    chan []int16
	written [][]int16
	closed  bool
	closeCh chan struct{}
	once    sync.Once
}

func newMockCallMedia() *mockCallMedia {
	return &mockCallMedia{
		inCh:    make(chan []int16, 16),
		closeCh: make(chan struct{}),
	}
}

func (m *mockCallMedia) ReadPCM(ctx context.Context) ([]int16, error) {
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-m.closeCh:
		return nil, io.EOF
	case s := <-m.inCh:
		return s, nil
	}
}

func (m *mockCallMedia) WritePCM(samples []int16) error {
	m.mu.Lock()
	m.written = append(m.written, append([]int16(nil), samples...))
	m.mu.Unlock()
	return nil
}

func (m *mockCallMedia) Close() error {
	m.once.Do(func() {
		m.mu.Lock()
		m.closed = true
		m.mu.Unlock()
		close(m.closeCh)
	})
	return nil
}

type mockSentSMS struct {
	deviceID string
	phone    string
	body     string
}

type mockBackend struct {
	mu         sync.Mutex
	devices    []DeviceBrief
	dialed     []string
	sentSMS    []mockSentSMS
	sendSMSErr error
	answered   bool
	hungUp     bool
	alive      bool
	media      *mockCallMedia
	dtmfDigits []byte
}

func (b *mockBackend) ListDevices(context.Context) []DeviceBrief {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]DeviceBrief(nil), b.devices...)
}

func (b *mockBackend) AnswerIncoming(context.Context, IncomingCall) (string, CallMedia, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.answered = true
	b.alive = true
	if b.media == nil {
		b.media = newMockCallMedia()
	}
	return "cell-call-1", b.media, nil
}

func (b *mockBackend) DialOutbound(_ context.Context, deviceID, number string) (string, string, string, CallMedia, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.dialed = append(b.dialed, deviceID+":"+number)
	b.alive = true
	if b.media == nil {
		b.media = newMockCallMedia()
	}
	return "SIM1", "vowifi", "dial-1", b.media, nil
}

func (b *mockBackend) OpenCallMedia(context.Context, string, string, string) (CallMedia, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.media == nil {
		b.media = newMockCallMedia()
	}
	return b.media, nil
}

func (b *mockBackend) HangupCall(context.Context, string, string, string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.hungUp = true
	b.alive = false
	if b.media != nil {
		_ = b.media.Close()
	}
	return nil
}

func (b *mockBackend) SendDTMF(_ context.Context, _, _, _ string, digit byte) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.dtmfDigits = append(b.dtmfDigits, digit)
	return nil
}

func (b *mockBackend) SendSMS(_ context.Context, deviceID, phone, body string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.sendSMSErr != nil {
		return b.sendSMSErr
	}
	b.sentSMS = append(b.sentSMS, mockSentSMS{
		deviceID: deviceID,
		phone:    phone,
		body:     body,
	})
	return nil
}

func (b *mockBackend) IsCallAlive(context.Context, string, string, string) (bool, string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.alive, "active"
}

func (b *mockBackend) StartBridgeRecord(context.Context, string, string, string, string) (int64, Recorder, time.Time) {
	return 0, nil, time.Now()
}

func (b *mockBackend) FinishBridgeRecord(string, int64, time.Time, Recorder) {}

func TestGatewayEndToEndRegisterIncomingAndMessageDial(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()

	_, portStr, _ := net.SplitHostPort(ln.Addr().String())
	var port int
	_, _ = fmt.Sscanf(portStr, "%d", &port)

	serverConnCh := make(chan net.Conn, 1)
	go func() {
		c, acceptErr := ln.Accept()
		if acceptErr == nil {
			serverConnCh <- c
		}
	}()

	backend := &mockBackend{
		devices: []DeviceBrief{{ID: "dev1", Name: "SIM1", Online: true, Transport: "vowifi"}},
		alive:   true,
	}
	gw := New(backend, nil)
	gw.ApplyConfig(Config{
		Enabled:         true,
		Server:          "127.0.0.1",
		Port:            port,
		Transport:       "tcp",
		Network:         "ipv4",
		Domain:          "sip.test",
		Username:        "vocat_gw",
		Password:        "pw123",
		TargetURI:       "sip:iphone@sip.test",
		RegisterExpires: 300,
	})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go gw.Start(ctx)

	var srvConn net.Conn
	select {
	case srvConn = <-serverConnCh:
	case <-time.After(3 * time.Second):
		t.Fatal("gateway did not connect to mock SIP server")
	}
	defer srvConn.Close()
	br := bufio.NewReader(srvConn)

	// 1. Expect REGISTER -> reply 401 SHA-256 -> expect authenticated REGISTER -> reply 200 OK.
	reg1, err := readSIPMessage(br)
	if err != nil || reg1.Method != "REGISTER" {
		t.Fatalf("expected initial REGISTER, got %+v err=%v", reg1, err)
	}
	_, _ = srvConn.Write(buildSIPResponse(reg1, 401, "Unauthorized", "srv1", []string{
		`WWW-Authenticate: Digest realm="sip.test", nonce="n123", algorithm=SHA-256, qop="auth"`,
	}, nil))

	reg2, err := readSIPMessage(br)
	if err != nil || reg2.Method != "REGISTER" || !strings.Contains(reg2.value("Authorization"), "SHA-256") {
		t.Fatalf("expected authenticated REGISTER, got %+v err=%v", reg2, err)
	}
	_, _ = srvConn.Write(buildSIPResponse(reg2, 200, "OK", "srv1", []string{"Expires: 300"}, nil))

	deadline := time.Now().Add(2 * time.Second)
	for gw.Status().State != "registered" && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if gw.Status().State != "registered" {
		t.Fatalf("expected registered state, got %+v", gw.Status())
	}

	// 2. Test incoming call forwarding -> 200 OK -> ACK -> BYE.
	gw.HandleIncomingCall(IncomingCall{
		DeviceID:    "dev1",
		DeviceLabel: "SIM1",
		CallID:      "ims-1",
		Caller:      "+8613800138000",
		Transport:   "vowifi",
	})

	inv, err := readSIPMessage(br)
	if err != nil || inv.Method != "INVITE" {
		t.Fatalf("expected INVITE to phone, got %+v err=%v", inv, err)
	}
	if !strings.Contains(inv.value("From"), "[SIM1] +8613800138000") {
		t.Fatalf("expected device label + caller in From display name, got %q", inv.value("From"))
	}

	// Prepare peer RTP socket to answer the INVITE.
	peerRTP, err := newRTPSession(net.ParseIP("127.0.0.1"), 0, 0)
	if err != nil {
		t.Fatalf("peerRTP: %v", err)
	}
	defer peerRTP.Close()
	if err := peerRTP.configureRemote(inv.Body); err != nil {
		t.Fatalf("peerRTP configureRemote: %v", err)
	}

	_, _ = srvConn.Write(buildSIPResponse(inv, 200, "OK", "phone1", []string{
		"Contact: <sip:iphone@127.0.0.1>",
		"Content-Type: application/sdp",
	}, peerRTP.answerSDP(net.ParseIP("127.0.0.1"))))

	ack, err := readSIPMessage(br)
	if err != nil || ack.Method != "ACK" {
		t.Fatalf("expected ACK, got %+v err=%v", ack, err)
	}

	// Give the bridge a moment to answer the modem/VoWiFi call.
	time.Sleep(100 * time.Millisecond)
	backend.mu.Lock()
	answered := backend.answered
	backend.mu.Unlock()
	if !answered {
		t.Fatal("expected backend AnswerIncoming to be called")
	}

	// Send BYE from phone -> expect 200 OK and backend HangupCall.
	byeReq := buildSIPRequest("BYE", "sip:vocat_gw@127.0.0.1", []string{
		"Via: SIP/2.0/TCP 127.0.0.1:5060;branch=z9hG4bKbye1",
		"Max-Forwards: 70",
		"From: " + inv.value("To") + ";tag=phone1",
		"To: " + inv.value("From"),
		"Call-ID: " + inv.value("Call-ID"),
		"CSeq: 1 BYE",
	}, nil)
	_, _ = srvConn.Write(byeReq)

	byeResp, err := readSIPMessage(br)
	if err != nil || !byeResp.IsResponse || byeResp.StatusCode != 200 {
		t.Fatalf("expected 200 OK for BYE, got %+v err=%v", byeResp, err)
	}
	time.Sleep(100 * time.Millisecond)
	backend.mu.Lock()
	hungUp := backend.hungUp
	backend.mu.Unlock()
	if !hungUp {
		t.Fatal("expected backend HangupCall on BYE")
	}

	// 3. Test unauthorized MESSAGE -> 403 Forbidden.
	unauthMsg := buildSIPRequest("MESSAGE", "sip:vocat_gw@sip.test", []string{
		"Via: SIP/2.0/TCP 127.0.0.1:5060;branch=z9hG4bKm1",
		"Max-Forwards: 70",
		"From: <sip:stranger@sip.test>;tag=s1",
		"To: <sip:vocat_gw@sip.test>",
		"Call-ID: msg-unauth",
		"CSeq: 1 MESSAGE",
		"Content-Type: text/plain",
	}, []byte("10086"))
	_, _ = srvConn.Write(unauthMsg)
	unauthResp, err := readSIPMessage(br)
	if err != nil || unauthResp.StatusCode != 403 {
		t.Fatalf("expected 403 for unauthorized MESSAGE, got %+v err=%v", unauthResp, err)
	}

	// 4. Test authorized MESSAGE dial -> 200 OK + DialOutbound + INVITE back to phone.
	authMsg := buildSIPRequest("MESSAGE", "sip:vocat_gw@sip.test", []string{
		"Via: SIP/2.0/TCP 127.0.0.1:5060;branch=z9hG4bKm2",
		"Max-Forwards: 70",
		"From: <sip:iphone@sip.test>;tag=p1",
		"To: <sip:vocat_gw@sip.test>",
		"Call-ID: msg-auth",
		"CSeq: 2 MESSAGE",
		"Content-Type: text/plain",
	}, []byte("10086"))
	_, _ = srvConn.Write(authMsg)
	authResp, err := readSIPMessage(br)
	if err != nil || authResp.StatusCode != 200 {
		t.Fatalf("expected 200 for authorized MESSAGE, got %+v err=%v", authResp, err)
	}
	callbackInv, err := readSIPMessage(br)
	if err != nil || callbackInv.Method != "INVITE" {
		t.Fatalf("expected callback INVITE after MESSAGE dial, got %+v err=%v", callbackInv, err)
	}
	backend.mu.Lock()
	dialed := append([]string(nil), backend.dialed...)
	backend.mu.Unlock()
	if len(dialed) != 1 || dialed[0] != "dev1:10086" {
		t.Fatalf("expected dialed dev1:10086, got %v", dialed)
	}
}

func TestSRTPProtectUnprotectAndTamper(t *testing.T) {
	for _, suite := range []string{srtpSuiteAESCM128HMACSHA180, srtpSuiteAESCM128HMACSHA132} {
		c, err := generateSDPCrypto(1, suite)
		if err != nil {
			t.Fatalf("generateSDPCrypto %s: %v", suite, err)
		}
		parsed, ok := parseSDPCryptoLine(c.AttributeLine())
		if !ok || parsed.Tag != 1 || parsed.Suite != suite {
			t.Fatalf("parseSDPCryptoLine failed: ok=%v parsed=%+v", ok, parsed)
		}

		tx, err := newSRTPContext(suite, parsed.MasterKey, parsed.MasterSalt)
		if err != nil {
			t.Fatalf("newSRTPContext tx: %v", err)
		}
		rx, err := newSRTPContext(suite, parsed.MasterKey, parsed.MasterSalt)
		if err != nil {
			t.Fatalf("newSRTPContext rx: %v", err)
		}

		pkt := make([]byte, 12+160)
		pkt[0] = 0x80
		pkt[1] = 8
		binary.BigEndian.PutUint16(pkt[2:4], 65535)
		binary.BigEndian.PutUint32(pkt[4:8], 160)
		binary.BigEndian.PutUint32(pkt[8:12], 0xdeadbeef)
		for i := 12; i < len(pkt); i++ {
			pkt[i] = byte(i)
		}

		enc, err := tx.Protect(pkt)
		if err != nil {
			t.Fatalf("Protect: %v", err)
		}
		dec, err := rx.Unprotect(enc)
		if err != nil {
			t.Fatalf("Unprotect: %v", err)
		}
		if !bytes.Equal(dec, pkt) {
			t.Fatalf("decrypted packet mismatch for %s", suite)
		}

		// Verify sequence rollover across 65535 -> 0.
		pkt2 := append([]byte(nil), pkt...)
		binary.BigEndian.PutUint16(pkt2[2:4], 0)
		enc2, err := tx.Protect(pkt2)
		if err != nil {
			t.Fatalf("Protect rollover: %v", err)
		}
		dec2, err := rx.Unprotect(enc2)
		if err != nil || !bytes.Equal(dec2, pkt2) {
			t.Fatalf("Unprotect rollover failed: err=%v", err)
		}

		// Tampering must fail authentication.
		tampered := append([]byte(nil), enc2...)
		tampered[15] ^= 0x01
		if _, err := rx.Unprotect(tampered); err == nil {
			t.Fatalf("expected tampered packet to fail auth for %s", suite)
		}
	}
}

func TestSDES_SRTP_RTPSessionRoundTrip(t *testing.T) {
	ip := net.ParseIP("127.0.0.1")
	offerer, err := newRTPSession(ip, 0, 0)
	if err != nil {
		t.Fatalf("offerer: %v", err)
	}
	defer offerer.Close()
	if err := offerer.enableOfferSRTP(); err != nil {
		t.Fatalf("enableOfferSRTP: %v", err)
	}

	answerer, err := newRTPSession(ip, 0, 0)
	if err != nil {
		t.Fatalf("answerer: %v", err)
	}
	defer answerer.Close()

	offer := offerer.offerSDP(ip)
	if !bytes.Contains(offer, []byte("RTP/SAVP")) || !bytes.Contains(offer, []byte("a=crypto:1 AES_CM_128_HMAC_SHA1_80 inline:")) {
		t.Fatalf("expected SRTP offer SDP, got:\n%s", string(offer))
	}
	if err := answerer.configureRemote(offer); err != nil {
		t.Fatalf("answerer configureRemote: %v", err)
	}
	answer := answerer.answerSDP(ip)
	if !bytes.Contains(answer, []byte("a=crypto:1 AES_CM_128_HMAC_SHA1_80 inline:")) {
		t.Fatalf("expected SRTP answer SDP, got:\n%s", string(answer))
	}
	if err := offerer.configureRemote(answer); err != nil {
		t.Fatalf("offerer configureRemote: %v", err)
	}

	if err := offerer.WritePCM(GenerateTonePCM(440, 20)); err != nil {
		t.Fatalf("offerer WritePCM: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	got, err := answerer.ReadPCM(ctx)
	if err != nil || len(got) != rtpPacketSamples {
		t.Fatalf("answerer ReadPCM failed: len=%d err=%v", len(got), err)
	}
}

func TestGatewayInboundSRTPInviteAndFallback488(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()

	_, portStr, _ := net.SplitHostPort(ln.Addr().String())
	var port int
	_, _ = fmt.Sscanf(portStr, "%d", &port)

	serverConnCh := make(chan net.Conn, 1)
	go func() {
		if c, acceptErr := ln.Accept(); acceptErr == nil {
			serverConnCh <- c
		}
	}()

	backend := &mockBackend{
		devices: []DeviceBrief{{ID: "dev1", Name: "SIM1", Online: true, Transport: "cellular"}},
		alive:   true,
	}
	gw := New(backend, nil)
	gw.ApplyConfig(Config{
		Enabled:         true,
		Server:          "127.0.0.1",
		Port:            port,
		Transport:       "tcp",
		Network:         "ipv4",
		Domain:          "sip.test",
		Username:        "biingovo",
		Password:        "pw123",
		TargetURI:       "sip:hausng@sip.test",
		RegisterExpires: 300,
	})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go gw.Start(ctx)

	var srvConn net.Conn
	select {
	case srvConn = <-serverConnCh:
	case <-time.After(3 * time.Second):
		t.Fatal("gateway did not connect")
	}
	defer srvConn.Close()
	br := bufio.NewReader(srvConn)

	reg, err := readSIPMessage(br)
	if err != nil || reg.Method != "REGISTER" {
		t.Fatalf("expected REGISTER, got %+v err=%v", reg, err)
	}
	_, _ = srvConn.Write(buildSIPResponse(reg, 200, "OK", "srv1", []string{"Expires: 300"}, nil))

	deadline := time.Now().Add(2 * time.Second)
	for gw.Status().State != "registered" && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}

	// 1. Simulate iOS Linphone calling biingovo with RTP/SAVPF + a=crypto + Record-Route.
	callerRTP, err := newRTPSession(net.ParseIP("127.0.0.1"), 0, 0)
	if err != nil {
		t.Fatalf("callerRTP: %v", err)
	}
	defer callerRTP.Close()
	if err := callerRTP.enableOfferSRTP(); err != nil {
		t.Fatalf("callerRTP enableOfferSRTP: %v", err)
	}
	offer := bytes.Replace(callerRTP.offerSDP(net.ParseIP("127.0.0.1")), []byte("RTP/SAVP "), []byte("RTP/SAVPF "), 1)

	inInv := buildSIPRequest("INVITE", "sip:biingovo@127.0.0.1", []string{
		"Via: SIP/2.0/TCP 127.0.0.1:5060;branch=z9hG4bKin1",
		"Record-Route: <sip:127.0.0.1;lr>",
		"Max-Forwards: 70",
		"From: <sip:hausng@sip.test>;tag=ios1",
		"To: <sip:biingovo@sip.test>",
		"Call-ID: inbound-srtp-1",
		"CSeq: 1 INVITE",
		"Contact: <sip:hausng@127.0.0.1>",
		"Content-Type: application/sdp",
	}, offer)
	_, _ = srvConn.Write(inInv)

	var resp200 *sipMessage
	for {
		m, readErr := readSIPMessage(br)
		if readErr != nil {
			t.Fatalf("read response to inbound SRTP INVITE: %v", readErr)
		}
		if m.StatusCode == 100 {
			continue
		}
		resp200 = m
		break
	}
	if resp200.StatusCode != 200 {
		t.Fatalf("expected 200 OK for RTP/SAVPF INVITE, got %d %s", resp200.StatusCode, resp200.Reason)
	}
	if resp200.value("Record-Route") != "<sip:127.0.0.1;lr>" {
		t.Fatalf("expected Record-Route preserved in 200 OK, got %q", resp200.value("Record-Route"))
	}
	if !bytes.Contains(resp200.Body, []byte("RTP/SAVPF")) || !bytes.Contains(resp200.Body, []byte("a=crypto:1 AES_CM_128_HMAC_SHA1_80 inline:")) {
		t.Fatalf("expected RTP/SAVPF + a=crypto in 200 OK SDP, got:\n%s", string(resp200.Body))
	}

	// Hang up inbound call cleanly.
	_, _ = srvConn.Write(buildSIPRequest("BYE", "sip:biingovo@127.0.0.1", []string{
		"Via: SIP/2.0/TCP 127.0.0.1:5060;branch=z9hG4bKbye2",
		"Max-Forwards: 70",
		"From: <sip:hausng@sip.test>;tag=ios1",
		"To: " + resp200.value("To"),
		"Call-ID: inbound-srtp-1",
		"CSeq: 2 BYE",
	}, nil))
	byeResp, err := readSIPMessage(br)
	if err != nil || byeResp.StatusCode != 200 {
		t.Fatalf("expected 200 OK for BYE, got %+v err=%v", byeResp, err)
	}
	time.Sleep(50 * time.Millisecond)

	// 2. Outbound TestCall: first INVITE offers RTP/SAVP -> mock returns 488 -> gateway retries plain RTP/AVP.
	if err := gw.TestCall(context.Background()); err != nil {
		t.Fatalf("TestCall: %v", err)
	}
	inv1, err := readSIPMessage(br)
	if err != nil || inv1.Method != "INVITE" || !bytes.Contains(inv1.Body, []byte("RTP/SAVP")) {
		t.Fatalf("expected first INVITE with RTP/SAVP, got %+v err=%v", inv1, err)
	}
	_, _ = srvConn.Write(buildSIPResponse(inv1, 488, "Not Acceptable Here", "ios2", nil, nil))

	ack1, err := readSIPMessage(br)
	if err != nil || ack1.Method != "ACK" {
		t.Fatalf("expected ACK for 488, got %+v err=%v", ack1, err)
	}

	inv2, err := readSIPMessage(br)
	if err != nil || inv2.Method != "INVITE" || !bytes.Contains(inv2.Body, []byte("RTP/AVP")) {
		t.Fatalf("expected fallback INVITE with RTP/AVP, got %+v err=%v", inv2, err)
	}
	plainPeer, err := newRTPSession(net.ParseIP("127.0.0.1"), 0, 0)
	if err != nil {
		t.Fatalf("plainPeer: %v", err)
	}
	defer plainPeer.Close()
	if err := plainPeer.configureRemote(inv2.Body); err != nil {
		t.Fatalf("plainPeer configureRemote: %v", err)
	}
	_, _ = srvConn.Write(buildSIPResponse(inv2, 200, "OK", "ios2", []string{
		"Contact: <sip:hausng@127.0.0.1>",
		"Content-Type: application/sdp",
	}, plainPeer.answerSDP(net.ParseIP("127.0.0.1"))))
	ack2, err := readSIPMessage(br)
	if err != nil || ack2.Method != "ACK" {
		t.Fatalf("expected ACK for 200 OK, got %+v err=%v", ack2, err)
	}
}

func TestExtractSIPMessageText(t *testing.T) {
	tests := []struct {
		name        string
		contentType string
		body        string
		wantText    string
		wantOK      bool
	}{
		{
			name:        "plain text",
			contentType: "text/plain; charset=utf-8",
			body:        "  10086 \r\n",
			wantText:    "10086",
			wantOK:      true,
		},
		{
			name:        "empty content type",
			contentType: "",
			body:        "设备",
			wantText:    "设备",
			wantOK:      true,
		},
		{
			name:        "cpim plain text",
			contentType: "message/cpim",
			body: "From: <sip:hausng@sip.linphone.org>\r\n" +
				"To: <sip:bingovo@sip.linphone.org>\r\n" +
				"NS: imdn <urn:ietf:params:imdn>\r\n" +
				"\r\n" +
				"Content-Type: text/plain; charset=utf-8\r\n" +
				"Content-Length: 5\r\n" +
				"\r\n" +
				"10086",
			wantText: "10086",
			wantOK:   true,
		},
		{
			name:        "cpim imdn delivery receipt",
			contentType: "message/cpim",
			body: "From: <sip:hausng@sip.linphone.org>\r\n" +
				"To: <sip:bingovo@sip.linphone.org>\r\n" +
				"\r\n" +
				"Content-Type: message/imdn+xml\r\n" +
				"\r\n" +
				`<imdn xmlns="urn:ietf:params:xml:ns:imdn"><message-id>123</message-id><delivery-notification><status><delivered/></status></delivery-notification></imdn>`,
			wantOK: false,
		},
		{
			name:        "direct imdn and iscomposing",
			contentType: "message/imdn+xml",
			body:        "<imdn/>",
			wantOK:      false,
		},
		{
			name:        "direct iscomposing",
			contentType: "application/im-iscomposing+xml",
			body:        "<isComposing/>",
			wantOK:      false,
		},
		{
			name:        "malformed cpim missing blank line",
			contentType: "message/cpim",
			body:        "From: <sip:a@b>\r\nTo: <sip:c@d>\r\n10086",
			wantOK:      false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := extractSIPMessageText(tc.contentType, []byte(tc.body))
			if ok != tc.wantOK || got != tc.wantText {
				t.Fatalf("extractSIPMessageText(%q) = (%q, %v), want (%q, %v)", tc.contentType, got, ok, tc.wantText, tc.wantOK)
			}
		})
	}
}

func TestAnswerSDPRejectsExtraMediaLines(t *testing.T) {
	ip := net.ParseIP("127.0.0.1")
	s, err := newRTPSession(ip, 0, 0)
	if err != nil {
		t.Fatalf("newRTPSession: %v", err)
	}
	defer s.Close()

	offer := strings.Join([]string{
		"v=0",
		"o=yak 1 1 IN IP4 127.0.0.1",
		"s=yak",
		"c=IN IP4 127.0.0.1",
		"t=0 0",
		"m=audio 40000 RTP/AVP 8 0 101",
		"a=rtpmap:8 PCMA/8000",
		"a=rtpmap:0 PCMU/8000",
		"a=rtpmap:101 telephone-event/8000",
		"m=video 50002 RTP/AVP 96",
		"a=rtpmap:96 H264/90000",
		"",
	}, "\r\n")

	if err := s.configureRemote([]byte(offer)); err != nil {
		t.Fatalf("configureRemote: %v", err)
	}
	answer := string(s.answerSDP(ip))
	var mLines []string
	for _, line := range strings.Split(strings.ReplaceAll(answer, "\r\n", "\n"), "\n") {
		if strings.HasPrefix(line, "m=") {
			mLines = append(mLines, line)
		}
	}
	if len(mLines) != 2 {
		t.Fatalf("expected 2 m= lines in answer, got %d:\n%s", len(mLines), answer)
	}
	wantAudio := fmt.Sprintf("m=audio %d RTP/AVP 8 101", s.LocalPort())
	if mLines[0] != wantAudio {
		t.Fatalf("first m= line = %q, want %q", mLines[0], wantAudio)
	}
	if mLines[1] != "m=video 0 RTP/AVP 96" {
		t.Fatalf("second m= line = %q, want %q", mLines[1], "m=video 0 RTP/AVP 96")
	}
}

func TestALawRoundTripAccuracy(t *testing.T) {
	samples := []int16{0, 100, -100, 256, -256, 512, -512, 1024, -1024, 4096, -4096, 16384, -16384, 30000, -30000}
	for _, v := range samples {
		decoded := aLawToLinear(linearToALaw(v))
		if v > 0 && decoded <= 0 {
			t.Fatalf("aLaw round-trip sign mismatch for %d: got %d", v, decoded)
		}
		if v < 0 && decoded >= 0 {
			t.Fatalf("aLaw round-trip sign mismatch for %d: got %d", v, decoded)
		}
		diff := int(decoded) - int(v)
		if diff < 0 {
			diff = -diff
		}
		absV := int(v)
		if absV < 0 {
			absV = -absV
		}
		maxErr := absV/16 + 16
		if maxErr < 16 {
			maxErr = 16
		}
		if diff > maxErr {
			t.Fatalf("aLaw round-trip error too large for %d: decoded=%d diff=%d maxErr=%d", v, decoded, diff, maxErr)
		}
	}
}

func TestFakeIPBenchDetectionAndBindIP(t *testing.T) {
	cases := []struct {
		ip   string
		want bool
	}{
		{"198.18.0.1", true},
		{"198.19.255.254", true},
		{"192.168.1.10", false},
		{"176.31.149.179", false},
		{"::1", false},
	}
	for _, tc := range cases {
		if got := isFakeIPBenchRange(net.ParseIP(tc.ip)); got != tc.want {
			t.Fatalf("isFakeIPBenchRange(%s) = %v, want %v", tc.ip, got, tc.want)
		}
	}
	sess := &sipSession{localIP: net.ParseIP("198.18.0.1")}
	if got := sess.localBindIP(); !got.Equal(net.IPv4zero) {
		t.Fatalf("localBindIP() for Fake-IP = %v, want 0.0.0.0", got)
	}
}
