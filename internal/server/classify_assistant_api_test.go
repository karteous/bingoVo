package server

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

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
}

func itoa64(v int64) string {
	return string(bytes.TrimSpace(json.RawMessage(func() []byte {
		b, _ := json.Marshal(v)
		return b
	}())))
}
