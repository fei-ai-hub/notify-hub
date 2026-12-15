package config

import (
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const (
	testAdminKey  = "0123456789abcdef0123456789abcdef"
	testSendKey   = "fedcba9876543210fedcba9876543210"
	testSecretKey = "00112233445566778899aabbccddeeff00112233445566778899aabbccddeeff"
)

var configEnvKeys = []string{
	"NOTIFY_HTTP_ADDR",
	"NOTIFY_DB_PATH",
	"NOTIFY_API_KEY",
	"NOTIFY_API_KEY_FILE",
	"NOTIFY_ADMIN_API_KEY",
	"NOTIFY_ADMIN_API_KEY_FILE",
	"NOTIFY_SEND_API_KEY",
	"NOTIFY_SEND_API_KEY_FILE",
	"NOTIFY_ADMIN_USERNAME",
	"NOTIFY_ADMIN_PASSWORD",
	"NOTIFY_ADMIN_PASSWORD_FILE",
	"NOTIFY_SECRET_KEY",
	"NOTIFY_SECRET_KEY_FILE",
	"NOTIFY_LOG_LEVEL",
	"NOTIFY_LOG_FORMAT",
	"NOTIFY_SHUTDOWN_TIMEOUT",
	"NOTIFY_DISPATCH_TIMEOUT",
	"NOTIFY_RATE_LIMIT_RPS",
	"NOTIFY_RATE_LIMIT_BURST",
	"NOTIFY_TRUSTED_PROXIES",
	"NOTIFY_MAX_CONCURRENT_DELIVERIES",
	"NOTIFY_RETENTION_DAYS",
	"NOTIFY_AUTH_FAILURE_LIMIT",
	"NOTIFY_SEND_ALLOWED_CHANNELS",
	"NOTIFY_WEBHOOK_ALLOWED_HOSTS",
}

func clearConfigEnv(t *testing.T) {
	t.Helper()
	for _, key := range configEnvKeys {
		t.Setenv(key, "")
		if err := os.Unsetenv(key); err != nil {
			t.Fatalf("unset %s: %v", key, err)
		}
	}
	// Most tests only exercise unrelated settings; give them a valid
	// encryption key by default. Tests for missing/invalid keys override it.
	t.Setenv("NOTIFY_SECRET_KEY", testSecretKey)
}

func TestLoadDefaults(t *testing.T) {
	clearConfigEnv(t)
	t.Setenv("NOTIFY_API_KEY", testAdminKey)

	cfg, err := Load()
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if cfg.HTTPAddr != ":8080" {
		t.Fatalf("HTTPAddr = %q", cfg.HTTPAddr)
	}
	if cfg.DBPath != "./data/notify-hub.db" {
		t.Fatalf("DBPath = %q", cfg.DBPath)
	}
	if cfg.AdminAPIKey != testAdminKey || cfg.SendAPIKey != "" {
		t.Fatalf("unexpected keys: admin=%q send=%q", cfg.AdminAPIKey, cfg.SendAPIKey)
	}
	if len(cfg.SecretKey) != 32 {
		t.Fatalf("SecretKey length = %d, want 32", len(cfg.SecretKey))
	}
	if cfg.AdminUsername != DefaultAdminUsername {
		t.Fatalf("AdminUsername = %q, want %q", cfg.AdminUsername, DefaultAdminUsername)
	}
	if cfg.AdminBootstrapPassword != DefaultAdminPassword || !cfg.AdminUsingDefaultPassword {
		t.Fatalf("admin bootstrap = %q default=%v, want built-in default", cfg.AdminBootstrapPassword, cfg.AdminUsingDefaultPassword)
	}
	if cfg.LogLevel != slog.LevelInfo || cfg.LogFormat != "text" {
		t.Fatalf("log config = %v/%q", cfg.LogLevel, cfg.LogFormat)
	}
	if cfg.ShutdownTimeout != 30*time.Second {
		t.Fatalf("ShutdownTimeout = %s", cfg.ShutdownTimeout)
	}
	if cfg.DispatchTimeout != 15*time.Second {
		t.Fatalf("DispatchTimeout = %s", cfg.DispatchTimeout)
	}
	if cfg.RateLimitRPS != 20 || cfg.RateLimitBurst != 40 {
		t.Fatalf("rate limit = %v/%d", cfg.RateLimitRPS, cfg.RateLimitBurst)
	}
	if len(cfg.TrustedProxies) != 0 {
		t.Fatalf("TrustedProxies = %v, want none", cfg.TrustedProxies)
	}
	if cfg.MaxConcurrentDeliveries != 64 {
		t.Fatalf("MaxConcurrentDeliveries = %d, want 64", cfg.MaxConcurrentDeliveries)
	}
	if cfg.RetentionDays != 30 {
		t.Fatalf("RetentionDays = %d, want 30", cfg.RetentionDays)
	}
	if cfg.AuthFailureLimit != 10 {
		t.Fatalf("AuthFailureLimit = %d, want 10", cfg.AuthFailureLimit)
	}
	if len(cfg.SendAllowedChannels) != 0 || len(cfg.WebhookAllowedHosts) != 0 {
		t.Fatalf("unexpected allowlists: send=%v webhook=%v", cfg.SendAllowedChannels, cfg.WebhookAllowedHosts)
	}
}

func TestLoadRateLimitAndTrustedProxies(t *testing.T) {
	clearConfigEnv(t)
	t.Setenv("NOTIFY_API_KEY", testAdminKey)
	t.Setenv("NOTIFY_RATE_LIMIT_RPS", "2.5")
	t.Setenv("NOTIFY_RATE_LIMIT_BURST", "7")
	t.Setenv("NOTIFY_TRUSTED_PROXIES", "127.0.0.1, 10.0.0.0/8")
	t.Setenv("NOTIFY_MAX_CONCURRENT_DELIVERIES", "8")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if cfg.RateLimitRPS != 2.5 || cfg.RateLimitBurst != 7 {
		t.Fatalf("rate limit = %v/%d", cfg.RateLimitRPS, cfg.RateLimitBurst)
	}
	if strings.Join(cfg.TrustedProxies, ",") != "127.0.0.1,10.0.0.0/8" {
		t.Fatalf("TrustedProxies = %v", cfg.TrustedProxies)
	}
	if cfg.MaxConcurrentDeliveries != 8 {
		t.Fatalf("MaxConcurrentDeliveries = %d, want 8", cfg.MaxConcurrentDeliveries)
	}

	t.Setenv("NOTIFY_RATE_LIMIT_RPS", "0")
	if cfg, err = Load(); err != nil {
		t.Fatalf("load disabled limiter: %v", err)
	}
	if cfg.RateLimitRPS != 0 || cfg.RateLimitBurst != 0 {
		t.Fatalf("disabled rate limit = %v/%d, want 0/0", cfg.RateLimitRPS, cfg.RateLimitBurst)
	}
}

func TestLoadRetentionAndAllowlists(t *testing.T) {
	clearConfigEnv(t)
	t.Setenv("NOTIFY_API_KEY", testAdminKey)
	t.Setenv("NOTIFY_SEND_API_KEY", testSendKey)
	t.Setenv("NOTIFY_RETENTION_DAYS", "0")
	t.Setenv("NOTIFY_AUTH_FAILURE_LIMIT", "25")
	t.Setenv("NOTIFY_SEND_ALLOWED_CHANNELS", "log, mail, log")
	t.Setenv("NOTIFY_WEBHOOK_ALLOWED_HOSTS", "hooks.example.com, *.internal.example, 10.0.0.0/8")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if cfg.RetentionDays != 0 {
		t.Fatalf("RetentionDays = %d, want 0", cfg.RetentionDays)
	}
	if cfg.AuthFailureLimit != 25 {
		t.Fatalf("AuthFailureLimit = %d, want 25", cfg.AuthFailureLimit)
	}
	if strings.Join(cfg.SendAllowedChannels, ",") != "log,mail" {
		t.Fatalf("SendAllowedChannels = %v", cfg.SendAllowedChannels)
	}
	if strings.Join(cfg.WebhookAllowedHosts, ",") != "hooks.example.com,*.internal.example,10.0.0.0/8" {
		t.Fatalf("WebhookAllowedHosts = %v", cfg.WebhookAllowedHosts)
	}
}

func TestLoadAdminKeyPrecedence(t *testing.T) {
	clearConfigEnv(t)
	t.Setenv("NOTIFY_API_KEY", strings.Repeat("l", 32))
	t.Setenv("NOTIFY_ADMIN_API_KEY", testAdminKey)
	t.Setenv("NOTIFY_SEND_API_KEY", testSendKey)

	cfg, err := Load()
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if cfg.AdminAPIKey != testAdminKey {
		t.Fatalf("AdminAPIKey = %q", cfg.AdminAPIKey)
	}
	if cfg.SendAPIKey != testSendKey {
		t.Fatalf("SendAPIKey = %q", cfg.SendAPIKey)
	}
}

func TestLoadReadsKeysFromFiles(t *testing.T) {
	clearConfigEnv(t)
	dir := t.TempDir()
	adminFile := filepath.Join(dir, "admin")
	sendFile := filepath.Join(dir, "send")
	if err := os.WriteFile(adminFile, []byte(testAdminKey+"\n"), 0o600); err != nil {
		t.Fatalf("write admin key: %v", err)
	}
	if err := os.WriteFile(sendFile, []byte(testSendKey+"\n"), 0o600); err != nil {
		t.Fatalf("write send key: %v", err)
	}
	t.Setenv("NOTIFY_API_KEY_FILE", adminFile)
	t.Setenv("NOTIFY_SEND_API_KEY_FILE", sendFile)

	cfg, err := Load()
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if cfg.AdminAPIKey != testAdminKey {
		t.Fatalf("AdminAPIKey = %q", cfg.AdminAPIKey)
	}
	if cfg.SendAPIKey != testSendKey {
		t.Fatalf("SendAPIKey = %q", cfg.SendAPIKey)
	}
}

func TestLoadRejectsInvalidConfiguration(t *testing.T) {
	tests := []struct {
		name    string
		env     map[string]string
		wantErr string
	}{
		{
			name: "missing admin key",
			env: map[string]string{
				"NOTIFY_API_KEY":      "",
				"NOTIFY_SEND_API_KEY": testSendKey,
			},
			wantErr: "must be set",
		},
		{
			name:    "missing secret key",
			env:     map[string]string{"NOTIFY_SECRET_KEY": ""},
			wantErr: "NOTIFY_SECRET_KEY or NOTIFY_SECRET_KEY_FILE must be set",
		},
		{
			name:    "invalid secret key",
			env:     map[string]string{"NOTIFY_SECRET_KEY": "not-a-32-byte-key"},
			wantErr: "32 bytes encoded as 64 hex characters or base64",
		},
		{
			name:    "short admin key",
			env:     map[string]string{"NOTIFY_API_KEY": "short-key"},
			wantErr: "at least 32 characters",
		},
		{
			name: "short send key",
			env: map[string]string{
				"NOTIFY_SEND_API_KEY": "short-key",
			},
			wantErr: "at least 32 characters",
		},
		{
			name: "send key equal to admin key",
			env: map[string]string{
				"NOTIFY_API_KEY":      testAdminKey,
				"NOTIFY_SEND_API_KEY": testAdminKey,
			},
			wantErr: "must be different",
		},
		{
			name:    "invalid log format",
			env:     map[string]string{"NOTIFY_LOG_FORMAT": "xml"},
			wantErr: "NOTIFY_LOG_FORMAT",
		},
		{
			name:    "invalid log level",
			env:     map[string]string{"NOTIFY_LOG_LEVEL": "loud"},
			wantErr: "NOTIFY_LOG_LEVEL",
		},
		{
			name:    "invalid dispatch timeout",
			env:     map[string]string{"NOTIFY_DISPATCH_TIMEOUT": "soon"},
			wantErr: "NOTIFY_DISPATCH_TIMEOUT",
		},
		{
			name: "shutdown timeout not greater than dispatch timeout",
			env: map[string]string{
				"NOTIFY_SHUTDOWN_TIMEOUT": "10s",
				"NOTIFY_DISPATCH_TIMEOUT": "15s",
			},
			wantErr: "must be greater than",
		},
		{
			name:    "invalid rate limit",
			env:     map[string]string{"NOTIFY_RATE_LIMIT_RPS": "fast"},
			wantErr: "NOTIFY_RATE_LIMIT_RPS",
		},
		{
			name:    "negative rate limit",
			env:     map[string]string{"NOTIFY_RATE_LIMIT_RPS": "-1"},
			wantErr: "must not be negative",
		},
		{
			name: "zero burst with enabled limiter",
			env: map[string]string{
				"NOTIFY_RATE_LIMIT_RPS":   "10",
				"NOTIFY_RATE_LIMIT_BURST": "0",
			},
			wantErr: "NOTIFY_RATE_LIMIT_BURST must be positive",
		},
		{
			name:    "invalid trusted proxy",
			env:     map[string]string{"NOTIFY_TRUSTED_PROXIES": "not-an-ip"},
			wantErr: "NOTIFY_TRUSTED_PROXIES",
		},
		{
			name:    "zero concurrent deliveries",
			env:     map[string]string{"NOTIFY_MAX_CONCURRENT_DELIVERIES": "0"},
			wantErr: "between 1 and 4096",
		},
		{
			name:    "too many concurrent deliveries",
			env:     map[string]string{"NOTIFY_MAX_CONCURRENT_DELIVERIES": "5000"},
			wantErr: "between 1 and 4096",
		},
		{
			name:    "negative retention",
			env:     map[string]string{"NOTIFY_RETENTION_DAYS": "-1"},
			wantErr: "NOTIFY_RETENTION_DAYS",
		},
		{
			name:    "invalid auth failure limit",
			env:     map[string]string{"NOTIFY_AUTH_FAILURE_LIMIT": "often"},
			wantErr: "NOTIFY_AUTH_FAILURE_LIMIT",
		},
		{
			name:    "negative auth failure limit",
			env:     map[string]string{"NOTIFY_AUTH_FAILURE_LIMIT": "-1"},
			wantErr: "NOTIFY_AUTH_FAILURE_LIMIT",
		},
		{
			name:    "send allowlist without send key",
			env:     map[string]string{"NOTIFY_SEND_ALLOWED_CHANNELS": "log"},
			wantErr: "requires NOTIFY_SEND_API_KEY",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			clearConfigEnv(t)
			t.Setenv("NOTIFY_API_KEY", testAdminKey)
			for key, value := range tc.env {
				t.Setenv(key, value)
			}
			_, err := Load()
			if err == nil {
				t.Fatal("expected error")
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("error = %q, want contains %q", err, tc.wantErr)
			}
		})
	}
}

func TestLoadAdminLoginCredentials(t *testing.T) {
	clearConfigEnv(t)
	t.Setenv("NOTIFY_API_KEY", testAdminKey)
	t.Setenv("NOTIFY_ADMIN_USERNAME", "root")
	password := "reset-password-at-least-12-chars"
	t.Setenv("NOTIFY_ADMIN_PASSWORD", password)

	cfg, err := Load()
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if cfg.AdminUsername != "root" || cfg.AdminBootstrapPassword != password || cfg.AdminUsingDefaultPassword {
		t.Fatalf("admin login config = %q/%q default=%v", cfg.AdminUsername, cfg.AdminBootstrapPassword, cfg.AdminUsingDefaultPassword)
	}

	clearConfigEnv(t)
	t.Setenv("NOTIFY_API_KEY", testAdminKey)
	dir := t.TempDir()
	passwordFile := filepath.Join(dir, "admin-password")
	if err := os.WriteFile(passwordFile, []byte(password+"\n"), 0o600); err != nil {
		t.Fatalf("write password file: %v", err)
	}
	t.Setenv("NOTIFY_ADMIN_PASSWORD_FILE", passwordFile)
	cfg, err = Load()
	if err != nil {
		t.Fatalf("load from file: %v", err)
	}
	if cfg.AdminBootstrapPassword != password {
		t.Fatalf("AdminBootstrapPassword from file = %q", cfg.AdminBootstrapPassword)
	}
}

func TestLoadRejectsInvalidAdminCredentials(t *testing.T) {
	tests := []struct {
		name    string
		env     map[string]string
		wantErr string
	}{
		{
			name:    "empty username",
			env:     map[string]string{"NOTIFY_ADMIN_USERNAME": "   "},
			wantErr: "NOTIFY_ADMIN_USERNAME must not be empty",
		},
		{
			name:    "username too long",
			env:     map[string]string{"NOTIFY_ADMIN_USERNAME": strings.Repeat("a", 65)},
			wantErr: "at most 64 bytes",
		},
		{
			name:    "short password",
			env:     map[string]string{"NOTIFY_ADMIN_PASSWORD": "short"},
			wantErr: "at least 12 characters",
		},
		{
			name:    "password too long",
			env:     map[string]string{"NOTIFY_ADMIN_PASSWORD": strings.Repeat("a", 73)},
			wantErr: "must not exceed 72 bytes",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			clearConfigEnv(t)
			t.Setenv("NOTIFY_API_KEY", testAdminKey)
			for key, value := range tc.env {
				t.Setenv(key, value)
			}
			_, err := Load()
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("error = %v, want contains %q", err, tc.wantErr)
			}
		})
	}
}

func TestLoadRejectsKeyAndKeyFileTogether(t *testing.T) {
	clearConfigEnv(t)
	dir := t.TempDir()
	adminFile := filepath.Join(dir, "admin")
	if err := os.WriteFile(adminFile, []byte(testAdminKey), 0o600); err != nil {
		t.Fatalf("write admin key: %v", err)
	}
	t.Setenv("NOTIFY_API_KEY", testAdminKey)
	t.Setenv("NOTIFY_API_KEY_FILE", adminFile)

	_, err := Load()
	if err == nil || !strings.Contains(err.Error(), "cannot both be set") {
		t.Fatalf("error = %v, want cannot both be set", err)
	}
}

func TestLoadRejectsMissingKeyFile(t *testing.T) {
	clearConfigEnv(t)
	t.Setenv("NOTIFY_API_KEY_FILE", filepath.Join(t.TempDir(), "missing"))

	_, err := Load()
	if err == nil || !strings.Contains(err.Error(), "read NOTIFY_API_KEY_FILE") {
		t.Fatalf("error = %v, want read NOTIFY_API_KEY_FILE", err)
	}
}

func TestLoadSecretKeyFromFileAndBase64(t *testing.T) {
	clearConfigEnv(t)
	dir := t.TempDir()
	keyFile := filepath.Join(dir, "secret-key")
	if err := os.WriteFile(keyFile, []byte(testSecretKey+"\n"), 0o600); err != nil {
		t.Fatalf("write secret key file: %v", err)
	}
	t.Setenv("NOTIFY_API_KEY", testAdminKey)
	t.Setenv("NOTIFY_SECRET_KEY", "")
	t.Setenv("NOTIFY_SECRET_KEY_FILE", keyFile)
	cfg, err := Load()
	if err != nil {
		t.Fatalf("load from file: %v", err)
	}
	if len(cfg.SecretKey) != 32 {
		t.Fatalf("SecretKey length = %d, want 32", len(cfg.SecretKey))
	}

	clearConfigEnv(t)
	t.Setenv("NOTIFY_API_KEY", testAdminKey)
	// base64 of 32 bytes.
	t.Setenv("NOTIFY_SECRET_KEY", "AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8=")
	if _, err := Load(); err != nil {
		t.Fatalf("load base64 key: %v", err)
	}
}

func TestLoadRejectsEmptySecretKeyFile(t *testing.T) {
	clearConfigEnv(t)
	t.Setenv("NOTIFY_API_KEY", testAdminKey)
	keyFile := filepath.Join(t.TempDir(), "empty-secret-key")
	if err := os.WriteFile(keyFile, nil, 0o600); err != nil {
		t.Fatalf("write empty secret key file: %v", err)
	}
	t.Setenv("NOTIFY_SECRET_KEY", "")
	t.Setenv("NOTIFY_SECRET_KEY_FILE", keyFile)
	_, err := Load()
	if err == nil || !strings.Contains(err.Error(), "NOTIFY_SECRET_KEY_FILE must not be empty") {
		t.Fatalf("error = %v, want empty secret key file error", err)
	}
}

func TestLoadRejectsEmptyAdminPasswordFile(t *testing.T) {
	clearConfigEnv(t)
	t.Setenv("NOTIFY_API_KEY", testAdminKey)
	passwordFile := filepath.Join(t.TempDir(), "empty-password")
	if err := os.WriteFile(passwordFile, nil, 0o600); err != nil {
		t.Fatalf("write empty password file: %v", err)
	}
	t.Setenv("NOTIFY_ADMIN_PASSWORD_FILE", passwordFile)

	_, err := Load()
	if err == nil || !strings.Contains(err.Error(), "NOTIFY_ADMIN_PASSWORD_FILE must not be empty") {
		t.Fatalf("error = %v, want empty password file error", err)
	}
}
