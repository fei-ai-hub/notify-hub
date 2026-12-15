package httpapi_test

import (
	"bytes"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"notify-hub/internal/config"
	"notify-hub/internal/httpapi"
)

func newTestRouterForLogging(t *testing.T, cfg config.Config) (*httptest.ResponseRecorder, string) {
	t.Helper()

	var logs bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logs, nil))
	router := httpapi.NewRouter(cfg, nil, nil, logger)

	req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	req.RemoteAddr = "192.0.2.10:4321"
	req.Header.Set("X-Forwarded-For", "203.0.113.7")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	return rec, logs.String()
}

func TestClientIPIgnoresForwardedHeadersByDefault(t *testing.T) {
	rec, logs := newTestRouterForLogging(t, config.Config{AdminAPIKey: "key"})
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	if !strings.Contains(logs, "client_ip=192.0.2.10") {
		t.Fatalf("access log does not use the remote address: %s", logs)
	}
	if strings.Contains(logs, "203.0.113.7") {
		t.Fatalf("access log trusted a spoofed X-Forwarded-For: %s", logs)
	}
}

func TestClientIPUsesConfiguredTrustedProxy(t *testing.T) {
	rec, logs := newTestRouterForLogging(t, config.Config{
		AdminAPIKey:    "key",
		TrustedProxies: []string{"192.0.2.0/24"},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	if !strings.Contains(logs, "client_ip=203.0.113.7") {
		t.Fatalf("access log did not use the forwarded address: %s", logs)
	}
}
