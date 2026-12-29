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

func testBarkSender(t *testing.T) *BarkSender {
	t.Helper()
	policy, err := newWebhookHostPolicy([]string{"127.0.0.1"})
	if err != nil {
		t.Fatalf("newWebhookHostPolicy() error = %v", err)
	}
	return &BarkSender{policy: policy}
}

func TestBarkConfigValidationAndNormalization(t *testing.T) {
	valid := []struct {
		name          string
		raw           string
		endpoint      string
		deviceKey     string
		group         string
		level         string
		timeoutSecond int
	}{
		{
			name:          "base url defaults",
			raw:           `{"url":"https://bark.example.com","device_key":"example-device-key"}`,
			endpoint:      "https://bark.example.com/push",
			deviceKey:     "example-device-key",
			group:         "notify-hub",
			level:         "active",
			timeoutSecond: 10,
		},
		{
			name:          "root slash and trimmed key",
			raw:           `{"url":"https://bark.example.com/","device_key":"  example-device-key  ","timeout_seconds":30}`,
			endpoint:      "https://bark.example.com/push",
			deviceKey:     "example-device-key",
			group:         "notify-hub",
			level:         "active",
			timeoutSecond: 30,
		},
		{
			name:          "custom group and level",
			raw:           `{"url":"http://bark.example.com:8080/push","device_key":"example-key","group":"  ops-alerts  ","level":" critical ","timeout_seconds":1}`,
			endpoint:      "http://bark.example.com:8080/push",
			deviceKey:     "example-key",
			group:         "ops-alerts",
			level:         "critical",
			timeoutSecond: 1,
		},
		{
			name:          "blank group and level use defaults",
			raw:           `{"url":"https://bark.example.com","device_key":"example-key","group":"   ","level":"  "}`,
			endpoint:      "https://bark.example.com/push",
			deviceKey:     "example-key",
			group:         "notify-hub",
			level:         "active",
			timeoutSecond: 10,
		},
	}
	for _, tc := range valid {
		t.Run(tc.name, func(t *testing.T) {
			if err := ValidateConfig(model.ChannelTypeBark, json.RawMessage(tc.raw)); err != nil {
				t.Fatalf("ValidateConfig() error = %v", err)
			}
			cfg, err := parseBarkConfig(json.RawMessage(tc.raw))
			if err != nil {
				t.Fatalf("parseBarkConfig() error = %v", err)
			}
			if cfg.endpoint != tc.endpoint || cfg.DeviceKey != tc.deviceKey || cfg.Group != tc.group || cfg.Level != tc.level || cfg.TimeoutSeconds != tc.timeoutSecond {
				t.Fatalf("parsed config = endpoint %q key %q group %q level %q timeout %d", cfg.endpoint, cfg.DeviceKey, cfg.Group, cfg.Level, cfg.TimeoutSeconds)
			}
		})
	}

	invalid := map[string]string{
		"missing url":          `{"device_key":"example-key"}`,
		"blank url":            `{"url":"   ","device_key":"example-key"}`,
		"unsupported scheme":   `{"url":"ftp://bark.example.com","device_key":"example-key"}`,
		"userinfo":             `{"url":"https://user:pass@bark.example.com","device_key":"example-key"}`,
		"query":                `{"url":"https://bark.example.com/?group=x","device_key":"example-key"}`,
		"fragment":             `{"url":"https://bark.example.com/#frag","device_key":"example-key"}`,
		"unexpected path":      `{"url":"https://bark.example.com/api/v2","device_key":"example-key"}`,
		"push trailing slash":  `{"url":"https://bark.example.com/push/","device_key":"example-key"}`,
		"missing device key":   `{"url":"https://bark.example.com"}`,
		"blank device key":     `{"url":"https://bark.example.com","device_key":"  "}`,
		"device key too long":  `{"url":"https://bark.example.com","device_key":"` + strings.Repeat("k", 257) + `"}`,
		"device key control":   `{"url":"https://bark.example.com","device_key":"bad\nkey"}`,
		"timeout too low":      `{"url":"https://bark.example.com","device_key":"example-key","timeout_seconds":-1}`,
		"timeout too high":     `{"url":"https://bark.example.com","device_key":"example-key","timeout_seconds":121}`,
		"group too long":       `{"url":"https://bark.example.com","device_key":"example-key","group":"` + strings.Repeat("g", 257) + `"}`,
		"group control":        `{"url":"https://bark.example.com","device_key":"example-key","group":"bad\ngroup"}`,
		"invalid level":        `{"url":"https://bark.example.com","device_key":"example-key","level":"urgent"}`,
		"uppercase level":      `{"url":"https://bark.example.com","device_key":"example-key","level":"ACTIVE"}`,
		"invalid level type":   `{"url":"https://bark.example.com","device_key":"example-key","level":1}`,
		"unknown field":        `{"url":"https://bark.example.com","device_key":"example-key","sound":"alarm"}`,
		"invalid timeout type": `{"url":"https://bark.example.com","device_key":"example-key","timeout_seconds":"10"}`,
	}
	for name, raw := range invalid {
		t.Run(name, func(t *testing.T) {
			if err := ValidateConfig(model.ChannelTypeBark, json.RawMessage(raw)); err == nil {
				t.Fatalf("ValidateConfig(%s) error = nil, want error", raw)
			}
		})
	}
}

func TestBarkValidLevels(t *testing.T) {
	for _, level := range []string{"active", "passive", "timeSensitive", "critical"} {
		raw := json.RawMessage(`{"url":"https://bark.example.com","device_key":"example-key","level":"` + level + `"}`)
		if err := ValidateConfig(model.ChannelTypeBark, raw); err != nil {
			t.Errorf("level %q rejected: %v", level, err)
		}
	}
}

func TestBarkSend(t *testing.T) {
	type captured struct {
		method  string
		path    string
		headers http.Header
		payload map[string]any
	}
	received := make(chan captured, 1)
	const deviceKey = "example-device-key"

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload map[string]any
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Errorf("decode payload: %v", err)
		}
		received <- captured{method: r.Method, path: r.URL.Path, headers: r.Header.Clone(), payload: payload}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"code":200,"message":"success","timestamp":123}`))
	}))
	defer server.Close()

	raw, err := json.Marshal(map[string]any{
		"url":             server.URL,
		"device_key":      deviceKey,
		"timeout_seconds": 5,
	})
	if err != nil {
		t.Fatalf("marshal config: %v", err)
	}
	if err := ValidateConfig(model.ChannelTypeBark, raw); err != nil {
		t.Fatalf("ValidateConfig() error = %v", err)
	}
	if err := testBarkSender(t).Send(context.Background(), raw, Message{
		NotificationID: "ntf_1",
		Title:          "部署完成",
		Content:        "notify-hub 已上线",
		Severity:       model.SeverityWarning,
		Metadata:       json.RawMessage(`{"env":"prod"}`),
		SentAt:         time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC),
	}); err != nil {
		t.Fatalf("Send() error = %v", err)
	}

	select {
	case got := <-received:
		if got.method != http.MethodPost {
			t.Errorf("method = %q, want POST", got.method)
		}
		if got.path != "/push" {
			t.Errorf("path = %q, want /push", got.path)
		}
		if got.headers.Get("Content-Type") != "application/json; charset=utf-8" {
			t.Errorf("Content-Type = %q", got.headers.Get("Content-Type"))
		}
		if got.headers.Get("Accept") != "application/json" {
			t.Errorf("Accept = %q", got.headers.Get("Accept"))
		}
		if got.headers.Get("User-Agent") != "notify-hub" {
			t.Errorf("User-Agent = %q", got.headers.Get("User-Agent"))
		}
		if got.payload["device_key"] != deviceKey || got.payload["title"] != "部署完成" || got.payload["body"] != "notify-hub 已上线" {
			t.Errorf("payload = %v", got.payload)
		}
		if got.payload["group"] != "notify-hub" || got.payload["level"] != "active" {
			t.Errorf("payload defaults = %v, want group=notify-hub level=active", got.payload)
		}
		if len(got.payload) != 5 {
			t.Errorf("payload = %v, want exactly device_key, title, body, group and level", got.payload)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Bark server was not called")
	}
}

func TestBarkSendCustomGroupAndLevel(t *testing.T) {
	received := make(chan map[string]any, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload map[string]any
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Errorf("decode payload: %v", err)
		}
		received <- payload
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"code":200,"message":"success"}`))
	}))
	defer server.Close()

	raw, err := json.Marshal(map[string]any{
		"url":        server.URL,
		"device_key": "example-device-key",
		"group":      "ops-alerts",
		"level":      "timeSensitive",
	})
	if err != nil {
		t.Fatalf("marshal config: %v", err)
	}
	if err := testBarkSender(t).Send(context.Background(), raw, Message{Title: "title", Content: "body"}); err != nil {
		t.Fatalf("Send() error = %v", err)
	}
	select {
	case payload := <-received:
		if payload["group"] != "ops-alerts" || payload["level"] != "timeSensitive" {
			t.Fatalf("payload = %v, want custom group and level", payload)
		}
		if len(payload) != 5 {
			t.Fatalf("payload = %v, want 5 fields", payload)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Bark server was not called")
	}
}

func TestBarkSendErrorsRedactDeviceKey(t *testing.T) {
	const deviceKey = "example-device-key"
	tests := []struct {
		name       string
		handler    http.HandlerFunc
		wantErr    string
		wantRedact bool
	}{
		{
			name: "non-2xx response",
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = w.Write([]byte("failed for " + deviceKey))
			},
			wantErr:    "bark returned HTTP 500: failed for ***",
			wantRedact: true,
		},
		{
			name: "json code failure",
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"code":400,"message":"invalid ` + deviceKey + `"}`))
			},
			wantErr:    "bark returned code 400: invalid ***",
			wantRedact: true,
		},
		{
			name: "empty success body",
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusNoContent)
			},
		},
		{
			name: "non-json success body",
			handler: func(w http.ResponseWriter, r *http.Request) {
				_, _ = w.Write([]byte("ok"))
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(tc.handler)
			defer server.Close()
			raw, err := json.Marshal(map[string]any{"url": server.URL, "device_key": deviceKey})
			if err != nil {
				t.Fatalf("marshal config: %v", err)
			}
			err = testBarkSender(t).Send(context.Background(), raw, Message{Title: "title", Content: "body"})
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("Send() error = %v, want nil", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("Send() error = %v, want %q", err, tc.wantErr)
			}
			if tc.wantRedact && strings.Contains(err.Error(), deviceKey) {
				t.Fatalf("Send() error leaked device key: %v", err)
			}
		})
	}
}

func TestBarkSendRejectsRedirect(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path == "/push" {
			http.Redirect(w, r, "/other", http.StatusTemporaryRedirect)
			return
		}
		_, _ = w.Write([]byte(`{"code":200,"message":"success"}`))
	}))
	defer server.Close()

	raw, err := json.Marshal(map[string]any{"url": server.URL, "device_key": "example-device-key"})
	if err != nil {
		t.Fatalf("marshal config: %v", err)
	}
	err = testBarkSender(t).Send(context.Background(), raw, Message{Title: "title", Content: "body"})
	if err == nil || !strings.Contains(err.Error(), "redirect") {
		t.Fatalf("Send() error = %v, want redirect error", err)
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("server calls = %d, want 1 (redirect must not be followed)", got)
	}
}

func TestBarkHostPolicy(t *testing.T) {
	registry, err := NewRegistryWithPolicy(nil, []string{"bark.example.com"})
	if err != nil {
		t.Fatalf("NewRegistryWithPolicy() error = %v", err)
	}
	if err := registry.ValidateConfig(model.ChannelTypeBark, json.RawMessage(`{"url":"https://bark.example.com","device_key":"example-key"}`)); err != nil {
		t.Fatalf("allowed Bark config rejected: %v", err)
	}
	if err := registry.ValidateConfig(model.ChannelTypeBark, json.RawMessage(`{"url":"https://other.example.com","device_key":"example-key"}`)); err == nil {
		t.Fatal("Bark config outside allowlist was accepted")
	}

	defaultRegistry, err := NewRegistryWithPolicy(nil, nil)
	if err != nil {
		t.Fatalf("NewRegistryWithPolicy(nil) error = %v", err)
	}
	for _, raw := range []string{
		`{"url":"http://127.0.0.1","device_key":"example-key"}`,
		`{"url":"http://192.168.1.10","device_key":"example-key"}`,
	} {
		if err := defaultRegistry.ValidateConfig(model.ChannelTypeBark, json.RawMessage(raw)); err == nil {
			t.Errorf("private Bark target %s was accepted without an allowlist", raw)
		}
	}
	if err := defaultRegistry.ValidateConfig(model.ChannelTypeBark, json.RawMessage(`{"url":"https://bark.example.com","device_key":"example-key"}`)); err != nil {
		t.Fatalf("public Bark host rejected: %v", err)
	}

	policy, err := newWebhookHostPolicy([]string{"bark.example.com"})
	if err != nil {
		t.Fatalf("newWebhookHostPolicy() error = %v", err)
	}
	sender := &BarkSender{policy: policy}
	err = sender.Send(context.Background(), json.RawMessage(`{"url":"https://evil.example.com","device_key":"example-key"}`), Message{Title: "title", Content: "body"})
	if err == nil {
		t.Fatal("send to host outside allowlist succeeded")
	}
}
