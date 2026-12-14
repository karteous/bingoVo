package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"vocat/internal/classify"
	"vocat/internal/store"
)

const (
	classifierConfigKey = "sms.classifier.config"
	classifierAPIKeyKey = "sms.classifier.api_key"
)

func (s *Server) initClassifier() {
	s.classifyClient = classify.NewClient()
	s.classifyWorker = classify.NewWorker(
		s.store,
		s.loadClassifierConfig,
		s.classifyClient,
		s.logger,
		nil,
		func(level, text string) {
			if s.logger == nil {
				return
			}
			if level == "warn" {
				s.logger.Warn(text, "category", "sms")
			} else {
				s.logger.Info(text, "category", "sms")
			}
		},
	)
}

// StartSMSClassifier runs the background SMS classification worker.
func (s *Server) StartSMSClassifier(ctx context.Context) {
	if s == nil || s.classifyWorker == nil {
		return
	}
	go s.classifyWorker.Run(ctx)
}

func (s *Server) loadClassifierConfig(ctx context.Context) (classify.Config, error) {
	cfg := classify.DefaultConfig()
	if s.store == nil {
		return cfg, nil
	}
	if setting, err := s.store.AppSetting(ctx, classifierConfigKey); err == nil {
		_ = json.Unmarshal(setting.Value, &cfg)
	} else if !errors.Is(err, store.ErrNotFound) {
		return cfg, err
	}
	cfg.Normalize()
	if keySetting, err := s.store.AppSetting(ctx, classifierAPIKeyKey); err == nil {
		var key string
		if json.Unmarshal(keySetting.Value, &key) == nil {
			cfg.APIKey = strings.TrimSpace(key)
		}
	} else if !errors.Is(err, store.ErrNotFound) {
		return cfg, err
	}
	return cfg, nil
}

func (s *Server) saveClassifierConfig(ctx context.Context, cfg classify.Config, apiKey *string) error {
	cfg.Normalize()
	if err := cfg.Validate(); err != nil {
		return err
	}
	raw, err := json.Marshal(cfg)
	if err != nil {
		return err
	}
	if err := s.store.UpsertAppSetting(ctx, store.AppSetting{
		Key:   classifierConfigKey,
		Value: raw,
	}); err != nil {
		return err
	}
	if apiKey != nil {
		key := strings.TrimSpace(*apiKey)
		if key == "" {
			if err := s.store.DeleteAppSetting(ctx, classifierAPIKeyKey); err != nil && !errors.Is(err, store.ErrNotFound) {
				return err
			}
		} else {
			keyRaw, _ := json.Marshal(key)
			if err := s.store.UpsertAppSetting(ctx, store.AppSetting{
				Key:       classifierAPIKeyKey,
				Value:     keyRaw,
				Sensitive: true,
			}); err != nil {
				return err
			}
		}
	}
	return nil
}

type classifierRequest struct {
	classify.Config
	APIKey *string `json:"api_key"`
}

func (req *classifierRequest) normalise() {
	req.Config.Normalize()
	for i := range req.Categories {
		req.Categories[i].Name = strings.TrimSpace(req.Categories[i].Name)
		req.Categories[i].Description = strings.TrimSpace(req.Categories[i].Description)
	}
	if req.APIKey != nil {
		key := strings.TrimSpace(*req.APIKey)
		req.APIKey = &key
	}
}

var errRetypeClassifierKey = errors.New("接口地址换了：为了防止已保存的密钥被发到别的服务器，请重新填写密钥")

func urlHostOf(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return ""
	}
	return strings.ToLower(u.Hostname())
}

func keyHint(key string) string {
	if key == "" {
		return ""
	}
	if len(key) <= 8 {
		return strings.Repeat("•", len(key))
	}
	return "••••" + key[len(key)-4:]
}

func (s *Server) withClassifierKey(ctx context.Context, req classifierRequest) (classify.Config, error) {
	cfg := req.Config
	if req.APIKey != nil {
		cfg.APIKey = *req.APIKey
		return cfg, nil
	}
	saved, err := s.loadClassifierConfig(ctx)
	if err != nil {
		return cfg, err
	}
	if saved.APIKey != "" && (cfg.Provider != saved.Provider || urlHostOf(cfg.BaseURL) != urlHostOf(saved.BaseURL)) {
		return cfg, errRetypeClassifierKey
	}
	cfg.APIKey = saved.APIKey
	return cfg, nil
}

func (s *Server) classifierPayload(cfg classify.Config) map[string]any {
	var status classify.WorkerStatus
	if s.classifyWorker != nil {
		status = s.classifyWorker.Status()
	}
	return map[string]any{
		"enabled":            cfg.Enabled,
		"provider":           cfg.Provider,
		"base_url":           cfg.BaseURL,
		"model":              cfg.Model,
		"categories":         cfg.Categories,
		"has_api_key":        cfg.APIKey != "",
		"api_key_hint":       keyHint(cfg.APIKey),
		"status":             status,
		"default_categories": classify.DefaultCategories(),
	}
}

func (s *Server) handleClassifierSettings(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		cfg, err := s.loadClassifierConfig(r.Context())
		if err != nil {
			s.writeStoreError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"data": s.classifierPayload(cfg)})
	case http.MethodPut:
		var req classifierRequest
		if err := s.decodeJSON(w, r, &req); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
			return
		}
		req.normalise()
		if _, err := s.withClassifierKey(r.Context(), req); err != nil {
			if errors.Is(err, errRetypeClassifierKey) {
				writeError(w, http.StatusUnprocessableEntity, "retype_api_key", err.Error())
				return
			}
			s.writeStoreError(w, err)
			return
		}
		if err := s.saveClassifierConfig(r.Context(), req.Config, req.APIKey); err != nil {
			writeError(w, http.StatusUnprocessableEntity, "invalid_classifier_config", err.Error())
			return
		}
		if s.classifyWorker != nil {
			s.classifyWorker.Wake()
		}
		s.recordAudit(r.Context(), "admin", "settings.classifier.update", "settings", "classifier", "success", req.Model)
		cfg, err := s.loadClassifierConfig(r.Context())
		if err != nil {
			s.writeStoreError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"data": s.classifierPayload(cfg)})
	default:
		w.Header().Set("Allow", "GET, PUT")
		writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "method not allowed")
	}
}

func (s *Server) handleClassifierTest(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	var req classifierRequest
	if err := s.decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	req.normalise()
	cfg, err := s.withClassifierKey(r.Context(), req)
	if err != nil {
		if errors.Is(err, errRetypeClassifierKey) {
			writeError(w, http.StatusUnprocessableEntity, "retype_api_key", err.Error())
			return
		}
		s.writeStoreError(w, err)
		return
	}
	cfg.Enabled = true
	if err := cfg.Validate(); err != nil {
		writeError(w, http.StatusUnprocessableEntity, "invalid_classifier_config", err.Error())
		return
	}
	start := time.Now()
	reply, err := s.classifyClient.Test(r.Context(), cfg)
	if err != nil {
		writeError(w, http.StatusBadGateway, "classifier_test_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"data": map[string]any{
			"reply":      reply,
			"latency_ms": time.Since(start).Milliseconds(),
		},
	})
}

func (s *Server) handleClassifierPreview(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	var req struct {
		classifierRequest
		Sender    string `json:"sender"`
		Text      string `json:"text"`
		CallModel bool   `json:"call_model"`
	}
	if err := s.decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	req.normalise()
	redacted, findings := classify.Redact(req.Text)
	out := map[string]any{
		"sender":   classify.RedactSender(req.Sender),
		"text":     redacted,
		"findings": findings,
		"code":     classify.ExtractCode(req.Text),
	}
	if req.CallModel {
		cfg, err := s.withClassifierKey(r.Context(), req.classifierRequest)
		if err != nil {
			if errors.Is(err, errRetypeClassifierKey) {
				writeError(w, http.StatusUnprocessableEntity, "retype_api_key", err.Error())
				return
			}
			s.writeStoreError(w, err)
			return
		}
		cfg.Enabled = true
		if err := cfg.Validate(); err != nil {
			out["model_error"] = err.Error()
		} else {
			result, call, err := s.classifyClient.Classify(r.Context(), cfg, classify.RedactSender(req.Sender), redacted)
			out["call"] = classifyLogPayload(classify.DecisionLog(0, classify.Decision{Source: classify.SourceLLM, Call: &call}))
			if err != nil {
				out["model_error"] = err.Error()
			} else {
				out["model"] = result
			}
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": out})
}

func (s *Server) handleClassifierReclassify(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	affected, err := s.store.ResetSMSCategories(r.Context())
	if err != nil {
		s.writeStoreError(w, err)
		return
	}
	if s.classifyWorker != nil {
		s.classifyWorker.Wake()
	}
	s.recordAudit(r.Context(), "admin", "sms.reclassify_all", "sms", "all", "success", strconv.Itoa(affected))
	writeJSON(w, http.StatusOK, map[string]any{
		"data": map[string]any{"affected": affected},
	})
}

func (s *Server) handleClassifierLogs(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodGet) {
		return
	}
	q := r.URL.Query()
	page, _ := strconv.Atoi(strings.TrimSpace(q.Get("page")))
	if page < 1 {
		page = 1
	}
	size, _ := strconv.Atoi(strings.TrimSpace(q.Get("page_size")))
	if size <= 0 || size > 100 {
		size = 30
	}
	logs, total, err := s.store.ListRecentClassifyLogs(r.Context(), q.Get("source"), q.Get("failed") == "1", size, (page-1)*size)
	if err != nil {
		s.writeStoreError(w, err)
		return
	}
	items := make([]map[string]any, 0, len(logs))
	for _, item := range logs {
		items = append(items, classifyLogPayload(item))
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"data": map[string]any{
			"items":     items,
			"total":     total,
			"page":      page,
			"page_size": size,
		},
	})
}

func (s *Server) handleSMSMessageClassification(w http.ResponseWriter, r *http.Request, idText string) {
	if !requireMethod(w, r, http.MethodGet) {
		return
	}
	id, err := strconv.ParseInt(idText, 10, 64)
	if err != nil || id < 1 {
		writeError(w, http.StatusBadRequest, "invalid_sms_id", "SMS message ID must be a positive integer")
		return
	}
	logs, err := s.store.ListMessageClassifyLogs(r.Context(), id)
	if err != nil {
		s.writeStoreError(w, err)
		return
	}
	items := make([]map[string]any, 0, len(logs))
	for _, item := range logs {
		items = append(items, classifyLogPayload(item))
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": map[string]any{"items": items}})
}

func (s *Server) handleSMSMessagePatch(w http.ResponseWriter, r *http.Request, id int64) {
	var req struct {
		Category string `json:"category"`
	}
	if err := s.decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	category := strings.TrimSpace(req.Category)
	if category == "" || len([]rune(category)) > 12 {
		writeError(w, http.StatusBadRequest, "invalid_category", "类别名称不能为空，且不超过 12 个字")
		return
	}
	now := time.Now().UTC()
	if err := s.store.SetSMSCategory(r.Context(), id, category, classify.SourceManual, now); err != nil {
		s.writeStoreError(w, err)
		return
	}
	_ = s.store.AddSMSClassifyLog(r.Context(), store.SMSClassifyLog{
		MessageID: id,
		At:        now,
		Source:    classify.SourceManual,
		Category:  category,
		Rule:      "手动修改分类",
	})
	msg, err := s.store.SMSMessage(r.Context(), id)
	if err != nil {
		s.writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": storedSMSResponse(msg)})
}

func classifyLogPayload(l store.SMSClassifyLog) map[string]any {
	return map[string]any{
		"id":         l.ID,
		"message_id": l.MessageID,
		"at":         l.At,
		"source":     l.Source,
		"category":   l.Category,
		"rule":       l.Rule,
		"provider":   l.Provider,
		"model":      l.Model,
		"endpoint":   l.Endpoint,
		"system":     l.System,
		"prompt":     l.Prompt,
		"reply":      l.Reply,
		"confidence": l.Confidence,
		"latency_ms": l.LatencyMs,
		"error":      l.Error,
		"sender":     l.Sender,
		"body":       l.Body,
	}
}
