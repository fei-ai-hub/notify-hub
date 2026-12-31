package channel

import (
	"encoding/json"
	"strings"
	"testing"

	"notify-hub/internal/model"
)

func TestParseQQBotConfigDefaultsAndNormalization(t *testing.T) {
	raw := json.RawMessage(`{
		"account_id":"  acct-1  ",
		"target_type":" group ",
		"target_id":"  group-openid-123  "
	}`)
	cfg, err := ParseQQBotConfig(raw)
	if err != nil {
		t.Fatalf("ParseQQBotConfig() error = %v", err)
	}
	if cfg.AccountID != "acct-1" || cfg.TargetType != "group" || cfg.TargetID != "group-openid-123" {
		t.Fatalf("ParseQQBotConfig() = %+v", cfg)
	}
	if cfg.Sandbox || cfg.TimeoutSeconds != 10 {
		t.Fatalf("defaults = sandbox %v timeout %d, want false/10", cfg.Sandbox, cfg.TimeoutSeconds)
	}

	accountID, err := QQBotAccountID(raw)
	if err != nil || accountID != "acct-1" {
		t.Fatalf("QQBotAccountID() = %q, %v", accountID, err)
	}
}

func TestParseQQBotConfigValidBoundaries(t *testing.T) {
	for _, tc := range []struct {
		name        string
		timeoutJSON string
		wantTimeout int
	}{
		{name: "minimum", timeoutJSON: `1`, wantTimeout: 1},
		{name: "maximum", timeoutJSON: `120`, wantTimeout: 120},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := json.RawMessage(`{"account_id":"a","target_type":"c2c","target_id":"user-openid","sandbox":true,"timeout_seconds":` + tc.timeoutJSON + `}`)
			cfg, err := ParseQQBotConfig(raw)
			if err != nil {
				t.Fatalf("ParseQQBotConfig() error = %v", err)
			}
			if !cfg.Sandbox || cfg.TimeoutSeconds != tc.wantTimeout || cfg.TargetType != "c2c" {
				t.Fatalf("ParseQQBotConfig() = %+v", cfg)
			}
		})
	}

	longTarget := strings.Repeat("a", 256)
	raw, _ := json.Marshal(map[string]any{
		"account_id": "a", "target_type": "group", "target_id": longTarget,
	})
	if _, err := ParseQQBotConfig(raw); err != nil {
		t.Fatalf("256-rune target_id should pass: %v", err)
	}
}

func TestValidateQQBotConfigRejectsInvalidValues(t *testing.T) {
	tests := []struct {
		name string
		raw  string
	}{
		{name: "missing account_id", raw: `{"target_type":"group","target_id":"x"}`},
		{name: "blank account_id", raw: `{"account_id":"  ","target_type":"group","target_id":"x"}`},
		{name: "missing target_type", raw: `{"account_id":"a","target_id":"x"}`},
		{name: "invalid target_type", raw: `{"account_id":"a","target_type":"guild","target_id":"x"}`},
		{name: "missing target_id", raw: `{"account_id":"a","target_type":"group"}`},
		{name: "blank target_id", raw: `{"account_id":"a","target_type":"group","target_id":"  "}`},
		{name: "target control character", raw: `{"account_id":"a","target_type":"group","target_id":"bad\u0000id"}`},
		{name: "target too long", raw: `{"account_id":"a","target_type":"group","target_id":"` + strings.Repeat("a", 257) + `"}`},
		{name: "timeout zero", raw: `{"account_id":"a","target_type":"group","target_id":"x","timeout_seconds":0}`},
		{name: "timeout too large", raw: `{"account_id":"a","target_type":"group","target_id":"x","timeout_seconds":121}`},
		{name: "timeout non-integer", raw: `{"account_id":"a","target_type":"group","target_id":"x","timeout_seconds":1.5}`},
		{name: "sandbox not boolean", raw: `{"account_id":"a","target_type":"group","target_id":"x","sandbox":"true"}`},
		{name: "unknown field", raw: `{"account_id":"a","target_type":"group","target_id":"x","unknown":true}`},
		{name: "trailing json", raw: `{"account_id":"a","target_type":"group","target_id":"x"} {}`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if err := ValidateConfig(model.ChannelTypeQQBot, json.RawMessage(tc.raw)); err == nil {
				t.Fatal("ValidateConfig() error = nil, want error")
			}
			if _, err := ParseQQBotConfig(json.RawMessage(tc.raw)); err == nil {
				t.Fatal("ParseQQBotConfig() error = nil, want error")
			}
		})
	}
}

func TestNormalizeQQBotConfigPersistsDefaultsAndTrimsFields(t *testing.T) {
	raw := json.RawMessage(`{"account_id":" acct-1 ","target_type":" C2C ","target_id":" user-openid "}`)
	normalized, err := NormalizeQQBotConfig(raw)
	if err != nil {
		t.Fatalf("NormalizeQQBotConfig() error = %v", err)
	}
	var got map[string]any
	if err := json.Unmarshal(normalized, &got); err != nil {
		t.Fatalf("decode normalized config: %v", err)
	}
	if got["account_id"] != "acct-1" || got["target_type"] != "c2c" || got["target_id"] != "user-openid" {
		t.Fatalf("normalized fields = %+v", got)
	}
	if sandbox, ok := got["sandbox"].(bool); !ok || sandbox {
		t.Fatalf("normalized sandbox = %v, want false", got["sandbox"])
	}
	if timeout, ok := got["timeout_seconds"].(float64); !ok || timeout != 10 {
		t.Fatalf("normalized timeout_seconds = %v, want 10", got["timeout_seconds"])
	}
}

func TestRedactQQBotConfigNormalizesDefaults(t *testing.T) {
	raw := json.RawMessage(`{"account_id":" acct-1 ","target_type":" GROUP ","target_id":" group-openid "}`)
	redacted := RedactConfig(model.ChannelTypeQQBot, raw)
	var got map[string]any
	if err := json.Unmarshal(redacted, &got); err != nil {
		t.Fatalf("decode redacted config: %v", err)
	}
	if got["account_id"] != "acct-1" || got["target_type"] != "group" || got["target_id"] != "group-openid" {
		t.Fatalf("redacted fields = %+v", got)
	}
	if sandbox, ok := got["sandbox"].(bool); !ok || sandbox {
		t.Fatalf("redacted sandbox = %v, want false", got["sandbox"])
	}
	if timeout, ok := got["timeout_seconds"].(float64); !ok || timeout != 10 {
		t.Fatalf("redacted timeout_seconds = %v, want 10", got["timeout_seconds"])
	}
	if len(got) != 5 {
		t.Fatalf("redacted config keys = %v, want only the 5 documented fields", got)
	}
}

func TestRedactQQBotConfigDropsSecretLikeFields(t *testing.T) {
	raw := json.RawMessage(`{"account_id":"a","target_type":"group","target_id":"gid","sandbox":false,"timeout_seconds":10,"client_secret":"super-secret","app_id":"10001","token":"tok"}`)
	redacted := RedactConfig(model.ChannelTypeQQBot, raw)
	var cfg map[string]any
	if err := json.Unmarshal(redacted, &cfg); err != nil {
		t.Fatalf("decode redacted config: %v", err)
	}
	for _, key := range []string{"client_secret", "app_id", "token"} {
		if _, ok := cfg[key]; ok {
			t.Fatalf("redacted config retained %q: %s", key, redacted)
		}
	}
	if cfg["account_id"] != "a" || cfg["target_id"] != "gid" || cfg["timeout_seconds"] != float64(10) {
		t.Fatalf("redacted config lost business fields: %s", redacted)
	}
}

func TestMergeRedactedConfigQQBotReplacesWholeConfig(t *testing.T) {
	existing := json.RawMessage(`{"account_id":"old","target_type":"group","target_id":"old-id","sandbox":false,"timeout_seconds":10}`)
	patch := json.RawMessage(`{"account_id":"new","target_type":"c2c","target_id":"new-id","sandbox":true,"timeout_seconds":30}`)
	merged, err := MergeRedactedConfig(model.ChannelTypeQQBot, existing, patch)
	if err != nil {
		t.Fatalf("MergeRedactedConfig() error = %v", err)
	}
	cfg, err := ParseQQBotConfig(merged)
	if err != nil {
		t.Fatalf("ParseQQBotConfig(merged) error = %v", err)
	}
	if cfg.AccountID != "new" || cfg.TargetType != "c2c" || cfg.TargetID != "new-id" || !cfg.Sandbox || cfg.TimeoutSeconds != 30 {
		t.Fatalf("merged cfg = %+v", cfg)
	}
	if _, err := MergeRedactedConfig(model.ChannelTypeQQBot, existing, json.RawMessage(`[]`)); err == nil {
		t.Fatal("non-object patch accepted")
	}
}
