package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sync"
	"time"

	"vocat/internal/phonebook"
	"vocat/internal/store"
)

const (
	phonebookUpdateConfigKey = "phonebook.update.config"
	phonebookUpdateMetaKey   = "phonebook.update.meta"
)

var phonebookUpdateMu sync.Mutex

// StartPhonebookUpdater 初始化本地黄页与 phone.dat 缓存，并启动后台定期自动检查更新任务。
func (s *Server) StartPhonebookUpdater(ctx context.Context) {
	if s == nil || s.store == nil {
		return
	}
	phonebook.Init(s.store.PhonebookDir())
	if cfg, err := s.loadPhonebookConfig(ctx); err == nil {
		phonebook.SetOnlinePolicy(cfg.OnlineEnabled, cfg.OnlineTimeoutMs)
	}

	go func() {
		// 启动 10 秒后若缺少 phone.dat 则静默补全，避免阻塞冷启动。
		select {
		case <-ctx.Done():
			return
		case <-time.After(10 * time.Second):
		}
		if cfg, err := s.loadPhonebookConfig(ctx); err == nil && cfg.AutoUpdate && !phonebook.CurrentStatus().DatLoaded {
			if _, err := phonebook.UpdatePhoneDat(ctx, cfg, false); err != nil && s.logger != nil {
				s.logger.Warn("phone.dat initial download failed", "error", err)
			}
		}

		// 启动 2 分钟后再检查黄页更新。
		select {
		case <-ctx.Done():
			return
		case <-time.After(2 * time.Minute):
		}
		s.maybeAutoUpdatePhonebook(ctx)

		ticker := time.NewTicker(time.Hour)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				s.maybeAutoUpdatePhonebook(ctx)
			}
		}
	}()
}

func (s *Server) maybeAutoUpdatePhonebook(ctx context.Context) {
	cfg, err := s.loadPhonebookConfig(ctx)
	if err != nil || !cfg.AutoUpdate {
		return
	}
	meta, _ := s.loadPhonebookMeta(ctx)
	interval := time.Duration(cfg.IntervalHours) * time.Hour
	if meta.LastCheckedAt > 0 && time.Since(time.Unix(meta.LastCheckedAt, 0)) < interval {
		return
	}
	_, _ = s.runPhonebookUpdate(ctx, cfg, false)
}

func (s *Server) loadPhonebookConfig(ctx context.Context) (phonebook.UpdateConfig, error) {
	cfg := phonebook.DefaultUpdateConfig()
	if s == nil || s.store == nil {
		return cfg, nil
	}
	setting, err := s.store.AppSetting(ctx, phonebookUpdateConfigKey)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return cfg, nil
		}
		return cfg, err
	}
	_ = json.Unmarshal(setting.Value, &cfg)
	cfg.Normalize()
	return cfg, nil
}

func (s *Server) savePhonebookConfig(ctx context.Context, cfg phonebook.UpdateConfig) error {
	cfg.Normalize()
	phonebook.SetOnlinePolicy(cfg.OnlineEnabled, cfg.OnlineTimeoutMs)
	raw, err := json.Marshal(cfg)
	if err != nil {
		return err
	}
	return s.store.UpsertAppSetting(ctx, store.AppSetting{
		Key:   phonebookUpdateConfigKey,
		Value: raw,
	})
}

func (s *Server) loadPhonebookMeta(ctx context.Context) (phonebook.UpdateMeta, error) {
	var meta phonebook.UpdateMeta
	if s == nil || s.store == nil {
		return meta, nil
	}
	setting, err := s.store.AppSetting(ctx, phonebookUpdateMetaKey)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return meta, nil
		}
		return meta, err
	}
	_ = json.Unmarshal(setting.Value, &meta)
	return meta, nil
}

func (s *Server) savePhonebookMeta(ctx context.Context, meta phonebook.UpdateMeta) {
	if s == nil || s.store == nil {
		return
	}
	raw, err := json.Marshal(meta)
	if err != nil {
		return
	}
	_ = s.store.UpsertAppSetting(ctx, store.AppSetting{
		Key:   phonebookUpdateMetaKey,
		Value: raw,
	})
}

func (s *Server) runPhonebookUpdate(ctx context.Context, cfg phonebook.UpdateConfig, force bool) (phonebook.UpdateResult, error) {
	phonebookUpdateMu.Lock()
	defer phonebookUpdateMu.Unlock()

	if s != nil && s.store != nil {
		phonebook.Init(s.store.PhonebookDir())
	}

	meta, _ := s.loadPhonebookMeta(ctx)
	now := time.Now().Unix()
	res, err := phonebook.CheckAndUpdate(ctx, cfg, force)
	meta.LastCheckedAt = now
	if err != nil {
		meta.LastError = err.Error()
		s.savePhonebookMeta(ctx, meta)
		if s != nil && s.logger != nil {
			s.logger.Warn("phonebook update check failed", "error", err)
		}
		return res, err
	}
	meta.LastError = ""
	if res.Updated {
		meta.LastUpdatedAt = now
		if s != nil && s.logger != nil {
			s.logger.Info("phonebook updated", "revision", res.Revision, "orgs", res.OrgCount, "logos", res.LogoCount)
		}
	}
	s.savePhonebookMeta(ctx, meta)
	return res, nil
}

func (s *Server) phonebookPayload(ctx context.Context) map[string]any {
	cfg, _ := s.loadPhonebookConfig(ctx)
	meta, _ := s.loadPhonebookMeta(ctx)
	status := phonebook.CurrentStatus()
	return map[string]any{
		"auto_update":        cfg.AutoUpdate,
		"interval_hours":     cfg.IntervalHours,
		"repo":               cfg.Repo,
		"mirror_url":         cfg.MirrorURL,
		"dat_url":            cfg.DatURL,
		"online_enabled":     cfg.OnlineEnabled,
		"online_timeout_ms":  cfg.OnlineTimeoutMs,
		"source":             status.Source,
		"revision":           status.Revision,
		"org_count":          status.OrgCount,
		"number_count":       status.NumberCount,
		"logo_count":         status.LogoCount,
		"using_local":        status.UsingLocal,
		"dat_version":        status.DatVersion,
		"dat_prefix_count":   status.DatPrefixCount,
		"dat_loaded":         status.DatLoaded,
		"online_cache_count": status.OnlineCacheCount,
		"last_checked_at":    meta.LastCheckedAt,
		"last_updated_at":    meta.LastUpdatedAt,
		"last_error":         meta.LastError,
	}
}

func (s *Server) handlePhonebookSettings(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, http.StatusOK, map[string]any{"data": s.phonebookPayload(r.Context())})
	case http.MethodPut:
		var req phonebook.UpdateConfig
		if err := s.decodeJSON(w, r, &req); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
			return
		}
		if err := s.savePhonebookConfig(r.Context(), req); err != nil {
			s.writeStoreError(w, err)
			return
		}
		s.recordAudit(r.Context(), "admin", "settings.phonebook.update", "settings", "phonebook", "success", "")
		writeJSON(w, http.StatusOK, map[string]any{"data": s.phonebookPayload(r.Context())})
	default:
		w.Header().Set("Allow", "GET, PUT")
		writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "method not allowed")
	}
}

func (s *Server) handlePhonebookUpdate(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	var req struct {
		Force bool `json:"force"`
	}
	if r.Body != nil {
		_ = s.decodeJSON(w, r, &req)
	}
	cfg, err := s.loadPhonebookConfig(r.Context())
	if err != nil {
		s.writeStoreError(w, err)
		return
	}
	res, err := s.runPhonebookUpdate(r.Context(), cfg, req.Force)
	if err != nil {
		writeError(w, http.StatusBadGateway, "phonebook_update_failed", err.Error())
		return
	}
	payload := s.phonebookPayload(r.Context())
	payload["updated"] = res.Updated
	payload["up_to_date"] = res.UpToDate
	payload["dat_updated"] = res.DatUpdated
	writeJSON(w, http.StatusOK, map[string]any{"data": payload})
}

func (s *Server) handlePhonebookLogo(w http.ResponseWriter, r *http.Request, name string) {
	if !requireMethod(w, r, http.MethodGet) {
		return
	}
	data, ok := phonebook.LogoData(name)
	if !ok {
		writeError(w, http.StatusNotFound, "logo_not_found", "logo not found")
		return
	}
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}
