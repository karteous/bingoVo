package server

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"vocat/internal/sipgateway"
	"vocat/internal/store"
	"vocat/internal/vowifi"
)

func (s *Server) initSIPGateway() {
	if s == nil {
		return
	}
	s.sipGateway = sipgateway.New(&serverSIPBackend{s: s}, s.logger)
	if s.store != nil {
		cfg, _, err := sipgateway.LoadConfig(context.Background(), s.store)
		if err != nil {
			s.logger.Warn("load SIP gateway config failed", "error", err)
			return
		}
		s.sipGateway.ApplyConfig(cfg)
	}
}

// StartSIPGateway starts the persistent SIP gateway registration loop in the background.
func (s *Server) StartSIPGateway(ctx context.Context) {
	if s == nil || s.sipGateway == nil {
		return
	}
	go s.sipGateway.Start(ctx)
}

func (s *Server) handleSIPGatewaySettings(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		cfg, hasPassword, err := sipgateway.LoadConfig(r.Context(), s.store)
		if err != nil {
			s.writeStoreError(w, err)
			return
		}
		status := sipgateway.Status{State: "disabled"}
		if s.sipGateway != nil {
			status = s.sipGateway.Status()
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"data": sipGatewaySettingsPayload(cfg, hasPassword, status),
		})
	case http.MethodPut:
		var request struct {
			Enabled            *bool    `json:"enabled"`
			Mode               string   `json:"mode"`
			ListenAddress      string   `json:"listen_address"`
			Server             string   `json:"server"`
			Port               int      `json:"port"`
			Transport          string   `json:"transport"`
			Network            string   `json:"network"`
			Domain             string   `json:"domain"`
			Username           string   `json:"username"`
			AuthUsername       string   `json:"auth_username"`
			Password           *string  `json:"password"`
			ClearPassword      bool     `json:"clear_password"`
			TargetURI          string   `json:"target_uri"`
			AllowedCallers     []string `json:"allowed_callers"`
			DefaultDeviceID    string   `json:"default_device_id"`
			DeviceIDs          []string `json:"device_ids"`
			AutoBridgeOutbound *bool    `json:"auto_bridge_outbound"`
			RTPIP              string   `json:"rtp_ip"`
			RTPPortMin         int      `json:"rtp_port_min"`
			RTPPortMax         int      `json:"rtp_port_max"`
			RegisterExpires    int      `json:"register_expires"`
			YakPushToken       string   `json:"yak_push_token"`
			YakAlertToken      string   `json:"yak_alert_token"`
			YakPushSecret      *string  `json:"yak_push_secret"`
			ClearYakPushSecret bool     `json:"clear_yak_push_secret"`
			YakPushEnv         string   `json:"yak_push_env"`
			YakPushEncrypt     *bool    `json:"yak_push_encrypt"`
		}
		if err := s.decodeJSON(w, r, &request); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
			return
		}
		current, _, err := sipgateway.LoadConfig(r.Context(), s.store)
		if err != nil {
			s.writeStoreError(w, err)
			return
		}
		enabled := current.Enabled
		if request.Enabled != nil {
			enabled = *request.Enabled
		}
		autoBridge := current.AutoBridgeOutbound
		if request.AutoBridgeOutbound != nil {
			autoBridge = *request.AutoBridgeOutbound
		}
		var newPassword *string
		if request.Password != nil {
			pw := *request.Password
			if pw == store.SecretMask {
				pw = ""
			}
			if pw != "" {
				newPassword = &pw
			}
		}

		var newYakSecret *string
		if request.YakPushSecret != nil {
			sec := strings.TrimSpace(*request.YakPushSecret)
			if sec == store.SecretMask {
				sec = ""
			}
			if sec != "" {
				if err := sipgateway.ValidateYakPushSecret(sec); err != nil {
					writeError(w, http.StatusBadRequest, "invalid_sip_gateway_config", err.Error())
					return
				}
				newYakSecret = &sec
			}
		}
		yakEncrypt := current.YakPushEncrypt
		if request.YakPushEncrypt != nil {
			yakEncrypt = *request.YakPushEncrypt
		}

		cfg := sipgateway.Config{
			Enabled:            enabled,
			Mode:               request.Mode,
			ListenAddress:      request.ListenAddress,
			Server:             request.Server,
			Port:               request.Port,
			Transport:          request.Transport,
			Network:            request.Network,
			Domain:             request.Domain,
			Username:           request.Username,
			AuthUsername:       request.AuthUsername,
			TargetURI:          request.TargetURI,
			AllowedCallers:     request.AllowedCallers,
			DefaultDeviceID:    request.DefaultDeviceID,
			DeviceIDs:          request.DeviceIDs,
			AutoBridgeOutbound: autoBridge,
			RTPIP:              request.RTPIP,
			RTPPortMin:         request.RTPPortMin,
			RTPPortMax:         request.RTPPortMax,
			RegisterExpires:    request.RegisterExpires,
			YakPushToken:       request.YakPushToken,
			YakAlertToken:      request.YakAlertToken,
			YakPushEnv:         request.YakPushEnv,
			YakPushEncrypt:     yakEncrypt,
		}
		if cfg.Enabled && newPassword == nil && (request.ClearPassword || !currentHasPassword(r.Context(), s.store)) {
			writeError(w, http.StatusBadRequest, "invalid_sip_gateway_config", "SIP password is required when enabling the gateway")
			return
		}
		if cfg.Enabled && cfg.IsServerMode() && strings.TrimSpace(cfg.Username) == "" {
			hasExt := false
			if devices, listErr := s.store.ListDevices(r.Context()); listErr == nil {
				for _, d := range devices {
					if d.SIPExtension() != "" {
						hasExt = true
						break
					}
				}
			}
			if !hasExt {
				writeError(w, http.StatusBadRequest, "invalid_sip_gateway_config", "SIP username is required when no device has a SIP extension configured")
				return
			}
		}

		saved, hasPassword, err := sipgateway.SaveConfig(r.Context(), s.store, cfg, newPassword, request.ClearPassword)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid_sip_gateway_config", err.Error())
			return
		}
		if err := sipgateway.SaveYakPushSecret(r.Context(), s.store, newYakSecret, request.ClearYakPushSecret); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_sip_gateway_config", err.Error())
			return
		}
		if reloaded, reloadedHasPw, reloadErr := sipgateway.LoadConfig(r.Context(), s.store); reloadErr == nil {
			saved = reloaded
			hasPassword = reloadedHasPw
		}
		if s.sipGateway != nil {
			s.sipGateway.ApplyConfig(saved)
		}
		status := sipgateway.Status{State: "disabled"}
		if s.sipGateway != nil {
			status = s.sipGateway.Status()
		}
		s.recordAudit(r.Context(), "admin", "settings.sip_gateway.update", "settings", "sip_gateway", "success", saved.Server)
		writeJSON(w, http.StatusOK, map[string]any{
			"data": sipGatewaySettingsPayload(saved, hasPassword, status),
		})
	default:
		w.Header().Set("Allow", "GET, PUT")
		writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "method not allowed")
	}
}

func currentHasPassword(ctx context.Context, database *store.Store) bool {
	_, hasPassword, err := sipgateway.LoadConfig(ctx, database)
	return err == nil && hasPassword
}

func sipGatewaySettingsPayload(cfg sipgateway.Config, hasPassword bool, status sipgateway.Status) map[string]any {
	return map[string]any{
		"config": map[string]any{
			"enabled":              cfg.Enabled,
			"mode":                 cfg.Mode,
			"listen_address":       cfg.ListenAddress,
			"server":               cfg.Server,
			"port":                 cfg.Port,
			"transport":            cfg.Transport,
			"network":              cfg.Network,
			"domain":               cfg.Domain,
			"username":             cfg.Username,
			"auth_username":        cfg.AuthUsername,
			"has_password":         hasPassword,
			"target_uri":           cfg.TargetURI,
			"allowed_callers":      cfg.AllowedCallers,
			"default_device_id":    cfg.DefaultDeviceID,
			"device_ids":           cfg.DeviceIDs,
			"auto_bridge_outbound": cfg.AutoBridgeOutbound,
			"rtp_ip":               cfg.RTPIP,
			"rtp_port_min":         cfg.RTPPortMin,
			"rtp_port_max":         cfg.RTPPortMax,
			"register_expires":     cfg.RegisterExpires,
			"yak_push_token":       cfg.YakPushToken,
			"yak_alert_token":      cfg.YakAlertToken,
			"yak_push_env":         cfg.YakPushEnv,
			"yak_push_encrypt":     cfg.YakPushEncrypt,
			"has_yak_push_secret":  cfg.YakPushSecret != "",
		},
		"status": status,
	}
}

func (s *Server) handleSIPGatewayReconnect(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	if s.sipGateway == nil {
		writeError(w, http.StatusServiceUnavailable, "sip_gateway_unavailable", "SIP gateway is not initialized")
		return
	}
	s.sipGateway.Reconnect()
	writeJSON(w, http.StatusAccepted, map[string]any{"data": map[string]any{"accepted": true}})
}

func (s *Server) handleSIPGatewayTestCall(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	if s.sipGateway == nil {
		writeError(w, http.StatusServiceUnavailable, "sip_gateway_unavailable", "SIP gateway is not initialized")
		return
	}
	if err := s.sipGateway.TestCall(r.Context()); err != nil {
		writeError(w, http.StatusConflict, "sip_gateway_test_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"data": map[string]any{"accepted": true}})
}

type serverSIPBackend struct {
	s *Server
}

type vowifiMediaWrapper struct {
	media vowifi.CallMedia
}

func (w vowifiMediaWrapper) ReadPCM(ctx context.Context) ([]int16, error) {
	return w.media.ReadPCM(ctx)
}

func (w vowifiMediaWrapper) WritePCM(samples []int16) error {
	return w.media.WritePCM(samples)
}

func (w vowifiMediaWrapper) Close() error {
	return nil
}

func (b *serverSIPBackend) ListDevices(ctx context.Context) []sipgateway.DeviceBrief {
	if b.s == nil || b.s.store == nil {
		return nil
	}
	configs, err := b.s.store.ListDevices(ctx)
	if err != nil {
		return nil
	}
	out := make([]sipgateway.DeviceBrief, 0, len(configs))
	for _, cfg := range configs {
		transport := b.s.callTransport(cfg.ID)
		online := transport == "vowifi"
		if !online {
			if _, _, present := b.s.physicalForConfig(cfg); present {
				online = true
			}
		}
		out = append(out, sipgateway.DeviceBrief{
			ID:           cfg.ID,
			Name:         firstNonEmpty(cfg.Name, cfg.ID),
			Online:       online,
			Transport:    transport,
			SIPExtension: cfg.SIPExtension(),
		})
	}
	return out
}

func (b *serverSIPBackend) AnswerIncoming(ctx context.Context, call sipgateway.IncomingCall) (string, sipgateway.CallMedia, error) {
	if b.s != nil && b.s.callAssistant != nil {
		b.s.callAssistant.CancelPending(call.DeviceID)
	}
	transport := call.Transport
	if transport == "" {
		transport = b.s.callTransport(call.DeviceID)
	}
	if transport == "vowifi" {
		controller, ok := b.s.vowifi.(VoWiFiCallController)
		if !ok {
			return "", nil, errors.New("VoWiFi voice call controller unavailable")
		}
		callID, err := resolveVoWiFiCallID(controller, call.DeviceID, call.CallID, "ringing")
		if err != nil {
			return "", nil, err
		}
		if _, err := controller.AnswerCall(ctx, call.DeviceID, callID); err != nil {
			return "", nil, err
		}
		media, err := b.OpenCallMedia(ctx, call.DeviceID, "vowifi", callID)
		if err != nil {
			return callID, nil, err
		}
		return callID, media, nil
	}

	cfg, err := b.s.store.Device(ctx, call.DeviceID)
	if err != nil {
		return "", nil, err
	}
	_, physicalID, present := b.s.physicalForConfig(cfg)
	if !present {
		return "", nil, errors.New("physical device is not connected")
	}
	_, _ = b.s.devices.ExecuteAT(ctx, physicalID, "AT+QPCMV=1,0")
	resp, err := b.s.devices.ExecuteAT(ctx, physicalID, "ATA")
	if err != nil {
		return "", nil, err
	}
	if !strings.EqualFold(strings.TrimSpace(resp.Final), "OK") {
		return "", nil, errors.New("modem rejected ATA")
	}
	media, err := b.OpenCallMedia(ctx, call.DeviceID, "cellular", "")
	if err != nil {
		return "", nil, err
	}
	return "", media, nil
}

func (b *serverSIPBackend) DialOutbound(ctx context.Context, deviceID, number string) (string, string, string, sipgateway.CallMedia, error) {
	cfg, err := b.s.store.Device(ctx, deviceID)
	if err != nil {
		return "", "", "", nil, err
	}
	label := firstNonEmpty(cfg.Name, cfg.ID)
	transport := b.s.callTransport(cfg.ID)

	if transport == "vowifi" {
		controller, ok := b.s.vowifi.(VoWiFiCallController)
		if !ok {
			return label, transport, "", nil, errors.New("VoWiFi voice call controller unavailable")
		}
		call, err := controller.DialCall(ctx, cfg.ID, number)
		if err != nil {
			return label, transport, "", nil, err
		}
		return label, transport, call.ID, nil, nil
	}

	_, physicalID, present := b.s.physicalForConfig(cfg)
	if !present {
		return label, transport, "", nil, errors.New("physical device is not connected")
	}
	_, _ = b.s.devices.ExecuteAT(ctx, physicalID, "AT+QPCMV=1,0")
	resp, err := b.s.devices.ExecuteAT(ctx, physicalID, "ATD"+number+";")
	if err != nil {
		return label, transport, "", nil, err
	}
	if !strings.EqualFold(strings.TrimSpace(resp.Final), "OK") {
		return label, transport, "", nil, errors.New("modem rejected ATD")
	}
	media, err := b.OpenCallMedia(ctx, cfg.ID, "cellular", "")
	if err != nil {
		return label, transport, "", nil, err
	}
	return label, transport, "", media, nil
}

func (b *serverSIPBackend) OpenCallMedia(ctx context.Context, deviceID, transport, callID string) (sipgateway.CallMedia, error) {
	if transport == "vowifi" {
		mediaCtrl, ok := b.s.vowifi.(VoWiFiCallMediaController)
		if !ok {
			return nil, errors.New("VoWiFi RTP media controller unavailable")
		}
		deadline := time.Now().Add(8 * time.Second)
		for {
			media, err := mediaCtrl.CallMedia(ctx, deviceID, callID)
			if err == nil {
				return vowifiMediaWrapper{media: media}, nil
			}
			if time.Now().After(deadline) {
				return nil, err
			}
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(250 * time.Millisecond):
			}
		}
	}

	cfg, err := b.s.store.Device(ctx, deviceID)
	if err != nil {
		return nil, err
	}
	_, physicalID, present := b.s.physicalForConfig(cfg)
	if !present {
		return nil, errors.New("physical device is not connected")
	}
	cellCtrl, ok := b.s.devices.(CellularCallMediaController)
	if !ok {
		return nil, errors.New("cellular USB PCM audio is not supported")
	}
	return cellCtrl.OpenCellularCallMedia(ctx, physicalID)
}

func (b *serverSIPBackend) HangupCall(ctx context.Context, deviceID, transport, callID string) error {
	if transport == "vowifi" {
		controller, ok := b.s.vowifi.(VoWiFiCallController)
		if !ok {
			return errors.New("VoWiFi call controller unavailable")
		}
		resolvedID, err := resolveVoWiFiCallID(controller, deviceID, callID, "")
		if err != nil {
			return err
		}
		return controller.HangupCall(ctx, deviceID, resolvedID)
	}
	cfg, err := b.s.store.Device(ctx, deviceID)
	if err != nil {
		return err
	}
	_, physicalID, present := b.s.physicalForConfig(cfg)
	if !present {
		return nil
	}
	resp, err := b.s.devices.ExecuteAT(ctx, physicalID, "AT+CHUP")
	if err != nil || !strings.EqualFold(strings.TrimSpace(resp.Final), "OK") {
		_, err = b.s.devices.ExecuteAT(ctx, physicalID, "ATH")
	}
	return err
}

func (b *serverSIPBackend) SendDTMF(ctx context.Context, deviceID, transport, callID string, digit byte) error {
	if transport == "vowifi" {
		mediaCtrl, ok := b.s.vowifi.(VoWiFiCallMediaController)
		if !ok {
			return nil
		}
		media, err := mediaCtrl.CallMedia(ctx, deviceID, callID)
		if err != nil {
			return err
		}
		pcm := sipgateway.GenerateDTMFPCM(digit, 160)
		if len(pcm) > 0 {
			return media.WritePCM(pcm)
		}
		return nil
	}
	cfg, err := b.s.store.Device(ctx, deviceID)
	if err != nil {
		return err
	}
	_, physicalID, present := b.s.physicalForConfig(cfg)
	if !present {
		return nil
	}
	_, err = b.s.devices.ExecuteAT(ctx, physicalID, `AT+VTS="`+string(digit)+`"`)
	return err
}

func (b *serverSIPBackend) SendSMS(ctx context.Context, deviceID, phone, body string) error {
	if b.s == nil {
		return errors.New("server unavailable")
	}
	return b.s.sendSMSDirect(ctx, deviceID, phone, body)
}

func (b *serverSIPBackend) IsCallAlive(ctx context.Context, deviceID, transport, callID string) (bool, string) {
	if transport == "vowifi" {
		controller, ok := b.s.vowifi.(VoWiFiCallController)
		if !ok {
			return false, ""
		}
		calls, err := controller.Calls(deviceID)
		if err != nil {
			return false, ""
		}
		for _, c := range calls {
			if (callID == "" || c.ID == callID) && c.State != "ended" && c.State != "failed" {
				return true, c.State
			}
		}
		return false, ""
	}

	cfg, err := b.s.store.Device(ctx, deviceID)
	if err != nil {
		return false, ""
	}
	_, physicalID, present := b.s.physicalForConfig(cfg)
	if !present {
		return false, ""
	}
	if !b.s.supportsCLCC(ctx, physicalID) {
		return true, "active"
	}
	resp, err := b.s.devices.ExecuteAT(ctx, physicalID, "AT+CLCC")
	if err != nil || !resp.OK() {
		return true, "active"
	}
	for _, c := range parseCLCC(resp) {
		if mode, _ := c["mode"].(int); mode == 0 {
			return true, "active"
		}
	}
	return false, ""
}

func (b *serverSIPBackend) StartBridgeRecord(ctx context.Context, deviceID, peerNumber, direction, transport string) (int64, sipgateway.Recorder, time.Time) {
	now := time.Now()
	if b.s == nil || b.s.store == nil {
		return 0, nil, now
	}
	cfg, err := b.s.store.Device(ctx, deviceID)
	if err != nil {
		return 0, nil, now
	}
	_, physicalID, _ := b.s.physicalForConfig(cfg)
	action := "dial"
	if direction == "inbound" {
		action = "answer"
	}
	recID := b.s.startCallRecord(ctx, cfg, physicalID, action, peerNumber, transport)
	if recID <= 0 {
		return 0, nil, now
	}
	if info, ok := b.s.getActiveCallRecord(deviceID); ok {
		now = info.StartedAt
	}
	rec, recErr := newWavCallRecorder(b.s.store.RecordingsDir(), recID)
	if recErr != nil {
		return recID, nil, now
	}
	return recID, rec, now
}

func (b *serverSIPBackend) FinishBridgeRecord(deviceID string, recordID int64, startedAt time.Time, recorder sipgateway.Recorder) {
	if b.s == nil || b.s.store == nil || recordID <= 0 {
		return
	}
	var filename string
	var totalBytes int64
	var recDur int
	if wavRec, ok := recorder.(*wavCallRecorder); ok && wavRec != nil {
		filename, totalBytes, recDur, _ = wavRec.Finish()
	}
	now := time.Now()
	dur := max(recDur, int(now.Sub(startedAt).Seconds()))
	ctxSave, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	_ = b.s.store.UpdateCallRecordFinish(ctxSave, recordID, "completed", now.Unix(), dur, filename, totalBytes)
	cancel()
	b.s.clearActiveCallRecord(deviceID, recordID)
}
