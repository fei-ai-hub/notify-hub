package httpapi_test

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"notify-hub/internal/channel"
	"notify-hub/internal/config"
	"notify-hub/internal/httpapi"
	"notify-hub/internal/model"
	"notify-hub/internal/service"
	"notify-hub/internal/store"
)

const testAPIKey = "test-key"

type testAPI struct {
	baseURL string
	t       *testing.T
}

func newTestAPI(t *testing.T) *testAPI {
	t.Helper()

	st, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "api.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() {
		if err := st.Close(); err != nil {
			t.Errorf("close store: %v", err)
		}
	})

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	svc := service.New(st, channel.NewRegistry(logger), logger, 5*time.Second)
	router := httpapi.NewRouter(config.Config{APIKey: testAPIKey}, svc, logger)

	server := httptest.NewServer(router)
	t.Cleanup(server.Close)
	return &testAPI{baseURL: server.URL, t: t}
}

func (a *testAPI) do(method, path string, body any) (*http.Response, []byte) {
	a.t.Helper()
	return a.doWithKey(method, path, body, testAPIKey)
}

func (a *testAPI) doWithKey(method, path string, body any, apiKey string) (*http.Response, []byte) {
	a.t.Helper()

	var reader io.Reader
	if body != nil {
		payload, err := json.Marshal(body)
		if err != nil {
			a.t.Fatalf("marshal body: %v", err)
		}
		reader = bytes.NewReader(payload)
	}

	req, err := http.NewRequest(method, a.baseURL+path, reader)
	if err != nil {
		a.t.Fatalf("build request: %v", err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if apiKey != "" {
		req.Header.Set("X-API-Key", apiKey)
	}

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		a.t.Fatalf("request %s %s: %v", method, path, err)
	}
	defer resp.Body.Close()

	data, err := io.ReadAll(resp.Body)
	if err != nil {
		a.t.Fatalf("read response: %v", err)
	}
	return resp, data
}

func decode[T any](t *testing.T, data []byte) T {
	t.Helper()
	var value T
	if err := json.Unmarshal(data, &value); err != nil {
		t.Fatalf("decode response: %v\n%s", err, data)
	}
	return value
}

func TestHealthAndAuthentication(t *testing.T) {
	api := newTestAPI(t)

	resp, _ := api.doWithKey(http.MethodGet, "/healthz", nil, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("healthz status = %d, want 200", resp.StatusCode)
	}

	resp, _ = api.doWithKey(http.MethodGet, "/api/v1/channels", nil, "")
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated status = %d, want 401", resp.StatusCode)
	}

	resp, _ = api.doWithKey(http.MethodGet, "/api/v1/channels", nil, "wrong-key")
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("wrong key status = %d, want 401", resp.StatusCode)
	}

	resp, _ = api.do(http.MethodGet, "/api/v1/channels", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("authenticated status = %d, want 200", resp.StatusCode)
	}
}

func TestNotificationFlow(t *testing.T) {
	api := newTestAPI(t)

	// Create a log channel.
	resp, data := api.do(http.MethodPost, "/api/v1/channels", map[string]any{
		"name":   "local-log",
		"type":   "log",
		"config": map[string]string{"level": "info"},
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create channel status = %d, body = %s", resp.StatusCode, data)
	}
	createdChannel := decode[model.Channel](t, data)
	if createdChannel.ID == "" || !createdChannel.Enabled {
		t.Fatalf("unexpected channel: %+v", createdChannel)
	}

	// Duplicate channel name conflicts.
	resp, _ = api.do(http.MethodPost, "/api/v1/channels", map[string]any{
		"name":   "local-log",
		"type":   "log",
		"config": map[string]string{"level": "info"},
	})
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("duplicate channel status = %d, want 409", resp.StatusCode)
	}

	// Send to the channel by name.
	resp, data = api.do(http.MethodPost, "/api/v1/notifications", map[string]any{
		"title":    "部署完成",
		"content":  "notify-hub v0.1.0 已上线",
		"severity": "warning",
		"metadata": map[string]string{"env": "test"},
		"channels": []string{"local-log"},
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("send notification status = %d, body = %s", resp.StatusCode, data)
	}
	notification := decode[model.Notification](t, data)
	if notification.Status != model.StatusSuccess {
		t.Fatalf("notification status = %q, want success", notification.Status)
	}
	if len(notification.Deliveries) != 1 || notification.Deliveries[0].Status != model.DeliveryStatusSuccess {
		t.Fatalf("unexpected deliveries: %+v", notification.Deliveries)
	}

	// Fetch it back.
	resp, data = api.do(http.MethodGet, "/api/v1/notifications/"+notification.ID, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("get notification status = %d, body = %s", resp.StatusCode, data)
	}
	fetched := decode[model.Notification](t, data)
	if fetched.ID != notification.ID || fetched.Status != model.StatusSuccess {
		t.Fatalf("unexpected notification: %+v", fetched)
	}

	// Broadcast with no explicit channels uses all enabled channels.
	resp, data = api.do(http.MethodPost, "/api/v1/notifications", map[string]any{
		"title":   "broadcast",
		"content": "all enabled channels",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("broadcast status = %d, body = %s", resp.StatusCode, data)
	}

	// List with filters.
	resp, data = api.do(http.MethodGet, "/api/v1/notifications?status=success&limit=10", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list notifications status = %d, body = %s", resp.StatusCode, data)
	}
	list := decode[struct {
		Items  []model.Notification `json:"items"`
		Total  int                  `json:"total"`
		Limit  int                  `json:"limit"`
		Offset int                  `json:"offset"`
	}](t, data)
	if list.Total != 2 || len(list.Items) != 2 || list.Limit != 10 {
		t.Fatalf("unexpected list result: %+v", list)
	}

	// Disable the channel.
	resp, data = api.do(http.MethodPatch, "/api/v1/channels/"+createdChannel.ID, map[string]any{
		"enabled": false,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("patch channel status = %d, body = %s", resp.StatusCode, data)
	}

	// A disabled channel cannot be targeted.
	resp, _ = api.do(http.MethodPost, "/api/v1/notifications", map[string]any{
		"title":    "disabled",
		"content":  "should fail",
		"channels": []string{"local-log"},
	})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("disabled channel status = %d, want 400", resp.StatusCode)
	}

	// Delete and verify it is gone.
	resp, _ = api.do(http.MethodDelete, "/api/v1/channels/"+createdChannel.ID, nil)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("delete channel status = %d, want 204", resp.StatusCode)
	}
	resp, _ = api.do(http.MethodGet, "/api/v1/channels/"+createdChannel.ID, nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("get deleted channel status = %d, want 404", resp.StatusCode)
	}
}
