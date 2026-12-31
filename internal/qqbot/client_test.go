package qqbot

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"unicode/utf8"
)

func TestAccountKey(t *testing.T) {
	if got := AccountKey("acct-1", false); got != "acct-1:false" {
		t.Fatalf("AccountKey(false) = %q", got)
	}
	if got := AccountKey("acct-1", true); got != "acct-1:true" {
		t.Fatalf("AccountKey(true) = %q", got)
	}
}

func TestNewClientURLValidation(t *testing.T) {
	for _, raw := range []string{"http://bot-bridge:8080", "https://bridge.example.com/", "http://127.0.0.1:18080"} {
		if _, err := NewClient(raw); err != nil {
			t.Fatalf("NewClient(%q) error = %v", raw, err)
		}
	}
	for _, raw := range []string{
		"",
		"ftp://bot-bridge:8080",
		"http://user:pass@bot-bridge:8080",
		"http://bot-bridge:8080?x=1",
		"http://bot-bridge:8080#frag",
		"http://bot-bridge:8080/internal",
		"http:///missing-host",
	} {
		if _, err := NewClient(raw); err == nil {
			t.Fatalf("NewClient(%q) error = nil, want error", raw)
		}
	}
}

func TestClientRequestsUseExplicitSandboxAndContracts(t *testing.T) {
	var (
		putBody    map[string]any
		sendBody   map[string]any
		deletePath string
	)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPut && r.URL.Path == "/internal/qqbot/accounts/acct-1:false":
			if err := json.NewDecoder(r.Body).Decode(&putBody); err != nil {
				t.Errorf("decode PUT body: %v", err)
			}
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodDelete && r.URL.Path == "/internal/qqbot/accounts/acct-1:true":
			deletePath = r.URL.Path
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodPost && r.URL.Path == "/internal/qqbot/send":
			if err := json.NewDecoder(r.Body).Decode(&sendBody); err != nil {
				t.Errorf("decode send body: %v", err)
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"status":"sent"}`))
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	client, err := NewClient(server.URL)
	if err != nil {
		t.Fatalf("NewClient() error = %v", err)
	}
	ctx := context.Background()
	if err := client.PutAccount(ctx, "acct-1:false", AccountCredentials{
		AppID: "1000000001", ClientSecret: "bridge-secret", Sandbox: false,
	}); err != nil {
		t.Fatalf("PutAccount() error = %v", err)
	}
	if _, ok := putBody["sandbox"]; !ok {
		t.Fatalf("PUT body missing explicit sandbox: %+v", putBody)
	}
	if putBody["sandbox"] != false || putBody["app_id"] != "1000000001" || putBody["client_secret"] != "bridge-secret" {
		t.Fatalf("PUT body = %+v", putBody)
	}
	if err := client.DeleteAccount(ctx, "acct-1:true"); err != nil {
		t.Fatalf("DeleteAccount() error = %v", err)
	}
	if deletePath == "" {
		t.Fatal("DeleteAccount did not call expected path")
	}
	if err := client.Send(ctx, SendRequest{
		AccountKey: "acct-1:false", TargetType: "group", TargetID: "group-openid",
		Text: "title\nbody", TimeoutSeconds: 7,
	}); err != nil {
		t.Fatalf("Send() error = %v", err)
	}
	if sendBody["account_key"] != "acct-1:false" || sendBody["target_type"] != "group" ||
		sendBody["target_id"] != "group-openid" || sendBody["text"] != "title\nbody" ||
		sendBody["timeout_seconds"] != float64(7) {
		t.Fatalf("send body = %+v", sendBody)
	}
}

func TestBridgeErrorFormattedOutputIsBounded(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"error": map[string]string{
				"code":    "platform_error",
				"message": strings.Repeat("错", 1000),
			},
		})
	}))
	defer server.Close()
	client, err := NewClient(server.URL)
	if err != nil {
		t.Fatalf("NewClient() error = %v", err)
	}
	err = client.Send(context.Background(), SendRequest{
		AccountKey: "acct:false", TargetType: "c2c", TargetID: "user",
		Text: "body", TimeoutSeconds: 5,
	})
	if err == nil {
		t.Fatal("Send() error = nil")
	}
	message := err.Error()
	if len(message) > maxErrorBytes {
		t.Fatalf("formatted BridgeError length = %d, want <= %d", len(message), maxErrorBytes)
	}
	if !utf8.ValidString(message) {
		t.Fatalf("formatted BridgeError is not valid UTF-8: %q", message)
	}
}

func TestClientErrorsAreRedactedBoundedAndRejectRedirects(t *testing.T) {
	ctx := context.Background()
	errorServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = io.WriteString(w, `{"error":{"code":"bridge_busy","message":"busy for super-secret-value access_token=abc123"}}`)
	}))
	defer errorServer.Close()
	errorClient, _ := NewClient(errorServer.URL)

	err := errorClient.Send(ctx, SendRequest{
		AccountKey: "acct:false", TargetType: "c2c", TargetID: "user",
		Text: "super-secret-value", TimeoutSeconds: 5,
	})
	var bridgeErr *BridgeError
	if !errors.As(err, &bridgeErr) {
		t.Fatalf("Send error type = %T (%v), want *BridgeError", err, err)
	}
	if bridgeErr.StatusCode != http.StatusServiceUnavailable || bridgeErr.Code != "bridge_busy" {
		t.Fatalf("BridgeError = %+v", bridgeErr)
	}
	if strings.Contains(bridgeErr.Message, "super-secret-value") || strings.Contains(bridgeErr.Message, "abc123") {
		t.Fatalf("BridgeError message leaked secret: %q", bridgeErr.Message)
	}
	if len(bridgeErr.Message) > maxErrorBytes {
		t.Fatalf("BridgeError message length = %d, want <= %d", len(bridgeErr.Message), maxErrorBytes)
	}

	err = errorClient.PutAccount(ctx, "acct:false", AccountCredentials{
		AppID: "1000000001", ClientSecret: "super-secret-value", Sandbox: false,
	})
	if !errors.As(err, &bridgeErr) || strings.Contains(bridgeErr.Message, "super-secret-value") {
		t.Fatalf("PutAccount error = %v", err)
	}

	var redirectedHits atomic.Int32
	redirectServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		redirectedHits.Add(1)
		http.Redirect(w, r, "/internal/qqbot/send", http.StatusFound)
	}))
	defer redirectServer.Close()
	redirectClient, _ := NewClient(redirectServer.URL)
	if err := redirectClient.Send(ctx, SendRequest{AccountKey: "acct:false", TargetType: "c2c", TargetID: "u", Text: "x", TimeoutSeconds: 1}); err == nil {
		t.Fatal("redirect was followed or accepted")
	}
	if redirectedHits.Load() != 1 {
		t.Fatalf("redirect server hits = %d, want 1 (no follow)", redirectedHits.Load())
	}

	hugeServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, strings.Repeat("a", maxResponseBytes+1))
	}))
	defer hugeServer.Close()
	hugeClient, _ := NewClient(hugeServer.URL)
	if err := hugeClient.Send(ctx, SendRequest{AccountKey: "acct:false", TargetType: "c2c", TargetID: "u", Text: "x", TimeoutSeconds: 1}); err == nil || !strings.Contains(err.Error(), "too large") {
		t.Fatalf("oversized response error = %v, want too large", err)
	}

	malformedServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
		_, _ = io.WriteString(w, "not-json "+strings.Repeat("z", 1000))
	}))
	defer malformedServer.Close()
	malformedClient, _ := NewClient(malformedServer.URL)
	err = malformedClient.Send(ctx, SendRequest{AccountKey: "acct:false", TargetType: "c2c", TargetID: "u", Text: "x", TimeoutSeconds: 1})
	if !errors.As(err, &bridgeErr) || bridgeErr.StatusCode != http.StatusBadGateway || bridgeErr.Code == "" || len(bridgeErr.Message) > maxErrorBytes {
		t.Fatalf("malformed error = %#v", err)
	}
}
