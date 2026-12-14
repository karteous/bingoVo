package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

type CallRecord struct {
	ID              int64  `json:"id"`
	DeviceID        string `json:"device_id"`
	DeviceName      string `json:"device_name"`
	LocalNumber     string `json:"local_number"`
	PeerNumber      string `json:"peer_number"`
	Direction       string `json:"direction"`
	Transport       string `json:"transport"`
	Status          string `json:"status"`
	StartedAt       int64  `json:"started_at"`
	EndedAt         int64  `json:"ended_at"`
	DurationSeconds int    `json:"duration_seconds"`
	RecordingFile   string `json:"recording_file"`
	RecordingBytes  int64  `json:"recording_bytes"`
	HasRecording    bool   `json:"has_recording"`
	HandledBy       string `json:"handled_by"`
	TranscriptJSON  string `json:"transcript_json,omitempty"`
	SummaryJSON     string `json:"summary_json,omitempty"`
}

const (
	CallHandledByHuman     = "human"
	CallHandledByAssistant = "assistant"
)

func (s *Store) InsertCallRecord(ctx context.Context, rec CallRecord) (CallRecord, error) {
	now := time.Now().Unix()
	if rec.StartedAt == 0 {
		rec.StartedAt = now
	}
	result, err := s.db.ExecContext(ctx, `
		INSERT INTO call_records (
			device_id, device_name, local_number, peer_number,
			direction, transport, status, started_at, ended_at,
			duration_seconds, recording_file, recording_bytes,
			handled_by, transcript_json, summary_json, created_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		rec.DeviceID, rec.DeviceName, rec.LocalNumber, rec.PeerNumber,
		rec.Direction, rec.Transport, rec.Status, rec.StartedAt, rec.EndedAt,
		rec.DurationSeconds, rec.RecordingFile, rec.RecordingBytes,
		rec.HandledBy, rec.TranscriptJSON, rec.SummaryJSON, now,
	)
	if err != nil {
		return CallRecord{}, err
	}
	id, err := result.LastInsertId()
	if err != nil {
		return CallRecord{}, err
	}
	rec.ID = id
	rec.HasRecording = rec.RecordingFile != "" && rec.RecordingBytes > 0
	return rec, nil
}

func (s *Store) UpdateCallRecordStatus(ctx context.Context, id int64, status string, peerNumber string) error {
	if peerNumber != "" {
		_, err := s.db.ExecContext(ctx, `
			UPDATE call_records
			SET status = ?, peer_number = CASE WHEN peer_number = '' THEN ? ELSE peer_number END
			WHERE id = ?`,
			status, peerNumber, id,
		)
		return err
	}
	_, err := s.db.ExecContext(ctx, `UPDATE call_records SET status = ? WHERE id = ?`, status, id)
	return err
}

func (s *Store) UpdateCallRecordFinish(
	ctx context.Context,
	id int64,
	status string,
	endedAt int64,
	durationSeconds int,
	recordingFile string,
	recordingBytes int64,
) error {
	if endedAt == 0 {
		endedAt = time.Now().Unix()
	}
	if recordingFile != "" {
		_, err := s.db.ExecContext(ctx, `
			UPDATE call_records
			SET status = ?, ended_at = ?, duration_seconds = CASE WHEN ? > duration_seconds THEN ? ELSE duration_seconds END,
			    recording_file = ?, recording_bytes = ?
			WHERE id = ?`,
			status, endedAt, durationSeconds, durationSeconds, recordingFile, recordingBytes, id,
		)
		return err
	}
	_, err := s.db.ExecContext(ctx, `
		UPDATE call_records
		SET status = ?, ended_at = ?, duration_seconds = CASE WHEN ? > duration_seconds THEN ? ELSE duration_seconds END
		WHERE id = ?`,
		status, endedAt, durationSeconds, durationSeconds, id,
	)
	return err
}

func (s *Store) ListCallRecords(ctx context.Context, deviceID string, limit int) ([]CallRecord, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	var rows *sql.Rows
	var err error
	if deviceID != "" {
		rows, err = s.db.QueryContext(ctx, `
			SELECT id, device_id, device_name, local_number, peer_number,
			       direction, transport, status, started_at, ended_at,
			       duration_seconds, recording_file, recording_bytes,
			       handled_by, transcript_json, summary_json
			FROM call_records
			WHERE device_id = ?
			ORDER BY started_at DESC, id DESC
			LIMIT ?`, deviceID, limit)
	} else {
		rows, err = s.db.QueryContext(ctx, `
			SELECT id, device_id, device_name, local_number, peer_number,
			       direction, transport, status, started_at, ended_at,
			       duration_seconds, recording_file, recording_bytes,
			       handled_by, transcript_json, summary_json
			FROM call_records
			ORDER BY started_at DESC, id DESC
			LIMIT ?`, limit)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	records := make([]CallRecord, 0)
	for rows.Next() {
		var rec CallRecord
		if err := rows.Scan(
			&rec.ID, &rec.DeviceID, &rec.DeviceName, &rec.LocalNumber, &rec.PeerNumber,
			&rec.Direction, &rec.Transport, &rec.Status, &rec.StartedAt, &rec.EndedAt,
			&rec.DurationSeconds, &rec.RecordingFile, &rec.RecordingBytes,
			&rec.HandledBy, &rec.TranscriptJSON, &rec.SummaryJSON,
		); err != nil {
			return nil, err
		}
		rec.HasRecording = rec.RecordingFile != "" && rec.RecordingBytes > 0
		records = append(records, rec)
	}
	return records, rows.Err()
}

func (s *Store) GetCallRecord(ctx context.Context, id int64) (CallRecord, error) {
	var rec CallRecord
	err := s.db.QueryRowContext(ctx, `
		SELECT id, device_id, device_name, local_number, peer_number,
		       direction, transport, status, started_at, ended_at,
		       duration_seconds, recording_file, recording_bytes,
		       handled_by, transcript_json, summary_json
		FROM call_records
		WHERE id = ?`, id,
	).Scan(
		&rec.ID, &rec.DeviceID, &rec.DeviceName, &rec.LocalNumber, &rec.PeerNumber,
		&rec.Direction, &rec.Transport, &rec.Status, &rec.StartedAt, &rec.EndedAt,
		&rec.DurationSeconds, &rec.RecordingFile, &rec.RecordingBytes,
		&rec.HandledBy, &rec.TranscriptJSON, &rec.SummaryJSON,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return CallRecord{}, ErrNotFound
	}
	if err != nil {
		return CallRecord{}, err
	}
	rec.HasRecording = rec.RecordingFile != "" && rec.RecordingBytes > 0
	return rec, nil
}

func (s *Store) DeleteCallRecord(ctx context.Context, id int64) error {
	result, err := s.db.ExecContext(ctx, `DELETE FROM call_records WHERE id = ?`, id)
	if err != nil {
		return err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) SetCallRecordHandler(ctx context.Context, id int64, handledBy string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE call_records SET handled_by = ? WHERE id = ?`, handledBy, id)
	return err
}

func (s *Store) SaveCallRecordNote(ctx context.Context, id int64, transcriptJSON, summaryJSON string) error {
	_, err := s.db.ExecContext(ctx, `
		UPDATE call_records
		SET transcript_json = ?, summary_json = ?
		WHERE id = ?`,
		transcriptJSON, summaryJSON, id,
	)
	return err
}

func (s *Store) CountAssistantCallsSince(ctx context.Context, peerNumber string, sinceUnix int64) (total int, fromNumber int, err error) {
	err = s.db.QueryRowContext(ctx, `
		SELECT COUNT(*),
		       COALESCE(SUM(CASE WHEN peer_number = ? THEN 1 ELSE 0 END), 0)
		FROM call_records
		WHERE handled_by = ? AND started_at >= ?`,
		peerNumber, CallHandledByAssistant, sinceUnix,
	).Scan(&total, &fromNumber)
	return total, fromNumber, err
}

func (s *Store) PruneOldCallRecordings(ctx context.Context, olderThanUnix int64) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, recording_file
		FROM call_records
		WHERE recording_file <> '' AND started_at < ?`, olderThanUnix)
	if err != nil {
		return nil, err
	}
	var ids []int64
	var files []string
	for rows.Next() {
		var id int64
		var file string
		if err := rows.Scan(&id, &file); err != nil {
			_ = rows.Close()
			return nil, err
		}
		ids = append(ids, id)
		files = append(files, file)
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for _, id := range ids {
		_, _ = s.db.ExecContext(ctx, `UPDATE call_records SET recording_file = '', recording_bytes = 0 WHERE id = ?`, id)
	}
	return files, nil
}
