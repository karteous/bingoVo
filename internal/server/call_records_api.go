package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"vocat/internal/phonebook"
	"vocat/internal/store"
)

func enrichCallRecordsWithPhonebook(records []store.CallRecord) []map[string]any {
	raw, err := json.Marshal(records)
	if err != nil {
		return []map[string]any{}
	}
	var items []map[string]any
	if err := json.Unmarshal(raw, &items); err != nil {
		return []map[string]any{}
	}
	for _, item := range items {
		num, _ := item["peer_number"].(string)
		if info, ok := phonebook.Lookup(num); ok {
			item["peer_info"] = info
		}
	}
	return items
}

func (s *Server) routeCallRecordsAPI(w http.ResponseWriter, r *http.Request, cleanPath string) bool {
	if cleanPath != "call-records" && !strings.HasPrefix(cleanPath, "call-records/") {
		return false
	}
	segments := splitAPIPath(cleanPath)
	if len(segments) == 1 {
		if !requireMethod(w, r, http.MethodGet) {
			return true
		}
		deviceID := strings.TrimSpace(r.URL.Query().Get("device_id"))
		limit, _ := strconv.Atoi(strings.TrimSpace(r.URL.Query().Get("limit")))
		records, err := s.store.ListCallRecords(r.Context(), deviceID, limit)
		if err != nil {
			s.logger.Error("list call records", "error", err)
			writeError(w, http.StatusInternalServerError, "internal_error", "failed to list call records")
			return true
		}
		writeJSON(w, http.StatusOK, map[string]any{"data": map[string]any{"records": enrichCallRecordsWithPhonebook(records)}})
		return true
	}

	id, err := strconv.ParseInt(segments[1], 10, 64)
	if err != nil || id <= 0 {
		writeError(w, http.StatusBadRequest, "invalid_request", "invalid call record id")
		return true
	}

	if len(segments) == 2 {
		if !requireMethod(w, r, http.MethodDelete) {
			return true
		}
		rec, err := s.store.GetCallRecord(r.Context(), id)
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "not_found", "call record not found")
			return true
		}
		if err != nil {
			s.logger.Error("get call record for delete", "id", id, "error", err)
			writeError(w, http.StatusInternalServerError, "internal_error", "failed to delete call record")
			return true
		}
		if rec.RecordingFile != "" && filepath.Base(rec.RecordingFile) == rec.RecordingFile {
			_ = os.Remove(filepath.Join(s.store.RecordingsDir(), rec.RecordingFile))
		}
		if err := s.store.DeleteCallRecord(r.Context(), id); err != nil {
			s.logger.Error("delete call record", "id", id, "error", err)
			writeError(w, http.StatusInternalServerError, "internal_error", "failed to delete call record")
			return true
		}
		writeJSON(w, http.StatusOK, map[string]any{"data": map[string]any{"deleted": true}})
		return true
	}

	if len(segments) == 3 && segments[2] == "recording" {
		if !requireMethod(w, r, http.MethodGet) {
			return true
		}
		rec, err := s.store.GetCallRecord(r.Context(), id)
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "not_found", "call record not found")
			return true
		}
		if err != nil {
			s.logger.Error("get call record for audio", "id", id, "error", err)
			writeError(w, http.StatusInternalServerError, "internal_error", "failed to read call recording")
			return true
		}
		if rec.RecordingFile == "" || filepath.Base(rec.RecordingFile) != rec.RecordingFile {
			writeError(w, http.StatusNotFound, "not_found", "recording not found")
			return true
		}
		fullPath := filepath.Join(s.store.RecordingsDir(), rec.RecordingFile)
		file, err := os.Open(fullPath)
		if err != nil {
			if os.IsNotExist(err) {
				writeError(w, http.StatusNotFound, "not_found", "recording file missing")
				return true
			}
			s.logger.Error("open call recording", "id", id, "error", err)
			writeError(w, http.StatusInternalServerError, "internal_error", "failed to open call recording")
			return true
		}
		defer file.Close()

		info, err := file.Stat()
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal_error", "failed to stat call recording")
			return true
		}
		w.Header().Set("Content-Type", "audio/wav")
		if r.URL.Query().Get("download") == "1" {
			w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="call-%d.wav"`, rec.ID))
		}
		modTime := info.ModTime()
		if modTime.IsZero() {
			modTime = time.Unix(rec.StartedAt, 0)
		}
		http.ServeContent(w, r, rec.RecordingFile, modTime, file)
		return true
	}

	return false
}
