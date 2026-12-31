package channel

import (
	"encoding/json"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	defaultQQBotTimeoutSeconds = 10
	maxQQBotTimeoutSeconds     = 120
	maxQQBotTargetIDRunes      = 256
)

// QQBotConfig is the normalized qq_bot channel configuration. It references a
// shared QQ bot account and never carries the account's client secret.
type QQBotConfig struct {
	AccountID      string `json:"account_id"`
	TargetType     string `json:"target_type"`
	TargetID       string `json:"target_id"`
	Sandbox        bool   `json:"sandbox"`
	TimeoutSeconds int    `json:"timeout_seconds"`
}

// ParseQQBotConfig parses, validates and normalizes qq_bot channel config.
func ParseQQBotConfig(raw json.RawMessage) (QQBotConfig, error) {
	var input struct {
		AccountID      string `json:"account_id"`
		TargetType     string `json:"target_type"`
		TargetID       string `json:"target_id"`
		Sandbox        bool   `json:"sandbox"`
		TimeoutSeconds *int   `json:"timeout_seconds"`
	}
	if err := decodeConfig(raw, &input); err != nil {
		return QQBotConfig{}, fmt.Errorf("invalid qq_bot config: %w", err)
	}

	accountID := strings.TrimSpace(input.AccountID)
	if accountID == "" {
		return QQBotConfig{}, fmt.Errorf("qq_bot config: account_id is required")
	}
	if strings.IndexFunc(accountID, unicode.IsControl) >= 0 {
		return QQBotConfig{}, fmt.Errorf("qq_bot config: account_id must not contain control characters")
	}

	targetType := strings.ToLower(strings.TrimSpace(input.TargetType))
	if targetType != "group" && targetType != "c2c" {
		return QQBotConfig{}, fmt.Errorf("qq_bot config: target_type must be group or c2c")
	}

	targetID := strings.TrimSpace(input.TargetID)
	if targetID == "" {
		return QQBotConfig{}, fmt.Errorf("qq_bot config: target_id is required")
	}
	if utf8.RuneCountInString(targetID) > maxQQBotTargetIDRunes {
		return QQBotConfig{}, fmt.Errorf("qq_bot config: target_id must be at most %d characters", maxQQBotTargetIDRunes)
	}
	if strings.IndexFunc(targetID, unicode.IsControl) >= 0 {
		return QQBotConfig{}, fmt.Errorf("qq_bot config: target_id must not contain control characters")
	}

	timeoutSeconds := defaultQQBotTimeoutSeconds
	if input.TimeoutSeconds != nil {
		timeoutSeconds = *input.TimeoutSeconds
	}
	if timeoutSeconds < 1 || timeoutSeconds > maxQQBotTimeoutSeconds {
		return QQBotConfig{}, fmt.Errorf("qq_bot config: timeout_seconds must be between 1 and %d", maxQQBotTimeoutSeconds)
	}

	return QQBotConfig{
		AccountID:      accountID,
		TargetType:     targetType,
		TargetID:       targetID,
		Sandbox:        input.Sandbox,
		TimeoutSeconds: timeoutSeconds,
	}, nil
}

// NormalizeQQBotConfig validates the config and returns its canonical JSON
// representation with trimmed fields and default sandbox/timeout values.
func NormalizeQQBotConfig(raw json.RawMessage) (json.RawMessage, error) {
	cfg, err := ParseQQBotConfig(raw)
	if err != nil {
		return nil, err
	}
	encoded, err := json.Marshal(cfg)
	if err != nil {
		return nil, fmt.Errorf("encode normalized qq_bot config: %w", err)
	}
	return json.RawMessage(encoded), nil
}

// QQBotAccountID validates the config and returns the referenced account ID.
func QQBotAccountID(raw json.RawMessage) (string, error) {
	cfg, err := ParseQQBotConfig(raw)
	if err != nil {
		return "", err
	}
	return cfg.AccountID, nil
}
