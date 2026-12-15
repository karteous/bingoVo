package sipgateway

import (
	"bufio"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// CallMedia is a bidirectional 8 kHz mono 16-bit PCM stream.
type CallMedia interface {
	ReadPCM(ctx context.Context) ([]int16, error)
	WritePCM(samples []int16) error
	Close() error
}

// Recorder captures mixed uplink/downlink PCM samples for call recording.
type Recorder interface {
	AddUplink(samples []int16)
	AddDownlink(samples []int16)
}

// IncomingCall describes a cellular or VoWiFi incoming call.
type IncomingCall struct {
	DeviceID      string
	DeviceLabel   string
	CallID        string
	Caller        string
	CallerDisplay string
	Called        string
	Transport     string
}

// DeviceBrief describes a device available for outbound SIP dialing.
type DeviceBrief struct {
	ID           string
	Name         string
	Online       bool
	Transport    string
	SIPExtension string
}

// IncomingSMS describes an inbound cellular/VoWiFi SMS to forward to a SIP client.
type IncomingSMS struct {
	DeviceID      string
	DeviceLabel   string
	Sender        string
	SenderDisplay string
	Body          string
	Timestamp     time.Time
}

type pendingSIPMessage struct {
	deviceID    string
	senderUser  string
	displayName string
	body        string
	enqueuedAt  time.Time
}

// Backend bridges SIP gateway actions to VoCat's cellular and VoWiFi subsystems.
type Backend interface {
	ListDevices(ctx context.Context) []DeviceBrief
	AnswerIncoming(ctx context.Context, call IncomingCall) (resolvedCallID string, media CallMedia, err error)
	DialOutbound(ctx context.Context, deviceID, number string) (deviceLabel, transport, callID string, media CallMedia, err error)
	OpenCallMedia(ctx context.Context, deviceID, transport, callID string) (CallMedia, error)
	HangupCall(ctx context.Context, deviceID, transport, callID string) error
	SendDTMF(ctx context.Context, deviceID, transport, callID string, digit byte) error
	SendSMS(ctx context.Context, deviceID, phone, body string) error
	IsCallAlive(ctx context.Context, deviceID, transport, callID string) (alive bool, state string)
	StartBridgeRecord(ctx context.Context, deviceID, peerNumber, direction, transport string) (recordID int64, recorder Recorder, startedAt time.Time)
	FinishBridgeRecord(deviceID string, recordID int64, startedAt time.Time, recorder Recorder)
}

type txKey struct {
	callID string
	cseq   uint32
	method string
}

// Gateway manages a persistent SIP registration and bridges voice calls.
type Gateway struct {
	backend   Backend
	logger    *slog.Logger
	tlsConfig *tls.Config

	cfgMu sync.RWMutex
	cfg   Config

	statusMu sync.RWMutex
	status   Status

	sessionMu      sync.RWMutex
	activeSession  *sipSession
	serverSessions map[string]*sipSession // key = strings.ToLower(username)

	callMu     sync.Mutex
	activeCall *bridgeCall

	reconfigCh  chan struct{}
	reconnectCh chan struct{}

	yakPusher  *yakAPNsPusher
	regWaitMu  sync.Mutex
	regWaiters map[chan *sipSession]string

	pendingSMSMu sync.Mutex
	pendingSMS   []pendingSIPMessage
}

// New creates a new SIP Gateway instance.
func New(backend Backend, logger *slog.Logger) *Gateway {
	if logger == nil {
		logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	return &Gateway{
		backend:        backend,
		logger:         logger,
		cfg:            DefaultConfig(),
		status:         Status{State: "disabled"},
		serverSessions: make(map[string]*sipSession),
		reconfigCh:     make(chan struct{}, 1),
		reconnectCh:    make(chan struct{}, 1),
		yakPusher:      newYakAPNsPusher(),
		regWaiters:     make(map[chan *sipSession]string),
	}
}

// Status returns a snapshot of the current gateway state.
func (g *Gateway) Status() Status {
	g.statusMu.RLock()
	st := g.status
	g.statusMu.RUnlock()

	g.callMu.Lock()
	if g.activeCall != nil {
		cp := g.activeCall.info
		st.ActiveCall = &cp
	}
	g.callMu.Unlock()
	return st
}

// ApplyConfig updates the runtime config and wakes the connection loop.
func (g *Gateway) ApplyConfig(cfg Config) {
	normalized, err := NormalizeAndValidate(cfg)
	if err == nil {
		cfg = normalized
	}
	g.cfgMu.Lock()
	g.cfg = cfg
	g.cfgMu.Unlock()

	if !cfg.Enabled {
		g.setStatus(func(s *Status) {
			s.Enabled = false
			s.State = "disabled"
			s.LastError = ""
			s.RegisteredAt = nil
			s.LocalAddress = ""
			s.RemoteAddress = ""
			s.LastRemoteAddress = ""
			s.LastSeenAt = nil
		})
	} else {
		g.setStatus(func(s *Status) {
			s.Enabled = true
		})
	}

	g.closeActiveSession()
	select {
	case g.reconfigCh <- struct{}{}:
	default:
	}
}

// Reconnect forces the active SIP connection to reset and re-register.
func (g *Gateway) Reconnect() {
	g.closeActiveSession()
	select {
	case g.reconnectCh <- struct{}{}:
	default:
	}
}

func (g *Gateway) currentConfig() Config {
	g.cfgMu.RLock()
	defer g.cfgMu.RUnlock()
	return g.cfg
}

func (g *Gateway) setStatus(fn func(*Status)) {
	g.statusMu.Lock()
	fn(&g.status)
	g.statusMu.Unlock()
}

func (g *Gateway) currentSession() *sipSession {
	g.sessionMu.RLock()
	defer g.sessionMu.RUnlock()
	return g.activeSession
}

func (g *Gateway) closeActiveSession() {
	g.sessionMu.Lock()
	sess := g.activeSession
	g.activeSession = nil
	var extra []*sipSession
	for k, s := range g.serverSessions {
		if s != nil && s != sess {
			extra = append(extra, s)
		}
		delete(g.serverSessions, k)
	}
	g.sessionMu.Unlock()
	if sess != nil {
		sess.Close()
	}
	for _, s := range extra {
		s.Close()
	}
}

func (g *Gateway) setServerSession(username string, sess *sipSession) {
	key := strings.ToLower(strings.TrimSpace(username))
	if key == "" {
		return
	}
	g.sessionMu.Lock()
	if g.serverSessions == nil {
		g.serverSessions = make(map[string]*sipSession)
	}
	g.serverSessions[key] = sess
	g.activeSession = sess
	g.sessionMu.Unlock()
}

func (g *Gateway) clearServerSession(username string, sess *sipSession) {
	key := strings.ToLower(strings.TrimSpace(username))
	g.sessionMu.Lock()
	if key != "" && g.serverSessions[key] == sess {
		delete(g.serverSessions, key)
	}
	if g.activeSession == sess {
		g.activeSession = nil
		for _, other := range g.serverSessions {
			if other != nil && other.isRegistered() {
				g.activeSession = other
				break
			}
		}
	}
	g.sessionMu.Unlock()
}

func (g *Gateway) deviceExtension(deviceID string) string {
	if g.backend == nil || strings.TrimSpace(deviceID) == "" {
		return ""
	}
	for _, d := range g.backend.ListDevices(context.Background()) {
		if d.ID == deviceID {
			return strings.TrimSpace(d.SIPExtension)
		}
	}
	return ""
}

func (g *Gateway) sessionForDevice(deviceID string) *sipSession {
	cfg := g.currentConfig()
	if !cfg.IsServerMode() {
		return g.currentSession()
	}
	ext := g.deviceExtension(deviceID)
	g.sessionMu.RLock()
	defer g.sessionMu.RUnlock()
	if ext != "" {
		return g.serverSessions[strings.ToLower(ext)]
	}
	if globalUser := strings.ToLower(strings.TrimSpace(cfg.Username)); globalUser != "" {
		if sess := g.serverSessions[globalUser]; sess != nil {
			return sess
		}
	}
	if g.activeSession != nil && g.activeSession.deviceID == "" {
		return g.activeSession
	}
	return nil
}

func (g *Gateway) sessionMatchesDevice(sess *sipSession, deviceID string) bool {
	if sess == nil {
		return false
	}
	if deviceID == "" {
		return true
	}
	ext := g.deviceExtension(deviceID)
	if ext != "" {
		return strings.EqualFold(sess.username, ext) || sess.deviceID == deviceID
	}
	return sess.deviceID == "" || sess.deviceID == deviceID
}

func (g *Gateway) notifyClientRegistered(sess *sipSession) {
	if sess == nil {
		return
	}
	g.regWaitMu.Lock()
	for ch, waitDeviceID := range g.regWaiters {
		if !g.sessionMatchesDevice(sess, waitDeviceID) {
			continue
		}
		select {
		case ch <- sess:
		default:
		}
		delete(g.regWaiters, ch)
	}
	g.regWaitMu.Unlock()

	pending := g.takePendingSMSForSession(sess)
	if len(pending) > 0 {
		go g.flushPendingSMS(sess, pending)
	}
}

const (
	pendingSIPMessageMaxCount = 50
	pendingSIPMessageTTL      = 24 * time.Hour
)

// ShouldForwardSMS reports whether inbound SMS should be forwarded to the connected SIP client.
func (g *Gateway) ShouldForwardSMS() bool {
	cfg := g.currentConfig()
	return cfg.Enabled && cfg.IsServerMode()
}

// HandleIncomingSMS forwards an inbound cellular/VoWiFi SMS to the registered SIP client
// (or via YakPhone APNs alert push / pending queue when offline) in server mode.
func (g *Gateway) HandleIncomingSMS(sms IncomingSMS) {
	cfg := g.currentConfig()
	if !cfg.Enabled || !cfg.IsServerMode() || !cfg.MatchesDevice(sms.DeviceID) {
		return
	}
	if strings.TrimSpace(sms.Body) == "" {
		return
	}

	senderRaw := strings.TrimSpace(sms.Sender)
	senderUser := sanitizeSIPURIUser(senderRaw)
	if senderUser == "" {
		senderUser = "unknown"
	}
	displayName := firstNonEmpty(strings.TrimSpace(sms.SenderDisplay), senderRaw, "unknown")
	senderURI := fmt.Sprintf("sip:%s@%s", senderUser, formatURIHost(cfg.EffectiveDomain()))

	go func() {
		if sess := g.sessionForDevice(sms.DeviceID); sess != nil && sess.isRegistered() {
			ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
			status, err := sess.sendServerIncomingSMS(ctx, senderUser, displayName, sms.Body)
			cancel()
			if err == nil && status >= 200 && status < 300 {
				g.logger.Info("SIP server incoming SMS delivered", "device_id", sms.DeviceID, "sender", senderRaw, "status", status)
				return
			}
			g.logger.Warn("SIP server incoming SMS delivery failed", "device_id", sms.DeviceID, "sender", senderRaw, "status", status, "error", err)
		}

		if cfg.HasYakAlertPush() && g.yakPusher != nil {
			pushCtx, pushCancel := context.WithTimeout(context.Background(), 10*time.Second)
			apnsID, err := g.yakPusher.SendIncomingMessage(pushCtx, cfg, senderURI, displayName, sms.Body)
			pushCancel()
			if err != nil {
				g.logger.Warn("YakPhone APNs alert push failed", "sender", senderRaw, "apns_id", apnsID, "error", err)
			} else {
				g.logger.Info("YakPhone APNs alert push sent", "sender", senderRaw, "apns_id", apnsID)
				return
			}
		}

		g.enqueuePendingSMS(pendingSIPMessage{
			deviceID:    sms.DeviceID,
			senderUser:  senderUser,
			displayName: displayName,
			body:        sms.Body,
			enqueuedAt:  time.Now(),
		})
		g.logger.Info("SIP server incoming SMS queued for next client registration", "device_id", sms.DeviceID, "sender", senderRaw)
	}()
}

func (g *Gateway) enqueuePendingSMS(msg pendingSIPMessage) {
	now := time.Now()
	g.pendingSMSMu.Lock()
	defer g.pendingSMSMu.Unlock()
	kept := g.pendingSMS[:0]
	for _, item := range g.pendingSMS {
		if now.Sub(item.enqueuedAt) <= pendingSIPMessageTTL {
			kept = append(kept, item)
		}
	}
	kept = append(kept, msg)
	if len(kept) > pendingSIPMessageMaxCount {
		kept = kept[len(kept)-pendingSIPMessageMaxCount:]
	}
	g.pendingSMS = append([]pendingSIPMessage(nil), kept...)
}

func (g *Gateway) takePendingSMSForSession(sess *sipSession) []pendingSIPMessage {
	now := time.Now()
	g.pendingSMSMu.Lock()
	defer g.pendingSMSMu.Unlock()
	if len(g.pendingSMS) == 0 {
		return nil
	}
	var out []pendingSIPMessage
	var remaining []pendingSIPMessage
	for _, item := range g.pendingSMS {
		if now.Sub(item.enqueuedAt) > pendingSIPMessageTTL {
			continue
		}
		if g.sessionMatchesDevice(sess, item.deviceID) {
			out = append(out, item)
		} else {
			remaining = append(remaining, item)
		}
	}
	g.pendingSMS = remaining
	return out
}

func (g *Gateway) requeuePendingSMSFront(msgs []pendingSIPMessage) {
	if len(msgs) == 0 {
		return
	}
	now := time.Now()
	g.pendingSMSMu.Lock()
	defer g.pendingSMSMu.Unlock()
	merged := make([]pendingSIPMessage, 0, len(msgs)+len(g.pendingSMS))
	for _, item := range msgs {
		if now.Sub(item.enqueuedAt) <= pendingSIPMessageTTL {
			merged = append(merged, item)
		}
	}
	for _, item := range g.pendingSMS {
		if now.Sub(item.enqueuedAt) <= pendingSIPMessageTTL {
			merged = append(merged, item)
		}
	}
	if len(merged) > pendingSIPMessageMaxCount {
		merged = merged[len(merged)-pendingSIPMessageMaxCount:]
	}
	g.pendingSMS = merged
}

func (g *Gateway) flushPendingSMS(sess *sipSession, pending []pendingSIPMessage) {
	for i, msg := range pending {
		if !sess.isRegistered() {
			g.requeuePendingSMSFront(pending[i:])
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		status, err := sess.sendServerIncomingSMS(ctx, msg.senderUser, msg.displayName, msg.body)
		cancel()
		if err != nil || status < 200 || status >= 300 {
			g.logger.Warn("SIP server queued SMS delivery failed", "sender", msg.displayName, "status", status, "error", err)
			g.requeuePendingSMSFront(pending[i:])
			return
		}
	}
	g.logger.Info("SIP server queued SMS delivered", "count", len(pending))
}

func (g *Gateway) waitForClientRegister(ctx context.Context, deviceID string) *sipSession {
	ch := make(chan *sipSession, 1)
	g.regWaitMu.Lock()
	g.regWaiters[ch] = deviceID
	g.regWaitMu.Unlock()
	defer func() {
		g.regWaitMu.Lock()
		delete(g.regWaiters, ch)
		g.regWaitMu.Unlock()
	}()

	select {
	case sess := <-ch:
		return sess
	case <-ctx.Done():
		return nil
	}
}

func (g *Gateway) sendYakIncomingPush(ctx context.Context, cfg Config, callerNumber, callerName, callID string) error {
	if g.yakPusher == nil || !cfg.HasYakPush() {
		return errors.New("YakPhone push is not configured")
	}
	user := strings.TrimSpace(callerNumber)
	if user == "" {
		user = "unknown"
	}
	user = strings.NewReplacer("<", "", ">", "", " ", "", "\r", "", "\n", "").Replace(user)
	callerURI := fmt.Sprintf("sip:%s@%s", user, formatURIHost(cfg.EffectiveDomain()))
	apnsID, err := g.yakPusher.SendIncomingCall(ctx, cfg, callerURI, strings.TrimSpace(callerName), callID)
	if err != nil {
		g.logger.Warn("YakPhone APNs VoIP push failed", "caller", callerNumber, "apns_id", apnsID, "error", err)
		return err
	}
	g.logger.Info("YakPhone APNs VoIP push sent", "caller", callerNumber, "apns_id", apnsID)
	return nil
}

// Start runs the SIP registration and reconnect loop until ctx is canceled.
func (g *Gateway) Start(ctx context.Context) {
	if ctx == nil {
		ctx = context.Background()
	}
	backoff := 2 * time.Second
	for {
		select {
		case <-ctx.Done():
			g.closeActiveSession()
			return
		default:
		}

		cfg := g.currentConfig()
		if !cfg.Enabled {
			g.setStatus(func(s *Status) {
				s.Enabled = false
				s.State = "disabled"
				s.LastError = ""
				s.RegisteredAt = nil
			})
			select {
			case <-ctx.Done():
				return
			case <-g.reconfigCh:
				backoff = 2 * time.Second
			case <-g.reconnectCh:
				backoff = 2 * time.Second
			}
			continue
		}

		g.setStatus(func(s *Status) {
			s.Enabled = true
			s.State = "connecting"
		})

		// Drain any pending wakeup signals from before this session started.
		select {
		case <-g.reconfigCh:
		default:
		}
		select {
		case <-g.reconnectCh:
		default:
		}

		var err error
		if cfg.IsServerMode() {
			err = g.runServer(ctx, cfg)
		} else {
			err = g.runSession(ctx, cfg)
		}
		g.closeActiveSession()

		if ctx.Err() != nil {
			return
		}
		if err != nil {
			g.logger.Warn("SIP gateway session ended", "error", err)
			g.setStatus(func(s *Status) {
				if g.currentConfig().Enabled {
					s.State = "error"
					s.LastError = err.Error()
					s.RegisteredAt = nil
				}
			})
		}

		select {
		case <-ctx.Done():
			return
		case <-g.reconfigCh:
			backoff = 2 * time.Second
		case <-g.reconnectCh:
			backoff = 2 * time.Second
		case <-time.After(backoff):
			if backoff < 30*time.Second {
				backoff *= 2
				if backoff > 30*time.Second {
					backoff = 30 * time.Second
				}
			}
		}
	}
}

func (g *Gateway) runSession(ctx context.Context, cfg Config) error {
	sess, err := g.dialAndStartSession(ctx, cfg)
	if err != nil {
		return err
	}
	g.sessionMu.Lock()
	g.activeSession = sess
	g.sessionMu.Unlock()

	defer func() {
		g.sessionMu.Lock()
		if g.activeSession == sess {
			g.activeSession = nil
		}
		g.sessionMu.Unlock()
		sess.Close()
	}()

	g.setStatus(func(s *Status) {
		s.Enabled = true
		s.State = "connecting"
		s.LocalAddress = sess.localAddrStr
		s.RemoteAddress = sess.remoteAddrStr
	})

	expires, err := sess.register(ctx, cfg.RegisterExpires)
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	g.setStatus(func(s *Status) {
		s.State = "registered"
		s.LastError = ""
		s.RegisteredAt = &now
	})
	g.logger.Info("SIP gateway registered",
		"server", cfg.Server,
		"local", sess.localAddrStr,
		"remote", sess.remoteAddrStr,
		"expires", expires,
	)
	remoteHost, _, _ := net.SplitHostPort(sess.remoteAddrStr)
	if isFakeIPBenchRange(sess.localIP) || isFakeIPBenchRange(net.ParseIP(remoteHost)) {
		g.logger.Warn("SIP gateway connected via Fake-IP/TUN (198.18.0.0/15); bypass SIP server to DIRECT/fake-ip-filter or UDP RTP audio may be dropped",
			"local", sess.localAddrStr,
			"remote", sess.remoteAddrStr,
		)
	}

	refreshInterval := time.Duration(expires*3/4) * time.Second
	if refreshInterval < 30*time.Second {
		refreshInterval = 30 * time.Second
	}
	refreshTicker := time.NewTicker(refreshInterval)
	defer refreshTicker.Stop()

	keepaliveTicker := time.NewTicker(25 * time.Second)
	defer keepaliveTicker.Stop()

	for {
		select {
		case <-ctx.Done():
			unregCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			_, _ = sess.register(unregCtx, 0)
			cancel()
			return nil
		case <-g.reconfigCh:
			return nil
		case <-g.reconnectCh:
			return nil
		case <-sess.closedCh:
			if sess.readErr != nil {
				return sess.readErr
			}
			return errors.New("SIP connection closed")
		case <-refreshTicker.C:
			newExp, err := sess.register(ctx, cfg.RegisterExpires)
			if err != nil {
				return fmt.Errorf("SIP register refresh: %w", err)
			}
			t := time.Now().UTC()
			g.setStatus(func(s *Status) {
				s.RegisteredAt = &t
				s.LastError = ""
			})
			if newExp > 0 && newExp != expires {
				expires = newExp
				next := time.Duration(expires*3/4) * time.Second
				if next < 30*time.Second {
					next = 30 * time.Second
				}
				refreshTicker.Reset(next)
			}
		case <-keepaliveTicker.C:
			if err := sess.sendKeepalive(ctx); err != nil {
				return fmt.Errorf("SIP keepalive: %w", err)
			}
		}
	}
}

// HandleIncomingCall forwards a cellular or VoWiFi incoming call to the configured SIP TargetURI.
func (g *Gateway) HandleIncomingCall(call IncomingCall) {
	cfg := g.currentConfig()
	if !cfg.Enabled || !cfg.MatchesDevice(call.DeviceID) {
		return
	}
	sess := g.sessionForDevice(call.DeviceID)
	if (sess == nil || !sess.isRegistered()) && !cfg.HasYakPush() {
		g.logger.Warn("SIP gateway not registered; skipping incoming call bridge", "device_id", call.DeviceID, "caller", call.Caller)
		return
	}
	if sess != nil && !sess.isRegistered() {
		sess = nil
	}

	g.callMu.Lock()
	if g.activeCall != nil {
		g.callMu.Unlock()
		g.logger.Warn("SIP gateway already in an active call; skipping incoming call", "device_id", call.DeviceID)
		return
	}
	bc := &bridgeCall{
		gateway: g,
		session: sess,
		info: ActiveCallStatus{
			DeviceID:    call.DeviceID,
			DeviceLabel: firstNonEmpty(call.DeviceLabel, call.DeviceID),
			PeerNumber:  call.Caller,
			Direction:   "inbound",
			Transport:   call.Transport,
			State:       "ringing",
			StartedAt:   time.Now().UTC(),
		},
		incoming: call,
		callID:   call.CallID,
		doneCh:   make(chan struct{}),
	}
	g.activeCall = bc
	g.callMu.Unlock()

	go bc.runIncomingBridge()
}

// PreemptRingingCall allows an automated handler (e.g. AI call assistant) or web answer action
// to take over an inbound call that is still ringing on the SIP side without hanging up the underlying call.
func (g *Gateway) PreemptRingingCall(deviceID string) (preempted bool, alreadyActive bool) {
	if g == nil || strings.TrimSpace(deviceID) == "" {
		return false, false
	}
	g.callMu.Lock()
	bc := g.activeCall
	if bc == nil || bc.info.DeviceID != deviceID {
		g.callMu.Unlock()
		return false, false
	}
	if bc.info.Direction != "inbound" || bc.info.State != "ringing" {
		g.callMu.Unlock()
		return false, true
	}
	bc.handedOff.Store(true)
	bc.info.State = "handed_off"
	g.callMu.Unlock()

	bc.stop()
	return true, false
}

// MaybeBridgeOutboundCall bridges a web-initiated outbound call when AutoBridgeOutbound is enabled.
func (g *Gateway) MaybeBridgeOutboundCall(deviceID, deviceLabel, transport, callID, number string) {
	cfg := g.currentConfig()
	if !cfg.Enabled || !cfg.AutoBridgeOutbound {
		return
	}
	sess := g.sessionForDevice(deviceID)
	if sess == nil || !sess.isRegistered() {
		return
	}
	g.callMu.Lock()
	if g.activeCall != nil {
		g.callMu.Unlock()
		return
	}
	bc := &bridgeCall{
		gateway: g,
		session: sess,
		info: ActiveCallStatus{
			DeviceID:    deviceID,
			DeviceLabel: firstNonEmpty(deviceLabel, deviceID),
			PeerNumber:  number,
			Direction:   "outbound",
			Transport:   transport,
			State:       "dialing",
			StartedAt:   time.Now().UTC(),
		},
		callID: callID,
		doneCh: make(chan struct{}),
	}
	g.activeCall = bc
	g.callMu.Unlock()

	go bc.runExistingOutboundBridge()
}

// TestCall initiates a test SIP INVITE to TargetURI and plays a short 440 Hz tone when answered.
func (g *Gateway) TestCall(ctx context.Context) error {
	cfg := g.currentConfig()
	if !cfg.Enabled {
		return errors.New("SIP gateway is disabled")
	}
	sess := g.currentSession()
	if (sess == nil || !sess.isRegistered()) && cfg.IsServerMode() {
		g.sessionMu.RLock()
		for _, candidate := range g.serverSessions {
			if candidate != nil && candidate.isRegistered() {
				sess = candidate
				break
			}
		}
		g.sessionMu.RUnlock()
	}
	if (sess == nil || !sess.isRegistered()) && !cfg.HasYakPush() {
		return errors.New("SIP gateway is not registered")
	}
	if sess != nil && !sess.isRegistered() {
		sess = nil
	}
	g.callMu.Lock()
	if g.activeCall != nil {
		g.callMu.Unlock()
		return errors.New("another SIP call is currently active")
	}
	bc := &bridgeCall{
		gateway: g,
		session: sess,
		info: ActiveCallStatus{
			DeviceID:    "test",
			DeviceLabel: "VoCat",
			PeerNumber:  "Test Call",
			Direction:   "outbound",
			Transport:   "sip",
			State:       "ringing",
			StartedAt:   time.Now().UTC(),
		},
		isTest: true,
		doneCh: make(chan struct{}),
	}
	g.activeCall = bc
	g.callMu.Unlock()

	go bc.runTestCall()
	return nil
}

func (g *Gateway) clearActiveCall(bc *bridgeCall) {
	g.callMu.Lock()
	if g.activeCall == bc {
		g.activeCall = nil
	}
	g.callMu.Unlock()
}

func (g *Gateway) resolveDialDevice(ctx context.Context, hint string) (string, error) {
	if g.backend == nil {
		return "", errors.New("backend unavailable")
	}
	devices := g.backend.ListDevices(ctx)
	if len(devices) == 0 {
		return "", errors.New("no devices available")
	}
	hint = strings.TrimSpace(hint)
	if hint != "" {
		for _, d := range devices {
			if strings.EqualFold(d.ID, hint) || strings.EqualFold(d.Name, hint) {
				if !d.Online {
					return "", fmt.Errorf("device %s is offline", firstNonEmpty(d.Name, d.ID))
				}
				return d.ID, nil
			}
		}
		return "", fmt.Errorf("device %q not found", hint)
	}
	cfg := g.currentConfig()
	if cfg.DefaultDeviceID != "" {
		for _, d := range devices {
			if d.ID == cfg.DefaultDeviceID {
				if !d.Online {
					return "", fmt.Errorf("default device %s is offline", firstNonEmpty(d.Name, d.ID))
				}
				return d.ID, nil
			}
		}
	}
	for _, d := range devices {
		if d.Online {
			return d.ID, nil
		}
	}
	return "", errors.New("no online device available")
}

func (g *Gateway) resolveBoundOrIndexedDevice(ctx context.Context, boundDeviceID string, deviceIndex int) (string, error) {
	if deviceIndex > 0 {
		return g.resolveDialDeviceByIndex(ctx, deviceIndex)
	}
	if strings.TrimSpace(boundDeviceID) != "" {
		if g.backend == nil {
			return "", errors.New("backend unavailable")
		}
		for _, d := range g.backend.ListDevices(ctx) {
			if d.ID == boundDeviceID {
				if !d.Online {
					return "", fmt.Errorf("device %s is offline", firstNonEmpty(d.Name, d.ID))
				}
				return d.ID, nil
			}
		}
		return "", fmt.Errorf("device %s not found", boundDeviceID)
	}
	return g.resolveDialDeviceByIndex(ctx, 0)
}

func (g *Gateway) resolveDialDeviceByIndex(ctx context.Context, index int) (string, error) {
	if g.backend == nil {
		return "", errors.New("backend unavailable")
	}
	if index < 1 {
		return g.resolveDialDevice(ctx, "")
	}
	devices := g.backend.ListDevices(ctx)
	if len(devices) == 0 {
		return "", errors.New("no devices available")
	}
	if index > len(devices) {
		return "", fmt.Errorf("device index %d out of range (total %d)", index, len(devices))
	}
	d := devices[index-1]
	if !d.Online {
		return "", fmt.Errorf("device %s is offline", firstNonEmpty(d.Name, d.ID))
	}
	return d.ID, nil
}

// parseServerDialTarget extracts the dialed number or optional *<index>*<number> prefix from Request-URI.
func parseServerDialTarget(requestURI, selfUsername string) (deviceIndex int, number string, isSelf bool) {
	user := strings.TrimSpace(requestURI)
	user = strings.Trim(user, "<>")
	if semi := strings.IndexByte(user, ';'); semi >= 0 {
		user = user[:semi]
	}
	lower := strings.ToLower(user)
	switch {
	case strings.HasPrefix(lower, "sip:"):
		user = user[4:]
	case strings.HasPrefix(lower, "sips:"):
		user = user[5:]
	case strings.HasPrefix(lower, "tel:"):
		user = user[4:]
	}
	if at := strings.IndexByte(user, '@'); at >= 0 {
		user = user[:at]
	}
	user = strings.TrimSpace(user)
	if user == "" {
		return 0, "", false
	}
	if selfUsername != "" && strings.EqualFold(user, strings.TrimSpace(selfUsername)) {
		return 0, "", true
	}
	if strings.HasPrefix(user, "*") {
		if rest, ok := strings.CutPrefix(user, "*"); ok {
			if idxStr, numPart, hasSecondStar := strings.Cut(rest, "*"); hasSecondStar && idxStr != "" {
				if idx, err := strconv.Atoi(idxStr); err == nil && idx >= 1 && validDialNumber(numPart) {
					return idx, numPart, false
				}
			}
		}
	}
	if validDialNumber(user) {
		return 0, user, false
	}
	return 0, "", false
}

// parseServerSMSTarget extracts the SMS recipient phone number and optional *<index>*<phone> prefix
// from Request-URI (falling back to To header when Request-URI has no user part).
func parseServerSMSTarget(requestURI, toHeader, selfUsername string) (deviceIndex int, number string, isSelf bool) {
	extractUser := func(raw string) string {
		user := strings.TrimSpace(raw)
		user = strings.Trim(user, "<>")
		if semi := strings.IndexByte(user, ';'); semi >= 0 {
			user = user[:semi]
		}
		lower := strings.ToLower(user)
		switch {
		case strings.HasPrefix(lower, "sip:"):
			user = user[4:]
		case strings.HasPrefix(lower, "sips:"):
			user = user[5:]
		case strings.HasPrefix(lower, "tel:"):
			user = user[4:]
		}
		if at := strings.IndexByte(user, '@'); at >= 0 {
			user = user[:at]
		} else if strings.HasPrefix(lower, "sip:") || strings.HasPrefix(lower, "sips:") {
			// Request-URI like sip:vocat has no user part, only domain.
			return ""
		}
		user = strings.TrimSpace(user)
		if unescaped, err := url.PathUnescape(user); err == nil {
			user = strings.TrimSpace(unescaped)
		}
		return user
	}

	user := extractUser(requestURI)
	if user == "" && toHeader != "" {
		user = extractUser(extractHeaderURI(toHeader))
	}
	if user == "" {
		return 0, "", false
	}
	if selfUsername != "" && strings.EqualFold(user, strings.TrimSpace(selfUsername)) {
		return 0, "", true
	}

	cleanPhone := func(v string) string {
		return strings.NewReplacer(" ", "", "-", "", "(", "", ")", "").Replace(strings.TrimSpace(v))
	}

	if strings.HasPrefix(user, "*") {
		if rest, ok := strings.CutPrefix(user, "*"); ok {
			if idxStr, numPart, hasSecondStar := strings.Cut(rest, "*"); hasSecondStar && idxStr != "" {
				cleaned := cleanPhone(numPart)
				if idx, err := strconv.Atoi(idxStr); err == nil && idx >= 1 && validSMSNumber(cleaned) {
					return idx, cleaned, false
				}
			}
		}
	}
	cleaned := cleanPhone(user)
	if validSMSNumber(cleaned) {
		return 0, cleaned, false
	}
	return 0, "", false
}

func validSMSNumber(v string) bool {
	if len(v) < 2 || len(v) > 32 {
		return false
	}
	digits := 0
	for i, ch := range v {
		if ch >= '0' && ch <= '9' {
			digits++
			continue
		}
		if i == 0 && ch == '+' {
			continue
		}
		return false
	}
	return digits >= 2
}

func sanitizeSIPURIUser(raw string) string {
	var b strings.Builder
	for _, r := range strings.TrimSpace(raw) {
		if (r >= '0' && r <= '9') ||
			(r >= 'a' && r <= 'z') ||
			(r >= 'A' && r <= 'Z') ||
			strings.ContainsRune("+-_.!~*'()", r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// sipSession represents a single connected SIP transport session.
type sipSession struct {
	gateway       *Gateway
	cfg           Config
	conn          net.Conn
	packetConn    net.PacketConn
	writeFn       func([]byte) error
	isDatagram    bool
	isServerSide  bool
	username      string
	deviceID      string
	transport     string
	localIP       net.IP
	localPort     int
	localAddrStr  string
	remoteAddrStr string
	fromTag       string

	writeMu sync.Mutex
	cseqMu  sync.Mutex
	cseq    uint32

	regMu      sync.RWMutex
	registered bool
	peerTarget string

	txMu  sync.Mutex
	txMap map[txKey]chan *sipMessage

	dialogMu sync.Mutex
	dialogs  map[string]*bridgeCall // SIP Call-ID -> bridgeCall

	closedCh chan struct{}
	close    sync.Once
	readErr  error
}

func (g *Gateway) dialAndStartSession(ctx context.Context, cfg Config) (*sipSession, error) {
	targets := g.resolveSIPTargets(ctx, cfg)
	var lastErr error
	for _, target := range targets {
		sess, err := g.dialTarget(ctx, cfg, target)
		if err == nil {
			return sess, nil
		}
		lastErr = err
	}
	if lastErr == nil {
		lastErr = errors.New("failed to resolve SIP server address")
	}
	return nil, lastErr
}

type dialTarget struct {
	host string
	port int
}

func (g *Gateway) resolveSIPTargets(ctx context.Context, cfg Config) []dialTarget {
	if net.ParseIP(strings.Trim(cfg.Server, "[]")) == nil {
		defaultPort := 5060
		srvService := "sip"
		srvProto := cfg.Transport
		if cfg.Transport == "tls" {
			defaultPort = 5061
			srvService = "sips"
			srvProto = "tcp"
		}
		if cfg.Port == defaultPort {
			lookupCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
			_, addrs, err := net.DefaultResolver.LookupSRV(lookupCtx, srvService, srvProto, cfg.Server)
			cancel()
			if err == nil && len(addrs) > 0 {
				sort.Slice(addrs, func(i, j int) bool {
					if addrs[i].Priority != addrs[j].Priority {
						return addrs[i].Priority < addrs[j].Priority
					}
					return addrs[i].Weight > addrs[j].Weight
				})
				out := make([]dialTarget, 0, len(addrs)+1)
				for _, a := range addrs {
					h := strings.TrimSuffix(a.Target, ".")
					if h != "" && a.Port > 0 {
						out = append(out, dialTarget{host: h, port: int(a.Port)})
					}
				}
				out = append(out, dialTarget{host: cfg.Server, port: cfg.Port})
				return out
			}
		}
	}
	return []dialTarget{{host: cfg.Server, port: cfg.Port}}
}

func (g *Gateway) dialTarget(ctx context.Context, cfg Config, target dialTarget) (*sipSession, error) {
	networks := []string{"tcp"}
	switch cfg.Transport {
	case "udp":
		switch cfg.Network {
		case "ipv6":
			networks = []string{"udp6"}
		case "ipv4":
			networks = []string{"udp4"}
		default:
			networks = []string{"udp6", "udp4"}
		}
	default:
		switch cfg.Network {
		case "ipv6":
			networks = []string{"tcp6"}
		case "ipv4":
			networks = []string{"tcp4"}
		default:
			networks = []string{"tcp6", "tcp4"}
		}
	}

	addr := formatHostPort(target.host, target.port)
	dialer := &net.Dialer{Timeout: 10 * time.Second}
	var conn net.Conn
	var err error
	for _, network := range networks {
		conn, err = dialer.DialContext(ctx, network, addr)
		if err == nil {
			break
		}
	}
	if err != nil {
		return nil, fmt.Errorf("dial %s: %w", addr, err)
	}

	if cfg.Transport == "tls" {
		tlsCfg := &tls.Config{
			ServerName: cfg.Server,
			MinVersion: tls.VersionTLS12,
		}
		if g.tlsConfig != nil {
			tlsCfg = g.tlsConfig.Clone()
			if tlsCfg.ServerName == "" {
				tlsCfg.ServerName = cfg.Server
			}
		}
		tlsConn := tls.Client(conn, tlsCfg)
		hsCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		hsErr := tlsConn.HandshakeContext(hsCtx)
		cancel()
		if hsErr != nil {
			_ = conn.Close()
			return nil, fmt.Errorf("TLS handshake %s: %w", addr, hsErr)
		}
		conn = tlsConn
	}

	localAddr := conn.LocalAddr()
	var localIP net.IP
	var localPort int
	switch a := localAddr.(type) {
	case *net.TCPAddr:
		localIP = a.IP
		localPort = a.Port
	case *net.UDPAddr:
		localIP = a.IP
		localPort = a.Port
	}

	sess := &sipSession{
		gateway:       g,
		cfg:           cfg,
		conn:          conn,
		isDatagram:    cfg.Transport == "udp",
		localIP:       localIP,
		localPort:     localPort,
		localAddrStr:  formatHostPort(localIP.String(), localPort),
		remoteAddrStr: conn.RemoteAddr().String(),
		fromTag:       randomHex(8),
		cseq:          1,
		txMap:         make(map[txKey]chan *sipMessage),
		dialogs:       make(map[string]*bridgeCall),
		closedCh:      make(chan struct{}),
	}
	go sess.readLoop()
	return sess, nil
}

func (s *sipSession) nextCSeq() uint32 {
	s.cseqMu.Lock()
	defer s.cseqMu.Unlock()
	val := s.cseq
	s.cseq++
	return val
}

func (s *sipSession) isRegistered() bool {
	s.regMu.RLock()
	defer s.regMu.RUnlock()
	return s.registered
}

func (s *sipSession) setRegistered(v bool) {
	s.regMu.Lock()
	s.registered = v
	s.regMu.Unlock()
}

func (s *sipSession) peerTargetURI() string {
	s.regMu.RLock()
	target := s.peerTarget
	s.regMu.RUnlock()
	if target != "" {
		return target
	}
	return s.cfg.TargetURI
}

func (s *sipSession) setPeerTarget(uri string) {
	s.regMu.Lock()
	s.peerTarget = uri
	s.regMu.Unlock()
}

func isFakeIPBenchRange(ip net.IP) bool {
	if ip == nil {
		return false
	}
	ip4 := ip.To4()
	return ip4 != nil && ip4[0] == 198 && (ip4[1] == 18 || ip4[1] == 19)
}

func detectNonFakeIPv4() net.IP {
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return nil
	}
	for _, addr := range addrs {
		ipNet, ok := addr.(*net.IPNet)
		if !ok || ipNet.IP == nil {
			continue
		}
		ip4 := ipNet.IP.To4()
		if ip4 == nil || ip4.IsLoopback() || ip4.IsLinkLocalUnicast() || isFakeIPBenchRange(ip4) {
			continue
		}
		return ip4
	}
	return nil
}

func (s *sipSession) advertiseRTPAddress() net.IP {
	if s.cfg.RTPIP != "" {
		if ip := net.ParseIP(s.cfg.RTPIP); ip != nil {
			return ip
		}
	}
	if isFakeIPBenchRange(s.localIP) {
		if realIP := detectNonFakeIPv4(); realIP != nil {
			return realIP
		}
	}
	return s.localIP
}

func (s *sipSession) localBindIP() net.IP {
	if isFakeIPBenchRange(s.localIP) {
		return net.IPv4zero
	}
	return s.localIP
}

func (s *sipSession) transportUpper() string {
	if s.transport != "" {
		return strings.ToUpper(s.transport)
	}
	return strings.ToUpper(s.cfg.Transport)
}

func (s *sipSession) transportLower() string {
	if s.transport != "" {
		return strings.ToLower(s.transport)
	}
	return strings.ToLower(s.cfg.Transport)
}

func (s *sipSession) contactHeader() string {
	user := s.cfg.Username
	if s.isServerSide && s.username != "" {
		user = s.username
	}
	return fmt.Sprintf("Contact: <sip:%s@%s;transport=%s>", user, s.localAddrStr, s.transportLower())
}

func (s *sipSession) aorURI() string {
	user := s.cfg.Username
	if s.isServerSide && s.username != "" {
		user = s.username
	}
	return fmt.Sprintf("sip:%s@%s", user, formatURIHost(s.cfg.EffectiveDomain()))
}

func (s *sipSession) writeRaw(data []byte) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if s.writeFn != nil {
		return s.writeFn(data)
	}
	_ = s.conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
	_, err := s.conn.Write(data)
	_ = s.conn.SetWriteDeadline(time.Time{})
	return err
}

func (s *sipSession) Close() {
	s.close.Do(func() {
		close(s.closedCh)
		if s.conn != nil {
			_ = s.conn.Close()
		}
	})
}

func (s *sipSession) readLoop() {
	defer s.Close()
	if s.isDatagram {
		buf := make([]byte, 65535)
		for {
			n, err := s.conn.Read(buf)
			if err != nil {
				s.readErr = err
				return
			}
			msg, parseErr := parseSIPPacket(buf[:n])
			if parseErr != nil {
				continue
			}
			s.handleIncomingPacket(msg)
		}
	}

	br := bufio.NewReaderSize(s.conn, 16*1024)
	for {
		msg, err := readSIPMessage(br)
		if err != nil {
			s.readErr = err
			return
		}
		s.handleIncomingPacket(msg)
	}
}

func (s *sipSession) hasPendingTx(msg *sipMessage) bool {
	if msg == nil || !msg.IsResponse {
		return false
	}
	cseq, method := parseCSeq(msg.value("CSeq"))
	key := txKey{callID: msg.value("Call-ID"), cseq: cseq, method: method}
	s.txMu.Lock()
	_, ok := s.txMap[key]
	s.txMu.Unlock()
	return ok
}

func (s *sipSession) handleIncomingPacket(msg *sipMessage) {
	if msg.IsResponse {
		cseq, method := parseCSeq(msg.value("CSeq"))
		key := txKey{callID: msg.value("Call-ID"), cseq: cseq, method: method}
		s.txMu.Lock()
		ch := s.txMap[key]
		s.txMu.Unlock()
		if ch != nil {
			select {
			case ch <- msg:
			default:
			}
		}
		return
	}
	go s.dispatchRequest(msg)
}

func (s *sipSession) sendKeepalive(ctx context.Context) error {
	if !s.isDatagram {
		return s.writeRaw([]byte("\r\n\r\n"))
	}
	target := "sip:" + formatURIHost(s.cfg.EffectiveDomain())
	cseq := s.nextCSeq()
	callID := randomHex(12) + "@" + formatURIHost(s.localIP.String())
	branch := "z9hG4bK" + randomHex(8)
	req := buildSIPRequest("OPTIONS", target, []string{
		fmt.Sprintf("Via: SIP/2.0/%s %s;branch=%s;rport", s.transportUpper(), s.localAddrStr, branch),
		"Max-Forwards: 70",
		fmt.Sprintf("From: <%s>;tag=%s", s.aorURI(), s.fromTag),
		fmt.Sprintf("To: <%s>", target),
		"Call-ID: " + callID,
		fmt.Sprintf("CSeq: %d OPTIONS", cseq),
		"User-Agent: VoCat-SIP/1",
	}, nil)
	_, err := s.roundTrip(ctx, callID, cseq, "OPTIONS", req)
	return err
}

func (s *sipSession) register(ctx context.Context, expires int) (int, error) {
	domainURI := "sip:" + formatURIHost(s.cfg.EffectiveDomain())
	aor := s.aorURI()
	callID := randomHex(12) + "@" + formatURIHost(s.localIP.String())

	buildReg := func(cseq uint32, authHeader string) []byte {
		branch := "z9hG4bK" + randomHex(8)
		headers := []string{
			fmt.Sprintf("Via: SIP/2.0/%s %s;branch=%s;rport", s.transportUpper(), s.localAddrStr, branch),
			"Max-Forwards: 70",
			fmt.Sprintf("From: <%s>;tag=%s", aor, s.fromTag),
			fmt.Sprintf("To: <%s>", aor),
			"Call-ID: " + callID,
			fmt.Sprintf("CSeq: %d REGISTER", cseq),
			s.contactHeader(),
			fmt.Sprintf("Expires: %d", expires),
			"Allow: INVITE, ACK, CANCEL, BYE, OPTIONS, MESSAGE, INFO",
			"User-Agent: VoCat-SIP/1",
		}
		if authHeader != "" {
			headers = append(headers, authHeader)
		}
		return buildSIPRequest("REGISTER", domainURI, headers, nil)
	}

	cseq := s.nextCSeq()
	resp, err := s.roundTrip(ctx, callID, cseq, "REGISTER", buildReg(cseq, ""))
	if err != nil {
		return 0, err
	}
	if resp.StatusCode == 401 || resp.StatusCode == 407 {
		ch, ok := selectDigestChallenge(resp)
		if !ok {
			return 0, fmt.Errorf("SIP REGISTER rejected with %d (%s)", resp.StatusCode, resp.Reason)
		}
		cseq = s.nextCSeq()
		authHdr := buildDigestAuthorizationHeader(ch, s.cfg.EffectiveAuthUsername(), s.cfg.Password, "REGISTER", domainURI, randomHex(8), 1)
		resp, err = s.roundTrip(ctx, callID, cseq, "REGISTER", buildReg(cseq, authHdr))
		if err != nil {
			return 0, err
		}
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return 0, fmt.Errorf("SIP REGISTER failed: %d %s", resp.StatusCode, resp.Reason)
	}
	s.setRegistered(expires > 0)
	if expStr := strings.TrimSpace(resp.value("Expires")); expStr != "" {
		if parsed, parseErr := strconv.Atoi(expStr); parseErr == nil && parsed > 0 {
			return parsed, nil
		}
	}
	return expires, nil
}

func (s *sipSession) roundTrip(ctx context.Context, callID string, cseq uint32, method string, raw []byte) (*sipMessage, error) {
	ch := make(chan *sipMessage, 8)
	key := txKey{callID: callID, cseq: cseq, method: method}
	s.txMu.Lock()
	s.txMap[key] = ch
	s.txMu.Unlock()
	defer func() {
		s.txMu.Lock()
		delete(s.txMap, key)
		s.txMu.Unlock()
	}()

	if err := s.writeRaw(raw); err != nil {
		return nil, err
	}
	timer := time.NewTimer(15 * time.Second)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-s.closedCh:
			return nil, errors.New("SIP connection closed")
		case <-timer.C:
			return nil, fmt.Errorf("SIP %s timed out", method)
		case resp := <-ch:
			if resp.StatusCode < 200 {
				continue
			}
			return resp, nil
		}
	}
}

func (s *sipSession) sendSIPMessage(targetURI, text string) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	callID := randomHex(12) + "@" + formatURIHost(s.localIP.String())
	from := fmt.Sprintf("<%s>;tag=%s", s.aorURI(), s.fromTag)
	to := fmt.Sprintf("<%s>", targetURI)

	buildMsg := func(cseq uint32, authHeader string) []byte {
		branch := "z9hG4bK" + randomHex(8)
		headers := []string{
			fmt.Sprintf("Via: SIP/2.0/%s %s;branch=%s;rport", s.transportUpper(), s.localAddrStr, branch),
			"Max-Forwards: 70",
			"From: " + from,
			"To: " + to,
			"Call-ID: " + callID,
			fmt.Sprintf("CSeq: %d MESSAGE", cseq),
			"Content-Type: text/plain; charset=utf-8",
			"User-Agent: VoCat-SIP/1",
		}
		if authHeader != "" {
			headers = append(headers, authHeader)
		}
		return buildSIPRequest("MESSAGE", targetURI, headers, []byte(text))
	}

	cseq := s.nextCSeq()
	resp, err := s.roundTrip(ctx, callID, cseq, "MESSAGE", buildMsg(cseq, ""))
	if err != nil {
		return
	}
	if resp.StatusCode == 401 || resp.StatusCode == 407 {
		if ch, ok := selectDigestChallenge(resp); ok {
			cseq = s.nextCSeq()
			authHdr := buildDigestAuthorizationHeader(ch, s.cfg.EffectiveAuthUsername(), s.cfg.Password, "MESSAGE", targetURI, randomHex(8), 1)
			_, _ = s.roundTrip(ctx, callID, cseq, "MESSAGE", buildMsg(cseq, authHdr))
		}
	}
}

func (s *sipSession) sendServerIncomingSMS(ctx context.Context, senderUser, displayName, text string) (int, error) {
	targetURI := s.peerTargetURI()
	if targetURI == "" {
		return 0, errors.New("missing registered client target URI")
	}

	callID := randomHex(12) + "@" + formatURIHost(s.localIP.String())
	fromURI := fmt.Sprintf("sip:%s@%s", senderUser, formatURIHost(s.cfg.EffectiveDomain()))
	fromDisp := sanitizeDisplayName(displayName)
	fromTag := randomHex(8)
	fromHdr := fmt.Sprintf("<%s>;tag=%s", fromURI, fromTag)
	if fromDisp != "" {
		fromHdr = fmt.Sprintf(`"%s" <%s>;tag=%s`, fromDisp, fromURI, fromTag)
	}
	toHdr := fmt.Sprintf("<%s>", s.aorURI())

	cseq := s.nextCSeq()
	branch := "z9hG4bK" + randomHex(8)
	headers := []string{
		fmt.Sprintf("Via: SIP/2.0/%s %s;branch=%s;rport", s.transportUpper(), s.localAddrStr, branch),
		"Max-Forwards: 70",
		"From: " + fromHdr,
		"To: " + toHdr,
		"Call-ID: " + callID,
		fmt.Sprintf("CSeq: %d MESSAGE", cseq),
		"Content-Type: text/plain; charset=utf-8",
		"User-Agent: VoCat-SIP/1",
	}
	raw := buildSIPRequest("MESSAGE", targetURI, headers, []byte(text))
	resp, err := s.roundTrip(ctx, callID, cseq, "MESSAGE", raw)
	if err != nil {
		return 0, err
	}
	return resp.StatusCode, nil
}

func (s *sipSession) dispatchRequest(req *sipMessage) {
	switch req.Method {
	case "OPTIONS":
		_ = s.writeRaw(buildSIPResponse(req, 200, "OK", s.fromTag, []string{
			"Allow: INVITE, ACK, CANCEL, BYE, OPTIONS, MESSAGE, INFO",
		}, nil))
	case "MESSAGE":
		s.handleIncomingMessage(req)
	case "INVITE":
		s.handleIncomingInvite(req)
	case "ACK":
		// Acknowledged.
	case "BYE", "CANCEL":
		callID := strings.TrimSpace(req.value("Call-ID"))
		s.dialogMu.Lock()
		bc := s.dialogs[callID]
		s.dialogMu.Unlock()
		if bc == nil {
			_ = s.writeRaw(buildSIPResponse(req, 481, "Call/Transaction Does Not Exist", s.fromTag, nil, nil))
			return
		}
		_ = s.writeRaw(buildSIPResponse(req, 200, "OK", s.fromTag, nil, nil))
		if req.Method == "CANCEL" {
			bc.onRemoteCancel()
		} else {
			bc.onRemoteBye()
		}
	case "INFO":
		callID := strings.TrimSpace(req.value("Call-ID"))
		s.dialogMu.Lock()
		bc := s.dialogs[callID]
		s.dialogMu.Unlock()
		if bc == nil {
			_ = s.writeRaw(buildSIPResponse(req, 481, "Call/Transaction Does Not Exist", s.fromTag, nil, nil))
			return
		}
		_ = s.writeRaw(buildSIPResponse(req, 200, "OK", s.fromTag, nil, nil))
		if digit := parseSIPInfoDTMF(req); digit != 0 {
			bc.onSIPDTMF(digit)
		}
	default:
		_ = s.writeRaw(buildSIPResponse(req, 405, "Method Not Allowed", s.fromTag, nil, nil))
	}
}

func parseSIPInfoDTMF(req *sipMessage) byte {
	if !strings.Contains(strings.ToLower(req.value("Content-Type")), "dtmf-relay") {
		return 0
	}
	for _, line := range strings.Split(strings.ReplaceAll(string(req.Body), "\r\n", "\n"), "\n") {
		if strings.HasPrefix(strings.ToLower(strings.TrimSpace(line)), "signal=") {
			val := strings.TrimSpace(strings.SplitN(line, "=", 2)[1])
			if len(val) > 0 {
				return strings.ToUpper(val[:1])[0]
			}
		}
	}
	return 0
}

func (s *sipSession) handleIncomingMessage(req *sipMessage) {
	from := req.value("From")
	if !s.isServerSide && !s.cfg.IsCallerAllowed(from) {
		s.gateway.logger.Warn("SIP MESSAGE rejected (caller not in allowlist)", "from", from, "target_uri", s.cfg.TargetURI)
		_ = s.writeRaw(buildSIPResponse(req, 403, "Forbidden", s.fromTag, nil, nil))
		return
	}
	s.gateway.logger.Info("SIP MESSAGE received", "from", from, "content_type", req.value("Content-Type"), "body_len", len(req.Body))
	_ = s.writeRaw(buildSIPResponse(req, 200, "OK", s.fromTag, nil, nil))

	replyTarget := canonicalAOR(from)
	if s.isServerSide || replyTarget == "" {
		replyTarget = s.peerTargetURI()
	}

	body, ok := extractSIPMessageText(req.value("Content-Type"), req.Body)
	if !ok || body == "" {
		return
	}
	lower := strings.ToLower(body)
	if lower == "list" || lower == "devices" || body == "设备" {
		devices := s.gateway.backend.ListDevices(context.Background())
		var lines []string
		for _, d := range devices {
			state := "离线"
			if d.Online {
				state = "在线/" + d.Transport
			}
			lines = append(lines, fmt.Sprintf("%s (%s) - %s", firstNonEmpty(d.Name, d.ID), d.ID, state))
		}
		if len(lines) == 0 {
			lines = append(lines, "暂无可用设备")
		}
		go s.sendSIPMessage(replyTarget, strings.Join(lines, "\n"))
		return
	}

	deviceHint, number, ok := parseDialCommand(body)
	if !ok {
		go s.sendSIPMessage(replyTarget, "格式：直接发送手机号，或“设备名 手机号”（发送“设备”查看列表）")
		return
	}

	deviceID, err := s.gateway.resolveDialDevice(context.Background(), deviceHint)
	if err != nil {
		go s.sendSIPMessage(replyTarget, "无法拨号："+err.Error())
		return
	}

	s.gateway.callMu.Lock()
	if s.gateway.activeCall != nil {
		s.gateway.callMu.Unlock()
		go s.sendSIPMessage(replyTarget, "当前已有活跃通话，请挂断后再试")
		return
	}
	bc := &bridgeCall{
		gateway: gOrSession(s),
		session: s,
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

	go bc.runMessageDialAndBridge(deviceID, number, replyTarget)
}

func gOrSession(s *sipSession) *Gateway {
	return s.gateway
}

func extractSIPMessageText(contentType string, rawBody []byte) (string, bool) {
	mimeType := normalizeMIME(contentType)
	body := string(rawBody)

	if mimeType == "message/cpim" {
		normalized := strings.ReplaceAll(body, "\r\n", "\n")
		_, inner, ok := strings.Cut(normalized, "\n\n")
		if !ok {
			return "", false
		}
		innerHeaders, innerBody, ok := strings.Cut(inner, "\n\n")
		if !ok {
			return "", false
		}
		mimeType = ""
		for _, line := range strings.Split(innerHeaders, "\n") {
			if len(line) >= len("content-type:") && strings.EqualFold(line[:len("content-type:")], "content-type:") {
				mimeType = normalizeMIME(line[len("content-type:"):])
				break
			}
		}
		body = innerBody
	}

	if mimeType != "" && mimeType != "text/plain" {
		return "", false
	}
	return strings.TrimSpace(body), true
}

func normalizeMIME(contentType string) string {
	mainType, _, _ := strings.Cut(contentType, ";")
	return strings.ToLower(strings.TrimSpace(mainType))
}

func parseDialCommand(text string) (deviceHint, number string, ok bool) {
	fields := strings.Fields(strings.TrimSpace(text))
	if len(fields) == 1 {
		if validDialNumber(fields[0]) {
			return "", fields[0], true
		}
		return "", "", false
	}
	if len(fields) >= 2 {
		last := fields[len(fields)-1]
		if validDialNumber(last) {
			return strings.Join(fields[:len(fields)-1], " "), last, true
		}
	}
	return "", "", false
}

func validDialNumber(v string) bool {
	if len(v) < 2 || len(v) > 32 {
		return false
	}
	for i, ch := range v {
		if (ch >= '0' && ch <= '9') || (i == 0 && ch == '+') || ch == '*' || ch == '#' {
			continue
		}
		return false
	}
	return true
}

func (s *sipSession) handleIncomingInvite(req *sipMessage) {
	from := req.value("From")
	s.gateway.logger.Info("SIP incoming INVITE received", "from", from, "call_id", req.value("Call-ID"))
	if !s.isServerSide && !s.cfg.IsCallerAllowed(from) {
		s.gateway.logger.Warn("SIP INVITE rejected (403 caller not in allowlist)", "from", from, "target_uri", s.cfg.TargetURI)
		_ = s.writeRaw(buildSIPResponse(req, 403, "Forbidden", s.fromTag, nil, nil))
		return
	}

	s.gateway.callMu.Lock()
	if s.gateway.activeCall != nil {
		s.gateway.callMu.Unlock()
		s.gateway.logger.Warn("SIP INVITE rejected (486 busy)", "from", from)
		_ = s.writeRaw(buildSIPResponse(req, 486, "Busy Here", s.fromTag, nil, nil))
		return
	}

	_ = s.writeRaw(buildSIPResponse(req, 100, "Trying", "", nil, nil))

	sipCallID := strings.TrimSpace(req.value("Call-ID"))
	rtp, err := newRTPSession(s.localBindIP(), s.cfg.RTPPortMin, s.cfg.RTPPortMax)
	if err != nil {
		s.gateway.callMu.Unlock()
		s.gateway.logger.Warn("SIP INVITE failed to open RTP socket (500)", "error", err)
		_ = s.writeRaw(buildSIPResponse(req, 500, "Server Internal Error", s.fromTag, nil, nil))
		return
	}
	if len(req.Body) > 0 {
		if err := rtp.configureRemote(req.Body); err != nil {
			s.gateway.callMu.Unlock()
			_ = rtp.Close()
			s.gateway.logger.Warn("SIP INVITE SDP rejected (488); check Linphone media encryption is None/Optional", "error", err)
			_ = s.writeRaw(buildSIPResponse(req, 488, "Not Acceptable Here", s.fromTag, nil, nil))
			return
		}
	}

	localTag := randomHex(8)
	remoteTarget := extractHeaderURI(req.value("Contact"))
	if remoteTarget == "" {
		remoteTarget = canonicalAOR(from)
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
			Direction: "outbound",
			State:     "dtmf_wait",
			StartedAt: time.Now().UTC(),
		},
		doneCh: make(chan struct{}),
	}
	s.gateway.activeCall = bc
	s.gateway.callMu.Unlock()

	s.dialogMu.Lock()
	s.dialogs[sipCallID] = bc
	s.dialogMu.Unlock()

	advertiseIP := s.advertiseRTPAddress()
	answer := rtp.answerSDP(advertiseIP)
	resp := buildSIPResponse(req, 200, "OK", localTag, []string{
		s.contactHeader(),
		"Content-Type: application/sdp",
	}, answer)
	if err := s.writeRaw(resp); err != nil {
		bc.cleanup()
		return
	}
	offerFamily, offerProto, offerMedias, answerFamily, answerProto, codec, srtp := rtp.answerSummary(advertiseIP)
	s.gateway.logger.Info("SIP incoming INVITE answered (200 OK)",
		"call_id", sipCallID,
		"offer_ip_family", offerFamily,
		"offer_proto", offerProto,
		"offer_medias", offerMedias,
		"answer_ip_family", answerFamily,
		"answer_proto", answerProto,
		"codec", codec,
		"srtp", srtp,
	)
	rtp.SendPunch()
	go bc.runInboundDTMFDial()
}

func ensureTag(header, tag string) string {
	if strings.Contains(strings.ToLower(header), ";tag=") {
		return header
	}
	return header + ";tag=" + tag
}

type bridgeCall struct {
	gateway *Gateway
	session *sipSession
	rtp     *rtpSession

	info     ActiveCallStatus
	incoming IncomingCall
	callID   string // cellular/VoWiFi call ID
	isTest   bool

	sipCallID    string
	localFrom    string
	remoteTo     string
	remoteTarget string
	routes       []string
	incomingReq  *sipMessage

	dtmfBufCh  chan byte
	media      CallMedia
	gotAnyResp atomic.Bool
	handedOff  atomic.Bool

	stopOnce sync.Once
	doneCh   chan struct{}
}

func (bc *bridgeCall) stop() {
	bc.stopOnce.Do(func() {
		close(bc.doneCh)
	})
}

func (bc *bridgeCall) onRemoteCancel() {
	bc.stop()
}

func (bc *bridgeCall) onRemoteBye() {
	bc.stop()
}

func (bc *bridgeCall) onSIPDTMF(digit byte) {
	if bc.dtmfBufCh != nil {
		select {
		case bc.dtmfBufCh <- digit:
			return
		default:
		}
	}
	if bc.gateway.backend != nil && bc.info.DeviceID != "" && bc.info.DeviceID != "test" {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		_ = bc.gateway.backend.SendDTMF(ctx, bc.info.DeviceID, bc.info.Transport, bc.callID, digit)
		cancel()
	}
}

func (bc *bridgeCall) sendSIPInvite(ctx context.Context, displayName string) (answered bool, err error) {
	answered, statusCode, err := bc.sendSIPInviteAttempt(ctx, displayName, true)
	if !answered && statusCode == 488 && ctx.Err() == nil {
		// Callee rejected SRTP (488); retry once with plain RTP/AVP.
		bc.gateway.logger.Info("SIP INVITE got 488 for SRTP offer; retrying with plain RTP/AVP")
		if bc.rtp != nil {
			_ = bc.rtp.Close()
			bc.rtp = nil
		}
		if bc.session != nil && bc.sipCallID != "" {
			bc.session.dialogMu.Lock()
			delete(bc.session.dialogs, bc.sipCallID)
			bc.session.dialogMu.Unlock()
		}
		answered, _, err = bc.sendSIPInviteAttempt(ctx, displayName, false)
	}
	return answered, err
}

func (bc *bridgeCall) sendSIPInviteAttempt(ctx context.Context, displayName string, offerSRTP bool) (answered bool, statusCode int, err error) {
	s := bc.session
	rtp, err := newRTPSession(s.localBindIP(), s.cfg.RTPPortMin, s.cfg.RTPPortMax)
	if err != nil {
		return false, 0, err
	}
	if offerSRTP {
		_ = rtp.enableOfferSRTP()
	}
	bc.rtp = rtp

	sipCallID := randomHex(14) + "@" + formatURIHost(s.localIP.String())
	localTag := randomHex(8)
	fromDisplay := sanitizeDisplayName(displayName)
	fromURI := s.aorURI()
	if s.isServerSide {
		if callerUser := sanitizeSIPURIUser(firstNonEmpty(bc.incoming.Caller, bc.info.PeerNumber)); callerUser != "" {
			fromURI = fmt.Sprintf("sip:%s@%s", callerUser, formatURIHost(s.cfg.EffectiveDomain()))
		}
	}
	fromHdr := fmt.Sprintf(`"%s" <%s>;tag=%s`, fromDisplay, fromURI, localTag)
	if fromDisplay == "" {
		fromHdr = fmt.Sprintf("<%s>;tag=%s", fromURI, localTag)
	}
	targetURI := s.peerTargetURI()
	toHdr := fmt.Sprintf("<%s>", targetURI)
	if s.isServerSide {
		toHdr = fmt.Sprintf("<%s>", s.aorURI())
	}
	offer := rtp.offerSDP(s.advertiseRTPAddress())

	bc.sipCallID = sipCallID
	bc.localFrom = fromHdr
	bc.remoteTo = toHdr
	bc.remoteTarget = targetURI

	s.dialogMu.Lock()
	s.dialogs[sipCallID] = bc
	s.dialogMu.Unlock()

	buildInv := func(cseq uint32, branch, authHeader string) []byte {
		headers := []string{
			fmt.Sprintf("Via: SIP/2.0/%s %s;branch=%s;rport", s.transportUpper(), s.localAddrStr, branch),
			"Max-Forwards: 70",
			"From: " + fromHdr,
			"To: " + toHdr,
			"Call-ID: " + sipCallID,
			fmt.Sprintf("CSeq: %d INVITE", cseq),
			s.contactHeader(),
			"Allow: INVITE, ACK, CANCEL, BYE, OPTIONS, MESSAGE, INFO",
			"Content-Type: application/sdp",
			"User-Agent: VoCat-SIP/1",
		}
		if authHeader != "" {
			headers = append(headers, authHeader)
		}
		return buildSIPRequest("INVITE", targetURI, headers, offer)
	}

	cseq := s.nextCSeq()
	branch := "z9hG4bK" + randomHex(8)
	resp, err := bc.waitInviteFinal(ctx, cseq, branch, buildInv(cseq, branch, ""))
	if err != nil {
		return false, 0, err
	}
	if resp.StatusCode == 401 || resp.StatusCode == 407 {
		ch, ok := selectDigestChallenge(resp)
		if !ok {
			return false, resp.StatusCode, fmt.Errorf("SIP INVITE rejected: %d %s", resp.StatusCode, resp.Reason)
		}
		cseq = s.nextCSeq()
		branch = "z9hG4bK" + randomHex(8)
		authHdr := buildDigestAuthorizationHeader(ch, s.cfg.EffectiveAuthUsername(), s.cfg.Password, "INVITE", targetURI, randomHex(8), 1)
		resp, err = bc.waitInviteFinal(ctx, cseq, branch, buildInv(cseq, branch, authHdr))
		if err != nil {
			return false, 0, err
		}
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return false, resp.StatusCode, fmt.Errorf("callee rejected/unavailable: %d %s", resp.StatusCode, resp.Reason)
	}

	if to := resp.value("To"); to != "" {
		bc.remoteTo = to
	}
	if contact := extractHeaderURI(resp.value("Contact")); contact != "" {
		bc.remoteTarget = contact
	}
	if rr := resp.values("Record-Route"); len(rr) > 0 {
		bc.routes = reverseStringSlice(rr)
	}

	if len(resp.Body) > 0 {
		if err := rtp.configureRemote(resp.Body); err != nil {
			bc.sendDialogACK(cseq)
			bc.sendDialogBYE()
			return false, resp.StatusCode, err
		}
	}
	bc.sendDialogACK(cseq)
	rtp.SendPunch()
	localRTP, remoteRTP, proto, codec, srtp := rtp.endpointSummary(s.advertiseRTPAddress())
	s.gateway.logger.Info("SIP outbound INVITE answered (200 OK)",
		"call_id", bc.sipCallID,
		"local_rtp", localRTP,
		"remote_rtp", remoteRTP,
		"proto", proto,
		"codec", codec,
		"srtp", srtp,
	)
	return true, resp.StatusCode, nil
}

func (bc *bridgeCall) waitInviteFinal(ctx context.Context, cseq uint32, branch string, raw []byte) (*sipMessage, error) {
	s := bc.session
	ch := make(chan *sipMessage, 16)
	key := txKey{callID: bc.sipCallID, cseq: cseq, method: "INVITE"}
	s.txMu.Lock()
	s.txMap[key] = ch
	s.txMu.Unlock()
	defer func() {
		s.txMu.Lock()
		delete(s.txMap, key)
		s.txMu.Unlock()
	}()

	if err := s.writeRaw(raw); err != nil {
		return nil, err
	}

	ringTimer := time.NewTimer(60 * time.Second)
	defer ringTimer.Stop()

	for {
		select {
		case <-ctx.Done():
			bc.sendCancel(cseq, branch)
			return nil, ctx.Err()
		case <-bc.doneCh:
			bc.sendCancel(cseq, branch)
			return nil, errors.New("call canceled")
		case <-s.closedCh:
			return nil, errors.New("SIP connection closed")
		case <-ringTimer.C:
			bc.sendCancel(cseq, branch)
			return nil, errors.New("SIP INVITE ring timeout")
		case resp := <-ch:
			bc.gotAnyResp.Store(true)
			if resp.StatusCode < 200 {
				continue
			}
			if resp.StatusCode >= 300 {
				bc.sendRejectedACK(cseq, branch, resp)
			}
			return resp, nil
		}
	}
}

func (bc *bridgeCall) sendCancel(cseq uint32, branch string) {
	s := bc.session
	req := buildSIPRequest("CANCEL", s.peerTargetURI(), []string{
		fmt.Sprintf("Via: SIP/2.0/%s %s;branch=%s;rport", s.transportUpper(), s.localAddrStr, branch),
		"Max-Forwards: 70",
		"From: " + bc.localFrom,
		"To: " + bc.remoteTo,
		"Call-ID: " + bc.sipCallID,
		fmt.Sprintf("CSeq: %d CANCEL", cseq),
		"User-Agent: VoCat-SIP/1",
	}, nil)
	_ = s.writeRaw(req)
}

func (bc *bridgeCall) sendRejectedACK(cseq uint32, branch string, resp *sipMessage) {
	s := bc.session
	to := resp.value("To")
	if to == "" {
		to = bc.remoteTo
	}
	req := buildSIPRequest("ACK", s.peerTargetURI(), []string{
		fmt.Sprintf("Via: SIP/2.0/%s %s;branch=%s;rport", s.transportUpper(), s.localAddrStr, branch),
		"Max-Forwards: 70",
		"From: " + bc.localFrom,
		"To: " + to,
		"Call-ID: " + bc.sipCallID,
		fmt.Sprintf("CSeq: %d ACK", cseq),
		"User-Agent: VoCat-SIP/1",
	}, nil)
	_ = s.writeRaw(req)
}

func (bc *bridgeCall) sendDialogACK(cseq uint32) {
	s := bc.session
	target := firstNonEmpty(bc.remoteTarget, s.peerTargetURI())
	headers := []string{
		fmt.Sprintf("Via: SIP/2.0/%s %s;branch=z9hG4bK%s;rport", s.transportUpper(), s.localAddrStr, randomHex(8)),
		"Max-Forwards: 70",
	}
	for _, r := range bc.routes {
		headers = append(headers, "Route: "+r)
	}
	headers = append(headers,
		"From: "+bc.localFrom,
		"To: "+bc.remoteTo,
		"Call-ID: "+bc.sipCallID,
		fmt.Sprintf("CSeq: %d ACK", cseq),
		"User-Agent: VoCat-SIP/1",
	)
	_ = s.writeRaw(buildSIPRequest("ACK", target, headers, nil))
}

func (bc *bridgeCall) sendDialogBYE() {
	s := bc.session
	if s == nil || bc.sipCallID == "" {
		return
	}
	target := firstNonEmpty(bc.remoteTarget, s.peerTargetURI())
	cseq := s.nextCSeq()
	headers := []string{
		fmt.Sprintf("Via: SIP/2.0/%s %s;branch=z9hG4bK%s;rport", s.transportUpper(), s.localAddrStr, randomHex(8)),
		"Max-Forwards: 70",
	}
	for _, r := range bc.routes {
		headers = append(headers, "Route: "+r)
	}
	headers = append(headers,
		"From: "+bc.localFrom,
		"To: "+bc.remoteTo,
		"Call-ID: "+bc.sipCallID,
		fmt.Sprintf("CSeq: %d BYE", cseq),
		"User-Agent: VoCat-SIP/1",
	)
	_ = s.writeRaw(buildSIPRequest("BYE", target, headers, nil))
}

func (bc *bridgeCall) runIncomingBridge() {
	defer bc.cleanup()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Monitor modem/VoWiFi call while phone is ringing; cancel SIP INVITE if caller hangs up early.
	ringWatchDone := make(chan struct{})
	go func() {
		defer close(ringWatchDone)
		ticker := time.NewTicker(1500 * time.Millisecond)
		defer ticker.Stop()
		misses := 0
		for {
			select {
			case <-ctx.Done():
				return
			case <-bc.doneCh:
				return
			case <-ticker.C:
				alive, _ := bc.gateway.backend.IsCallAlive(ctx, bc.incoming.DeviceID, bc.incoming.Transport, bc.callID)
				if !alive {
					misses++
					if misses >= 2 {
						bc.stop()
						return
					}
				} else {
					misses = 0
				}
			}
		}
	}()

	callerShown := firstNonEmpty(strings.TrimSpace(bc.incoming.CallerDisplay), bc.incoming.Caller)
	display := fmt.Sprintf("[%s] %s", bc.info.DeviceLabel, callerShown)
	answered, err := bc.sendSIPInviteWithWakeFallback(ctx, display, bc.incoming.Caller, display, bc.callID)
	cancel()
	<-ringWatchDone

	if err != nil || !answered {
		if bc.handedOff.Load() {
			bc.gateway.logger.Info("SIP incoming call invite handed off to local handler", "device_id", bc.incoming.DeviceID)
			return
		}
		if err != nil {
			bc.gateway.logger.Info("SIP incoming call invite ended without answer", "device_id", bc.incoming.DeviceID, "error", err)
		}
		hangupCtx, hangupCancel := context.WithTimeout(context.Background(), 5*time.Second)
		_ = bc.gateway.backend.HangupCall(hangupCtx, bc.incoming.DeviceID, bc.incoming.Transport, bc.callID)
		hangupCancel()
		return
	}

	bc.gateway.callMu.Lock()
	if bc.handedOff.Load() {
		bc.gateway.callMu.Unlock()
		bc.sendDialogBYE()
		return
	}
	bc.info.State = "answering"
	bc.gateway.callMu.Unlock()

	ansCtx, ansCancel := context.WithTimeout(context.Background(), 15*time.Second)
	resolvedID, media, err := bc.gateway.backend.AnswerIncoming(ansCtx, bc.incoming)
	ansCancel()
	if err != nil {
		bc.gateway.logger.Warn("answer modem/VoWiFi call failed after SIP answer", "device_id", bc.incoming.DeviceID, "error", err)
		bc.sendDialogBYE()
		return
	}
	if resolvedID != "" {
		bc.callID = resolvedID
	}
	bc.media = media
	bc.gateway.callMu.Lock()
	bc.info.State = "active"
	bc.gateway.callMu.Unlock()
	bc.bridgeMediaLoop("inbound")
}

func (bc *bridgeCall) runExistingOutboundBridge() {
	defer bc.cleanup()
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()

	display := fmt.Sprintf("[%s] -> %s", bc.info.DeviceLabel, bc.info.PeerNumber)
	answered, err := bc.sendSIPInvite(ctx, display)
	if err != nil || !answered {
		return
	}
	mediaCtx, mediaCancel := context.WithTimeout(context.Background(), 15*time.Second)
	media, err := bc.gateway.backend.OpenCallMedia(mediaCtx, bc.info.DeviceID, bc.info.Transport, bc.callID)
	mediaCancel()
	if err != nil {
		bc.sendDialogBYE()
		return
	}
	bc.media = media
	bc.info.State = "active"
	bc.bridgeMediaLoop("outbound")
}

func (bc *bridgeCall) runMessageDialAndBridge(deviceID, number, replyTarget string) {
	defer bc.cleanup()

	dialCtx, dialCancel := context.WithTimeout(context.Background(), 15*time.Second)
	label, transport, callID, media, err := bc.gateway.backend.DialOutbound(dialCtx, deviceID, number)
	dialCancel()
	if err != nil {
		bc.session.sendSIPMessage(replyTarget, "拨号失败："+err.Error())
		return
	}
	bc.info.DeviceLabel = firstNonEmpty(label, deviceID)
	bc.info.Transport = transport
	bc.callID = callID
	bc.media = media

	invCtx, invCancel := context.WithTimeout(context.Background(), 45*time.Second)
	answered, invErr := bc.sendSIPInvite(invCtx, fmt.Sprintf("[%s] -> %s", bc.info.DeviceLabel, number))
	invCancel()
	if invErr != nil || !answered {
		hangupCtx, hangupCancel := context.WithTimeout(context.Background(), 5*time.Second)
		_ = bc.gateway.backend.HangupCall(hangupCtx, deviceID, transport, callID)
		hangupCancel()
		return
	}

	if bc.media == nil {
		mediaCtx, mediaCancel := context.WithTimeout(context.Background(), 15*time.Second)
		m, mErr := bc.gateway.backend.OpenCallMedia(mediaCtx, deviceID, transport, callID)
		mediaCancel()
		if mErr != nil {
			bc.sendDialogBYE()
			return
		}
		bc.media = m
	}

	bc.info.State = "active"
	bc.bridgeMediaLoop("outbound")
}

func (bc *bridgeCall) runInboundDTMFDial() {
	defer bc.cleanup()

	// Brief confirmation beep so the caller knows secondary dialing is ready.
	_ = bc.rtp.WritePCM(GenerateTonePCM(440, 180))

	var digits strings.Builder
	timeout := time.NewTimer(30 * time.Second)
	defer timeout.Stop()

loop:
	for {
		select {
		case <-bc.doneCh:
			return
		case <-bc.session.closedCh:
			return
		case <-timeout.C:
			bc.sendDialogBYE()
			return
		case d := <-bc.rtp.DTMF():
			if d == '#' {
				break loop
			}
			if d == '*' && digits.Len() == 0 {
				digits.WriteByte('+')
			} else if d >= '0' && d <= '9' {
				digits.WriteByte(d)
			}
			if !timeout.Stop() {
				select {
				case <-timeout.C:
				default:
				}
			}
			timeout.Reset(15 * time.Second)
		case d := <-bc.dtmfBufCh:
			if d == '#' {
				break loop
			}
			if d == '*' && digits.Len() == 0 {
				digits.WriteByte('+')
			} else if d >= '0' && d <= '9' {
				digits.WriteByte(d)
			}
		}
	}

	number := digits.String()
	if !validDialNumber(number) {
		_ = bc.rtp.WritePCM(GenerateTonePCM(300, 300))
		bc.sendDialogBYE()
		return
	}

	deviceID, err := bc.gateway.resolveDialDevice(context.Background(), "")
	if err != nil {
		_ = bc.rtp.WritePCM(GenerateTonePCM(300, 300))
		bc.sendDialogBYE()
		return
	}
	dialCtx, dialCancel := context.WithTimeout(context.Background(), 15*time.Second)
	label, transport, callID, media, err := bc.gateway.backend.DialOutbound(dialCtx, deviceID, number)
	dialCancel()
	if err != nil {
		_ = bc.rtp.WritePCM(GenerateTonePCM(300, 300))
		bc.sendDialogBYE()
		return
	}

	bc.info.DeviceID = deviceID
	bc.info.DeviceLabel = firstNonEmpty(label, deviceID)
	bc.info.PeerNumber = number
	bc.info.Transport = transport
	bc.info.State = "active"
	bc.callID = callID
	bc.media = media
	_ = bc.rtp.WritePCM(GenerateTonePCM(880, 120))
	bc.bridgeMediaLoop("outbound")
}

func (bc *bridgeCall) runTestCall() {
	defer bc.cleanup()
	ctx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
	defer cancel()

	answered, err := bc.sendSIPInviteWithWakeFallback(ctx, "VoCat 测试来电", "VoCat", "VoCat 测试来电", "test-"+randomHex(6))
	if err != nil || !answered {
		return
	}
	bc.info.State = "active"
	_ = bc.rtp.WritePCM(GenerateTonePCM(440, 1200))

	timer := time.NewTimer(2 * time.Second)
	defer timer.Stop()
	select {
	case <-bc.doneCh:
	case <-timer.C:
		bc.sendDialogBYE()
	}
}

func (bc *bridgeCall) wakeAndWaitSession(ctx context.Context, callerNumber, callerName, pushCallID string, waitTimeout time.Duration) (*sipSession, error) {
	cfg := bc.gateway.currentConfig()
	if !cfg.HasYakPush() {
		return nil, errors.New("SIP client is not registered")
	}
	pushCtx, pushCancel := context.WithTimeout(ctx, 8*time.Second)
	err := bc.gateway.sendYakIncomingPush(pushCtx, cfg, callerNumber, callerName, pushCallID)
	pushCancel()
	if err != nil {
		return nil, err
	}

	waitCtx, waitCancel := context.WithTimeout(ctx, waitTimeout)
	defer waitCancel()
	waitDone := make(chan *sipSession, 1)
	go func() {
		waitDone <- bc.gateway.waitForClientRegister(waitCtx, bc.info.DeviceID)
	}()

	select {
	case <-bc.doneCh:
		waitCancel()
		return nil, errors.New("call canceled")
	case <-ctx.Done():
		waitCancel()
		return nil, ctx.Err()
	case sess := <-waitDone:
		if sess == nil {
			return nil, errors.New("timed out waiting for YakPhone to register after VoIP push")
		}
		bc.session = sess
		return sess, nil
	}
}

func (bc *bridgeCall) sendSIPInviteWithWakeFallback(ctx context.Context, displayName, callerNumber, callerName, pushCallID string) (bool, error) {
	cfg := bc.gateway.currentConfig()
	if bc.session == nil || !bc.session.isRegistered() {
		if _, err := bc.wakeAndWaitSession(ctx, callerNumber, callerName, pushCallID, 15*time.Second); err != nil {
			return false, err
		}
		return bc.sendSIPInvite(ctx, displayName)
	}

	if !cfg.HasYakPush() {
		return bc.sendSIPInvite(ctx, displayName)
	}

	// Client has an active registration, but iOS may have suspended the socket.
	// If no provisional/final response arrives within 3 seconds, fall back to VoIP push.
	bc.gotAnyResp.Store(false)
	attemptCtx, attemptCancel := context.WithCancel(ctx)
	defer attemptCancel()

	wakeTriggered := make(chan struct{})
	go func() {
		t := time.NewTimer(3 * time.Second)
		defer t.Stop()
		select {
		case <-attemptCtx.Done():
			return
		case <-bc.doneCh:
			return
		case <-t.C:
			if !bc.gotAnyResp.Load() {
				close(wakeTriggered)
				attemptCancel()
			}
		}
	}()

	answered, err := bc.sendSIPInvite(attemptCtx, displayName)
	if answered || bc.gotAnyResp.Load() || ctx.Err() != nil {
		return answered, err
	}
	select {
	case <-bc.doneCh:
		return false, err
	default:
	}

	select {
	case <-wakeTriggered:
	default:
		// First send failed immediately (e.g., closed TCP socket).
	}

	bc.gateway.logger.Info("SIP server client unresponsive; waking via YakPhone APNs VoIP push", "caller", callerNumber)
	if _, wakeErr := bc.wakeAndWaitSession(ctx, callerNumber, callerName, pushCallID, 12*time.Second); wakeErr != nil {
		return false, wakeErr
	}
	return bc.sendSIPInvite(ctx, displayName)
}

func (bc *bridgeCall) bridgeMediaLoop(direction string) {
	media := bc.media
	rtp := bc.rtp
	if media == nil || rtp == nil {
		return
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	recID, recorder, recStart := bc.gateway.backend.StartBridgeRecord(ctx, bc.info.DeviceID, bc.info.PeerNumber, direction, bc.info.Transport)
	defer bc.gateway.backend.FinishBridgeRecord(bc.info.DeviceID, recID, recStart, recorder)

	var txFrames, rxFrames atomic.Int64
	var errMu sync.Mutex
	var downlinkErr, uplinkErr string
	recordErr := func(target *string, err error) {
		if err == nil || errors.Is(err, io.EOF) || errors.Is(err, context.Canceled) {
			return
		}
		errMu.Lock()
		if *target == "" {
			*target = err.Error()
		}
		errMu.Unlock()
	}

	// Downlink: modem/VoWiFi -> SIP RTP
	go func() {
		defer bc.stop()
		for {
			samples, err := media.ReadPCM(ctx)
			if err != nil {
				recordErr(&downlinkErr, err)
				return
			}
			txFrames.Add(1)
			if recorder != nil {
				recorder.AddDownlink(samples)
			}
			if err := rtp.WritePCM(samples); err != nil {
				recordErr(&downlinkErr, err)
				return
			}
		}
	}()

	// Uplink: SIP RTP -> modem/VoWiFi
	go func() {
		defer bc.stop()
		for {
			samples, err := rtp.ReadPCM(ctx)
			if err != nil {
				recordErr(&uplinkErr, err)
				return
			}
			rxFrames.Add(1)
			if recorder != nil {
				recorder.AddUplink(samples)
			}
			if err := media.WritePCM(samples); err != nil {
				recordErr(&uplinkErr, err)
				return
			}
		}
	}()

	// Forward RFC 4733 DTMF to modem/VoWiFi.
	dtmfCh := rtp.DTMF()
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case <-bc.doneCh:
				return
			case digit := <-dtmfCh:
				dtmfCtx, dtmfCancel := context.WithTimeout(context.Background(), 3*time.Second)
				_ = bc.gateway.backend.SendDTMF(dtmfCtx, bc.info.DeviceID, bc.info.Transport, bc.callID, digit)
				dtmfCancel()
			}
		}
	}()

	// Monitor call liveness so remote hangup sends SIP BYE promptly.
	go func() {
		ticker := time.NewTicker(2 * time.Second)
		defer ticker.Stop()
		misses := 0
		for {
			select {
			case <-ctx.Done():
				return
			case <-bc.doneCh:
				return
			case <-ticker.C:
				alive, _ := bc.gateway.backend.IsCallAlive(ctx, bc.info.DeviceID, bc.info.Transport, bc.callID)
				if !alive {
					misses++
					if misses >= 2 {
						bc.sendDialogBYE()
						bc.stop()
						return
					}
				} else {
					misses = 0
				}
			}
		}
	}()

	select {
	case <-bc.doneCh:
	case <-bc.session.closedCh:
	}
	cancel()

	errMu.Lock()
	dlErr, ulErr := downlinkErr, uplinkErr
	errMu.Unlock()
	rawRx, srtpFail, ptMismatch := rtp.rxDiagnostics()
	bc.gateway.logger.Info("SIP bridge media ended",
		"call_id", bc.sipCallID,
		"direction", direction,
		"tx_frames", txFrames.Load(),
		"rx_frames", rxFrames.Load(),
		"raw_rx_pkts", rawRx,
		"srtp_fail_pkts", srtpFail,
		"pt_mismatch_pkts", ptMismatch,
		"downlink_err", dlErr,
		"uplink_err", ulErr,
	)

	hangupCtx, hangupCancel := context.WithTimeout(context.Background(), 5*time.Second)
	_ = bc.gateway.backend.HangupCall(hangupCtx, bc.info.DeviceID, bc.info.Transport, bc.callID)
	hangupCancel()
}

func (bc *bridgeCall) cleanup() {
	bc.stop()
	if bc.media != nil {
		_ = bc.media.Close()
		bc.media = nil
	}
	if bc.rtp != nil {
		_ = bc.rtp.Close()
		bc.rtp = nil
	}
	if bc.session != nil && bc.sipCallID != "" {
		bc.session.dialogMu.Lock()
		delete(bc.session.dialogs, bc.sipCallID)
		bc.session.dialogMu.Unlock()
	}
	bc.gateway.clearActiveCall(bc)
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}
