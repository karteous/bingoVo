package sipgateway

import (
	"crypto/md5"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"strings"
)

type digestChallenge struct {
	Realm     string
	Nonce     string
	Opaque    string
	Algorithm string
	QOP       string
	Stale     bool
	Proxy     bool
}

func selectDigestChallenge(resp *sipMessage) (digestChallenge, bool) {
	if resp == nil {
		return digestChallenge{}, false
	}
	var candidates []digestChallenge
	for _, raw := range resp.values("WWW-Authenticate") {
		if ch, err := parseDigestChallenge(raw, false); err == nil {
			candidates = append(candidates, ch)
		}
	}
	for _, raw := range resp.values("Proxy-Authenticate") {
		if ch, err := parseDigestChallenge(raw, true); err == nil {
			candidates = append(candidates, ch)
		}
	}
	if len(candidates) == 0 {
		return digestChallenge{}, false
	}
	// Prefer SHA-256 over MD5 when the server offers multiple challenges (RFC 8760).
	for _, ch := range candidates {
		if strings.HasPrefix(strings.ToUpper(ch.Algorithm), "SHA-256") {
			return ch, true
		}
	}
	return candidates[0], true
}

func parseDigestChallenge(header string, proxy bool) (digestChallenge, error) {
	scheme, params, ok := strings.Cut(strings.TrimSpace(header), " ")
	if !ok || !strings.EqualFold(scheme, "Digest") {
		return digestChallenge{}, errors.New("sipgateway: unsupported auth scheme")
	}
	directives, err := parseAuthDirectives(params)
	if err != nil {
		return digestChallenge{}, err
	}
	ch := digestChallenge{
		Realm:     directives["realm"],
		Nonce:     directives["nonce"],
		Opaque:    directives["opaque"],
		Algorithm: directives["algorithm"],
		Stale:     strings.EqualFold(directives["stale"], "true"),
		Proxy:     proxy,
	}
	if ch.Algorithm == "" {
		ch.Algorithm = "MD5"
	}
	if ch.Realm == "" || ch.Nonce == "" {
		return digestChallenge{}, errors.New("sipgateway: incomplete digest challenge")
	}
	switch strings.ToUpper(ch.Algorithm) {
	case "MD5", "MD5-SESS", "SHA-256", "SHA-256-SESS":
	default:
		return digestChallenge{}, fmt.Errorf("sipgateway: unsupported digest algorithm %q", ch.Algorithm)
	}
	if qop := directives["qop"]; qop != "" {
		for _, token := range strings.Split(qop, ",") {
			if strings.EqualFold(strings.TrimSpace(token), "auth") {
				ch.QOP = "auth"
				break
			}
		}
		if ch.QOP == "" {
			return digestChallenge{}, fmt.Errorf("sipgateway: unsupported digest qop %q", qop)
		}
	}
	return ch, nil
}

func parseAuthDirectives(params string) (map[string]string, error) {
	out := make(map[string]string)
	for i := 0; i < len(params); {
		for i < len(params) && (params[i] == ' ' || params[i] == '\t' || params[i] == ',') {
			i++
		}
		if i >= len(params) {
			break
		}
		keyStart := i
		for i < len(params) && params[i] != '=' && params[i] != ',' {
			i++
		}
		if i >= len(params) || params[i] != '=' {
			return nil, errors.New("sipgateway: malformed digest directive")
		}
		key := strings.ToLower(strings.TrimSpace(params[keyStart:i]))
		i++
		for i < len(params) && (params[i] == ' ' || params[i] == '\t') {
			i++
		}
		var val strings.Builder
		if i < len(params) && params[i] == '"' {
			i++
			closed := false
			for i < len(params) {
				if params[i] == '\\' {
					i++
					if i >= len(params) {
						return nil, errors.New("sipgateway: malformed quoted digest value")
					}
					val.WriteByte(params[i])
					i++
					continue
				}
				if params[i] == '"' {
					i++
					closed = true
					break
				}
				val.WriteByte(params[i])
				i++
			}
			if !closed {
				return nil, errors.New("sipgateway: unterminated quoted digest value")
			}
		} else {
			start := i
			for i < len(params) && params[i] != ',' {
				i++
			}
			val.WriteString(strings.TrimSpace(params[start:i]))
		}
		out[key] = val.String()
	}
	return out, nil
}

func buildDigestAuthorizationHeader(ch digestChallenge, username, password, method, uri, cnonce string, nc uint32) string {
	algUpper := strings.ToUpper(ch.Algorithm)
	var newHash func() hash.Hash
	if strings.HasPrefix(algUpper, "SHA-256") {
		newHash = sha256.New
	} else {
		newHash = md5.New
	}
	hashHex := func(data string) string {
		h := newHash()
		_, _ = h.Write([]byte(data))
		return hex.EncodeToString(h.Sum(nil))
	}

	ha1 := hashHex(username + ":" + ch.Realm + ":" + password)
	if strings.HasSuffix(algUpper, "-SESS") {
		if cnonce == "" {
			cnonce = randomHex(8)
		}
		ha1 = hashHex(ha1 + ":" + ch.Nonce + ":" + cnonce)
	}
	ha2 := hashHex(strings.ToUpper(method) + ":" + uri)

	var response string
	ncStr := fmt.Sprintf("%08x", nc)
	if ch.QOP == "auth" {
		if cnonce == "" {
			cnonce = randomHex(8)
		}
		response = hashHex(ha1 + ":" + ch.Nonce + ":" + ncStr + ":" + cnonce + ":auth:" + ha2)
	} else {
		response = hashHex(ha1 + ":" + ch.Nonce + ":" + ha2)
	}

	parts := []string{
		fmt.Sprintf(`username="%s"`, escapeQuoted(username)),
		fmt.Sprintf(`realm="%s"`, escapeQuoted(ch.Realm)),
		fmt.Sprintf(`nonce="%s"`, escapeQuoted(ch.Nonce)),
		fmt.Sprintf(`uri="%s"`, escapeQuoted(uri)),
		fmt.Sprintf(`response="%s"`, response),
		fmt.Sprintf(`algorithm=%s`, ch.Algorithm),
	}
	if ch.Opaque != "" {
		parts = append(parts, fmt.Sprintf(`opaque="%s"`, escapeQuoted(ch.Opaque)))
	}
	if ch.QOP == "auth" {
		parts = append(parts, `qop=auth`, fmt.Sprintf(`nc=%s`, ncStr), fmt.Sprintf(`cnonce="%s"`, escapeQuoted(cnonce)))
	}

	headerName := "Authorization"
	if ch.Proxy {
		headerName = "Proxy-Authorization"
	}
	return headerName + ": Digest " + strings.Join(parts, ", ")
}

func escapeQuoted(s string) string {
	return strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s)
}

func buildDigestChallengeHeader(realm, nonce string) string {
	return fmt.Sprintf(`WWW-Authenticate: Digest realm="%s", nonce="%s", algorithm=MD5, qop="auth"`,
		escapeQuoted(realm), escapeQuoted(nonce))
}

func verifyDigestAuthorization(
	req *sipMessage,
	expectedUser, password, expectedRealm string,
	validNonce func(string) bool,
) bool {
	if req == nil || expectedUser == "" || password == "" {
		return false
	}
	var authValues []string
	authValues = append(authValues, req.values("Authorization")...)
	authValues = append(authValues, req.values("Proxy-Authorization")...)

	for _, raw := range authValues {
		scheme, params, ok := strings.Cut(strings.TrimSpace(raw), " ")
		if !ok || !strings.EqualFold(scheme, "Digest") {
			continue
		}
		d, err := parseAuthDirectives(params)
		if err != nil {
			continue
		}
		if d["username"] != expectedUser {
			continue
		}
		if expectedRealm != "" && d["realm"] != "" && d["realm"] != expectedRealm {
			continue
		}
		nonce := d["nonce"]
		if nonce == "" || (validNonce != nil && !validNonce(nonce)) {
			continue
		}
		uri := d["uri"]
		if uri == "" {
			uri = req.URI
		}
		algUpper := strings.ToUpper(d["algorithm"])
		var newHash func() hash.Hash
		switch algUpper {
		case "", "MD5", "MD5-SESS":
			newHash = md5.New
		case "SHA-256", "SHA-256-SESS":
			newHash = sha256.New
		default:
			continue
		}
		hashHex := func(data string) string {
			h := newHash()
			_, _ = h.Write([]byte(data))
			return hex.EncodeToString(h.Sum(nil))
		}

		realm := d["realm"]
		if realm == "" {
			realm = expectedRealm
		}
		ha1 := hashHex(expectedUser + ":" + realm + ":" + password)
		if strings.HasSuffix(algUpper, "-SESS") {
			ha1 = hashHex(ha1 + ":" + nonce + ":" + d["cnonce"])
		}
		ha2 := hashHex(strings.ToUpper(req.Method) + ":" + uri)

		var expectedResp string
		qop := strings.ToLower(strings.TrimSpace(d["qop"]))
		if qop == "auth" {
			expectedResp = hashHex(ha1 + ":" + nonce + ":" + d["nc"] + ":" + d["cnonce"] + ":auth:" + ha2)
		} else if qop == "" {
			expectedResp = hashHex(ha1 + ":" + nonce + ":" + ha2)
		} else {
			continue
		}

		gotResp := strings.ToLower(strings.TrimSpace(d["response"]))
		if subtle.ConstantTimeCompare([]byte(gotResp), []byte(expectedResp)) == 1 {
			return true
		}
	}
	return false
}
