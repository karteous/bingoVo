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

type mockBackend struct {
	mu         sync.Mutex
	devices    []DeviceBrief
	dialed     []string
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
