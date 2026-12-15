package server

import (
	"context"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/coder/websocket"

	"vocat/internal/device"
	"vocat/internal/store"
)

const maxCallMediaMessage = 16 << 10

type callMediaStream interface {
	ReadPCM(ctx context.Context) ([]int16, error)
	WritePCM(samples []int16) error
}

// CellularCallMediaController opens a USB PCM audio stream on a cellular modem.
type CellularCallMediaController interface {
	OpenCellularCallMedia(ctx context.Context, id string) (device.CallMediaSession, error)
}

// CellularCallAudioPreparer pre-configures cellular USB PCM audio before ATA/ATD.
type CellularCallAudioPreparer interface {
	PrepareCellularCallAudio(ctx context.Context, id string)
}

func (s *Server) prepareCellularCallAudio(ctx context.Context, physicalID string) {
	if s == nil || s.devices == nil || strings.TrimSpace(physicalID) == "" {
		return
	}
	if preparer, ok := s.devices.(CellularCallAudioPreparer); ok {
		preparer.PrepareCellularCallAudio(ctx, physicalID)
		return
	}
	_, _ = s.devices.ExecuteAT(ctx, physicalID, "AT+QPCMV=1,0")
}

// handleCallMedia upgrades an authenticated same-origin request to a binary
// PCM bridge. Each WebSocket message contains little-endian signed 16-bit,
// 8 kHz, mono samples.
func (s *Server) handleCallMedia(w http.ResponseWriter, r *http.Request, config store.Device) bool {
	if !requireMethod(w, r, http.MethodGet) {
		return true
	}
	transport := s.callTransport(config.ID)
	if s.callAssistant != nil && s.callAssistant.IsMediaInUse(config.ID) {
		writeError(w, http.StatusConflict, "call_media_in_use_by_assistant", "当前通话音频正由 AI 接听助手占用")
		return true
	}
	callID := strings.TrimSpace(r.URL.Query().Get("call_id"))
	if callID == "" || len(callID) > 256 {
		writeError(w, http.StatusBadRequest, "invalid_call_id", "call_id is required")
		return true
	}

	var media callMediaStream
	var closeMedia func()
	if transport == "vowifi" {
		controller, ok := s.vowifi.(VoWiFiCallMediaController)
		if !ok {
			writeError(w, http.StatusNotImplemented, "call_media_unavailable", "the active IMS session does not expose RTP media")
			return true
		}
		vowifiMedia, err := controller.CallMedia(r.Context(), config.ID, callID)
		if err != nil {
			writeError(w, http.StatusConflict, "call_media_unavailable", err.Error())
			return true
		}
		media = vowifiMedia
	} else {
		if s.sipGateway != nil {
			if st := s.sipGateway.Status(); st.ActiveCall != nil && st.ActiveCall.DeviceID == config.ID && st.ActiveCall.State == "active" {
				writeError(w, http.StatusConflict, "call_media_in_use_by_sip", "当前通话音频已由 SIP 网关接管")
				return true
			}
		}
		_, physicalID, present := s.physicalForConfig(config)
		if !present {
			writeError(w, http.StatusNotFound, "device_not_found", "physical device is not connected")
			return true
		}
		controller, ok := s.devices.(CellularCallMediaController)
		if !ok {
			writeError(w, http.StatusNotImplemented, "call_media_unavailable", "browser audio is not supported by this device controller")
			return true
		}
		cellMedia, err := controller.OpenCellularCallMedia(r.Context(), physicalID)
		if err != nil {
			writeError(w, http.StatusConflict, "call_media_unavailable", err.Error())
			return true
		}
		media = cellMedia
		closeMedia = func() { _ = cellMedia.Close() }
	}
	if closeMedia != nil {
		defer closeMedia()
	}
	connection, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		CompressionMode:    websocket.CompressionDisabled,
		InsecureSkipVerify: true,
	})
	if err != nil {
		s.logger.Warn("call media websocket accept failed", "device_id", config.ID, "call_id", callID, "error", err)
		return true
	}
	s.logger.Info("call media websocket connected", "device_id", config.ID, "call_id", callID, "transport", transport)
	connection.SetReadLimit(maxCallMediaMessage)
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	defer connection.Close(websocket.StatusNormalClosure, "call media closed")

	var recordID int64
	if rawRec := strings.TrimSpace(r.URL.Query().Get("record_id")); rawRec != "" {
		recordID, _ = strconv.ParseInt(rawRec, 10, 64)
	}
	startedAt := time.Now()
	if recordID <= 0 {
		if info, ok := s.getActiveCallRecord(config.ID); ok {
			recordID = info.RecordID
			startedAt = info.StartedAt
		}
	}
	if recordID <= 0 && s.store != nil {
		_, physicalID, _ := s.physicalForConfig(config)
		recordID = s.startCallRecord(r.Context(), config, physicalID, "answer", "", transport)
	}
	var recorder *wavCallRecorder
	if recordID > 0 && s.store != nil {
		if rec, recErr := newWavCallRecorder(s.store.RecordingsDir(), recordID); recErr != nil {
			s.logger.Warn("start call wav recorder failed", "device_id", config.ID, "record_id", recordID, "error", recErr)
		} else {
			recorder = rec
		}
	}
	defer func() {
		if recorder != nil && s.store != nil {
			filename, totalBytes, recDur, finishErr := recorder.Finish()
			if finishErr != nil {
				s.logger.Warn("finish call wav recorder failed", "device_id", config.ID, "record_id", recordID, "error", finishErr)
			}
			now := time.Now()
			dur := max(recDur, int(now.Sub(startedAt).Seconds()))
			ctxSave, cancelSave := context.WithTimeout(context.Background(), 3*time.Second)
			_ = s.store.UpdateCallRecordFinish(ctxSave, recordID, "completed", now.Unix(), dur, filename, totalBytes)
			cancelSave()
			s.clearActiveCallRecord(config.ID, recordID)
		}
	}()

	downlink := make(chan error, 1)
	go func() {
		defer cancel()
		loggedDownlink := false
		for {
			samples, readErr := media.ReadPCM(ctx)
			if readErr != nil {
				downlink <- readErr
				return
			}
			if recorder != nil {
				recorder.AddDownlink(samples)
			}
			payload := make([]byte, len(samples)*2)
			for index, sample := range samples {
				binary.LittleEndian.PutUint16(payload[index*2:], uint16(sample))
			}
			if !loggedDownlink {
				loggedDownlink = true
				previewLen := min(16, len(payload))
				s.logger.Info("call media downlink PCM active",
					"device_id", config.ID, "call_id", callID,
					"samples", len(samples), "preview_hex", hex.EncodeToString(payload[:previewLen]))
			}
			if writeErr := connection.Write(ctx, websocket.MessageBinary, payload); writeErr != nil {
				downlink <- writeErr
				return
			}
		}
	}()

	loggedUplink := false
	for {
		select {
		case err := <-downlink:
			if !errors.Is(err, context.Canceled) && !errors.Is(err, io.EOF) {
				s.logger.Debug("call media downlink closed", "device_id", config.ID, "call_id", callID, "error", err)
			}
			return true
		default:
		}
		messageType, payload, readErr := connection.Read(ctx)
		if readErr != nil {
			return true
		}
		if messageType != websocket.MessageBinary || len(payload) == 0 || len(payload)%2 != 0 {
			continue
		}
		if !loggedUplink {
			loggedUplink = true
			s.logger.Info("call media uplink PCM active", "device_id", config.ID, "call_id", callID, "bytes", len(payload))
		}
		samples := make([]int16, len(payload)/2)
		for index := range samples {
			samples[index] = int16(binary.LittleEndian.Uint16(payload[index*2:]))
		}
		if recorder != nil {
			recorder.AddUplink(samples)
		}
		if err := media.WritePCM(samples); err != nil {
			return true
		}
	}
}
