package config

import (
	"log/slog"
	"os"
	"strings"
	"testing"
	"time"
)

var configEnvKeys = []string{
	"NOTIFY_HTTP_ADDR",
	"NOTIFY_DB_PATH",
	"NOTIFY_API_KEY",
	"NOTIFY_ADMIN_API_KEY",
	"NOTIFY_SEND_API_KEY",
	"NOTIFY_LOG_LEVEL",
	"NOTIFY_LOG_FORMAT",
	"NOTIFY_SHUTDOWN_TIMEOUT",
	"NOTIFY_DISPATCH_TIMEOUT",
	"NOTIFY_RATE_LIMIT_RPS",
	"NOTIFY_RATE_LIMIT_BURST",
	"NOTIFY_TRUSTED_PROXIES",
	"NOTIFY_MAX_CONCURRENT_DELIVERIES",
}

func clearConfigEnv(t *testing.T) {
	t.Helper()
	for _, key := range configEnvKeys {
		t.Setenv(key, "")
		if err := os.Unsetenv(key); err != nil {
			t.Fatalf("unset %s: %v", key, err)
		}
	}
}

func TestLoadDefaults(t *testing.T) {
	clearConfigEnv(t)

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
	if cfg.AdminAPIKey != "" || cfg.SendAPIKey != "" {
		t.Fatalf("unexpected keys: admin=%q send=%q", cfg.AdminAPIKey, cfg.SendAPIKey)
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
}

func TestLoadRateLimitAndTrustedProxies(t *testing.T) {
	clearConfigEnv(t)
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

func TestLoadAdminKeyPrecedence(t *testing.T) {
	clearConfigEnv(t)
	t.Setenv("NOTIFY_API_KEY", "legacy-key")
	t.Setenv("NOTIFY_ADMIN_API_KEY", "admin-key")
	t.Setenv("NOTIFY_SEND_API_KEY", "send-key")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if cfg.AdminAPIKey != "admin-key" {
		t.Fatalf("AdminAPIKey = %q", cfg.AdminAPIKey)
	}
	if cfg.SendAPIKey != "send-key" {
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
			name:    "send key without admin key",
			env:     map[string]string{"NOTIFY_SEND_API_KEY": "send-key"},
			wantErr: "NOTIFY_SEND_API_KEY requires",
		},
		{
			name: "send key equal to admin key",
			env: map[string]string{
				"NOTIFY_API_KEY":      "same-key",
				"NOTIFY_SEND_API_KEY": "same-key",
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
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			clearConfigEnv(t)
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
