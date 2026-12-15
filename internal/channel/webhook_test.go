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

func testWebhookSender(t *testing.T) *WebhookSender {
	t.Helper()
	policy, err := newWebhookHostPolicy([]string{"127.0.0.1"})
	if err != nil {
		t.Fatalf("newWebhookHostPolicy() error = %v", err)
	}
	return &WebhookSender{policy: policy}
}

func TestWebhookSend(t *testing.T) {
	type captured struct {
		method  string
		headers http.Header
		payload webhookPayload
	}
	received := make(chan captured, 1)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload webhookPayload
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Errorf("decode payload: %v", err)
		}
		received <- captured{method: r.Method, headers: r.Header.Clone(), payload: payload}
		w.WriteHeader(http.StatusAccepted)
	}))
	defer server.Close()

	config := json.RawMessage(`{"url":"` + server.URL + `","headers":{"X-Signature":"abc"},"timeout_seconds":5}`)
	if err := ValidateConfig(model.ChannelTypeWebhook, config); err != nil {
		t.Fatalf("ValidateConfig() error = %v", err)
	}

	sentAt := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	err := testWebhookSender(t).Send(context.Background(), config, Message{
		NotificationID: "ntf_1",
		Title:          "hello",
		Content:        "world",
		Severity:       model.SeverityWarning,
		Metadata:       json.RawMessage(`{"env":"prod"}`),
		SentAt:         sentAt,
	})
	if err != nil {
		t.Fatalf("Send() error = %v", err)
	}

	select {
	case got := <-received:
		if got.method != http.MethodPost {
			t.Errorf("method = %q, want POST", got.method)
		}
		if got.headers.Get("X-Signature") != "abc" {
			t.Errorf("X-Signature = %q, want abc", got.headers.Get("X-Signature"))
		}
		if got.headers.Get("Content-Type") != "application/json; charset=utf-8" {
			t.Errorf("Content-Type = %q", got.headers.Get("Content-Type"))
		}
		if got.payload.NotificationID != "ntf_1" || got.payload.Title != "hello" {
			t.Errorf("unexpected payload: %+v", got.payload)
		}
		if string(got.payload.Metadata) != `{"env":"prod"}` {
			t.Errorf("metadata = %s", got.payload.Metadata)
		}
		if !got.payload.SentAt.Equal(sentAt) {
			t.Errorf("sent_at = %s, want %s", got.payload.SentAt, sentAt)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("webhook was not called")
	}
}

func TestWebhookSendFailureStatus(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "upstream unavailable", http.StatusServiceUnavailable)
	}))
	defer server.Close()

	config := json.RawMessage(`{"url":"` + server.URL + `"}`)
	err := testWebhookSender(t).Send(context.Background(), config, Message{Title: "x", Content: "y"})
	if err == nil {
		t.Fatal("Send() error = nil, want error")
	}
	if !strings.Contains(err.Error(), "503") {
		t.Fatalf("error = %v, want HTTP 503", err)
	}
}

func TestWebhookRedirectsAreDisabledByDefault(t *testing.T) {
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

	cfg := json.RawMessage(`{"url":"` + redirect.URL + `","timeout_seconds":5}`)
	err := testWebhookSender(t).Send(context.Background(), cfg, Message{Title: "x", Content: "y"})
	if err == nil || !strings.Contains(err.Error(), "redirects are disabled") {
		t.Fatalf("Send() error = %v, want redirect disabled error", err)
	}
	if targetCalls.Load() != 0 {
		t.Fatalf("redirect target called %d times, want 0", targetCalls.Load())
	}
}

func TestWebhookRedirectsStayOnConfiguredHost(t *testing.T) {
	var targetCalls atomic.Int32
	mux := http.NewServeMux()
	mux.HandleFunc("/target", func(w http.ResponseWriter, r *http.Request) {
		targetCalls.Add(1)
		w.WriteHeader(http.StatusOK)
	})
	mux.HandleFunc("/redirect", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/target", http.StatusFound)
	})
	server := httptest.NewServer(mux)
	defer server.Close()

	cfg := json.RawMessage(`{"url":"` + server.URL + `/redirect","timeout_seconds":5,"follow_redirects":true}`)
	if err := testWebhookSender(t).Send(context.Background(), cfg, Message{Title: "x", Content: "y"}); err != nil {
		t.Fatalf("Send() with follow_redirects error = %v", err)
	}
	if targetCalls.Load() != 1 {
		t.Fatalf("same-host redirect target called %d times, want 1", targetCalls.Load())
	}

	var otherCalls atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		otherCalls.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer other.Close()

	cross := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL, http.StatusFound)
	}))
	defer cross.Close()

	crossCfg := json.RawMessage(`{"url":"` + cross.URL + `","timeout_seconds":5,"follow_redirects":true}`)
	err := testWebhookSender(t).Send(context.Background(), crossCfg, Message{Title: "x", Content: "y"})
	if err == nil || !strings.Contains(err.Error(), "different host") {
		t.Fatalf("cross-host Send() error = %v, want different host error", err)
	}
	if otherCalls.Load() != 0 {
		t.Fatalf("cross-host redirect target called %d times, want 0", otherCalls.Load())
	}
}

func TestWebhookRedirectRejectsSchemeDowngrade(t *testing.T) {
	cfg := webhookConfig{scheme: "https", host: "example.com"}

	sameOrigin := httptest.NewRequest(http.MethodGet, "https://example.com/target", nil)
	if err := cfg.checkRedirect(sameOrigin, nil); err != nil {
		t.Fatalf("same-origin redirect error = %v", err)
	}

	downgrade := httptest.NewRequest(http.MethodGet, "http://example.com/target", nil)
	err := cfg.checkRedirect(downgrade, nil)
	if err == nil || !strings.Contains(err.Error(), "scheme") {
		t.Fatalf("downgrade error = %v, want scheme error", err)
	}

	upgrade := httptest.NewRequest(http.MethodGet, "https://other.example.com/target", nil)
	err = cfg.checkRedirect(upgrade, nil)
	if err == nil || !strings.Contains(err.Error(), "host") {
		t.Fatalf("cross-host error = %v, want host error", err)
	}
}

func TestWebhookConfigRejectsInvalidHeaders(t *testing.T) {
	tests := []string{
		`{"url":"https://example.com","headers":{"Bad Header":"value"}}`,
		`{"url":"https://example.com","headers":{"X-Test":"line\r\nbreak"}}`,
		`{"url":"https://example.com","headers":{"Host":"evil.example"}}`,
		`{"url":"https://example.com","headers":{"Content-Length":"10"}}`,
	}
	for _, raw := range tests {
		if _, err := parseWebhookConfig(json.RawMessage(raw)); err == nil {
			t.Errorf("parseWebhookConfig(%s) error = nil, want error", raw)
		}
	}
}

func TestWebhookConfigValidation(t *testing.T) {
	tests := []struct {
		name    string
		raw     string
		wantErr bool
	}{
		{name: "valid", raw: `{"url":"https://example.com/hook"}`, wantErr: false},
		{name: "missing url", raw: `{}`, wantErr: true},
		{name: "bad scheme", raw: `{"url":"ftp://example.com"}`, wantErr: true},
		{name: "url userinfo", raw: `{"url":"https://user:pass@example.com"}`, wantErr: true},
		{name: "bad method", raw: `{"url":"https://example.com","method":"DELETE"}`, wantErr: true},
		{name: "bad timeout", raw: `{"url":"https://example.com","timeout_seconds":999}`, wantErr: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			err := ValidateConfig(model.ChannelTypeWebhook, json.RawMessage(test.raw))
			if (err != nil) != test.wantErr {
				t.Fatalf("ValidateConfig() error = %v, wantErr %v", err, test.wantErr)
			}
		})
	}
}
