package sipgateway

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const serverNonceTTL = 10 * time.Minute

type sipServer struct {
	gateway *Gateway
	cfg     Config

	tcpListener net.Listener
	udpConn     *net.UDPConn
	listenPort  int

	noncesMu sync.Mutex
	nonces   map[string]time.Time

	connsMu sync.Mutex
	conns   map[net.Conn]struct{}

	udpMu       sync.Mutex
	udpSessions map[string]*sipSession

	activeMu      sync.Mutex
	activeClients map[string]*registeredClient // key = strings.ToLower(username)

	msgTxMu sync.Mutex
	msgTx   map[string]*sipMessageTx
}

type registeredClient struct {
	username      string
	deviceID      string
	remoteDisplay string
	sess          *sipSession
	expires       time.Time
}

type sipMessageTx struct {
	done      bool
	status    int
	reason    string
	localTag  string
	createdAt time.Time
}

func (g *Gateway) runServer(ctx context.Context, cfg Config) error {
	bindIP := strings.TrimSpace(cfg.ListenAddress)
	if bindIP == "" {
		if cfg.Network == "ipv4" {
			bindIP = "0.0.0.0"
		} else {
			bindIP = "::"
		}
	}

	tcpNet, udpNet := "tcp", "udp"
	switch cfg.Network {
	case "ipv4":
		tcpNet, udpNet = "tcp4", "udp4"
	case "ipv6":
		tcpNet, udpNet = "tcp6", "udp6"
	}

	listenAddr := formatHostPort(bindIP, cfg.Port)
	ln, err := net.Listen(tcpNet, listenAddr)
	if err != nil {
		return fmt.Errorf("SIP server TCP listen %s: %w", listenAddr, err)
	}
	actualTCP := ln.Addr().(*net.TCPAddr)
	port := actualTCP.Port

	udpAddr := &net.UDPAddr{IP: net.ParseIP(bindIP), Port: port}
	udpConn, err := net.ListenUDP(udpNet, udpAddr)
	if err != nil {
		_ = ln.Close()
		return fmt.Errorf("SIP server UDP listen %s: %w", formatHostPort(bindIP, port), err)
	}

	srv := &sipServer{
		gateway:     g,
		cfg:         cfg,
		tcpListener: ln,
		udpConn:     udpConn,
		listenPort:  port,
		nonces:        make(map[string]time.Time),
		conns:         make(map[net.Conn]struct{}),
		udpSessions:   make(map[string]*sipSession),
		activeClients: make(map[string]*registeredClient),
		msgTx:         make(map[string]*sipMessageTx),
	}

	displayListen := fmt.Sprintf("%s (UDP+TCP)", formatHostPort(bindIP, port))
	g.setStatus(func(s *Status) {
		s.State = "connecting"
		s.LastError = ""
		s.RegisteredAt = nil
		s.LocalAddress = displayListen
		s.RemoteAddress = ""
	})
	g.logger.Info("SIP server listening", "listen", displayListen, "network", cfg.Network, "domain", cfg.EffectiveDomain())

	defer srv.closeAll()

	errCh := make(chan error, 2)
	go func() {
		errCh <- srv.serveUDP(ctx)
	}()
	go func() {
		errCh <- srv.serveTCP(ctx)
	}()

	expiryTicker := time.NewTicker(15 * time.Second)
	defer expiryTicker.Stop()

	for {
		select {
		case <-ctx.Done():
			return nil
		case <-g.reconfigCh:
			return nil
		case <-g.reconnectCh:
			return nil
		case err := <-errCh:
			if ctx.Err() != nil {
				return nil
			}
			return err
		case <-expiryTicker.C:
			srv.checkRegistrationExpiry()
		}
	}
}

func (s *sipServer) closeAll() {
	if s.tcpListener != nil {
		_ = s.tcpListener.Close()
	}
	if s.udpConn != nil {
		_ = s.udpConn.Close()
	}
	s.connsMu.Lock()
	for c := range s.conns {
		_ = c.Close()
	}
	s.conns = make(map[net.Conn]struct{})
	s.connsMu.Unlock()

	s.udpMu.Lock()
	for _, sess := range s.udpSessions {
		sess.Close()
	}
	s.udpSessions = make(map[string]*sipSession)
	s.udpMu.Unlock()
}

func (s *sipServer) issueNonce() string {
	nonce := randomHex(16)
	now := time.Now()
	s.noncesMu.Lock()
	for k, exp := range s.nonces {
		if now.After(exp) {
			delete(s.nonces, k)
		}
	}
	s.nonces[nonce] = now.Add(serverNonceTTL)
	s.noncesMu.Unlock()
	return nonce
}

func (s *sipServer) validateNonce(nonce string) bool {
	if nonce == "" {
		return false
	}
	now := time.Now()
	s.noncesMu.Lock()
	exp, ok := s.nonces[nonce]
	if ok && now.After(exp) {
		delete(s.nonces, nonce)
		ok = false
	}
	s.noncesMu.Unlock()
	return ok
}

func (s *sipServer) checkRegistrationExpiry() {
	now := time.Now()
	var expired []*registeredClient
	s.activeMu.Lock()
	for key, client := range s.activeClients {
		if client != nil && !client.expires.IsZero() && now.After(client.expires) {
			expired = append(expired, client)
			delete(s.activeClients, key)
		}
	}
	s.activeMu.Unlock()

	if len(expired) > 0 {
		for _, client := range expired {
			if client.sess != nil {
				client.sess.setRegistered(false)
			}
			s.gateway.clearServerSession(client.username, client.sess)
		}
		s.syncServerStatus()
	}
}

func (s *sipServer) serveUDP(ctx context.Context) error {
	buf := make([]byte, 65535)
	for {
		n, srcAddr, err := s.udpConn.ReadFromUDP(buf)
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				return nil
			}
			return fmt.Errorf("UDP read: %w", err)
		}
		raw := append([]byte(nil), buf[:n]...)
		msg, parseErr := parseSIPPacket(raw)
		if parseErr != nil {
			continue
		}
		if msg.IsResponse {
			sess := s.findUDPSessionForResponse(srcAddr, msg)
			if sess != nil {
				sess.handleIncomingPacket(msg)
			}
			continue
		}
		go s.handleRequest(ctx, msg, "udp", srcAddr, nil, nil)
	}
}

func (s *sipServer) serveTCP(ctx context.Context) error {
	for {
		conn, err := s.tcpListener.Accept()
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				return nil
			}
			return fmt.Errorf("TCP accept: %w", err)
		}
		s.connsMu.Lock()
		s.conns[conn] = struct{}{}
		s.connsMu.Unlock()

		go s.handleTCPConn(ctx, conn)
	}
}

func (s *sipServer) handleTCPConn(ctx context.Context, conn net.Conn) {
	defer func() {
		s.connsMu.Lock()
		delete(s.conns, conn)
		s.connsMu.Unlock()
		_ = conn.Close()
	}()

	remoteAddr := conn.RemoteAddr()
	var sess *sipSession
	br := bufio.NewReader(conn)
	for {
		msg, err := readSIPMessage(br)
		if err != nil {
			if sess != nil {
				s.clearSessionIfActive(sess)
				sess.Close()
			}
			return
		}
		if msg.IsResponse {
			if sess != nil {
				sess.handleIncomingPacket(msg)
			}
			continue
		}
		sess = s.handleRequest(ctx, msg, "tcp", remoteAddr, conn, sess)
	}
}

func (s *sipServer) clearSessionIfActive(sess *sipSession) {
	if sess == nil {
		return
	}
	var removedUsers []string
	s.activeMu.Lock()
	for key, client := range s.activeClients {
		if client != nil && client.sess == sess {
			removedUsers = append(removedUsers, client.username)
			delete(s.activeClients, key)
		}
	}
	s.activeMu.Unlock()

	if len(removedUsers) > 0 {
		sess.setRegistered(false)
		for _, u := range removedUsers {
			s.gateway.clearServerSession(u, sess)
		}
		s.syncServerStatus()
	}
}

func (s *sipServer) syncServerStatus() {
	s.activeMu.Lock()
	items := make([]*registeredClient, 0, len(s.activeClients))
	for _, c := range s.activeClients {
		if c != nil {
			items = append(items, c)
		}
	}
	s.activeMu.Unlock()

	if len(items) == 0 {
		s.gateway.setStatus(func(st *Status) {
			if st.Enabled && s.gateway.currentConfig().IsServerMode() {
				st.State = "connecting"
				st.RegisteredAt = nil
				st.RemoteAddress = ""
			}
		})
		return
	}

	sort.Slice(items, func(i, j int) bool {
		return strings.ToLower(items[i].username) < strings.ToLower(items[j].username)
	})

	parts := make([]string, 0, len(items))
	for _, c := range items {
		if len(items) == 1 {
			if c.username != "" {
				parts = append(parts, fmt.Sprintf("%s · %s", c.username, c.remoteDisplay))
			} else {
				parts = append(parts, c.remoteDisplay)
			}
		} else if c.username != "" {
			parts = append(parts, fmt.Sprintf("%s (%s)", c.username, c.remoteDisplay))
		} else {
			parts = append(parts, c.remoteDisplay)
		}
	}
	remoteDisplay := strings.Join(parts, ", ")
	now := time.Now().UTC()
	s.gateway.setStatus(func(st *Status) {
		st.State = "registered"
		st.LastError = ""
		if st.RegisteredAt == nil {
			st.RegisteredAt = &now
		}
		st.RemoteAddress = remoteDisplay
	})
}

func (s *sipServer) findUDPSessionForResponse(srcAddr net.Addr, msg *sipMessage) *sipSession {
	prefix := srcAddr.String() + "|"
	s.udpMu.Lock()
	defer s.udpMu.Unlock()
	var fallback *sipSession
	for k, sess := range s.udpSessions {
		if sess == nil || !strings.HasPrefix(k, prefix) {
			continue
		}
		if fallback == nil {
			fallback = sess
		}
		if sess.hasPendingTx(msg) {
			return sess
		}
	}
	return fallback
}

func (s *sipServer) findDialogSession(callID string, srcAddr net.Addr, transport string, existing *sipSession) *sipSession {
	if existing != nil {
		return existing
	}
	if callID != "" {
		s.udpMu.Lock()
		for _, sess := range s.udpSessions {
			if sess == nil {
				continue
			}
			sess.dialogMu.Lock()
			_, has := sess.dialogs[callID]
			sess.dialogMu.Unlock()
			if has {
				s.udpMu.Unlock()
				return sess
			}
		}
		s.udpMu.Unlock()

		s.activeMu.Lock()
		for _, client := range s.activeClients {
			if client == nil || client.sess == nil {
				continue
			}
			client.sess.dialogMu.Lock()
			_, has := client.sess.dialogs[callID]
			client.sess.dialogMu.Unlock()
			if has {
				s.activeMu.Unlock()
				return client.sess
			}
		}
		s.activeMu.Unlock()
	}
	if transport == "udp" && srcAddr != nil {
		prefix := srcAddr.String() + "|"
		s.udpMu.Lock()
		for k, sess := range s.udpSessions {
			if sess != nil && strings.HasPrefix(k, prefix) {
				s.udpMu.Unlock()
				return sess
			}
		}
		s.udpMu.Unlock()
	}
	s.activeMu.Lock()
	for _, client := range s.activeClients {
		if client != nil && client.sess != nil {
			s.activeMu.Unlock()
			return client.sess
		}
	}
	s.activeMu.Unlock()
	return nil
}

func (s *sipServer) replyDirect(req *sipMessage, transport string, srcAddr net.Addr, conn net.Conn, status int, reason, localTag string, extraHeaders []string, body []byte) error {
	resp := buildServerSIPResponse(req, srcAddr, transport == "udp", status, reason, localTag, extraHeaders, body)
	if transport == "udp" {
		udpTarget, ok := srcAddr.(*net.UDPAddr)
		if !ok {
			return errors.New("invalid UDP source address")
		}
		_, err := s.udpConn.WriteToUDP(resp, udpTarget)
		return err
	}
	if conn == nil {
		return errors.New("missing TCP connection")
	}
	_ = conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
	_, err := conn.Write(resp)
	_ = conn.SetWriteDeadline(time.Time{})
	return err
}

func (s *sipServer) getOrCreateSession(transport string, srcAddr net.Addr, conn net.Conn, existing *sipSession, username, deviceID string) *sipSession {
	if existing != nil {
		if username != "" {
			existing.username = username
		}
		existing.deviceID = deviceID
		return existing
	}
	if transport == "udp" {
		key := srcAddr.String() + "|" + strings.ToLower(strings.TrimSpace(username))
		s.udpMu.Lock()
		defer s.udpMu.Unlock()
		if sess := s.udpSessions[key]; sess != nil {
			if username != "" {
				sess.username = username
			}
			sess.deviceID = deviceID
			return sess
		}
		sess := s.newClientSession("udp", srcAddr, nil, username, deviceID)
		s.udpSessions[key] = sess
		return sess
	}
	return s.newClientSession("tcp", srcAddr, conn, username, deviceID)
}

func (s *sipServer) newClientSession(transport string, srcAddr net.Addr, conn net.Conn, username, deviceID string) *sipSession {
	srcIP, srcPort := splitAddrIPPort(srcAddr)
	localIP := localIPForPeer(conn, srcIP)
	if localIP == nil || localIP.IsUnspecified() {
		if srcIP != nil && srcIP.To4() == nil {
			localIP = net.IPv6loopback
		} else {
			localIP = net.IPv4(127, 0, 0, 1)
		}
	}

	sess := &sipSession{
		gateway:       s.gateway,
		cfg:           s.cfg,
		conn:          conn,
		isDatagram:    transport == "udp",
		isServerSide:  true,
		username:      username,
		deviceID:      deviceID,
		transport:     transport,
		localIP:       localIP,
		localPort:     s.listenPort,
		localAddrStr:  formatHostPort(localIP.String(), s.listenPort),
		remoteAddrStr: formatHostPort(ipStringOrEmpty(srcIP), srcPort),
		fromTag:       randomHex(8),
		cseq:          1,
		txMap:         make(map[txKey]chan *sipMessage),
		dialogs:       make(map[string]*bridgeCall),
		closedCh:      make(chan struct{}),
	}
	if transport == "udp" {
		udpTarget, _ := srcAddr.(*net.UDPAddr)
		sess.writeFn = func(data []byte) error {
			if udpTarget == nil {
				return errors.New("missing UDP peer address")
			}
			_, err := s.udpConn.WriteToUDP(data, udpTarget)
			return err
		}
	} else {
		sess.writeFn = func(data []byte) error {
			_ = conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
			_, err := conn.Write(data)
			_ = conn.SetWriteDeadline(time.Time{})
			return err
		}
	}
	return sess
}

func (s *sipServer) handleRequest(
	ctx context.Context,
	req *sipMessage,
	transport string,
	srcAddr net.Addr,
	conn net.Conn,
	existing *sipSession,
) *sipSession {
	switch req.Method {
	case "OPTIONS":
		_ = s.replyDirect(req, transport, srcAddr, conn, 200, "OK", randomHex(8), []string{
			"Allow: INVITE, ACK, CANCEL, BYE, OPTIONS, MESSAGE, INFO",
		}, nil)
		return existing
	case "ACK":
		return existing
	case "BYE", "CANCEL", "INFO":
		callID := strings.TrimSpace(req.value("Call-ID"))
		sess := s.findDialogSession(callID, srcAddr, transport, existing)
		if sess != nil {
			sess.dispatchRequest(req)
		} else {
			_ = s.replyDirect(req, transport, srcAddr, conn, 481, "Call/Transaction Does Not Exist", randomHex(8), nil, nil)
		}
		return sess
	case "REGISTER":
		return s.handleRegister(ctx, req, transport, srcAddr, conn, existing)
	case "MESSAGE":
		return s.handleMessage(ctx, req, transport, srcAddr, conn, existing)
	case "INVITE":
		authedUser, boundDeviceID, ok := s.authorizeRequest(ctx, req, transport, srcAddr, conn)
		if !ok {
			return existing
		}
		sess := s.getOrCreateSession(transport, srcAddr, conn, existing, authedUser, boundDeviceID)
		s.recordClientSeen(sess, transport)
		s.handleInvite(ctx, req, sess)
		return sess
	default:
		_ = s.replyDirect(req, transport, srcAddr, conn, 405, "Method Not Allowed", randomHex(8), nil, nil)
		return existing
	}
}

func (s *sipServer) authorizeRequest(ctx context.Context, req *sipMessage, transport string, srcAddr net.Addr, conn net.Conn) (authedUser, boundDeviceID string, ok bool) {
	realm := s.cfg.EffectiveDomain()
	type authCandidate struct {
		username string
		deviceID string
	}
	var candidates []authCandidate
	seen := make(map[string]struct{})
	if s.gateway != nil && s.gateway.backend != nil {
		for _, d := range s.gateway.backend.ListDevices(ctx) {
			ext := strings.TrimSpace(d.SIPExtension)
			if ext == "" {
				continue
			}
			lower := strings.ToLower(ext)
			if _, exists := seen[lower]; exists {
				continue
			}
			seen[lower] = struct{}{}
			candidates = append(candidates, authCandidate{username: ext, deviceID: d.ID})
		}
	}
	globalUser := strings.TrimSpace(s.cfg.EffectiveAuthUsername())
	if globalUser != "" {
		lower := strings.ToLower(globalUser)
		if _, exists := seen[lower]; !exists {
			candidates = append(candidates, authCandidate{username: globalUser, deviceID: ""})
		}
	}
	for _, c := range candidates {
		if verifyDigestAuthorization(req, c.username, s.cfg.Password, realm, s.validateNonce) {
			return c.username, c.deviceID, true
		}
	}
	nonce := s.issueNonce()
	_ = s.replyDirect(req, transport, srcAddr, conn, 401, "Unauthorized", randomHex(8), []string{
		buildDigestChallengeHeader(realm, nonce),
	}, nil)
	return "", "", false
}

func (s *sipServer) handleRegister(
	ctx context.Context,
	req *sipMessage,
	transport string,
	srcAddr net.Addr,
	conn net.Conn,
	existing *sipSession,
) *sipSession {
	authedUser, boundDeviceID, ok := s.authorizeRequest(ctx, req, transport, srcAddr, conn)
	if !ok {
		return existing
	}
	sess := s.getOrCreateSession(transport, srcAddr, conn, existing, authedUser, boundDeviceID)
	s.recordClientSeen(sess, transport)

	expires := parseRegisterExpires(req, s.cfg.RegisterExpires)
	if expires == 0 {
		s.clearSessionIfActive(sess)
		_ = s.replyDirect(req, transport, srcAddr, conn, 200, "OK", sess.fromTag, []string{
			"Expires: 0",
		}, nil)
		s.gateway.logger.Info("SIP client unregistered", "username", authedUser, "remote", sess.remoteAddrStr, "transport", strings.ToUpper(transport))
		return sess
	}

	if expires < 60 {
		expires = 60
	} else if expires > 3600 {
		expires = 3600
	}

	srcIP, srcPort := splitAddrIPPort(srcAddr)
	contactURI := extractHeaderURI(req.value("Contact"))
	if contactURI == "" {
		contactURI = fmt.Sprintf("sip:%s@%s;transport=%s", firstNonEmpty(authedUser, s.cfg.Username), formatHostPort(ipStringOrEmpty(srcIP), srcPort), transport)
	}

	sess.setPeerTarget(contactURI)
	sess.setRegistered(true)

	remoteDisplay := fmt.Sprintf("%s (%s)", sess.remoteAddrStr, strings.ToUpper(transport))
	key := strings.ToLower(strings.TrimSpace(authedUser))
	s.activeMu.Lock()
	s.activeClients[key] = &registeredClient{
		username:      authedUser,
		deviceID:      boundDeviceID,
		remoteDisplay: remoteDisplay,
		sess:          sess,
		expires:       time.Now().Add(time.Duration(expires) * time.Second),
	}
	s.activeMu.Unlock()

	s.gateway.setServerSession(authedUser, sess)
	s.gateway.notifyClientRegistered(sess)
	s.syncServerStatus()
	s.gateway.logger.Info("SIP client registered", "username", authedUser, "device_id", boundDeviceID, "remote", remoteDisplay, "contact", contactURI, "expires", expires)

	_ = s.replyDirect(req, transport, srcAddr, conn, 200, "OK", sess.fromTag, []string{
		fmt.Sprintf("Contact: <%s>;expires=%d", contactURI, expires),
		fmt.Sprintf("Expires: %d", expires),
	}, nil)
	return sess
}

func (s *sipServer) recordClientSeen(sess *sipSession, transport string) {
	if sess == nil || sess.remoteAddrStr == "" {
		return
	}
	now := time.Now().UTC()
	remoteDisplay := fmt.Sprintf("%s (%s)", sess.remoteAddrStr, strings.ToUpper(transport))
	s.gateway.setStatus(func(st *Status) {
		st.LastRemoteAddress = remoteDisplay
		st.LastSeenAt = &now
	})
}

func (s *sipServer) handleMessage(
	ctx context.Context,
	req *sipMessage,
	transport string,
	srcAddr net.Addr,
	conn net.Conn,
	existing *sipSession,
) *sipSession {
	authedUser, boundDeviceID, ok := s.authorizeRequest(ctx, req, transport, srcAddr, conn)
	if !ok {
		return existing
	}
	sess := s.getOrCreateSession(transport, srcAddr, conn, existing, authedUser, boundDeviceID)
	s.recordClientSeen(sess, transport)

	txKey := sipMessageTxKey(req)
	now := time.Now()
	s.msgTxMu.Lock()
	for k, item := range s.msgTx {
		if now.Sub(item.createdAt) > 60*time.Second {
			delete(s.msgTx, k)
		}
	}
	if existingTx := s.msgTx[txKey]; existingTx != nil {
		done := existingTx.done
		status := existingTx.status
		reason := existingTx.reason
		tag := existingTx.localTag
		s.msgTxMu.Unlock()
		if done {
			_ = s.replyDirect(req, transport, srcAddr, conn, status, reason, tag, nil, nil)
		}
		return sess
	}
	tx := &sipMessageTx{
		localTag:  randomHex(8),
		createdAt: now,
	}
	s.msgTx[txKey] = tx
	s.msgTxMu.Unlock()

	finish := func(status int, reason string) {
		s.msgTxMu.Lock()
		tx.done = true
		tx.status = status
		tx.reason = reason
		s.msgTxMu.Unlock()
		_ = s.replyDirect(req, transport, srcAddr, conn, status, reason, tx.localTag, nil, nil)
	}

	selfUser := firstNonEmpty(sess.username, s.cfg.Username)
	deviceIndex, number, isSelf := parseServerSMSTarget(req.URI, req.value("To"), selfUser)
	if isSelf {
		s.msgTxMu.Lock()
		tx.done = true
		tx.status = 200
		tx.reason = "OK"
		s.msgTxMu.Unlock()
		sess.handleIncomingMessage(req)
		return sess
	}

	mime := normalizeMIME(req.value("Content-Type"))
	if mime == "application/im-iscomposing+xml" || mime == "message/imdn+xml" {
		finish(200, "OK")
		return sess
	}

	if number == "" {
		s.gateway.logger.Warn("SIP server MESSAGE rejected (404 invalid SMS target)", "request_uri", req.URI, "to", req.value("To"))
		finish(404, "Not Found")
		return sess
	}

	text, ok := extractSIPMessageText(req.value("Content-Type"), req.Body)
	if !ok {
		s.gateway.logger.Warn("SIP server MESSAGE rejected (415 unsupported media type)", "content_type", req.value("Content-Type"))
		finish(415, "Unsupported Media Type")
		return sess
	}
	if text == "" {
		finish(400, "Bad Request")
		return sess
	}

	if s.gateway.backend == nil {
		finish(503, "Service Unavailable")
		return sess
	}

	deviceID, err := s.gateway.resolveBoundOrIndexedDevice(ctx, sess.deviceID, deviceIndex)
	if err != nil {
		s.gateway.logger.Warn("SIP server MESSAGE rejected (503 device unavailable)", "device_index", deviceIndex, "error", err)
		finish(503, "Service Unavailable")
		return sess
	}

	sendCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	err = s.gateway.backend.SendSMS(sendCtx, deviceID, number, text)
	cancel()
	if err != nil {
		s.gateway.logger.Warn("SIP server outbound SMS failed", "device_id", deviceID, "number", number, "error", err)
		finish(503, "Service Unavailable")
		return sess
	}

	s.gateway.logger.Info("SIP server outbound SMS sent", "device_id", deviceID, "number", number, "body_len", len(text))
	finish(200, "OK")
	return sess
}

func sipMessageTxKey(req *sipMessage) string {
	callID := strings.TrimSpace(req.value("Call-ID"))
	cseq := strings.TrimSpace(req.value("CSeq"))
	branch := ""
	if vias := req.values("Via"); len(vias) > 0 {
		for _, part := range strings.Split(vias[0], ";") {
			trimmed := strings.TrimSpace(part)
			if len(trimmed) > len("branch=") && strings.EqualFold(trimmed[:len("branch=")], "branch=") {
				branch = strings.TrimSpace(trimmed[len("branch="):])
				break
			}
		}
	}
	return callID + "|" + cseq + "|" + branch
}

func (s *sipServer) handleInvite(ctx context.Context, req *sipMessage, sess *sipSession) {
	sipCallID := strings.TrimSpace(req.value("Call-ID"))

	// Handle re-INVITE on an existing dialog cleanly.
	sess.dialogMu.Lock()
	existingBC := sess.dialogs[sipCallID]
	sess.dialogMu.Unlock()
	if existingBC != nil && existingBC.rtp != nil {
		if len(req.Body) > 0 {
			_ = existingBC.rtp.configureRemote(req.Body)
		}
		answer := existingBC.rtp.answerSDP(sess.advertiseRTPAddress())
		_ = sess.writeRaw(buildServerSIPResponse(req, nil, false, 200, "OK", sess.fromTag, []string{
			sess.contactHeader(),
			"Content-Type: application/sdp",
		}, answer))
		return
	}

	selfUser := firstNonEmpty(sess.username, s.cfg.Username)
	deviceIndex, number, isSelf := parseServerDialTarget(req.URI, selfUser)
	if isSelf {
		sess.handleIncomingInvite(req)
		return
	}
	if number == "" {
		s.gateway.logger.Warn("SIP server INVITE rejected (404 invalid dial target)", "request_uri", req.URI)
		_ = sess.writeRaw(buildSIPResponse(req, 404, "Not Found", sess.fromTag, nil, nil))
		return
	}

	sess.handleServerDirectInvite(ctx, req, deviceIndex, number)
}

func (s *sipSession) handleServerDirectInvite(ctx context.Context, req *sipMessage, deviceIndex int, number string) {
	from := req.value("From")
	sipCallID := strings.TrimSpace(req.value("Call-ID"))
	s.gateway.logger.Info("SIP server direct INVITE received", "from", from, "number", number, "device_index", deviceIndex, "call_id", sipCallID)

	deviceID, err := s.gateway.resolveBoundOrIndexedDevice(ctx, s.deviceID, deviceIndex)
	if err != nil {
		s.gateway.logger.Warn("SIP server INVITE rejected (503 device unavailable)", "error", err)
		_ = s.writeRaw(buildSIPResponse(req, 503, "Service Unavailable", s.fromTag, nil, nil))
		return
	}

	s.gateway.callMu.Lock()
	if s.gateway.activeCall != nil {
		s.gateway.callMu.Unlock()
		s.gateway.logger.Warn("SIP server INVITE rejected (486 busy)", "from", from)
		_ = s.writeRaw(buildSIPResponse(req, 486, "Busy Here", s.fromTag, nil, nil))
		return
	}

	// Bind RTP matching the offer IP family so IPv4/IPv6 clients both work cleanly.
	bindIP := s.localBindIP()
	advertiseIP := s.advertiseRTPAddress()
	if len(req.Body) > 0 {
		if parsed, pErr := parseAudioSDP(req.Body); pErr == nil && parsed.IP != nil {
			if parsed.IP.To4() != nil {
				bindIP = net.IPv4zero
				if s.cfg.RTPIP != "" {
					if custom := net.ParseIP(s.cfg.RTPIP); custom != nil && custom.To4() != nil {
						advertiseIP = custom.To4()
					}
				} else if probed := probeRouteLocalIP(parsed.IP); probed != nil && probed.To4() != nil {
					advertiseIP = probed.To4()
				} else if s.localIP != nil && s.localIP.To4() != nil && !isFakeIPBenchRange(s.localIP) {
					advertiseIP = s.localIP.To4()
				}
			} else {
				bindIP = net.IPv6zero
				if s.cfg.RTPIP != "" {
					if custom := net.ParseIP(s.cfg.RTPIP); custom != nil && custom.To4() == nil {
						advertiseIP = custom
					}
				} else if probed := probeRouteLocalIP(parsed.IP); probed != nil && probed.To4() == nil {
					advertiseIP = probed
				}
			}
		}
	}

	rtp, err := newRTPSession(bindIP, s.cfg.RTPPortMin, s.cfg.RTPPortMax)
	if err != nil {
		s.gateway.callMu.Unlock()
		s.gateway.logger.Warn("SIP server INVITE failed to open RTP socket (500)", "error", err)
		_ = s.writeRaw(buildSIPResponse(req, 500, "Server Internal Error", s.fromTag, nil, nil))
		return
	}
	if len(req.Body) > 0 {
		if err := rtp.configureRemote(req.Body); err != nil {
			s.gateway.callMu.Unlock()
			_ = rtp.Close()
			s.gateway.logger.Warn("SIP server INVITE SDP rejected (488)", "error", err)
			_ = s.writeRaw(buildSIPResponse(req, 488, "Not Acceptable Here", s.fromTag, nil, nil))
			return
		}
	}

	localTag := randomHex(8)
	remoteTarget := extractHeaderURI(req.value("Contact"))
	if remoteTarget == "" {
		remoteTarget = s.peerTargetURI()
	}
	routes := reverseStringSlice(req.values("Record-Route"))

	bc := &bridgeCall{
		gateway:      s.gateway,
		session:      s,
		rtp:          rtp,
		sipCallID:    sipCallID,
		localFrom:    ensureTag(req.value("To"), localTag),
		remoteTo:     req.value("From"),
		remoteTarget: remoteTarget,
		routes:       routes,
		incomingReq:  req,
		dtmfBufCh:    make(chan byte, 32),
		info: ActiveCallStatus{
			DeviceID:   deviceID,
			PeerNumber: number,
			Direction:  "outbound",
			State:      "dialing",
			StartedAt:  time.Now().UTC(),
		},
		doneCh: make(chan struct{}),
	}
	s.gateway.activeCall = bc
	s.gateway.callMu.Unlock()

	s.dialogMu.Lock()
	s.dialogs[sipCallID] = bc
	s.dialogMu.Unlock()

	_ = s.writeRaw(buildSIPResponse(req, 100, "Trying", "", nil, nil))
	_ = s.writeRaw(buildSIPResponse(req, 180, "Ringing", localTag, []string{s.contactHeader()}, nil))

	go bc.runServerDirectDialAndBridge(req, localTag, advertiseIP, deviceID, number)
}

func (bc *bridgeCall) runServerDirectDialAndBridge(
	req *sipMessage,
	localTag string,
	advertiseIP net.IP,
	deviceID, number string,
) {
	defer bc.cleanup()

	dialCtx, dialCancel := context.WithTimeout(context.Background(), 15*time.Second)
	label, transport, callID, media, err := bc.gateway.backend.DialOutbound(dialCtx, deviceID, number)
	dialCancel()

	// If the phone canceled while DialOutbound was in flight, hang up the cellular/VoWiFi leg and reply 487.
	select {
	case <-bc.doneCh:
		if err == nil {
			hCtx, hCancel := context.WithTimeout(context.Background(), 5*time.Second)
			_ = bc.gateway.backend.HangupCall(hCtx, deviceID, transport, callID)
			hCancel()
		}
		if media != nil {
			_ = media.Close()
		}
		_ = bc.session.writeRaw(buildSIPResponse(req, 487, "Request Terminated", localTag, nil, nil))
		return
	default:
	}

	if err != nil {
		bc.gateway.logger.Warn("SIP server direct dial failed", "device_id", deviceID, "number", number, "error", err)
		_ = bc.session.writeRaw(buildSIPResponse(req, 503, "Service Unavailable", localTag, nil, nil))
		return
	}

	bc.info.DeviceLabel = firstNonEmpty(label, deviceID)
	bc.info.Transport = transport
	bc.callID = callID

	if media == nil {
		mediaCtx, mediaCancel := context.WithTimeout(context.Background(), 15*time.Second)
		m, mErr := bc.gateway.backend.OpenCallMedia(mediaCtx, deviceID, transport, callID)
		mediaCancel()
		if mErr != nil {
			hCtx, hCancel := context.WithTimeout(context.Background(), 5*time.Second)
			_ = bc.gateway.backend.HangupCall(hCtx, deviceID, transport, callID)
			hCancel()
			_ = bc.session.writeRaw(buildSIPResponse(req, 503, "Service Unavailable", localTag, nil, nil))
			return
		}
		media = m
	}
	bc.media = media

	answer := bc.rtp.answerSDP(advertiseIP)
	resp := buildSIPResponse(req, 200, "OK", localTag, []string{
		bc.session.contactHeader(),
		"Content-Type: application/sdp",
	}, answer)
	if err := bc.session.writeRaw(resp); err != nil {
		return
	}

	offerFamily, offerProto, offerMedias, answerFamily, answerProto, codec, srtp := bc.rtp.answerSummary(advertiseIP)
	bc.gateway.logger.Info("SIP server direct INVITE answered (200 OK)",
		"call_id", bc.sipCallID,
		"number", number,
		"offer_ip_family", offerFamily,
		"offer_proto", offerProto,
		"offer_medias", offerMedias,
		"answer_ip_family", answerFamily,
		"answer_proto", answerProto,
		"codec", codec,
		"srtp", srtp,
	)

	bc.rtp.SendPunch()
	bc.info.State = "active"
	bc.bridgeMediaLoop("outbound")
}

func buildServerSIPResponse(
	req *sipMessage,
	srcAddr net.Addr,
	isUDP bool,
	status int,
	reason, localTag string,
	extraHeaders []string,
	body []byte,
) []byte {
	if !isUDP || req == nil || srcAddr == nil {
		return buildSIPResponse(req, status, reason, localTag, extraHeaders, body)
	}
	srcIP, srcPort := splitAddrIPPort(srcAddr)
	if srcIP == nil {
		return buildSIPResponse(req, status, reason, localTag, extraHeaders, body)
	}

	// Clone Via list and annotate the top Via with received/rport (RFC 3581).
	vias := req.values("Via")
	cloned := *req
	clonedHeaders := make(map[string][]string, len(req.Headers))
	for k, v := range req.Headers {
		clonedHeaders[k] = append([]string(nil), v...)
	}
	if len(vias) > 0 {
		topVia := rewriteViaNAT(vias[0], srcIP.String(), srcPort)
		clonedHeaders["via"][0] = topVia
	}
	cloned.Headers = clonedHeaders
	return buildSIPResponse(&cloned, status, reason, localTag, extraHeaders, body)
}

func rewriteViaNAT(via, srcIP string, srcPort int) string {
	parts := strings.Split(via, ";")
	out := make([]string, 0, len(parts)+2)
	hasReceived := false
	hasRport := false
	for i, p := range parts {
		if i == 0 {
			out = append(out, p)
			continue
		}
		trimmed := strings.TrimSpace(p)
		lower := strings.ToLower(trimmed)
		if strings.HasPrefix(lower, "received=") {
			hasReceived = true
		} else if lower == "rport" {
			hasRport = true
			out = append(out, fmt.Sprintf("rport=%d", srcPort))
			continue
		} else if strings.HasPrefix(lower, "rport=") {
			hasRport = true
		}
		out = append(out, p)
	}
	if !hasReceived && srcIP != "" {
		out = append(out, "received="+srcIP)
	}
	if !hasRport && srcPort > 0 {
		out = append(out, fmt.Sprintf("rport=%d", srcPort))
	}
	return strings.Join(out, ";")
}

func parseRegisterExpires(req *sipMessage, fallback int) int {
	if req == nil {
		return fallback
	}
	for _, c := range req.values("Contact") {
		for _, part := range strings.Split(c, ";") {
			part = strings.TrimSpace(part)
			if len(part) > len("expires=") && strings.EqualFold(part[:len("expires=")], "expires=") {
				if v, err := strconv.Atoi(strings.TrimSpace(part[len("expires="):])); err == nil && v >= 0 {
					return v
				}
			}
		}
	}
	if raw := strings.TrimSpace(req.value("Expires")); raw != "" {
		if v, err := strconv.Atoi(raw); err == nil && v >= 0 {
			return v
		}
	}
	return fallback
}

func splitAddrIPPort(addr net.Addr) (net.IP, int) {
	switch a := addr.(type) {
	case *net.UDPAddr:
		return a.IP, a.Port
	case *net.TCPAddr:
		return a.IP, a.Port
	default:
		if addr == nil {
			return nil, 0
		}
		host, portStr, err := net.SplitHostPort(addr.String())
		if err != nil {
			return nil, 0
		}
		port, _ := strconv.Atoi(portStr)
		return net.ParseIP(host), port
	}
}

func localIPForPeer(conn net.Conn, peerIP net.IP) net.IP {
	if conn != nil {
		ip, _ := splitAddrIPPort(conn.LocalAddr())
		if ip != nil && !ip.IsUnspecified() {
			return ip
		}
	}
	if peerIP != nil {
		if probed := probeRouteLocalIP(peerIP); probed != nil {
			return probed
		}
	}
	return nil
}

func probeRouteLocalIP(remoteIP net.IP) net.IP {
	if remoteIP == nil {
		return nil
	}
	network := "udp4"
	if remoteIP.To4() == nil {
		network = "udp6"
	}
	c, err := net.DialUDP(network, nil, &net.UDPAddr{IP: remoteIP, Port: 5060})
	if err != nil {
		return nil
	}
	defer c.Close()
	ip, _ := splitAddrIPPort(c.LocalAddr())
	if ip == nil || ip.IsUnspecified() {
		return nil
	}
	return ip
}

func ipStringOrEmpty(ip net.IP) string {
	if ip == nil {
		return ""
	}
	return ip.String()
}
