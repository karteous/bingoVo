package store

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"
)

// SMSClassifyLog records one classification attempt (by rule, LLM, or manual)
// for auditing and UI inspection.
type SMSClassifyLog struct {
	ID         int64
	MessageID  int64
	At         time.Time
	Source     string
	Category   string
	Rule       string
	Provider   string
	Model      string
	Endpoint   string
	System     string
	Prompt     string
	Reply      string
	Confidence float64
	LatencyMs  int64
	Error      string
	Sender     string
	Body       string
}

const maxClassifyLogs = 2000

// ListUnclassifiedSMS returns inbound messages that have not been categorised yet,
// skipping incomplete concatenated SMS segments.
func (s *Store) ListUnclassifiedSMS(ctx context.Context, limit int) ([]SMSMessage, error) {
	if limit <= 0 || limit > 200 {
		limit = 20
	}
	rows, err := s.db.QueryContext(ctx, smsMessageSelect+`
		WHERE direction IN ('inbound', 'received') AND category = ''
		ORDER BY id DESC
		LIMIT ?`, limit*3)
	if err != nil {
		return nil, fmt.Errorf("list unclassified SMS: %w", err)
	}
	defer rows.Close()

	values := make([]SMSMessage, 0, limit)
	for rows.Next() {
		msg, err := scanSMSMessage(rows)
		if err != nil {
			return nil, fmt.Errorf("scan unclassified SMS: %w", err)
		}
		if !ConcatSMSReadyToNotify(msg.MessageID, msg.Extra) {
			continue
		}
		values = append(values, msg)
		if len(values) >= limit {
			break
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate unclassified SMS: %w", err)
	}
	return values, nil
}

// SetSMSCategory updates a message's category and source.
func (s *Store) SetSMSCategory(ctx context.Context, id int64, category, source string, at time.Time) error {
	if at.IsZero() {
		at = time.Now().UTC()
	}
	result, err := s.db.ExecContext(ctx, `
		UPDATE sms_messages
		SET category = ?, category_source = ?, categorized_at = ?, updated_at = ?
		WHERE id = ?`,
		strings.TrimSpace(category), strings.TrimSpace(source), at.Unix(), time.Now().UTC().Unix(), id,
	)
	if err != nil {
		return fmt.Errorf("set SMS category: %w", err)
	}
	return requireAffected(result)
}

// ResetSMSCategories clears non-manual categories on inbound messages so they
// are re-evaluated by the classifier worker.
func (s *Store) ResetSMSCategories(ctx context.Context) (int, error) {
	result, err := s.db.ExecContext(ctx, `
		UPDATE sms_messages
		SET category = '', category_source = '', categorized_at = 0, updated_at = ?
		WHERE direction IN ('inbound', 'received') AND category_source <> 'manual'`,
		time.Now().UTC().Unix(),
	)
	if err != nil {
		return 0, fmt.Errorf("reset SMS categories: %w", err)
	}
	n, err := result.RowsAffected()
	if err != nil {
		return 0, err
	}
	return int(n), nil
}

// AddSMSClassifyLog inserts a classification attempt and trims logs beyond maxClassifyLogs.
func (s *Store) AddSMSClassifyLog(ctx context.Context, entry SMSClassifyLog) error {
	if entry.At.IsZero() {
		entry.At = time.Now().UTC()
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO sms_classify_logs (
			message_id, created_at, source, category, rule,
			provider, model, endpoint, system_prompt, user_prompt,
			reply, confidence, latency_ms, error
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		entry.MessageID, entry.At.Unix(), entry.Source, entry.Category, entry.Rule,
		entry.Provider, entry.Model, entry.Endpoint, entry.System, entry.Prompt,
		entry.Reply, entry.Confidence, entry.LatencyMs, entry.Error,
	)
	if err != nil {
		return fmt.Errorf("add SMS classify log: %w", err)
	}
	_, _ = s.db.ExecContext(ctx, `
		DELETE FROM sms_classify_logs
		WHERE id NOT IN (
			SELECT id FROM sms_classify_logs ORDER BY id DESC LIMIT ?
		)`, maxClassifyLogs)
	return nil
}

// ListMessageClassifyLogs returns classification attempts for a specific message.
func (s *Store) ListMessageClassifyLogs(ctx context.Context, messageID int64) ([]SMSClassifyLog, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT l.id, l.message_id, l.created_at, l.source, l.category, l.rule,
		       l.provider, l.model, l.endpoint, l.system_prompt, l.user_prompt,
		       l.reply, l.confidence, l.latency_ms, l.error,
		       COALESCE(m.peer, ''), COALESCE(m.body, '')
		FROM sms_classify_logs l
		LEFT JOIN sms_messages m ON m.id = l.message_id
		WHERE l.message_id = ?
		ORDER BY l.id DESC`, messageID)
	if err != nil {
		return nil, fmt.Errorf("list message classify logs: %w", err)
	}
	defer rows.Close()
	return scanClassifyLogs(rows)
}

// ListRecentClassifyLogs returns paginated classification logs with optional filtering.
func (s *Store) ListRecentClassifyLogs(ctx context.Context, source string, failedOnly bool, limit, offset int) ([]SMSClassifyLog, int, error) {
	if limit <= 0 || limit > 200 {
		limit = 30
	}
	if offset < 0 {
		offset = 0
	}
	var clauses []string
	var args []any
	if source = strings.TrimSpace(source); source != "" {
		clauses = append(clauses, `l.source = ?`)
		args = append(args, source)
	}
	if failedOnly {
		clauses = append(clauses, `l.error <> ''`)
	}
	where := ""
	if len(clauses) > 0 {
		where = " WHERE " + strings.Join(clauses, " AND ")
	}
	var total int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM sms_classify_logs l`+where, args...).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count classify logs: %w", err)
	}
	queryArgs := append(append([]any(nil), args...), limit, offset)
	rows, err := s.db.QueryContext(ctx, `
		SELECT l.id, l.message_id, l.created_at, l.source, l.category, l.rule,
		       l.provider, l.model, l.endpoint, l.system_prompt, l.user_prompt,
		       l.reply, l.confidence, l.latency_ms, l.error,
		       COALESCE(m.peer, ''), COALESCE(m.body, '')
		FROM sms_classify_logs l
		LEFT JOIN sms_messages m ON m.id = l.message_id`+where+`
		ORDER BY l.id DESC
		LIMIT ? OFFSET ?`, queryArgs...)
	if err != nil {
		return nil, 0, fmt.Errorf("list classify logs: %w", err)
	}
	defer rows.Close()
	items, err := scanClassifyLogs(rows)
	if err != nil {
		return nil, 0, err
	}
	return items, total, nil
}

func scanClassifyLogs(rows *sql.Rows) ([]SMSClassifyLog, error) {
	items := make([]SMSClassifyLog, 0)
	for rows.Next() {
		var item SMSClassifyLog
		var createdAt int64
		if err := rows.Scan(
			&item.ID, &item.MessageID, &createdAt, &item.Source, &item.Category, &item.Rule,
			&item.Provider, &item.Model, &item.Endpoint, &item.System, &item.Prompt,
			&item.Reply, &item.Confidence, &item.LatencyMs, &item.Error,
			&item.Sender, &item.Body,
		); err != nil {
			return nil, fmt.Errorf("scan classify log: %w", err)
		}
		item.At = time.Unix(createdAt, 0).UTC()
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return items, nil
}
