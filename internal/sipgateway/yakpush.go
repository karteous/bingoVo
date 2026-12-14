package sipgateway

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

// Dedicated public direct-push credential from HaoQiUK/yakphone-push (MIT License).
const (
	yakPublicKeyID          = "D45ZP4AP64"
	yakPublicTeamID         = "FRDAJWDA2A"
	yakVoIPTopic            = "com.yakteam.phone.voip"
	yakAlertTopic           = "com.yakteam.phone"
	yakEncryptionLabel      = "yakphone-push/aes-256-gcm/v1"
	yakJWTCacheTTL          = 45 * time.Minute
	yakPublicAPNsPrivateKey = `-----BEGIN PRIVATE KEY-----
MIGTAgEAMBMGByqGSM49AgEGCCqGSM49AwEHBHkwdwIBAQQgt0p2uCbvuNfRVzxa
mnVeiB0Wbc+CTVhWfPlIbzcFOrCgCgYIKoZIzj0DAQehRANCAAQN3+29VYTkk5Xd
JRdz1Gt9U50CMEg+26tJV+95il2I8VbPUGXfnZbYRydeT8v8TlmWJ56/n8dFuxRS
NtJLSJQz
-----END PRIVATE KEY-----
`
)

// Public APNs roots (USERTrust RSA + AAA Certificate Services) from yakphone-push.
const yakAPNsRootsPEM = `-----BEGIN CERTIFICATE-----
MIIF3jCCA8agAwIBAgIQAf1tMPyjylGoG7xkDjUDLTANBgkqhkiG9w0BAQwFADCB
iDELMAkGA1UEBhMCVVMxEzARBgNVBAgTCk5ldyBKZXJzZXkxFDASBgNVBAcTC0pl
cnNleSBDaXR5MR4wHAYDVQQKExVUaGUgVVNFUlRSVVNUIE5ldHdvcmsxLjAsBgNV
BAMTJVVTRVJUcnVzdCBSU0EgQ2VydGlmaWNhdGlvbiBBdXRob3JpdHkwHhcNMTAw
MjAxMDAwMDAwWhcNMzgwMTE4MjM1OTU5WjCBiDELMAkGA1UEBhMCVVMxEzARBgNV
BAgTCk5ldyBKZXJzZXkxFDASBgNVBAcTC0plcnNleSBDaXR5MR4wHAYDVQQKExVU
aGUgVVNFUlRSVVNUIE5ldHdvcmsxLjAsBgNVBAMTJVVTRVJUcnVzdCBSU0EgQ2Vy
dGlmaWNhdGlvbiBBdXRob3JpdHkwggIiMA0GCSqGSIb3DQEBAQUAA4ICDwAwggIK
AoICAQCAEmUXNg7D2wiz0KxXDXbtzSfTTK1Qg2HiqiBNCS1kCdzOiZ/MPans9s/B
3PHTsdZ7NygRK0faOca8Ohm0X6a9fZ2jY0K2dvKpOyuR+OJv0OwWIJAJPuLodMkY
tJHUYmTbf6MG8YgYapAiPLz+E/CHFHv25B+O1ORRxhFnRghRy4YUVD+8M/5+bJz/
Fp0YvVGONaanZshyZ9shZrHUm3gDwFA66Mzw3LyeTP6vBZY1H1dat//O+T23LLb2
VN3I5xI6Ta5MirdcmrS3ID3KfyI0rn47aGYBROcBTkZTmzNg95S+UzeQc0PzMsNT
79uq/nROacdrjGCT3sTHDN/hMq7MkztReJVni+49Vv4M0GkPGw/zJSZrM233bkf6
c0Plfg6lZrEpfDKEY1WJxA3Bk1QwGROs0303p+tdOmw1XNtB1xLaqUkL39iAigmT
Yo61Zs8liM2EuLE/pDkP2QKe6xJMlXzzawWpXhaDzLhn4ugTncxbgtNMs+1b/97l
c6wjOy0AvzVVdAlJ2ElYGn+SNuZRkg7zJn0cTRe8yexDJtC/QV9AqURE9JnnV4ee
UB9XVKg+/XRjL7FQZQnmWEIuQxpMtPAlR1n6BB6T1CZGSlCBst6+eLf8ZxXhyVeE
Hg9j1uliutZfVS7qXMYoCAQlObgOK6nyTJccBz8NUvXt7y+CDwIDAQABo0IwQDAd
BgNVHQ4EFgQUU3m/WqorSs9UgOHYm8Cd8rIDZsswDgYDVR0PAQH/BAQDAgEGMA8G
A1UdEwEB/wQFMAMBAf8wDQYJKoZIhvcNAQEMBQADggIBAFzUfA3P9wF9QZllDHPF
Up/L+M+ZBn8b2kMVn54CVVeWFPFSPCeHlCjtHzoBN6J2/FNQwISbxmtOuowhT6KO
VWKR82kV2LyI48SqC/3vqOlLVSoGIG1VeCkZ7l8wXEskEVX/JJpuXior7gtNn3/3
ATiUFJVDBwn7YKnuHKsSjKCaXqeYalltiz8I+8jRRa8YFWSQEg9zKC7F4iRO/Fjs
8PRF/iKz6y+O0tlFYQXBl2+odnKPi4w2r78NBc5xjeambx9spnFixdjQg3IM8WcR
iQycE0xyNN+81XHfqnHd4blsjDwSXWXavVcStkNr/+XeTWYRUc+ZruwXtuhxkYze
Sf7dNXGiFSeUHM9h4ya7b6NnJSFd5t0dCy5oGzuCr+yDZ4XUmFF0sbmZgIn/f3gZ
XHlKYC6SQK5MNyosycdiyA5d9zZbyuAlJQG03RoHnHcAP9Dc1ew91Pq7P8yF1m9/
qS3fuQL39ZeatTXaw2ewh0qpKJ4jjv9cJ2vhsE/zB+4ALtRZh8tSQZXq9EfX7mRB
VXyNWQKV3WKdwrnuWih0hKWbt5DHDAff9Yk2dDLWKMGwsAvgnEzDHNb842m1R0aB
L6KCq9NjRHDEjf8tM7qtj3u1cIiuPhnPQCjY/MiQu12ZIvVS5ljFH4gxQ+6IHdfG
jjxDah2nGN59PRbxYvnKkKj9
-----END CERTIFICATE-----
-----BEGIN CERTIFICATE-----
MIIEMjCCAxqgAwIBAgIBATANBgkqhkiG9w0BAQUFADB7MQswCQYDVQQGEwJHQjEb
MBkGA1UECAwSR3JlYXRlciBNYW5jaGVzdGVyMRAwDgYDVQQHDAdTYWxmb3JkMRow
GAYDVQQKDBFDb21vZG8gQ0EgTGltaXRlZDEhMB8GA1UEAwwYQUFBIENlcnRpZmlj
YXRlIFNlcnZpY2VzMB4XDTA0MDEwMTAwMDAwMFoXDTI4MTIzMTIzNTk1OVowezEL
MAkGA1UEBhMCR0IxGzAZBgNVBAgMEkdyZWF0ZXIgTWFuY2hlc3RlcjEQMA4GA1UE
BwwHU2FsZm9yZDEaMBgGA1UECgwRQ29tb2RvIENBIExpbWl0ZWQxITAfBgNVBAMM
GEFBQSBDZXJ0aWZpY2F0ZSBTZXJ2aWNlczCCASIwDQYJKoZIhvcNAQEBBQADggEP
ADCCAQoCggEBAL5AnfRu4ep2hxxNRUSOvkbIgwadwSr+GB+O5AL686tdUIoWMQua
BtDFcCLNSS1UY8y2bmhGC1Pqy0wkwLxyTurxFa70VJoSCsN6sjNg4tqJVfMiWPPe
3M/vg4aijJRPn2jymJBGhCfHdr/jzDUsi14HZGWCwEiwqJH5YZ92IFCokcdmtet4
YgNW8IoaE+oxox6gmf049vYnMlhvB/VruPsUK6+3qszWY19zjNoFmag4qMsXeDZR
rOme9Hg6jc8P2ULimAyrL58OAd7vn5lJ8S3frHRNG5i1R8XlKdH5kBjHYpy+g8cm
ez6KJcfA3Z3mNWgQIJ2P2N7Sw4ScDV7oL8kCAwEAAaOBwDCBvTAdBgNVHQ4EFgQU
oBEKIz6W8Qfs4q8p74Klf9AwpLQwDgYDVR0PAQH/BAQDAgEGMA8GA1UdEwEB/wQF
MAMBAf8wewYDVR0fBHQwcjA4oDagNIYyaHR0cDovL2NybC5jb21vZG9jYS5jb20v
QUFBQ2VydGlmaWNhdGVTZXJ2aWNlcy5jcmwwNqA0oDKGMGh0dHA6Ly9jcmwuY29t
b2RvLm5ldC9BQUFDZXJ0aWZpY2F0ZVNlcnZpY2VzLmNybDANBgkqhkiG9w0BAQUF
AAOCAQEACFb8AvCb6P+k+tZ7xkSAzk/ExfYAWMymtrwUSWgEdujm7l3sAg9g1o1Q
GE8mTgHj5rCl7r+8dFRBv/38ErjHT1r0iWAFf2C3BUrz9vHCv8S5dIa2LX1rzNLz
Rt0vxuBqw8M0Ayx9lt1awg6nCpnBBYurDC/zXDrPbDdVCYfeU0BsWO/8tqtlbgT2
G9w84FoVxp7Z8VlIMCFlA2zs6SFz7JsDoeA3raAVGI/6ugLOpyypEBMs1OUIJqsi
l2D4kF501KKaU73yqWjgom7C12yxow+ev+to51byrvLjKzg6CYG1a4XXvi3tPxq3
smPi9WIsgtRqAEFQ8TmDn5XpNpaYbg==
-----END CERTIFICATE-----
`

type yakIncomingCallPayload struct {
	Version    int     `json:"version"`
	Timestamp  int64   `json:"timestamp"`
	Nonce      string  `json:"nonce"`
	CallerURI  string  `json:"caller_uri"`
	CallerName string  `json:"caller_name"`
	CallID     *string `json:"call_id,omitempty"`
}

type yakDirectEnvelope struct {
	APS       struct{} `json:"aps"`
	Direct    string   `json:"yak_direct"`
	Signature string   `json:"signature"`
}

type yakEncryptedEnvelope struct {
	APS        json.RawMessage `json:"aps"`
	Ciphertext string          `json:"yak_encrypted"`
	Algorithm  string          `json:"yak_algorithm"`
	Kind       string          `json:"yak_kind"`
	Version    int             `json:"yak_version"`
}

type yakMessageAlert struct {
	Title string `json:"title"`
	Body  string `json:"body"`
}

type yakMessageAPS struct {
	Alert            yakMessageAlert `json:"alert"`
	Sound            string          `json:"sound"`
	ContentAvailable int             `json:"content-available"`
}

type yakMessagePayload struct {
	APS         yakMessageAPS `json:"aps"`
	Type        string        `json:"type"`
	CallerURI   string        `json:"caller_uri"`
	CallerName  string        `json:"caller_name"`
	MessageBody string        `json:"message_body"`
}

type yakAPNsPusher struct {
	mu              sync.Mutex
	key             *ecdsa.PrivateKey
	cachedJWT       string
	jwtIssuedAt     time.Time
	client          *http.Client
	baseURLOverride string
}

func newYakAPNsPusher() *yakAPNsPusher {
	return &yakAPNsPusher{}
}

func (p *yakAPNsPusher) ensureClient() (*http.Client, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.client != nil {
		return p.client, nil
	}
	roots, err := x509.SystemCertPool()
	if err != nil || roots == nil {
		roots = x509.NewCertPool()
	}
	if !roots.AppendCertsFromPEM([]byte(yakAPNsRootsPEM)) {
		return nil, errors.New("sipgateway: cannot parse bundled APNs root certificates")
	}
	p.client = &http.Client{
		Timeout: 10 * time.Second,
		Transport: &http.Transport{
			ForceAttemptHTTP2: true,
			TLSClientConfig:   &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: roots},
		},
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	return p.client, nil
}

func (p *yakAPNsPusher) providerJWT(now time.Time) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	if p.key == nil {
		k, err := parseYakPrivateKey([]byte(yakPublicAPNsPrivateKey))
		if err != nil {
			return "", err
		}
		p.key = k
	}
	if p.cachedJWT != "" && now.Sub(p.jwtIssuedAt) < yakJWTCacheTTL {
		return p.cachedJWT, nil
	}

	jwt, err := signYakProviderJWT(yakPublicKeyID, yakPublicTeamID, p.key, now)
	if err != nil {
		return "", err
	}
	p.cachedJWT = jwt
	p.jwtIssuedAt = now
	return jwt, nil
}

func parseYakPrivateKey(pemBytes []byte) (*ecdsa.PrivateKey, error) {
	block, _ := pem.Decode(pemBytes)
	if block == nil || block.Type != "PRIVATE KEY" {
		return nil, errors.New("sipgateway: invalid Yak APNs private key PEM")
	}
	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("sipgateway: parse Yak APNs private key: %w", err)
	}
	key, ok := parsed.(*ecdsa.PrivateKey)
	if !ok || key.Curve != elliptic.P256() {
		return nil, errors.New("sipgateway: Yak APNs key must be ECDSA P-256")
	}
	return key, nil
}

func signYakProviderJWT(keyID, teamID string, key *ecdsa.PrivateKey, now time.Time) (string, error) {
	header, err := json.Marshal(struct {
		Algorithm string `json:"alg"`
		KeyID     string `json:"kid"`
	}{Algorithm: "ES256", KeyID: keyID})
	if err != nil {
		return "", err
	}
	claims, err := json.Marshal(struct {
		Issuer   string `json:"iss"`
		IssuedAt int64  `json:"iat"`
	}{Issuer: teamID, IssuedAt: now.Unix()})
	if err != nil {
		return "", err
	}
	unsigned := base64.RawURLEncoding.EncodeToString(header) + "." + base64.RawURLEncoding.EncodeToString(claims)
	digest := sha256.Sum256([]byte(unsigned))
	r, s, err := ecdsa.Sign(rand.Reader, key, digest[:])
	if err != nil {
		return "", err
	}
	sig := make([]byte, 64)
	r.FillBytes(sig[:32])
	s.FillBytes(sig[32:])
	return unsigned + "." + base64.RawURLEncoding.EncodeToString(sig), nil
}

func buildYakDirectCallPayload(secret []byte, callerURI, callerName string, callID *string, now time.Time) (yakDirectEnvelope, error) {
	if callerURI == "" || len(callerURI) > 1024 || !utf8.ValidString(callerURI) {
		return yakDirectEnvelope{}, errors.New("caller_uri must be non-empty UTF-8 text of at most 1024 bytes")
	}
	if len(callerName) > 256 || !utf8.ValidString(callerName) {
		return yakDirectEnvelope{}, errors.New("caller_name must be valid UTF-8 text of at most 256 bytes")
	}
	if callID != nil {
		if *callID == "" || len(*callID) > 256 || !utf8.ValidString(*callID) {
			return yakDirectEnvelope{}, errors.New("call_id must be non-empty UTF-8 text of at most 256 bytes")
		}
		for _, r := range *callID {
			if unicode.IsControl(r) {
				return yakDirectEnvelope{}, errors.New("call_id must not contain control characters")
			}
		}
	}
	nonce := newUUIDv4()
	call := yakIncomingCallPayload{
		Version:    1,
		Timestamp:  now.Unix(),
		Nonce:      nonce,
		CallerURI:  callerURI,
		CallerName: callerName,
		CallID:     callID,
	}
	raw, err := json.Marshal(call)
	if err != nil {
		return yakDirectEnvelope{}, err
	}
	mac := hmac.New(sha256.New, secret)
	mac.Write(raw)
	return yakDirectEnvelope{
		Direct:    string(raw),
		Signature: base64.StdEncoding.EncodeToString(mac.Sum(nil)),
	}, nil
}

func deriveYakEncryptionKey(secret []byte) []byte {
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte(yakEncryptionLabel))
	return mac.Sum(nil)
}

func encryptYakCallPayload(secret []byte, plaintext []byte) ([]byte, error) {
	key := deriveYakEncryptionKey(secret)
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	aad := []byte(yakEncryptionLabel + "|call|" + yakVoIPTopic)
	combined := gcm.Seal(nonce, nonce, plaintext, aad)
	return json.Marshal(yakEncryptedEnvelope{
		APS:        json.RawMessage(`{}`),
		Ciphertext: base64.StdEncoding.EncodeToString(combined),
		Algorithm:  "A256GCM",
		Kind:       "call",
		Version:    1,
	})
}

func buildYakMessagePlainPayload(senderURI, senderName, body string) ([]byte, error) {
	if senderURI == "" || len(senderURI) > 1024 || !utf8.ValidString(senderURI) {
		return nil, errors.New("sender_uri must be non-empty UTF-8 text of at most 1024 bytes")
	}
	if len(senderName) > 256 || !utf8.ValidString(senderName) {
		return nil, errors.New("sender_name must be valid UTF-8 text of at most 256 bytes")
	}
	if body == "" || !utf8.ValidString(body) {
		return nil, errors.New("message body must be non-empty UTF-8 text")
	}
	title := senderName
	if title == "" {
		title = senderURI
	}
	return json.Marshal(yakMessagePayload{
		APS: yakMessageAPS{
			Alert: yakMessageAlert{
				Title: title,
				Body:  body,
			},
			Sound:            "default",
			ContentAvailable: 1,
		},
		Type:        "message",
		CallerURI:   senderURI,
		CallerName:  senderName,
		MessageBody: body,
	})
}

func encryptYakMessagePayload(secret []byte, senderURI, senderName, body string, now time.Time) ([]byte, error) {
	if senderURI == "" || len(senderURI) > 1024 || !utf8.ValidString(senderURI) {
		return nil, errors.New("sender_uri must be non-empty UTF-8 text of at most 1024 bytes")
	}
	if len(senderName) > 256 || !utf8.ValidString(senderName) {
		return nil, errors.New("sender_name must be valid UTF-8 text of at most 256 bytes")
	}
	if body == "" || !utf8.ValidString(body) {
		return nil, errors.New("message body must be non-empty UTF-8 text")
	}
	plaintext, err := json.Marshal(struct {
		Version    int    `json:"version"`
		Timestamp  int64  `json:"timestamp"`
		Nonce      string `json:"nonce"`
		Type       string `json:"type"`
		CallerURI  string `json:"caller_uri"`
		CallerName string `json:"caller_name"`
		Body       string `json:"message_body"`
	}{
		Version:    1,
		Timestamp:  now.Unix(),
		Nonce:      newUUIDv4(),
		Type:       "message",
		CallerURI:  senderURI,
		CallerName: senderName,
		Body:       body,
	})
	if err != nil {
		return nil, err
	}
	key := deriveYakEncryptionKey(secret)
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	aad := []byte(yakEncryptionLabel + "|message|" + yakAlertTopic)
	combined := gcm.Seal(nonce, nonce, plaintext, aad)
	return json.Marshal(yakEncryptedEnvelope{
		APS:        json.RawMessage(`{"alert":{"title":"YakPhone","loc-key":"push.direct.encrypted_message"},"sound":"default","content-available":1,"mutable-content":1}`),
		Ciphertext: base64.StdEncoding.EncodeToString(combined),
		Algorithm:  "A256GCM",
		Kind:       "message",
		Version:    1,
	})
}

func encodeYakMessageWithLimit(cfg Config, secret []byte, senderURI, senderName, body string, now time.Time) ([]byte, error) {
	encode := func(b string) ([]byte, error) {
		if cfg.YakPushEncrypt {
			return encryptYakMessagePayload(secret, senderURI, senderName, b, now)
		}
		return buildYakMessagePlainPayload(senderURI, senderName, b)
	}

	encoded, err := encode(body)
	if err != nil {
		return nil, err
	}
	if len(encoded) <= 4096 {
		return encoded, nil
	}

	runes := []rune(body)
	lo, hi := 1, len(runes)
	var best []byte
	for lo <= hi {
		mid := (lo + hi) / 2
		candidate := string(runes[:mid]) + "…"
		enc, encErr := encode(candidate)
		if encErr != nil {
			return nil, encErr
		}
		if len(enc) <= 4096 {
			best = enc
			lo = mid + 1
		} else {
			hi = mid - 1
		}
	}
	if len(best) == 0 {
		return nil, errors.New("YakPhone message push payload exceeds 4096 bytes")
	}
	return best, nil
}

func (p *yakAPNsPusher) SendIncomingCall(ctx context.Context, cfg Config, callerURI, callerName, callID string) (string, error) {
	if !cfg.HasYakPush() {
		return "", errors.New("YakPhone push is not configured")
	}
	secret, err := base64.StdEncoding.Strict().DecodeString(strings.TrimSpace(cfg.YakPushSecret))
	if err != nil || len(secret) != 32 {
		return "", errors.New("YakPhone push_secret must be valid Base64 encoding 32 bytes")
	}

	var callIDPtr *string
	if strings.TrimSpace(callID) != "" {
		trimmed := strings.TrimSpace(callID)
		callIDPtr = &trimmed
	}
	env, err := buildYakDirectCallPayload(secret, callerURI, callerName, callIDPtr, time.Now())
	if err != nil {
		return "", err
	}
	var encoded []byte
	if cfg.YakPushEncrypt {
		encoded, err = encryptYakCallPayload(secret, []byte(env.Direct))
	} else {
		encoded, err = json.Marshal(env)
	}
	if err != nil {
		return "", err
	}
	if len(encoded) > 5120 {
		return "", errors.New("YakPhone VoIP push payload exceeds 5120 bytes")
	}

	client, err := p.ensureClient()
	if err != nil {
		return "", err
	}
	jwt, err := p.providerJWT(time.Now())
	if err != nil {
		return "", err
	}

	host := "https://api.push.apple.com"
	if strings.EqualFold(cfg.YakPushEnv, "development") {
		host = "https://api.sandbox.push.apple.com"
	}
	if p.baseURLOverride != "" {
		host = strings.TrimRight(p.baseURLOverride, "/")
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, host+"/3/device/"+cfg.YakPushToken, bytes.NewReader(encoded))
	if err != nil {
		return "", redactYakPushError(err, cfg, jwt)
	}
	apnsID := newUUIDv4()
	req.Header.Set("authorization", "bearer "+jwt)
	req.Header.Set("apns-topic", yakVoIPTopic)
	req.Header.Set("apns-push-type", "voip")
	req.Header.Set("apns-priority", "10")
	req.Header.Set("apns-expiration", "0")
	req.Header.Set("apns-id", apnsID)
	req.Header.Set("content-type", "application/json")

	resp, err := client.Do(req)
	if err != nil {
		var urlErr *url.Error
		if errors.As(err, &urlErr) {
			err = urlErr.Err
		}
		return "", fmt.Errorf("APNs POST %s: %w", host, redactYakPushError(err, cfg, jwt))
	}
	defer resp.Body.Close()

	respAPNsID := resp.Header.Get("apns-id")
	if respAPNsID == "" {
		respAPNsID = apnsID
	}
	if resp.StatusCode != http.StatusOK {
		var detail struct {
			Reason string `json:"reason"`
		}
		_ = json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&detail)
		reason := detail.Reason
		if reason == "" {
			reason = resp.Status
		}
		return respAPNsID, fmt.Errorf("APNs rejected push (%d): %s", resp.StatusCode, reason)
	}
	return respAPNsID, nil
}

func (p *yakAPNsPusher) SendIncomingMessage(ctx context.Context, cfg Config, senderURI, senderName, body string) (string, error) {
	if !cfg.HasYakAlertPush() {
		return "", errors.New("YakPhone alert push is not configured")
	}
	if strings.TrimSpace(body) == "" {
		return "", errors.New("message body is required")
	}
	var secret []byte
	if cfg.YakPushEncrypt {
		decoded, err := base64.StdEncoding.Strict().DecodeString(strings.TrimSpace(cfg.YakPushSecret))
		if err != nil || len(decoded) != 32 {
			return "", errors.New("YakPhone push_secret must be valid Base64 encoding 32 bytes")
		}
		secret = decoded
	}

	encoded, err := encodeYakMessageWithLimit(cfg, secret, senderURI, senderName, body, time.Now())
	if err != nil {
		return "", err
	}

	client, err := p.ensureClient()
	if err != nil {
		return "", err
	}
	jwt, err := p.providerJWT(time.Now())
	if err != nil {
		return "", err
	}

	host := "https://api.push.apple.com"
	if strings.EqualFold(cfg.YakPushEnv, "development") {
		host = "https://api.sandbox.push.apple.com"
	}
	if p.baseURLOverride != "" {
		host = strings.TrimRight(p.baseURLOverride, "/")
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, host+"/3/device/"+cfg.YakAlertToken, bytes.NewReader(encoded))
	if err != nil {
		return "", redactYakPushError(err, cfg, jwt)
	}
	apnsID := newUUIDv4()
	req.Header.Set("authorization", "bearer "+jwt)
	req.Header.Set("apns-topic", yakAlertTopic)
	req.Header.Set("apns-push-type", "alert")
	req.Header.Set("apns-priority", "10")
	req.Header.Set("apns-id", apnsID)
	req.Header.Set("content-type", "application/json")

	resp, err := client.Do(req)
	if err != nil {
		var urlErr *url.Error
		if errors.As(err, &urlErr) {
			err = urlErr.Err
		}
		return "", fmt.Errorf("APNs POST %s: %w", host, redactYakPushError(err, cfg, jwt))
	}
	defer resp.Body.Close()

	respAPNsID := resp.Header.Get("apns-id")
	if respAPNsID == "" {
		respAPNsID = apnsID
	}
	if resp.StatusCode != http.StatusOK {
		var detail struct {
			Reason string `json:"reason"`
		}
		_ = json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&detail)
		reason := detail.Reason
		if reason == "" {
			reason = resp.Status
		}
		return respAPNsID, fmt.Errorf("APNs rejected push (%d): %s", resp.StatusCode, reason)
	}
	return respAPNsID, nil
}

func redactYakPushError(err error, cfg Config, jwt string) error {
	if err == nil {
		return nil
	}
	msg := err.Error()
	for _, s := range []string{cfg.YakPushToken, cfg.YakAlertToken, cfg.YakPushSecret, jwt} {
		if s != "" {
			msg = strings.ReplaceAll(msg, s, "<redacted>")
		}
	}
	return errors.New(msg)
}

func newUUIDv4() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x",
		b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}
