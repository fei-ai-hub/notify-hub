package httpapi_test

import (
	"bytes"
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
	"notify-hub/internal/model"
	"notify-hub/internal/service"
	"notify-hub/internal/store"
)

type qqBotAccountView struct {
	ID           string    `json:"id"`
	Name         string    `json:"name"`
	AppID        string    `json:"app_id"`
	ClientSecret string    `json:"client_secret"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
}

func TestQQBotAccountAdminAPICRUDAndRedaction(t *testing.T) {
	api := newTestAPI(t)

	resp, data := api.do(http.MethodPost, "/api/v1/qqbot-accounts", map[string]any{
		"name": "  ops-bot  ", "app_id": " 1000000001 ", "client_secret": "  super-secret-value  ",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create account status = %d, body = %s", resp.StatusCode, data)
	}
	if strings.Contains(string(data), "super-secret-value") {
		t.Fatalf("create response leaked secret: %s", data)
	}
	created := decode[qqBotAccountView](t, data)
	if created.ID == "" || created.Name != "ops-bot" || created.AppID != "1000000001" ||
		created.ClientSecret != channel.RedactedValue {
		t.Fatalf("created account = %+v", created)
	}
	stored, err := api.st.GetQQBotAccount(t.Context(), created.ID)
	if err != nil {
		t.Fatalf("get stored account: %v", err)
	}
	if stored.ClientSecret != "super-secret-value" {
		t.Fatalf("stored secret = %q", stored.ClientSecret)
	}

	resp, data = api.do(http.MethodGet, "/api/v1/qqbot-accounts", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list accounts status = %d, body = %s", resp.StatusCode, data)
	}
	if strings.Contains(string(data), "super-secret-value") {
		t.Fatalf("list response leaked secret: %s", data)
	}
	list := decode[struct {
		Items []qqBotAccountView `json:"items"`
	}](t, data)
	if len(list.Items) != 1 || list.Items[0].ID != created.ID || list.Items[0].ClientSecret != channel.RedactedValue {
		t.Fatalf("list = %+v", list)
	}

	resp, data = api.do(http.MethodGet, "/api/v1/qqbot-accounts/"+created.ID, nil)
	if resp.StatusCode != http.StatusOK || strings.Contains(string(data), "super-secret-value") {
		t.Fatalf("get account = %d %s", resp.StatusCode, data)
	}

	// PATCH name only preserves the existing secret.
	resp, data = api.do(http.MethodPatch, "/api/v1/qqbot-accounts/"+created.ID, map[string]any{
		"name": "ops-bot-2",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("patch name status = %d, body = %s", resp.StatusCode, data)
	}
	patched := decode[qqBotAccountView](t, data)
	if patched.Name != "ops-bot-2" || patched.ClientSecret != channel.RedactedValue {
		t.Fatalf("patched = %+v", patched)
	}
	stored, _ = api.st.GetQQBotAccount(t.Context(), created.ID)
	if stored.ClientSecret != "super-secret-value" {
		t.Fatalf("PATCH name changed secret: %q", stored.ClientSecret)
	}

	// PATCH "***" preserves the existing secret.
	resp, data = api.do(http.MethodPatch, "/api/v1/qqbot-accounts/"+created.ID, map[string]any{
		"client_secret": channel.RedactedValue,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("patch redacted secret status = %d, body = %s", resp.StatusCode, data)
	}
	stored, _ = api.st.GetQQBotAccount(t.Context(), created.ID)
	if stored.ClientSecret != "super-secret-value" {
		t.Fatalf("PATCH *** changed secret: %q", stored.ClientSecret)
	}

	// PATCH new secret replaces it.
	resp, data = api.do(http.MethodPatch, "/api/v1/qqbot-accounts/"+created.ID, map[string]any{
		"client_secret": "rotated-secret-value",
	})
	if resp.StatusCode != http.StatusOK || strings.Contains(string(data), "rotated-secret-value") {
		t.Fatalf("patch new secret = %d %s", resp.StatusCode, data)
	}
	stored, _ = api.st.GetQQBotAccount(t.Context(), created.ID)
	if stored.ClientSecret != "rotated-secret-value" {
		t.Fatalf("PATCH new secret stored = %q", stored.ClientSecret)
	}

	// app_id is immutable and its presence in PATCH is always rejected.
	for _, body := range []map[string]any{
		{"app_id": "1000000001"},
		{"app_id": "1000000002"},
		{"app_id": nil},
	} {
		resp, data = api.do(http.MethodPatch, "/api/v1/qqbot-accounts/"+created.ID, body)
		if resp.StatusCode != http.StatusBadRequest || errorCode(t, data) != "invalid_request" {
			t.Fatalf("patch app_id %v = %d %s, want 400 invalid_request", body, resp.StatusCode, data)
		}
	}

	// Duplicate name/app_id and validation failures.
	for _, tc := range []struct {
		name string
		body map[string]any
		code int
		err  string
	}{
		{name: "duplicate name", body: map[string]any{"name": "ops-bot-2", "app_id": "1000000002", "client_secret": "secret"}, code: http.StatusConflict, err: "conflict"},
		{name: "duplicate app id", body: map[string]any{"name": "other", "app_id": "1000000001", "client_secret": "secret"}, code: http.StatusConflict, err: "conflict"},
		{name: "blank name", body: map[string]any{"name": " ", "app_id": "1000000003", "client_secret": "secret"}, code: http.StatusBadRequest, err: "invalid_request"},
		{name: "long name", body: map[string]any{"name": strings.Repeat("a", 101), "app_id": "1000000003", "client_secret": "secret"}, code: http.StatusBadRequest, err: "invalid_request"},
		{name: "non numeric app id", body: map[string]any{"name": "n", "app_id": "abc", "client_secret": "secret"}, code: http.StatusBadRequest, err: "invalid_request"},
		{name: "long app id", body: map[string]any{"name": "l", "app_id": strings.Repeat("1", 65), "client_secret": "secret"}, code: http.StatusBadRequest, err: "invalid_request"},
		{name: "blank secret", body: map[string]any{"name": "s", "app_id": "1000000003", "client_secret": "  "}, code: http.StatusBadRequest, err: "invalid_request"},
		{name: "control secret", body: map[string]any{"name": "c", "app_id": "1000000003", "client_secret": "bad\u0000secret"}, code: http.StatusBadRequest, err: "invalid_request"},
		{name: "literal redacted create", body: map[string]any{"name": "r", "app_id": "1000000003", "client_secret": "***"}, code: http.StatusBadRequest, err: "invalid_request"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resp, data := api.do(http.MethodPost, "/api/v1/qqbot-accounts", tc.body)
			if resp.StatusCode != tc.code || errorCode(t, data) != tc.err {
				t.Fatalf("create = %d %s, want %d %s", resp.StatusCode, data, tc.code, tc.err)
			}
		})
	}

	// Delete protection while referenced by a qq_bot channel.
	channelResp, channelData := api.do(http.MethodPost, "/api/v1/channels", map[string]any{
		"name": "ops-qq-group", "type": "qq_bot",
		"config": map[string]any{
			"account_id": created.ID, "target_type": "group", "target_id": "group-openid",
		},
	})
	if channelResp.StatusCode != http.StatusCreated {
		t.Fatalf("create qq_bot channel = %d %s", channelResp.StatusCode, channelData)
	}
	channelID := decode[model.Channel](t, channelData).ID
	resp, data = api.do(http.MethodDelete, "/api/v1/qqbot-accounts/"+created.ID, nil)
	if resp.StatusCode != http.StatusConflict || errorCode(t, data) != "qq_bot_account_in_use" {
		t.Fatalf("delete in-use account = %d %s", resp.StatusCode, data)
	}
	resp, data = api.do(http.MethodDelete, "/api/v1/channels/"+channelID, nil)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("delete qq_bot channel = %d %s", resp.StatusCode, data)
	}
	resp, data = api.do(http.MethodDelete, "/api/v1/qqbot-accounts/"+created.ID, nil)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("delete account after channel = %d %s", resp.StatusCode, data)
	}
	resp, data = api.do(http.MethodGet, "/api/v1/qqbot-accounts/"+created.ID, nil)
	if resp.StatusCode != http.StatusNotFound || errorCode(t, data) != "qq_bot_account_not_found" {
		t.Fatalf("get deleted account = %d %s", resp.StatusCode, data)
	}
	for _, method := range []string{http.MethodPatch, http.MethodDelete} {
		resp, data = api.do(method, "/api/v1/qqbot-accounts/missing", map[string]any{"name": "x"})
		if resp.StatusCode != http.StatusNotFound || errorCode(t, data) != "qq_bot_account_not_found" {
			t.Fatalf("%s missing account = %d %s", method, resp.StatusCode, data)
		}
	}
}

func TestQQBotAccountEndpointsAllowSessionAdminAndRejectSendKeys(t *testing.T) {
	api := newTestAPI(t)

	// Send keys must be rejected.
	appID := createTestApplication(t, api, "qqbot-send-key-app")
	channelID := createTestChannelID(t, api, "qqbot-log", "log", map[string]any{"level": "info"})
	routeID := createTestRouteForChannel(t, api, appID, "qqbot-send-key-route", channelID, "info")
	_, sendKey := createTestSendKey(t, api, appID, routeID, "qqbot-send-key")
	for _, target := range []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/api/v1/qqbot-accounts"},
		{http.MethodPost, "/api/v1/qqbot-accounts"},
		{http.MethodGet, "/api/v1/qqbot-accounts/x"},
		{http.MethodPatch, "/api/v1/qqbot-accounts/x"},
		{http.MethodDelete, "/api/v1/qqbot-accounts/x"},
	} {
		resp, _ := api.doWithKey(target.method, target.path, map[string]any{}, sendKey)
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("send key %s %s status = %d, want 403", target.method, target.path, resp.StatusCode)
		}
	}

	// Logged-in session admin with CSRF can create and list accounts.
	client := newSessionTestClient(t)
	resp, data := sessionRequest(t, client, http.MethodPost, api.baseURL+"/api/v1/session", map[string]string{
		"username": "admin", "password": "notify-hub",
	}, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("login status = %d, body = %s", resp.StatusCode, data)
	}
	login := decode[sessionPayload](t, data)
	for _, header := range []map[string]string{
		nil,
		{"X-CSRF-Token": login.CSRFToken},
	} {
		resp, data = sessionRequest(t, client, http.MethodPost, api.baseURL+"/api/v1/session/password", map[string]string{
			"current_password": "notify-hub", "new_password": "new-admin-password-123",
		}, header)
		if header == nil {
			if resp.StatusCode != http.StatusForbidden {
				t.Fatalf("password change without CSRF = %d %s", resp.StatusCode, data)
			}
			continue
		}
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("password change = %d %s", resp.StatusCode, data)
		}
		login = decode[sessionPayload](t, data)
	}
	csrf := map[string]string{"X-CSRF-Token": login.CSRFToken}
	resp, data = sessionRequest(t, client, http.MethodPost, api.baseURL+"/api/v1/qqbot-accounts", map[string]any{
		"name": "session-bot", "app_id": "1000000010", "client_secret": "session-bot-secret",
	}, csrf)
	if resp.StatusCode != http.StatusCreated || strings.Contains(string(data), "session-bot-secret") {
		t.Fatalf("session create account = %d %s", resp.StatusCode, data)
	}
	resp, data = sessionRequest(t, client, http.MethodGet, api.baseURL+"/api/v1/qqbot-accounts", nil, nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(data), "session-bot") || strings.Contains(string(data), "session-bot-secret") {
		t.Fatalf("session list accounts = %d %s", resp.StatusCode, data)
	}
}

func TestQQBotAccountAuditOmitsSecret(t *testing.T) {
	var logs bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logs, nil))
	st, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "qqbot-audit.db"), testStoreKey)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	seedTestAdminKey(t, st, testAPIKey)
	svc := service.New(st, channel.NewRegistry(logger), logger, 5*time.Second, 0)
	creds := newTestCredentials(t, st, config.Config{})
	server := httptest.NewServer(httpapi.NewRouter(config.Config{}, svc, creds, logger))
	t.Cleanup(server.Close)

	body := bytes.NewBufferString(`{"name":"audit-bot","app_id":"1000000011","client_secret":"audit-secret-value"}`)
	req, err := http.NewRequest(http.MethodPost, server.URL+"/api/v1/qqbot-accounts", body)
	if err != nil {
		t.Fatalf("build request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-API-Key", testAPIKey)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("create account: %v", err)
	}
	_, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create account status = %d", resp.StatusCode)
	}
	if strings.Contains(logs.String(), "audit-secret-value") {
		t.Fatalf("audit logs leaked secret: %s", logs.String())
	}
	if !strings.Contains(logs.String(), "qq bot account audit") {
		t.Fatalf("audit log missing account audit entry: %s", logs.String())
	}
}
