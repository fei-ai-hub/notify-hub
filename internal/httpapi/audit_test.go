package httpapi_test

import (
	"bytes"
	"encoding/json"
	"io"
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
	cfg := config.Config{}
	seedTestAdminKey(t, st, testAPIKey)
	creds := newTestCredentials(t, st, cfg)
	server := httptest.NewServer(httpapi.NewRouter(cfg, svc, creds, logger))
	t.Cleanup(server.Close)

	senderBody := `{"name":"mail-sender","config":{
		"host":"smtp.example.com","port":587,
		"username":"notify","password":"super-secret",
		"from":"notify@example.com","tls_mode":"starttls"
	}}`
	req, err := http.NewRequest(http.MethodPost, server.URL+"/api/v1/senders", bytes.NewReader([]byte(senderBody)))
	if err != nil {
		t.Fatalf("build sender request: %v", err)
	}
	req.Header.Set("X-API-Key", testAPIKey)
	req.Header.Set("Content-Type", "application/json")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("create sender: %v", err)
	}
	senderPayload, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create sender status = %d, body = %s, want 201", resp.StatusCode, senderPayload)
	}
	var sender struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(senderPayload, &sender); err != nil || sender.ID == "" {
		t.Fatalf("decode sender: %v body=%s", err, senderPayload)
	}

	body := `{"name":"mail","type":"email","config":{"sender_id":"` + sender.ID + `","to":["ops@example.com"]}}`
	req, err = http.NewRequest(http.MethodPost, server.URL+"/api/v1/channels", bytes.NewReader([]byte(body)))
	if err != nil {
		t.Fatalf("build request: %v", err)
	}
	req.Header.Set("X-API-Key", testAPIKey)
	req.Header.Set("Content-Type", "application/json")

	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("create channel: %v", err)
	}
	channelPayload, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create status = %d, body = %s, want 201", resp.StatusCode, channelPayload)
	}
	var channel struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(channelPayload, &channel); err != nil || channel.ID == "" {
		t.Fatalf("decode channel response: %v body=%s", err, channelPayload)
	}

	appBody := `{"name":"audit-app"}`
	req, err = http.NewRequest(http.MethodPost, server.URL+"/api/v1/applications", bytes.NewReader([]byte(appBody)))
	if err != nil {
		t.Fatalf("build application request: %v", err)
	}
	req.Header.Set("X-API-Key", testAPIKey)
	req.Header.Set("Content-Type", "application/json")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("create application: %v", err)
	}
	appPayload, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create application status = %d, body = %s, want 201", resp.StatusCode, appPayload)
	}
	var app struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(appPayload, &app); err != nil || app.ID == "" {
		t.Fatalf("decode application response: %v body=%s", err, appPayload)
	}

	routeBody := `{"application_id":"` + app.ID + `","name":"audit-route","channels":[{"channel_id":"` + channel.ID + `"}]}`
	req, err = http.NewRequest(http.MethodPost, server.URL+"/api/v1/routes", bytes.NewReader([]byte(routeBody)))
	if err != nil {
		t.Fatalf("build route request: %v", err)
	}
	req.Header.Set("X-API-Key", testAPIKey)
	req.Header.Set("Content-Type", "application/json")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("create route: %v", err)
	}
	routePayload, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create route status = %d, body = %s, want 201", resp.StatusCode, routePayload)
	}
	var route struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(routePayload, &route); err != nil || route.ID == "" {
		t.Fatalf("decode route response: %v body=%s", err, routePayload)
	}

	sendKeyBody := `{"application_id":"` + app.ID + `","route_id":"` + route.ID + `","name":"audit-key"}`
	req, err = http.NewRequest(http.MethodPost, server.URL+"/api/v1/send-keys", bytes.NewReader([]byte(sendKeyBody)))
	if err != nil {
		t.Fatalf("build send key request: %v", err)
	}
	req.Header.Set("X-API-Key", testAPIKey)
	req.Header.Set("Content-Type", "application/json")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("create send key: %v", err)
	}
	sendKeyPayload, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create send key status = %d, body = %s, want 201", resp.StatusCode, sendKeyPayload)
	}
	var sendKey struct {
		ID     string `json:"id"`
		APIKey string `json:"api_key"`
	}
	if err := json.Unmarshal(sendKeyPayload, &sendKey); err != nil || sendKey.ID == "" || sendKey.APIKey == "" {
		t.Fatalf("decode send key response: %v", err)
	}
	routeUpdateBody := `{"name":"audit-route-renamed","enabled":false}`
	req, err = http.NewRequest(http.MethodPatch, server.URL+"/api/v1/routes/"+route.ID, bytes.NewReader([]byte(routeUpdateBody)))
	if err != nil {
		t.Fatalf("build route update request: %v", err)
	}
	req.Header.Set("X-API-Key", testAPIKey)
	req.Header.Set("Content-Type", "application/json")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("update route: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("update route status = %d, want 200", resp.StatusCode)
	}
	sendKeyUpdateBody := `{"route_id":"` + route.ID + `"}`
	req, err = http.NewRequest(http.MethodPatch, server.URL+"/api/v1/send-keys/"+sendKey.ID, bytes.NewReader([]byte(sendKeyUpdateBody)))
	if err != nil {
		t.Fatalf("build send key update request: %v", err)
	}
	req.Header.Set("X-API-Key", testAPIKey)
	req.Header.Set("Content-Type", "application/json")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("update send key: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("update send key status = %d, want 200", resp.StatusCode)
	}
	req, err = http.NewRequest(http.MethodDelete, server.URL+"/api/v1/send-keys/"+sendKey.ID, nil)
	if err != nil {
		t.Fatalf("build delete send key request: %v", err)
	}
	req.Header.Set("X-API-Key", testAPIKey)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("delete send key: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("delete send key status = %d, want 204", resp.StatusCode)
	}

	adminKeyBody := `{"name":"audit-admin-key"}`
	req, err = http.NewRequest(http.MethodPost, server.URL+"/api/v1/admin-keys", bytes.NewReader([]byte(adminKeyBody)))
	if err != nil {
		t.Fatalf("build admin key request: %v", err)
	}
	req.Header.Set("X-API-Key", testAPIKey)
	req.Header.Set("Content-Type", "application/json")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("create admin key: %v", err)
	}
	adminKeyPayload, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create admin key status = %d, want 201", resp.StatusCode)
	}
	var adminKey struct {
		ID     string `json:"id"`
		APIKey string `json:"api_key"`
	}
	if err := json.Unmarshal(adminKeyPayload, &adminKey); err != nil || adminKey.ID == "" || adminKey.APIKey == "" {
		t.Fatalf("decode admin key response: %v", err)
	}
	req, err = http.NewRequest(http.MethodDelete, server.URL+"/api/v1/admin-keys/"+adminKey.ID, nil)
	if err != nil {
		t.Fatalf("build delete admin key request: %v", err)
	}
	req.Header.Set("X-API-Key", testAPIKey)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("delete admin key: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("delete admin key status = %d, want 204", resp.StatusCode)
	}

	logged := logs.String()
	if !strings.Contains(logged, "sender audit") || !strings.Contains(logged, "channel audit") ||
		!strings.Contains(logged, "application audit") || !strings.Contains(logged, "route audit") ||
		!strings.Contains(logged, "send key audit") || !strings.Contains(logged, "admin key audit") ||
		!strings.Contains(logged, "action=create") || !strings.Contains(logged, "action=delete") ||
		!strings.Contains(logged, "application_id="+app.ID) || !strings.Contains(logged, "route_id="+route.ID) {
		t.Fatalf("audit log missing: %s", logged)
	}
	deleteAuditFound := false
	for _, line := range strings.Split(strings.TrimSpace(logged), "\n") {
		if strings.Contains(line, "send key audit") && strings.Contains(line, "action=delete") {
			deleteAuditFound = true
			if !strings.Contains(line, "application_id="+app.ID) {
				t.Fatalf("delete send key audit missing application_id: %s", line)
			}
		}
	}
	if !deleteAuditFound {
		t.Fatalf("audit log missing delete send key event: %s", logged)
	}
	routeUpdateAuditFound := false
	sendKeyUpdateAuditFound := false
	for _, line := range strings.Split(strings.TrimSpace(logged), "\n") {
		if strings.Contains(line, "route audit") && strings.Contains(line, "action=update") {
			routeUpdateAuditFound = strings.Contains(line, "route_id="+route.ID)
		}
		if strings.Contains(line, "send key audit") && strings.Contains(line, "action=update") {
			sendKeyUpdateAuditFound = strings.Contains(line, "send_key_id="+sendKey.ID) &&
				strings.Contains(line, "route_id="+route.ID)
		}
	}
	if !routeUpdateAuditFound || !sendKeyUpdateAuditFound {
		t.Fatalf("audit log missing update events: route=%t sendKey=%t\n%s", routeUpdateAuditFound, sendKeyUpdateAuditFound, logged)
	}
	if strings.Contains(logged, "super-secret") || strings.Contains(logged, sendKey.APIKey) ||
		strings.Contains(logged, adminKey.APIKey) || strings.Contains(logged, "ops@example.com") {
		t.Fatalf("audit log leaked a secret or channel config: %s", logged)
	}
}
