package sipgateway

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
)

const maxSIPMessageBytes = 64 * 1024

var errSIPMessageTooLarge = errors.New("sipgateway: SIP message exceeds size limit")

type sipMessage struct {
	IsResponse bool
	Method     string
	URI        string
	StatusCode int
	Reason     string
	Headers    map[string][]string
	HeaderList [][2]string
	Body       []byte
}

func (m *sipMessage) value(name string) string {
	values := m.values(name)
	if len(values) == 0 {
		return ""
	}
	return values[0]
}

func (m *sipMessage) values(name string) []string {
	if m == nil {
		return nil
	}
	return m.Headers[strings.ToLower(strings.TrimSpace(name))]
}

func (m *sipMessage) addHeader(name, value string) {
	if m.Headers == nil {
		m.Headers = make(map[string][]string)
	}
	canonical := expandCompactHeader(name)
	lower := strings.ToLower(canonical)
	m.Headers[lower] = append(m.Headers[lower], value)
	m.HeaderList = append(m.HeaderList, [2]string{canonical, value})
}

func expandCompactHeader(name string) string {
	trimmed := strings.TrimSpace(name)
	switch strings.ToLower(trimmed) {
	case "v":
		return "Via"
	case "f":
		return "From"
	case "t":
		return "To"
	case "i":
		return "Call-ID"
	case "m":
		return "Contact"
	case "c":
		return "Content-Type"
	case "l":
		return "Content-Length"
	case "k":
		return "Supported"
	case "e":
		return "Content-Encoding"
	case "s":
		return "Subject"
	default:
		return trimmed
	}
}

func readSIPMessage(br *bufio.Reader) (*sipMessage, error) {
	var startLine string
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			return nil, err
		}
		trimmed := strings.TrimRight(line, "\r\n")
		if trimmed == "" {
			// Skip CRLF keepalives between SIP messages.
			continue
		}
		startLine = trimmed
		break
	}

	msg := &sipMessage{
		Headers: make(map[string][]string),
	}
	if strings.HasPrefix(strings.ToUpper(startLine), "SIP/2.0 ") {
		parts := strings.SplitN(startLine, " ", 3)
		if len(parts) < 2 {
			return nil, fmt.Errorf("sipgateway: invalid SIP status line %q", startLine)
		}
		code, err := strconv.Atoi(parts[1])
		if err != nil {
			return nil, fmt.Errorf("sipgateway: invalid SIP status code %q", parts[1])
		}
		msg.IsResponse = true
		msg.StatusCode = code
		if len(parts) == 3 {
			msg.Reason = strings.TrimSpace(parts[2])
		}
	} else {
		parts := strings.SplitN(startLine, " ", 3)
		if len(parts) < 3 || !strings.HasPrefix(strings.ToUpper(parts[2]), "SIP/") {
			return nil, fmt.Errorf("sipgateway: invalid SIP request line %q", startLine)
		}
		msg.Method = strings.ToUpper(strings.TrimSpace(parts[0]))
		msg.URI = strings.TrimSpace(parts[1])
	}

	totalBytes := len(startLine) + 2
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			return nil, err
		}
		totalBytes += len(line)
		if totalBytes > maxSIPMessageBytes {
			return nil, errSIPMessageTooLarge
		}
		trimmed := strings.TrimRight(line, "\r\n")
		if trimmed == "" {
			break
		}
		if (trimmed[0] == ' ' || trimmed[0] == '\t') && len(msg.HeaderList) > 0 {
			// Folded header continuation (RFC 3261 section 7.3.1).
			lastIdx := len(msg.HeaderList) - 1
			name := msg.HeaderList[lastIdx][0]
			merged := msg.HeaderList[lastIdx][1] + " " + strings.TrimSpace(trimmed)
			msg.HeaderList[lastIdx][1] = merged
			lower := strings.ToLower(name)
			vals := msg.Headers[lower]
			vals[len(vals)-1] = merged
			continue
		}
		colon := strings.IndexByte(trimmed, ':')
		if colon <= 0 {
			continue
		}
		name := trimmed[:colon]
		value := strings.TrimSpace(trimmed[colon+1:])
		msg.addHeader(name, value)
	}

	if rawLen := msg.value("Content-Length"); rawLen != "" {
		contentLen, err := strconv.Atoi(strings.TrimSpace(rawLen))
		if err != nil || contentLen < 0 || totalBytes+contentLen > maxSIPMessageBytes {
			return nil, errSIPMessageTooLarge
		}
		if contentLen > 0 {
			body := make([]byte, contentLen)
			if _, err := io.ReadFull(br, body); err != nil {
				return nil, err
			}
			msg.Body = body
		}
	}
	return msg, nil
}

func parseSIPPacket(data []byte) (*sipMessage, error) {
	// UDP datagrams may omit Content-Length or end right after the headers.
	trimmed := bytes.TrimLeft(data, "\r\n")
	if len(trimmed) == 0 {
		return nil, io.EOF
	}
	sep := bytes.Index(trimmed, []byte("\r\n\r\n"))
	headerEnd := sep
	bodyStart := sep + 4
	if sep < 0 {
		sep = bytes.Index(trimmed, []byte("\n\n"))
		headerEnd = sep
		bodyStart = sep + 2
	}
	if sep < 0 {
		// Append empty line so bufio reader terminates cleanly.
		return readSIPMessage(bufio.NewReader(bytes.NewReader(append(append([]byte(nil), trimmed...), "\r\n\r\n"...))))
	}
	head := append(append([]byte(nil), trimmed[:headerEnd]...), "\r\n\r\n"...)
	br := bufio.NewReader(bytes.NewReader(head))
	msg, err := readSIPMessage(br)
	if err != nil {
		return nil, err
	}
	if bodyStart < len(trimmed) {
		msg.Body = append([]byte(nil), trimmed[bodyStart:]...)
	}
	return msg, nil
}

func buildSIPRequest(method, uri string, headers []string, body []byte) []byte {
	var b strings.Builder
	b.WriteString(method)
	b.WriteByte(' ')
	b.WriteString(uri)
	b.WriteString(" SIP/2.0\r\n")
	for _, h := range headers {
		if h == "" {
			continue
		}
		b.WriteString(h)
		b.WriteString("\r\n")
	}
	b.WriteString("Content-Length: ")
	b.WriteString(strconv.Itoa(len(body)))
	b.WriteString("\r\n\r\n")
	out := []byte(b.String())
	if len(body) > 0 {
		out = append(out, body...)
	}
	return out
}

func buildSIPResponse(req *sipMessage, status int, reason, localTag string, extraHeaders []string, body []byte) []byte {
	if reason == "" {
		reason = defaultSIPReason(status)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "SIP/2.0 %d %s\r\n", status, reason)
	for _, via := range req.values("Via") {
		b.WriteString("Via: ")
		b.WriteString(via)
		b.WriteString("\r\n")
	}
	if from := req.value("From"); from != "" {
		b.WriteString("From: ")
		b.WriteString(from)
		b.WriteString("\r\n")
	}
	if to := req.value("To"); to != "" {
		if status > 100 && localTag != "" && !strings.Contains(strings.ToLower(to), ";tag=") {
			to += ";tag=" + localTag
		}
		b.WriteString("To: ")
		b.WriteString(to)
		b.WriteString("\r\n")
	}
	if callID := req.value("Call-ID"); callID != "" {
		b.WriteString("Call-ID: ")
		b.WriteString(callID)
		b.WriteString("\r\n")
	}
	if cseq := req.value("CSeq"); cseq != "" {
		b.WriteString("CSeq: ")
		b.WriteString(cseq)
		b.WriteString("\r\n")
	}
	if status > 100 && status < 300 {
		for _, rr := range req.values("Record-Route") {
			b.WriteString("Record-Route: ")
			b.WriteString(rr)
			b.WriteString("\r\n")
		}
	}
	for _, h := range extraHeaders {
		if strings.TrimSpace(h) != "" {
			b.WriteString(h)
			b.WriteString("\r\n")
		}
	}
	b.WriteString("User-Agent: VoCat-SIP/1\r\n")
	b.WriteString("Content-Length: ")
	b.WriteString(strconv.Itoa(len(body)))
	b.WriteString("\r\n\r\n")
	out := []byte(b.String())
	if len(body) > 0 {
		out = append(out, body...)
	}
	return out
}

func defaultSIPReason(code int) string {
	switch code {
	case 100:
		return "Trying"
	case 180:
		return "Ringing"
	case 183:
		return "Session Progress"
	case 200:
		return "OK"
	case 202:
		return "Accepted"
	case 400:
		return "Bad Request"
	case 403:
		return "Forbidden"
	case 404:
		return "Not Found"
	case 405:
		return "Method Not Allowed"
	case 480:
		return "Temporarily Unavailable"
	case 481:
		return "Call/Transaction Does Not Exist"
	case 486:
		return "Busy Here"
	case 487:
		return "Request Terminated"
	case 488:
		return "Not Acceptable Here"
	case 500:
		return "Server Internal Error"
	case 603:
		return "Decline"
	default:
		return "OK"
	}
}

func randomHex(byteCount int) string {
	buf := make([]byte, byteCount)
	_, _ = rand.Read(buf)
	return hex.EncodeToString(buf)
}

// formatHostPort wraps IPv6 literals in brackets when paired with a port.
func formatHostPort(host string, port int) string {
	clean := strings.Trim(strings.TrimSpace(host), "[]")
	return net.JoinHostPort(clean, strconv.Itoa(port))
}

// formatURIHost wraps bare IPv6 literals in brackets for SIP URIs without a port.
func formatURIHost(host string) string {
	clean := strings.Trim(strings.TrimSpace(host), "[]")
	if ip := net.ParseIP(clean); ip != nil && ip.To4() == nil {
		return "[" + clean + "]"
	}
	return clean
}

// extractHeaderURI extracts the URI inside <...> or the bare URI before ';'.
func extractHeaderURI(header string) string {
	s := strings.TrimSpace(header)
	if start := strings.IndexByte(s, '<'); start >= 0 {
		if end := strings.IndexByte(s[start+1:], '>'); end >= 0 {
			return strings.TrimSpace(s[start+1 : start+1+end])
		}
	}
	if semi := strings.IndexByte(s, ';'); semi >= 0 {
		s = s[:semi]
	}
	return strings.TrimSpace(s)
}

// canonicalAOR normalizes a SIP header/URI to lowercase "sip:user@host" without port or parameters.
func canonicalAOR(header string) string {
	uri := extractHeaderURI(header)
	if uri == "" {
		return ""
	}
	lower := strings.ToLower(uri)
	if strings.HasPrefix(lower, "sips:") {
		uri = "sip:" + uri[5:]
	} else if !strings.HasPrefix(lower, "sip:") {
		if strings.Contains(uri, "@") {
			uri = "sip:" + uri
		}
	}
	if semi := strings.IndexByte(uri, ';'); semi >= 0 {
		uri = uri[:semi]
	}
	if q := strings.IndexByte(uri, '?'); q >= 0 {
		uri = uri[:q]
	}
	if at := strings.LastIndexByte(uri, '@'); at >= 0 {
		userPart := uri[:at]
		hostPart := uri[at+1:]
		if h, _, err := net.SplitHostPort(hostPart); err == nil {
			hostPart = formatURIHost(h)
		}
		uri = userPart + "@" + hostPart
	}
	return strings.ToLower(strings.TrimSpace(uri))
}

func headerTag(header string) string {
	lower := strings.ToLower(header)
	idx := strings.Index(lower, ";tag=")
	if idx < 0 {
		return ""
	}
	rest := header[idx+5:]
	if semi := strings.IndexByte(rest, ';'); semi >= 0 {
		rest = rest[:semi]
	}
	if gt := strings.IndexByte(rest, '>'); gt >= 0 {
		rest = rest[:gt]
	}
	return strings.TrimSpace(rest)
}

func parseCSeq(header string) (uint32, string) {
	fields := strings.Fields(strings.TrimSpace(header))
	if len(fields) < 2 {
		return 0, ""
	}
	num, _ := strconv.ParseUint(fields[0], 10, 32)
	return uint32(num), strings.ToUpper(fields[1])
}

func reverseStringSlice(items []string) []string {
	out := make([]string, len(items))
	for i := range items {
		out[i] = items[len(items)-1-i]
	}
	return out
}

// sanitizeDisplayName strips characters that could break quoted SIP display names.
func sanitizeDisplayName(name string) string {
	r := strings.NewReplacer(`"`, "", `\`, "", "\r", "", "\n", "")
	return strings.TrimSpace(r.Replace(name))
}
