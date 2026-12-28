package channel

import (
	"encoding/json"
	"testing"

	"notify-hub/internal/model"
)

func TestRedactConfigEmail(t *testing.T) {
	raw := json.RawMessage(`{"host":"smtp.example.com","username":"u","password":"super-secret","from":"a@example.com","to":["b@example.com"]}`)
	redacted := RedactConfig(model.ChannelTypeEmail, raw)

	var cfg map[string]any
	if err := json.Unmarshal(redacted, &cfg); err != nil {
		t.Fatalf("decode redacted config: %v", err)
	}
	if cfg["password"] != RedactedValue {
		t.Fatalf("password = %v, want %q", cfg["password"], RedactedValue)
	}
	if cfg["host"] != "smtp.example.com" {
		t.Fatalf("host = %v", cfg["host"])
	}
}

func TestMergeRedactedConfigEmail(t *testing.T) {
	existing := json.RawMessage(`{"host":"smtp.example.com","port":587,"username":"u","password":"super-secret","from":"a@example.com","to":["b@example.com"]}`)

	t.Run("redacted marker keeps old secret", func(t *testing.T) {
		patch := json.RawMessage(`{"host":"smtp.example.com","port":2525,"username":"u","password":"***","from":"a@example.com","to":["b@example.com"]}`)
		merged, err := MergeRedactedConfig(model.ChannelTypeEmail, existing, patch)
		if err != nil {
			t.Fatalf("merge: %v", err)
		}
		cfg, err := parseEmailConfig(merged)
		if err != nil {
			t.Fatalf("parse merged config: %v", err)
		}
		if cfg.Password != "super-secret" {
			t.Fatalf("password = %q, want old secret", cfg.Password)
		}
		if cfg.Port != 2525 {
			t.Fatalf("port = %d, want 2525", cfg.Port)
		}
	})

	t.Run("omitted secret keeps old secret", func(t *testing.T) {
		patch := json.RawMessage(`{"host":"smtp.example.com","port":587,"username":"u","from":"a@example.com","to":["b@example.com"]}`)
		merged, err := MergeRedactedConfig(model.ChannelTypeEmail, existing, patch)
		if err != nil {
			t.Fatalf("merge: %v", err)
		}
		cfg, err := parseEmailConfig(merged)
		if err != nil {
			t.Fatalf("parse merged config: %v", err)
		}
		if cfg.Password != "super-secret" {
			t.Fatalf("password = %q, want old secret", cfg.Password)
		}
	})

	t.Run("redacted marker without old value fails", func(t *testing.T) {
		_, err := MergeRedactedConfig(model.ChannelTypeEmail, json.RawMessage(`{}`), json.RawMessage(`{"password":"***"}`))
		if err == nil {
			t.Fatal("expected error")
		}
	})
}

func TestRedactConfigWebhookHeaders(t *testing.T) {
	raw := json.RawMessage(`{"url":"https://example.com/hook","headers":{"Authorization":"Bearer token","X-Env":"prod"}}`)
	redacted := RedactConfig(model.ChannelTypeWebhook, raw)

	var cfg struct {
		Headers map[string]string `json:"headers"`
	}
	if err := json.Unmarshal(redacted, &cfg); err != nil {
		t.Fatalf("decode redacted config: %v", err)
	}
	if cfg.Headers["Authorization"] != RedactedValue || cfg.Headers["X-Env"] != RedactedValue {
		t.Fatalf("headers = %+v", cfg.Headers)
	}
}

func TestMergeRedactedConfigWebhookHeaders(t *testing.T) {
	existing := json.RawMessage(`{"url":"https://example.com/hook","headers":{"Authorization":"Bearer token","X-Env":"prod"}}`)

	t.Run("redacted marker restores by header name", func(t *testing.T) {
		patch := json.RawMessage(`{"url":"https://example.com/new","headers":{"Authorization":"***","X-Env":"staging"}}`)
		merged, err := MergeRedactedConfig(model.ChannelTypeWebhook, existing, patch)
		if err != nil {
			t.Fatalf("merge: %v", err)
		}
		var cfg struct {
			URL     string            `json:"url"`
			Headers map[string]string `json:"headers"`
		}
		if err := json.Unmarshal(merged, &cfg); err != nil {
			t.Fatalf("decode merged config: %v", err)
		}
		if cfg.URL != "https://example.com/new" {
			t.Fatalf("url = %q", cfg.URL)
		}
		if cfg.Headers["Authorization"] != "Bearer token" || cfg.Headers["X-Env"] != "staging" {
			t.Fatalf("headers = %+v", cfg.Headers)
		}
	})

	t.Run("omitted headers keep old headers", func(t *testing.T) {
		patch := json.RawMessage(`{"url":"https://example.com/new"}`)
		merged, err := MergeRedactedConfig(model.ChannelTypeWebhook, existing, patch)
		if err != nil {
			t.Fatalf("merge: %v", err)
		}
		var cfg struct {
			Headers map[string]string `json:"headers"`
		}
		if err := json.Unmarshal(merged, &cfg); err != nil {
			t.Fatalf("decode merged config: %v", err)
		}
		if cfg.Headers["Authorization"] != "Bearer token" || cfg.Headers["X-Env"] != "prod" {
			t.Fatalf("headers = %+v", cfg.Headers)
		}
	})

	t.Run("redacted header without old value fails", func(t *testing.T) {
		_, err := MergeRedactedConfig(
			model.ChannelTypeWebhook,
			json.RawMessage(`{"url":"https://example.com/hook","headers":{}}`),
			json.RawMessage(`{"headers":{"Authorization":"***"}}`),
		)
		if err == nil {
			t.Fatal("expected error")
		}
	})
}

func TestRedactConfigLogIsUnchanged(t *testing.T) {
	raw := json.RawMessage(`{"level":"info"}`)
	if got := string(RedactConfig(model.ChannelTypeLog, raw)); got != string(raw) {
		t.Fatalf("log config = %s, want %s", got, raw)
	}
}

func TestRedactConfigInvalidJSONDoesNotLeak(t *testing.T) {
	raw := json.RawMessage(`{"password":`)
	got := string(RedactConfig(model.ChannelTypeEmail, raw))
	if got != `{}` {
		t.Fatalf("invalid config redacted to %s, want {}", got)
	}
}

func TestRedactConfigIMPushBridgeSecret(t *testing.T) {
	raw := json.RawMessage(`{"url":"https://example.com/api/dsh-im-push/send","secret":"super-secret-bridge-value","timeout_seconds":5}`)
	redacted := RedactConfig(model.ChannelTypeIMPushBridge, raw)

	var cfg map[string]any
	if err := json.Unmarshal(redacted, &cfg); err != nil {
		t.Fatalf("decode redacted config: %v", err)
	}
	if cfg["secret"] != RedactedValue {
		t.Fatalf("secret = %v, want %q", cfg["secret"], RedactedValue)
	}
	if cfg["url"] != "https://example.com/api/dsh-im-push/send" {
		t.Fatalf("url = %v", cfg["url"])
	}
}

func TestMergeRedactedConfigIMPushBridgeSecret(t *testing.T) {
	existing := json.RawMessage(`{"url":"https://example.com/api/dsh-im-push/send","secret":"super-secret-bridge-value","timeout_seconds":5}`)

	t.Run("redacted marker keeps old secret", func(t *testing.T) {
		patch := json.RawMessage(`{"url":"https://example.com/api/dsh-im-push/send","secret":"***","timeout_seconds":8}`)
		merged, err := MergeRedactedConfig(model.ChannelTypeIMPushBridge, existing, patch)
		if err != nil {
			t.Fatalf("merge: %v", err)
		}
		cfg, err := parseIMPushBridgeConfig(merged)
		if err != nil {
			t.Fatalf("parse merged config: %v", err)
		}
		if cfg.Secret != "super-secret-bridge-value" {
			t.Fatalf("secret = %q, want old secret", cfg.Secret)
		}
		if cfg.TimeoutSeconds != 8 {
			t.Fatalf("timeout_seconds = %d, want 8", cfg.TimeoutSeconds)
		}
	})

	t.Run("omitted secret keeps old secret", func(t *testing.T) {
		patch := json.RawMessage(`{"url":"https://example.com/api/dsh-im-push/send","timeout_seconds":5}`)
		merged, err := MergeRedactedConfig(model.ChannelTypeIMPushBridge, existing, patch)
		if err != nil {
			t.Fatalf("merge: %v", err)
		}
		cfg, err := parseIMPushBridgeConfig(merged)
		if err != nil {
			t.Fatalf("parse merged config: %v", err)
		}
		if cfg.Secret != "super-secret-bridge-value" {
			t.Fatalf("secret = %q, want old secret", cfg.Secret)
		}
	})

	t.Run("redacted marker without old value fails", func(t *testing.T) {
		_, err := MergeRedactedConfig(model.ChannelTypeIMPushBridge, json.RawMessage(`{"url":"https://example.com/api/dsh-im-push/send"}`), json.RawMessage(`{"secret":"***"}`))
		if err == nil {
			t.Fatal("expected error")
		}
	})
}

func TestRedactConfigBark(t *testing.T) {
	raw := json.RawMessage(`{"url":"https://bark.example.com","device_key":"example-device-key","timeout_seconds":5}`)
	redacted := RedactConfig(model.ChannelTypeBark, raw)

	var cfg map[string]any
	if err := json.Unmarshal(redacted, &cfg); err != nil {
		t.Fatalf("decode redacted config: %v", err)
	}
	if cfg["device_key"] != RedactedValue {
		t.Fatalf("device_key = %v, want %q", cfg["device_key"], RedactedValue)
	}
	if cfg["url"] != "https://bark.example.com" {
		t.Fatalf("url = %v", cfg["url"])
	}
}

func TestMergeRedactedConfigBark(t *testing.T) {
	existing := json.RawMessage(`{"url":"https://bark.example.com","device_key":"example-device-key","timeout_seconds":5}`)

	t.Run("redacted marker keeps old device key", func(t *testing.T) {
		patch := json.RawMessage(`{"url":"https://bark.example.com","device_key":"***","timeout_seconds":8}`)
		merged, err := MergeRedactedConfig(model.ChannelTypeBark, existing, patch)
		if err != nil {
			t.Fatalf("merge: %v", err)
		}
		cfg, err := parseBarkConfig(merged)
		if err != nil {
			t.Fatalf("parse merged config: %v", err)
		}
		if cfg.DeviceKey != "example-device-key" || cfg.TimeoutSeconds != 8 {
			t.Fatalf("merged config = key %q timeout %d", cfg.DeviceKey, cfg.TimeoutSeconds)
		}
	})

	t.Run("omitted device key keeps old key", func(t *testing.T) {
		patch := json.RawMessage(`{"url":"https://bark.example.com","timeout_seconds":5}`)
		merged, err := MergeRedactedConfig(model.ChannelTypeBark, existing, patch)
		if err != nil {
			t.Fatalf("merge: %v", err)
		}
		cfg, err := parseBarkConfig(merged)
		if err != nil {
			t.Fatalf("parse merged config: %v", err)
		}
		if cfg.DeviceKey != "example-device-key" {
			t.Fatalf("device_key = %q, want old key", cfg.DeviceKey)
		}
	})

	t.Run("new device key replaces old key", func(t *testing.T) {
		patch := json.RawMessage(`{"url":"https://bark.example.com","device_key":"new-example-key"}`)
		merged, err := MergeRedactedConfig(model.ChannelTypeBark, existing, patch)
		if err != nil {
			t.Fatalf("merge: %v", err)
		}
		cfg, err := parseBarkConfig(merged)
		if err != nil {
			t.Fatalf("parse merged config: %v", err)
		}
		if cfg.DeviceKey != "new-example-key" {
			t.Fatalf("device_key = %q, want new key", cfg.DeviceKey)
		}
	})

	t.Run("redacted marker without old value fails", func(t *testing.T) {
		_, err := MergeRedactedConfig(model.ChannelTypeBark, json.RawMessage(`{"url":"https://bark.example.com"}`), json.RawMessage(`{"device_key":"***"}`))
		if err == nil {
			t.Fatal("expected error")
		}
	})
}
