package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"vocat/internal/modem"
	"vocat/internal/phonebook"
	"vocat/internal/store"
	"vocat/internal/vowifi"
)

const maxCallDuration = 10 * time.Minute

func (s *Server) handleCalls(w http.ResponseWriter, r *http.Request, config store.Device, physicalID string) bool {
	if !requireMethod(w, r, http.MethodGet) {
		return true
	}
	transport := s.callTransport(config.ID)
	if transport == "vowifi" {
		controller, ok := s.vowifi.(VoWiFiCallController)
		if !ok {
			writeError(w, http.StatusNotImplemented, "vowifi_voice_unavailable", "the active VoWiFi IMS session does not expose voice-call signalling")
			return true
		}
		calls, err := controller.Calls(config.ID)
		if err != nil {
			writeError(w, http.StatusServiceUnavailable, "vowifi_call_failed", err.Error())
			return true
		}
		writeJSON(w, http.StatusOK, map[string]any{"data": map[string]any{
			"device_id": config.ID, "transport": transport, "calls": enrichCallsWithPhonebook(calls),
		}})
		return true
	}
	// Firmware without a call-list implementation answers AT+CLCC with a
	// vendor "command not recognized" error. Surface an explicit capability
	// answer instead of spending a control-channel round trip per request.
	if !s.supportsCLCC(r.Context(), physicalID) {
		writeError(w, http.StatusNotImplemented, "clcc_unsupported",
			"this modem firmware does not implement the call list query (AT+CLCC)")
		return true
	}
	response, err := s.devices.ExecuteAT(r.Context(), physicalID, "AT+CLCC")
	if err != nil {
		s.writeDeviceError(w, err)
		return true
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"data": map[string]any{
			"device_id": config.ID,
			"transport": transport,
			"calls":     parseCLCC(response),
			"raw":       response.Text(),
		},
	})
	return true
}

func (s *Server) handleCallAction(w http.ResponseWriter, r *http.Request, config store.Device, physicalID, action string) bool {
	if !requireMethod(w, r, http.MethodPost) {
		return true
	}
	command := ""
	duration := time.Duration(0)
	number := ""
	callID := ""
	switch action {
	case "dial":
		var request struct {
			Number          string `json:"number"`
			DurationSeconds int    `json:"duration_seconds"`
		}
		if err := s.decodeJSON(w, r, &request); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
			return true
		}
		number = strings.TrimSpace(request.Number)
		if !validDialNumber(number) {
			writeError(w, http.StatusBadRequest, "invalid_number", "phone number is invalid")
			return true
		}
		duration = time.Duration(request.DurationSeconds) * time.Second
		if duration < 0 || duration > maxCallDuration {
			writeError(w, http.StatusBadRequest, "invalid_duration", "duration_seconds must be 0 (no automatic hang-up) or between 1 and 600")
			return true
		}
		command = "ATD" + number + ";"
	case "answer":
		var request struct {
			CallID string `json:"call_id"`
			Number string `json:"number"`
		}
		if err := s.decodeJSON(w, r, &request); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
			return true
		}
		s.callAssistant.CancelPending(config.ID)
		if s.sipGateway != nil {
			s.sipGateway.PreemptRingingCall(config.ID)
		}
		callID = strings.TrimSpace(request.CallID)
		number = strings.TrimSpace(request.Number)
		command = "ATA"
	case "hangup":
		var request struct {
			CallID string `json:"call_id"`
		}
		if err := s.decodeJSON(w, r, &request); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
			return true
		}
		s.callAssistant.HangupIfActive(config.ID)
		callID = strings.TrimSpace(request.CallID)
		command = "ATH"
	case "dtmf":
		var request struct {
			Digit string `json:"digit"`
		}
		if err := s.decodeJSON(w, r, &request); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
			return true
		}
		digit := strings.ToUpper(strings.TrimSpace(request.Digit))
		if len(digit) != 1 || !strings.ContainsAny(digit, "0123456789*#ABCD") {
			writeError(w, http.StatusBadRequest, "invalid_digit", "digit must be one of 0-9, *, #, A-D")
			return true
		}
		number = digit
		command = `AT+VTS="` + digit + `"`
	default:
		writeError(w, http.StatusNotFound, "not_found", "call action not found")
		return true
	}

	transport := s.callTransport(config.ID)
	if transport == "vowifi" {
		controller, ok := s.vowifi.(VoWiFiCallController)
		if !ok {
			writeError(w, http.StatusNotImplemented, "vowifi_voice_unavailable", "the active VoWiFi IMS session does not expose voice-call signalling")
			return true
		}
		var result any
		var err error
		switch action {
		case "dial":
			result, err = controller.DialCall(r.Context(), config.ID, number)
		case "answer":
			callID, err = resolveVoWiFiCallID(controller, config.ID, callID, "ringing")
			if err == nil {
				result, err = controller.AnswerCall(r.Context(), config.ID, callID)
			}
		case "hangup":
			callID, err = resolveVoWiFiCallID(controller, config.ID, callID, "")
			if err == nil {
				err = controller.HangupCall(r.Context(), config.ID, callID)
			}
		case "dtmf":
			// In-band DTMF is injected directly via WebSocket PCM audio.
		}
		if err != nil {
			s.logger.Warn("VoWiFi call operation failed",
				"category", "call", "event", "call."+action,
				"device_id", config.ID, "number", number, "call_id", callID,
				"transport", transport, "raw_error", err,
			)
			writeError(w, http.StatusBadGateway, "vowifi_call_failed", err.Error())
			return true
		}
		if action == "dial" {
			if call, ok := result.(vowifi.Call); ok {
				callID = call.ID
			}
			if duration > 0 {
				go s.hangupVoWiFiAfter(config.ID, callID, duration)
			}
			if s.sipGateway != nil {
				s.sipGateway.MaybeBridgeOutboundCall(config.ID, firstNonEmpty(config.Name, config.ID), transport, callID, number)
			}
		}
		var recordID int64
		if action == "dial" || action == "answer" {
			if call, ok := result.(vowifi.Call); ok && number == "" {
				number = call.Number
			}
			recordID = s.startCallRecord(r.Context(), config, physicalID, action, number, transport)
		} else if action == "hangup" {
			s.finishCallRecordOnHangup(r.Context(), config.ID)
		}
		s.recordAudit(r.Context(), "admin", "call."+action, "device", config.ID, "success", transport)
		writeJSON(w, http.StatusAccepted, map[string]any{"data": map[string]any{
			"accepted": true, "action": action, "number": number, "call_id": callID,
			"record_id": recordID,
			"duration_seconds": int(duration / time.Second), "transport": transport, "call": result,
		}})
		return true
	}
	operationContext, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	var response modem.Response
	var err error
	if action == "dial" || action == "answer" {
		// Pre-enable Quectel USB NMEA PCM audio before establishing the call;
		// ignore errors on modems that do not implement AT+QPCMV.
		_, _ = s.devices.ExecuteAT(operationContext, physicalID, "AT+QPCMV=1,0")
	}
	if action == "hangup" {
		response, err = s.devices.ExecuteAT(operationContext, physicalID, "AT+CHUP")
		if err != nil || !strings.EqualFold(strings.TrimSpace(response.Final), "OK") {
			response, err = s.devices.ExecuteAT(operationContext, physicalID, "ATH")
		}
	} else {
		response, err = s.devices.ExecuteAT(operationContext, physicalID, command)
	}
	cancel()
	if err != nil {
		s.writeDeviceError(w, err)
		return true
	}
	if !strings.EqualFold(strings.TrimSpace(response.Final), "OK") {
		s.logger.Warn("cellular call operation rejected",
			"category", "call", "event", "call."+action,
			"device_id", config.ID, "number", number, "transport", transport,
			"modem_final", response.Final, "raw_response", response.Text(),
		)
		writeError(w, http.StatusBadGateway, "call_rejected", "modem did not accept the call action")
		return true
	}
	if action == "dial" {
		if duration > 0 {
			go s.hangupAfter(config.ID, physicalID, duration)
		}
		if s.sipGateway != nil {
			s.sipGateway.MaybeBridgeOutboundCall(config.ID, firstNonEmpty(config.Name, config.ID), transport, "", number)
		}
	}
	var recordID int64
	if action == "dial" || action == "answer" {
		recordID = s.startCallRecord(r.Context(), config, physicalID, action, number, transport)
	} else if action == "hangup" {
		s.finishCallRecordOnHangup(r.Context(), config.ID)
	}
	s.recordAudit(r.Context(), "admin", "call."+action, "device", config.ID, "success", transport)
	writeJSON(w, http.StatusAccepted, map[string]any{
		"data": map[string]any{
			"accepted": true, "action": action, "number": number,
			"record_id": recordID,
			"duration_seconds": int(duration / time.Second), "transport": transport,
		},
	})
	return true
}

func (s *Server) startCallRecord(ctx context.Context, config store.Device, physicalID, action, peerNumber, transport string) int64 {
	if s.store == nil {
		return 0
	}
	direction := "outbound"
	status := "dialing"
	if action == "answer" {
		direction = "inbound"
		status = "answered"
		if info, ok := s.getActiveCallRecord(config.ID); ok && time.Since(info.StartedAt) < 90*time.Second {
			_ = s.store.UpdateCallRecordStatus(ctx, info.RecordID, "answered", peerNumber)
			return info.RecordID
		}
	}
	localNumber := ""
	if s.devices != nil && physicalID != "" {
		if dev, err := s.devices.Get(physicalID); err == nil && dev.Snapshot != nil {
			localNumber = strings.TrimSpace(dev.Snapshot.Phone.Number)
			if dev.Snapshot.ICCID != "" {
				if policy, pErr := s.store.CardPolicy(ctx, dev.Snapshot.ICCID); pErr == nil && strings.TrimSpace(policy.CustomPhoneNumber) != "" {
					localNumber = strings.TrimSpace(policy.CustomPhoneNumber)
				}
			}
		}
	}
	if localNumber == "" && transport == "vowifi" && s.vowifi != nil {
		if state, err := s.vowifi.State(config.ID); err == nil {
			localNumber = strings.TrimSpace(state.PhoneNumber)
			if localNumber == "" && state.ICCID != "" {
				if policy, pErr := s.store.CardPolicy(ctx, state.ICCID); pErr == nil && strings.TrimSpace(policy.CustomPhoneNumber) != "" {
					localNumber = strings.TrimSpace(policy.CustomPhoneNumber)
				}
			}
		}
	}
	deviceName := strings.TrimSpace(config.Name)
	if deviceName == "" {
		deviceName = config.ID
	}
	now := time.Now()
	rec, err := s.store.InsertCallRecord(ctx, store.CallRecord{
		DeviceID:    config.ID,
		DeviceName:  deviceName,
		LocalNumber: localNumber,
		PeerNumber:  peerNumber,
		Direction:   direction,
		Transport:   transport,
		Status:      status,
		StartedAt:   now.Unix(),
	})
	if err != nil {
		s.logger.Warn("insert call record failed", "device_id", config.ID, "error", err)
		return 0
	}
	s.setActiveCallRecord(config.ID, rec.ID, now)
	return rec.ID
}

func (s *Server) finishCallRecordOnHangup(ctx context.Context, deviceID string) {
	if s.store == nil {
		return
	}
	info, ok := s.getActiveCallRecord(deviceID)
	if !ok {
		return
	}
	now := time.Now()
	if rec, err := s.store.GetCallRecord(ctx, info.RecordID); err == nil && rec.Status == "missed" && !rec.HasRecording {
		_ = s.store.UpdateCallRecordFinish(ctx, info.RecordID, "missed", now.Unix(), 0, "", 0)
		s.clearActiveCallRecord(deviceID, info.RecordID)
		return
	}
	dur := max(0, int(now.Sub(info.StartedAt).Seconds()))
	_ = s.store.UpdateCallRecordFinish(ctx, info.RecordID, "completed", now.Unix(), dur, "", 0)
	s.clearActiveCallRecord(deviceID, info.RecordID)
}

func resolveVoWiFiCallID(controller VoWiFiCallController, deviceID, id, requiredState string) (string, error) {
	if id != "" {
		return id, nil
	}
	calls, err := controller.Calls(deviceID)
	if err != nil {
		return "", err
	}
	for _, call := range calls {
		if call.State != "ended" && call.State != "failed" && (requiredState == "" || call.State == requiredState) {
			return call.ID, nil
		}
	}
	return "", errors.New("no matching active call")
}

func (s *Server) hangupVoWiFiAfter(deviceID, callID string, duration time.Duration) {
	timer := time.NewTimer(duration)
	defer timer.Stop()
	<-timer.C
	controller, ok := s.vowifi.(VoWiFiCallController)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := controller.HangupCall(ctx, deviceID, callID); err != nil {
		s.logger.Warn("automatic VoWiFi call hangup failed", "device_id", deviceID, "call_id", callID, "error", err)
	}
}

// supportsCLCC reports whether the device firmware implements AT+CLCC.
// Managers that resolve the chipset profile answer from it; controllers
// without the capability (tests, SIM readers) keep the historical polling
// behavior for every device.
//
// A controller that cannot take its device lock in time reports the
// capability as available: the caller then performs the ordinary AT command
// and sees the modem's own answer, which is no worse than the previous
// unconditional query.
func (s *Server) supportsCLCC(ctx context.Context, deviceID string) bool {
	if capability, ok := s.devices.(interface {
		SupportsCLCC(context.Context, string) (bool, error)
	}); ok {
		supported, err := capability.SupportsCLCC(ctx, deviceID)
		if err != nil {
			return true
		}
		return supported
	}
	return true
}

func (s *Server) callTransport(deviceID string) string {
	if s.vowifi != nil {
		// Enabled is only the desired card policy. Calls can use IMS only after
		// registration has actually completed; otherwise keep using the modem's
		// circuit-switched call path instead of routing into an unavailable IMS
		// session.
		if state, err := s.vowifi.State(deviceID); err == nil && state.IMSReady {
			return "vowifi"
		}
	}
	return "cellular"
}

func (s *Server) hangupAfter(deviceID, physicalID string, duration time.Duration) {
	timer := time.NewTimer(duration)
	defer timer.Stop()
	<-timer.C
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if _, err := s.devices.ExecuteAT(ctx, physicalID, "ATH"); err != nil {
		s.logger.Warn("automatic call hangup failed", "device_id", deviceID, "error", err)
	}
}

func validDialNumber(value string) bool {
	if len(value) < 2 || len(value) > 32 {
		return false
	}
	for index, character := range value {
		if character >= '0' && character <= '9' || (index == 0 && character == '+') || character == '*' || character == '#' {
			continue
		}
		return false
	}
	return true
}

func enrichCallsWithPhonebook(calls []vowifi.Call) []map[string]any {
	raw, err := json.Marshal(calls)
	if err != nil {
		return []map[string]any{}
	}
	var items []map[string]any
	if err := json.Unmarshal(raw, &items); err != nil {
		return []map[string]any{}
	}
	for _, item := range items {
		num, _ := item["number"].(string)
		if info, ok := phonebook.Lookup(num); ok {
			item["peer_info"] = info
		}
		phonebook.WarmOnlineAsync(num)
	}
	return items
}

func parseCLCC(response modem.Response) []map[string]any {
	result := make([]map[string]any, 0)
	for _, line := range response.Lines {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(strings.ToUpper(line), "+CLCC:") {
			continue
		}
		fields := strings.Split(strings.TrimSpace(strings.TrimPrefix(line, "+CLCC:")), ",")
		if len(fields) < 5 {
			continue
		}
		integer := func(index int) int {
			value, _ := strconv.Atoi(strings.TrimSpace(fields[index]))
			return value
		}
		call := map[string]any{
			"index": integer(0), "direction": integer(1), "state": integer(2),
			"mode": integer(3), "multiparty": integer(4), "raw": line,
		}
		if len(fields) > 5 {
			num := strings.Trim(strings.TrimSpace(fields[5]), `"`)
			call["number"] = num
			if info, ok := phonebook.Lookup(num); ok {
				call["peer_info"] = info
			}
			phonebook.WarmOnlineAsync(num)
		}
		result = append(result, call)
	}
	return result
}
