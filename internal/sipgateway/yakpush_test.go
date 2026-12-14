package sipgateway

import (
	"bufio"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdsa"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestYakPushPayloadAndSignature(t *testing.T) {
	secret := make([]byte, 32)
	for i := range secret {
		secret[i] = byte(i + 1)
	}
	callID := "call-xyz-1"
	env, err := buildYakDirectCallPayload(secret, "sip:10010@vocat", "[SIM1] 10010", &callID, time.Unix(1700000000, 0))
	if err != nil {
		t.Fatalf("buildYakDirectCallPayload: %v", err)
	}
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte(env.Direct))
	wantSig := base64.StdEncoding.EncodeToString(mac.Sum(nil))
	if env.Signature != wantSig {
		t.Fatalf("signature = %q, want %q", env.Signature, wantSig)
	}
	var parsed yakIncomingCallPayload
	if err := json.Unmarshal([]byte(env.Direct), &parsed); err != nil {
		t.Fatalf("unmarshal direct payload: %v", err)
	}
	if parsed.Version != 1 || parsed.CallerURI != "sip:10010@vocat" || parsed.CallerName != "[SIM1] 10010" || parsed.CallID == nil || *parsed.CallID != callID {
		t.Fatalf("unexpected direct payload: %+v", parsed)
	}
}

func TestYakPushPayloadEncryption(t *testing.T) {
	secret := make([]byte, 32)
	for i := range secret {
		secret[i] = byte(255 - i)
	}
	plaintext := []byte(`{"version":1,"caller_uri":"sip:13800138000@vocat"}`)
	encoded, err := encryptYakCallPayload(secret, plaintext)
	if err != nil {
		t.Fatalf("encryptYakCallPayload: %v", err)
	}
	var env yakEncryptedEnvelope
	if err := json.Unmarshal(encoded, &env); err != nil {
		t.Fatalf("unmarshal encrypted envelope: %v", err)
	}
	if env.Algorithm != "A256GCM" || env.Kind != "call" || env.Version != 1 {
		t.Fatalf("unexpected encrypted envelope metadata: %+v", env)
	}
	combined, err := base64.StdEncoding.DecodeString(env.Ciphertext)
	if err != nil {
		t.Fatalf("decode ciphertext: %v", err)
	}
	block, err := aes.NewCipher(deriveYakEncryptionKey(secret))
	if err != nil {
		t.Fatalf("aes.NewCipher: %v", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		t.Fatalf("cipher.NewGCM: %v", err)
	}
	nonceSize := gcm.NonceSize()
	aad := []byte(yakEncryptionLabel + "|call|" + yakVoIPTopic)
	decrypted, err := gcm.Open(nil, combined[:nonceSize], combined[nonceSize:], aad)
	if err != nil {
		t.Fatalf("gcm.Open: %v", err)
	}
	if string(decrypted) != string(plaintext) {
		t.Fatalf("decrypted = %q, want %q", string(decrypted), string(plaintext))
	}
}

func TestYakPushProviderJWT(t *testing.T) {
	p := newYakAPNsPusher()
	now := time.Unix(1700000000, 0)
	jwt1, err := p.providerJWT(now)
	if err != nil {
		t.Fatalf("providerJWT: %v", err)
	}
	jwt2, err := p.providerJWT(now.Add(5 * time.Minute))
	if err != nil {
		t.Fatalf("providerJWT cached: %v", err)
	}
	if jwt1 != jwt2 {
		t.Fatalf("expected cached JWT within TTL, got %q != %q", jwt1, jwt2)
	}
	parts := strings.Split(jwt1, ".")
	if len(parts) != 3 {
		t.Fatalf("expected 3 JWT segments, got %d", len(parts))
	}
	sigBytes, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil || len(sigBytes) != 64 {
		t.Fatalf("unexpected ES256 signature len=%d err=%v", len(sigBytes), err)
	}
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	r := new(big.Int).SetBytes(sigBytes[:32])
	s := new(big.Int).SetBytes(sigBytes[32:])
	if !ecdsa.Verify(&p.key.PublicKey, digest[:], r, s) {
		t.Fatal("ECDSA signature verification failed for provider JWT")
	}
}

func TestServerIncomingCallWakesOfflinePhoneViaYakPush(t *testing.T) {
	secret := make([]byte, 32)
	for i := range secret {
		secret[i] = byte(i + 7)
	}
	secretB64 := base64.StdEncoding.EncodeToString(secret)
	voipToken := strings.Repeat("ab", 32)

	var pushCalls atomic.Int32
	pushReceived := make(chan string, 1)
	apnsSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		pushCalls.Add(1)
		if r.Method != http.MethodPost || r.URL.Path != "/3/device/"+voipToken {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if r.Header.Get("apns-topic") != yakVoIPTopic || r.Header.Get("apns-push-type") != "voip" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		body, _ := io.ReadAll(r.Body)
		select {
		case pushReceived <- string(body):
		default:
		}
		w.Header().Set("apns-id", "apns-test-id-1")
		w.WriteHeader(http.StatusOK)
	}))
	defer apnsSrv.Close()

	port := reserveFreeLoopbackPort(t)
	backend := &mockBackend{
		devices: []DeviceBrief{{ID: "dev1", Name: "SIM1", Online: true, Transport: "cellular"}},
		alive:   true,
	}
	gw := New(backend, nil)
	gw.yakPusher.client = apnsSrv.Client()
	gw.yakPusher.baseURLOverride = apnsSrv.URL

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
		YakPushToken:  voipToken,
		YakPushSecret: secretB64,
		YakPushEnv:    "production",
	})
	waitGatewayState(t, gw, "connecting", 3*time.Second)

	// Phone is offline (not registered yet); incoming call must send APNs VoIP push and wait.
	gw.HandleIncomingCall(IncomingCall{
		DeviceID:    "dev1",
		DeviceLabel: "SIM1",
		CallID:      "cell-wake-1",
		Caller:      "13800138000",
		Transport:   "cellular",
	})

	select {
	case rawPush := <-pushReceived:
		if !strings.Contains(rawPush, "13800138000") {
			t.Fatalf("expected caller number in push payload, got %s", rawPush)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for YakPhone APNs VoIP push")
	}

	// Simulate YakPhone waking up and registering via TCP.
	conn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), 3*time.Second)
	if err != nil {
		t.Fatalf("dial server tcp: %v", err)
	}
	defer conn.Close()
	br := bufio.NewReader(conn)

	regURI := "sip:vocat"
	_, _ = conn.Write(buildSIPRequest("REGISTER", regURI, []string{
		"Via: SIP/2.0/TCP 127.0.0.1:47001;branch=z9hG4bKw1",
		"Max-Forwards: 70",
		"From: <sip:1000@vocat>;tag=w1",
		"To: <sip:1000@vocat>",
		"Call-ID: wake-reg-1",
		"CSeq: 1 REGISTER",
		"Contact: <sip:1000@127.0.0.1:47001;transport=tcp>",
	}, nil))
	r401, err := readSIPMessage(br)
	if err != nil || r401.StatusCode != 401 {
		t.Fatalf("expected 401, got %+v err=%v", r401, err)
	}
	ch, _ := selectDigestChallenge(r401)
	auth := buildDigestAuthorizationHeader(ch, "1000", "pw123", "REGISTER", regURI, "c1", 1)
	_, _ = conn.Write(buildSIPRequest("REGISTER", regURI, []string{
		"Via: SIP/2.0/TCP 127.0.0.1:47001;branch=z9hG4bKw2",
		"Max-Forwards: 70",
		"From: <sip:1000@vocat>;tag=w1",
		"To: <sip:1000@vocat>",
		"Call-ID: wake-reg-1",
		"CSeq: 2 REGISTER",
		"Contact: <sip:1000@127.0.0.1:47001;transport=tcp>",
		auth,
	}, nil))
	r200, err := readSIPMessage(br)
	if err != nil || r200.StatusCode != 200 {
		t.Fatalf("expected 200 OK, got %+v err=%v", r200, err)
	}

	// After registering, the woken phone must immediately receive the pending INVITE.
	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	inv, err := readSIPMessage(br)
	if err != nil || inv.Method != "INVITE" {
		t.Fatalf("expected INVITE after wake registration, got %+v err=%v", inv, err)
	}

	phoneRTP, err := newRTPSession(net.ParseIP("127.0.0.1"), 0, 0)
	if err != nil {
		t.Fatalf("phoneRTP: %v", err)
	}
	defer phoneRTP.Close()
	if err := phoneRTP.configureRemote(inv.Body); err != nil {
		t.Fatalf("phoneRTP configureRemote: %v", err)
	}
	_, _ = conn.Write(buildSIPResponse(inv, 200, "OK", "wake2", []string{
		"Contact: <sip:1000@127.0.0.1:47001;transport=tcp>",
		"Content-Type: application/sdp",
	}, phoneRTP.answerSDP(net.ParseIP("127.0.0.1"))))

	ack, err := readSIPMessage(br)
	if err != nil || ack.Method != "ACK" {
		t.Fatalf("expected ACK, got %+v err=%v", ack, err)
	}

	// Clean up call.
	_, _ = conn.Write(buildSIPRequest("BYE", "sip:1000@vocat", []string{
		"Via: SIP/2.0/TCP 127.0.0.1:47001;branch=z9hG4bKwb1",
		"Max-Forwards: 70",
		"From: " + inv.value("To") + ";tag=wake2",
		"To: " + inv.value("From"),
		"Call-ID: " + inv.value("Call-ID"),
		"CSeq: 10 BYE",
	}, nil))
	rBye, err := readSIPMessage(br)
	if err != nil || rBye.StatusCode != 200 {
		t.Fatalf("expected 200 OK for BYE, got %+v err=%v", rBye, err)
	}
	if pushCalls.Load() != 1 {
		t.Fatalf("expected exactly 1 APNs push, got %d", pushCalls.Load())
	}
}

func TestYakPushSendIncomingMessage(t *testing.T) {
	secret := make([]byte, 32)
	for i := range secret {
		secret[i] = byte(i + 11)
	}
	secretB64 := base64.StdEncoding.EncodeToString(secret)
	alertToken := strings.Repeat("cd", 32)

	var gotTopic, gotType, gotPath string
	var gotBodies []string
	apnsSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotTopic = r.Header.Get("apns-topic")
		gotType = r.Header.Get("apns-push-type")
		gotPath = r.URL.Path
		b, _ := io.ReadAll(r.Body)
		gotBodies = append(gotBodies, string(b))
		w.Header().Set("apns-id", "msg-apns-id-1")
		w.WriteHeader(http.StatusOK)
	}))
	defer apnsSrv.Close()

	pusher := newYakAPNsPusher()
	pusher.client = apnsSrv.Client()
	pusher.baseURLOverride = apnsSrv.URL

	// 1. Plaintext message push.
	cfgPlain := Config{
		Enabled:       true,
		Mode:          ModeServer,
		YakAlertToken: alertToken,
		YakPushEnv:    "production",
	}
	apnsID, err := pusher.SendIncomingMessage(context.Background(), cfgPlain, "sip:10010@vocat", "10010", "话费余额 100 元")
	if err != nil {
		t.Fatalf("SendIncomingMessage plain: %v", err)
	}
	if apnsID != "msg-apns-id-1" || gotTopic != yakAlertTopic || gotType != "alert" || gotPath != "/3/device/"+alertToken {
		t.Fatalf("unexpected APNs request metadata: id=%q topic=%q type=%q path=%q", apnsID, gotTopic, gotType, gotPath)
	}
	var plain yakMessagePayload
	if err := json.Unmarshal([]byte(gotBodies[0]), &plain); err != nil {
		t.Fatalf("unmarshal plain payload: %v", err)
	}
	if plain.Type != "message" || plain.CallerURI != "sip:10010@vocat" || plain.MessageBody != "话费余额 100 元" || plain.APS.Alert.Title != "10010" {
		t.Fatalf("unexpected plain payload: %+v", plain)
	}

	// 2. Encrypted message push with long body truncation <= 4096 bytes.
	cfgEnc := Config{
		Enabled:        true,
		Mode:           ModeServer,
		YakAlertToken:  alertToken,
		YakPushSecret:  secretB64,
		YakPushEnv:     "production",
		YakPushEncrypt: true,
	}
	longBody := strings.Repeat("长短信内容", 900)
	if _, err := pusher.SendIncomingMessage(context.Background(), cfgEnc, "sip:+8613800138000@vocat", "+8613800138000", longBody); err != nil {
		t.Fatalf("SendIncomingMessage encrypted: %v", err)
	}
	if len(gotBodies[1]) > 4096 {
		t.Fatalf("expected encrypted payload <= 4096 bytes, got %d", len(gotBodies[1]))
	}
	var env yakEncryptedEnvelope
	if err := json.Unmarshal([]byte(gotBodies[1]), &env); err != nil {
		t.Fatalf("unmarshal encrypted envelope: %v", err)
	}
	if env.Algorithm != "A256GCM" || env.Kind != "message" || env.Version != 1 {
		t.Fatalf("unexpected encrypted envelope: %+v", env)
	}
	combined, err := base64.StdEncoding.DecodeString(env.Ciphertext)
	if err != nil {
		t.Fatalf("decode ciphertext: %v", err)
	}
	block, _ := aes.NewCipher(deriveYakEncryptionKey(secret))
	gcm, _ := cipher.NewGCM(block)
	aad := []byte(yakEncryptionLabel + "|message|" + yakAlertTopic)
	pt, err := gcm.Open(nil, combined[:gcm.NonceSize()], combined[gcm.NonceSize():], aad)
	if err != nil {
		t.Fatalf("decrypt message payload failed: %v", err)
	}
	var decrypted struct {
		Type       string `json:"type"`
		CallerURI  string `json:"caller_uri"`
		CallerName string `json:"caller_name"`
		Body       string `json:"message_body"`
	}
	if err := json.Unmarshal(pt, &decrypted); err != nil {
		t.Fatalf("unmarshal decrypted message: %v", err)
	}
	if decrypted.Type != "message" || decrypted.CallerURI != "sip:+8613800138000@vocat" || !strings.HasSuffix(decrypted.Body, "…") {
		t.Fatalf("unexpected decrypted message: %+v", decrypted)
	}
}
