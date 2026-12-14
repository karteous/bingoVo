package classify

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"time"

	"vocat/internal/store"
)

// Category sources stored on messages.
const (
	SourceRule   = "rule"
	SourceLLM    = "llm"
	SourceManual = "manual"
)

const (
	batchSize       = 20
	idleInterval    = time.Minute
	minBackoff      = time.Minute
	maxBackoff      = 15 * time.Minute
	classifyTimeout = 15 * time.Second
)

// Worker classifies new inbound messages in the background.
type Worker struct {
	store  *store.Store
	config func(context.Context) (Config, error)
	client *Client
	log    *slog.Logger
	notify func()
	event  func(level, text string)

	wake chan struct{}

	mu        sync.Mutex
	status    WorkerStatus
	modelDown bool
}

// WorkerStatus is shown on the settings page.
type WorkerStatus struct {
	LastRun     time.Time `json:"last_run"`
	LastError   string    `json:"last_error"`
	LastErrorAt time.Time `json:"last_error_at"`
	Classified  int       `json:"classified"`
	ByModel     int       `json:"by_model"`
}

// NewWorker builds a background SMS classifier worker.
func NewWorker(st *store.Store, config func(context.Context) (Config, error), client *Client, log *slog.Logger, notify func(), event func(level, text string)) *Worker {
	return &Worker{
		store:  st,
		config: config,
		client: client,
		log:    log,
		notify: notify,
		event:  event,
		wake:   make(chan struct{}, 1),
	}
}

// Wake asks the worker to look for work immediately, e.g. after a new message or config change.
func (w *Worker) Wake() {
	select {
	case w.wake <- struct{}{}:
	default:
	}
}

// ModelUp reports whether the model answered the last request.
func (w *Worker) ModelUp() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return !w.modelDown
}

func (w *Worker) setModelDown(down bool) {
	w.mu.Lock()
	was := w.modelDown
	w.modelDown = down
	w.mu.Unlock()
	if was && !down && w.event != nil {
		w.event("info", "短信分类已恢复，大模型可以正常调用")
	}
}

// Status returns a snapshot of the worker's runtime statistics.
func (w *Worker) Status() WorkerStatus {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.status
}

// Run processes unclassified inbound messages until ctx is cancelled.
func (w *Worker) Run(ctx context.Context) {
	backoff := time.Duration(0)
	for ctx.Err() == nil {
		inserted := w.store.SMSInserted()
		n, err := w.batch(ctx)
		wait := idleInterval
		switch {
		case err != nil:
			backoff = min(max(backoff*2, minBackoff), maxBackoff)
			wait = backoff
		case n > 0:
			backoff = 0
			continue
		default:
			backoff = 0
		}
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-inserted:
			backoff = 0
		case <-w.wake:
			backoff = 0
		case <-timer.C:
		}
		timer.Stop()
	}
}

func (w *Worker) batch(ctx context.Context) (int, error) {
	cfg, err := w.config(ctx)
	if err != nil {
		return 0, w.fail(err)
	}
	pending, err := w.store.ListUnclassifiedSMS(ctx, batchSize)
	if err != nil {
		return 0, w.fail(err)
	}
	done, byModel, waiting := 0, 0, false
	defer func() {
		w.mu.Lock()
		w.status.LastRun = time.Now()
		w.status.Classified += done
		w.status.ByModel += byModel
		w.mu.Unlock()
		if done > 0 && w.notify != nil {
			w.notify()
		}
	}()
	for _, m := range pending {
		d, err := w.Classify(ctx, cfg, m)
		if errors.Is(err, ErrNoModel) {
			waiting = true
			continue
		}
		w.logDecision(ctx, m.ID, d, err)
		if d.Call != nil {
			w.setModelDown(err != nil)
		}
		if err != nil {
			return done, w.fail(err)
		}
		if err := w.store.SetSMSCategory(ctx, m.ID, d.Category, d.Source, time.Now()); err != nil {
			return done, w.fail(err)
		}
		done++
		if d.Source == SourceLLM {
			byModel++
		}
	}
	switch {
	case waiting:
		w.mu.Lock()
		w.status.LastError = ErrNoModel.Error()
		w.mu.Unlock()
	case done > 0:
		w.mu.Lock()
		w.status.LastError = ""
		w.mu.Unlock()
	}
	return done, nil
}

func (w *Worker) logDecision(ctx context.Context, messageID int64, d Decision, err error) {
	entry := DecisionLog(messageID, d)
	if err != nil {
		entry.Category = ""
		if entry.Error == "" {
			entry.Error = err.Error()
		}
	}
	if err := w.store.AddSMSClassifyLog(ctx, entry); err != nil && w.log != nil {
		w.log.Warn("record classification", "error", err)
	}
}

// DecisionLog turns a decision into a store log row.
func DecisionLog(messageID int64, d Decision) store.SMSClassifyLog {
	entry := store.SMSClassifyLog{
		MessageID: messageID,
		At:        time.Now().UTC(),
		Source:    d.Source,
		Category:  d.Category,
		Rule:      d.Rule,
	}
	if c := d.Call; c != nil {
		entry.Provider, entry.Model, entry.Endpoint = c.Provider, c.Model, c.Endpoint
		entry.System, entry.Prompt, entry.Reply = c.System, c.Prompt, c.Reply
		entry.Confidence, entry.LatencyMs, entry.Error = c.Confidence, c.Latency.Milliseconds(), c.Err
	}
	return entry
}

func (w *Worker) fail(err error) error {
	w.mu.Lock()
	repeated := w.status.LastError == err.Error()
	w.status.LastError, w.status.LastErrorAt = err.Error(), time.Now()
	down := w.modelDown
	w.mu.Unlock()
	if !repeated {
		if w.log != nil {
			w.log.Warn("classify messages", "error", err)
		}
		if w.event != nil {
			text := "短信分类失败：" + err.Error()
			if down {
				text += "。大模型恢复后会自动补上分类"
			}
			w.event("warn", text)
		}
	}
	return err
}

// Decision says how a message got its category.
type Decision struct {
	Category string
	Source   string
	Rule     string
	Call     *Call
}

// ErrNoModel means classification waits for a model to be configured.
var ErrNoModel = errors.New("大模型未启用或配置不完整，新短信会保持“待分类”，配置好后自动分类")

// Classify asks the model for the category of one message; only redacted text ever reaches it.
func (w *Worker) Classify(ctx context.Context, cfg Config, m store.SMSMessage) (Decision, error) {
	if strings.TrimSpace(m.Body) == "" {
		name := Other
		if !cfg.Has(name) && len(cfg.Categories) > 0 {
			name = cfg.Categories[len(cfg.Categories)-1].Name
		}
		return Decision{Category: name, Source: SourceRule, Rule: "空内容短信固定归类"}, nil
	}
	if !cfg.Ready() {
		return Decision{}, ErrNoModel
	}
	redacted, _ := Redact(m.Body)
	ctx, cancel := context.WithTimeout(ctx, classifyTimeout)
	defer cancel()
	result, call, err := w.client.Classify(ctx, cfg, RedactSender(m.Peer), redacted)
	return Decision{Category: result.Category, Source: SourceLLM, Call: &call}, err
}
