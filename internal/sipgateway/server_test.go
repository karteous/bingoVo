package sipgateway

import (
	"bufio"
	"context"
	"fmt"
	"net"
	"strings"
	"testing"
	"time"
)

func reserveFreeLoopbackPort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserve tcp port: %v", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	return port
}

func waitGatewayState(t *testing.T, gw *Gateway, wantState string, timeout time.Duration) Status {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		st := gw.Status()
		if st.State == wantState {
			return st
		}
		time.Sleep(20 * time.Millisecond)
	}
	st := gw.Status()
	t.Fatalf("timed out waiting for gateway state %q, got %q (lastErr=%q)", wantState, st.State, st.LastError)
	return st
}

func TestServerModeConfigValidation(t *testing.T) {
	cfg, err := NormalizeAndValidate(Config{
		Enabled:  true,
		Mode:     ModeServer,
		Username: "1000",
	})
	if err != nil {
		t.Fatalf("NormalizeAndValidate server mode: %v", err)
	}
	if cfg.Port != DefaultServerPort {
		t.Fatalf("expected default server port %d, got %d", DefaultServerPort, cfg.Port)
	}
	if cfg.Domain != "vocat" {
		t.Fatalf("expected default domain vocat, got %q", cfg.Domain)
	}
	if !cfg.IsServerMode() {
		t.Fatalf("expected IsServerMode() == true")
	}

	if _, err := NormalizeAndValidate(Config{
		Enabled: true,
		Mode:    ModeServer,
	}); err == nil {
		t.Fatal("expected error when server mode enabled without username")
	}
}

func TestServerDigestAuthAndRegisterLifecycle(t *testing.T) {
	port := reserveFreeLoopbackPort(t)
	backend := &mockBackend{
		devices: []DeviceBrief{{ID: "dev1", Name: "SIM1", Online: true, Transport: "cellular"}},
	}
	gw := New(backend, nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go gw.Start(ctx)

	gw.ApplyConfig(Config{
		Enabled:       true,
		Mode:          ModeServer,
		ListenAddress: "127.0.0.1",
		Network:       "ipv4",
		Port:          port,
		Domain:        "vocat.local",
		Username:      "1000",
		Password:      "s3cr3t",
	})

	waitGatewayState(t, gw, "connecting", 3*time.Second)

	conn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), 3*time.Second)
	if err != nil {
		t.Fatalf("dial server tcp: %v", err)
	}
	defer conn.Close()
	br := bufio.NewReader(conn)

	// 1. Unauthenticated REGISTER -> 401 with Digest challenge.
	regURI := "sip:vocat.local"
	reg1 := buildSIPRequest("REGISTER", regURI, []string{
		"Via: SIP/2.0/TCP 127.0.0.1:45001;branch=z9hG4bKreg1",
		"Max-Forwards: 70",
		"From: <sip:1000@vocat.local>;tag=p1",
		"To: <sip:1000@vocat.local>",
		"Call-ID: reg-call-1",
		"CSeq: 1 REGISTER",
		"Contact: <sip:1000@127.0.0.1:45001;transport=tcp>",
		"Expires: 300",
	}, nil)
	if _, err := conn.Write(reg1); err != nil {
		t.Fatalf("write reg1: %v", err)
	}
	resp1, err := readSIPMessage(br)
	if err != nil || resp1.StatusCode != 401 {
		t.Fatalf("expected 401 for unauth REGISTER, got resp=%+v err=%v", resp1, err)
	}
	ch, ok := selectDigestChallenge(resp1)
	if !ok {
		t.Fatalf("expected WWW-Authenticate challenge in 401, headers=%+v", resp1.Headers)
	}

	// 2. Wrong password -> 401.
	badAuth := buildDigestAuthorizationHeader(ch, "1000", "wrongpass", "REGISTER", regURI, "c1", 1)
	regBad := buildSIPRequest("REGISTER", regURI, []string{
		"Via: SIP/2.0/TCP 127.0.0.1:45001;branch=z9hG4bKreg2",
		"Max-Forwards: 70",
		"From: <sip:1000@vocat.local>;tag=p1",
		"To: <sip:1000@vocat.local>",
		"Call-ID: reg-call-1",
		"CSeq: 2 REGISTER",
		"Contact: <sip:1000@127.0.0.1:45001;transport=tcp>",
		"Expires: 300",
		badAuth,
	}, nil)
	if _, err := conn.Write(regBad); err != nil {
		t.Fatalf("write regBad: %v", err)
	}
	respBad, err := readSIPMessage(br)
	if err != nil || respBad.StatusCode != 401 {
		t.Fatalf("expected 401 for bad password, got resp=%+v err=%v", respBad, err)
	}

	// 3. Valid password -> 200 OK & gateway becomes registered.
	goodAuth := buildDigestAuthorizationHeader(ch, "1000", "s3cr3t", "REGISTER", regURI, "c2", 1)
	regGood := buildSIPRequest("REGISTER", regURI, []string{
		"Via: SIP/2.0/TCP 127.0.0.1:45001;branch=z9hG4bKreg3",
		"Max-Forwards: 70",
		"From: <sip:1000@vocat.local>;tag=p1",
		"To: <sip:1000@vocat.local>",
		"Call-ID: reg-call-1",
		"CSeq: 3 REGISTER",
		"Contact: <sip:1000@127.0.0.1:45001;transport=tcp>",
		"Expires: 300",
		goodAuth,
	}, nil)
	if _, err := conn.Write(regGood); err != nil {
		t.Fatalf("write regGood: %v", err)
	}
	respGood, err := readSIPMessage(br)
	if err != nil || respGood.StatusCode != 200 {
		t.Fatalf("expected 200 OK for valid REGISTER, got resp=%+v err=%v", respGood, err)
	}
	waitGatewayState(t, gw, "registered", 2*time.Second)

	// 4. Unregister (Expires: 0) -> 200 OK & gateway returns to connecting.
	unregAuth := buildDigestAuthorizationHeader(ch, "1000", "s3cr3t", "REGISTER", regURI, "c3", 2)
	unreg := buildSIPRequest("REGISTER", regURI, []string{
		"Via: SIP/2.0/TCP 127.0.0.1:45001;branch=z9hG4bKreg4",
		"Max-Forwards: 70",
		"From: <sip:1000@vocat.local>;tag=p1",
		"To: <sip:1000@vocat.local>",
		"Call-ID: reg-call-1",
		"CSeq: 4 REGISTER",
		"Contact: <sip:1000@127.0.0.1:45001;transport=tcp>",
		"Expires: 0",
		unregAuth,
	}, nil)
	if _, err := conn.Write(unreg); err != nil {
		t.Fatalf("write unreg: %v", err)
	}
	respUnreg, err := readSIPMessage(br)
	if err != nil || respUnreg.StatusCode != 200 {
		t.Fatalf("expected 200 OK for unregister, got resp=%+v err=%v", respUnreg, err)
	}
	waitGatewayState(t, gw, "connecting", 2*time.Second)
}

func TestServerDirectDialAndMultiCardPrefix(t *testing.T) {
	port := reserveFreeLoopbackPort(t)
	backend := &mockBackend{
		devices: []DeviceBrief{
			{ID: "dev1", Name: "SIM1", Online: true, Transport: "cellular"},
			{ID: "dev2", Name: "SIM2", Online: true, Transport: "cellular"},
		},
	}
	gw := New(backend, nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go gw.Start(ctx)

	gw.ApplyConfig(Config{
		Enabled:       true,
		Mode:          ModeServer,
		ListenAddress: "127.0.0.1",
		Network:       "ipv4",
		Port:          port,
		Domain:        "vocat",
		Username:      "1000",
		Password:      "pw123",
	})
	waitGatewayState(t, gw, "connecting", 3*time.Second)

	// Use UDP for direct dial test (including *2*10086 card selection + RTP round-trip).
	udpConn, err := net.DialUDP("udp4", nil, &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: port})
	if err != nil {
		t.Fatalf("dial server udp: %v", err)
	}
	defer udpConn.Close()

	phoneRTP, err := newRTPSession(net.ParseIP("127.0.0.1"), 0, 0)
	if err != nil {
		t.Fatalf("phoneRTP: %v", err)
	}
	defer phoneRTP.Close()

	inviteURI := "sip:*2*10086@vocat"
	offer := phoneRTP.offerSDP(net.ParseIP("127.0.0.1"))
	inv1 := buildSIPRequest("INVITE", inviteURI, []string{
		fmt.Sprintf("Via: SIP/2.0/UDP %s;branch=z9hG4bKinv1;rport", udpConn.LocalAddr().String()),
		"Max-Forwards: 70",
		"From: <sip:1000@vocat>;tag=phone1",
		fmt.Sprintf("To: <%s>", inviteURI),
		"Call-ID: direct-udp-1",
		"CSeq: 1 INVITE",
		fmt.Sprintf("Contact: <sip:1000@%s;transport=udp>", udpConn.LocalAddr().String()),
		"Content-Type: application/sdp",
	}, offer)
	if _, err := udpConn.Write(inv1); err != nil {
		t.Fatalf("write inv1: %v", err)
	}

	readUDPSIP := func() *sipMessage {
		t.Helper()
		_ = udpConn.SetReadDeadline(time.Now().Add(3 * time.Second))
		buf := make([]byte, 8192)
		n, err := udpConn.Read(buf)
		if err != nil {
			t.Fatalf("read UDP SIP: %v", err)
		}
		m, err := parseSIPPacket(buf[:n])
		if err != nil {
			t.Fatalf("parseSIPPacket: %v", err)
		}
		return m
	}

	r401 := readUDPSIP()
	if r401.StatusCode != 401 {
		t.Fatalf("expected 401 for unauth INVITE, got %+v", r401)
	}
	ch, ok := selectDigestChallenge(r401)
	if !ok {
		t.Fatal("expected Digest challenge")
	}

	authHdr := buildDigestAuthorizationHeader(ch, "1000", "pw123", "INVITE", inviteURI, "cn1", 1)
	inv2 := buildSIPRequest("INVITE", inviteURI, []string{
		fmt.Sprintf("Via: SIP/2.0/UDP %s;branch=z9hG4bKinv2;rport", udpConn.LocalAddr().String()),
		"Max-Forwards: 70",
		"From: <sip:1000@vocat>;tag=phone1",
		fmt.Sprintf("To: <%s>", inviteURI),
		"Call-ID: direct-udp-1",
		"CSeq: 2 INVITE",
		fmt.Sprintf("Contact: <sip:1000@%s;transport=udp>", udpConn.LocalAddr().String()),
		authHdr,
		"Content-Type: application/sdp",
	}, offer)
	if _, err := udpConn.Write(inv2); err != nil {
		t.Fatalf("write inv2: %v", err)
	}

	var r200 *sipMessage
	for {
		msg := readUDPSIP()
		if msg.StatusCode == 200 {
			r200 = msg
			break
		}
		if msg.StatusCode >= 300 {
			t.Fatalf("unexpected error response %d %s", msg.StatusCode, msg.Reason)
		}
	}

	if err := phoneRTP.configureRemote(r200.Body); err != nil {
		t.Fatalf("phoneRTP configureRemote: %v", err)
	}

	backend.mu.Lock()
	dialed := append([]string(nil), backend.dialed...)
	backend.mu.Unlock()
	if len(dialed) != 1 || dialed[0] != "dev2:10086" {
		t.Fatalf("expected DialOutbound dev2:10086, got %+v", dialed)
	}

	// Send uplink RTP from phone -> expect mockCallMedia to receive it.
	if err := phoneRTP.WritePCM(GenerateTonePCM(600, 20)); err != nil {
		t.Fatalf("phoneRTP WritePCM: %v", err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		backend.media.mu.Lock()
		gotUplink := len(backend.media.written)
		backend.media.mu.Unlock()
		if gotUplink > 0 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	backend.media.mu.Lock()
	gotUplink := len(backend.media.written)
	backend.media.mu.Unlock()
	if gotUplink == 0 {
		t.Fatal("expected mock media to receive uplink PCM from phone")
	}

	// Hang up from phone with BYE.
	bye := buildSIPRequest("BYE", inviteURI, []string{
		fmt.Sprintf("Via: SIP/2.0/UDP %s;branch=z9hG4bKbye1;rport", udpConn.LocalAddr().String()),
		"Max-Forwards: 70",
		"From: <sip:1000@vocat>;tag=phone1",
		"To: " + r200.value("To"),
		"Call-ID: direct-udp-1",
		"CSeq: 3 BYE",
	}, nil)
	if _, err := udpConn.Write(bye); err != nil {
		t.Fatalf("write bye: %v", err)
	}
	rBye := readUDPSIP()
	if rBye.StatusCode != 200 {
		t.Fatalf("expected 200 OK for BYE, got %+v", rBye)
	}
}

func TestServerIncomingCallPushToRegisteredClient(t *testing.T) {
	port := reserveFreeLoopbackPort(t)
	backend := &mockBackend{
		devices: []DeviceBrief{{ID: "dev1", Name: "SIM1", Online: true, Transport: "cellular"}},
		alive:   true,
	}
	gw := New(backend, nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go gw.Start(ctx)

	gw.ApplyConfig(Config{
		Enabled:       true,
		Mode:          ModeServer,
		ListenAddress: "127.0.0.1",
		Network:       "ipv4",
		Port:          port,
		Domain:        "vocat",
		Username:      "1000",
		Password:      "pw123",
	})
	waitGatewayState(t, gw, "connecting", 3*time.Second)

	conn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), 3*time.Second)
	if err != nil {
		t.Fatalf("dial server tcp: %v", err)
	}
	defer conn.Close()
	br := bufio.NewReader(conn)

	// Register client over TCP.
	regURI := "sip:vocat"
	_, _ = conn.Write(buildSIPRequest("REGISTER", regURI, []string{
		"Via: SIP/2.0/TCP 127.0.0.1:46001;branch=z9hG4bKr1",
		"Max-Forwards: 70",
		"From: <sip:1000@vocat>;tag=t1",
		"To: <sip:1000@vocat>",
		"Call-ID: push-reg-1",
		"CSeq: 1 REGISTER",
		"Contact: <sip:1000@127.0.0.1:46001;transport=tcp>",
	}, nil))
	r401, err := readSIPMessage(br)
	if err != nil || r401.StatusCode != 401 {
		t.Fatalf("expected 401, got %+v err=%v", r401, err)
	}
	ch, _ := selectDigestChallenge(r401)
	auth := buildDigestAuthorizationHeader(ch, "1000", "pw123", "REGISTER", regURI, "c1", 1)
	_, _ = conn.Write(buildSIPRequest("REGISTER", regURI, []string{
		"Via: SIP/2.0/TCP 127.0.0.1:46001;branch=z9hG4bKr2",
		"Max-Forwards: 70",
		"From: <sip:1000@vocat>;tag=t1",
		"To: <sip:1000@vocat>",
		"Call-ID: push-reg-1",
		"CSeq: 2 REGISTER",
		"Contact: <sip:1000@127.0.0.1:46001;transport=tcp>",
		auth,
	}, nil))
	r200, err := readSIPMessage(br)
	if err != nil || r200.StatusCode != 200 {
		t.Fatalf("expected 200 OK, got %+v err=%v", r200, err)
	}
	waitGatewayState(t, gw, "registered", 2*time.Second)

	// Trigger incoming call on cellular device -> server pushes INVITE to registered client.
	gw.HandleIncomingCall(IncomingCall{
		DeviceID:    "dev1",
		DeviceLabel: "SIM1",
		CallID:      "cell-in-1",
		Caller:      "13800138000",
		Transport:   "cellular",
	})

	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	inv, err := readSIPMessage(br)
	if err != nil || inv.Method != "INVITE" {
		t.Fatalf("expected server to push INVITE, got %+v err=%v", inv, err)
	}
	if !strings.Contains(inv.URI, "sip:1000@127.0.0.1:46001") {
		t.Fatalf("expected INVITE URI to target registered Contact, got %q", inv.URI)
	}

	phoneRTP, err := newRTPSession(net.ParseIP("127.0.0.1"), 0, 0)
	if err != nil {
		t.Fatalf("phoneRTP: %v", err)
	}
	defer phoneRTP.Close()
	if err := phoneRTP.configureRemote(inv.Body); err != nil {
		t.Fatalf("phoneRTP configureRemote: %v", err)
	}
	_, _ = conn.Write(buildSIPResponse(inv, 200, "OK", "phone2", []string{
		"Contact: <sip:1000@127.0.0.1:46001;transport=tcp>",
		"Content-Type: application/sdp",
	}, phoneRTP.answerSDP(net.ParseIP("127.0.0.1"))))

	ack, err := readSIPMessage(br)
	if err != nil || ack.Method != "ACK" {
		t.Fatalf("expected ACK after 200 OK, got %+v err=%v", ack, err)
	}

	answered := false
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		backend.mu.Lock()
		answered = backend.answered
		backend.mu.Unlock()
		if answered {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if !answered {
		t.Fatal("expected AnswerIncoming to be called when phone answered")
	}

	// Clean up call.
	_, _ = conn.Write(buildSIPRequest("BYE", "sip:1000@vocat", []string{
		"Via: SIP/2.0/TCP 127.0.0.1:46001;branch=z9hG4bKb1",
		"Max-Forwards: 70",
		"From: " + inv.value("To") + ";tag=phone2",
		"To: " + inv.value("From"),
		"Call-ID: " + inv.value("Call-ID"),
		"CSeq: 10 BYE",
	}, nil))
	rBye, err := readSIPMessage(br)
	if err != nil || rBye.StatusCode != 200 {
		t.Fatalf("expected 200 OK for BYE, got %+v err=%v", rBye, err)
	}
}

func TestServerDirectSMSSendAndDedup(t *testing.T) {
	port := reserveFreeLoopbackPort(t)
	backend := &mockBackend{
		devices: []DeviceBrief{
			{ID: "dev1", Name: "SIM1", Online: true, Transport: "cellular"},
			{ID: "dev2", Name: "SIM2", Online: true, Transport: "cellular"},
		},
	}
	gw := New(backend, nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go gw.Start(ctx)

	gw.ApplyConfig(Config{
		Enabled:       true,
		Mode:          ModeServer,
		ListenAddress: "127.0.0.1",
		Network:       "ipv4",
		Port:          port,
		Domain:        "vocat",
		Username:      "1000",
		Password:      "pw123",
	})
	waitGatewayState(t, gw, "connecting", 3*time.Second)

	conn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), 3*time.Second)
	if err != nil {
		t.Fatalf("dial server tcp: %v", err)
	}
	defer conn.Close()
	br := bufio.NewReader(conn)

	// Authenticate via REGISTER first.
	regURI := "sip:vocat"
	_, _ = conn.Write(buildSIPRequest("REGISTER", regURI, []string{
		"Via: SIP/2.0/TCP 127.0.0.1:48001;branch=z9hG4bKsmsreg1",
		"Max-Forwards: 70",
		"From: <sip:1000@vocat>;tag=s1",
		"To: <sip:1000@vocat>",
		"Call-ID: sms-reg-1",
		"CSeq: 1 REGISTER",
		"Contact: <sip:1000@127.0.0.1:48001;transport=tcp>",
	}, nil))
	r401, err := readSIPMessage(br)
	if err != nil || r401.StatusCode != 401 {
		t.Fatalf("expected 401, got %+v err=%v", r401, err)
	}
	ch, _ := selectDigestChallenge(r401)
	auth := buildDigestAuthorizationHeader(ch, "1000", "pw123", "REGISTER", regURI, "sc1", 1)
	_, _ = conn.Write(buildSIPRequest("REGISTER", regURI, []string{
		"Via: SIP/2.0/TCP 127.0.0.1:48001;branch=z9hG4bKsmsreg2",
		"Max-Forwards: 70",
		"From: <sip:1000@vocat>;tag=s1",
		"To: <sip:1000@vocat>",
		"Call-ID: sms-reg-1",
		"CSeq: 2 REGISTER",
		"Contact: <sip:1000@127.0.0.1:48001;transport=tcp>",
		auth,
	}, nil))
	r200, err := readSIPMessage(br)
	if err != nil || r200.StatusCode != 200 {
		t.Fatalf("expected 200 OK, got %+v err=%v", r200, err)
	}

	// 1. Send MESSAGE directly to 10010.
	msg1URI := "sip:10010@vocat"
	msg1Auth := buildDigestAuthorizationHeader(ch, "1000", "pw123", "MESSAGE", msg1URI, "sc2", 2)
	msg1Bytes := buildSIPRequest("MESSAGE", msg1URI, []string{
		"Via: SIP/2.0/TCP 127.0.0.1:48001;branch=z9hG4bKsmsmsg1",
		"Max-Forwards: 70",
		"From: <sip:1000@vocat>;tag=m1",
		"To: <sip:10010@vocat>",
		"Call-ID: sms-out-1",
		"CSeq: 1 MESSAGE",
		"Content-Type: text/plain; charset=utf-8",
		msg1Auth,
	}, []byte("查询余额"))
	if _, err := conn.Write(msg1Bytes); err != nil {
		t.Fatalf("write msg1: %v", err)
	}
	resp1, err := readSIPMessage(br)
	if err != nil || resp1.StatusCode != 200 {
		t.Fatalf("expected 200 OK for msg1, got %+v err=%v", resp1, err)
	}

	// Retransmit exact same transaction -> 200 OK without duplicate SendSMS.
	if _, err := conn.Write(msg1Bytes); err != nil {
		t.Fatalf("write msg1 dup: %v", err)
	}
	resp1Dup, err := readSIPMessage(br)
	if err != nil || resp1Dup.StatusCode != 200 {
		t.Fatalf("expected 200 OK for msg1 dup, got %+v err=%v", resp1Dup, err)
	}

	// 2. Send MESSAGE with *2*%2B8613800138000 (card 2, URL-encoded '+').
	msg2URI := "sip:*2*%2B8613800138000@vocat"
	msg2Auth := buildDigestAuthorizationHeader(ch, "1000", "pw123", "MESSAGE", msg2URI, "sc3", 3)
	if _, err := conn.Write(buildSIPRequest("MESSAGE", msg2URI, []string{
		"Via: SIP/2.0/TCP 127.0.0.1:48001;branch=z9hG4bKsmsmsg2",
		"Max-Forwards: 70",
		"From: <sip:1000@vocat>;tag=m2",
		"To: <sip:*2*%2B8613800138000@vocat>",
		"Call-ID: sms-out-2",
		"CSeq: 1 MESSAGE",
		"Content-Type: text/plain",
		msg2Auth,
	}, []byte("hello from sim2"))); err != nil {
		t.Fatalf("write msg2: %v", err)
	}
	resp2, err := readSIPMessage(br)
	if err != nil || resp2.StatusCode != 200 {
		t.Fatalf("expected 200 OK for msg2, got %+v err=%v", resp2, err)
	}

	// 3. iscomposing typing indicator -> 200 OK, no SMS sent.
	if _, err := conn.Write(buildSIPRequest("MESSAGE", msg1URI, []string{
		"Via: SIP/2.0/TCP 127.0.0.1:48001;branch=z9hG4bKsmscomp",
		"Max-Forwards: 70",
		"From: <sip:1000@vocat>;tag=m3",
		"To: <sip:10010@vocat>",
		"Call-ID: sms-out-3",
		"CSeq: 1 MESSAGE",
		"Content-Type: application/im-iscomposing+xml",
		msg1Auth,
	}, []byte("<isComposing><state>active</state></isComposing>"))); err != nil {
		t.Fatalf("write iscomposing: %v", err)
	}
	resp3, err := readSIPMessage(br)
	if err != nil || resp3.StatusCode != 200 {
		t.Fatalf("expected 200 OK for iscomposing, got %+v err=%v", resp3, err)
	}

	backend.mu.Lock()
	defer backend.mu.Unlock()
	if len(backend.sentSMS) != 2 {
		t.Fatalf("expected 2 sent SMS, got %+v", backend.sentSMS)
	}
	if backend.sentSMS[0].deviceID != "dev1" || backend.sentSMS[0].phone != "10010" || backend.sentSMS[0].body != "查询余额" {
		t.Fatalf("unexpected first SMS: %+v", backend.sentSMS[0])
	}
	if backend.sentSMS[1].deviceID != "dev2" || backend.sentSMS[1].phone != "+8613800138000" || backend.sentSMS[1].body != "hello from sim2" {
		t.Fatalf("unexpected second SMS: %+v", backend.sentSMS[1])
	}
}

func TestServerIncomingSMSDeliveryAndQueue(t *testing.T) {
	port := reserveFreeLoopbackPort(t)
	backend := &mockBackend{
		devices: []DeviceBrief{{ID: "dev1", Name: "SIM1", Online: true, Transport: "cellular"}},
	}
	gw := New(backend, nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go gw.Start(ctx)

	gw.ApplyConfig(Config{
		Enabled:       true,
		Mode:          ModeServer,
		ListenAddress: "127.0.0.1",
		Network:       "ipv4",
		Port:          port,
		Domain:        "vocat",
		Username:      "1000",
		Password:      "pw123",
	})
	waitGatewayState(t, gw, "connecting", 3*time.Second)

	// 1. Offline client without alert_token -> queued until client registers.
	gw.HandleIncomingSMS(IncomingSMS{
		DeviceID: "dev1",
		Sender:   "+8613800138000",
		Body:     "离线短信测试",
	})
	time.Sleep(50 * time.Millisecond)

	conn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), 3*time.Second)
	if err != nil {
		t.Fatalf("dial server tcp: %v", err)
	}
	defer conn.Close()
	br := bufio.NewReader(conn)

	regURI := "sip:vocat"
	_, _ = conn.Write(buildSIPRequest("REGISTER", regURI, []string{
		"Via: SIP/2.0/TCP 127.0.0.1:49001;branch=z9hG4bKinc1",
		"Max-Forwards: 70",
		"From: <sip:1000@vocat>;tag=r1",
		"To: <sip:1000@vocat>",
		"Call-ID: inc-sms-reg-1",
		"CSeq: 1 REGISTER",
		"Contact: <sip:1000@127.0.0.1:49001;transport=tcp>",
	}, nil))
	r401, err := readSIPMessage(br)
	if err != nil || r401.StatusCode != 401 {
		t.Fatalf("expected 401, got %+v err=%v", r401, err)
	}
	ch, _ := selectDigestChallenge(r401)
	auth := buildDigestAuthorizationHeader(ch, "1000", "pw123", "REGISTER", regURI, "rc1", 1)
	_, _ = conn.Write(buildSIPRequest("REGISTER", regURI, []string{
		"Via: SIP/2.0/TCP 127.0.0.1:49001;branch=z9hG4bKinc2",
		"Max-Forwards: 70",
		"From: <sip:1000@vocat>;tag=r1",
		"To: <sip:1000@vocat>",
		"Call-ID: inc-sms-reg-1",
		"CSeq: 2 REGISTER",
		"Contact: <sip:1000@127.0.0.1:49001;transport=tcp>",
		auth,
	}, nil))
	r200, err := readSIPMessage(br)
	if err != nil || r200.StatusCode != 200 {
		t.Fatalf("expected 200 OK, got %+v err=%v", r200, err)
	}
	waitGatewayState(t, gw, "registered", 2*time.Second)

	// Queued SMS should arrive immediately after registration.
	queuedMsg, err := readSIPMessage(br)
	if err != nil || queuedMsg.Method != "MESSAGE" {
		t.Fatalf("expected queued SIP MESSAGE, got %+v err=%v", queuedMsg, err)
	}
	if !strings.Contains(queuedMsg.value("From"), "sip:+8613800138000@vocat") || string(queuedMsg.Body) != "离线短信测试" {
		t.Fatalf("unexpected queued MESSAGE: from=%q body=%q", queuedMsg.value("From"), string(queuedMsg.Body))
	}
	_, _ = conn.Write(buildSIPResponse(queuedMsg, 200, "OK", "phone1", nil, nil))

	// 2. Online client -> delivered immediately.
	gw.HandleIncomingSMS(IncomingSMS{
		DeviceID: "dev1",
		Sender:   "10010",
		Body:     "在线短信测试",
	})
	liveMsg, err := readSIPMessage(br)
	if err != nil || liveMsg.Method != "MESSAGE" {
		t.Fatalf("expected live SIP MESSAGE, got %+v err=%v", liveMsg, err)
	}
	if !strings.Contains(liveMsg.value("From"), "sip:10010@vocat") || string(liveMsg.Body) != "在线短信测试" {
		t.Fatalf("unexpected live MESSAGE: from=%q body=%q", liveMsg.value("From"), string(liveMsg.Body))
	}
	_, _ = conn.Write(buildSIPResponse(liveMsg, 200, "OK", "phone1", nil, nil))
}
