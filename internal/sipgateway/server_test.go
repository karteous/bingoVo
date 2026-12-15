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

	// Server mode allows blank global username when per-device extensions are used.
	if _, err := NormalizeAndValidate(Config{
		Enabled: true,
		Mode:    ModeServer,
	}); err != nil {
		t.Fatalf("expected server mode without global username to be valid, got %v", err)
	}

	// Client mode still requires username when enabled.
	if _, err := NormalizeAndValidate(Config{
		Enabled:   true,
		Mode:      ModeClient,
		Server:    "sip.linphone.org",
		TargetURI: "me",
	}); err == nil {
		t.Fatal("expected error when client mode enabled without username")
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
	stReg := gw.Status()
	if stReg.RemoteAddress == "" || stReg.LastRemoteAddress == "" || !strings.Contains(stReg.RemoteAddress, stReg.LastRemoteAddress) || stReg.LastSeenAt == nil {
		t.Fatalf("expected RemoteAddress and LastRemoteAddress populated after REGISTER, got %+v", stReg)
	}

	// 4. Unregister (Expires: 0) -> 200 OK & gateway returns to connecting, preserving LastRemoteAddress.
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
	stUnreg := gw.Status()
	if stUnreg.RemoteAddress != "" {
		t.Fatalf("expected RemoteAddress cleared on unregister, got %q", stUnreg.RemoteAddress)
	}
	if stUnreg.LastRemoteAddress != stReg.LastRemoteAddress || stUnreg.LastSeenAt == nil {
		t.Fatalf("expected LastRemoteAddress preserved after unregister, got %+v", stUnreg)
	}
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
	fromHdr := inv.value("From")
	if !strings.Contains(fromHdr, "<sip:13800138000@vocat>") || strings.Contains(fromHdr, "<sip:1000@vocat>") {
		t.Fatalf("expected INVITE From to carry caller URI, got %q", fromHdr)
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
	if st := gw.Status(); st.LastRemoteAddress == "" || st.LastSeenAt == nil {
		t.Fatalf("expected LastRemoteAddress recorded after MESSAGE, got %+v", st)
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

func TestServerMultiDeviceExtensions(t *testing.T) {
	port := reserveFreeLoopbackPort(t)
	backend := &mockBackend{
		devices: []DeviceBrief{
			{ID: "dev1", Name: "SIM1", Online: true, Transport: "cellular", SIPExtension: "1001"},
			{ID: "dev2", Name: "SIM2", Online: true, Transport: "cellular", SIPExtension: "1002"},
		},
		alive: true,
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
		Username:      "haus",
		Password:      "pw123",
	})
	waitGatewayState(t, gw, "connecting", 3*time.Second)

	registerExt := func(ext, contactPort string) (net.Conn, *bufio.Reader, digestChallenge) {
		conn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), 3*time.Second)
		if err != nil {
			t.Fatalf("dial %s: %v", ext, err)
		}
		br := bufio.NewReader(conn)
		regURI := "sip:vocat"
		_, _ = conn.Write(buildSIPRequest("REGISTER", regURI, []string{
			fmt.Sprintf("Via: SIP/2.0/TCP 127.0.0.1:%s;branch=z9hG4bKreg-%s-1", contactPort, ext),
			"Max-Forwards: 70",
			fmt.Sprintf("From: <sip:%s@vocat>;tag=t-%s", ext, ext),
			fmt.Sprintf("To: <sip:%s@vocat>", ext),
			fmt.Sprintf("Call-ID: reg-%s", ext),
			"CSeq: 1 REGISTER",
			fmt.Sprintf("Contact: <sip:%s@127.0.0.1:%s;transport=tcp>", ext, contactPort),
		}, nil))
		r401, err := readSIPMessage(br)
		if err != nil || r401.StatusCode != 401 {
			t.Fatalf("expected 401 for %s, got %+v err=%v", ext, r401, err)
		}
		ch, ok := selectDigestChallenge(r401)
		if !ok {
			t.Fatalf("expected digest challenge for %s", ext)
		}
		auth := buildDigestAuthorizationHeader(ch, ext, "pw123", "REGISTER", regURI, "cn-"+ext, 1)
		_, _ = conn.Write(buildSIPRequest("REGISTER", regURI, []string{
			fmt.Sprintf("Via: SIP/2.0/TCP 127.0.0.1:%s;branch=z9hG4bKreg-%s-2", contactPort, ext),
			"Max-Forwards: 70",
			fmt.Sprintf("From: <sip:%s@vocat>;tag=t-%s", ext, ext),
			fmt.Sprintf("To: <sip:%s@vocat>", ext),
			fmt.Sprintf("Call-ID: reg-%s", ext),
			"CSeq: 2 REGISTER",
			fmt.Sprintf("Contact: <sip:%s@127.0.0.1:%s;transport=tcp>", ext, contactPort),
			auth,
		}, nil))
		r200, err := readSIPMessage(br)
		if err != nil || r200.StatusCode != 200 {
			t.Fatalf("expected 200 OK for %s, got %+v err=%v", ext, r200, err)
		}
		return conn, br, ch
	}

	conn1, br1, _ := registerExt("1001", "49101")
	defer conn1.Close()
	conn2, br2, ch2 := registerExt("1002", "49102")
	defer conn2.Close()
	waitGatewayState(t, gw, "registered", 2*time.Second)

	// 1. Outbound SMS from 1002 -> routed to dev2.
	msgURI := "sip:10086@vocat"
	msgAuth := buildDigestAuthorizationHeader(ch2, "1002", "pw123", "MESSAGE", msgURI, "m2", 2)
	_, _ = conn2.Write(buildSIPRequest("MESSAGE", msgURI, []string{
		"Via: SIP/2.0/TCP 127.0.0.1:49102;branch=z9hG4bKextmsg2",
		"Max-Forwards: 70",
		"From: <sip:1002@vocat>;tag=m2",
		"To: <sip:10086@vocat>",
		"Call-ID: ext-sms-2",
		"CSeq: 1 MESSAGE",
		"Content-Type: text/plain",
		msgAuth,
	}, []byte("ext2 sms")))
	rMsg2, err := readSIPMessage(br2)
	if err != nil || rMsg2.StatusCode != 200 {
		t.Fatalf("expected 200 OK for ext2 SMS, got %+v err=%v", rMsg2, err)
	}
	backend.mu.Lock()
	if len(backend.sentSMS) != 1 || backend.sentSMS[0].deviceID != "dev2" || backend.sentSMS[0].phone != "10086" {
		backend.mu.Unlock()
		t.Fatalf("expected SMS routed to dev2, got %+v", backend.sentSMS)
	}
	backend.mu.Unlock()

	// 2. Outbound INVITE from 1002 -> routed to dev2.
	phoneRTP, err := newRTPSession(net.ParseIP("127.0.0.1"), 0, 0)
	if err != nil {
		t.Fatalf("phoneRTP: %v", err)
	}
	defer phoneRTP.Close()
	invURI := "sip:10086@vocat"
	invAuth := buildDigestAuthorizationHeader(ch2, "1002", "pw123", "INVITE", invURI, "i2", 3)
	_, _ = conn2.Write(buildSIPRequest("INVITE", invURI, []string{
		"Via: SIP/2.0/TCP 127.0.0.1:49102;branch=z9hG4bKextinv2",
		"Max-Forwards: 70",
		"From: <sip:1002@vocat>;tag=i2",
		"To: <sip:10086@vocat>",
		"Call-ID: ext-inv-2",
		"CSeq: 1 INVITE",
		"Contact: <sip:1002@127.0.0.1:49102;transport=tcp>",
		"Content-Type: application/sdp",
		invAuth,
	}, phoneRTP.offerSDP(net.ParseIP("127.0.0.1"))))
	for {
		r, err := readSIPMessage(br2)
		if err != nil {
			t.Fatalf("read INVITE resp: %v", err)
		}
		if r.StatusCode == 200 {
			break
		}
	}
	_, _ = conn2.Write(buildSIPRequest("ACK", invURI, []string{
		"Via: SIP/2.0/TCP 127.0.0.1:49102;branch=z9hG4bKextack2",
		"Max-Forwards: 70",
		"From: <sip:1002@vocat>;tag=i2",
		"To: <sip:10086@vocat>",
		"Call-ID: ext-inv-2",
		"CSeq: 1 ACK",
	}, nil))
	_, _ = conn2.Write(buildSIPRequest("BYE", invURI, []string{
		"Via: SIP/2.0/TCP 127.0.0.1:49102;branch=z9hG4bKextbye2",
		"Max-Forwards: 70",
		"From: <sip:1002@vocat>;tag=i2",
		"To: <sip:10086@vocat>",
		"Call-ID: ext-inv-2",
		"CSeq: 2 BYE",
	}, nil))
	rBye, err := readSIPMessage(br2)
	if err != nil || rBye.StatusCode != 200 {
		t.Fatalf("expected 200 OK for BYE, got %+v err=%v", rBye, err)
	}
	backend.mu.Lock()
	if len(backend.dialed) != 1 || backend.dialed[0] != "dev2:10086" {
		backend.mu.Unlock()
		t.Fatalf("expected dialed dev2:10086, got %+v", backend.dialed)
	}
	backend.mu.Unlock()

	// 3. Inbound SMS for dev1 goes only to 1001; inbound SMS for dev2 goes only to 1002.
	gw.HandleIncomingSMS(IncomingSMS{DeviceID: "dev1", Sender: "10010", Body: "for-dev1"})
	gw.HandleIncomingSMS(IncomingSMS{DeviceID: "dev2", Sender: "10086", Body: "for-dev2"})
	m1, err := readSIPMessage(br1)
	if err != nil || m1.Method != "MESSAGE" || string(m1.Body) != "for-dev1" {
		t.Fatalf("expected MESSAGE for-dev1 on conn1, got %+v err=%v", m1, err)
	}
	_, _ = conn1.Write(buildSIPResponse(m1, 200, "OK", "p1", nil, nil))
	m2, err := readSIPMessage(br2)
	if err != nil || m2.Method != "MESSAGE" || string(m2.Body) != "for-dev2" {
		t.Fatalf("expected MESSAGE for-dev2 on conn2, got %+v err=%v", m2, err)
	}
	_, _ = conn2.Write(buildSIPResponse(m2, 200, "OK", "p2", nil, nil))

	// 4. Wait for previous call cleanup before triggering incoming call on dev2.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if gw.Status().ActiveCall == nil {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	gw.HandleIncomingCall(IncomingCall{
		DeviceID:    "dev2",
		DeviceLabel: "SIM2",
		Caller:      "13900139000",
		Transport:   "cellular",
	})
	inv2, err := readSIPMessage(br2)
	if err != nil || inv2.Method != "INVITE" {
		t.Fatalf("expected incoming INVITE on conn2, got %+v err=%v", inv2, err)
	}
	if !strings.Contains(inv2.value("To"), "sip:1002@vocat") {
		t.Fatalf("expected To header <sip:1002@vocat>, got %q", inv2.value("To"))
	}
	_, _ = conn2.Write(buildSIPResponse(inv2, 486, "Busy Here", "p2", nil, nil))
}
