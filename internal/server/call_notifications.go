package server

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"vocat/internal/phonebook"
	"vocat/internal/sipgateway"
	"vocat/internal/store"
)

const (
	callDeduplicationWindow     = 60 * time.Second
	cellularCallMonitorInterval = 3 * time.Second
)

var (
	callDeduplicationMu  sync.Mutex
	callDeduplicationMap = make(map[string]time.Time)
)

type IncomingCallNotification struct {
	DeviceID    string
	DeviceName  string
	DeviceLabel string
	CallID      string
	Caller      string
	Called      string
	Time        time.Time
	Environment string
	Ringing     bool
}

func (value IncomingCallNotification) Title() string {
	return "收到来电"
}

func (value IncomingCallNotification) Text() string {
	envText := "VoWiFi"
	if value.Environment == "cellular" {
		envText = "基站直连"
	}
	lines := []string{
		"📞 收到来电",
		"设备  " + value.DeviceLabel,
		"来电号码  " + value.Caller,
	}
	if info, ok := lookupCallPeerForNotify(value.Caller); ok && (info.Tag != "" || info.Verdict != "") {
		label := info.Tag
		if (info.Risk == "harass" || info.Risk == "courier") && info.Verdict != "" {
			if label != "" && label != info.Verdict {
				label = info.Verdict + "（" + label + "）"
			} else {
				label = info.Verdict
			}
		}
		lines = append(lines, "号码识别  "+label)
	}
	lines = append(lines,
		"被呼号码  "+value.Called,
		"时间  "+value.Time.Local().Format("2006-01-02 15:04:05"),
		"网络  "+envText,
	)
	return strings.Join(lines, "\n")
}

func (value IncomingCallNotification) DetailText() string {
	lines := strings.Split(value.Text(), "\n")
	return strings.Join(lines[1:], "\n")
}

func lookupCallPeerForNotify(number string) (phonebook.Info, bool) {
	if strings.TrimSpace(number) == "" {
		return phonebook.Info{}, false
	}
	if phonebook.OnlineEnabled() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		return phonebook.LookupOnline(ctx, number, false)
	}
	return phonebook.Lookup(number)
}

func formatYakCallerDisplay(caller string) string {
	caller = strings.TrimSpace(caller)
	if caller == "" || caller == "未知号码" {
		return ""
	}
	info, ok := phonebook.Lookup(caller)
	if phonebook.OnlineEnabled() && (!ok || info.Source != "yellowpages") {
		wait := 1500 * time.Millisecond
		if configured := phonebook.OnlineTimeout(); configured > 0 && configured < wait {
			wait = configured
		}
		ctx, cancel := context.WithTimeout(context.Background(), wait)
		onlineInfo, onlineOK := phonebook.LookupOnline(ctx, caller, false)
		cancel()
		if onlineOK {
			info, ok = onlineInfo, true
		}
	}
	return formatPeerDisplayForYak(caller, info, ok)
}

func formatPeerDisplayForYak(peer string, info phonebook.Info, ok bool) string {
	if !ok {
		return ""
	}
	if name := strings.TrimSpace(info.Name); name != "" {
		if name == peer {
			return ""
		}
		return fmt.Sprintf("%s (%s)", name, peer)
	}
	if (info.Risk == "harass" || info.Risk == "courier") && strings.TrimSpace(info.Verdict) != "" {
		return fmt.Sprintf("%s (%s)", strings.TrimSpace(info.Verdict), peer)
	}
	if region := strings.TrimSpace(info.Region); region != "" && region != peer {
		return fmt.Sprintf("%s (%s)", region, peer)
	}
	if tag := strings.TrimSpace(info.Tag); tag != "" {
		if idx := strings.Index(tag, "·"); idx >= 0 {
			tag = strings.TrimSpace(tag[:idx])
		}
		if carrier := strings.TrimSpace(info.Carrier); carrier != "" && tag == carrier {
			tag = ""
		}
		if tag != "" && tag != peer {
			return fmt.Sprintf("%s (%s)", tag, peer)
		}
	}
	return ""
}

func shouldSuppressDuplicateCall(key string, now time.Time, window time.Duration) bool {
	callDeduplicationMu.Lock()
	defer callDeduplicationMu.Unlock()
	for k, t := range callDeduplicationMap {
		if now.Sub(t) > window*2 {
			delete(callDeduplicationMap, k)
		}
	}
	if lastTime, exists := callDeduplicationMap[key]; exists {
		if now.Sub(lastTime) < window {
			return true
		}
	}
	callDeduplicationMap[key] = now
	return false
}

func clearCallDeduplicationForDevice(deviceID string) {
	prefix := deviceID + ":"
	callDeduplicationMu.Lock()
	for k := range callDeduplicationMap {
		if strings.HasPrefix(k, prefix) {
			delete(callDeduplicationMap, k)
		}
	}
	callDeduplicationMu.Unlock()
}

// NotifyIncomingCall delivers an incoming call alert to all configured notification channels.
func (s *Server) NotifyIncomingCall(ctx context.Context, notification IncomingCallNotification) {
	if ctx == nil {
		ctx = context.Background()
	}
	caller := strings.TrimSpace(notification.Caller)
	if caller == "" {
		caller = "未知号码"
	}
	notification.Caller = caller

	called := strings.TrimSpace(notification.Called)
	if called == "" {
		called = "--"
	}
	notification.Called = called

	if notification.Time.IsZero() {
		notification.Time = time.Now().UTC()
	}
	if !notification.Ringing && s.hasActiveCallOnDevice(notification.DeviceID) {
		return
	}
	if s.logger != nil {
		s.logger.Info("incoming call detected",
			"category", "call",
			"event", "call.incoming",
			"device_id", notification.DeviceID,
			"caller", notification.Caller,
			"called", notification.Called,
			"transport", notification.Environment,
		)
	}

	dedupKey := fmt.Sprintf("%s:%s", notification.DeviceID, notification.Caller)
	if shouldSuppressDuplicateCall(dedupKey, notification.Time, callDeduplicationWindow) {
		if s.logger != nil {
			s.logger.Debug("suppressed duplicate incoming call notification", "category", "call", "device_id", notification.DeviceID, "caller", notification.Caller)
		}
		return
	}

	if notification.DeviceLabel == "" || notification.DeviceLabel == "--" {
		if s.store != nil {
			if configured, err := s.store.Device(ctx, notification.DeviceID); err == nil {
				notification.DeviceName = strings.TrimSpace(configured.Name)
				notification.DeviceLabel = firstNonEmpty(configured.Name, configured.ID, "--")
			} else {
				notification.DeviceLabel = firstNonEmpty(notification.DeviceID, "--")
			}
		} else {
			notification.DeviceLabel = firstNonEmpty(notification.DeviceID, "--")
		}
	}

	if notification.Caller != "" && notification.Caller != "未知号码" {
		phonebook.WarmOnlineAsync(notification.Caller)
	}

	var insertedRecordID int64
	if s.store != nil {
		localNum := notification.Called
		if localNum == "--" {
			localNum = ""
		}
		peerNum := notification.Caller
		if peerNum == "未知号码" {
			peerNum = ""
		}
		env := notification.Environment
		if env == "" {
			env = "cellular"
		}
		if rec, err := s.store.InsertCallRecord(ctx, store.CallRecord{
			DeviceID:    notification.DeviceID,
			DeviceName:  firstNonEmpty(notification.DeviceLabel, notification.DeviceName, notification.DeviceID),
			LocalNumber: localNum,
			PeerNumber:  peerNum,
			Direction:   "inbound",
			Transport:   env,
			Status:      "missed",
			StartedAt:   notification.Time.Unix(),
		}); err == nil {
			insertedRecordID = rec.ID
			s.setActiveCallRecord(notification.DeviceID, rec.ID, notification.Time)
		}
	}

	if notification.Ringing && s.callAssistant != nil {
		env := notification.Environment
		if env == "" {
			env = "cellular"
		}
		s.callAssistant.OnIncomingCall(
			notification.DeviceID,
			notification.DeviceLabel,
			notification.CallID,
			notification.Caller,
			env,
			insertedRecordID,
		)
	}

	if notification.Ringing && s.sipGateway != nil {
		env := notification.Environment
		if env == "" {
			env = "cellular"
		}
		s.sipGateway.HandleIncomingCall(sipgateway.IncomingCall{
			DeviceID:      notification.DeviceID,
			DeviceLabel:   notification.DeviceLabel,
			CallID:        notification.CallID,
			Caller:        notification.Caller,
			CallerDisplay: formatYakCallerDisplay(notification.Caller),
			Called:        notification.Called,
			Transport:     env,
		})
	}

	destCtx := s.notificationDestinationContext(ctx)
	for _, channel := range notificationChannels {
		setting, err := s.store.NotificationSetting(destCtx, channel)
		if errors.Is(err, store.ErrNotFound) || (err == nil && !setting.Enabled) {
			continue
		}
		if err != nil {
			if s.logger != nil {
				s.logger.Warn("read incoming call notification setting", "channel", channel, "error", err)
			}
			continue
		}
		var config map[string]any
		if err := json.Unmarshal(setting.Config, &config); err != nil {
			if s.logger != nil {
				s.logger.Warn("decode incoming call notification setting", "channel", channel, "error", err)
			}
			continue
		}
		if err := sendCallNotification(destCtx, channel, config, notification); err != nil {
			if s.logger != nil {
				s.logger.Warn("send incoming call notification", "category", "call", "channel", channel, "device_id", notification.DeviceID, "caller", notification.Caller, "raw_error", err)
			}
		}
	}
}

func (s *Server) hasActiveCallOnDevice(deviceID string) bool {
	if s == nil || strings.TrimSpace(deviceID) == "" {
		return false
	}
	if s.callAssistant != nil && s.callAssistant.IsMediaInUse(deviceID) {
		return true
	}
	if _, hasActive := s.getActiveCallRecord(deviceID); hasActive {
		return true
	}
	if s.sipGateway != nil {
		if st := s.sipGateway.Status(); st.ActiveCall != nil && st.ActiveCall.DeviceID == deviceID {
			return true
		}
	}
	return false
}

// sendCallNotification 按渠道发送来电信息，MeoW 与其他独立标题渠道复用 DetailText。
func sendCallNotification(ctx context.Context, channel string, config map[string]any, message IncomingCallNotification) error {
	if channel == "meow" {
		return sendMeowNotification(ctx, config, &message.DeviceID, message.Title(), message.DetailText())
	}
	if channel == "qqbot" {
		return sendQQBotNotification(ctx, config, &message.DeviceID, message.Title(), message.DetailText())
	}
	switch channel {
	case "telegram":
		return sendTelegramTextNotification(ctx, config, message.DeviceID, message.Text())
	case "bark":
		return sendBarkTextNotification(ctx, config, message.DeviceID, message.Title(), message.DetailText())
	case "email":
		return sendEmailTextNotification(ctx, config, message.DeviceID, message.Title()+" - "+message.DeviceLabel, message.Text())
	case "pushplus":
		return sendPushplusTextNotification(ctx, config, message.DeviceID, message.Title(), message.DetailText())
	case "webhook":
		return sendCallWebhookNotification(ctx, config, message)
	case "wecom":
		return sendWecomNotification(ctx, config, &message.DeviceID, wecomCallValues(message))
	case "lark":
		return sendLarkNotification(ctx, config, &message.DeviceID, larkCallValues(message))
	default:
		return fmt.Errorf("unsupported notification channel %q", channel)
	}
}

func renderCallWebhookTemplate(template string, message IncomingCallNotification) string {
	if strings.TrimSpace(template) == "" {
		return message.Text()
	}
	return strings.NewReplacer(
		"{{title}}", message.Title(),
		"{{text}}", message.Text(),
		"{{content}}", message.DetailText(),
		"{{event}}", "call.received",
		"{{timestamp}}", message.Time.UTC().Format(time.RFC3339),
		"{{time}}", message.Time.Local().Format("2006-01-02 15:04:05"),
		"{{number}}", message.Caller,
		"{{caller}}", message.Caller,
		"{{called}}", message.Called,
		"{{device_id}}", message.DeviceID,
		"{{device_name}}", message.DeviceName,
		"{{device_label}}", message.DeviceLabel,
		"{{environment}}", message.Environment,
	).Replace(template)
}

func sendCallWebhookNotification(ctx context.Context, config map[string]any, message IncomingCallNotification) error {
	if !notificationMatchesDevice(configStrings(config, "device_ids"), message.DeviceID) {
		return nil
	}
	template := configString(config, "text_template")
	var payload []byte
	if payloadTemplate := strings.TrimSpace(configString(config, "payload_template")); payloadTemplate != "" {
		var err error
		payload, err = renderWebhookPayload(payloadTemplate, webhookCallValues(template, message))
		if err != nil {
			return err
		}
	} else {
		rendered := renderCallWebhookTemplate(template, message)
		payload, _ = json.Marshal(map[string]any{
			"event":        "call.received",
			"message":      rendered,
			"timestamp":    message.Time.UTC().Format(time.RFC3339),
			"device_id":    message.DeviceID,
			"device_name":  message.DeviceName,
			"device_label": message.DeviceLabel,
			"caller":       message.Caller,
			"called":       message.Called,
			"environment":  message.Environment,
		})
	}
	timeout := durationMilliseconds(configInt(config, "timeout_ms"), 5*time.Second)
	client, err := restrictedHTTPClient(ctx, timeout, "")
	if err != nil {
		return err
	}
	retries := configInt(config, "retry_max")
	for _, destination := range configStrings(config, "urls") {
		parsed, err := validateOutboundURL(ctx, destination, false)
		if err != nil {
			return err
		}
		var sendErr error
		for attempt := 0; attempt <= retries; attempt++ {
			request, requestErr := http.NewRequestWithContext(ctx, http.MethodPost, parsed.String(), bytes.NewReader(payload))
			if requestErr != nil {
				return fmt.Errorf("create call webhook notification request: %w", requestErr)
			}
			for name, value := range configStringMap(config, "headers") {
				request.Header.Set(name, value)
			}
			request.Header.Set("Content-Type", "application/json")
			request.Header.Set("User-Agent", "vocat-call-notification/1")
			if secret := configString(config, "secret"); secret != "" {
				signature := hmac.New(sha256.New, []byte(secret))
				_, _ = signature.Write(payload)
				request.Header.Set("X-vocat-Signature", "sha256="+hex.EncodeToString(signature.Sum(nil)))
			}
			sendErr = performNotificationRequest(client, request, false)
			if sendErr == nil {
				break
			}
		}
		if sendErr != nil {
			return sendErr
		}
	}
	return nil
}

func wecomCallValues(message IncomingCallNotification) wecomTemplateValues {
	return wecomTemplateValues{
		"event":        "call.received",
		"title":        message.Title(),
		"message":      message.Text(),
		"timestamp":    message.Time.UTC().Format(time.RFC3339),
		"content":      message.DetailText(),
		"number":       message.Caller,
		"device_id":    message.DeviceID,
		"device_name":  message.DeviceName,
		"device_label": message.DeviceLabel,
		"time":         message.Time.Local().Format("2006-01-02 15:04:05"),
	}
}

func larkCallValues(message IncomingCallNotification) larkTemplateValues {
	return larkTemplateValues{
		"event":        "call.received",
		"title":        message.Title(),
		"message":      message.Text(),
		"timestamp":    message.Time.UTC().Format(time.RFC3339),
		"content":      message.DetailText(),
		"number":       message.Caller,
		"device_id":    message.DeviceID,
		"device_name":  message.DeviceName,
		"device_label": message.DeviceLabel,
		"time":         message.Time.Local().Format("2006-01-02 15:04:05"),
	}
}

// StartCellularCallMonitor scans physical modems for incoming calls in cellular mode.
func (s *Server) StartCellularCallMonitor(ctx context.Context) {
	if ctx == nil {
		ctx = context.Background()
	}
	ticker := time.NewTicker(cellularCallMonitorInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.pollCellularCalls(ctx)
		}
	}
}

func (s *Server) pollCellularCalls(ctx context.Context) {
	devices, err := s.store.ListDevices(ctx)
	if err != nil {
		return
	}
	for _, config := range devices {
		// Native 410 firmware and PC/SC USB SIM readers have no cellular AT
		// call interface. Their VoWiFi calls arrive through SIP; polling CLCC
		// before IMS registration only produces ERROR or ErrNoATPort and
		// poisons the device health state.
		normalizedType := store.NormalizeDeviceType(config.DeviceType)
		if normalizedType == store.DeviceTypeWiFi410 ||
			normalizedType == store.DeviceTypeUSBSIMReader ||
			strings.EqualFold(strings.TrimSpace(config.DeviceBackend), "pcsc") {
			continue
		}
		// If VoWiFi is active, incoming calls are handled directly by SIP INVITE in real time.
		if s.callTransport(config.ID) == "vowifi" {
			continue
		}
		entry, physicalID, present := s.physicalForConfig(config)
		if !present || entry.Candidate.HardwareKind == "pcsc" {
			continue
		}
		// The capability check runs under the same budget as the query it
		// guards: a device busy with a long operator scan must not stall the
		// polling of the devices that follow.
		pollCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
		if !s.supportsCLCC(pollCtx, physicalID) {
			cancel()
			// The firmware has no call-list implementation; polling would
			// burn a control-channel round trip every cycle. Call state only
			// arrives through the modem's own notifications.
			continue
		}
		response, err := s.devices.ExecuteAT(pollCtx, physicalID, "AT+CLCC")
		cancel()
		if err != nil || !response.OK() {
			continue
		}
		calls := parseCLCC(response)
		hasVoiceCall := false
		for _, call := range calls {
			if mode, _ := call["mode"].(int); mode == 0 {
				hasVoiceCall = true
			}
			if isIncomingVoiceCLCC(call) {
				caller, _ := call["number"].(string)
				if caller == "" {
					caller = "未知号码"
				}
				called := ""
				if entry.Snapshot != nil {
					called = entry.Snapshot.Phone.Number
				}
				state, _ := call["state"].(int)
				s.NotifyIncomingCall(ctx, IncomingCallNotification{
					DeviceID:    config.ID,
					DeviceName:  strings.TrimSpace(config.Name),
					DeviceLabel: firstNonEmpty(config.Name, config.ID, "--"),
					Caller:      caller,
					Called:      firstNonEmpty(called, "--"),
					Time:        time.Now().UTC(),
					Environment: "cellular",
					Ringing:     state == 4 || state == 5,
				})
			}
		}
		if !hasVoiceCall {
			s.ensureIdleCellularAudioPrepared(ctx, physicalID)
		}
	}
}

func (s *Server) ensureIdleCellularAudioPrepared(ctx context.Context, physicalID string) {
	if s == nil || s.devices == nil || strings.TrimSpace(physicalID) == "" {
		return
	}
	preparer, ok := s.devices.(CellularCallAudioPreparer)
	if !ok {
		return
	}
	s.preparedAudioMu.Lock()
	if s.preparedAudio == nil {
		s.preparedAudio = make(map[string]bool)
	}
	if s.preparedAudio[physicalID] {
		s.preparedAudioMu.Unlock()
		return
	}
	s.preparedAudio[physicalID] = true
	s.preparedAudioMu.Unlock()

	prepCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	preparer.PrepareCellularCallAudio(prepCtx, physicalID)
}

func isIncomingVoiceCLCC(call map[string]any) bool {
	direction, _ := call["direction"].(int)
	state, _ := call["state"].(int)
	mode, _ := call["mode"].(int)
	// direction 1 = incoming (Mobile Terminated)
	// mode 0 = voice; some modems also expose packet-data sessions as CLCC mode 1
	// state 4 = incoming/ringing, 5 = waiting, 0 = active, 3 = alerting
	return direction == 1 && mode == 0 && (state == 4 || state == 5 || state == 0 || state == 3)
}
