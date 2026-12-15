package sipgateway

import (
	"crypto/aes"
	"crypto/cipher"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func decryptYakTestPayload(t *testing.T, secret []byte, rawBody []byte, expectedKind, topic string) []byte {
	t.Helper()
	var env yakEncryptedEnvelope
	if err := json.Unmarshal(rawBody, &env); err != nil {
		t.Fatalf("unmarshal encrypted envelope: %v (body=%s)", err, string(rawBody))
	}
	if env.Algorithm != "A256GCM" || env.Kind != expectedKind || env.Version != 1 {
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
	aad := []byte(yakEncryptionLabel + "|" + expectedKind + "|" + topic)
	pt, err := gcm.Open(nil, combined[:nonceSize], combined[nonceSize:], aad)
	if err != nil {
		t.Fatalf("decrypt %s payload failed: %v", expectedKind, err)
	}
	return pt
}

func TestIncomingCallUsesCallerDisplayForPushAndKeepsURI(t *testing.T) {
	secret := make([]byte, 32)
	for i := range secret {
		secret[i] = byte(i + 21)
	}
	secretB64 := base64.StdEncoding.EncodeToString(secret)
	voipToken := strings.Repeat("aa", 32)

	bodyCh := make(chan []byte, 1)
	apnsSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		select {
		case bodyCh <- b:
		default:
		}
		w.Header().Set("apns-id", "apns-display-call-1")
		w.WriteHeader(http.StatusOK)
	}))
	defer apnsSrv.Close()

	backend := &trackingHangupBackend{
		mockBackend: &mockBackend{
			devices: []DeviceBrief{{ID: "ec20", Name: "EC20", Online: true, Transport: "cellular"}},
			alive:   true,
		},
	}
	gw := New(backend, nil)
	gw.yakPusher.client = apnsSrv.Client()
	gw.yakPusher.baseURLOverride = apnsSrv.URL
	gw.ApplyConfig(Config{
		Enabled:        true,
		Mode:           ModeServer,
		ListenAddress:  "127.0.0.1",
		Network:        "ipv4",
		Port:           reserveFreeLoopbackPort(t),
		Domain:         "vocat",
		Username:       "1000",
		Password:       "pw123",
		YakPushToken:   voipToken,
		YakPushSecret:  secretB64,
		YakPushEnv:     "production",
		YakPushEncrypt: true,
	})
	defer gw.ApplyConfig(Config{})

	gw.HandleIncomingCall(IncomingCall{
		DeviceID:      "ec20",
		DeviceLabel:   "EC20",
		Caller:        "95338",
		CallerDisplay: "顺丰速运 (95338)",
		Transport:     "cellular",
	})

	var rawBody []byte
	select {
	case rawBody = <-bodyCh:
	case <-time.After(3 * time.Second):
		t.Fatal("expected YakPhone APNs VoIP push to be sent")
	}

	gw.PreemptRingingCall("ec20")

	pt := decryptYakTestPayload(t, secret, rawBody, "call", yakVoIPTopic)
	var payload yakIncomingCallPayload
	if err := json.Unmarshal(pt, &payload); err != nil {
		t.Fatalf("unmarshal decrypted call payload: %v", err)
	}
	if payload.CallerURI != "sip:95338@vocat" {
		t.Fatalf("caller_uri = %q, want %q", payload.CallerURI, "sip:95338@vocat")
	}
	if !strings.Contains(payload.CallerName, "[EC20]") || !strings.Contains(payload.CallerName, "顺丰速运 (95338)") {
		t.Fatalf("caller_name = %q, want contains [EC20] and 顺丰速运 (95338)", payload.CallerName)
	}
}

func TestIncomingSMSUsesSenderDisplayAndKeepsURI(t *testing.T) {
	secret := make([]byte, 32)
	for i := range secret {
		secret[i] = byte(i + 31)
	}
	secretB64 := base64.StdEncoding.EncodeToString(secret)
	alertToken := strings.Repeat("bb", 32)

	bodyCh := make(chan []byte, 1)
	apnsSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		select {
		case bodyCh <- b:
		default:
		}
		w.Header().Set("apns-id", "apns-display-sms-1")
		w.WriteHeader(http.StatusOK)
	}))
	defer apnsSrv.Close()

	gw := New(&mockBackend{
		devices: []DeviceBrief{{ID: "ec20", Name: "EC20", Online: true, Transport: "cellular"}},
	}, nil)
	gw.yakPusher.client = apnsSrv.Client()
	gw.yakPusher.baseURLOverride = apnsSrv.URL
	gw.ApplyConfig(Config{
		Enabled:        true,
		Mode:           ModeServer,
		ListenAddress:  "127.0.0.1",
		Network:        "ipv4",
		Port:           reserveFreeLoopbackPort(t),
		Domain:         "vocat",
		Username:       "1000",
		Password:       "pw123",
		YakAlertToken:  alertToken,
		YakPushSecret:  secretB64,
		YakPushEnv:     "production",
		YakPushEncrypt: true,
	})
	defer gw.ApplyConfig(Config{})

	gw.HandleIncomingSMS(IncomingSMS{
		DeviceID:      "ec20",
		DeviceLabel:   "EC20",
		Sender:        "106834409230001",
		SenderDisplay: "腾讯 (106834409230001)",
		Body:          "【腾讯】您的验证码是1234",
		Timestamp:     time.Now(),
	})

	var rawBody []byte
	select {
	case rawBody = <-bodyCh:
	case <-time.After(3 * time.Second):
		t.Fatal("expected YakPhone APNs Alert push to be sent")
	}

	pt := decryptYakTestPayload(t, secret, rawBody, "message", yakAlertTopic)
	var decrypted struct {
		Type       string `json:"type"`
		CallerURI  string `json:"caller_uri"`
		CallerName string `json:"caller_name"`
		Body       string `json:"message_body"`
	}
	if err := json.Unmarshal(pt, &decrypted); err != nil {
		t.Fatalf("unmarshal decrypted message payload: %v", err)
	}
	if decrypted.CallerURI != "sip:106834409230001@vocat" {
		t.Fatalf("caller_uri = %q, want %q", decrypted.CallerURI, "sip:106834409230001@vocat")
	}
	if decrypted.CallerName != "腾讯 (106834409230001)" {
		t.Fatalf("caller_name = %q, want %q", decrypted.CallerName, "腾讯 (106834409230001)")
	}
}
