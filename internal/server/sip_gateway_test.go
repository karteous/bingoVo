package server

import (
	"net/http"
	"testing"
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
