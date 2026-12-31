package httpapi_test

import (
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
	"notify-hub/internal/model"
	"notify-hub/internal/qqbot"
	"notify-hub/internal/service"
	"notify-hub/internal/store"
)

func qqbotTestAccount(id string, now time.Time) *model.QQBotAccount {
	return &model.QQBotAccount{
		ID: id, Name: "bot-" + id, AppID: "1000000001", ClientSecret: "runtime-test-secret",
		CreatedAt: now, UpdatedAt: now,
	}
}

func newQQBotRuntimeAPI(t *testing.T, bridgeURL string) (*testAPI, *service.Service) {
	t.Helper()
	st, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "qqbot-runtime-api.db"), testStoreKey)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	seedTestAdminKey(t, st, testAPIKey)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	registry, err := channel.NewRegistryWithPolicy(logger, nil)
	if err != nil {
		t.Fatalf("NewRegistryWithPolicy() error = %v", err)
	}
	client, err := qqbot.NewClient(bridgeURL)
	if err != nil {
		t.Fatalf("NewClient() error = %v", err)
	}
	svc := service.New(st, registry, logger, 5*time.Second, 0)
	svc.SetQQBotBridgeClient(client)
	creds := newTestCredentials(t, st, config.Config{})
	apiServer := httptest.NewServer(httpapi.NewRouter(config.Config{}, svc, creds, logger))
	t.Cleanup(apiServer.Close)
	return &testAPI{baseURL: apiServer.URL, st: st, t: t}, svc
}

func TestQQBotChannelRuntimeAPITargetsAndStatus(t *testing.T) {
	var paths []string
	bridge := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/internal/qqbot/accounts/acct-1:true/observed-targets":
			_, _ = w.Write([]byte(`{"groups":[{"id":"group-openid-1","last_seen_at":"2026-12-31T12:00:00Z"}],"c2c":[{"id":"user-openid-1","last_seen_at":"2026-12-31T12:01:00Z"}]}`))
		case "/internal/qqbot/accounts/acct-1:true/status":
			_, _ = w.Write([]byte(`{"account_key":"acct-1:true","state":"connected","last_error":"token=abc123"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer bridge.Close()
	api, svc := newQQBotRuntimeAPI(t, bridge.URL)
	ctx := t.Context()

	now := time.Now().UTC()
	if err := api.st.CreateQQBotAccount(ctx, qqbotTestAccount("acct-1", now)); err != nil {
		t.Fatalf("seed qq bot account: %v", err)
	}
	qqChannel, err := svc.CreateChannel(ctx, service.ChannelInput{
		Name: "runtime-qq", Type: "qq_bot",
		Config: json.RawMessage(`{"account_id":"acct-1","target_type":"group","target_id":"group-openid","sandbox":true}`),
	})
	if err != nil {
		t.Fatalf("create qq channel: %v", err)
	}
	logChannel, err := svc.CreateChannel(ctx, service.ChannelInput{
		Name: "runtime-log", Type: "log", Config: json.RawMessage(`{"level":"info"}`),
	})
	if err != nil {
		t.Fatalf("create log channel: %v", err)
	}

	resp, data := api.do(http.MethodGet, "/api/v1/channels/"+qqChannel.ID+"/qqbot-targets", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("get qqbot targets = %d %s", resp.StatusCode, data)
	}
	var targets struct {
		Groups []struct {
			ID         string    `json:"id"`
			LastSeenAt time.Time `json:"last_seen_at"`
		} `json:"groups"`
		C2C []struct {
			ID         string    `json:"id"`
			LastSeenAt time.Time `json:"last_seen_at"`
		} `json:"c2c"`
	}
	if err := json.Unmarshal(data, &targets); err != nil {
		t.Fatalf("decode targets: %v\n%s", err, data)
	}
	if len(targets.Groups) != 1 || targets.Groups[0].ID != "group-openid-1" ||
		len(targets.C2C) != 1 || targets.C2C[0].ID != "user-openid-1" {
		t.Fatalf("targets = %s", data)
	}

	resp, data = api.do(http.MethodGet, "/api/v1/channels/"+qqChannel.ID+"/qqbot-status", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("get qqbot status = %d %s", resp.StatusCode, data)
	}
	if strings.Contains(string(data), "abc123") {
		t.Fatalf("status response leaked token: %s", data)
	}
	if !strings.Contains(string(data), `"state":"connected"`) {
		t.Fatalf("status response = %s", data)
	}

	resp, data = api.do(http.MethodGet, "/api/v1/channels/"+logChannel.ID+"/qqbot-targets", nil)
	if resp.StatusCode != http.StatusBadRequest || errorCode(t, data) != "invalid_request" {
		t.Fatalf("targets on non-qq channel = %d %s", resp.StatusCode, data)
	}
	resp, data = api.do(http.MethodGet, "/api/v1/channels/"+logChannel.ID+"/qqbot-status", nil)
	if resp.StatusCode != http.StatusBadRequest || errorCode(t, data) != "invalid_request" {
		t.Fatalf("status on non-qq channel = %d %s", resp.StatusCode, data)
	}
	resp, data = api.do(http.MethodGet, "/api/v1/channels/missing/qqbot-targets", nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("targets on missing channel = %d %s", resp.StatusCode, data)
	}
	resp, data = api.doWithKey(http.MethodGet, "/api/v1/channels/"+qqChannel.ID+"/qqbot-targets", nil, "")
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("targets unauthenticated = %d %s", resp.StatusCode, data)
	}
}

func TestQQBotChannelRuntimeAPIBridgeUnavailable(t *testing.T) {
	api, svc := newQQBotRuntimeAPI(t, "http://127.0.0.1:1")
	ctx := t.Context()
	if err := api.st.CreateQQBotAccount(ctx, qqbotTestAccount("acct-1", time.Now().UTC())); err != nil {
		t.Fatalf("seed qq bot account: %v", err)
	}
	qqChannel, err := svc.CreateChannel(ctx, service.ChannelInput{
		Name: "runtime-qq", Type: "qq_bot",
		Config: json.RawMessage(`{"account_id":"acct-1","target_type":"group","target_id":"group-openid"}`),
	})
	if err != nil {
		t.Fatalf("create qq channel: %v", err)
	}
	for _, path := range []string{"/qqbot-targets", "/qqbot-status"} {
		resp, data := api.do(http.MethodGet, "/api/v1/channels/"+qqChannel.ID+path, nil)
		if resp.StatusCode != http.StatusServiceUnavailable || errorCode(t, data) != "qq_bot_bridge_unavailable" {
			t.Fatalf("%s with bridge down = %d %s", path, resp.StatusCode, data)
		}
	}
}
