package config

import (
	"fmt"
	"log/slog"
	"os"
	"strings"
	"time"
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
}

// Load reads configuration from environment variables and applies defaults.
func Load() (Config, error) {
	adminKey := strings.TrimSpace(os.Getenv("NOTIFY_ADMIN_API_KEY"))
	if adminKey == "" {
		adminKey = strings.TrimSpace(os.Getenv("NOTIFY_API_KEY"))
	}
	sendKey := strings.TrimSpace(os.Getenv("NOTIFY_SEND_API_KEY"))
	if sendKey != "" && adminKey == "" {
		return Config{}, fmt.Errorf("NOTIFY_SEND_API_KEY requires NOTIFY_API_KEY or NOTIFY_ADMIN_API_KEY")
	}
	if sendKey != "" && sendKey == adminKey {
		return Config{}, fmt.Errorf("NOTIFY_SEND_API_KEY must be different from the admin API key")
	}

	cfg := Config{
		HTTPAddr:    strings.TrimSpace(getenv("NOTIFY_HTTP_ADDR", ":8080")),
		DBPath:      strings.TrimSpace(getenv("NOTIFY_DB_PATH", "./data/notify-hub.db")),
		AdminAPIKey: adminKey,
		SendAPIKey:  sendKey,
		LogFormat:   strings.ToLower(strings.TrimSpace(getenv("NOTIFY_LOG_FORMAT", "text"))),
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

	return cfg, nil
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
