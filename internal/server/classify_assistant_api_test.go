package server

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"math"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"vocat/internal/phonebook"
	"vocat/internal/store"
)

func TestClassifierAndAssistantAPI(t *testing.T) {
	app, authSvc, db := newBearerTestApplication(t)
	ctx := context.Background()
	created, err := authSvc.CreateAPIToken(ctx, "test-token", false, 0)
	if err != nil {
		t.Fatal(err)
	}
	secret := created.Token

	do := func(method, path string, body any) (int, map[string]any, string) {
		t.Helper()
		var reader io.Reader
		if body != nil {
			raw, err := json.Marshal(body)
			if err != nil {
				t.Fatal(err)
			}
			reader = bytes.NewReader(raw)
		}
		req, err := http.NewRequest(method, app.server.URL+path, reader)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+secret)
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := app.client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		rawBody, _ := io.ReadAll(resp.Body)
		var parsed map[string]any
		_ = json.Unmarshal(rawBody, &parsed)
		return resp.StatusCode, parsed, string(rawBody)
	}

	// 1. GET & PUT /api/settings/classifier (must mask key and reject unknown fields)
	code, _, raw := do(http.MethodPut, "/api/settings/classifier", map[string]any{"unknown_field": true})
	if code != http.StatusBadRequest {
		t.Fatalf("unknown field PUT classifier = %d (%s), want 400", code, raw)
	}

	code, parsed, raw := do(http.MethodPut, "/api/settings/classifier", map[string]any{
		"enabled":    true,
		"provider":   "openai",
		"base_url":   "https://dashscope.aliyuncs.com/compatible-mode/v1",
		"model":      "qwen-plus",
		"api_key":    "sk-secret-987654321",
		"categories": []map[string]string{{"name": "验证码", "description": "OTP"}, {"name": "其他", "description": "Other"}},
	})
	if code != http.StatusOK {
		t.Fatalf("PUT /api/settings/classifier = %d (%s)", code, raw)
	}
	if strings.Contains(raw, "sk-secret-987654321") {
		t.Fatalf("PUT classifier leaked api_key: %s", raw)
	}
	data := parsed["data"].(map[string]any)
	if data["has_api_key"] != true || data["api_key_hint"] != "••••4321" {
		t.Fatalf("unexpected classifier key hint: %#v", data)
	}

	// 2. POST /api/settings/classifier/preview (redaction only)
	code, parsed, raw = do(http.MethodPost, "/api/settings/classifier/preview", map[string]any{
		"sender":     "13812345678",
		"text":       "【测试银行】您的验证码是 654321，联系 13900001111",
		"call_model": false,
	})
	if code != http.StatusOK {
		t.Fatalf("POST preview = %d (%s)", code, raw)
	}
	pdata := parsed["data"].(map[string]any)
	if pdata["sender"] != "[个人手机号]" || pdata["code"] != "654321" || strings.Contains(pdata["text"].(string), "654321") {
		t.Fatalf("unexpected preview response: %#v", pdata)
	}

	// 3. PATCH /api/sms/messages/{id} & GET /api/sms/messages/{id}/classification
	saved, err := db.SaveSMSMessage(ctx, store.SMSMessage{
		DeviceID:  "dev1",
		Peer:      "10690000",
		Direction: "inbound",
		Body:      "【测试】您的验证码是 123456",
		Timestamp: time.Now().UTC(),
	})
	if err != nil {
		t.Fatal(err)
	}
	code, parsed, raw = do(http.MethodPatch, "/api/sms/messages/"+itoa64(saved.ID), map[string]any{"category": "验证码"})
	if code != http.StatusOK {
		t.Fatalf("PATCH sms = %d (%s)", code, raw)
	}
	mdata := parsed["data"].(map[string]any)
	if mdata["category"] != "验证码" || mdata["category_source"] != "manual" || mdata["verification_code"] != "123456" {
		t.Fatalf("unexpected patched sms: %#v", mdata)
	}

	code, parsed, raw = do(http.MethodGet, "/api/sms/messages/"+itoa64(saved.ID)+"/classification", nil)
	if code != http.StatusOK {
		t.Fatalf("GET classification = %d (%s)", code, raw)
	}
	if items := parsed["data"].(map[string]any)["items"].([]any); len(items) != 1 {
		t.Fatalf("classification logs len = %d, want 1", len(items))
	}

	// 4. POST /api/settings/classifier/reclassify preserves manual category
	code, parsed, raw = do(http.MethodPost, "/api/settings/classifier/reclassify", map[string]any{})
	if code != http.StatusOK {
		t.Fatalf("POST reclassify = %d (%s)", code, raw)
	}
	if affected := parsed["data"].(map[string]any)["affected"].(float64); affected != 0 {
		t.Fatalf("reclassify affected manual message: %v", affected)
	}

	// 5. GET & PUT /api/settings/assistant (Qwen backward compat + Gemini Live default)
	code, parsed, raw = do(http.MethodPut, "/api/settings/assistant", map[string]any{
		"provider":         "qwen",
		"enabled":          true,
		"ring_delay_sec":   10,
		"greeting":         "喂您好",
		"instructions":     "快递放门口",
		"model":            "qwen3.8-omni-flash-realtime",
		"voice":            "Tina",
		"max_duration_sec": 180,
		"url":              "",
		"owner_name":       "张先生",
		"style":            "warm",
		"disclose_ai":      false,
		"speech_rate":      1.1,
		"daily_limit":      20,
		"per_caller_max":   3,
		"max_turns":        12,
		"record":           "assistant",
		"keep_days":        90,
		"device_ids":       []string{"dev1"},
	})
	if code != http.StatusOK {
		t.Fatalf("PUT /api/settings/assistant (qwen) = %d (%s)", code, raw)
	}
	adata := parsed["data"].(map[string]any)
	if adata["has_shared_key"] != true || adata["problem"] != "" {
		t.Fatalf("unexpected assistant settings: %#v", adata)
	}
	if !strings.HasPrefix(adata["endpoint"].(string), "wss://dashscope.aliyuncs.com/api-ws/v1/realtime") {
		t.Fatalf("unexpected derived endpoint: %v", adata["endpoint"])
	}

	code, parsed, raw = do(http.MethodPut, "/api/settings/assistant", map[string]any{
		"provider":         "gemini",
		"enabled":          true,
		"ring_delay_sec":   10,
		"greeting":         "喂您好",
		"instructions":     "快递放门口",
		"model":            "gemini-4-live",
		"voice":            "Kore",
		"max_duration_sec": 180,
		"url":              "",
		"owner_name":       "张先生",
		"style":            "warm",
		"disclose_ai":      false,
		"speech_rate":      1.1,
		"daily_limit":      20,
		"per_caller_max":   3,
		"max_turns":        12,
		"record":           "assistant",
		"keep_days":        90,
		"device_ids":       []string{"dev1"},
		"api_key":          "AIza-test-gemini-key",
	})
	if code != http.StatusOK {
		t.Fatalf("PUT /api/settings/assistant (gemini) = %d (%s)", code, raw)
	}
	gdata := parsed["data"].(map[string]any)
	if gdata["provider"] != "gemini" || gdata["model"] != "gemini-4-live" || gdata["problem"] != "" {
		t.Fatalf("unexpected gemini assistant settings: %#v", gdata)
	}
	if !strings.Contains(gdata["endpoint"].(string), "BidiGenerateContent") {
		t.Fatalf("unexpected gemini endpoint: %v", gdata["endpoint"])
	}

	code, parsed, raw = do(http.MethodGet, "/api/assistant/status", nil)
	if code != http.StatusOK {
		t.Fatalf("GET /api/assistant/status = %d (%s)", code, raw)
	}
	if items := parsed["data"].(map[string]any)["items"].([]any); len(items) != 0 {
		t.Fatalf("expected empty active assistant items, got %v", items)
	}

	code, parsed, raw = do(http.MethodGet, "/api/phonebook/lookup?number=95588", nil)
	if code != http.StatusOK {
		t.Fatalf("GET /api/phonebook/lookup = %d (%s)", code, raw)
	}
	pbData := parsed["data"].(map[string]any)
	if pbData["matched"] != true {
		t.Fatalf("expected matched=true for 95588, got %#v", pbData)
	}
	infoMap := pbData["info"].(map[string]any)
	avatarURL, _ := infoMap["avatar_url"].(string)
	if !strings.HasPrefix(avatarURL, "/api/phonebook/logos/") {
		t.Fatalf("expected avatar_url for 95588, got %#v", infoMap)
	}

	reqLogo, _ := http.NewRequest(http.MethodGet, app.server.URL+avatarURL, nil)
	reqLogo.Header.Set("Authorization", "Bearer "+secret)
	respLogo, err := app.client.Do(reqLogo)
	if err != nil {
		t.Fatal(err)
	}
	respLogo.Body.Close()
	if respLogo.StatusCode != http.StatusOK || respLogo.Header.Get("Content-Type") != "image/png" {
		t.Fatalf("GET %s = %d content-type=%q", avatarURL, respLogo.StatusCode, respLogo.Header.Get("Content-Type"))
	}

	code, parsed, raw = do(http.MethodPut, "/api/settings/phonebook", map[string]any{
		"auto_update":    true,
		"interval_hours": 72,
		"mirror_url":     "https://ghfast.top",
	})
	if code != http.StatusOK {
		t.Fatalf("PUT /api/settings/phonebook = %d (%s)", code, raw)
	}
	pbs := parsed["data"].(map[string]any)
	if pbs["interval_hours"] != float64(72) || pbs["mirror_url"] != "https://ghfast.top" {
		t.Fatalf("unexpected phonebook settings: %#v", pbs)
	}
}

type fakeCellularMedia struct {
	mu      sync.Mutex
	reads   int
	maxRead int
	writes  [][]int16
}

func (f *fakeCellularMedia) ReadPCM(ctx context.Context) ([]int16, error) {
	f.mu.Lock()
	f.reads++
	n := f.reads
	f.mu.Unlock()
	if n > f.maxRead {
		return nil, io.EOF
	}
	time.Sleep(5 * time.Millisecond)
	frame := make([]int16, 320)
	for i := range frame {
		frame[i] = 100
	}
	return frame, nil
}

func (f *fakeCellularMedia) WritePCM(samples []int16) error {
	f.mu.Lock()
	cp := append([]int16(nil), samples...)
	f.writes = append(f.writes, cp)
	f.mu.Unlock()
	return nil
}

func TestCellularClockLockedUplink(t *testing.T) {
	media := &fakeCellularMedia{maxRead: 4}
	sess := newAssistantCallSession(nil, "dev1", "dev1", 0, "10086", "cellular", media, nil, nil, nil)
	if sess.status().Lines == nil {
		t.Fatal("expected non-nil status().Lines")
	}

	// Queue 40 ms of AI speech (320 samples = 640 bytes @ 8kHz)
	pcm := make([]byte, 640)
	for i := range 320 {
		pcm[i*2] = 0x10
		pcm[i*2+1] = 0x27 // 10000
	}
	sess.Play(pcm)
	sess.EndSpeech()

	// Run the real cellular media loop without dialing external LLM.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sess.wg.Add(1)
	go sess.runCellularMediaLoop(ctx, cancel)

	<-sess.done
	sess.wg.Wait()

	media.mu.Lock()
	defer media.mu.Unlock()
	// 4 clock-locked reads = 4 writes of 320 samples each (no upfront blind silence)
	if len(media.writes) != 4 {
		t.Fatalf("expected 4 writes, got %d", len(media.writes))
	}
	for i, w := range media.writes {
		if len(w) != 320 {
			t.Fatalf("write[%d] len = %d, want 320", i, len(w))
		}
	}
	// Check gain scaling (0.45 * 10000 = 4500) on non-faded tail sample of write[0]
	if got := media.writes[0][319]; got != 4500 {
		t.Fatalf("expected attenuated sample 4500, got %d", got)
	}
}

type delayedResumeCellularMedia struct {
	mu      sync.Mutex
	reads   int
	writes  [][]int16
}

func (f *delayedResumeCellularMedia) ReadPCM(ctx context.Context) ([]int16, error) {
	f.mu.Lock()
	f.reads++
	n := f.reads
	f.mu.Unlock()
	if n == 1 {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(150 * time.Millisecond):
		}
	}
	if n > 2 {
		return nil, io.EOF
	}
	time.Sleep(5 * time.Millisecond)
	frame := make([]int16, 320)
	for i := range frame {
		frame[i] = 100
	}
	return frame, nil
}

func (f *delayedResumeCellularMedia) WritePCM(samples []int16) error {
	f.mu.Lock()
	cp := append([]int16(nil), samples...)
	f.writes = append(f.writes, cp)
	f.mu.Unlock()
	return nil
}

func TestCellularMediaLoopPreservesUplinkUntilReadResumes(t *testing.T) {
	media := &delayedResumeCellularMedia{}
	sess := newAssistantCallSession(nil, "dev1", "dev1", 0, "10086", "cellular", media, nil, nil, nil)

	pcm := make([]byte, 640)
	for i := range 320 {
		pcm[i*2] = 0x10
		pcm[i*2+1] = 0x27 // 10000
	}
	sess.Play(pcm)
	sess.EndSpeech()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sess.wg.Add(1)
	go sess.runCellularMediaLoop(ctx, cancel)

	<-sess.done
	sess.wg.Wait()

	media.mu.Lock()
	defer media.mu.Unlock()
	if len(media.writes) != 2 {
		t.Fatalf("expected 2 writes after delayed ReadPCM resumes, got %d", len(media.writes))
	}
	if got := media.writes[0][319]; got != 4500 {
		t.Fatalf("expected AI speech preserved and played on first resumed frame (4500), got %d", got)
	}
}

type slowWriteCellularMedia struct {
	mu          sync.Mutex
	reads       int
	unblockTx   chan struct{}
	allReadDone chan struct{}
}

func (f *slowWriteCellularMedia) ReadPCM(ctx context.Context) ([]int16, error) {
	f.mu.Lock()
	f.reads++
	n := f.reads
	f.mu.Unlock()
	if n <= 5 {
		if n == 5 {
			defer close(f.allReadDone)
		}
		frame := make([]int16, 320)
		for i := range frame {
			frame[i] = int16(n * 100)
		}
		return frame, nil
	}
	select {
	case <-f.unblockTx:
		return nil, io.EOF
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (f *slowWriteCellularMedia) WritePCM([]int16) error {
	<-f.unblockTx
	return nil
}

func TestCellularMediaLoopReadNotBlockedByStalledWrite(t *testing.T) {
	media := &slowWriteCellularMedia{
		unblockTx:   make(chan struct{}),
		allReadDone: make(chan struct{}),
	}
	sess := newAssistantCallSession(nil, "dev1", "dev1", 0, "10086", "cellular", media, nil, nil, nil)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sess.wg.Add(1)
	go sess.runCellularMediaLoop(ctx, cancel)

	select {
	case <-media.allReadDone:
	case <-time.After(1 * time.Second):
		close(media.unblockTx)
		t.Fatal("ReadPCM was blocked by stalled WritePCM")
	}

	// Each 40 ms ReadPCM frame (320 samples) is sliced into two 20 ms frames for assistant.talk.
	deadline := time.Now().Add(500 * time.Millisecond)
	for len(sess.Frames()) < 10 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if got := len(sess.Frames()); got != 10 {
		close(media.unblockTx)
		t.Fatalf("expected all 10 caller frames (5x40ms) delivered despite stalled WritePCM, got %d", got)
	}

	close(media.unblockTx)
	<-sess.done
	sess.wg.Wait()
}

func TestFormatYakPeerDisplay(t *testing.T) {
	gotCall := formatYakCallerDisplay("95588")
	if !strings.Contains(gotCall, "中国工商银行") || !strings.Contains(gotCall, "(95588)") {
		t.Fatalf("formatYakCallerDisplay(95588) = %q, want 中国工商银行 and (95588)", gotCall)
	}

	gotSMS := formatYakSMSSenderDisplay("106834409230001", "【腾讯】您的验证码是1234")
	if gotSMS != "腾讯 (106834409230001)" {
		t.Fatalf("formatYakSMSSenderDisplay = %q, want %q", gotSMS, "腾讯 (106834409230001)")
	}

	gotHarass := formatPeerDisplayForYak("02112345678", phonebook.Info{
		Risk:    "harass",
		Verdict: "骚扰电话（房产中介）",
		Tag:     "上海 · 固话",
	}, true)
	if gotHarass != "骚扰电话（房产中介） (02112345678)" {
		t.Fatalf("formatPeerDisplayForYak harass = %q", gotHarass)
	}

	gotHighRisk := formatPeerDisplayForYak("02120381436", phonebook.Info{
		Name:   "高风险电话",
		Risk:   "harass",
		Region: "上海",
		Tag:    "上海 · 固话",
	}, true)
	if gotHighRisk != "高风险电话 (02120381436)" {
		t.Fatalf("formatPeerDisplayForYak high risk = %q", gotHighRisk)
	}

	gotRegion := formatPeerDisplayForYak("13106685767", phonebook.Info{
		Region:  "广东 佛山",
		Carrier: "中国联通",
		Tag:     "广东 佛山 · 中国联通",
	}, true)
	if gotRegion != "广东 佛山 (13106685767)" {
		t.Fatalf("formatPeerDisplayForYak region = %q", gotRegion)
	}

	gotTagOnly := formatPeerDisplayForYak("02166247189", phonebook.Info{
		Tag: "上海 · 固话",
	}, true)
	if gotTagOnly != "上海 (02166247189)" {
		t.Fatalf("formatPeerDisplayForYak tag without region = %q", gotTagOnly)
	}

	gotCarrierOnly := formatPeerDisplayForYak("13300000000", phonebook.Info{
		Carrier: "中国电信",
		Tag:     "中国电信",
	}, true)
	if gotCarrierOnly != "" {
		t.Fatalf("formatPeerDisplayForYak carrier-only = %q, want empty", gotCarrierOnly)
	}
}

func itoa64(v int64) string {
	return string(bytes.TrimSpace(json.RawMessage(func() []byte {
		b, _ := json.Marshal(v)
		return b
	}())))
}

func TestPCMHighPassFiltersPlosivePreservesSpeech(t *testing.T) {
	const sr = 8000.0
	const n = 1600 // 200 ms

	low := make([]int16, n)
	speech := make([]int16, n)
	for i := range n {
		low[i] = int16(10000 * math.Sin(2*math.Pi*25*float64(i)/sr))
		speech[i] = int16(10000 * math.Sin(2*math.Pi*1000*float64(i)/sr))
	}

	var f1 pcmHighPass
	outLow := f1.process(low)
	var f2 pcmHighPass
	outSpeech := f2.process(speech)

	peakAfter := func(s []int16) int {
		peak := 0
		for _, v := range s[n/2:] {
			if v < 0 {
				v = -v
			}
			if int(v) > peak {
				peak = int(v)
			}
		}
		return peak
	}

	lowPeak := peakAfter(outLow)
	speechPeak := peakAfter(outSpeech)
	if lowPeak > 3000 {
		t.Fatalf("expected 25 Hz plosive attenuated below 3000, got %d", lowPeak)
	}
	if speechPeak < 8500 {
		t.Fatalf("expected 1000 Hz speech preserved above 8500, got %d", speechPeak)
	}
}

func TestSoftLimitPCM16CompressesSpikesCleanly(t *testing.T) {
	in := []int16{1000, -5000, 8000, 11000, -14000, 30000, -30000}
	out := softLimitPCM16(in, 8000, 12000)
	want := []int16{1000, -5000, 8000, 9000, -10000, 12000, -12000}
	for i := range want {
		if out[i] != want[i] {
			t.Fatalf("out[%d] = %d, want %d", i, out[i], want[i])
		}
	}
}
