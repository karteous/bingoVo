package assistant

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"log/slog"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"vocat/internal/classify"
)

func TestEndpoint(t *testing.T) {
	// DefaultConfig now defaults to Gemini Live.
	gcfg := DefaultConfig()
	got, err := gcfg.Endpoint(classify.Config{})
	if err != nil || got != DefaultGeminiEndpoint {
		t.Fatalf("Gemini default Endpoint = %q, %v; want %q", got, err, DefaultGeminiEndpoint)
	}
	gcfg.URL = "wss://proxy.example.com"
	if got, err := gcfg.Endpoint(classify.Config{}); err != nil || !strings.HasPrefix(got, "wss://proxy.example.com/ws/") {
		t.Fatalf("Gemini proxy Endpoint = %q, %v", got, err)
	}

	cfg := Config{Provider: ProviderQwen, Model: DefaultQwenModel, Voice: DefaultQwenVoice}
	cfg.Normalize()
	llm := classify.Config{Provider: classify.ProviderOpenAI, BaseURL: "https://ws-abc.ap-southeast-1.maas.aliyuncs.com/compatible-mode/v1"}
	got, err = cfg.Endpoint(llm)
	want := "wss://ws-abc.ap-southeast-1.maas.aliyuncs.com/api-ws/v1/realtime?model=qwen3.8-omni-flash-realtime"
	if err != nil || got != want {
		t.Fatalf("Endpoint = %q, %v; want %q", got, err, want)
	}
	cfg.URL = "wss://example.com/rt?model=x"
	if got, _ := cfg.Endpoint(llm); got != "wss://example.com/rt?model=x" {
		t.Fatalf("explicit URL = %q", got)
	}
	qwenOnly := Config{Provider: ProviderQwen, Model: DefaultQwenModel}
	if _, err := qwenOnly.Endpoint(classify.Config{Provider: classify.ProviderAnthropic}); err == nil {
		t.Fatal("no error without a Bailian base URL")
	}
}

func sine(rate, freq int, d time.Duration, amp float64) []byte {
	n := int(float64(rate) * d.Seconds())
	out := make([]byte, 0, 2*n)
	for i := range n {
		v := int16(amp * math.Sin(2*math.Pi*float64(freq)*float64(i)/float64(rate)))
		out = append(out, byte(v), byte(uint16(v)>>8))
	}
	return out
}

func rms(pcm []byte) float64 {
	sum := 0.0
	for i := 0; i+1 < len(pcm); i += 2 {
		v := float64(int16(uint16(pcm[i]) | uint16(pcm[i+1])<<8))
		sum += v * v
	}
	return math.Sqrt(sum / float64(len(pcm)/2))
}

func TestDecimator(t *testing.T) {
	d := newDecimator(24000)
	var pass, stop []byte
	in := sine(24000, 1000, time.Second, 10000)
	for i := 0; i < len(in); i += 962 {
		pass = append(pass, d.process(in[i:min(i+962, len(in))])...)
	}
	if len(pass) < 15990 || len(pass) > 16000 {
		t.Fatalf("1 s at 24 kHz became %d bytes at 8 kHz", len(pass))
	}
	if r := rms(pass[1000:]); r < 6800 || r > 7300 {
		t.Fatalf("1 kHz rms = %.0f, want about 7071", r)
	}
	d = newDecimator(24000)
	stop = d.process(sine(24000, 6000, time.Second, 10000))
	if r := rms(stop[1000:]); r > 300 {
		t.Fatalf("6 kHz leaked with rms %.0f", r)
	}
	var u upsampler
	if got := len(u.process(make([]byte, 320))); got != 640 {
		t.Fatalf("upsampled 320 bytes to %d", got)
	}
}

func TestStretcher(t *testing.T) {
	in := sine(8000, 300, 500*time.Millisecond, 8000)
	s := newStretcher(1.2)
	out := s.process(in)
	out = append(out, s.flush()...)
	if len(out) == 0 || len(out) >= len(in) {
		t.Fatalf("stretched len = %d, in len = %d", len(out), len(in))
	}
}

type fakeLine struct {
	in   chan []byte
	done chan struct{}
	once sync.Once

	mu      sync.Mutex
	played  []byte
	flushes int
	hungUp  bool
	phases  []string
	errs    []string
	lines   []string
}

func newFakeLine() *fakeLine { return &fakeLine{in: make(chan []byte, 200), done: make(chan struct{})} }

func (l *fakeLine) Frames() <-chan []byte { return l.in }
func (l *fakeLine) Done() <-chan struct{} { return l.done }
func (l *fakeLine) Play(p []byte)         { l.mu.Lock(); l.played = append(l.played, p...); l.mu.Unlock() }
func (l *fakeLine) Flush()                { l.mu.Lock(); l.flushes++; l.mu.Unlock() }
func (l *fakeLine) EndSpeech()            {}
func (l *fakeLine) Queued() time.Duration { return 0 }
func (l *fakeLine) Hangup(context.Context) error {
	l.mu.Lock()
	l.hungUp = true
	l.mu.Unlock()
	l.once.Do(func() { close(l.done) })
	return nil
}
func (l *fakeLine) SetPhase(p string) { l.mu.Lock(); l.phases = append(l.phases, p); l.mu.Unlock() }
func (l *fakeLine) SetError(e string) { l.mu.Lock(); l.errs = append(l.errs, e); l.mu.Unlock() }
func (l *fakeLine) Transcript(role, text string, final bool) {
	if !final {
		return
	}
	l.mu.Lock()
	l.lines = append(l.lines, role+":"+text)
	l.mu.Unlock()
}

var fakeMu sync.Mutex

func fakeRealtime(t *testing.T, gotAuth *string, gotAudio *int, update *map[string]any) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*gotAuth = r.Header.Get("Authorization")
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer ws.CloseNow()
		ctx := r.Context()
		ws.SetReadLimit(1 << 22)
		send := func(e map[string]any) {
			data, _ := json.Marshal(e)
			_ = ws.Write(ctx, websocket.MessageText, data)
		}
		speak := func(text string, endCall bool) {
			send(map[string]any{"type": "response.created"})
			send(map[string]any{"type": "response.audio.delta", "delta": base64.StdEncoding.EncodeToString(sine(24000, 500, 300*time.Millisecond, 8000))})
			send(map[string]any{"type": "response.audio_transcript.delta", "delta": text})
			send(map[string]any{"type": "response.audio_transcript.done", "transcript": text})
			if endCall {
				send(map[string]any{"type": "response.function_call_arguments.done", "name": "end_call", "call_id": "call_1", "arguments": "{}"})
			}
			send(map[string]any{"type": "response.done", "response": map[string]any{"usage": map[string]any{"input_tokens": 10, "output_tokens": 5}}})
		}
		heard, hasInput := false, false
		for {
			_, data, err := ws.Read(ctx)
			if err != nil {
				return
			}
			var e map[string]any
			_ = json.Unmarshal(data, &e)
			switch e["type"] {
			case "session.update":
				fakeMu.Lock()
				*update = e
				fakeMu.Unlock()
				send(map[string]any{"type": "session.updated", "session": map[string]any{}})
			case "conversation.item.create":
				item := e["item"].(map[string]any)
				if item["type"] == "message" {
					content := item["content"].([]any)[0].(map[string]any)
					hasInput = content["type"] == "input_text" && content["text"] != ""
				}
			case "response.create":
				if !hasInput {
					send(map[string]any{"type": "error", "error": map[string]any{"code": "invalid_request_error", "message": "Cannot create response without input, history, or instructions"}})
					continue
				}
				speak("您好，我是机主的 AI 助理", false)
			case "input_audio_buffer.append":
				audio, _ := base64.StdEncoding.DecodeString(e["audio"].(string))
				fakeMu.Lock()
				*gotAudio += len(audio)
				enough := *gotAudio >= 32000
				fakeMu.Unlock()
				if enough && !heard {
					heard = true
					send(map[string]any{"type": "input_audio_buffer.speech_started"})
					send(map[string]any{"type": "conversation.item.input_audio_transcription.completed", "transcript": "我是快递，放门口可以吗"})
					speak("好的，我会转告机主，再见", true)
				}
			}
		}
	}))
}

func TestTalk(t *testing.T) {
	var auth string
	var audio int
	var update map[string]any
	srv := fakeRealtime(t, &auth, &audio, &update)
	defer srv.Close()
	line := newFakeLine()
	go func() {
		for range 60 {
			line.in <- make([]byte, 320)
		}
	}()
	cfg := DefaultConfig()
	cfg.Provider = ProviderQwen
	cfg.Model = DefaultQwenModel
	cfg.Voice = DefaultQwenVoice
	cfg.Instructions = "快递放门口"
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	ss, err := open(ctx, cfg, "ws"+strings.TrimPrefix(srv.URL, "http")+"/api-ws/v1/realtime?model=m", "sk-test")
	if err != nil {
		t.Fatal(err)
	}
	usage, err := talk(ctx, cfg, ss, line)
	if err != nil {
		t.Fatal(err)
	}
	fakeMu.Lock()
	defer fakeMu.Unlock()
	if auth != "Bearer sk-test" {
		t.Fatalf("Authorization = %q", auth)
	}
	session := update["session"].(map[string]any)
	output := session["audio"].(map[string]any)["output"].(map[string]any)
	if session["voice"] != cfg.Voice || output["voice"] != cfg.Voice {
		t.Fatalf("voice not sent both ways")
	}
	if audio < 32000 || audio%640 != 0 {
		t.Fatalf("sent %d bytes of 16 kHz audio", audio)
	}
	line.mu.Lock()
	defer line.mu.Unlock()
	if !line.hungUp {
		t.Fatal("did not hang up after end_call")
	}
	if len(line.played) < 9000 || len(line.played) > 9700 {
		t.Fatalf("played %d bytes", len(line.played))
	}
	if line.flushes != 1 {
		t.Fatalf("flushes = %d, want 1", line.flushes)
	}
	if usage.InputTokens != 20 || usage.OutputTokens != 10 {
		t.Fatalf("usage = %+v", usage)
	}
}

func TestSummarize(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{
				map[string]any{"message": map[string]string{"content": `{"caller":"顺丰快递员","purpose":"送快递","urgency":"中","callback":"不需要","category":"快递外卖","brief":"快递员送件"}`}},
			},
		})
	}))
	defer srv.Close()

	a := &Agent{Client: classify.NewClient(), Log: slog.Default()}
	llm := classify.Config{Provider: classify.ProviderOpenAI, BaseURL: srv.URL, Model: "qwen-plus", APIKey: "k"}
	sum := a.summarize(context.Background(), llm, "张先生", []TranscriptLine{
		{Role: RoleCaller, Text: "快递到了", Final: true},
	})
	if sum.Caller != "顺丰快递员" || sum.Category != "快递外卖" || sum.Urgency != "中" {
		t.Fatalf("unexpected summary: %+v", sum)
	}
}

func TestGeminiLiveSessionFlow(t *testing.T) {
	var setup map[string]any
	var audioBytes int
	var toolAck bool

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("key") != "gemini-test-key" || r.Header.Get("x-goog-api-key") != "gemini-test-key" {
			http.Error(w, "missing key", http.StatusUnauthorized)
			return
		}
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer ws.Close(websocket.StatusNormalClosure, "")
		ctx := r.Context()

		_, rawSetup, err := ws.Read(ctx)
		if err != nil {
			t.Error(err)
			return
		}
		_ = json.Unmarshal(rawSetup, &setup)
		// Gemini Live 经常以 Binary 帧发送 UTF-8 JSON
		_ = ws.Write(ctx, websocket.MessageBinary, []byte(`{"setupComplete":{}}`))

		sendJSON := func(v any) {
			b, _ := json.Marshal(v)
			_ = ws.Write(ctx, websocket.MessageBinary, b)
		}

		for {
			_, msg, err := ws.Read(ctx)
			if err != nil {
				return
			}
			var in map[string]any
			if json.Unmarshal(msg, &in) != nil {
				continue
			}
			if _, ok := in["clientContent"]; ok {
				pcm := base64.StdEncoding.EncodeToString(sine(24000, 500, 500*time.Millisecond, 5000))
				sendJSON(map[string]any{
					"serverContent": map[string]any{
						"modelTurn": map[string]any{
							"parts": []any{
								map[string]any{"inlineData": map[string]any{"mimeType": "audio/pcm;rate=24000", "data": pcm}},
							},
						},
						"outputTranscription": map[string]any{"text": "喂您好"},
						"turnComplete":        true,
					},
					"usageMetadata": map[string]any{"promptTokenCount": 12, "responseTokenCount": 8},
				})
			}
			if ri, ok := in["realtimeInput"].(map[string]any); ok {
				if audioObj, ok := ri["audio"].(map[string]any); ok {
					b, _ := base64.StdEncoding.DecodeString(audioObj["data"].(string))
					audioBytes += len(b)
					if audioBytes >= 32000 {
						sendJSON(map[string]any{
							"serverContent": map[string]any{
								"inputTranscription": map[string]any{"text": "快递到了"},
								"interrupted":        true,
							},
						})
						sendJSON(map[string]any{
							"toolCall": map[string]any{
								"functionCalls": []any{
									map[string]any{"id": "call_g1", "name": "end_call"},
								},
							},
						})
					}
				}
			}
			if tr, ok := in["toolResponse"].(map[string]any); ok {
				if list, ok := tr["functionResponses"].([]any); ok && len(list) == 1 {
					toolAck = true
				}
			}
		}
	}))
	defer srv.Close()

	cfg := DefaultConfig()
	cfg.SpeechRate = 1
	cfg.URL = "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws/google.ai.generativelanguage.v1beta.GenerativeService.BidiGenerateContent"
	ss, err := open(context.Background(), cfg, cfg.URL, "gemini-test-key")
	if err != nil {
		t.Fatalf("open gemini: %v", err)
	}

	line := newFakeLine()
	done := make(chan struct{})
	var usage Usage
	var talkErr error
	go func() {
		usage, talkErr = talk(context.Background(), cfg, ss, line)
		close(done)
	}()

	for range 50 {
		line.in <- make([]byte, 320)
		time.Sleep(5 * time.Millisecond)
	}

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("gemini talk did not finish")
	}
	if talkErr != nil {
		t.Fatalf("talk err = %v", talkErr)
	}

	sNode, _ := setup["setup"].(map[string]any)
	if sNode["model"] != "models/gemini-4-live" {
		t.Fatalf("setup model = %v, want models/gemini-4-live", sNode["model"])
	}
	if _, ok := sNode["realtimeInputConfig"].(map[string]any); !ok {
		t.Fatalf("expected realtimeInputConfig in gemini setup, got %#v", sNode["realtimeInputConfig"])
	}
	if !toolAck {
		t.Fatal("expected toolResponse for end_call")
	}
	line.mu.Lock()
	defer line.mu.Unlock()
	if !line.hungUp {
		t.Fatal("did not hang up after gemini end_call")
	}
	if line.flushes != 1 {
		t.Fatalf("flushes = %d, want 1", line.flushes)
	}
	if len(line.played) < 7000 {
		t.Fatalf("played %d bytes, expected >= 7000", len(line.played))
	}
	if usage.InputTokens != 12 || usage.OutputTokens != 8 {
		t.Fatalf("usage = %+v", usage)
	}
}

func TestParseAudioMimeType(t *testing.T) {
	cases := []struct {
		mime   string
		rate   int
		bigEnd bool
	}{
		{"", 24000, false},
		{"audio/pcm;rate=24000", 24000, false},
		{"audio/pcm;rate=16000", 16000, false},
		{"audio/L16;rate=24000", 24000, true},
		{"audio/l16;rate=16000;endian=little", 16000, false},
	}
	for _, tc := range cases {
		rate, bigEnd := parseAudioMimeType(tc.mime)
		if rate != tc.rate || bigEnd != tc.bigEnd {
			t.Fatalf("parseAudioMimeType(%q) = (%d, %v), want (%d, %v)", tc.mime, rate, bigEnd, tc.rate, tc.bigEnd)
		}
	}
}

func TestPreviewWAV(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer ws.Close(websocket.StatusNormalClosure, "")
		ctx := r.Context()

		if _, _, err := ws.Read(ctx); err != nil {
			return
		}
		_ = ws.Write(ctx, websocket.MessageText, []byte(`{"setupComplete":{}}`))

		if _, _, err := ws.Read(ctx); err != nil {
			return
		}
		pcm := base64.StdEncoding.EncodeToString(sine(24000, 440, 100*time.Millisecond, 4000))
		b, _ := json.Marshal(map[string]any{
			"serverContent": map[string]any{
				"modelTurn": map[string]any{
					"parts": []any{
						map[string]any{"inlineData": map[string]any{"mimeType": "audio/pcm;rate=24000", "data": pcm}},
					},
				},
				"turnComplete": true,
			},
		})
		_ = ws.Write(ctx, websocket.MessageText, b)
	}))
	defer srv.Close()

	cfg := DefaultConfig()
	cfg.URL = "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws/google.ai.generativelanguage.v1beta.GenerativeService.BidiGenerateContent"
	wav, err := Preview(context.Background(), cfg, cfg.URL, "gemini-test-key")
	if err != nil {
		t.Fatalf("Preview err = %v", err)
	}
	if len(wav) <= 44 || string(wav[0:4]) != "RIFF" || string(wav[8:12]) != "WAVE" {
		t.Fatalf("expected valid WAV header, got len=%d header=%q", len(wav), string(wav[:min(12, len(wav))]))
	}
}

type noteCaptureSession struct {
	*fakeLine
	notes []string
}

func (n *noteCaptureSession) DeviceID() string                                        { return "ec20" }
func (n *noteCaptureSession) RecordID() int64                                         { return 1 }
func (n *noteCaptureSession) Number() string                                          { return "10086" }
func (n *noteCaptureSession) Lines() []TranscriptLine                                 { return nil }
func (n *noteCaptureSession) Underruns() int                                          { return 0 }
func (n *noteCaptureSession) SaveNote(context.Context, string, string) error          { return nil }
func (n *noteCaptureSession) Note(_ context.Context, level, text string)              { n.notes = append(n.notes, level+":"+text) }

func TestNoteFlowNoFalseZeroSpeechWhenHeard(t *testing.T) {
	sess := &noteCaptureSession{fakeLine: newFakeLine()}
	a := &Agent{}
	a.noteFlow(context.Background(), sess, Usage{
		TalkSec:     12,
		CallerSec:   11,
		CallerLevel: 1104,
		SpeechTurns: 0,
		Heard:       1,
		Replies:     2,
	})
	if len(sess.notes) != 1 {
		t.Fatalf("expected 1 note, got %d", len(sess.notes))
	}
	if strings.Contains(sess.notes[0], "AI 一次也没听到对方开口") {
		t.Fatalf("unexpected false zero-speech warning: %s", sess.notes[0])
	}
	if !strings.HasPrefix(sess.notes[0], "info:") {
		t.Fatalf("expected info level when caller speech was heard, got %s", sess.notes[0])
	}
}
