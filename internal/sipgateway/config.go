package sipgateway

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/mail"
	"strings"
	"time"

	"vocat/internal/store"
)

const (
	ConfigSettingKey        = "sip_gateway.config"
	PasswordSettingKey      = "sip_gateway.password"
	YakPushSecretSettingKey = "sip_gateway.yak_push_secret"

	DefaultServer          = "sip.linphone.org"
	DefaultPort            = 5061
	DefaultServerPort      = 5060
	DefaultTransport       = "tls"
	DefaultNetwork         = "ipv6"
	DefaultRegisterExpires = 300

	ModeClient = "client"
	ModeServer = "server"
)

// Config holds the persistent SIP gateway client settings.
// Password is stored separately with store.AppSetting.Sensitive = true
// and is intentionally omitted from JSON serialization.
type Config struct {
	Enabled            bool     `json:"enabled"`
	Mode               string   `json:"mode"` // client, server
	ListenAddress      string   `json:"listen_address"`
	Server             string   `json:"server"`
	Port               int      `json:"port"`
	Transport          string   `json:"transport"`
	Network            string   `json:"network"`
	Domain             string   `json:"domain"`
	Username           string   `json:"username"`
	AuthUsername       string   `json:"auth_username"`
	Password           string   `json:"-"`
	TargetURI          string   `json:"target_uri"`
	AllowedCallers     []string `json:"allowed_callers"`
	DefaultDeviceID    string   `json:"default_device_id"`
	DeviceIDs          []string `json:"device_ids"`
	AutoBridgeOutbound bool     `json:"auto_bridge_outbound"`
	RTPIP              string   `json:"rtp_ip"`
	RTPPortMin         int      `json:"rtp_port_min"`
	RTPPortMax         int      `json:"rtp_port_max"`
	RegisterExpires    int      `json:"register_expires"`
	YakPushToken       string   `json:"yak_push_token"`
	YakAlertToken      string   `json:"yak_alert_token"`
	YakPushSecret      string   `json:"-"`
	YakPushEnv         string   `json:"yak_push_env"`
	YakPushEncrypt     bool     `json:"yak_push_encrypt"`
}

// ActiveCallStatus describes the active SIP-bridged call if any.
type ActiveCallStatus struct {
	DeviceID    string    `json:"device_id"`
	DeviceLabel string    `json:"device_label"`
	PeerNumber  string    `json:"peer_number"`
	Direction   string    `json:"direction"`
	Transport   string    `json:"transport"`
	State       string    `json:"state"`
	StartedAt   time.Time `json:"started_at"`
}

// Status is a read-only runtime snapshot of the SIP gateway.
type Status struct {
	Enabled           bool              `json:"enabled"`
	State             string            `json:"state"` // disabled, connecting, registered, error
	LastError         string            `json:"last_error,omitempty"`
	RegisteredAt      *time.Time        `json:"registered_at,omitempty"`
	LocalAddress      string            `json:"local_address,omitempty"`
	RemoteAddress     string            `json:"remote_address,omitempty"`
	LastRemoteAddress string            `json:"last_remote_address,omitempty"`
	LastSeenAt        *time.Time        `json:"last_seen_at,omitempty"`
	ActiveCall        *ActiveCallStatus `json:"active_call,omitempty"`
}

// DefaultConfig returns sensible defaults tailored for IPv6 + sip.linphone.org.
func DefaultConfig() Config {
	return Config{
		Enabled:         false,
		Mode:            ModeClient,
		Server:          DefaultServer,
		Port:            DefaultPort,
		Transport:       DefaultTransport,
		Network:         DefaultNetwork,
		RegisterExpires: DefaultRegisterExpires,
		AllowedCallers:  []string{},
		DeviceIDs:       []string{},
	}
}

// NormalizeAndValidate normalizes fields, fills defaults, and validates constraints.
func NormalizeAndValidate(cfg Config) (Config, error) {
	cfg.Mode = strings.ToLower(strings.TrimSpace(cfg.Mode))
	if cfg.Mode == "" {
		cfg.Mode = ModeClient
	}
	switch cfg.Mode {
	case ModeClient, ModeServer:
	default:
		return cfg, fmt.Errorf("unsupported SIP gateway mode %q", cfg.Mode)
	}

	cfg.ListenAddress = strings.TrimSpace(cfg.ListenAddress)
	if cfg.ListenAddress != "" && net.ParseIP(cfg.ListenAddress) == nil {
		return cfg, errors.New("SIP listen address must be a valid IPv4 or IPv6 address")
	}

	cfg.Server = strings.TrimSpace(cfg.Server)
	if cfg.Mode == ModeClient && cfg.Server == "" {
		cfg.Server = DefaultServer
	}
	if cfg.Server != "" && strings.ContainsAny(cfg.Server, "\r\n\t /@") {
		return cfg, errors.New("SIP server address is invalid")
	}

	cfg.Transport = strings.ToLower(strings.TrimSpace(cfg.Transport))
	if cfg.Transport == "" {
		if cfg.Mode == ModeServer {
			cfg.Transport = "udp"
		} else {
			cfg.Transport = DefaultTransport
		}
	}
	switch cfg.Transport {
	case "tls", "tcp", "udp":
	default:
		return cfg, fmt.Errorf("unsupported SIP transport %q", cfg.Transport)
	}

	if cfg.Port == 0 {
		if cfg.Mode == ModeServer {
			cfg.Port = DefaultServerPort
		} else if cfg.Transport == "tls" {
			cfg.Port = 5061
		} else {
			cfg.Port = 5060
		}
	}
	if cfg.Port < 1 || cfg.Port > 65535 {
		return cfg, errors.New("SIP port must be between 1 and 65535")
	}

	cfg.Network = strings.ToLower(strings.TrimSpace(cfg.Network))
	if cfg.Network == "" {
		if cfg.Mode == ModeServer {
			cfg.Network = "auto"
		} else {
			cfg.Network = DefaultNetwork
		}
	}
	switch cfg.Network {
	case "auto", "ipv6", "ipv4":
	default:
		return cfg, fmt.Errorf("unsupported IP network mode %q", cfg.Network)
	}

	cfg.Domain = strings.TrimSpace(cfg.Domain)
	if cfg.Domain == "" {
		if cfg.Mode == ModeServer {
			cfg.Domain = "vocat"
		} else {
			cfg.Domain = cfg.Server
		}
	}
	if strings.ContainsAny(cfg.Domain, "\r\n\t /@") {
		return cfg, errors.New("SIP domain is invalid")
	}

	cfg.Username = strings.TrimSpace(cfg.Username)
	cfg.AuthUsername = strings.TrimSpace(cfg.AuthUsername)
	cfg.DefaultDeviceID = strings.TrimSpace(cfg.DefaultDeviceID)
	cfg.TargetURI = normalizeSIPTarget(cfg.TargetURI, cfg.Domain)

	if strings.ContainsAny(cfg.Username, "\r\n\t<>") {
		return cfg, errors.New("SIP username contains invalid characters")
	}
	if strings.ContainsAny(cfg.TargetURI, "\r\n\t<>") {
		return cfg, errors.New("target SIP URI contains invalid characters")
	}

	cfg.AllowedCallers = normalizeStringSlice(cfg.AllowedCallers, func(v string) string {
		return normalizeSIPTarget(v, cfg.Domain)
	})
	cfg.DeviceIDs = normalizeStringSlice(cfg.DeviceIDs, nil)

	cfg.RTPIP = strings.TrimSpace(cfg.RTPIP)
	if cfg.RTPIP != "" && net.ParseIP(cfg.RTPIP) == nil {
		return cfg, errors.New("custom RTP IP must be a valid IPv4 or IPv6 address")
	}

	if cfg.RTPPortMin < 0 || cfg.RTPPortMin > 65535 || cfg.RTPPortMax < 0 || cfg.RTPPortMax > 65535 {
		return cfg, errors.New("RTP port range must be between 0 and 65535")
	}
	if cfg.RTPPortMin > 0 && cfg.RTPPortMax > 0 && cfg.RTPPortMin > cfg.RTPPortMax {
		return cfg, errors.New("RTP min port must not exceed max port")
	}
	if (cfg.RTPPortMin > 0 && cfg.RTPPortMax == 0) || (cfg.RTPPortMin == 0 && cfg.RTPPortMax > 0) {
		return cfg, errors.New("both RTP min and max ports must be set when specifying a range")
	}

	if cfg.RegisterExpires == 0 {
		cfg.RegisterExpires = DefaultRegisterExpires
	}
	if cfg.RegisterExpires < 60 || cfg.RegisterExpires > 3600 {
		return cfg, errors.New("register expires must be between 60 and 3600 seconds")
	}

	cfg.YakPushToken = strings.ToLower(strings.TrimSpace(cfg.YakPushToken))
	if cfg.YakPushToken != "" {
		decoded, err := hex.DecodeString(cfg.YakPushToken)
		if err != nil || len(decoded) == 0 {
			return cfg, errors.New("YakPhone VoIP token must be valid hexadecimal")
		}
	}
	cfg.YakAlertToken = strings.ToLower(strings.TrimSpace(cfg.YakAlertToken))
	if cfg.YakAlertToken != "" {
		decoded, err := hex.DecodeString(cfg.YakAlertToken)
		if err != nil || len(decoded) == 0 {
			return cfg, errors.New("YakPhone alert token must be valid hexadecimal")
		}
	}
	cfg.YakPushEnv = strings.ToLower(strings.TrimSpace(cfg.YakPushEnv))
	if cfg.YakPushEnv == "" {
		cfg.YakPushEnv = "production"
	}
	if cfg.YakPushEnv != "production" && cfg.YakPushEnv != "development" {
		return cfg, fmt.Errorf("unsupported YakPhone push environment %q", cfg.YakPushEnv)
	}
	cfg.YakPushSecret = strings.TrimSpace(cfg.YakPushSecret)
	if cfg.YakPushSecret != "" {
		if err := ValidateYakPushSecret(cfg.YakPushSecret); err != nil {
			return cfg, err
		}
	}

	if cfg.Enabled {
		if cfg.Mode == ModeClient && cfg.Server == "" {
			return cfg, errors.New("SIP server is required when gateway is enabled")
		}
		if cfg.Mode == ModeClient && cfg.Username == "" {
			return cfg, errors.New("SIP username is required when gateway is enabled")
		}
		if cfg.Mode == ModeClient && cfg.TargetURI == "" {
			return cfg, errors.New("target SIP URI is required when gateway is enabled")
		}
	}

	return cfg, nil
}

func normalizeStringSlice(items []string, transform func(string) string) []string {
	if len(items) == 0 {
		return []string{}
	}
	seen := make(map[string]struct{}, len(items))
	out := make([]string, 0, len(items))
	for _, raw := range items {
		v := strings.TrimSpace(raw)
		if v == "" {
			continue
		}
		if transform != nil {
			v = transform(v)
		}
		if v == "" {
			continue
		}
		if _, exists := seen[v]; exists {
			continue
		}
		seen[v] = struct{}{}
		out = append(out, v)
	}
	return out
}

func normalizeSIPTarget(raw, defaultDomain string) string {
	v := strings.TrimSpace(raw)
	if v == "" {
		return ""
	}
	if addr, err := mail.ParseAddress(v); err == nil && addr.Address != "" {
		v = addr.Address
	}
	v = strings.Trim(v, "<>")
	lower := strings.ToLower(v)
	if strings.HasPrefix(lower, "sips:") {
		v = "sip:" + v[5:]
	} else if !strings.HasPrefix(lower, "sip:") && !strings.HasPrefix(lower, "tel:") {
		if strings.Contains(v, "@") {
			v = "sip:" + v
		} else if defaultDomain != "" {
			v = "sip:" + v + "@" + formatURIHost(defaultDomain)
		} else {
			v = "sip:" + v
		}
	}
	if semi := strings.IndexByte(v, ';'); semi >= 0 {
		v = v[:semi]
	}
	return strings.TrimSpace(v)
}

// IsServerMode reports whether the gateway runs as an embedded SIP registrar/server.
func (c Config) IsServerMode() bool {
	return strings.EqualFold(c.Mode, ModeServer)
}

// HasYakPush reports whether direct YakPhone APNs VoIP push is configured in server mode.
func (c Config) HasYakPush() bool {
	return c.IsServerMode() && strings.TrimSpace(c.YakPushToken) != "" && strings.TrimSpace(c.YakPushSecret) != ""
}

// HasYakAlertPush reports whether direct YakPhone APNs message alert push is configured in server mode.
func (c Config) HasYakAlertPush() bool {
	return c.IsServerMode() && strings.TrimSpace(c.YakAlertToken) != "" && (!c.YakPushEncrypt || strings.TrimSpace(c.YakPushSecret) != "")
}

// ValidateYakPushSecret verifies that secret is a strict Base64-encoded 32-byte key.
func ValidateYakPushSecret(secret string) error {
	raw, err := base64.StdEncoding.Strict().DecodeString(strings.TrimSpace(secret))
	if err != nil || len(raw) != 32 {
		return errors.New("YakPhone push_secret must be valid Base64 encoding exactly 32 bytes")
	}
	return nil
}

// EffectiveAuthUsername returns AuthUsername when set, otherwise Username.
func (c Config) EffectiveAuthUsername() string {
	if strings.TrimSpace(c.AuthUsername) != "" {
		return strings.TrimSpace(c.AuthUsername)
	}
	return strings.TrimSpace(c.Username)
}

// EffectiveDomain returns Domain when set, otherwise Server.
func (c Config) EffectiveDomain() string {
	if strings.TrimSpace(c.Domain) != "" {
		return strings.TrimSpace(c.Domain)
	}
	return strings.TrimSpace(c.Server)
}

// MatchesDevice reports whether incoming calls from deviceID should be bridged.
func (c Config) MatchesDevice(deviceID string) bool {
	if len(c.DeviceIDs) == 0 {
		return true
	}
	for _, id := range c.DeviceIDs {
		if id == deviceID {
			return true
		}
	}
	return false
}

// IsCallerAllowed checks if a SIP From URI is authorized to dial out via this gateway.
func (c Config) IsCallerAllowed(fromHeader string) bool {
	fromAOR := canonicalAOR(fromHeader)
	if fromAOR == "" {
		return false
	}
	if len(c.AllowedCallers) == 0 {
		targetAOR := canonicalAOR(c.TargetURI)
		return targetAOR != "" && strings.EqualFold(fromAOR, targetAOR)
	}
	for _, allowed := range c.AllowedCallers {
		if strings.EqualFold(fromAOR, canonicalAOR(allowed)) {
			return true
		}
	}
	return false
}

// LoadConfig loads SIP gateway configuration and password from store.
func LoadConfig(ctx context.Context, database *store.Store) (Config, bool, error) {
	cfg := DefaultConfig()
	if database == nil {
		return cfg, false, nil
	}
	setting, err := database.AppSetting(ctx, ConfigSettingKey)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return cfg, false, err
	}
	if err == nil && len(setting.Value) > 0 {
		if unmarshalErr := json.Unmarshal(setting.Value, &cfg); unmarshalErr != nil {
			return DefaultConfig(), false, unmarshalErr
		}
	}
	cfg, _ = NormalizeAndValidate(cfg)

	hasPassword := false
	pwSetting, pwErr := database.AppSetting(ctx, PasswordSettingKey)
	if pwErr != nil && !errors.Is(pwErr, store.ErrNotFound) {
		return cfg, false, pwErr
	}
	if pwErr == nil && len(pwSetting.Value) > 0 {
		var pw string
		if json.Unmarshal(pwSetting.Value, &pw) == nil && pw != "" {
			cfg.Password = pw
			hasPassword = true
		}
	}
	if yakSetting, yakErr := database.AppSetting(ctx, YakPushSecretSettingKey); yakErr == nil && len(yakSetting.Value) > 0 {
		var secret string
		if json.Unmarshal(yakSetting.Value, &secret) == nil && strings.TrimSpace(secret) != "" {
			cfg.YakPushSecret = strings.TrimSpace(secret)
		}
	} else if yakErr != nil && !errors.Is(yakErr, store.ErrNotFound) {
		return cfg, false, yakErr
	}
	return cfg, hasPassword, nil
}

// SaveYakPushSecret persists or clears the sensitive YakPhone push_secret.
func SaveYakPushSecret(ctx context.Context, database *store.Store, newSecret *string, clear bool) error {
	if database == nil {
		return errors.New("store is required")
	}
	if clear {
		if err := database.DeleteAppSetting(ctx, YakPushSecretSettingKey); err != nil && !errors.Is(err, store.ErrNotFound) {
			return err
		}
		return nil
	}
	if newSecret != nil && strings.TrimSpace(*newSecret) != "" {
		trimmed := strings.TrimSpace(*newSecret)
		if err := ValidateYakPushSecret(trimmed); err != nil {
			return err
		}
		raw, err := json.Marshal(trimmed)
		if err != nil {
			return err
		}
		return database.UpsertAppSetting(ctx, store.AppSetting{
			Key:       YakPushSecretSettingKey,
			Value:     raw,
			Sensitive: true,
		})
	}
	return nil
}

// SaveConfig validates and persists the SIP gateway configuration and optional password update.
func SaveConfig(
	ctx context.Context,
	database *store.Store,
	cfg Config,
	newPassword *string,
	clearPassword bool,
) (Config, bool, error) {
	if database == nil {
		return cfg, false, errors.New("store is required")
	}
	normalized, err := NormalizeAndValidate(cfg)
	if err != nil {
		return cfg, false, err
	}
	raw, err := json.Marshal(normalized)
	if err != nil {
		return cfg, false, err
	}
	if err := database.UpsertAppSetting(ctx, store.AppSetting{
		Key:   ConfigSettingKey,
		Value: raw,
	}); err != nil {
		return cfg, false, err
	}

	if clearPassword {
		if err := database.DeleteAppSetting(ctx, PasswordSettingKey); err != nil && !errors.Is(err, store.ErrNotFound) {
			return cfg, false, err
		}
	} else if newPassword != nil && *newPassword != "" {
		pwJSON, err := json.Marshal(*newPassword)
		if err != nil {
			return cfg, false, err
		}
		if err := database.UpsertAppSetting(ctx, store.AppSetting{
			Key:       PasswordSettingKey,
			Value:     pwJSON,
			Sensitive: true,
		}); err != nil {
			return cfg, false, err
		}
	}

	return LoadConfig(ctx, database)
}
