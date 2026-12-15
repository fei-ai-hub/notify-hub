package httpapi_test

import (
	"bytes"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"notify-hub/internal/channel"
	"notify-hub/internal/config"
	"notify-hub/internal/httpapi"
	"notify-hub/internal/service"
	"notify-hub/internal/store"
)

func TestChannelAuditLogOmitsSecrets(t *testing.T) {
	var logs bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logs, nil))

	st, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "audit.db"), testStoreKey)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() {
		if err := st.Close(); err != nil {
			t.Errorf("close store: %v", err)
		}
	})

	svc := service.New(st, channel.NewRegistry(logger), logger, 5*time.Second, 0)
	cfg := config.Config{AdminAPIKey: testAPIKey}
	creds := newTestCredentials(t, st, cfg)
	server := httptest.NewServer(httpapi.NewRouter(cfg, svc, creds, logger))
	t.Cleanup(server.Close)

	body := `{"name":"mail","type":"email","config":{
		"host":"smtp.example.com","port":587,
		"username":"notify","password":"super-secret",
		"from":"notify@example.com","to":["ops@example.com"]
	}}`
	req, err := http.NewRequest(http.MethodPost, server.URL+"/api/v1/channels", bytes.NewReader([]byte(body)))
	if err != nil {
		t.Fatalf("build request: %v", err)
	}
	req.Header.Set("X-API-Key", testAPIKey)
	req.Header.Set("Content-Type", "application/json")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("create channel: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create status = %d, want 201", resp.StatusCode)
	}

	logged := logs.String()
	if !strings.Contains(logged, "channel audit") || !strings.Contains(logged, "action=create") {
		t.Fatalf("audit log missing: %s", logged)
	}
	if strings.Contains(logged, "super-secret") {
		t.Fatalf("audit log leaked the channel password: %s", logged)
	}
}
