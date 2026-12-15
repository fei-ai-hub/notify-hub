package config

import (
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"log/slog"
	"math"
	"net"
	"os"
	"strconv"
	"strings"
	"time"
)

const (
	minAPIKeyLength = 32

	// DefaultAdminUsername is the initial Web UI username.
	DefaultAdminUsername = "admin"
	// DefaultAdminPassword is the initial Web UI password. It is only a
	// bootstrap credential: the first login forces the user to change it.
	DefaultAdminPassword = "notify-hub"
	// MinPasswordLength is the minimum accepted Web UI password length.
	MinPasswordLength = 12
	// MaxPasswordLength is the bcrypt input limit in bytes.
	MaxPasswordLength = 72
)

// Config holds runtime configuration loaded from environment variables.
type Config struct {
	HTTPAddr        string
	DBPath          string
	AdminAPIKey     string
	SendAPIKey      string
	LogLevel        slog.Level
	LogFormat       string
	ShutdownTimeout time.Duration
	DispatchTimeout time.Duration
	RateLimitRPS    float64
	RateLimitBurst  int
	TrustedProxies  []string

	MaxConcurrentDeliveries int
	RetentionDays           int
	AuthFailureLimit        int
	SendAllowedChannels     []string
	WebhookAllowedHosts     []string

	// SecretKey is the 32-byte AES-256-GCM key used to encrypt channel
	// configuration secrets (SMTP passwords, webhook auth headers) at rest.
	SecretKey []byte

	// Web UI login credentials. AdminBootstrapPassword is used only to seed
	// or reset the stored bcrypt hash; the user-chosen password lives in
	// SQLite after the first forced change.
	AdminUsername             string
	AdminBootstrapPassword    string
	AdminUsingDefaultPassword bool
}

// Load reads configuration from environment variables and applies defaults.
func Load() (Config, error) {
	adminKey, adminKeySource, err := loadAdminKey()
	if err != nil {
		return Config{}, err
	}
	if adminKey == "" {
		return Config{}, fmt.Errorf("NOTIFY_API_KEY or NOTIFY_ADMIN_API_KEY must be set")
	}
	if len(adminKey) < minAPIKeyLength {
		return Config{}, fmt.Errorf("%s must be at least %d characters", adminKeySource, minAPIKeyLength)
	}

	sendKey, err := loadSecret("NOTIFY_SEND_API_KEY")
	if err != nil {
		return Config{}, err
	}
	if sendKey != "" && len(sendKey) < minAPIKeyLength {
		return Config{}, fmt.Errorf("NOTIFY_SEND_API_KEY must be at least %d characters", minAPIKeyLength)
	}
	if sendKey != "" && sendKey == adminKey {
		return Config{}, fmt.Errorf("NOTIFY_SEND_API_KEY must be different from the admin API key")
	}
	sendAllowedChannels := parseList(getenv("NOTIFY_SEND_ALLOWED_CHANNELS", ""))
	if len(sendAllowedChannels) > 0 && sendKey == "" {
		return Config{}, fmt.Errorf("NOTIFY_SEND_ALLOWED_CHANNELS requires NOTIFY_SEND_API_KEY")
	}

	secretKeyRaw, err := loadSecret("NOTIFY_SECRET_KEY")
	if err != nil {
		return Config{}, err
	}
	if secretKeyRaw == "" && strings.TrimSpace(os.Getenv("NOTIFY_SECRET_KEY_FILE")) != "" {
		return Config{}, fmt.Errorf("NOTIFY_SECRET_KEY_FILE must not be empty")
	}
	if secretKeyRaw == "" {
		return Config{}, fmt.Errorf("NOTIFY_SECRET_KEY or NOTIFY_SECRET_KEY_FILE must be set")
	}
	secretKey, err := parseSecretKey(secretKeyRaw)
	if err != nil {
		return Config{}, err
	}

	adminUsername := strings.TrimSpace(getenv("NOTIFY_ADMIN_USERNAME", DefaultAdminUsername))
	if adminUsername == "" {
		return Config{}, fmt.Errorf("NOTIFY_ADMIN_USERNAME must not be empty")
	}
	if len(adminUsername) > 64 {
		return Config{}, fmt.Errorf("NOTIFY_ADMIN_USERNAME must be at most 64 bytes")
	}
	adminPassword, err := loadSecret("NOTIFY_ADMIN_PASSWORD")
	if err != nil {
		return Config{}, err
	}
	if adminPassword == "" && strings.TrimSpace(os.Getenv("NOTIFY_ADMIN_PASSWORD_FILE")) != "" {
		return Config{}, fmt.Errorf("NOTIFY_ADMIN_PASSWORD_FILE must not be empty")
	}
	usingDefaultAdminPassword := false
	if adminPassword == "" {
		adminPassword = DefaultAdminPassword
		usingDefaultAdminPassword = true
	}
	if len(adminPassword) > MaxPasswordLength {
		return Config{}, fmt.Errorf("NOTIFY_ADMIN_PASSWORD must not exceed %d bytes", MaxPasswordLength)
	}
	if !usingDefaultAdminPassword && len(adminPassword) < MinPasswordLength {
		return Config{}, fmt.Errorf("NOTIFY_ADMIN_PASSWORD must be at least %d characters", MinPasswordLength)
	}

	cfg := Config{
		HTTPAddr:                  strings.TrimSpace(getenv("NOTIFY_HTTP_ADDR", ":8080")),
		DBPath:                    strings.TrimSpace(getenv("NOTIFY_DB_PATH", "./data/notify-hub.db")),
		AdminAPIKey:               adminKey,
		SendAPIKey:                sendKey,
		SecretKey:                 secretKey,
		LogFormat:                 strings.ToLower(strings.TrimSpace(getenv("NOTIFY_LOG_FORMAT", "text"))),
		AdminUsername:             adminUsername,
		AdminBootstrapPassword:    adminPassword,
		AdminUsingDefaultPassword: usingDefaultAdminPassword,
	}

	if cfg.HTTPAddr == "" {
		return Config{}, fmt.Errorf("NOTIFY_HTTP_ADDR must not be empty")
	}
	if cfg.DBPath == "" {
		return Config{}, fmt.Errorf("NOTIFY_DB_PATH must not be empty")
	}
	if cfg.LogFormat != "text" && cfg.LogFormat != "json" {
		return Config{}, fmt.Errorf("NOTIFY_LOG_FORMAT must be \"text\" or \"json\", got %q", cfg.LogFormat)
	}

	level := slog.LevelInfo
	if err := level.UnmarshalText([]byte(strings.ToUpper(strings.TrimSpace(getenv("NOTIFY_LOG_LEVEL", "info"))))); err != nil {
		return Config{}, fmt.Errorf("invalid NOTIFY_LOG_LEVEL: %w", err)
	}
	cfg.LogLevel = level

	shutdownTimeout, err := parseDuration("NOTIFY_SHUTDOWN_TIMEOUT", "30s")
	if err != nil {
		return Config{}, err
	}
	cfg.ShutdownTimeout = shutdownTimeout

	dispatchTimeout, err := parseDuration("NOTIFY_DISPATCH_TIMEOUT", "15s")
	if err != nil {
		return Config{}, err
	}
	cfg.DispatchTimeout = dispatchTimeout

	if cfg.ShutdownTimeout <= cfg.DispatchTimeout {
		return Config{}, fmt.Errorf(
			"NOTIFY_SHUTDOWN_TIMEOUT (%s) must be greater than NOTIFY_DISPATCH_TIMEOUT (%s)",
			cfg.ShutdownTimeout, cfg.DispatchTimeout,
		)
	}

	rateLimitRPS, err := parseFloat("NOTIFY_RATE_LIMIT_RPS", "20")
	if err != nil {
		return Config{}, err
	}
	if rateLimitRPS < 0 {
		return Config{}, fmt.Errorf("NOTIFY_RATE_LIMIT_RPS must not be negative")
	}
	cfg.RateLimitRPS = rateLimitRPS

	burstRaw := strings.TrimSpace(getenv("NOTIFY_RATE_LIMIT_BURST", "40"))
	burst, err := strconv.Atoi(burstRaw)
	if err != nil {
		return Config{}, fmt.Errorf("invalid NOTIFY_RATE_LIMIT_BURST: %w", err)
	}
	if burst < 0 {
		return Config{}, fmt.Errorf("NOTIFY_RATE_LIMIT_BURST must not be negative")
	}
	if rateLimitRPS > 0 && burst == 0 {
		return Config{}, fmt.Errorf("NOTIFY_RATE_LIMIT_BURST must be positive when NOTIFY_RATE_LIMIT_RPS is enabled")
	}
	if rateLimitRPS == 0 {
		// A zero rate disables the limiter; the burst value is irrelevant.
		burst = 0
	}
	cfg.RateLimitBurst = burst

	trustedProxies, err := parseTrustedProxies(getenv("NOTIFY_TRUSTED_PROXIES", ""))
	if err != nil {
		return Config{}, err
	}
	cfg.TrustedProxies = trustedProxies

	maxConcurrentRaw := strings.TrimSpace(getenv("NOTIFY_MAX_CONCURRENT_DELIVERIES", "64"))
	maxConcurrent, err := strconv.Atoi(maxConcurrentRaw)
	if err != nil {
		return Config{}, fmt.Errorf("invalid NOTIFY_MAX_CONCURRENT_DELIVERIES: %w", err)
	}
	if maxConcurrent < 1 || maxConcurrent > 4096 {
		return Config{}, fmt.Errorf("NOTIFY_MAX_CONCURRENT_DELIVERIES must be between 1 and 4096")
	}
	cfg.MaxConcurrentDeliveries = maxConcurrent

	retentionDays, err := strconv.Atoi(strings.TrimSpace(getenv("NOTIFY_RETENTION_DAYS", "30")))
	if err != nil {
		return Config{}, fmt.Errorf("invalid NOTIFY_RETENTION_DAYS: %w", err)
	}
	if retentionDays < 0 || retentionDays > 3650 {
		return Config{}, fmt.Errorf("NOTIFY_RETENTION_DAYS must be between 0 and 3650")
	}
	cfg.RetentionDays = retentionDays

	authFailureLimit, err := strconv.Atoi(strings.TrimSpace(getenv("NOTIFY_AUTH_FAILURE_LIMIT", "10")))
	if err != nil {
		return Config{}, fmt.Errorf("invalid NOTIFY_AUTH_FAILURE_LIMIT: %w", err)
	}
	if authFailureLimit < 0 || authFailureLimit > 10000 {
		return Config{}, fmt.Errorf("NOTIFY_AUTH_FAILURE_LIMIT must be between 0 and 10000")
	}
	cfg.AuthFailureLimit = authFailureLimit

	cfg.SendAllowedChannels = sendAllowedChannels
	cfg.WebhookAllowedHosts = parseList(getenv("NOTIFY_WEBHOOK_ALLOWED_HOSTS", ""))

	return cfg, nil
}

// parseList splits a comma-separated environment variable and removes empty
// and duplicate entries.
func parseList(raw string) []string {
	var values []string
	seen := make(map[string]struct{})
	for _, part := range strings.Split(raw, ",") {
		value := strings.TrimSpace(part)
		if value == "" {
			continue
		}
		if _, ok := seen[value]; ok {
			continue
		}
		seen[value] = struct{}{}
		values = append(values, value)
	}
	return values
}

func parseFloat(key, fallback string) (float64, error) {
	raw := strings.TrimSpace(getenv(key, fallback))
	value, err := strconv.ParseFloat(raw, 64)
	if err != nil {
		return 0, fmt.Errorf("invalid %s: %w", key, err)
	}
	if math.IsNaN(value) || math.IsInf(value, 0) {
		return 0, fmt.Errorf("invalid %s: must be a finite number", key)
	}
	return value, nil
}

func parseTrustedProxies(raw string) ([]string, error) {
	var proxies []string
	for _, part := range strings.Split(raw, ",") {
		entry := strings.TrimSpace(part)
		if entry == "" {
			continue
		}
		if net.ParseIP(entry) == nil {
			if _, _, err := net.ParseCIDR(entry); err != nil {
				return nil, fmt.Errorf("invalid NOTIFY_TRUSTED_PROXIES entry %q: must be an IP address or CIDR", entry)
			}
		}
		proxies = append(proxies, entry)
	}
	return proxies, nil
}

// loadAdminKey resolves the administrator key, preferring
// NOTIFY_ADMIN_API_KEY over NOTIFY_API_KEY. Both support the *_FILE form.
func loadAdminKey() (string, string, error) {
	key, err := loadSecret("NOTIFY_ADMIN_API_KEY")
	if err != nil {
		return "", "", err
	}
	if key != "" {
		return key, "NOTIFY_ADMIN_API_KEY", nil
	}
	key, err = loadSecret("NOTIFY_API_KEY")
	if err != nil {
		return "", "", err
	}
	return key, "NOTIFY_API_KEY", nil
}

// loadSecret reads a secret from NAME or NAME_FILE. Setting both is an error
// so that a stale environment value cannot silently override a mounted file.
func loadSecret(name string) (string, error) {
	value := strings.TrimSpace(os.Getenv(name))
	filePath := strings.TrimSpace(os.Getenv(name + "_FILE"))
	if value != "" && filePath != "" {
		return "", fmt.Errorf("%s and %s_FILE cannot both be set", name, name)
	}
	if filePath != "" {
		data, err := os.ReadFile(filePath)
		if err != nil {
			return "", fmt.Errorf("read %s_FILE: %w", name, err)
		}
		value = strings.TrimSpace(string(data))
	}
	return value, nil
}

func parseSecretKey(raw string) ([]byte, error) {
	value := strings.TrimSpace(raw)
	if len(value) == 64 {
		if decoded, err := hex.DecodeString(value); err == nil {
			return decoded, nil
		}
	}
	encodings := []*base64.Encoding{
		base64.StdEncoding,
		base64.RawStdEncoding,
		base64.URLEncoding,
		base64.RawURLEncoding,
	}
	for _, encoding := range encodings {
		if decoded, err := encoding.DecodeString(value); err == nil && len(decoded) == 32 {
			return decoded, nil
		}
	}
	return nil, fmt.Errorf("NOTIFY_SECRET_KEY must be 32 bytes encoded as 64 hex characters or base64")
}

func getenv(key, fallback string) string {
	if v, ok := os.LookupEnv(key); ok {
		return v
	}
	return fallback
}

func parseDuration(key, fallback string) (time.Duration, error) {
	d, err := time.ParseDuration(strings.TrimSpace(getenv(key, fallback)))
	if err != nil {
		return 0, fmt.Errorf("invalid %s: %w", key, err)
	}
	if d <= 0 {
		return 0, fmt.Errorf("%s must be positive", key)
	}
	return d, nil
}
