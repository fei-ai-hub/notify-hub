package channel

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"notify-hub/internal/model"
)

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
	err := (&WebhookSender{}).Send(context.Background(), config, Message{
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
	err := (&WebhookSender{}).Send(context.Background(), config, Message{Title: "x", Content: "y"})
	if err == nil {
		t.Fatal("Send() error = nil, want error")
	}
	if !strings.Contains(err.Error(), "503") {
		t.Fatalf("error = %v, want HTTP 503", err)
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
