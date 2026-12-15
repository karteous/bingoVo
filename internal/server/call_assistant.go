package server

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"

	"vocat/internal/assistant"
	"vocat/internal/device"
	"vocat/internal/phonebook"
	"vocat/internal/store"
)

const (
	assistantConfigKey = "call.assistant.config"
	assistantAPIKeyKey = "call.assistant.api_key"

	assistantSampleRate    = 8000
	assistantBytesPerSec   = assistantSampleRate * 2
	assistantFrameDuration = 20 * time.Millisecond
	assistantFrameSamples  = assistantSampleRate / 50 // 160 samples = 20 ms
	assistantFrameBytes    = assistantFrameSamples * 2
	assistantPrebuffer     = 160 * assistantBytesPerSec / 1000
	assistantPrebufferStep = 100 * assistantBytesPerSec / 1000
	assistantPrebufferMax  = 600 * assistantBytesPerSec / 1000
	assistantMaxAudioBuf   = 120 * assistantBytesPerSec
	assistantReadyWait     = 8 * time.Second
)

func (s *Server) initCallAssistant() {
	s.callAssistant = newCallAssistantManager(s)
}

// StartCallAssistantMaintenance periodically prunes expired call recordings
// according to the assistant's keep_days setting.
func (s *Server) StartCallAssistantMaintenance(ctx context.Context) {
	if s == nil || s.store == nil {
		return
	}
	go func() {
		s.pruneExpiredCallRecordings(ctx)
		ticker := time.NewTicker(time.Hour)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				s.pruneExpiredCallRecordings(ctx)
			}
		}
	}()
}

func (s *Server) pruneExpiredCallRecordings(ctx context.Context) {
	cfg, err := s.loadAssistantConfig(ctx)
	if err != nil || cfg.KeepDays <= 0 {
		return
	}
	cutoff := time.Now().AddDate(0, 0, -cfg.KeepDays).Unix()
	files, err := s.store.PruneOldCallRecordings(ctx, cutoff)
	if err != nil {
		if s.logger != nil {
			s.logger.Warn("prune old call recordings failed", "error", err)
		}
		return
	}
	dir := s.store.RecordingsDir()
	for _, f := range files {
		if f != "" && filepath.Base(f) == f {
			_ = os.Remove(filepath.Join(dir, f))
		}
	}
}

func (s *Server) loadAssistantConfig(ctx context.Context) (assistant.Config, error) {
	cfg := assistant.DefaultConfig()
	if s.store == nil {
		return cfg, nil
	}
	if setting, err := s.store.AppSetting(ctx, assistantConfigKey); err == nil {
		_ = json.Unmarshal(setting.Value, &cfg)
	} else if !errors.Is(err, store.ErrNotFound) {
		return cfg, err
	}
	cfg.Normalize()
	if keySetting, err := s.store.AppSetting(ctx, assistantAPIKeyKey); err == nil {
		var key string
		if json.Unmarshal(keySetting.Value, &key) == nil {
			cfg.APIKey = strings.TrimSpace(key)
		}
	} else if !errors.Is(err, store.ErrNotFound) {
		return cfg, err
	}
	return cfg, nil
}

func (s *Server) saveAssistantConfig(ctx context.Context, cfg assistant.Config, apiKey *string) error {
	cfg.Normalize()
	if err := cfg.Validate(); err != nil {
		return err
	}
	raw, err := json.Marshal(cfg)
	if err != nil {
		return err
	}
	if err := s.store.UpsertAppSetting(ctx, store.AppSetting{
		Key:   assistantConfigKey,
		Value: raw,
	}); err != nil {
		return err
	}
	if apiKey != nil {
		key := strings.TrimSpace(*apiKey)
		if key == "" {
			if err := s.store.DeleteAppSetting(ctx, assistantAPIKeyKey); err != nil && !errors.Is(err, store.ErrNotFound) {
				return err
			}
		} else {
			keyRaw, _ := json.Marshal(key)
			if err := s.store.UpsertAppSetting(ctx, store.AppSetting{
				Key:       assistantAPIKeyKey,
				Value:     keyRaw,
				Sensitive: true,
			}); err != nil {
				return err
			}
		}
	}
	return nil
}

type assistantRequest struct {
	assistant.Config
	APIKey *string `json:"api_key"`
}

func bailianHost(host string) bool {
	return strings.HasSuffix(host, ".aliyuncs.com") || strings.HasSuffix(host, ".alibabacloud.com")
}

func googleHost(host string) bool {
	return host == "generativelanguage.googleapis.com" || strings.HasSuffix(host, ".googleapis.com")
}

func (s *Server) withAssistantKey(ctx context.Context, req assistantRequest) (assistant.Config, error) {
	cfg := req.Config
	cfg.Normalize()
	cfg.URL = strings.TrimSpace(cfg.URL)
	cfg.Model = strings.TrimSpace(cfg.Model)
	if req.APIKey != nil {
		cfg.APIKey = strings.TrimSpace(*req.APIKey)
		return cfg, nil
	}
	stored, err := s.loadAssistantConfig(ctx)
	if err != nil {
		return cfg, err
	}
	cfg.APIKey = stored.APIKey
	llm, err := s.loadClassifierConfig(ctx)
	if err != nil {
		return cfg, err
	}
	if cfg.Key(llm) == "" {
		return cfg, nil
	}
	target, err := cfg.Endpoint(llm)
	if err != nil {
		return cfg, nil
	}
	host := urlHostOf(target)
	was, _ := stored.Endpoint(llm)
	derived := cfg
	derived.URL = ""
	from, _ := derived.Endpoint(llm)
	if host != urlHostOf(was) && host != urlHostOf(from) && !bailianHost(host) && !googleHost(host) {
		return cfg, errRetypeClassifierKey
	}
	return cfg, nil
}

func (s *Server) assistantSettingsPayload(ctx context.Context, cfg assistant.Config) map[string]any {
	out := map[string]any{
		"enabled":          cfg.Enabled,
		"provider":         cfg.Provider,
		"ring_delay_sec":   cfg.RingDelaySec,
		"greeting":         cfg.Greeting,
		"instructions":     cfg.Instructions,
		"model":            cfg.Model,
		"voice":            cfg.Voice,
		"max_duration_sec": cfg.MaxDurationSec,
		"url":              cfg.URL,
		"owner_name":       cfg.OwnerName,
		"style":            cfg.Style,
		"disclose_ai":      cfg.DiscloseAI,
		"speech_rate":      cfg.SpeechRate,
		"daily_limit":      cfg.DailyLimit,
		"per_caller_max":   cfg.PerCallerMax,
		"max_turns":        cfg.MaxTurns,
		"record":           cfg.Record,
		"keep_days":        cfg.KeepDays,
		"device_ids":       cfg.DeviceIDs,
		"models":           assistant.Models,
		"has_own_key":      cfg.APIKey != "",
		"own_key_hint":     keyHint(cfg.APIKey),
		"endpoint":         "",
		"derived_endpoint": "",
		"workspace_id":     "",
		"has_shared_key":   false,
		"problem":          "",
	}
	llm, err := s.loadClassifierConfig(ctx)
	if err != nil {
		out["problem"] = err.Error()
		return out
	}
	out["has_shared_key"] = llm.APIKey != ""
	derived := cfg
	derived.URL = ""
	if d, err := derived.Endpoint(llm); err == nil {
		out["derived_endpoint"] = d
		if u, err := url.Parse(d); err == nil {
			if id, _, ok := strings.Cut(u.Host, "."); ok && strings.HasPrefix(id, "ws-") {
				out["workspace_id"] = id
			}
		}
	}
	if err := cfg.Validate(); err != nil {
		out["problem"] = err.Error()
	} else if ep, err := cfg.Endpoint(llm); err != nil {
		out["problem"] = err.Error()
	} else {
		out["endpoint"] = ep
		if cfg.Key(llm) == "" {
			if cfg.Provider == assistant.ProviderGemini {
				out["problem"] = "还没有 Gemini API Key：请在这里填写独立 API Key"
			} else {
				out["problem"] = "还没有 API Key：在这里填写，或在“智能分类”里配置"
			}
		}
	}
	return out
}

func (s *Server) handleAssistantSettings(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		cfg, err := s.loadAssistantConfig(r.Context())
		if err != nil {
			s.writeStoreError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"data": s.assistantSettingsPayload(r.Context(), cfg)})
	case http.MethodPut:
		var req assistantRequest
		if err := s.decodeJSON(w, r, &req); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
			return
		}
		cfg, err := s.withAssistantKey(r.Context(), req)
		if err != nil {
			if errors.Is(err, errRetypeClassifierKey) {
				writeError(w, http.StatusUnprocessableEntity, "retype_api_key", err.Error())
				return
			}
			s.writeStoreError(w, err)
			return
		}
		if err := s.saveAssistantConfig(r.Context(), cfg, req.APIKey); err != nil {
			writeError(w, http.StatusUnprocessableEntity, "invalid_assistant_config", err.Error())
			return
		}
		s.recordAudit(r.Context(), "admin", "settings.assistant.update", "settings", "assistant", "success", cfg.Model)
		saved, err := s.loadAssistantConfig(r.Context())
		if err != nil {
			s.writeStoreError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"data": s.assistantSettingsPayload(r.Context(), saved)})
	default:
		w.Header().Set("Allow", "GET, PUT")
		writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "method not allowed")
	}
}

func (s *Server) handleAssistantTest(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	var req assistantRequest
	if err := s.decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	cfg, err := s.withAssistantKey(r.Context(), req)
	if err != nil {
		if errors.Is(err, errRetypeClassifierKey) {
			writeError(w, http.StatusUnprocessableEntity, "retype_api_key", err.Error())
			return
		}
		s.writeStoreError(w, err)
		return
	}
	if err := cfg.Validate(); err != nil {
		writeError(w, http.StatusUnprocessableEntity, "invalid_assistant_config", err.Error())
		return
	}
	if s.callAssistant == nil || s.callAssistant.agent == nil {
		writeError(w, http.StatusServiceUnavailable, "assistant_unavailable", "AI 接听助手不可用")
		return
	}
	latency, format, err := s.callAssistant.agent.Test(r.Context(), cfg)
	if err != nil {
		writeError(w, http.StatusBadGateway, "assistant_test_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"data": map[string]any{
			"latency_ms": latency.Milliseconds(),
			"format":     format,
		},
	})
}

func (s *Server) handleAssistantPreview(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	var req assistantRequest
	if err := s.decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	cfg, err := s.withAssistantKey(r.Context(), req)
	if err != nil {
		if errors.Is(err, errRetypeClassifierKey) {
			writeError(w, http.StatusUnprocessableEntity, "retype_api_key", err.Error())
			return
		}
		s.writeStoreError(w, err)
		return
	}
	if err := cfg.Validate(); err != nil {
		writeError(w, http.StatusUnprocessableEntity, "invalid_assistant_config", err.Error())
		return
	}
	if s.callAssistant == nil || s.callAssistant.agent == nil {
		writeError(w, http.StatusServiceUnavailable, "assistant_unavailable", "AI 接听助手不可用")
		return
	}
	wav, err := s.callAssistant.agent.Preview(r.Context(), cfg)
	if err != nil {
		writeError(w, http.StatusBadGateway, "assistant_preview_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"data": map[string]any{
			"audio_base64": base64.StdEncoding.EncodeToString(wav),
			"mime_type":    "audio/wav",
		},
	})
}

func (s *Server) handleAssistantStatus(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodGet) {
		return
	}
	if s.callAssistant == nil {
		writeJSON(w, http.StatusOK, map[string]any{"data": map[string]any{"items": []any{}}})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"data": map[string]any{"items": s.callAssistant.StatusList()},
	})
}

func (s *Server) handleCallAssistantAction(w http.ResponseWriter, r *http.Request, config store.Device, action string) bool {
	if s.callAssistant == nil {
		writeError(w, http.StatusServiceUnavailable, "assistant_unavailable", "AI 接听助手未初始化")
		return true
	}
	switch action {
	case "answer":
		if !requireMethod(w, r, http.MethodPost) {
			return true
		}
		if err := s.callAssistant.AnswerNow(r.Context(), config.ID); err != nil {
			writeError(w, http.StatusConflict, "assistant_answer_failed", err.Error())
			return true
		}
		writeJSON(w, http.StatusAccepted, map[string]any{"data": map[string]any{"accepted": true}})
	case "skip":
		if !requireMethod(w, r, http.MethodPost) {
			return true
		}
		s.callAssistant.SkipPending(config.ID)
		writeJSON(w, http.StatusOK, map[string]any{"data": map[string]any{"skipped": true}})
	case "takeover":
		if !requireMethod(w, r, http.MethodPost) {
			return true
		}
		if err := s.callAssistant.TakeOver(r.Context(), config.ID); err != nil {
			writeError(w, http.StatusConflict, "assistant_takeover_failed", err.Error())
			return true
		}
		writeJSON(w, http.StatusOK, map[string]any{"data": map[string]any{"taken_over": true}})
	case "listen":
		if !requireMethod(w, r, http.MethodGet) {
			return true
		}
		s.callAssistant.HandleListenWS(w, r, config.ID)
	default:
		return false
	}
	return true
}

// --- Orchestrator ---

type AssistantDeviceStatus struct {
	DeviceID string                     `json:"device_id"`
	RecordID int64                      `json:"record_id"`
	Number   string                     `json:"number"`
	PeerInfo *phonebook.Info            `json:"peer_info,omitempty"`
	AnswerAt *time.Time                 `json:"answer_at,omitempty"`
	Active   bool                       `json:"active"`
	Phase    string                     `json:"phase"`
	Error    string                     `json:"error,omitempty"`
	Lines    []assistant.TranscriptLine `json:"lines"`
}

type pendingAssistantCall struct {
	deviceID    string
	deviceLabel string
	callID      string
	number      string
	transport   string
	recordID    int64
	answerAt    time.Time
	cancel      context.CancelFunc
}

type callAssistantManager struct {
	s     *Server
	agent *assistant.Agent

	mu      sync.Mutex
	pending map[string]*pendingAssistantCall
	active  map[string]*assistantCallSession
}

func newCallAssistantManager(s *Server) *callAssistantManager {
	m := &callAssistantManager{
		s:       s,
		pending: make(map[string]*pendingAssistantCall),
		active:  make(map[string]*assistantCallSession),
	}
	m.agent = &assistant.Agent{
		Config: s.loadAssistantConfig,
		LLM:    s.loadClassifierConfig,
		Client: s.classifyClient,
		Log:    s.logger,
		Answered: func(ctx context.Context, number string, since time.Time) (int, int, error) {
			if s.store == nil {
				return 0, 0, nil
			}
			return s.store.CountAssistantCallsSince(ctx, number, since.Unix())
		},
		Note: func(ctx context.Context, level, text string) {
			if s.logger == nil {
				return
			}
			if level == "warn" {
				s.logger.Warn(text, "category", "call")
			} else {
				s.logger.Info(text, "category", "call")
			}
		},
	}
	return m
}

func (m *callAssistantManager) IsMediaInUse(deviceID string) bool {
	if m == nil {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	_, ok := m.active[deviceID]
	return ok
}

func (m *callAssistantManager) StatusList() []AssistantDeviceStatus {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]AssistantDeviceStatus, 0, len(m.pending)+len(m.active))
	for _, p := range m.pending {
		at := p.answerAt
		var peerInfo *phonebook.Info
		if info, ok := phonebook.Lookup(p.number); ok {
			peerInfo = &info
		}
		out = append(out, AssistantDeviceStatus{
			DeviceID: p.deviceID,
			RecordID: p.recordID,
			Number:   p.number,
			PeerInfo: peerInfo,
			AnswerAt: &at,
			Lines:    []assistant.TranscriptLine{},
		})
	}
	for _, sess := range m.active {
		out = append(out, sess.status())
	}
	return out
}

func (m *callAssistantManager) OnIncomingCall(deviceID, deviceLabel, callID, number, transport string, recordID int64) {
	if m == nil {
		return
	}
	ctx := context.Background()
	m.mu.Lock()
	if m.active[deviceID] != nil || m.pending[deviceID] != nil {
		m.mu.Unlock()
		return
	}
	m.mu.Unlock()

	delay, ok := m.agent.AnswerAfter(ctx, deviceID, number)
	if !ok {
		return
	}
	waitCtx, cancel := context.WithCancel(context.Background())
	p := &pendingAssistantCall{
		deviceID:    deviceID,
		deviceLabel: deviceLabel,
		callID:      callID,
		number:      number,
		transport:   transport,
		recordID:    recordID,
		answerAt:    time.Now().Add(delay),
		cancel:      cancel,
	}
	m.mu.Lock()
	if m.active[deviceID] != nil || m.pending[deviceID] != nil {
		m.mu.Unlock()
		cancel()
		return
	}
	m.pending[deviceID] = p
	m.mu.Unlock()

	go m.waitAndAnswer(waitCtx, p)
}

func (m *callAssistantManager) waitAndAnswer(ctx context.Context, p *pendingAssistantCall) {
	delay := time.Until(p.answerAt)
	if delay > 0 {
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
	deadline := time.Now().Add(assistantReadyWait)
	for {
		ready, err := m.agent.Ready(p.deviceID)
		if err != nil {
			m.removePending(p.deviceID, p)
			m.agent.CancelWarmup(p.deviceID)
			if m.s.logger != nil {
				m.s.logger.Warn("AI 助手未接听：模型连接失败", "device_id", p.deviceID, "error", err)
			}
			return
		}
		if ready {
			break
		}
		if time.Now().After(deadline) {
			m.removePending(p.deviceID, p)
			m.agent.CancelWarmup(p.deviceID)
			if m.s.logger != nil {
				m.s.logger.Warn("AI 助手未接听：连接 AI 模型超时", "device_id", p.deviceID)
			}
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(250 * time.Millisecond):
		}
	}
	if !m.removePending(p.deviceID, p) {
		return
	}
	if err := m.pickup(ctx, p); err != nil {
		m.agent.CancelWarmup(p.deviceID)
		if m.s.logger != nil {
			m.s.logger.Warn("AI 助手接听失败", "device_id", p.deviceID, "error", err)
		}
	}
}

func (m *callAssistantManager) removePending(deviceID string, expected *pendingAssistantCall) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	cur := m.pending[deviceID]
	if cur == nil || (expected != nil && cur != expected) {
		return false
	}
	delete(m.pending, deviceID)
	return true
}

func (m *callAssistantManager) CancelPending(deviceID string) {
	if m == nil {
		return
	}
	m.mu.Lock()
	p := m.pending[deviceID]
	if p != nil {
		delete(m.pending, deviceID)
	}
	m.mu.Unlock()
	if p != nil {
		p.cancel()
		m.agent.CancelWarmup(deviceID)
	}
}

func (m *callAssistantManager) SkipPending(deviceID string) {
	m.CancelPending(deviceID)
}

func (m *callAssistantManager) AnswerNow(ctx context.Context, deviceID string) error {
	m.mu.Lock()
	if m.active[deviceID] != nil {
		m.mu.Unlock()
		return errors.New("AI 助手已在通话中")
	}
	p := m.pending[deviceID]
	if p != nil {
		delete(m.pending, deviceID)
	}
	m.mu.Unlock()
	if p != nil {
		p.cancel()
		return m.pickup(ctx, p)
	}

	// No auto-answer countdown was running (e.g. auto-answer is off); probe
	// the current ringing call on the device directly.
	cfg, err := m.s.store.Device(ctx, deviceID)
	if err != nil {
		return err
	}
	transport := m.s.callTransport(deviceID)
	callID, number, ringing := m.findRingingCall(ctx, cfg, transport)
	if !ringing {
		return errors.New("没有正在响铃的来电")
	}
	var recordID int64
	if info, ok := m.s.getActiveCallRecord(deviceID); ok {
		recordID = info.RecordID
	} else {
		_, physicalID, _ := m.s.physicalForConfig(cfg)
		recordID = m.s.startCallRecord(ctx, cfg, physicalID, "answer", number, transport)
	}
	return m.pickup(ctx, &pendingAssistantCall{
		deviceID:    deviceID,
		deviceLabel: firstNonEmpty(cfg.Name, cfg.ID),
		callID:      callID,
		number:      number,
		transport:   transport,
		recordID:    recordID,
	})
}

func (m *callAssistantManager) findRingingCall(ctx context.Context, cfg store.Device, transport string) (callID, number string, ok bool) {
	if transport == "vowifi" {
		ctrl, isCtrl := m.s.vowifi.(VoWiFiCallController)
		if !isCtrl {
			return "", "", false
		}
		calls, err := ctrl.Calls(cfg.ID)
		if err != nil {
			return "", "", false
		}
		for _, c := range calls {
			if c.State == "ringing" || c.State == "incoming" {
				return c.ID, c.Number, true
			}
		}
		return "", "", false
	}
	_, physicalID, present := m.s.physicalForConfig(cfg)
	if !present || m.s.devices == nil {
		return "", "", false
	}
	resp, err := m.s.devices.ExecuteAT(ctx, physicalID, "AT+CLCC")
	if err != nil || !resp.OK() {
		return "", "", false
	}
	for _, call := range parseCLCC(resp) {
		dir, _ := call["direction"].(int)
		state, _ := call["state"].(int)
		mode, _ := call["mode"].(int)
		if dir == 1 && mode == 0 && (state == 4 || state == 5) {
			num, _ := call["number"].(string)
			return "", num, true
		}
	}
	return "", "", false
}

func (m *callAssistantManager) TakeOver(ctx context.Context, deviceID string) error {
	m.mu.Lock()
	sess := m.active[deviceID]
	m.mu.Unlock()
	if sess == nil {
		return errors.New("AI 助手没有在通话中")
	}
	sess.takeOver()
	return nil
}

func (m *callAssistantManager) HangupIfActive(deviceID string) {
	if m == nil {
		return
	}
	m.CancelPending(deviceID)
	m.mu.Lock()
	sess := m.active[deviceID]
	m.mu.Unlock()
	if sess != nil {
		sess.stopOnly()
	}
}

func (m *callAssistantManager) HandleListenWS(w http.ResponseWriter, r *http.Request, deviceID string) {
	m.mu.Lock()
	sess := m.active[deviceID]
	m.mu.Unlock()
	if sess == nil {
		writeError(w, http.StatusConflict, "assistant_not_active", "AI 助手当前未在通话中")
		return
	}
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		CompressionMode:    websocket.CompressionDisabled,
		InsecureSkipVerify: true,
	})
	if err != nil {
		return
	}
	defer conn.Close(websocket.StatusNormalClosure, "listen closed")

	ch := sess.addListener()
	defer sess.removeListener(ch)

	ctx := r.Context()
	for {
		select {
		case <-ctx.Done():
			return
		case <-sess.done:
			return
		case frame, ok := <-ch:
			if !ok {
				return
			}
			if err := conn.Write(ctx, websocket.MessageBinary, frame); err != nil {
				return
			}
		}
	}
}

func (m *callAssistantManager) pickup(ctx context.Context, p *pendingAssistantCall) error {
	if m.s.sipGateway != nil {
		preempted, alreadyActive := m.s.sipGateway.PreemptRingingCall(p.deviceID)
		if alreadyActive {
			return errors.New("SIP 网关正在处理该通话")
		}
		if preempted && m.s.logger != nil {
			m.s.logger.Info("AI 助手接管正在响铃的 SIP 来电", "device_id", p.deviceID)
		}
	}
	cfg, err := m.s.store.Device(ctx, p.deviceID)
	if err != nil {
		return err
	}
	transport := p.transport
	if transport == "" {
		transport = m.s.callTransport(p.deviceID)
	}
	callID, number, stillRinging := m.findRingingCall(ctx, cfg, transport)
	if !stillRinging {
		return errors.New("来电已结束或已被接听")
	}
	if p.callID == "" {
		p.callID = callID
	}
	if p.number == "" || p.number == "未知号码" {
		p.number = number
	}

	var media callMediaStream
	var closeMedia func()
	var hangupCall func(context.Context) error

	if transport == "vowifi" {
		ctrl, ok := m.s.vowifi.(VoWiFiCallController)
		if !ok {
			return errors.New("VoWiFi 语音控制不可用")
		}
		mediaCtrl, ok := m.s.vowifi.(VoWiFiCallMediaController)
		if !ok {
			return errors.New("VoWiFi 媒体通道不可用")
		}
		if _, err := ctrl.AnswerCall(ctx, cfg.ID, p.callID); err != nil {
			return err
		}
		var vm callMediaStream
		deadline := time.Now().Add(6 * time.Second)
		for {
			mStream, mErr := mediaCtrl.CallMedia(ctx, cfg.ID, p.callID)
			if mErr == nil {
				vm = mStream
				break
			}
			if time.Now().After(deadline) {
				return mErr
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(200 * time.Millisecond):
			}
		}
		media = vm
		closeMedia = func() {}
		hangupCall = func(hCtx context.Context) error {
			return ctrl.HangupCall(hCtx, cfg.ID, p.callID)
		}
	} else {
		_, physicalID, present := m.s.physicalForConfig(cfg)
		if !present {
			return errors.New("物理设备未连接")
		}
		mediaCtrl, ok := m.s.devices.(CellularCallMediaController)
		if !ok {
			return errors.New("设备不支持语音通道")
		}
		opCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		m.s.prepareCellularCallAudio(opCtx, physicalID)
		resp, err := m.s.devices.ExecuteAT(opCtx, physicalID, "ATA")
		cancel()
		if err != nil {
			return err
		}
		if !strings.EqualFold(strings.TrimSpace(resp.Final), "OK") {
			return errors.New("模组拒绝接听")
		}
		cellMedia, err := mediaCtrl.OpenCellularCallMedia(ctx, physicalID)
		if err != nil {
			return err
		}
		media = cellMedia
		closeMedia = func() { _ = cellMedia.Close() }
		hangupCall = func(hCtx context.Context) error {
			cCtx, cCancel := context.WithTimeout(hCtx, 10*time.Second)
			defer cCancel()
			r, err := m.s.devices.ExecuteAT(cCtx, physicalID, "AT+CHUP")
			if err != nil || !strings.EqualFold(strings.TrimSpace(r.Final), "OK") {
				_, err = m.s.devices.ExecuteAT(cCtx, physicalID, "ATH")
			}
			return err
		}
	}

	recordID := p.recordID
	if recordID <= 0 {
		if info, ok := m.s.getActiveCallRecord(cfg.ID); ok {
			recordID = info.RecordID
		} else {
			_, physicalID, _ := m.s.physicalForConfig(cfg)
			recordID = m.s.startCallRecord(ctx, cfg, physicalID, "answer", p.number, transport)
		}
	} else if m.s.store != nil {
		_ = m.s.store.UpdateCallRecordStatus(ctx, recordID, "answered", p.number)
	}
	if recordID > 0 && m.s.store != nil {
		_ = m.s.store.SetCallRecordHandler(ctx, recordID, store.CallHandledByAssistant)
	}

	assistantCfg, _ := m.s.loadAssistantConfig(ctx)
	var recorder *wavCallRecorder
	if recordID > 0 && m.s.store != nil && assistantCfg.ShouldRecord(true) {
		if rec, recErr := newWavCallRecorder(m.s.store.RecordingsDir(), recordID); recErr == nil {
			recorder = rec
		}
	}

	sess := newAssistantCallSession(m, cfg.ID, firstNonEmpty(p.deviceLabel, cfg.Name, cfg.ID), recordID, p.number, transport, media, closeMedia, hangupCall, recorder)
	m.mu.Lock()
	if m.active[cfg.ID] != nil {
		m.mu.Unlock()
		sess.stopOnly()
		return errors.New("该设备已有 AI 助手正在通话")
	}
	m.active[cfg.ID] = sess
	m.mu.Unlock()

	sess.start()
	return nil
}

// --- Active Session & Media Pacer ---

type assistantCallSession struct {
	mgr         *callAssistantManager
	deviceID    string
	deviceLabel string
	recordID    int64
	number      string
	transport   string
	media       callMediaStream
	closeMedia  func()
	hangupCall  func(context.Context) error
	recorder    *wavCallRecorder
	startedAt   time.Time

	in        chan []byte
	done      chan struct{}
	once      sync.Once
	wg        sync.WaitGroup

	mu         sync.Mutex
	out        []byte
	playing    bool
	complete   bool
	underruns  int
	prebuffer  int
	phase      string
	errText    string
	lines      []assistant.TranscriptLine
	handedOver bool
	callerMix  []int16
	listeners  map[chan []byte]struct{}
}

func newAssistantCallSession(
	mgr *callAssistantManager,
	deviceID, deviceLabel string,
	recordID int64,
	number, transport string,
	media callMediaStream,
	closeMedia func(),
	hangupCall func(context.Context) error,
	recorder *wavCallRecorder,
) *assistantCallSession {
	return &assistantCallSession{
		mgr:         mgr,
		deviceID:    deviceID,
		deviceLabel: deviceLabel,
		recordID:    recordID,
		number:      number,
		transport:   transport,
		media:       media,
		closeMedia:  closeMedia,
		hangupCall:  hangupCall,
		recorder:    recorder,
		startedAt:   time.Now(),
		in:          make(chan []byte, 100),
		done:        make(chan struct{}),
		phase:       assistant.PhaseConnecting,
		listeners:   make(map[chan []byte]struct{}),
	}
}

func (c *assistantCallSession) DeviceID() string { return c.deviceID }
func (c *assistantCallSession) RecordID() int64  { return c.recordID }
func (c *assistantCallSession) Number() string   { return c.number }
func (c *assistantCallSession) Frames() <-chan []byte {
	return c.in
}
func (c *assistantCallSession) Done() <-chan struct{} {
	return c.done
}

func (c *assistantCallSession) Play(pcm []byte) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.out)+len(pcm) > assistantMaxAudioBuf {
		return
	}
	c.out = append(c.out, pcm...)
	c.complete = false
}

func (c *assistantCallSession) EndSpeech() {
	c.mu.Lock()
	c.complete = true
	c.mu.Unlock()
}

func (c *assistantCallSession) Flush() {
	c.mu.Lock()
	c.out, c.playing = nil, false
	c.mu.Unlock()
}

func (c *assistantCallSession) Queued() time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()
	return time.Duration(len(c.out)) * time.Second / assistantBytesPerSec
}

func (c *assistantCallSession) Underruns() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.underruns
}

func (c *assistantCallSession) SetPhase(phase string) {
	c.mu.Lock()
	c.phase = phase
	c.mu.Unlock()
}

func (c *assistantCallSession) SetError(text string) {
	c.mu.Lock()
	c.errText = text
	c.mu.Unlock()
}

func (c *assistantCallSession) Transcript(role, text string, final bool) {
	c.mu.Lock()
	openIdx := -1
	for i := len(c.lines) - 1; i >= 0 && openIdx < 0; i-- {
		if c.lines[i].Role == role && !c.lines[i].Final {
			openIdx = i
		}
	}
	if openIdx >= 0 {
		c.lines[openIdx].Text, c.lines[openIdx].Final = text, final
	} else {
		c.lines = append(c.lines, assistant.TranscriptLine{
			Role: role, Text: text, Final: final, At: time.Now(),
		})
	}
	c.mu.Unlock()
}

func (c *assistantCallSession) Lines() []assistant.TranscriptLine {
	c.mu.Lock()
	defer c.mu.Unlock()
	lines := make([]assistant.TranscriptLine, len(c.lines))
	copy(lines, c.lines)
	return lines
}

func (c *assistantCallSession) Hangup(ctx context.Context) error {
	select {
	case <-c.done:
		return nil
	default:
	}
	c.mu.Lock()
	handed := c.handedOver
	c.mu.Unlock()
	if handed {
		return nil
	}
	var err error
	if c.hangupCall != nil {
		err = c.hangupCall(ctx)
	}
	c.stopOnly()
	return err
}

func (c *assistantCallSession) SaveNote(ctx context.Context, transcriptJSON, summaryJSON string) error {
	if c.recordID <= 0 || c.mgr.s.store == nil {
		return nil
	}
	return c.mgr.s.store.SaveCallRecordNote(ctx, c.recordID, transcriptJSON, summaryJSON)
}

func (c *assistantCallSession) Note(ctx context.Context, level, text string) {
	if c.mgr.s.logger == nil {
		return
	}
	if level == "warn" {
		c.mgr.s.logger.Warn(text, "category", "call", "device_id", c.deviceID)
	} else {
		c.mgr.s.logger.Info(text, "category", "call", "device_id", c.deviceID)
	}
}

func (c *assistantCallSession) status() AssistantDeviceStatus {
	c.mu.Lock()
	defer c.mu.Unlock()
	lines := make([]assistant.TranscriptLine, len(c.lines))
	copy(lines, c.lines)
	var peerInfo *phonebook.Info
	if info, ok := phonebook.Lookup(c.number); ok {
		peerInfo = &info
	}
	return AssistantDeviceStatus{
		DeviceID: c.deviceID,
		RecordID: c.recordID,
		Number:   c.number,
		PeerInfo: peerInfo,
		Active:   true,
		Phase:    c.phase,
		Error:    c.errText,
		Lines:    lines,
	}
}

func (c *assistantCallSession) addListener() chan []byte {
	ch := make(chan []byte, 32)
	c.mu.Lock()
	c.listeners[ch] = struct{}{}
	c.mu.Unlock()
	return ch
}

func (c *assistantCallSession) removeListener(ch chan []byte) {
	c.mu.Lock()
	delete(c.listeners, ch)
	c.mu.Unlock()
}

func (c *assistantCallSession) broadcastListen(aiSamples, callerSamples []int16) {
	c.mu.Lock()
	if len(c.listeners) == 0 {
		c.mu.Unlock()
		return
	}
	n := max(len(aiSamples), len(callerSamples))
	if n == 0 {
		c.mu.Unlock()
		return
	}
	buf := make([]byte, n*2)
	for i := range n {
		var s int32
		if i < len(aiSamples) {
			s += int32(aiSamples[i])
		}
		if i < len(callerSamples) {
			s += int32(callerSamples[i])
		}
		if s > 32767 {
			s = 32767
		} else if s < -32768 {
			s = -32768
		}
		binary.LittleEndian.PutUint16(buf[i*2:], uint16(int16(s)))
	}
	for ch := range c.listeners {
		select {
		case ch <- buf:
		default:
		}
	}
	c.mu.Unlock()
}

func (c *assistantCallSession) nextUplinkFrameN(count int) []byte {
	if count <= 0 {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.prebuffer == 0 {
		c.prebuffer = assistantPrebuffer
	}
	if !c.playing {
		if len(c.out) < c.prebuffer && !(c.complete && len(c.out) > 0) {
			return nil
		}
		c.playing = true
	}
	if len(c.out) == 0 {
		c.playing = false
		if !c.complete {
			c.underruns++
			c.prebuffer = min(c.prebuffer+assistantPrebufferStep, assistantPrebufferMax)
		}
		return nil
	}
	frame := make([]byte, count*2)
	n := copy(frame, c.out)
	c.out = c.out[n:]
	if len(c.out) == 0 {
		c.out = nil
	}
	return frame
}

type uplinkShaper struct {
	session    *assistantCallSession
	gain       float64
	wasSpeech  bool
	lastSample int16
	samples    []int16
	fadeBuf    []int16
	silence    []int16
}

func newUplinkShaper(session *assistantCallSession, gain float64) *uplinkShaper {
	return &uplinkShaper{
		session: session,
		gain:    gain,
	}
}

func (u *uplinkShaper) next(count int) []int16 {
	if count <= 0 {
		return nil
	}
	const fadeSamples = 32 // 4 ms @ 8 kHz
	if cap(u.samples) < count {
		u.samples = make([]int16, count)
	} else {
		u.samples = u.samples[:count]
	}
	if cap(u.fadeBuf) < count {
		u.fadeBuf = make([]int16, count)
	} else {
		u.fadeBuf = u.fadeBuf[:count]
	}
	if cap(u.silence) < count {
		u.silence = make([]int16, count)
	} else {
		u.silence = u.silence[:count]
	}

	frame := u.session.nextUplinkFrameN(count)
	if frame != nil {
		for i := range count {
			v := int32(int16(binary.LittleEndian.Uint16(frame[i*2:])))
			if u.gain != 1.0 {
				v = int32(float64(v) * u.gain)
			}
			if v > 32767 {
				v = 32767
			} else if v < -32768 {
				v = -32768
			}
			u.samples[i] = int16(v)
		}
		if !u.wasSpeech {
			for i := 0; i < fadeSamples && i < count; i++ {
				u.samples[i] = int16(int32(u.samples[i]) * int32(i+1) / fadeSamples)
			}
		}
		u.wasSpeech = true
		u.lastSample = u.samples[count-1]
		return u.samples
	}
	if u.wasSpeech && u.lastSample != 0 {
		for i := range count {
			if i < fadeSamples {
				u.fadeBuf[i] = int16(int32(u.lastSample) * int32(fadeSamples-1-i) / fadeSamples)
			} else {
				u.fadeBuf[i] = 0
			}
		}
		u.wasSpeech = false
		u.lastSample = 0
		return u.fadeBuf
	}
	u.wasSpeech = false
	u.lastSample = 0
	return u.silence
}

func (c *assistantCallSession) takeCallerMixSamples() []int16 {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.callerMix) == 0 {
		return nil
	}
	n := min(assistantFrameSamples, len(c.callerMix))
	out := make([]int16, n)
	copy(out, c.callerMix[:n])
	c.callerMix = c.callerMix[n:]
	return out
}

func (c *assistantCallSession) pushCallerFrames(samples []int16) {
	// Slice into 20 ms (320 byte) frames expected by assistant.talk.
	for offset := 0; offset < len(samples); offset += assistantFrameSamples {
		end := min(offset+assistantFrameSamples, len(samples))
		chunk := make([]byte, (end-offset)*2)
		for i, s := range samples[offset:end] {
			binary.LittleEndian.PutUint16(chunk[i*2:], uint16(s))
		}
		select {
		case c.in <- chunk:
		case <-c.done:
			return
		default:
		}
	}
}

func (c *assistantCallSession) start() {
	ctx, cancel := context.WithCancel(context.Background())

	if c.transport == "vowifi" {
		// 1. ReadPCM goroutine: VoWiFi -> AI model + recorder.
		c.wg.Add(1)
		go func() {
			defer c.wg.Done()
			defer cancel()
			for {
				select {
				case <-c.done:
					return
				default:
				}
				samples, err := c.media.ReadPCM(ctx)
				if err != nil {
					c.stopOnly()
					return
				}
				if c.recorder != nil {
					c.recorder.AddDownlink(samples)
				}
				c.mu.Lock()
				if len(c.callerMix) < assistantSampleRate {
					c.callerMix = append(c.callerMix, samples...)
				}
				c.mu.Unlock()
				c.pushCallerFrames(samples)
			}
		}()

		// 2. 20 ms uplink pacer: AI speech (or silence) -> VoWiFi + recorder + listeners.
		c.wg.Add(1)
		go func() {
			defer c.wg.Done()
			ticker := time.NewTicker(assistantFrameDuration)
			defer ticker.Stop()
			shaper := newUplinkShaper(c, 1.0)
			loggedWriteErr := false
			for {
				select {
				case <-c.done:
					return
				case <-ticker.C:
					toWrite := shaper.next(assistantFrameSamples)
					if c.recorder != nil {
						c.recorder.AddUplink(toWrite)
					}
					c.broadcastListen(toWrite, c.takeCallerMixSamples())
					if err := c.media.WritePCM(toWrite); err != nil {
						if errors.Is(err, io.EOF) || errors.Is(err, io.ErrClosedPipe) {
							return
						}
						if !loggedWriteErr && c.mgr != nil && c.mgr.s != nil && c.mgr.s.logger != nil {
							loggedWriteErr = true
							c.mgr.s.logger.Warn("assistant uplink WritePCM error", "device_id", c.deviceID, "error", err)
						}
					}
				}
			}
		}()
	} else {
		// 基站直连（USB NMEA PCM）：由模组 ReadPCM 硬件时钟锁相驱动同步读写，
		// 并在 ReadPCM 阻塞超过 120ms 时触发 40ms 补帧兜底，避免上行停摆或饿死。
		c.wg.Add(1)
		go c.runCellularMediaLoop(ctx, cancel)
	}

	// 3. Call liveness watcher: detect remote hangup even if ReadPCM blocks.
	c.wg.Add(1)
	go func() {
		defer c.wg.Done()
		ticker := time.NewTicker(2 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-c.done:
				return
			case <-ticker.C:
				if !c.isCallStillActive() {
					c.stopOnly()
					return
				}
			}
		}
	}()

	// 4. AI Agent Handle goroutine.
	go func() {
		summary := c.mgr.agent.Handle(ctx, c)
		c.stopOnly()
		c.wg.Wait()
		c.cleanup()
		c.mgr.s.notifyAssistantSummary(context.Background(), c.deviceID, c.deviceLabel, c.number, summary)
	}()
}

type cellularTxTick struct {
	n      int
	caller []int16
}

func (c *assistantCallSession) runCellularMediaLoop(ctx context.Context, cancel context.CancelFunc) {
	defer c.wg.Done()
	if cancel != nil {
		defer cancel()
	}
	defer c.stopOnly()

	var rxFrames, txFrames atomic.Int64
	var readErrVal atomic.Value
	defer func() {
		if c.mgr != nil && c.mgr.s != nil && c.mgr.s.logger != nil {
			readErrStr := ""
			if v := readErrVal.Load(); v != nil {
				if err, ok := v.(error); ok && err != nil {
					readErrStr = err.Error()
				}
			}
			c.mgr.s.logger.Info("cellular media loop finished",
				"category", "call",
				"device_id", c.deviceID,
				"rx_frames", rxFrames.Load(),
				"tx_frames", txFrames.Load(),
				"read_err", readErrStr,
			)
		}
	}()

	txCh := make(chan cellularTxTick, 2)
	c.wg.Add(1)
	go func() {
		defer c.wg.Done()
		defer close(txCh)
		var downHPF pcmHighPass
		for {
			select {
			case <-c.done:
				return
			default:
			}
			samples, err := c.media.ReadPCM(ctx)
			if err != nil {
				readErrVal.Store(err)
				return
			}
			rxFrames.Add(1)
			scaled := softLimitPCM16(downHPF.process(scalePCM16(samples, 1, 4)), 8000, 12000)
			if c.recorder != nil {
				c.recorder.AddDownlink(scaled)
			}
			c.pushCallerFrames(scaled)
			select {
			case txCh <- cellularTxTick{n: len(scaled), caller: scaled}:
			default:
			}
		}
	}()

	shaper := newUplinkShaper(c, 0.45)
	loggedWriteErr := false

	for {
		select {
		case <-c.done:
			return
		case tick, ok := <-txCh:
			if !ok {
				return
			}
			toWrite := shaper.next(tick.n)
			if c.recorder != nil {
				c.recorder.AddUplink(toWrite)
			}
			c.broadcastListen(toWrite, tick.caller)
			if err := c.media.WritePCM(toWrite); err != nil {
				if errors.Is(err, io.EOF) || errors.Is(err, io.ErrClosedPipe) {
					return
				}
				if !loggedWriteErr && c.mgr != nil && c.mgr.s != nil && c.mgr.s.logger != nil {
					loggedWriteErr = true
					c.mgr.s.logger.Warn("assistant cellular uplink WritePCM error", "device_id", c.deviceID, "error", err)
				}
			} else {
				txFrames.Add(1)
			}
		}
	}
}

func scalePCM16(samples []int16, num, den int) []int16 {
	if len(samples) == 0 || den == 0 {
		return samples
	}
	out := make([]int16, len(samples))
	for i, s := range samples {
		out[i] = int16(int32(s) * int32(num) / int32(den))
	}
	return out
}

type pcmHighPass struct {
	prevIn  float64
	prevOut float64
}

// process removes DC offset and low-frequency (<106 Hz) plosive/mic-thump noise
// at 8 kHz while preserving the 300-3400 Hz telephone speech band.
func (f *pcmHighPass) process(samples []int16) []int16 {
	const alpha = 0.92
	out := make([]int16, len(samples))
	for i, s := range samples {
		x := float64(s)
		y := alpha * (f.prevOut + x - f.prevIn)
		f.prevIn = x
		f.prevOut = y
		if y > 32767 {
			y = 32767
		} else if y < -32768 {
			y = -32768
		}
		out[i] = int16(y)
	}
	return out
}

func softLimitPCM16(samples []int16, knee, ceiling int32) []int16 {
	if len(samples) == 0 || knee <= 0 || ceiling <= knee {
		return samples
	}
	out := make([]int16, len(samples))
	for i, s := range samples {
		v := int32(s)
		neg := v < 0
		if neg {
			v = -v
		}
		if v > knee {
			v = knee + (v-knee)/3
			if v > ceiling {
				v = ceiling
			}
		}
		if neg {
			v = -v
		}
		out[i] = int16(v)
	}
	return out
}

func (c *assistantCallSession) isCallStillActive() bool {
	cfg, err := c.mgr.s.store.Device(context.Background(), c.deviceID)
	if err != nil {
		return false
	}
	if c.transport == "vowifi" {
		ctrl, ok := c.mgr.s.vowifi.(VoWiFiCallController)
		if !ok {
			return false
		}
		calls, err := ctrl.Calls(c.deviceID)
		if err != nil {
			return true
		}
		for _, call := range calls {
			if call.State != "ended" && call.State != "failed" {
				return true
			}
		}
		return false
	}
	_, physicalID, present := c.mgr.s.physicalForConfig(cfg)
	if !present || c.mgr.s.devices == nil {
		return false
	}
	qCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	resp, err := c.mgr.s.devices.ExecuteAT(qCtx, physicalID, "AT+CLCC")
	if err != nil || !resp.OK() {
		return true
	}
	for _, call := range parseCLCC(resp) {
		mode, _ := call["mode"].(int)
		if mode == 0 {
			return true
		}
	}
	return false
}

func (c *assistantCallSession) takeOver() {
	c.mu.Lock()
	c.handedOver = true
	c.mu.Unlock()
	c.stopOnly()
}

func (c *assistantCallSession) stopOnly() {
	c.once.Do(func() {
		close(c.done)
		c.mu.Lock()
		handed := c.handedOver
		c.mu.Unlock()
		if handed {
			if handoff, ok := c.media.(device.CallMediaHandoff); ok {
				_ = handoff.ClosePortOnly()
				return
			}
		}
		if c.closeMedia != nil {
			c.closeMedia()
		}
	})
}

func (c *assistantCallSession) cleanup() {
	c.mgr.mu.Lock()
	if c.mgr.active[c.deviceID] == c {
		delete(c.mgr.active, c.deviceID)
	}
	c.mgr.mu.Unlock()

	c.mu.Lock()
	handed := c.handedOver
	c.mu.Unlock()

	if c.recorder != nil && c.mgr.s.store != nil {
		filename, totalBytes, recDur, _ := c.recorder.Finish()
		now := time.Now()
		dur := max(recDur, int(now.Sub(c.startedAt).Seconds()))
		status := "completed"
		if handed {
			status = "answered"
		}
		ctxSave, cancelSave := context.WithTimeout(context.Background(), 3*time.Second)
		_ = c.mgr.s.store.UpdateCallRecordFinish(ctxSave, c.recordID, status, now.Unix(), dur, filename, totalBytes)
		cancelSave()
		if !handed {
			c.mgr.s.clearActiveCallRecord(c.deviceID, c.recordID)
		}
	} else if !handed && c.recordID > 0 && c.mgr.s.store != nil {
		now := time.Now()
		dur := max(0, int(now.Sub(c.startedAt).Seconds()))
		ctxSave, cancelSave := context.WithTimeout(context.Background(), 3*time.Second)
		_ = c.mgr.s.store.UpdateCallRecordFinish(ctxSave, c.recordID, "completed", now.Unix(), dur, "", 0)
		cancelSave()
		c.mgr.s.clearActiveCallRecord(c.deviceID, c.recordID)
	}
}

// notifyAssistantSummary pushes the AI call summary to all enabled notification channels.
func (s *Server) notifyAssistantSummary(ctx context.Context, deviceID, deviceLabel, caller string, sum assistant.Summary) {
	if s == nil || s.store == nil {
		return
	}
	if strings.TrimSpace(caller) == "" {
		caller = "未知号码"
	}
	title := "🤖 AI 代接小结 · " + caller
	lines := []string{
		"设备：" + firstNonEmpty(deviceLabel, deviceID),
		"来电：" + caller,
	}
	if info, ok := lookupCallPeerForNotify(caller); ok && (info.Tag != "" || info.Verdict != "") {
		label := info.Tag
		if (info.Risk == "harass" || info.Risk == "courier") && info.Verdict != "" {
			if label != "" && label != info.Verdict {
				label = info.Verdict + "（" + label + "）"
			} else {
				label = info.Verdict
			}
		}
		lines = append(lines, "号码识别："+label)
	}
	if sum.Category != "" {
		lines = append(lines, "分类："+sum.Category+"（紧急度："+firstNonEmpty(sum.Urgency, "中")+"）")
	}
	if sum.Caller != "" && sum.Caller != "未说明" {
		lines = append(lines, "身份："+sum.Caller)
	}
	if sum.Purpose != "" {
		lines = append(lines, "来意："+sum.Purpose)
	}
	if sum.Callback != "" {
		lines = append(lines, "回电："+sum.Callback)
	}
	if sum.Brief != "" {
		lines = append(lines, "摘要："+sum.Brief)
	}
	detail := strings.Join(lines, "\n")
	fullText := title + "\n" + detail
	now := time.Now().UTC()

	notif := IncomingCallNotification{
		DeviceID:    deviceID,
		DeviceName:  deviceLabel,
		DeviceLabel: deviceLabel,
		Caller:      caller,
		Called:      "--",
		Time:        now,
	}

	destCtx := s.notificationDestinationContext(ctx)
	for _, channel := range notificationChannels {
		setting, err := s.store.NotificationSetting(destCtx, channel)
		if errors.Is(err, store.ErrNotFound) || (err == nil && !setting.Enabled) {
			continue
		}
		if err != nil {
			continue
		}
		var config map[string]any
		if json.Unmarshal(setting.Config, &config) != nil {
			continue
		}
		var sendErr error
		switch channel {
		case "telegram":
			sendErr = sendTelegramTextNotification(destCtx, config, deviceID, fullText)
		case "bark":
			sendErr = sendBarkTextNotification(destCtx, config, deviceID, title, detail)
		case "email":
			sendErr = sendEmailTextNotification(destCtx, config, deviceID, title+" - "+deviceLabel, fullText)
		case "pushplus":
			sendErr = sendPushplusTextNotification(destCtx, config, deviceID, title, detail)
		case "meow":
			sendErr = sendMeowNotification(destCtx, config, &deviceID, title, detail)
		case "qqbot":
			sendErr = sendQQBotNotification(destCtx, config, &deviceID, title, detail)
		case "wecom":
			vals := wecomCallValues(notif)
			vals["title"], vals["content"], vals["message"] = title, detail, fullText
			sendErr = sendWecomNotification(destCtx, config, &deviceID, vals)
		case "lark":
			vals := larkCallValues(notif)
			vals["title"], vals["content"], vals["message"] = title, detail, fullText
			sendErr = sendLarkNotification(destCtx, config, &deviceID, vals)
		case "webhook":
			sendErr = sendCallWebhookNotification(destCtx, config, notif)
		}
		if sendErr != nil && s.logger != nil {
			s.logger.Warn("send assistant summary notification failed", "channel", channel, "error", sendErr)
		}
	}
}
