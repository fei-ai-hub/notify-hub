package channel

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"notify-hub/internal/model"
)

func testIMPushBridgeSender(t *testing.T) *IMPushBridgeSender {
	t.Helper()
	policy, err := newWebhookHostPolicy([]string{"127.0.0.1"})
	if err != nil {
		t.Fatalf("newWebhookHostPolicy() error = %v", err)
	}
	return &IMPushBridgeSender{policy: policy}
}

func TestIMPushBridgeSend(t *testing.T) {
	type captured struct {
		method  string
		path    string
		headers http.Header
		payload map[string]any
	}
	received := make(chan captured, 1)
	const secret = "bridge-shared-secret-123"

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload map[string]any
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Errorf("decode payload: %v", err)
		}
		received <- captured{method: r.Method, path: r.URL.Path, headers: r.Header.Clone(), payload: payload}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"confirmed","sent":true,"botId":"bot","targetId":"chat"}`))
	}))
	defer server.Close()

	raw, err := json.Marshal(map[string]any{
		"url":             server.URL + "/api/dsh-im-push/send",
		"secret":          secret,
		"timeout_seconds": 5,
	})
	if err != nil {
		t.Fatalf("marshal config: %v", err)
	}
	if err := ValidateConfig(model.ChannelTypeIMPushBridge, raw); err != nil {
		t.Fatalf("ValidateConfig() error = %v", err)
	}
	sentAt := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	if err := testIMPushBridgeSender(t).Send(context.Background(), raw, Message{
		NotificationID: "ntf_1",
		Title:          "部署完成",
		Content:        "notify-hub 已上线",
		Severity:       model.SeverityWarning,
		SentAt:         sentAt,
	}); err != nil {
		t.Fatalf("Send() error = %v", err)
	}

	select {
	case got := <-received:
		if got.method != http.MethodPost {
			t.Errorf("method = %q, want POST", got.method)
		}
		if got.path != "/api/dsh-im-push/send" {
			t.Errorf("path = %q", got.path)
		}
		if got.headers.Get("x-push-secret") != secret {
			t.Errorf("x-push-secret = %q", got.headers.Get("x-push-secret"))
		}
		if got.headers.Get("Content-Type") != "application/json; charset=utf-8" {
			t.Errorf("Content-Type = %q", got.headers.Get("Content-Type"))
		}
		if got.headers.Get("User-Agent") != "notify-hub" {
			t.Errorf("User-Agent = %q", got.headers.Get("User-Agent"))
		}
		if got.payload["text"] != "部署完成\nnotify-hub 已上线" {
			t.Errorf("text = %q", got.payload["text"])
		}
		if len(got.payload) != 1 {
			t.Errorf("payload = %v, want only text", got.payload)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("im push bridge was not called")
	}
}

func TestIMPushBridgeSendIncludesTrimmedTargetAndBot(t *testing.T) {
	received := make(chan map[string]any, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload map[string]any
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Errorf("decode payload: %v", err)
		}
		received <- payload
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"confirmed","sent":true}`))
	}))
	defer server.Close()

	raw, err := json.Marshal(map[string]any{
		"url":    server.URL + "/api/dsh-im-push/send",
		"secret": "bridge-shared-secret-123",
		"target": "  bot-ops/tgt_ops  ",
		"bot":    " wechat-pf ",
	})
	if err != nil {
		t.Fatalf("marshal config: %v", err)
	}
	if err := ValidateConfig(model.ChannelTypeIMPushBridge, raw); err != nil {
		t.Fatalf("ValidateConfig() error = %v", err)
	}
	if err := testIMPushBridgeSender(t).Send(context.Background(), raw, Message{
		Title:   "部署完成",
		Content: "notify-hub 已上线",
	}); err != nil {
		t.Fatalf("Send() error = %v", err)
	}

	select {
	case payload := <-received:
		if payload["text"] != "部署完成\nnotify-hub 已上线" {
			t.Errorf("text = %q", payload["text"])
		}
		if payload["target"] != "bot-ops/tgt_ops" {
			t.Errorf("target = %q", payload["target"])
		}
		if payload["bot"] != "wechat-pf" {
			t.Errorf("bot = %q", payload["bot"])
		}
		if len(payload) != 3 {
			t.Errorf("payload = %v, want text, target and bot", payload)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("im push bridge was not called")
	}
}

func TestIMPushBridgeSendIncludesTrimmedAlias(t *testing.T) {
	received := make(chan map[string]any, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload map[string]any
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Errorf("decode payload: %v", err)
		}
		received <- payload
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"confirmed","sent":true}`))
	}))
	defer server.Close()

	raw, err := json.Marshal(map[string]any{
		"url":    server.URL + "/api/dsh-im-push/send",
		"secret": "bridge-shared-secret-123",
		"alias":  "  wechat-pf  ",
	})
	if err != nil {
		t.Fatalf("marshal config: %v", err)
	}
	if err := ValidateConfig(model.ChannelTypeIMPushBridge, raw); err != nil {
		t.Fatalf("ValidateConfig() error = %v", err)
	}
	if err := testIMPushBridgeSender(t).Send(context.Background(), raw, Message{
		Title:   "部署完成",
		Content: "notify-hub 已上线",
	}); err != nil {
		t.Fatalf("Send() error = %v", err)
	}

	select {
	case payload := <-received:
		if payload["text"] != "部署完成\nnotify-hub 已上线" {
			t.Errorf("text = %q", payload["text"])
		}
		if payload["alias"] != "wechat-pf" {
			t.Errorf("alias = %q", payload["alias"])
		}
		if len(payload) != 2 {
			t.Errorf("payload = %v, want text and alias", payload)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("im push bridge was not called")
	}
}

func TestIMPushBridgeSendIncludesAliasWithTargetAndBot(t *testing.T) {
	received := make(chan map[string]any, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload map[string]any
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Errorf("decode payload: %v", err)
		}
		received <- payload
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"confirmed","sent":true}`))
	}))
	defer server.Close()

	raw, err := json.Marshal(map[string]any{
		"url":    server.URL + "/api/dsh-im-push/send",
		"secret": "bridge-shared-secret-123",
		"alias":  "wechat-pf",
		"target": "tgt_override",
		"bot":    "wx_override",
	})
	if err != nil {
		t.Fatalf("marshal config: %v", err)
	}
	if err := testIMPushBridgeSender(t).Send(context.Background(), raw, Message{Title: "x", Content: "y"}); err != nil {
		t.Fatalf("Send() error = %v", err)
	}

	select {
	case payload := <-received:
		if payload["alias"] != "wechat-pf" || payload["target"] != "tgt_override" || payload["bot"] != "wx_override" {
			t.Errorf("payload = %v, want alias, target and bot", payload)
		}
		if len(payload) != 4 {
			t.Errorf("payload = %v, want text, alias, target and bot", payload)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("im push bridge was not called")
	}
}

func TestIMPushBridgeSendOmitsBlankTargetAndBot(t *testing.T) {
	received := make(chan map[string]any, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload map[string]any
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Errorf("decode payload: %v", err)
		}
		received <- payload
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"confirmed","sent":true}`))
	}))
	defer server.Close()

	raw, err := json.Marshal(map[string]any{
		"url":    server.URL + "/api/dsh-im-push/send",
		"secret": "bridge-shared-secret-123",
		"alias":  "   ",
		"target": "   ",
		"bot":    " ",
	})
	if err != nil {
		t.Fatalf("marshal config: %v", err)
	}
	if err := ValidateConfig(model.ChannelTypeIMPushBridge, raw); err != nil {
		t.Fatalf("ValidateConfig() error = %v", err)
	}
	if err := testIMPushBridgeSender(t).Send(context.Background(), raw, Message{Title: "x", Content: "y"}); err != nil {
		t.Fatalf("Send() error = %v", err)
	}

	select {
	case payload := <-received:
		if payload["text"] != "x\ny" || len(payload) != 1 {
			t.Errorf("payload = %v, want only text", payload)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("im push bridge was not called")
	}
}

func TestIMPushBridgeTargetBotValidation(t *testing.T) {
	tests := []struct {
		name        string
		alias       string
		target      string
		bot         string
		wantErr     bool
		errContains string
	}{
		{name: "alias unicode at limit", alias: strings.Repeat("聊", maxIMPushBridgeTargetChars)},
		{name: "alias too long", alias: strings.Repeat("a", maxIMPushBridgeTargetChars+1), wantErr: true, errContains: "alias must be at most 256 characters"},
		{name: "alias control character", alias: "wechat\npf", wantErr: true, errContains: "alias must not contain control characters"},
		{name: "alias only", alias: "wechat-pf"},
		{name: "target unicode at limit", target: strings.Repeat("聊", maxIMPushBridgeTargetChars)},
		{name: "target too long", target: strings.Repeat("a", maxIMPushBridgeTargetChars+1), wantErr: true, errContains: "target must be at most 256 characters"},
		{name: "bot too long", bot: strings.Repeat("b", maxIMPushBridgeTargetChars+1), wantErr: true, errContains: "bot must be at most 256 characters"},
		{name: "target control character", target: "tgt\n1", wantErr: true, errContains: "target must not contain control characters"},
		{name: "bot control character", bot: "wechat\x00pf", wantErr: true, errContains: "bot must not contain control characters"},
		{name: "target only", target: "tgt_1"},
		{name: "bot only", bot: "wechat-pf"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			cfg := map[string]any{
				"url":    "https://example.com/send",
				"secret": "0123456789abcdef",
			}
			if test.alias != "" {
				cfg["alias"] = test.alias
			}
			if test.target != "" {
				cfg["target"] = test.target
			}
			if test.bot != "" {
				cfg["bot"] = test.bot
			}
			raw, err := json.Marshal(cfg)
			if err != nil {
				t.Fatalf("marshal config: %v", err)
			}
			err = ValidateConfig(model.ChannelTypeIMPushBridge, raw)
			if (err != nil) != test.wantErr {
				t.Fatalf("ValidateConfig() error = %v, wantErr %v", err, test.wantErr)
			}
			if test.errContains != "" && !strings.Contains(err.Error(), test.errContains) {
				t.Fatalf("ValidateConfig() error = %v, want containing %q", err, test.errContains)
			}
		})
	}
}

func TestIMPushBridgeSendFailureStatus(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"error":{"code":"im-unavailable"}}`, http.StatusServiceUnavailable)
	}))
	defer server.Close()

	raw, _ := json.Marshal(map[string]any{
		"url":    server.URL + "/send",
		"secret": "bridge-shared-secret-123",
	})
	err := testIMPushBridgeSender(t).Send(context.Background(), raw, Message{Title: "x", Content: "y"})
	if err == nil {
		t.Fatal("Send() error = nil, want error")
	}
	if !strings.Contains(err.Error(), "503") || !strings.Contains(err.Error(), "im-unavailable") {
		t.Fatalf("error = %v, want HTTP 503 detail", err)
	}
}

func TestIMPushBridgeSendRejectsUnconfirmedResponse(t *testing.T) {
	for name, body := range map[string]string{
		"sent false": `{"status":"confirmed","sent":false}`,
		"bad status": `{"status":"queued","sent":true}`,
	} {
		t.Run(name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(body))
			}))
			defer server.Close()

			raw, _ := json.Marshal(map[string]any{
				"url":    server.URL + "/send",
				"secret": "bridge-shared-secret-123",
			})
			if err := testIMPushBridgeSender(t).Send(context.Background(), raw, Message{Title: "x", Content: "y"}); err == nil {
				t.Fatal("Send() error = nil, want unconfirmed response error")
			}
		})
	}
}

func TestIMPushBridgeErrorSnippetIsBoundedAndRedactsSecret(t *testing.T) {
	const secret = "bridge-shared-secret-123"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
		_, _ = w.Write([]byte("echo " + secret + " " + strings.Repeat("x", 2000)))
	}))
	defer server.Close()

	raw, _ := json.Marshal(map[string]any{
		"url":    server.URL + "/send",
		"secret": secret,
	})
	err := testIMPushBridgeSender(t).Send(context.Background(), raw, Message{Title: "x", Content: "y"})
	if err == nil {
		t.Fatal("Send() error = nil, want error")
	}
	message := err.Error()
	if strings.Contains(message, secret) {
		t.Fatalf("error leaked secret: %v", err)
	}
	if !strings.Contains(message, RedactedValue) {
		t.Fatalf("error = %v, want redacted secret marker", err)
	}
	if len(message) > maxIMPushBridgeErrorSnippetBytes+128 {
		t.Fatalf("error length = %d, want bounded response snippet", len(message))
	}
}

func TestIMPushBridgeRedirectsAreDisabled(t *testing.T) {
	var targetCalls atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		targetCalls.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer target.Close()
	redirect := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL, http.StatusFound)
	}))
	defer redirect.Close()

	raw, _ := json.Marshal(map[string]any{
		"url":    redirect.URL + "/send",
		"secret": "bridge-shared-secret-123",
	})
	err := testIMPushBridgeSender(t).Send(context.Background(), raw, Message{Title: "x", Content: "y"})
	if err == nil || !strings.Contains(err.Error(), "redirects are disabled") {
		t.Fatalf("Send() error = %v, want redirect disabled error", err)
	}
	if targetCalls.Load() != 0 {
		t.Fatalf("redirect target called %d times, want 0", targetCalls.Load())
	}
}

func TestIMPushBridgeRejectsTextOverBridgeLimit(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Fatal("bridge must not be called when text exceeds the limit")
	}))
	defer server.Close()

	raw, _ := json.Marshal(map[string]any{
		"url":    server.URL + "/send",
		"secret": "bridge-shared-secret-123",
	})
	// Emoji are two UTF-16 code units each, matching JavaScript string length
	// used by the upstream bridge.
	err := testIMPushBridgeSender(t).Send(context.Background(), raw, Message{
		Title:   "标题",
		Content: strings.Repeat("😀", 1999),
	})
	if err == nil || !strings.Contains(err.Error(), "exceeds bridge limit 4000") {
		t.Fatalf("Send() error = %v, want 4000 character limit error", err)
	}
}

func TestIMPushBridgeConfigValidation(t *testing.T) {
	tests := []struct {
		name    string
		raw     string
		wantErr bool
	}{
		{name: "public valid", raw: `{"url":"https://example.com/api/dsh-im-push/send","secret":"0123456789abcdef"}`, wantErr: false},
		{name: "missing url", raw: `{"secret":"0123456789abcdef"}`, wantErr: true},
		{name: "bad scheme", raw: `{"url":"ftp://example.com/send","secret":"0123456789abcdef"}`, wantErr: true},
		{name: "url userinfo", raw: `{"url":"https://user:pass@example.com/send","secret":"0123456789abcdef"}`, wantErr: true},
		{name: "missing secret", raw: `{"url":"https://example.com/send"}`, wantErr: true},
		{name: "short secret", raw: `{"url":"https://example.com/send","secret":"short"}`, wantErr: true},
		{name: "blank secret", raw: `{"url":"https://example.com/send","secret":"                "}`, wantErr: true},
		{name: "secret surrounding whitespace", raw: `{"url":"https://example.com/send","secret":" 0123456789abcdef "}`, wantErr: true},
		{name: "bad header secret", raw: `{"url":"https://example.com/send","secret":"0123456789abcdef\r\nX: y"}`, wantErr: true},
		{name: "bad timeout", raw: `{"url":"https://example.com/send","secret":"0123456789abcdef","timeout_seconds":999}`, wantErr: true},
		{name: "negative timeout", raw: `{"url":"https://example.com/send","secret":"0123456789abcdef","timeout_seconds":-1}`, wantErr: true},
		{name: "unknown field", raw: `{"url":"https://example.com/send","secret":"0123456789abcdef","chatKey":"x"}`, wantErr: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			err := ValidateConfig(model.ChannelTypeIMPushBridge, json.RawMessage(test.raw))
			if (err != nil) != test.wantErr {
				t.Fatalf("ValidateConfig() error = %v, wantErr %v", err, test.wantErr)
			}
		})
	}
}

func TestIMPushBridgeHostPolicy(t *testing.T) {
	registry, err := NewRegistryWithPolicy(nil, nil)
	if err != nil {
		t.Fatalf("NewRegistryWithPolicy() error = %v", err)
	}
	raw := json.RawMessage(`{"url":"http://127.0.0.1:3179/api/dsh-im-push/send","secret":"0123456789abcdef"}`)
	if err := registry.ValidateConfig(model.ChannelTypeIMPushBridge, raw); err == nil {
		t.Fatal("private bridge target accepted without allowlist")
	}

	allowed, err := NewRegistryWithPolicy(nil, []string{"127.0.0.1"})
	if err != nil {
		t.Fatalf("NewRegistryWithPolicy() error = %v", err)
	}
	if err := allowed.ValidateConfig(model.ChannelTypeIMPushBridge, raw); err != nil {
		t.Fatalf("allowlisted bridge target rejected: %v", err)
	}
}

func TestRegistrySendsIMPushBridge(t *testing.T) {
	var called atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"confirmed","sent":true}`))
	}))
	defer server.Close()

	registry, err := NewRegistryWithPolicy(nil, []string{"127.0.0.1"})
	if err != nil {
		t.Fatalf("NewRegistryWithPolicy() error = %v", err)
	}
	raw, _ := json.Marshal(map[string]any{
		"url":    server.URL + "/api/dsh-im-push/send",
		"secret": "0123456789abcdef",
	})
	channel := &model.Channel{Type: model.ChannelTypeIMPushBridge, Config: raw}
	if err := registry.Send(context.Background(), channel, Message{Title: "标题", Content: "内容"}); err != nil {
		t.Fatalf("Send() error = %v", err)
	}
	if called.Load() != 1 {
		t.Fatalf("bridge called %d times, want 1", called.Load())
	}
}
