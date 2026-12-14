package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"vocat/internal/store"
)

func TestSIPGatewaySettingsAPI(t *testing.T) {
	test := newSettingsAPITest(t)
	test.server.initSIPGateway()

	// Default GET returns disabled defaults without password.
	rec := test.request(t, http.MethodGet, "/api/settings/sip-gateway", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET status = %d, body = %s", rec.Code, rec.Body)
	}
	data, _ := decodeSettingsResponse(t, rec)["data"].(map[string]any)
	cfg, _ := data["config"].(map[string]any)
	if cfg["server"] != "sip.linphone.org" || cfg["network"] != "ipv6" || cfg["has_password"] != false {
		t.Fatalf("unexpected default config: %#v", cfg)
	}

	// Enabling without a password must fail.
	rec = test.request(t, http.MethodPut, "/api/settings/sip-gateway", `{
		"enabled": true,
		"server": "sip.linphone.org",
		"port": 5061,
		"transport": "tls",
		"network": "ipv6",
		"username": "vocat_gw",
		"target_uri": "me"
	}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("PUT without password status = %d, want 400, body = %s", rec.Code, rec.Body)
	}

	// Save disabled config with password; verify password is not echoed and TargetURI is normalized.
	rec = test.request(t, http.MethodPut, "/api/settings/sip-gateway", `{
		"enabled": false,
		"server": "sip.linphone.org",
		"port": 5061,
		"transport": "tls",
		"network": "ipv6",
		"username": "vocat_gw",
		"password": "secret-password",
		"target_uri": "me",
		"rtp_port_min": 10000,
		"rtp_port_max": 10100
	}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT save status = %d, body = %s", rec.Code, rec.Body)
	}
	data, _ = decodeSettingsResponse(t, rec)["data"].(map[string]any)
	cfg, _ = data["config"].(map[string]any)
	if cfg["has_password"] != true {
		t.Fatalf("expected has_password=true, got %#v", cfg["has_password"])
	}
	if _, leaked := cfg["password"]; leaked {
		t.Fatalf("password must never be returned in GET/PUT payload")
	}
	if cfg["target_uri"] != "sip:me@sip.linphone.org" {
		t.Fatalf("expected normalized target_uri, got %#v", cfg["target_uri"])
	}

	// Updating without password preserves existing password.
	rec = test.request(t, http.MethodPut, "/api/settings/sip-gateway", `{
		"enabled": false,
		"server": "sip.linphone.org",
		"port": 5061,
		"transport": "tls",
		"network": "ipv6",
		"username": "vocat_gw2",
		"target_uri": "sip:me@sip.linphone.org"
	}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT preserve password status = %d, body = %s", rec.Code, rec.Body)
	}
	data, _ = decodeSettingsResponse(t, rec)["data"].(map[string]any)
	cfg, _ = data["config"].(map[string]any)
	if cfg["has_password"] != true || cfg["username"] != "vocat_gw2" {
		t.Fatalf("expected preserved password and updated username, got %#v", cfg)
	}

	// Clearing password removes it.
	rec = test.request(t, http.MethodPut, "/api/settings/sip-gateway", `{
		"enabled": false,
		"server": "sip.linphone.org",
		"port": 5061,
		"transport": "tls",
		"network": "ipv6",
		"username": "vocat_gw2",
		"target_uri": "sip:me@sip.linphone.org",
		"clear_password": true
	}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT clear password status = %d, body = %s", rec.Code, rec.Body)
	}
	data, _ = decodeSettingsResponse(t, rec)["data"].(map[string]any)
	cfg, _ = data["config"].(map[string]any)
	if cfg["has_password"] != false {
		t.Fatalf("expected has_password=false after clear, got %#v", cfg["has_password"])
	}

	// Server mode with yak_alert_token persists and returns lowercased token.
	alertToken := "46B2CE7C465ED8CBAE27BDFF5180CA9CA321B2D29A5B245190EBFE0033AA731C"
	rec = test.request(t, http.MethodPut, "/api/settings/sip-gateway", `{
		"enabled": false,
		"mode": "server",
		"port": 15060,
		"username": "haus",
		"yak_alert_token": "`+alertToken+`"
	}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT yak_alert_token status = %d, body = %s", rec.Code, rec.Body)
	}
	data, _ = decodeSettingsResponse(t, rec)["data"].(map[string]any)
	cfg, _ = data["config"].(map[string]any)
	if cfg["yak_alert_token"] != "46b2ce7c465ed8cbae27bdff5180ca9ca321b2d29a5b245190ebfe0033aa731c" {
		t.Fatalf("unexpected yak_alert_token: %#v", cfg["yak_alert_token"])
	}
}

func TestDeviceSIPExtensionAPI(t *testing.T) {
	test := newSettingsAPITest(t)
	ctx := context.Background()

	deviceRequest := func(method, target, body string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, target, strings.NewReader(body))
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		rec := httptest.NewRecorder()
		if !test.server.routeDeviceAPI(rec, req) {
			t.Fatalf("routeDeviceAPI did not handle %s %s", method, target)
		}
		return rec
	}

	if err := test.server.store.UpsertDevice(ctx, store.Device{
		ID:            "dev1",
		Name:          "SIM1",
		DeviceType:    store.DeviceTypePCIeEC20EC25,
		DeviceBackend: "at",
		ESIMTransport: "at",
		Extra:         json.RawMessage(`{"custom_key":"keep-me"}`),
	}); err != nil {
		t.Fatalf("upsert dev1: %v", err)
	}
	if err := test.server.store.UpsertDevice(ctx, store.Device{
		ID:            "dev2",
		Name:          "SIM2",
		DeviceType:    store.DeviceTypePCIeEC20EC25,
		DeviceBackend: "at",
		ESIMTransport: "at",
	}); err != nil {
		t.Fatalf("upsert dev2: %v", err)
	}

	// 1. Save valid sip_extension and verify Extra custom_key is preserved.
	rec := deviceRequest(http.MethodPut, "/api/devices/dev1", `{"config":{"id":"dev1","name":"SIM1","sip_extension":"1001"}}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT dev1 status = %d, body = %s", rec.Code, rec.Body)
	}
	data, _ := decodeSettingsResponse(t, rec)["data"].(map[string]any)
	cfg, _ := data["config"].(map[string]any)
	if cfg["sip_extension"] != "1001" {
		t.Fatalf("expected sip_extension=1001, got %#v", cfg["sip_extension"])
	}
	stored, err := test.server.store.Device(ctx, "dev1")
	if err != nil {
		t.Fatalf("reload dev1: %v", err)
	}
	if stored.SIPExtension() != "1001" {
		t.Fatalf("stored SIPExtension = %q, want 1001", stored.SIPExtension())
	}
	var extraMap map[string]any
	if err := json.Unmarshal(stored.Extra, &extraMap); err != nil || extraMap["custom_key"] != "keep-me" {
		t.Fatalf("expected custom_key preserved in Extra, got %s", string(stored.Extra))
	}

	// 2. Invalid sip_extension -> 400 Bad Request.
	rec = deviceRequest(http.MethodPut, "/api/devices/dev2", `{"config":{"id":"dev2","name":"SIM2","sip_extension":"1002@bad"}}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid sip_extension, got %d body=%s", rec.Code, rec.Body)
	}

	// 3. Duplicate sip_extension -> 409 Conflict.
	rec = deviceRequest(http.MethodPut, "/api/devices/dev2", `{"config":{"id":"dev2","name":"SIM2","sip_extension":"1001"}}`)
	if rec.Code != http.StatusConflict {
		t.Fatalf("expected 409 for duplicate sip_extension, got %d body=%s", rec.Code, rec.Body)
	}

	// 4. Distinct sip_extension -> 200 OK.
	rec = deviceRequest(http.MethodPut, "/api/devices/dev2", `{"config":{"id":"dev2","name":"SIM2","sip_extension":"1002"}}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT dev2 status = %d, body = %s", rec.Code, rec.Body)
	}
}

func TestServerModeOptionalGlobalUsername(t *testing.T) {
	test := newSettingsAPITest(t)
	test.server.initSIPGateway()
	ctx := context.Background()

	// 1. Server mode enabled with empty username and no device extensions -> 400.
	rec := test.request(t, http.MethodPut, "/api/settings/sip-gateway", `{
		"enabled": true,
		"mode": "server",
		"port": 15060,
		"username": "",
		"password": "secret-password"
	}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 when neither global username nor device extension exists, got %d body=%s", rec.Code, rec.Body)
	}

	// 2. Add a device with sip_extension -> enabling server mode with empty global username succeeds.
	dev := store.Device{
		ID:            "dev1",
		Name:          "SIM1",
		DeviceType:    store.DeviceTypePCIeEC20EC25,
		DeviceBackend: "at",
		ESIMTransport: "at",
	}
	if err := dev.SetSIPExtension("1001"); err != nil {
		t.Fatalf("SetSIPExtension: %v", err)
	}
	if err := test.server.store.UpsertDevice(ctx, dev); err != nil {
		t.Fatalf("upsert dev1: %v", err)
	}

	rec = test.request(t, http.MethodPut, "/api/settings/sip-gateway", `{
		"enabled": true,
		"mode": "server",
		"port": 15060,
		"username": "",
		"password": "secret-password"
	}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 when device has sip_extension, got %d body=%s", rec.Code, rec.Body)
	}
}
