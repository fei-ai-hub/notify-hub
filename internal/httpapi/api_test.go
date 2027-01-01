package httpapi_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"

	"notify-hub/internal/auth"
	"notify-hub/internal/channel"
	"notify-hub/internal/config"
	"notify-hub/internal/httpapi"
	"notify-hub/internal/model"
	"notify-hub/internal/service"
	"notify-hub/internal/store"
)

const testAPIKey = "test-key"

var testStoreKey = []byte("0123456789abcdef0123456789abcdef")

type testAPI struct {
	baseURL string
	st      *store.SQLiteStore
	t       *testing.T
}

func newTestAPI(t *testing.T) *testAPI {
	t.Helper()
	return newTestAPIWithConfig(t, config.Config{})
}

func newTestAPIWithoutAdminKey(t *testing.T, cfg config.Config) *testAPI {
	t.Helper()
	return newTestAPIOptions(t, cfg, false)
}

func seedTestAdminKey(t *testing.T, st *store.SQLiteStore, secret string) {
	t.Helper()
	sum := sha256.Sum256([]byte(secret))
	if err := st.CreateAdminKey(t.Context(), &model.AdminKey{
		ID:        "seeded-test-admin-key",
		Name:      "seeded-test-admin",
		KeyHash:   hex.EncodeToString(sum[:]),
		KeyHint:   "nh_admin_…test",
		CreatedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatalf("seed admin key: %v", err)
	}
}

func newTestCredentials(t *testing.T, st *store.SQLiteStore, cfg config.Config) *auth.Manager {
	t.Helper()
	creds := auth.NewManagerWithCost(st, bcrypt.MinCost)
	username := cfg.AdminUsername
	if username == "" {
		username = config.DefaultAdminUsername
	}
	password := cfg.AdminBootstrapPassword
	if password == "" {
		password = config.DefaultAdminPassword
	}
	if _, err := creds.Sync(t.Context(), username, password); err != nil {
		t.Fatalf("sync test credentials: %v", err)
	}
	return creds
}

func newTestAPIWithConfig(t *testing.T, cfg config.Config) *testAPI {
	t.Helper()
	return newTestAPIOptions(t, cfg, true)
}

func newTestAPIOptions(t *testing.T, cfg config.Config, seedAdminKey bool) *testAPI {
	t.Helper()

	st, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "api.db"), testStoreKey)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() {
		if err := st.Close(); err != nil {
			t.Errorf("close store: %v", err)
		}
	})
	if seedAdminKey {
		seedTestAdminKey(t, st, testAPIKey)
	}

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	svc := service.New(st, channel.NewRegistry(logger), logger, 5*time.Second, 0)
	creds := newTestCredentials(t, st, cfg)
	router := httpapi.NewRouter(cfg, svc, creds, logger)

	server := httptest.NewServer(router)
	t.Cleanup(server.Close)
	return &testAPI{baseURL: server.URL, st: st, t: t}
}

func createTestApplication(t *testing.T, api *testAPI, name string) string {
	t.Helper()
	resp, data := api.do(http.MethodPost, "/api/v1/applications", map[string]any{"name": name})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create application %q status = %d, body = %s", name, resp.StatusCode, data)
	}
	id := decode[struct {
		ID string `json:"id"`
	}](t, data).ID
	if id == "" {
		t.Fatalf("created application %q missing id: %s", name, data)
	}
	return id
}

func createTestChannelID(t *testing.T, api *testAPI, name, kind string, config map[string]any) string {
	t.Helper()
	resp, data := api.do(http.MethodPost, "/api/v1/channels", map[string]any{
		"name": name, "type": kind, "config": config,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create channel %q status = %d, body = %s", name, resp.StatusCode, data)
	}
	id := decode[model.Channel](t, data).ID
	if id == "" {
		t.Fatalf("created channel %q missing id: %s", name, data)
	}
	return id
}

func createTestRoute(t *testing.T, api *testAPI, applicationID, name string, channels ...map[string]any) string {
	t.Helper()
	resp, data := api.do(http.MethodPost, "/api/v1/routes", map[string]any{
		"application_id": applicationID,
		"name":           name,
		"channels":       channels,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create route %q status = %d, body = %s", name, resp.StatusCode, data)
	}
	id := decode[model.SendRoute](t, data).ID
	if id == "" {
		t.Fatalf("create route %q missing id: %s", name, data)
	}
	return id
}

func createTestRouteForChannel(t *testing.T, api *testAPI, applicationID, name, channelID, minSeverity string) string {
	t.Helper()
	binding := map[string]any{"channel_id": channelID}
	if minSeverity != "" {
		binding["min_severity"] = minSeverity
	}
	return createTestRoute(t, api, applicationID, name, binding)
}

func createTestSendKey(t *testing.T, api *testAPI, applicationID, routeID, name string) (string, string) {
	t.Helper()
	resp, data := api.do(http.MethodPost, "/api/v1/send-keys", map[string]any{
		"application_id": applicationID,
		"route_id":       routeID,
		"name":           name,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create send key %q status = %d, body = %s", name, resp.StatusCode, data)
	}
	created := decode[struct {
		ID     string `json:"id"`
		APIKey string `json:"api_key"`
	}](t, data)
	if created.ID == "" || created.APIKey == "" {
		t.Fatalf("create send key %q missing fields: %s", name, data)
	}
	return created.ID, created.APIKey
}

type sendContextTestView struct {
	KeyID           string     `json:"key_id"`
	KeyName         string     `json:"key_name"`
	KeyHint         string     `json:"key_hint"`
	ExpiresAt       *time.Time `json:"expires_at"`
	ApplicationID   string     `json:"application_id"`
	ApplicationName string     `json:"application_name"`
	RouteID         string     `json:"route_id"`
	RouteName       string     `json:"route_name"`
	RouteEnabled    bool       `json:"route_enabled"`
	DeliveryMode    string     `json:"delivery_mode"`
	Channels        []struct {
		ID          string          `json:"id"`
		Name        string          `json:"name"`
		Type        string          `json:"type"`
		MinSeverity string          `json:"min_severity"`
		Config      json.RawMessage `json:"config"`
	} `json:"channels"`
}

func decodeSendContext(t *testing.T, data []byte) sendContextTestView {
	t.Helper()
	return decode[sendContextTestView](t, data)
}

func (a *testAPI) do(method, path string, body any) (*http.Response, []byte) {
	a.t.Helper()
	return a.doWithKey(method, path, body, testAPIKey)
}

func (a *testAPI) doWithKey(method, path string, body any, apiKey string) (*http.Response, []byte) {
	a.t.Helper()

	headers := map[string]string{}
	if apiKey != "" {
		headers["X-API-Key"] = apiKey
	}
	return a.doWithHeaders(method, path, body, headers)
}

func (a *testAPI) doWithHeaders(method, path string, body any, headers map[string]string) (*http.Response, []byte) {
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
	for name, value := range headers {
		req.Header.Set(name, value)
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

func TestWebConsoleIsPublicAndServesAssets(t *testing.T) {
	api := newTestAPI(t)

	resp, body := api.doWithKey(http.MethodGet, "/", nil, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET / status = %d, want 200", resp.StatusCode)
	}
	if !strings.Contains(string(body), "notify-hub 管理台") {
		t.Fatalf("GET / body does not look like the web console: %s", body)
	}
	if csp := resp.Header.Get("Content-Security-Policy"); !strings.Contains(csp, "default-src 'self'") {
		t.Fatalf("Content-Security-Policy = %q, want default-src 'self'", csp)
	}
	if xfo := resp.Header.Get("X-Frame-Options"); xfo != "DENY" {
		t.Fatalf("X-Frame-Options = %q, want DENY", xfo)
	}

	for _, asset := range []string{"/app.js", "/styles.css", "/favicon.svg"} {
		resp, body = api.doWithKey(http.MethodGet, asset, nil, "")
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET %s status = %d, want 200", asset, resp.StatusCode)
		}
		if len(body) == 0 {
			t.Fatalf("GET %s returned an empty body", asset)
		}
	}

	resp, _ = api.doWithKey(http.MethodGet, "/does-not-exist", nil, "")
	if resp.StatusCode != http.StatusNotFound || !strings.Contains(resp.Header.Get("Content-Type"), "application/json") {
		t.Fatalf("unknown route status = %d, content-type = %q, want JSON 404", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
}

func TestMetricsRequireAdminKey(t *testing.T) {
	api := newTestAPI(t)

	// Generate at least one sample so the custom counter appears in the output.
	resp, _ := api.doWithKey(http.MethodGet, "/healthz", nil, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("healthz status = %d, want 200", resp.StatusCode)
	}

	resp, _ = api.doWithKey(http.MethodGet, "/metrics", nil, "")
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated metrics status = %d, want 401", resp.StatusCode)
	}

	resp, data := api.doWithKey(http.MethodGet, "/metrics", nil, testAPIKey)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("metrics status = %d, body = %s", resp.StatusCode, data)
	}
	if !strings.Contains(string(data), "notify_hub_http_requests_total") {
		t.Fatalf("metrics output missing notify_hub_http_requests_total:\n%s", data)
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
		"content":  "notify-hub v0.9.1 已上线",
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

	// channels is required; omitted or empty requests are rejected before persisting.
	for _, body := range []map[string]any{
		{
			"title":   "missing-channels",
			"content": "must not send without channels",
		},
		{
			"title":    "empty-channels",
			"content":  "must not send with empty channels",
			"channels": []string{},
		},
	} {
		resp, data = api.do(http.MethodPost, "/api/v1/notifications", body)
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("missing channels body = %+v: status = %d, want 400, body = %s", body, resp.StatusCode, data)
		}
		if !strings.Contains(string(data), "channels is required") {
			t.Fatalf("missing channels response = %s, want channels is required", data)
		}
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
	if list.Total != 1 || len(list.Items) != 1 || list.Limit != 10 {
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
		"severity": "info",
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

func TestChannelSecretsAreRedactedAndPreserved(t *testing.T) {
	api := newTestAPI(t)

	resp, data := api.do(http.MethodPost, "/api/v1/senders", map[string]any{
		"name": "mail-sender",
		"config": map[string]any{
			"host":     "smtp.example.com",
			"port":     587,
			"username": "notify",
			"password": "super-secret",
			"from":     "notify@example.com",
			"tls_mode": "starttls",
		},
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create sender status = %d, body = %s", resp.StatusCode, data)
	}
	var senderResp struct {
		ID     string         `json:"id"`
		Config map[string]any `json:"config"`
	}
	if err := json.Unmarshal(data, &senderResp); err != nil {
		t.Fatalf("decode sender: %v", err)
	}
	if got := senderResp.Config["password"]; got != channel.RedactedValue {
		t.Fatalf("sender password in response = %v, want %q", got, channel.RedactedValue)
	}

	// The sender list endpoint must not leak the password either.
	resp, data = api.do(http.MethodGet, "/api/v1/senders", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list senders status = %d, body = %s", resp.StatusCode, data)
	}
	var senderList struct {
		Items []struct {
			Config map[string]any `json:"config"`
		} `json:"items"`
	}
	if err := json.Unmarshal(data, &senderList); err != nil {
		t.Fatalf("decode sender list: %v", err)
	}
	if len(senderList.Items) != 1 || senderList.Items[0].Config["password"] != channel.RedactedValue {
		t.Fatalf("sender list leaked config: %s", data)
	}

	// PATCH with the redacted marker keeps the stored sender secret.
	resp, data = api.do(http.MethodPatch, "/api/v1/senders/"+senderResp.ID, map[string]any{
		"config": map[string]any{
			"host":     "smtp.example.com",
			"port":     2525,
			"username": "notify",
			"password": channel.RedactedValue,
			"from":     "notify@example.com",
			"tls_mode": "starttls",
		},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("patch sender status = %d, body = %s", resp.StatusCode, data)
	}
	storedSender, err := api.st.GetSender(t.Context(), senderResp.ID)
	if err != nil {
		t.Fatalf("get stored sender: %v", err)
	}
	var storedSenderConfig map[string]any
	if err := json.Unmarshal(storedSender.Config, &storedSenderConfig); err != nil {
		t.Fatalf("decode stored sender config: %v", err)
	}
	if storedSenderConfig["password"] != "super-secret" {
		t.Fatalf("stored sender password = %v, want original secret", storedSenderConfig["password"])
	}
	if storedSenderConfig["port"] != float64(2525) {
		t.Fatalf("stored sender port = %v, want 2525", storedSenderConfig["port"])
	}

	// Email channels now reference the shared sender and own only recipients.
	resp, data = api.do(http.MethodPost, "/api/v1/channels", map[string]any{
		"name": "mail",
		"type": "email",
		"config": map[string]any{
			"sender_id": senderResp.ID,
			"to":        []string{"ops@example.com"},
		},
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create email channel status = %d, body = %s", resp.StatusCode, data)
	}
	var mailChannel struct {
		ID     string         `json:"id"`
		Config map[string]any `json:"config"`
	}
	if err := json.Unmarshal(data, &mailChannel); err != nil {
		t.Fatalf("decode email channel: %v", err)
	}
	if mailChannel.Config["sender_id"] != senderResp.ID {
		t.Fatalf("channel sender_id = %v, want %q", mailChannel.Config["sender_id"], senderResp.ID)
	}
	if _, leaked := mailChannel.Config["password"]; leaked {
		t.Fatalf("email channel config unexpectedly contains password: %s", data)
	}

	// A sender referenced by a channel cannot be deleted.
	resp, data = api.do(http.MethodDelete, "/api/v1/senders/"+senderResp.ID, nil)
	if resp.StatusCode != http.StatusConflict || errorCode(t, data) != "sender_in_use" {
		t.Fatalf("delete in-use sender = %d %s, want 409 sender_in_use", resp.StatusCode, data)
	}

	// Unknown sender reference is rejected.
	resp, data = api.do(http.MethodPost, "/api/v1/channels", map[string]any{
		"name": "missing-sender-mail",
		"type": "email",
		"config": map[string]any{
			"sender_id": "missing-sender",
			"to":        []string{"ops@example.com"},
		},
	})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("channel with missing sender = %d %s, want 400", resp.StatusCode, data)
	}

	// Webhook headers are write-only too.
	resp, data = api.do(http.MethodPost, "/api/v1/channels", map[string]any{
		"name": "hook",
		"type": "webhook",
		"config": map[string]any{
			"url":     "https://example.com/hook",
			"headers": map[string]string{"Authorization": "Bearer token", "X-Env": "prod"},
		},
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create webhook status = %d, body = %s", resp.StatusCode, data)
	}
	var hookChannel struct {
		ID     string `json:"id"`
		Config struct {
			Headers map[string]string `json:"headers"`
		} `json:"config"`
	}
	if err := json.Unmarshal(data, &hookChannel); err != nil {
		t.Fatalf("decode webhook channel: %v", err)
	}
	if hookChannel.Config.Headers["Authorization"] != channel.RedactedValue ||
		hookChannel.Config.Headers["X-Env"] != channel.RedactedValue {
		t.Fatalf("webhook headers in response = %+v", hookChannel.Config.Headers)
	}

	resp, data = api.do(http.MethodPatch, "/api/v1/channels/"+hookChannel.ID, map[string]any{
		"config": map[string]any{
			"url":     "https://example.com/new-hook",
			"headers": map[string]string{"Authorization": channel.RedactedValue, "X-Env": "staging"},
		},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("patch webhook status = %d, body = %s", resp.StatusCode, data)
	}
	stored, err := api.st.GetChannel(t.Context(), hookChannel.ID)
	if err != nil {
		t.Fatalf("get stored webhook: %v", err)
	}
	var storedHook struct {
		URL     string            `json:"url"`
		Headers map[string]string `json:"headers"`
	}
	if err := json.Unmarshal(stored.Config, &storedHook); err != nil {
		t.Fatalf("decode stored webhook config: %v", err)
	}
	if storedHook.URL != "https://example.com/new-hook" {
		t.Fatalf("stored url = %q", storedHook.URL)
	}
	if storedHook.Headers["Authorization"] != "Bearer token" || storedHook.Headers["X-Env"] != "staging" {
		t.Fatalf("stored headers = %+v", storedHook.Headers)
	}

	// IM push bridge secrets are write-only too.
	const bridgeSecret = "bridge-secret-0123456789"
	resp, data = api.do(http.MethodPost, "/api/v1/channels", map[string]any{
		"name": "im-push",
		"type": "im_push_bridge",
		"config": map[string]any{
			"url":             "https://bridge.example.com/api/dsh-im-push/send",
			"secret":          bridgeSecret,
			"timeout_seconds": 5,
			"alias":           "wechat-pf",
			"target":          "bot-ops/tgt_old",
			"bot":             "wechat-pf",
		},
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create im push bridge channel status = %d, body = %s", resp.StatusCode, data)
	}
	var bridgeChannel struct {
		ID     string `json:"id"`
		Config struct {
			URL    string `json:"url"`
			Secret string `json:"secret"`
			Alias  string `json:"alias"`
			Target string `json:"target"`
			Bot    string `json:"bot"`
		} `json:"config"`
	}
	if err := json.Unmarshal(data, &bridgeChannel); err != nil {
		t.Fatalf("decode im push bridge channel: %v", err)
	}
	if bridgeChannel.Config.Secret != channel.RedactedValue {
		t.Fatalf("im push bridge secret in response = %q, want %q", bridgeChannel.Config.Secret, channel.RedactedValue)
	}
	if bridgeChannel.Config.Alias != "wechat-pf" || bridgeChannel.Config.Target != "bot-ops/tgt_old" || bridgeChannel.Config.Bot != "wechat-pf" {
		t.Fatalf("im push bridge route in response = alias %q target %q bot %q", bridgeChannel.Config.Alias, bridgeChannel.Config.Target, bridgeChannel.Config.Bot)
	}

	resp, data = api.do(http.MethodPatch, "/api/v1/channels/"+bridgeChannel.ID, map[string]any{
		"config": map[string]any{
			"url":             "https://bridge.example.com/api/dsh-im-push/send",
			"secret":          channel.RedactedValue,
			"timeout_seconds": 8,
			"alias":           "wechat-ops",
			"target":          "tgt_new",
		},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("patch im push bridge channel status = %d, body = %s", resp.StatusCode, data)
	}
	var patchedBridge struct {
		Config struct {
			Secret string `json:"secret"`
			Alias  string `json:"alias"`
			Target string `json:"target"`
			Bot    string `json:"bot"`
		} `json:"config"`
	}
	if err := json.Unmarshal(data, &patchedBridge); err != nil {
		t.Fatalf("decode patched im push bridge channel: %v", err)
	}
	if patchedBridge.Config.Secret != channel.RedactedValue {
		t.Fatalf("patched im push bridge secret in response = %q, want %q", patchedBridge.Config.Secret, channel.RedactedValue)
	}
	if patchedBridge.Config.Alias != "wechat-ops" || patchedBridge.Config.Target != "tgt_new" || patchedBridge.Config.Bot != "" {
		t.Fatalf("patched im push bridge route in response = alias %q target %q bot %q", patchedBridge.Config.Alias, patchedBridge.Config.Target, patchedBridge.Config.Bot)
	}
	storedBridge, err := api.st.GetChannel(t.Context(), bridgeChannel.ID)
	if err != nil {
		t.Fatalf("get stored im push bridge: %v", err)
	}
	var storedBridgeConfig struct {
		URL            string `json:"url"`
		Secret         string `json:"secret"`
		TimeoutSeconds int    `json:"timeout_seconds"`
		Alias          string `json:"alias"`
		Target         string `json:"target"`
		Bot            string `json:"bot"`
	}
	if err := json.Unmarshal(storedBridge.Config, &storedBridgeConfig); err != nil {
		t.Fatalf("decode stored im push bridge config: %v", err)
	}
	if storedBridgeConfig.URL != "https://bridge.example.com/api/dsh-im-push/send" {
		t.Fatalf("stored im push bridge url = %q", storedBridgeConfig.URL)
	}
	if storedBridgeConfig.Secret != bridgeSecret {
		t.Fatalf("stored im push bridge secret = %q, want original secret", storedBridgeConfig.Secret)
	}
	if storedBridgeConfig.TimeoutSeconds != 8 {
		t.Fatalf("stored im push bridge timeout = %d, want 8", storedBridgeConfig.TimeoutSeconds)
	}
	if storedBridgeConfig.Alias != "wechat-ops" || storedBridgeConfig.Target != "tgt_new" || storedBridgeConfig.Bot != "" {
		t.Fatalf("stored im push bridge route = alias %q target %q bot %q", storedBridgeConfig.Alias, storedBridgeConfig.Target, storedBridgeConfig.Bot)
	}

	resp, data = api.do(http.MethodPatch, "/api/v1/channels/"+bridgeChannel.ID, map[string]any{
		"config": map[string]any{
			"url":             "https://bridge.example.com/api/dsh-im-push/send",
			"timeout_seconds": 8,
			"target":          "tgt_next",
		},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("patch im push bridge channel without secret status = %d, body = %s", resp.StatusCode, data)
	}
	storedBridge, err = api.st.GetChannel(t.Context(), bridgeChannel.ID)
	if err != nil {
		t.Fatalf("get stored im push bridge after second patch: %v", err)
	}
	var storedBridgeConfigAfter struct {
		URL            string `json:"url"`
		Secret         string `json:"secret"`
		TimeoutSeconds int    `json:"timeout_seconds"`
		Target         string `json:"target"`
		Bot            string `json:"bot"`
	}
	if err := json.Unmarshal(storedBridge.Config, &storedBridgeConfigAfter); err != nil {
		t.Fatalf("decode stored im push bridge config after second patch: %v", err)
	}
	if storedBridgeConfigAfter.Secret != bridgeSecret {
		t.Fatalf("stored im push bridge secret after second patch = %q, want original secret", storedBridgeConfigAfter.Secret)
	}
	if storedBridgeConfigAfter.Target != "tgt_next" || storedBridgeConfigAfter.Bot != "" {
		t.Fatalf("stored im push bridge route after second patch = target %q bot %q", storedBridgeConfigAfter.Target, storedBridgeConfigAfter.Bot)
	}
	var storedBridgeRaw map[string]json.RawMessage
	if err := json.Unmarshal(storedBridge.Config, &storedBridgeRaw); err != nil {
		t.Fatalf("decode stored im push bridge raw config: %v", err)
	}
	if _, ok := storedBridgeRaw["alias"]; ok {
		t.Fatalf("stored im push bridge config kept alias after omitted patch: %s", storedBridge.Config)
	}
	if _, ok := storedBridgeRaw["bot"]; ok {
		t.Fatalf("stored im push bridge config kept bot after omitted patch: %s", storedBridge.Config)
	}
}

func TestDeleteChannelRemovesAssociatedNotifications(t *testing.T) {
	api := newTestAPI(t)

	createChannel := func(name string) string {
		t.Helper()
		resp, data := api.do(http.MethodPost, "/api/v1/channels", map[string]any{
			"name":   name,
			"type":   "log",
			"config": map[string]string{"level": "info"},
		})
		if resp.StatusCode != http.StatusCreated {
			t.Fatalf("create channel %s status = %d, body = %s", name, resp.StatusCode, data)
		}
		return decode[model.Channel](t, data).ID
	}
	channelA := createChannel("delete-a")
	channelB := createChannel("delete-b")

	send := func(title string, channels []string) string {
		t.Helper()
		resp, data := api.do(http.MethodPost, "/api/v1/notifications", map[string]any{
			"title": title, "content": "body", "severity": "info", "channels": channels,
		})
		if resp.StatusCode != http.StatusCreated {
			t.Fatalf("send %s status = %d, body = %s", title, resp.StatusCode, data)
		}
		return decode[model.Notification](t, data).ID
	}
	notificationAB := send("both", []string{channelA, channelB})
	notificationA := send("only-a", []string{channelA})
	notificationB := send("only-b", []string{channelB})

	resp, data := api.do(http.MethodDelete, "/api/v1/channels/"+channelA, nil)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("delete channel status = %d, body = %s", resp.StatusCode, data)
	}
	for _, id := range []string{notificationAB, notificationA} {
		resp, data = api.do(http.MethodGet, "/api/v1/notifications/"+id, nil)
		if resp.StatusCode != http.StatusNotFound {
			t.Fatalf("deleted channel notification %s status = %d, body = %s", id, resp.StatusCode, data)
		}
	}
	resp, data = api.do(http.MethodGet, "/api/v1/notifications/"+notificationB, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("unrelated notification status = %d, body = %s", resp.StatusCode, data)
	}
	resp, data = api.do(http.MethodGet, "/api/v1/notifications", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list notifications status = %d, body = %s", resp.StatusCode, data)
	}
	listed := decode[struct {
		Items []model.Notification `json:"items"`
		Total int                  `json:"total"`
	}](t, data)
	if listed.Total != 1 || len(listed.Items) != 1 || listed.Items[0].ID != notificationB {
		t.Fatalf("notifications after channel delete = %+v", listed)
	}
}

func TestDeleteChannelRejectsProcessingAndPending(t *testing.T) {
	api := newTestAPI(t)
	channelID := createTestChannelID(t, api, "guarded-delete-log", "log", map[string]any{"level": "info"})
	channelName := "guarded-delete-log"
	now := time.Now().UTC().Truncate(time.Microsecond)
	seed := func(id string, status model.NotificationStatus, deliveryStatus model.DeliveryStatus) string {
		t.Helper()
		deliveryID := id + "-d"
		if err := api.st.CreateNotification(t.Context(), &model.Notification{
			ID: id, Title: id, Content: "body", Severity: model.SeverityInfo,
			Metadata: json.RawMessage(`{}`), Status: status, CreatedAt: now,
		}, []model.Delivery{{
			ID: deliveryID, NotificationID: id, ChannelID: channelID, ChannelName: channelName,
			ChannelType: model.ChannelTypeLog, Status: deliveryStatus, CreatedAt: now,
		}}); err != nil {
			t.Fatalf("seed %s: %v", id, err)
		}
		return deliveryID
	}
	deliveries := map[string]string{
		"ntf_channel_processing": seed("ntf_channel_processing", model.StatusProcessing, model.DeliveryStatusPending),
		"ntf_channel_pending":    seed("ntf_channel_pending", model.StatusPartial, model.DeliveryStatusPending),
	}
	for id := range deliveries {
		resp, data := api.do(http.MethodDelete, "/api/v1/channels/"+channelID, nil)
		if resp.StatusCode != http.StatusConflict || errorCode(t, data) != "notification_processing" {
			t.Fatalf("delete channel with %s = %d %s, want 409 notification_processing", id, resp.StatusCode, data)
		}
		resp, data = api.do(http.MethodGet, "/api/v1/channels/"+channelID, nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("channel after rejected delete = %d %s, want 200", resp.StatusCode, data)
		}
		resp, data = api.do(http.MethodGet, "/api/v1/notifications/"+id, nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("notification %s after rejected delete = %d %s, want 200", id, resp.StatusCode, data)
		}
	}
	for id, deliveryID := range deliveries {
		if err := api.st.RecordDeliveryAttempt(t.Context(), deliveryID, model.DeliveryStatusSuccess, "", now, now.Add(time.Second)); err != nil {
			t.Fatalf("RecordDeliveryAttempt(%s): %v", deliveryID, err)
		}
		if err := api.st.UpdateNotificationResult(t.Context(), id, model.StatusSuccess, now.Add(time.Second)); err != nil {
			t.Fatalf("UpdateNotificationResult(%s): %v", id, err)
		}
	}
	resp, data := api.do(http.MethodDelete, "/api/v1/channels/"+channelID, nil)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("delete completed channel = %d %s, want 204", resp.StatusCode, data)
	}
	resp, data = api.do(http.MethodGet, "/api/v1/channels/"+channelID, nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("deleted channel = %d %s, want 404", resp.StatusCode, data)
	}
	for id := range deliveries {
		resp, data = api.do(http.MethodGet, "/api/v1/notifications/"+id, nil)
		if resp.StatusCode != http.StatusNotFound {
			t.Fatalf("notification %s after channel delete = %d %s, want 404", id, resp.StatusCode, data)
		}
	}
}

func TestUnknownJSONFieldsAreRejected(t *testing.T) {
	api := newTestAPI(t)

	resp, data := api.do(http.MethodPost, "/api/v1/notifications", map[string]any{
		"title":    "typo",
		"content":  "must not send",
		"severity": "info",
		"chanels":  []string{"local-log"},
	})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("misspelled channels status = %d, want 400, body = %s", resp.StatusCode, data)
	}

	resp, data = api.do(http.MethodPost, "/api/v1/channels", map[string]any{
		"name":    "local-log",
		"type":    "log",
		"enabeld": false,
		"config":  map[string]string{"level": "info"},
	})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("unknown channel field status = %d, want 400, body = %s", resp.StatusCode, data)
	}
}

func TestIdempotencyKeyPreventsDuplicateSends(t *testing.T) {
	api := newTestAPI(t)

	resp, data := api.do(http.MethodPost, "/api/v1/channels", map[string]any{
		"name":   "local-log",
		"type":   "log",
		"config": map[string]string{"level": "info"},
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create channel status = %d, body = %s", resp.StatusCode, data)
	}

	payload := map[string]any{
		"title":    "deploy",
		"content":  "only once",
		"severity": "info",
		"channels": []string{"local-log"},
	}
	headers := map[string]string{"X-API-Key": testAPIKey, "Idempotency-Key": "deploy-1"}

	resp, data = api.doWithHeaders(http.MethodPost, "/api/v1/notifications", payload, headers)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("first send status = %d, body = %s", resp.StatusCode, data)
	}
	first := decode[model.Notification](t, data)

	resp, data = api.doWithHeaders(http.MethodPost, "/api/v1/notifications", payload, headers)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("replayed send status = %d, body = %s", resp.StatusCode, data)
	}
	second := decode[model.Notification](t, data)
	if first.ID != second.ID {
		t.Fatalf("replayed notification id = %q, want %q", second.ID, first.ID)
	}

	resp, data = api.doWithHeaders(http.MethodPost, "/api/v1/notifications", map[string]any{
		"title":    "deploy",
		"content":  "a different payload",
		"severity": "info",
		"channels": []string{"local-log"},
	}, headers)
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("reused key with different payload status = %d, want 409, body = %s", resp.StatusCode, data)
	}
	if !strings.Contains(string(data), "idempotency_conflict") {
		t.Fatalf("reused key error body = %s, want idempotency_conflict", data)
	}

	resp, data = api.do(http.MethodGet, "/api/v1/notifications", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list notifications status = %d, body = %s", resp.StatusCode, data)
	}
	list := decode[struct {
		Total int `json:"total"`
	}](t, data)
	if list.Total != 1 {
		t.Fatalf("notification total = %d, want 1", list.Total)
	}
}

func TestSendOnlyAPIKeyPermissions(t *testing.T) {
	api := newTestAPI(t)

	channelID := createTestChannelID(t, api, "local-log", "log", map[string]any{"level": "info"})
	appID := createTestApplication(t, api, "send-only-app")
	routeID := createTestRouteForChannel(t, api, appID, "main-route", channelID, "info")
	_, sendKey := createTestSendKey(t, api, appID, routeID, "send-only")

	resp, data := api.doWithKey(http.MethodPost, "/api/v1/notifications", map[string]any{
		"title":    "allowed",
		"content":  "send key may send",
		"severity": "info",
	}, sendKey)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("send with send key status = %d, body = %s", resp.StatusCode, data)
	}
	notification := decode[model.Notification](t, data)
	if notification.RouteID != routeID || notification.RouteName != "main-route" || notification.ApplicationID != appID {
		t.Fatalf("route notification attribution = %+v", notification)
	}

	var sendView struct {
		Deliveries []map[string]json.RawMessage `json:"deliveries"`
	}
	if err := json.Unmarshal(data, &sendView); err != nil {
		t.Fatalf("decode send response: %v", err)
	}
	if len(sendView.Deliveries) != 1 {
		t.Fatalf("send response deliveries = %+v", sendView.Deliveries)
	}
	if _, ok := sendView.Deliveries[0]["channel_config"]; ok {
		t.Fatalf("send key response leaked channel_config: %s", data)
	}

	resp, data = api.doWithKey(http.MethodGet, "/api/v1/send/context", nil, sendKey)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("send key context status = %d, want 200, body = %s", resp.StatusCode, data)
	}
	sendContext := decodeSendContext(t, data)
	if sendContext.KeyID == "" || sendContext.KeyName != "send-only" || sendContext.KeyHint == "" || sendContext.ExpiresAt != nil ||
		sendContext.ApplicationID != appID || sendContext.ApplicationName != "send-only-app" ||
		sendContext.RouteID != routeID || sendContext.RouteName != "main-route" || !sendContext.RouteEnabled {
		t.Fatalf("send key context = %+v", sendContext)
	}
	if len(sendContext.Channels) != 1 || sendContext.Channels[0].Name != "local-log" ||
		sendContext.Channels[0].Type != "log" || sendContext.Channels[0].MinSeverity != "info" ||
		sendContext.Channels[0].Config != nil {
		t.Fatalf("send key context channels = %+v", sendContext.Channels)
	}
	if strings.Contains(string(data), sendKey) || strings.Contains(string(data), "key_hash") {
		t.Fatalf("send key context leaked key secret or hash: %s", data)
	}

	resp, data = api.doWithKey(http.MethodGet, "/api/v1/notifications/"+notification.ID, nil, sendKey)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("send key get notification status = %d, want 403, body = %s", resp.StatusCode, data)
	}

	resp, data = api.do(http.MethodGet, "/api/v1/notifications/"+notification.ID, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("admin get notification status = %d, want 200", resp.StatusCode)
	}
	if !strings.Contains(string(data), `"channel_config"`) {
		t.Fatalf("admin notification detail missing channel_config: %s", data)
	}

	for _, tc := range []struct {
		method string
		path   string
		body   any
	}{
		{http.MethodGet, "/api/v1/channels", nil},
		{http.MethodPost, "/api/v1/channels", map[string]any{
			"name":   "forbidden",
			"type":   "log",
			"config": map[string]string{"level": "info"},
		}},
		{http.MethodGet, "/api/v1/notifications", nil},
		{http.MethodGet, "/api/v1/notifications/" + notification.ID, nil},
		{http.MethodGet, "/api/v1/routes", nil},
		{http.MethodPost, "/api/v1/routes", map[string]any{
			"application_id": appID, "name": "forbidden-route",
			"channels": []map[string]any{{"channel_id": channelID}},
		}},
	} {
		resp, data = api.doWithKey(tc.method, tc.path, tc.body, sendKey)
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("%s %s with send key = %d, want 403, body = %s", tc.method, tc.path, resp.StatusCode, data)
		}
	}
}

func TestRateLimitAndSecurityHeaders(t *testing.T) {
	api := newTestAPIWithConfig(t, config.Config{
		RateLimitRPS:   0.001,
		RateLimitBurst: 2,
	})

	for i := 0; i < 2; i++ {
		resp, data := api.do(http.MethodGet, "/api/v1/channels", nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("request %d status = %d, body = %s", i, resp.StatusCode, data)
		}
		if got := resp.Header.Get("Cache-Control"); got != "no-store" {
			t.Fatalf("Cache-Control = %q, want no-store", got)
		}
		if got := resp.Header.Get("X-Content-Type-Options"); got != "nosniff" {
			t.Fatalf("X-Content-Type-Options = %q, want nosniff", got)
		}
	}

	resp, data := api.do(http.MethodGet, "/api/v1/channels", nil)
	if resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("third request status = %d, want 429, body = %s", resp.StatusCode, data)
	}
	if got := resp.Header.Get("Retry-After"); got != "1000" {
		t.Fatalf("Retry-After = %q, want 1000", got)
	}
	body := decode[struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}](t, data)
	if body.Error.Code != "rate_limited" {
		t.Fatalf("error code = %q, want rate_limited", body.Error.Code)
	}
}

func TestAuthFailureRateLimit(t *testing.T) {
	api := newTestAPIWithConfig(t, config.Config{
		AuthFailureLimit: 2,
	})

	for i := 0; i < 2; i++ {
		resp, _ := api.doWithKey(http.MethodGet, "/api/v1/channels", nil, "wrong-key")
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("failure %d status = %d, want 401", i, resp.StatusCode)
		}
	}

	resp, data := api.doWithKey(http.MethodGet, "/api/v1/channels", nil, "wrong-key")
	if resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("blocked status = %d, want 429, body = %s", resp.StatusCode, data)
	}
	if got := resp.Header.Get("Retry-After"); got != "60" {
		t.Fatalf("Retry-After = %q, want 60", got)
	}
	body := decode[struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}](t, data)
	if body.Error.Code != "too_many_auth_failures" {
		t.Fatalf("error code = %q, want too_many_auth_failures", body.Error.Code)
	}

	// A valid key must not be locked out by failures from the same address.
	resp, data = api.do(http.MethodGet, "/api/v1/channels", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("valid key status = %d, want 200, body = %s", resp.StatusCode, data)
	}
}

func TestSendKeyRouteChannelFiltering(t *testing.T) {
	api := newTestAPI(t)
	appID := createTestApplication(t, api, "allowlist-app")

	channelIDs := make(map[string]string)
	for _, tc := range []struct {
		name    string
		enabled bool
	}{
		{name: "allowed", enabled: true},
		{name: "blocked", enabled: true},
		{name: "disabled-allowed", enabled: false},
	} {
		body := map[string]any{
			"name":   tc.name,
			"type":   "log",
			"config": map[string]string{"level": "info"},
		}
		if !tc.enabled {
			body["enabled"] = false
		}
		resp, data := api.do(http.MethodPost, "/api/v1/channels", body)
		if resp.StatusCode != http.StatusCreated {
			t.Fatalf("create channel %s status = %d, body = %s", tc.name, resp.StatusCode, data)
		}
		channelIDs[tc.name] = decode[model.Channel](t, data).ID
	}
	routeID := createTestRoute(t, api, appID, "allowlist-route",
		map[string]any{"channel_id": channelIDs["allowed"], "min_severity": "warning"},
		map[string]any{"channel_id": channelIDs["disabled-allowed"], "min_severity": "info"},
	)
	_, sendKey := createTestSendKey(t, api, appID, routeID, "allowlist")

	resp, data := api.doWithKey(http.MethodGet, "/api/v1/send/context", nil, sendKey)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("send key context status = %d, want 200, body = %s", resp.StatusCode, data)
	}
	contextView := decodeSendContext(t, data)
	if contextView.ApplicationID != appID || contextView.ApplicationName != "allowlist-app" ||
		contextView.RouteID != routeID || contextView.RouteName != "allowlist-route" || !contextView.RouteEnabled {
		t.Fatalf("send key context metadata = %+v", contextView)
	}
	if len(contextView.Channels) != 1 || contextView.Channels[0].ID != channelIDs["allowed"] ||
		contextView.Channels[0].Name != "allowed" || contextView.Channels[0].Type != "log" ||
		contextView.Channels[0].MinSeverity != "warning" || contextView.Channels[0].Config != nil {
		t.Fatalf("send key context channels = %+v, want only enabled allowed with min_severity", contextView.Channels)
	}

	resp, data = api.doWithKey(http.MethodGet, "/api/v1/send/context", nil, testAPIKey)
	if resp.StatusCode != http.StatusForbidden || errorCode(t, data) != "forbidden" {
		t.Fatalf("admin send context = %d %s, want 403 forbidden", resp.StatusCode, data)
	}
	resp, data = api.doWithKey(http.MethodGet, "/api/v1/send/channels", nil, sendKey)
	if resp.StatusCode != http.StatusNotFound || errorCode(t, data) != "not_found" {
		t.Fatalf("removed send channels endpoint = %d %s, want 404 not_found", resp.StatusCode, data)
	}

	// Send keys must not supply channels in any form.
	for _, channels := range []any{[]string{"blocked"}, []string{}, nil, "blocked"} {
		resp, data = api.doWithKey(http.MethodPost, "/api/v1/notifications", map[string]any{
			"title": "blocked", "content": "send key must not submit channels", "severity": "info",
			"channels": channels,
		}, sendKey)
		if resp.StatusCode != http.StatusBadRequest || errorCode(t, data) != "invalid_request" {
			t.Fatalf("send key channels=%#v status = %d, body = %s, want 400 invalid_request", channels, resp.StatusCode, data)
		}
	}

	// A route-bound key sends using the route, skipping the disabled binding.
	resp, data = api.doWithKey(http.MethodPost, "/api/v1/notifications", map[string]any{
		"title": "route send", "content": "delivered by route", "severity": "warning",
	}, sendKey)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("route send status = %d, body = %s", resp.StatusCode, data)
	}
	notification := decode[model.Notification](t, data)
	if notification.Status != model.StatusSuccess || len(notification.Deliveries) != 2 {
		t.Fatalf("route send notification = %+v", notification)
	}
	seenSkipped := false
	for _, delivery := range notification.Deliveries {
		switch delivery.ChannelID {
		case channelIDs["allowed"]:
			if delivery.Status != model.DeliveryStatusSuccess {
				t.Fatalf("allowed delivery = %+v", delivery)
			}
		case channelIDs["disabled-allowed"]:
			seenSkipped = true
			if delivery.Status != model.DeliveryStatusSkipped || delivery.SkipReason != model.SkipReasonChannelDisabled {
				t.Fatalf("disabled delivery = %+v", delivery)
			}
		default:
			t.Fatalf("unexpected delivery = %+v", delivery)
		}
	}
	if !seenSkipped {
		t.Fatal("disabled route binding was not recorded as skipped")
	}
}

func TestAdminAPIKeyDisabledByDefault(t *testing.T) {
	api := newTestAPIWithoutAdminKey(t, config.Config{})

	resp, _ := api.doWithKey(http.MethodGet, "/api/v1/channels", nil, "")
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated channels status = %d, want 401", resp.StatusCode)
	}
	resp, _ = api.doWithKey(http.MethodGet, "/api/v1/channels", nil, "any-key")
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unknown key channels status = %d, want 401", resp.StatusCode)
	}
	resp, _ = api.doWithKey(http.MethodGet, "/api/v1/admin-keys", nil, "")
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated admin keys status = %d, want 401", resp.StatusCode)
	}

	client := newSessionTestClient(t)
	resp, data := sessionRequest(t, client, http.MethodPost, api.baseURL+"/api/v1/session", map[string]string{
		"username": "admin",
		"password": "notify-hub",
	}, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("web login status = %d, body = %s", resp.StatusCode, data)
	}
	login := decode[sessionPayload](t, data)
	csrf := map[string]string{"X-CSRF-Token": login.CSRFToken}
	resp, data = sessionRequest(t, client, http.MethodPost, api.baseURL+"/api/v1/session/password", map[string]string{
		"current_password": "notify-hub",
		"new_password":     "console-admin-password-123",
	}, csrf)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("change password status = %d, body = %s", resp.StatusCode, data)
	}
	changed := decode[sessionPayload](t, data)
	resp, data = sessionRequest(t, client, http.MethodGet, api.baseURL+"/api/v1/send/context", nil, nil)
	if resp.StatusCode != http.StatusForbidden || errorCode(t, data) != "forbidden" {
		t.Fatalf("web session send context = %d %s, want 403 forbidden", resp.StatusCode, data)
	}
	resp, data = sessionRequest(t, client, http.MethodPost, api.baseURL+"/api/v1/admin-keys", map[string]any{
		"name": "console-admin",
	}, map[string]string{"X-CSRF-Token": changed.CSRFToken})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create admin key via session status = %d, body = %s", resp.StatusCode, data)
	}
	created := decode[struct {
		ID     string `json:"id"`
		APIKey string `json:"api_key"`
	}](t, data)
	if created.ID == "" || created.APIKey == "" {
		t.Fatal("created admin key missing id or api_key")
	}
	resp, data = api.doWithKey(http.MethodGet, "/api/v1/channels", nil, created.APIKey)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("console-created admin key status = %d, body = %s", resp.StatusCode, data)
	}
}

func TestAdminKeyManagementAndPermissions(t *testing.T) {
	api := newTestAPI(t)
	appID := createTestApplication(t, api, "admin-key-app")

	resp, data := api.do(http.MethodPost, "/api/v1/admin-keys", map[string]any{"name": "ops-admin"})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create admin key status = %d, want 201, body = %s", resp.StatusCode, data)
	}
	if strings.Contains(string(data), "key_hash") {
		t.Fatalf("create admin key response leaked key hash: %s", data)
	}
	created := decode[struct {
		ID      string `json:"id"`
		Name    string `json:"name"`
		KeyHint string `json:"key_hint"`
		APIKey  string `json:"api_key"`
		Created string `json:"created_at"`
	}](t, data)
	if created.ID == "" || created.Name != "ops-admin" || created.APIKey == "" || created.KeyHint == "" {
		t.Fatal("created admin key missing expected fields")
	}
	if created.KeyHint == created.APIKey || !strings.HasPrefix(created.APIKey, "nh_admin_") {
		t.Fatal("admin key secret/hint format unexpected")
	}

	resp, data = api.do(http.MethodGet, "/api/v1/admin-keys", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list admin keys status = %d, body = %s", resp.StatusCode, data)
	}
	if strings.Contains(string(data), created.APIKey) || strings.Contains(string(data), "api_key") {
		t.Fatalf("list admin keys leaked secret or api_key field: %s", data)
	}
	listed := decode[struct {
		Items []struct {
			ID      string `json:"id"`
			Name    string `json:"name"`
			KeyHint string `json:"key_hint"`
		} `json:"items"`
	}](t, data)
	foundListed := false
	for _, item := range listed.Items {
		if item.ID == created.ID && item.KeyHint == created.KeyHint {
			foundListed = true
		}
	}
	if !foundListed {
		t.Fatalf("list admin keys missing created key: %+v", listed.Items)
	}

	resp, data = api.do(http.MethodPost, "/api/v1/admin-keys", map[string]any{"name": "ops-admin"})
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("duplicate admin key name status = %d, want 409, body = %s", resp.StatusCode, data)
	}
	resp, data = api.do(http.MethodPost, "/api/v1/admin-keys", map[string]any{"name": " "})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("empty admin key name status = %d, want 400, body = %s", resp.StatusCode, data)
	}

	// The new admin key has full administrative API access.
	resp, data = api.doWithKey(http.MethodGet, "/api/v1/channels", nil, created.APIKey)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("admin key list channels status = %d, body = %s", resp.StatusCode, data)
	}
	resp, data = api.doWithKey(http.MethodGet, "/api/v1/send-keys", nil, created.APIKey)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("admin key list send keys status = %d, body = %s", resp.StatusCode, data)
	}
	resp, data = api.doWithKey(http.MethodPost, "/api/v1/channels", map[string]any{
		"name": "admin-created", "type": "log", "config": map[string]string{"level": "info"},
	}, created.APIKey)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("admin key create channel status = %d, body = %s", resp.StatusCode, data)
	}
	adminChannelID := decode[model.Channel](t, data).ID
	resp, data = api.doWithKey(http.MethodPost, "/api/v1/routes", map[string]any{
		"application_id": appID,
		"name":           "admin-route",
		"channels":       []map[string]any{{"channel_id": adminChannelID}},
	}, created.APIKey)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("admin key create route status = %d, body = %s", resp.StatusCode, data)
	}
	adminRouteID := decode[model.SendRoute](t, data).ID
	resp, data = api.doWithKey(http.MethodPost, "/api/v1/send-keys", map[string]any{
		"application_id": appID,
		"route_id":       adminRouteID,
		"name":           "from-admin-key",
	}, created.APIKey)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("admin key create send key status = %d, body = %s", resp.StatusCode, data)
	}
	sendKey := decode[struct {
		APIKey string `json:"api_key"`
	}](t, data).APIKey
	if sendKey == "" {
		t.Fatal("admin key created send key missing api_key")
	}

	// A send key cannot manage admin keys.
	for _, tc := range []struct {
		method string
		path   string
		body   any
	}{
		{http.MethodGet, "/api/v1/admin-keys", nil},
		{http.MethodPost, "/api/v1/admin-keys", map[string]any{"name": "forbidden"}},
		{http.MethodDelete, "/api/v1/admin-keys/" + created.ID, nil},
	} {
		resp, data = api.doWithKey(tc.method, tc.path, tc.body, sendKey)
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("%s %s with send key status = %d, want 403, body = %s", tc.method, tc.path, resp.StatusCode, data)
		}
	}

	// Deleting an admin key revokes it immediately.
	resp, data = api.doWithKey(http.MethodDelete, "/api/v1/admin-keys/"+created.ID, nil, created.APIKey)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("delete admin key status = %d, want 204, body = %s", resp.StatusCode, data)
	}
	resp, data = api.doWithKey(http.MethodGet, "/api/v1/channels", nil, created.APIKey)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("deleted admin key status = %d, want 401, body = %s", resp.StatusCode, data)
	}
	resp, data = api.do(http.MethodDelete, "/api/v1/admin-keys/"+created.ID, nil)
	if resp.StatusCode != http.StatusNotFound || errorCode(t, data) != "admin_key_not_found" {
		t.Fatalf("delete missing admin key = %d %s", resp.StatusCode, data)
	}
}

func TestKeyExpiryValidationAndEnforcement(t *testing.T) {
	api := newTestAPI(t)
	appID := createTestApplication(t, api, "expiry-app")
	expiryChannelID := createTestChannelID(t, api, "expiry-log", "log", map[string]any{"level": "info"})
	expiryRouteID := createTestRouteForChannel(t, api, appID, "expiry-route", expiryChannelID, "info")
	future := time.Now().UTC().Add(24 * time.Hour).Truncate(time.Second)
	past := time.Now().UTC().Add(-time.Minute).Truncate(time.Second)

	resp, data := api.do(http.MethodPost, "/api/v1/admin-keys", map[string]any{
		"name":       "future-admin",
		"expires_at": future.Format(time.RFC3339),
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create expiring admin key status = %d, body = %s", resp.StatusCode, data)
	}
	createdAdmin := decode[struct {
		ID        string     `json:"id"`
		APIKey    string     `json:"api_key"`
		ExpiresAt *time.Time `json:"expires_at"`
	}](t, data)
	if createdAdmin.ID == "" || createdAdmin.APIKey == "" || createdAdmin.ExpiresAt == nil || !createdAdmin.ExpiresAt.Equal(future) {
		t.Fatalf("created expiring admin key fields invalid: id=%t key=%t expires=%v", createdAdmin.ID != "", createdAdmin.APIKey != "", createdAdmin.ExpiresAt)
	}
	resp, data = api.doWithKey(http.MethodGet, "/api/v1/channels", nil, createdAdmin.APIKey)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("valid unexpired admin key status = %d, body = %s", resp.StatusCode, data)
	}
	resp, data = api.do(http.MethodGet, "/api/v1/admin-keys", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list admin keys status = %d, body = %s", resp.StatusCode, data)
	}
	foundExpiry := false
	for _, item := range decode[struct {
		Items []struct {
			ID        string     `json:"id"`
			ExpiresAt *time.Time `json:"expires_at"`
		} `json:"items"`
	}](t, data).Items {
		if item.ID == createdAdmin.ID && item.ExpiresAt != nil && item.ExpiresAt.Equal(future) {
			foundExpiry = true
		}
	}
	if !foundExpiry {
		t.Fatalf("admin key list missing expires_at for %s: %s", createdAdmin.ID, data)
	}

	resp, data = api.do(http.MethodPost, "/api/v1/admin-keys", map[string]any{"name": "no-expiry-admin"})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create non-expiring admin key status = %d, body = %s", resp.StatusCode, data)
	}
	if got := decode[struct {
		ExpiresAt *time.Time `json:"expires_at"`
	}](t, data).ExpiresAt; got != nil {
		t.Fatalf("non-expiring admin key ExpiresAt = %v, want nil", got)
	}

	resp, data = api.do(http.MethodPost, "/api/v1/send-keys", map[string]any{
		"application_id": appID,
		"route_id":       expiryRouteID,
		"name":           "future-send",
		"expires_at":     future.Format(time.RFC3339),
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create expiring send key status = %d, body = %s", resp.StatusCode, data)
	}
	createdSend := decode[struct {
		ID        string     `json:"id"`
		APIKey    string     `json:"api_key"`
		ExpiresAt *time.Time `json:"expires_at"`
	}](t, data)
	if createdSend.ID == "" || createdSend.APIKey == "" || createdSend.ExpiresAt == nil || !createdSend.ExpiresAt.Equal(future) {
		t.Fatal("created expiring send key fields invalid")
	}
	resp, data = api.doWithKey(http.MethodGet, "/api/v1/send/context", nil, createdSend.APIKey)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("valid unexpired send key status = %d, body = %s", resp.StatusCode, data)
	}
	resp, data = api.do(http.MethodGet, "/api/v1/send-keys", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list send keys status = %d, body = %s", resp.StatusCode, data)
	}
	foundSendExpiry := false
	for _, item := range decode[struct {
		Items []struct {
			ID        string     `json:"id"`
			ExpiresAt *time.Time `json:"expires_at"`
		} `json:"items"`
	}](t, data).Items {
		if item.ID == createdSend.ID && item.ExpiresAt != nil && item.ExpiresAt.Equal(future) {
			foundSendExpiry = true
		}
	}
	if !foundSendExpiry {
		t.Fatalf("send key list missing expires_at for %s: %s", createdSend.ID, data)
	}

	for _, tc := range []struct {
		path    string
		body    map[string]any
		wantMsg string
	}{
		{"/api/v1/admin-keys", map[string]any{"name": "bad-admin", "expires_at": "not-a-time"}, "RFC 3339"},
		{"/api/v1/admin-keys", map[string]any{"name": "empty-admin", "expires_at": ""}, "RFC 3339"},
		{"/api/v1/admin-keys", map[string]any{"name": "blank-admin", "expires_at": "   "}, "RFC 3339"},
		{"/api/v1/admin-keys", map[string]any{"name": "past-admin", "expires_at": past.Format(time.RFC3339)}, "future"},
		{"/api/v1/send-keys", map[string]any{"application_id": appID, "route_id": expiryRouteID, "name": "bad-send", "expires_at": "not-a-time"}, "RFC 3339"},
		{"/api/v1/send-keys", map[string]any{"application_id": appID, "route_id": expiryRouteID, "name": "empty-send", "expires_at": ""}, "RFC 3339"},
		{"/api/v1/send-keys", map[string]any{"application_id": appID, "route_id": expiryRouteID, "name": "blank-send", "expires_at": "   "}, "RFC 3339"},
		{"/api/v1/send-keys", map[string]any{"application_id": appID, "route_id": expiryRouteID, "name": "past-send", "expires_at": past.Format(time.RFC3339)}, "future"},
	} {
		resp, data = api.do(http.MethodPost, tc.path, tc.body)
		if resp.StatusCode != http.StatusBadRequest || !strings.Contains(string(data), tc.wantMsg) {
			t.Fatalf("POST %s body=%v status = %d, body = %s; want 400 containing %q", tc.path, tc.body, resp.StatusCode, data, tc.wantMsg)
		}
	}

	now := time.Now().UTC()
	expiredAdminSecret := "expired-admin-secret"
	adminSum := sha256.Sum256([]byte(expiredAdminSecret))
	if err := api.st.CreateAdminKey(t.Context(), &model.AdminKey{
		ID: "expired-admin-key", Name: "expired-admin-key",
		KeyHash: hex.EncodeToString(adminSum[:]), KeyHint: "nh_admin_…test",
		ExpiresAt: &past, CreatedAt: now,
	}); err != nil {
		t.Fatalf("seed expired admin key: %v", err)
	}
	resp, data = api.doWithKey(http.MethodGet, "/api/v1/channels", nil, expiredAdminSecret)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expired admin key status = %d, want 401, body = %s", resp.StatusCode, data)
	}

	expiredSendSecret := "expired-send-secret"
	sendSum := sha256.Sum256([]byte(expiredSendSecret))
	if err := api.st.CreateSendKey(t.Context(), &model.SendKey{
		ID: "expired-send-key", ApplicationID: appID, RouteID: expiryRouteID, Name: "expired-send-key",
		KeyHash: hex.EncodeToString(sendSum[:]), KeyHint: "nh_send_…test",
		ExpiresAt: &past, CreatedAt: now,
	}); err != nil {
		t.Fatalf("seed expired send key: %v", err)
	}
	resp, data = api.doWithKey(http.MethodGet, "/api/v1/send/context", nil, expiredSendSecret)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expired send key status = %d, want 401, body = %s", resp.StatusCode, data)
	}

	// Expired keys stay visible in the lists and can still be deleted.
	resp, data = api.do(http.MethodGet, "/api/v1/admin-keys", nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(data), `"id":"expired-admin-key"`) {
		t.Fatalf("expired admin key missing from list: %d %s", resp.StatusCode, data)
	}
	resp, data = api.do(http.MethodGet, "/api/v1/send-keys", nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(data), `"id":"expired-send-key"`) {
		t.Fatalf("expired send key missing from list: %d %s", resp.StatusCode, data)
	}
	resp, data = api.do(http.MethodDelete, "/api/v1/admin-keys/expired-admin-key", nil)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("delete expired admin key status = %d, body = %s", resp.StatusCode, data)
	}
	resp, data = api.do(http.MethodDelete, "/api/v1/send-keys/expired-send-key", nil)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("delete expired send key status = %d, body = %s", resp.StatusCode, data)
	}
	resp, data = api.do(http.MethodGet, "/api/v1/admin-keys", nil)
	if resp.StatusCode != http.StatusOK || strings.Contains(string(data), `"id":"expired-admin-key"`) {
		t.Fatalf("deleted expired admin key still listed: %d %s", resp.StatusCode, data)
	}
	resp, data = api.do(http.MethodGet, "/api/v1/send-keys", nil)
	if resp.StatusCode != http.StatusOK || strings.Contains(string(data), `"id":"expired-send-key"`) {
		t.Fatalf("deleted expired send key still listed: %d %s", resp.StatusCode, data)
	}
	resp, data = api.do(http.MethodGet, "/api/v1/applications/"+appID, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("application removed after deleting expired key: %d %s", resp.StatusCode, data)
	}
}

func TestKeyExpiryNullAndTimezoneNormalization(t *testing.T) {
	api := newTestAPI(t)
	appID := createTestApplication(t, api, "timezone-app")
	tzChannelID := createTestChannelID(t, api, "timezone-log", "log", map[string]any{"level": "info"})
	tzRouteID := createTestRouteForChannel(t, api, appID, "timezone-route", tzChannelID, "info")

	resp, data := api.do(http.MethodPost, "/api/v1/admin-keys", map[string]any{
		"name":       "null-expiry-admin",
		"expires_at": nil,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create admin key with null expires_at status = %d, body = %s", resp.StatusCode, data)
	}
	if !strings.Contains(string(data), `"expires_at":null`) {
		t.Fatalf("null expires_at response must include explicit null: %s", data)
	}
	if got := decode[struct {
		ExpiresAt *time.Time `json:"expires_at"`
	}](t, data).ExpiresAt; got != nil {
		t.Fatalf("null expires_at decoded as %v, want nil", got)
	}

	resp, data = api.do(http.MethodPost, "/api/v1/send-keys", map[string]any{
		"application_id": appID,
		"route_id":       tzRouteID,
		"name":           "offset-expiry-send",
		"expires_at":     "2099-01-01T08:00:00+08:00",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create send key with offset expires_at status = %d, body = %s", resp.StatusCode, data)
	}
	wantUTC := time.Date(2099, 1, 1, 0, 0, 0, 0, time.UTC)
	created := decode[struct {
		ID        string     `json:"id"`
		APIKey    string     `json:"api_key"`
		ExpiresAt *time.Time `json:"expires_at"`
	}](t, data)
	if created.ExpiresAt == nil || !created.ExpiresAt.Equal(wantUTC) {
		t.Fatalf("offset expires_at = %v, want %v", created.ExpiresAt, wantUTC)
	}
	if !strings.Contains(string(data), `"expires_at":"2099-01-01T00:00:00Z"`) {
		t.Fatalf("offset expires_at response is not UTC: %s", data)
	}

	resp, data = api.doWithKey(http.MethodGet, "/api/v1/send/context", nil, created.APIKey)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("unexpired key with offset expiry rejected: %d %s", resp.StatusCode, data)
	}
	resp, data = api.do(http.MethodGet, "/api/v1/send-keys", nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(data), `"expires_at":"2099-01-01T00:00:00Z"`) {
		t.Fatalf("send key list missing normalized expires_at: %d %s", resp.StatusCode, data)
	}
}

func TestApplicationsAndKeyRotationAttribution(t *testing.T) {
	api := newTestAPI(t)

	resp, data := api.do(http.MethodPost, "/api/v1/channels", map[string]any{
		"name": "local-log", "type": "log", "config": map[string]string{"level": "info"},
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create channel status = %d, body = %s", resp.StatusCode, data)
	}
	localLogID := decode[model.Channel](t, data).ID
	appB := createTestApplication(t, api, "B 应用")
	appA := createTestApplication(t, api, "A 应用")
	routeAID := createTestRouteForChannel(t, api, appA, "app-a-route", localLogID, "info")
	routeBID := createTestRouteForChannel(t, api, appB, "app-b-route", localLogID, "info")

	resp, data = api.do(http.MethodGet, "/api/v1/applications", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list applications status = %d, body = %s", resp.StatusCode, data)
	}
	apps := decode[struct {
		Items []struct {
			ID        string    `json:"id"`
			Name      string    `json:"name"`
			CreatedAt time.Time `json:"created_at"`
			UpdatedAt time.Time `json:"updated_at"`
		} `json:"items"`
	}](t, data)
	if len(apps.Items) != 2 || apps.Items[0].ID != appA || apps.Items[0].Name != "A 应用" ||
		apps.Items[1].ID != appB || apps.Items[1].Name != "B 应用" ||
		apps.Items[0].CreatedAt.IsZero() || apps.Items[0].UpdatedAt.IsZero() {
		t.Fatalf("listed applications = %+v", apps.Items)
	}

	resp, data = api.do(http.MethodGet, "/api/v1/applications/"+appA, nil)
	if resp.StatusCode != http.StatusOK || decode[struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}](t, data).Name != "A 应用" {
		t.Fatalf("get application status = %d, body = %s", resp.StatusCode, data)
	}
	resp, data = api.do(http.MethodGet, "/api/v1/applications/missing", nil)
	if resp.StatusCode != http.StatusNotFound || errorCode(t, data) != "application_not_found" {
		t.Fatalf("get missing application = %d %s", resp.StatusCode, data)
	}
	resp, data = api.do(http.MethodPatch, "/api/v1/applications/missing", map[string]any{"name": "x"})
	if resp.StatusCode != http.StatusNotFound || errorCode(t, data) != "application_not_found" {
		t.Fatalf("rename missing application = %d %s", resp.StatusCode, data)
	}
	resp, data = api.do(http.MethodPost, "/api/v1/applications", map[string]any{"name": "A 应用"})
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("duplicate application create status = %d, body = %s", resp.StatusCode, data)
	}
	resp, data = api.do(http.MethodPatch, "/api/v1/applications/"+appB, map[string]any{"name": "A 应用"})
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("duplicate application rename status = %d, body = %s", resp.StatusCode, data)
	}
	for _, tc := range []struct {
		method string
		path   string
		body   any
	}{
		{http.MethodPost, "/api/v1/applications", map[string]any{"name": " "}},
		{http.MethodPatch, "/api/v1/applications/" + appB, map[string]any{"name": ""}},
	} {
		resp, data = api.do(tc.method, tc.path, tc.body)
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("%s %s invalid name status = %d, body = %s", tc.method, tc.path, resp.StatusCode, data)
		}
	}

	for _, body := range []map[string]any{
		{"name": "no-app"},
		{"name": "blank-app", "application_id": "   "},
		{"name": "unknown-app", "application_id": "missing"},
	} {
		resp, data = api.do(http.MethodPost, "/api/v1/send-keys", body)
		if resp.StatusCode != http.StatusBadRequest || errorCode(t, data) != "invalid_request" {
			t.Fatalf("create send key body=%v status = %d, body = %s", body, resp.StatusCode, data)
		}
	}

	createKey := func(applicationID, routeID, name string) (string, string) {
		t.Helper()
		resp, data := api.do(http.MethodPost, "/api/v1/send-keys", map[string]any{
			"application_id": applicationID,
			"route_id":       routeID,
			"name":           name,
		})
		if resp.StatusCode != http.StatusCreated {
			t.Fatalf("create send key %s/%s status = %d, body = %s", applicationID, name, resp.StatusCode, data)
		}
		created := decode[struct {
			ID              string `json:"id"`
			ApplicationID   string `json:"application_id"`
			ApplicationName string `json:"application_name"`
			APIKey          string `json:"api_key"`
		}](t, data)
		if created.ID == "" || created.APIKey == "" || created.ApplicationID != applicationID {
			t.Fatalf("created send key fields = %+v", created)
		}
		return created.ID, created.APIKey
	}
	keyA, secretA := createKey(appA, routeAID, "primary")
	keyB, _ := createKey(appB, routeBID, "primary")
	_ = keyB

	resp, data = api.do(http.MethodPost, "/api/v1/send-keys", map[string]any{
		"application_id": appA,
		"route_id":       routeAID,
		"name":           "primary",
	})
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("duplicate send key name in same application status = %d, body = %s", resp.StatusCode, data)
	}

	resp, data = api.do(http.MethodGet, "/api/v1/send-keys", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list send keys status = %d, body = %s", resp.StatusCode, data)
	}
	keys := decode[struct {
		Items []struct {
			ID              string `json:"id"`
			ApplicationID   string `json:"application_id"`
			ApplicationName string `json:"application_name"`
		} `json:"items"`
	}](t, data)
	if len(keys.Items) != 2 ||
		keys.Items[0].ApplicationID != appA || keys.Items[0].ApplicationName != "A 应用" ||
		keys.Items[1].ApplicationID != appB || keys.Items[1].ApplicationName != "B 应用" {
		t.Fatalf("listed send keys = %+v", keys.Items)
	}

	for _, tc := range []struct {
		method string
		path   string
		body   any
	}{
		{http.MethodGet, "/api/v1/applications", nil},
		{http.MethodPost, "/api/v1/applications", map[string]any{"name": "forbidden"}},
		{http.MethodPatch, "/api/v1/applications/" + appA, map[string]any{"name": "forbidden"}},
	} {
		resp, data = api.doWithKey(tc.method, tc.path, tc.body, secretA)
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("send key %s %s status = %d, want 403, body = %s", tc.method, tc.path, resp.StatusCode, data)
		}
	}

	send := func(secret, title string) model.Notification {
		t.Helper()
		resp, data := api.doWithKey(http.MethodPost, "/api/v1/notifications", map[string]any{
			"title": title, "content": "content", "severity": "info",
		}, secret)
		if resp.StatusCode != http.StatusCreated {
			t.Fatalf("send %q status = %d, body = %s", title, resp.StatusCode, data)
		}
		return decode[model.Notification](t, data)
	}
	first := send(secretA, "before rotation")
	if first.ApplicationID != appA || first.ApplicationName != "A 应用" ||
		first.RouteID != routeAID || first.RouteName != "app-a-route" {
		t.Fatalf("send response attribution = app %q/%q route %q/%q", first.ApplicationID, first.ApplicationName, first.RouteID, first.RouteName)
	}
	resp, data = api.do(http.MethodDelete, "/api/v1/send-keys/"+keyA, nil)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("delete key A status = %d, body = %s", resp.StatusCode, data)
	}
	resp, data = api.doWithKey(http.MethodGet, "/api/v1/send/context", nil, secretA)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("deleted key A status = %d, want 401, body = %s", resp.StatusCode, data)
	}
	_, secretA2 := createKey(appA, routeAID, "rotated")
	second := send(secretA2, "after rotation")
	if second.ApplicationID != appA || second.ApplicationName != "A 应用" ||
		second.RouteID != routeAID || second.RouteName != "app-a-route" {
		t.Fatalf("rotated send response attribution = app %q/%q route %q/%q", second.ApplicationID, second.ApplicationName, second.RouteID, second.RouteName)
	}

	resp, data = api.do(http.MethodPost, "/api/v1/notifications", map[string]any{
		"title": "admin send", "content": "no app", "severity": "info", "channels": []string{"local-log"},
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("admin send status = %d, body = %s", resp.StatusCode, data)
	}
	adminNotification := decode[model.Notification](t, data)
	if adminNotification.ApplicationID != "" || adminNotification.ApplicationName != "" ||
		adminNotification.RouteID != "" || adminNotification.RouteName != "" {
		t.Fatalf("admin notification attribution = app %q/%q route %q/%q, want empty", adminNotification.ApplicationID, adminNotification.ApplicationName, adminNotification.RouteID, adminNotification.RouteName)
	}
	if strings.Contains(string(data), `"application_id"`) || strings.Contains(string(data), `"application_name"`) ||
		strings.Contains(string(data), `"route_id"`) || strings.Contains(string(data), `"route_name"`) {
		t.Fatalf("admin notification response included attribution fields: %s", data)
	}

	resp, data = api.do(http.MethodGet, "/api/v1/notifications?application_id="+appA, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list notifications by app A status = %d, body = %s", resp.StatusCode, data)
	}
	listed := decode[struct {
		Items []model.Notification `json:"items"`
		Total int                  `json:"total"`
	}](t, data)
	if listed.Total != 2 || len(listed.Items) != 2 {
		t.Fatalf("app A notifications total=%d items=%+v, want 2", listed.Total, listed.Items)
	}
	ids := map[string]bool{}
	for _, item := range listed.Items {
		ids[item.ID] = true
		if item.ApplicationID != appA || item.ApplicationName != "A 应用" {
			t.Fatalf("filtered notification application = %q/%q", item.ApplicationID, item.ApplicationName)
		}
	}
	if !ids[first.ID] || !ids[second.ID] || ids[adminNotification.ID] {
		t.Fatalf("filtered notification ids = %+v", ids)
	}
	resp, data = api.do(http.MethodGet, "/api/v1/notifications?application_id="+appB, nil)
	if resp.StatusCode != http.StatusOK || decode[struct {
		Total int `json:"total"`
	}](t, data).Total != 0 {
		t.Fatalf("app B notifications status = %d, body = %s", resp.StatusCode, data)
	}

	resp, data = api.do(http.MethodGet, "/api/v1/notifications/"+first.ID, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("get notification status = %d, body = %s", resp.StatusCode, data)
	}
	detail := decode[model.Notification](t, data)
	if detail.ApplicationID != appA || detail.ApplicationName != "A 应用" {
		t.Fatalf("notification detail application = %q/%q", detail.ApplicationID, detail.ApplicationName)
	}

	resp, data = api.do(http.MethodPatch, "/api/v1/applications/"+appA, map[string]any{"name": "A 应用-新"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("rename app A status = %d, body = %s", resp.StatusCode, data)
	}
	resp, data = api.do(http.MethodGet, "/api/v1/notifications/"+first.ID, nil)
	if resp.StatusCode != http.StatusOK || decode[model.Notification](t, data).ApplicationName != "A 应用-新" {
		t.Fatalf("renamed notification detail status = %d, body = %s", resp.StatusCode, data)
	}
	resp, data = api.do(http.MethodGet, "/api/v1/notifications?application_id="+appA, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list notifications after rename status = %d, body = %s", resp.StatusCode, data)
	}
	renamedList := decode[struct {
		Items []model.Notification `json:"items"`
		Total int                  `json:"total"`
	}](t, data)
	if renamedList.Total != 2 || len(renamedList.Items) != 2 {
		t.Fatalf("renamed app notifications total=%d items=%+v", renamedList.Total, renamedList.Items)
	}
	for _, item := range renamedList.Items {
		if item.ApplicationName != "A 应用-新" {
			t.Fatalf("renamed app notification name = %q", item.ApplicationName)
		}
	}
}

func TestSendKeyManagementAndAuthentication(t *testing.T) {
	api := newTestAPI(t)
	appID := createTestApplication(t, api, "billing-app")
	otherAppID := createTestApplication(t, api, "other-app")

	channelIDs := make(map[string]string)
	for _, name := range []string{"allowed", "blocked", "other"} {
		channelIDs[name] = createTestChannelID(t, api, name, "log", map[string]any{"level": "info"})
	}
	routeID := createTestRouteForChannel(t, api, appID, "billing-main", channelIDs["allowed"], "warning")
	otherRouteID := createTestRouteForChannel(t, api, appID, "billing-other", channelIDs["blocked"], "info")
	foreignRouteID := createTestRouteForChannel(t, api, otherAppID, "other-main", channelIDs["other"], "info")

	// route_id is required and must belong to the target application.
	for _, body := range []map[string]any{
		{"application_id": appID, "name": "missing-route"},
		{"application_id": appID, "route_id": "missing", "name": "unknown-route"},
		{"application_id": appID, "route_id": foreignRouteID, "name": "foreign-route"},
		{"name": "missing-app"},
		{"name": "blank-app", "application_id": "   "},
		{"name": "unknown-app", "application_id": "missing", "route_id": routeID},
	} {
		resp, data := api.do(http.MethodPost, "/api/v1/send-keys", body)
		if resp.StatusCode != http.StatusBadRequest || errorCode(t, data) != "invalid_request" {
			t.Fatalf("create send key body=%v status = %d, body = %s, want 400 invalid_request", body, resp.StatusCode, data)
		}
	}

	resp, data := api.do(http.MethodPost, "/api/v1/send-keys", map[string]any{
		"application_id": appID,
		"route_id":       routeID,
		"name":           "billing",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create send key status = %d, want 201, body = %s", resp.StatusCode, data)
	}
	if strings.Contains(string(data), "key_hash") || strings.Contains(string(data), "allowed_channels") {
		t.Fatalf("create send key response leaked forbidden fields: %s", data)
	}
	created := decode[struct {
		ID              string   `json:"id"`
		ApplicationID   string   `json:"application_id"`
		ApplicationName string   `json:"application_name"`
		RouteID         string   `json:"route_id"`
		RouteName       string   `json:"route_name"`
		Name            string   `json:"name"`
		KeyHint         string   `json:"key_hint"`
		AllowedChannels []string `json:"allowed_channels"`
		APIKey          string   `json:"api_key"`
	}](t, data)
	if created.ID == "" || created.ApplicationID != appID || created.ApplicationName != "billing-app" ||
		created.RouteID != routeID || created.RouteName != "billing-main" ||
		created.Name != "billing" || created.APIKey == "" || created.KeyHint == "" || created.AllowedChannels != nil {
		t.Fatalf("created send key fields = %+v", created)
	}
	if created.KeyHint == created.APIKey || !strings.HasPrefix(created.APIKey, "nh_send_") {
		t.Fatal("send key secret/hint format unexpected")
	}

	resp, data = api.do(http.MethodGet, "/api/v1/send-keys", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list send keys status = %d, body = %s", resp.StatusCode, data)
	}
	if strings.Contains(string(data), created.APIKey) || strings.Contains(string(data), "api_key") ||
		strings.Contains(string(data), "allowed_channels") {
		t.Fatalf("list send keys leaked secret or forbidden field: %s", data)
	}
	listed := decode[struct {
		Items []struct {
			ID              string `json:"id"`
			ApplicationID   string `json:"application_id"`
			ApplicationName string `json:"application_name"`
			RouteID         string `json:"route_id"`
			RouteName       string `json:"route_name"`
			Name            string `json:"name"`
			KeyHint         string `json:"key_hint"`
		} `json:"items"`
	}](t, data)
	if len(listed.Items) != 1 || listed.Items[0].ID != created.ID || listed.Items[0].KeyHint != created.KeyHint ||
		listed.Items[0].ApplicationID != appID || listed.Items[0].ApplicationName != "billing-app" ||
		listed.Items[0].RouteID != routeID || listed.Items[0].RouteName != "billing-main" {
		t.Fatalf("listed send keys = %+v", listed.Items)
	}

	resp, data = api.do(http.MethodPost, "/api/v1/send-keys", map[string]any{
		"application_id": appID, "route_id": routeID, "name": "billing",
	})
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("duplicate send key name status = %d, want 409, body = %s", resp.StatusCode, data)
	}
	resp, data = api.do(http.MethodPost, "/api/v1/send-keys", map[string]any{
		"application_id": appID, "route_id": routeID, "name": " ",
	})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("empty send key name status = %d, want 400, body = %s", resp.StatusCode, data)
	}

	// Managed key context exposes key/app/route metadata and only enabled route channels.
	resp, data = api.doWithKey(http.MethodGet, "/api/v1/send/context", nil, created.APIKey)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("managed key context status = %d, body = %s", resp.StatusCode, data)
	}
	managedContext := decodeSendContext(t, data)
	if managedContext.KeyID != created.ID || managedContext.KeyName != "billing" || managedContext.KeyHint != created.KeyHint ||
		managedContext.ApplicationID != appID || managedContext.ApplicationName != "billing-app" ||
		managedContext.RouteID != routeID || managedContext.RouteName != "billing-main" || !managedContext.RouteEnabled {
		t.Fatalf("managed key context = %+v", managedContext)
	}
	if len(managedContext.Channels) != 1 || managedContext.Channels[0].ID != channelIDs["allowed"] ||
		managedContext.Channels[0].Name != "allowed" || managedContext.Channels[0].MinSeverity != "warning" {
		t.Fatalf("managed key context channels = %+v", managedContext.Channels)
	}

	// The key may not submit channels (any form) and severity is required.
	for _, body := range []map[string]any{
		{"title": "managed-key", "content": "forbidden channels", "severity": "warning", "channels": []string{"allowed"}},
		{"title": "managed-key", "content": "forbidden channels", "severity": "warning", "channels": []string{}},
		{"title": "managed-key", "content": "forbidden channels", "severity": "warning", "channels": nil},
		{"title": "managed-key", "content": "missing severity"},
	} {
		resp, data = api.doWithKey(http.MethodPost, "/api/v1/notifications", body, created.APIKey)
		if resp.StatusCode != http.StatusBadRequest || errorCode(t, data) != "invalid_request" {
			t.Fatalf("managed key body=%v status = %d, body = %s, want 400 invalid_request", body, resp.StatusCode, data)
		}
	}

	// Valid route send uses the bound route and hides channel_config.
	resp, data = api.doWithKey(http.MethodPost, "/api/v1/notifications", map[string]any{
		"title": "managed-key", "content": "allowed route", "severity": "warning",
	}, created.APIKey)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("managed key send status = %d, body = %s", resp.StatusCode, data)
	}
	notification := decode[model.Notification](t, data)
	if notification.RouteID != routeID || notification.RouteName != "billing-main" ||
		len(notification.Deliveries) != 1 || notification.Deliveries[0].Status != model.DeliveryStatusSuccess {
		t.Fatalf("managed key send response = %+v", notification)
	}
	var sendResponse struct {
		Deliveries []map[string]json.RawMessage `json:"deliveries"`
	}
	if err := json.Unmarshal(data, &sendResponse); err != nil {
		t.Fatalf("decode managed key send response: %v", err)
	}
	if _, ok := sendResponse.Deliveries[0]["channel_config"]; ok {
		t.Fatalf("managed key send response leaked channel_config: %s", data)
	}

	// PATCH changes only route_id, validates ownership/fields, and audits.
	for _, tc := range []struct {
		path   string
		body   any
		status int
		code   string
	}{
		{"/api/v1/send-keys/" + created.ID, map[string]any{"route_id": otherRouteID}, http.StatusOK, ""},
		{"/api/v1/send-keys/" + created.ID, map[string]any{"route_id": routeID, "name": "rename"}, http.StatusBadRequest, "invalid_request"},
		{"/api/v1/send-keys/" + created.ID, map[string]any{"route_id": routeID, "allowed_channels": []string{}}, http.StatusBadRequest, "invalid_request"},
		{"/api/v1/send-keys/" + created.ID, map[string]any{}, http.StatusBadRequest, "invalid_request"},
		{"/api/v1/send-keys/" + created.ID, map[string]any{"route_id": foreignRouteID}, http.StatusBadRequest, "invalid_request"},
		{"/api/v1/send-keys/missing", map[string]any{"route_id": routeID}, http.StatusNotFound, "send_key_not_found"},
	} {
		var reqBody any = tc.body
		resp, data = api.do(http.MethodPatch, tc.path, reqBody)
		if resp.StatusCode != tc.status {
			t.Fatalf("PATCH %s body=%v status = %d, body = %s, want %d", tc.path, reqBody, resp.StatusCode, data, tc.status)
		}
		if tc.code != "" && errorCode(t, data) != tc.code {
			t.Fatalf("PATCH %s body=%v error code = %s, want %s", tc.path, reqBody, errorCode(t, data), tc.code)
		}
		if tc.status == http.StatusOK {
			updated := decode[struct {
				ID        string `json:"id"`
				RouteID   string `json:"route_id"`
				RouteName string `json:"route_name"`
			}](t, data)
			if updated.ID != created.ID || updated.RouteID != otherRouteID || updated.RouteName != "billing-other" {
				t.Fatalf("patched send key = %+v", updated)
			}
		}
	}

	// After rebinding, the same key delivers to the new route's channel.
	resp, data = api.doWithKey(http.MethodPost, "/api/v1/notifications", map[string]any{
		"title": "managed-key-rebound", "content": "blocked route", "severity": "info",
	}, created.APIKey)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("rebound key send status = %d, body = %s", resp.StatusCode, data)
	}
	rebound := decode[model.Notification](t, data)
	if rebound.RouteID != otherRouteID || rebound.RouteName != "billing-other" ||
		len(rebound.Deliveries) != 1 || rebound.Deliveries[0].ChannelID != channelIDs["blocked"] {
		t.Fatalf("rebound key send = %+v", rebound)
	}

	for _, path := range []string{"/api/v1/channels", "/api/v1/send-keys", "/api/v1/notifications", "/api/v1/routes"} {
		resp, data = api.doWithKey(http.MethodGet, path, nil, created.APIKey)
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("managed key GET %s status = %d, want 403, body = %s", path, resp.StatusCode, data)
		}
	}

	// A legacy key without a route binding fails until patched.
	legacySecret := "legacy-unbound-send-key"
	legacySum := sha256.Sum256([]byte(legacySecret))
	if err := api.st.CreateSendKey(t.Context(), &model.SendKey{
		ID: "legacy-unbound", ApplicationID: appID, Name: "legacy-unbound",
		KeyHash: hex.EncodeToString(legacySum[:]), KeyHint: "nh_send_…test", CreatedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatalf("seed legacy key: %v", err)
	}
	resp, data = api.doWithKey(http.MethodGet, "/api/v1/send/context", nil, legacySecret)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("legacy unbound context status = %d, want 200, body = %s", resp.StatusCode, data)
	}
	legacyContext := decodeSendContext(t, data)
	if legacyContext.KeyID != "legacy-unbound" || legacyContext.KeyName != "legacy-unbound" ||
		legacyContext.ApplicationID != appID || legacyContext.RouteID != "" || legacyContext.RouteName != "" ||
		legacyContext.RouteEnabled || legacyContext.Channels == nil || len(legacyContext.Channels) != 0 {
		t.Fatalf("legacy unbound context = %+v", legacyContext)
	}
	resp, data = api.doWithKey(http.MethodPost, "/api/v1/notifications", map[string]any{
		"title": "legacy", "content": "unbound", "severity": "info",
	}, legacySecret)
	if resp.StatusCode != http.StatusForbidden || errorCode(t, data) != "route_not_configured" {
		t.Fatalf("legacy unbound send = %d %s, want 403 route_not_configured", resp.StatusCode, data)
	}
	resp, data = api.do(http.MethodPatch, "/api/v1/send-keys/legacy-unbound", map[string]any{"route_id": routeID})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("bind legacy key status = %d, body = %s", resp.StatusCode, data)
	}
	resp, data = api.doWithKey(http.MethodGet, "/api/v1/send/context", nil, legacySecret)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("legacy bound context status = %d, want 200, body = %s", resp.StatusCode, data)
	}
	legacyBound := decodeSendContext(t, data)
	if legacyBound.RouteID != routeID || legacyBound.RouteName != "billing-main" || !legacyBound.RouteEnabled || len(legacyBound.Channels) != 1 {
		t.Fatalf("legacy bound context = %+v", legacyBound)
	}
	resp, data = api.doWithKey(http.MethodPost, "/api/v1/notifications", map[string]any{
		"title": "legacy bound", "content": "works", "severity": "warning",
	}, legacySecret)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("bound legacy key send status = %d, body = %s", resp.StatusCode, data)
	}

	// A valid send key cannot delete send keys; admin deletion revokes it.
	resp, data = api.doWithKey(http.MethodDelete, "/api/v1/send-keys/"+created.ID, nil, created.APIKey)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("managed key delete send key status = %d, want 403, body = %s", resp.StatusCode, data)
	}
	resp, data = api.do(http.MethodDelete, "/api/v1/send-keys/"+created.ID, nil)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("admin delete send key status = %d, want 204, body = %s", resp.StatusCode, data)
	}
	resp, data = api.doWithKey(http.MethodGet, "/api/v1/send/context", nil, created.APIKey)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("deleted send key status = %d, want 401, body = %s", resp.StatusCode, data)
	}
	resp, data = api.do(http.MethodDelete, "/api/v1/send-keys/"+created.ID, nil)
	if resp.StatusCode != http.StatusNotFound || errorCode(t, data) != "send_key_not_found" {
		t.Fatalf("delete missing send key = %d %s", resp.StatusCode, data)
	}
}

func TestSendKeysHaveIndependentRateLimits(t *testing.T) {
	api := newTestAPIWithConfig(t, config.Config{
		RateLimitRPS:   0.001,
		RateLimitBurst: 1,
	})
	ctx := t.Context()
	now := time.Now().UTC()
	if err := api.st.CreateChannel(ctx, &model.Channel{
		ID: "ch_rate", Name: "local-log", Type: model.ChannelTypeLog, Enabled: true,
		Config: json.RawMessage(`{"level":"info"}`), CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("create channel: %v", err)
	}
	if err := api.st.CreateApplication(ctx, &model.Application{
		ID: "app_rate", Name: "rate-app", Enabled: true, CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("create application: %v", err)
	}
	routeID := createTestRouteForChannel(t, api, "app_rate", "rate-route", "ch_rate", "info")
	keys := []string{
		"rate-limit-secret-key-one",
		"rate-limit-secret-key-two",
	}
	for i, secret := range keys {
		sum := sha256.Sum256([]byte(secret))
		if err := api.st.CreateSendKey(ctx, &model.SendKey{
			ID:            "send-key-rate-" + string(rune('0'+i)),
			ApplicationID: "app_rate",
			RouteID:       routeID,
			Name:          "rate-key-" + string(rune('0'+i)),
			KeyHash:       hex.EncodeToString(sum[:]),
			KeyHint:       "nh_send_…test",
			CreatedAt:     now,
		}); err != nil {
			t.Fatalf("create send key %d: %v", i, err)
		}
	}

	resp, data := api.doWithKey(http.MethodGet, "/api/v1/send/context", nil, keys[0])
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("first key request status = %d, body = %s", resp.StatusCode, data)
	}
	resp, data = api.doWithKey(http.MethodGet, "/api/v1/send/context", nil, keys[0])
	if resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("first key second request status = %d, want 429, body = %s", resp.StatusCode, data)
	}
	resp, data = api.doWithKey(http.MethodGet, "/api/v1/send/context", nil, keys[1])
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("second key request status = %d, want 200, body = %s", resp.StatusCode, data)
	}
}

func TestEmptyChannelListAndDeliverySnapshot(t *testing.T) {
	api := newTestAPI(t)

	resp, data := api.do(http.MethodGet, "/api/v1/channels", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list channels status = %d, body = %s", resp.StatusCode, data)
	}
	var rawList map[string]json.RawMessage
	if err := json.Unmarshal(data, &rawList); err != nil {
		t.Fatalf("decode channel list: %v", err)
	}
	if string(rawList["items"]) != "[]" {
		t.Fatalf("empty channel list = %s, want []", data)
	}

	resp, data = api.do(http.MethodPost, "/api/v1/channels", map[string]any{
		"name":   "local-log",
		"type":   "log",
		"config": map[string]string{"level": "info"},
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create channel status = %d, body = %s", resp.StatusCode, data)
	}

	resp, data = api.do(http.MethodPost, "/api/v1/notifications", map[string]any{
		"title":    "snapshot",
		"content":  "delivery keeps config",
		"severity": "info",
		"channels": []string{"local-log"},
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("send status = %d, body = %s", resp.StatusCode, data)
	}
	notification := decode[model.Notification](t, data)
	if len(notification.Deliveries) != 1 {
		t.Fatalf("deliveries = %+v", notification.Deliveries)
	}
	if got := string(notification.Deliveries[0].ChannelConfig); got != `{"level":"info"}` {
		t.Fatalf("delivery channel_config = %s", got)
	}
}

func TestReadinessAndJSONErrors(t *testing.T) {
	api := newTestAPI(t)

	resp, data := api.doWithKey(http.MethodGet, "/readyz", nil, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("readyz status = %d, body = %s", resp.StatusCode, data)
	}

	resp, data = api.doWithKey(http.MethodGet, "/does-not-exist", nil, "")
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("unknown route status = %d, want 404, body = %s", resp.StatusCode, data)
	}
	if contentType := resp.Header.Get("Content-Type"); !strings.HasPrefix(contentType, "application/json") {
		t.Fatalf("unknown route content type = %q", contentType)
	}
	var notFound struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(data, &notFound); err != nil || notFound.Error.Code != "not_found" {
		t.Fatalf("unknown route body = %s, err = %v", data, err)
	}

	resp, data = api.doWithKey(http.MethodPost, "/healthz", nil, "")
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("wrong method status = %d, want 405, body = %s", resp.StatusCode, data)
	}
}

func TestApplicationDisableAndUpdateAPI(t *testing.T) {
	api := newTestAPI(t)
	disableChannelID := createTestChannelID(t, api, "local-log", "log", map[string]any{"level": "info"})

	resp, data := api.do(http.MethodPost, "/api/v1/applications", map[string]any{"name": "支付系统"})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create application status = %d, body = %s", resp.StatusCode, data)
	}
	created := decode[struct {
		ID      string `json:"id"`
		Name    string `json:"name"`
		Enabled bool   `json:"enabled"`
	}](t, data)
	if created.ID == "" || created.Name != "支付系统" || !created.Enabled {
		t.Fatalf("created application = %+v", created)
	}
	appID := created.ID
	disableRouteID := createTestRouteForChannel(t, api, appID, "disable-route", disableChannelID, "info")

	resp, data = api.do(http.MethodPatch, "/api/v1/applications/"+appID, map[string]any{"name": "支付系统-新"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("rename application status = %d, body = %s", resp.StatusCode, data)
	}
	renamed := decode[struct {
		Name    string `json:"name"`
		Enabled bool   `json:"enabled"`
	}](t, data)
	if renamed.Name != "支付系统-新" || !renamed.Enabled {
		t.Fatalf("renamed application = %+v", renamed)
	}
	for _, body := range []map[string]any{
		{},
		{"name": "  "},
		{"enabled": "not-bool"},
	} {
		resp, data = api.do(http.MethodPatch, "/api/v1/applications/"+appID, body)
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("PATCH invalid body=%v status = %d, body = %s, want 400", body, resp.StatusCode, data)
		}
	}
	resp, data = api.do(http.MethodPatch, "/api/v1/applications/missing", map[string]any{"enabled": false})
	if resp.StatusCode != http.StatusNotFound || errorCode(t, data) != "application_not_found" {
		t.Fatalf("PATCH missing application = %d %s", resp.StatusCode, data)
	}
	secondApp := createTestApplication(t, api, "告警系统")
	if secondApp == "" {
		t.Fatal("second app id empty")
	}
	resp, data = api.do(http.MethodPatch, "/api/v1/applications/"+appID, map[string]any{"name": "告警系统"})
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("PATCH duplicate app name status = %d, body = %s", resp.StatusCode, data)
	}

	resp, data = api.do(http.MethodPost, "/api/v1/send-keys", map[string]any{
		"application_id": appID,
		"route_id":       disableRouteID,
		"name":           "primary",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create send key status = %d, body = %s", resp.StatusCode, data)
	}
	keyResp := decode[struct {
		ID          string     `json:"id"`
		APIKey      string     `json:"api_key"`
		Application string     `json:"application_id"`
		LastUsedAt  *time.Time `json:"last_used_at"`
		UseCount    int64      `json:"use_count"`
	}](t, data)
	if keyResp.ID == "" || keyResp.APIKey == "" || keyResp.Application != appID || keyResp.LastUsedAt != nil || keyResp.UseCount != 0 {
		t.Fatalf("created send key response = %+v", keyResp)
	}
	sendKeyID, sendKey := keyResp.ID, keyResp.APIKey

	resp, data = api.doWithKey(http.MethodGet, "/api/v1/send/context", nil, sendKey)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("send key channels status = %d, body = %s", resp.StatusCode, data)
	}
	resp, data = api.do(http.MethodGet, "/api/v1/send-keys", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list send keys status = %d, body = %s", resp.StatusCode, data)
	}
	listedKeys := decode[struct {
		Items []struct {
			ID              string     `json:"id"`
			ApplicationName string     `json:"application_name"`
			LastUsedAt      *time.Time `json:"last_used_at"`
			UseCount        int64      `json:"use_count"`
		} `json:"items"`
	}](t, data)
	foundUsed := false
	for _, item := range listedKeys.Items {
		if item.ID == sendKeyID {
			foundUsed = item.UseCount == 1 && item.LastUsedAt != nil && item.ApplicationName == "支付系统-新"
		}
	}
	if !foundUsed {
		t.Fatalf("send key after use = %+v, want use_count=1 and last_used_at", listedKeys.Items)
	}

	resp, data = api.doWithKey(http.MethodPost, "/api/v1/notifications", map[string]any{
		"title": "before disable", "content": "body", "severity": "info",
	}, sendKey)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("send before disable status = %d, body = %s", resp.StatusCode, data)
	}
	notificationID := decode[model.Notification](t, data).ID

	resp, data = api.do(http.MethodPatch, "/api/v1/applications/"+appID, map[string]any{"enabled": false})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("disable application status = %d, body = %s", resp.StatusCode, data)
	}
	disabled := decode[struct {
		Enabled bool `json:"enabled"`
	}](t, data)
	if disabled.Enabled {
		t.Fatal("application still enabled after disable")
	}
	resp, data = api.doWithKey(http.MethodGet, "/api/v1/send/context", nil, sendKey)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("disabled app send key channels status = %d, want 401, body = %s", resp.StatusCode, data)
	}
	resp, data = api.doWithKey(http.MethodPost, "/api/v1/notifications", map[string]any{
		"title": "blocked", "content": "body", "severity": "info",
	}, sendKey)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("disabled app send status = %d, want 401, body = %s", resp.StatusCode, data)
	}
	resp, data = api.do(http.MethodPost, "/api/v1/send-keys", map[string]any{
		"application_id": appID, "route_id": disableRouteID, "name": "blocked-new",
	})
	if resp.StatusCode != http.StatusBadRequest || errorCode(t, data) != "invalid_request" {
		t.Fatalf("create send key under disabled app = %d %s", resp.StatusCode, data)
	}
	resp, data = api.do(http.MethodGet, "/api/v1/notifications/"+notificationID, nil)
	if resp.StatusCode != http.StatusOK || decode[model.Notification](t, data).ApplicationID != appID {
		t.Fatalf("history after app disable = %d %s", resp.StatusCode, data)
	}
	resp, data = api.do(http.MethodGet, "/api/v1/applications/"+appID, nil)
	if resp.StatusCode != http.StatusOK || decode[struct {
		ID      string `json:"id"`
		Name    string `json:"name"`
		Enabled bool   `json:"enabled"`
	}](t, data).Enabled {
		t.Fatalf("get disabled app = %d %s", resp.StatusCode, data)
	}
	resp, data = api.do(http.MethodGet, "/api/v1/send-keys", nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(data), `"id":"`+sendKeyID+`"`) {
		t.Fatalf("disabled app keys vanished = %d %s", resp.StatusCode, data)
	}

	resp, data = api.do(http.MethodPatch, "/api/v1/applications/"+appID, map[string]any{
		"enabled": true, "name": "支付系统-最终",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("re-enable application status = %d, body = %s", resp.StatusCode, data)
	}
	resp, data = api.doWithKey(http.MethodGet, "/api/v1/send/context", nil, sendKey)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("re-enabled send key status = %d, body = %s", resp.StatusCode, data)
	}
	resp, data = api.do(http.MethodGet, "/api/v1/send-keys", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list send keys after re-enable = %d, body = %s", resp.StatusCode, data)
	}
	listedKeys = decode[struct {
		Items []struct {
			ID              string     `json:"id"`
			ApplicationName string     `json:"application_name"`
			LastUsedAt      *time.Time `json:"last_used_at"`
			UseCount        int64      `json:"use_count"`
		} `json:"items"`
	}](t, data)
	for _, item := range listedKeys.Items {
		if item.ID == sendKeyID {
			if item.ApplicationName != "支付系统-最终" || item.UseCount < 2 || item.LastUsedAt == nil {
				t.Fatalf("re-enabled key = %+v", item)
			}
		}
	}
}

func TestNotificationSearchExportAndDeleteAPI(t *testing.T) {
	api := newTestAPI(t)
	appA := createTestApplication(t, api, "A 应用")
	appB := createTestApplication(t, api, "B 应用")
	channelA := createTestChannelID(t, api, "channel-a", "log", map[string]any{"level": "info"})
	channelB := createTestChannelID(t, api, "channel-b", "log", map[string]any{"level": "info"})
	base := time.Date(2026, 12, 17, 8, 0, 0, 0, time.UTC)
	t1, t2, t3 := base.Add(-2*time.Hour), base.Add(-time.Hour), base.Add(-30*time.Minute)

	seed := func(id, appID, title, content string, createdAt time.Time, status model.NotificationStatus, dels []model.Delivery) {
		t.Helper()
		if err := api.st.CreateNotification(t.Context(), &model.Notification{
			ID: id, ApplicationID: appID, Title: title, Content: content,
			Severity: model.SeverityInfo, Metadata: json.RawMessage(`{}`),
			Status: status, CreatedAt: createdAt,
		}, dels); err != nil {
			t.Fatalf("seed notification %s: %v", id, err)
		}
	}
	del := func(id, ntfID, channelID, channelName string) model.Delivery {
		return model.Delivery{
			ID: id, NotificationID: ntfID, ChannelID: channelID, ChannelName: channelName,
			ChannelType: model.ChannelTypeLog, ChannelConfig: json.RawMessage(`{"level":"info"}`),
			Status: model.DeliveryStatusPending, CreatedAt: base,
		}
	}
	seed("ntf_ab", appA, "部署完成", "service deploy finished", t1, model.StatusPartial, []model.Delivery{
		del("d_a_ok", "ntf_ab", channelA, "channel-a"),
		del("d_b_fail", "ntf_ab", channelB, "channel-b"),
	})
	seed("ntf_a_fail", appB, "Alert", "High CPU usage", t2, model.StatusFailed, []model.Delivery{
		del("d_af", "ntf_a_fail", channelA, "channel-a"),
	})
	seed("ntf_a_ok", appA, "Quiet", "all good", t3, model.StatusSuccess, []model.Delivery{
		del("d_aok", "ntf_a_ok", channelA, "channel-a"),
	})
	for _, item := range []struct {
		id, errMessage string
		status         model.DeliveryStatus
	}{
		{"d_a_ok", "", model.DeliveryStatusSuccess},
		{"d_b_fail", "boom", model.DeliveryStatusFailed},
		{"d_af", "fail", model.DeliveryStatusFailed},
		{"d_aok", "", model.DeliveryStatusSuccess},
	} {
		if err := api.st.RecordDeliveryAttempt(t.Context(), item.id, item.status, item.errMessage, base, base.Add(time.Second)); err != nil {
			t.Fatalf("record attempt %s: %v", item.id, err)
		}
	}
	for id, status := range map[string]model.NotificationStatus{
		"ntf_ab": model.StatusPartial, "ntf_a_fail": model.StatusFailed, "ntf_a_ok": model.StatusSuccess,
	} {
		if err := api.st.UpdateNotificationResult(t.Context(), id, status, base.Add(time.Second)); err != nil {
			t.Fatalf("update notification result %s: %v", id, err)
		}
	}

	list := func(query string) (int, []model.Notification, int) {
		t.Helper()
		resp, data := api.do(http.MethodGet, "/api/v1/notifications?"+query, nil)
		if resp.StatusCode != http.StatusOK {
			return resp.StatusCode, nil, 0
		}
		body := decode[struct {
			Items []model.Notification `json:"items"`
			Total int                  `json:"total"`
		}](t, data)
		return resp.StatusCode, body.Items, body.Total
	}
	if status, items, total := list("from=" + url.QueryEscape(t1.Format(time.RFC3339)) + "&to=" + url.QueryEscape(t2.Format(time.RFC3339))); status != 200 || total != 2 || len(items) != 2 {
		t.Fatalf("from/to filter = %d total=%d items=%+v", status, total, items)
	}
	if status, items, total := list("q=" + url.QueryEscape("部署")); status != 200 || total != 1 || len(items) != 1 || items[0].ID != "ntf_ab" {
		t.Fatalf("q filter = %d total=%d items=%+v", status, total, items)
	}
	if status, items, total := list("q=cpu"); status != 200 || total != 1 || items[0].ID != "ntf_a_fail" {
		t.Fatalf("q case-insensitive filter = %d total=%d items=%+v", status, total, items)
	}
	if status, items, total := list("channel=" + url.QueryEscape(channelA) + "&delivery_status=failed"); status != 200 || total != 1 || items[0].ID != "ntf_a_fail" {
		t.Fatalf("same-delivery filter = %d total=%d items=%+v", status, total, items)
	}
	if status, items, total := list("channel=" + url.QueryEscape(channelB) + "&delivery_status=failed"); status != 200 || total != 1 || items[0].ID != "ntf_ab" {
		t.Fatalf("channel-b failed filter = %d total=%d items=%+v", status, total, items)
	}
	for _, query := range []string{
		"from=not-a-time",
		"from=" + url.QueryEscape(t2.Format(time.RFC3339)) + "&to=" + url.QueryEscape(t1.Format(time.RFC3339)),
		"delivery_status=unknown",
		"q=" + url.QueryEscape(strings.Repeat("a", 101)),
	} {
		resp, data := api.do(http.MethodGet, "/api/v1/notifications?"+query, nil)
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("invalid filter %q status = %d, body = %s, want 400", query, resp.StatusCode, data)
		}
	}

	// Export CSV/JSON and ensure channel_config is not exported.
	resp, data := api.do(http.MethodGet, "/api/v1/notifications/export?format=csv&channel="+url.QueryEscape(channelB)+"&delivery_status=failed", nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(resp.Header.Get("Content-Type"), "text/csv") ||
		!strings.Contains(resp.Header.Get("Content-Disposition"), "attachment; filename=\"notifications-") ||
		!strings.Contains(string(data), "id,application_id,application_name,route_id,route_name,title,content,severity,status,created_at,finished_at,delivery_count,success_count,failed_count,pending_count,skipped_count,channels") ||
		!strings.Contains(string(data), "ntf_ab") || !strings.Contains(string(data), "channel-b:failed") ||
		strings.Contains(string(data), "channel_config") || strings.Contains(string(data), "level") {
		t.Fatalf("export CSV status=%d headers=%v body=%s", resp.StatusCode, resp.Header, data)
	}
	resp, data = api.do(http.MethodGet, "/api/v1/notifications/export?format=json&application_id="+url.QueryEscape(appA), nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(resp.Header.Get("Content-Type"), "application/json") ||
		strings.Contains(string(data), "channel_config") {
		t.Fatalf("export JSON status=%d headers=%v body=%s", resp.StatusCode, resp.Header, data)
	}
	exported := decode[struct {
		Items []model.Notification `json:"items"`
	}](t, data)
	if len(exported.Items) != 2 {
		t.Fatalf("export JSON items len = %d, want 2", len(exported.Items))
	}
	foundAttempts := false
	for _, item := range exported.Items {
		for _, delivery := range item.Deliveries {
			if delivery.ChannelConfig != nil {
				t.Fatalf("export JSON leaked channel_config: %+v", delivery)
			}
			if len(delivery.Attempts) > 0 {
				foundAttempts = true
			}
		}
	}
	if !foundAttempts {
		t.Fatalf("export JSON missing attempts: %+v", exported.Items)
	}
	resp, data = api.do(http.MethodGet, "/api/v1/notifications/export", nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(resp.Header.Get("Content-Type"), "text/csv") {
		t.Fatalf("default export format status=%d headers=%v body=%s", resp.StatusCode, resp.Header, data)
	}
	resp, data = api.do(http.MethodGet, "/api/v1/notifications/export?format=xml", nil)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("invalid export format status = %d, body = %s, want 400", resp.StatusCode, data)
	}

	exportRouteID := createTestRouteForChannel(t, api, appA, "export-route", channelA, "info")
	_, sendKey := createTestSendKey(t, api, appA, exportRouteID, "export-delete-perm")
	for _, tc := range []struct {
		method, path string
		body         any
	}{
		{http.MethodGet, "/api/v1/notifications/export", nil},
		{http.MethodDelete, "/api/v1/notifications/ntf_ab", nil},
		{http.MethodPost, "/api/v1/notifications/ntf_ab/retry", nil},
	} {
		resp, data = api.doWithKey(tc.method, tc.path, tc.body, sendKey)
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("send key %s %s = %d, want 403, body = %s", tc.method, tc.path, resp.StatusCode, data)
		}
	}

	// Delete notification, then same app/key can send again with released idempotency key.
	sendWithKey := func(content string) (*http.Response, []byte) {
		return api.doWithHeaders(http.MethodPost, "/api/v1/notifications", map[string]any{
			"title": "idempotent", "content": content, "severity": "info",
		}, map[string]string{"X-API-Key": sendKey, "Idempotency-Key": "released-key"})
	}
	resp, data = sendWithKey("first payload")
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("send for delete status = %d, body = %s", resp.StatusCode, data)
	}
	createdNtf := decode[model.Notification](t, data).ID
	resp, data = api.do(http.MethodDelete, "/api/v1/notifications/"+createdNtf, nil)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("delete notification status = %d, body = %s", resp.StatusCode, data)
	}
	resp, data = api.do(http.MethodGet, "/api/v1/notifications/"+createdNtf, nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("get deleted notification status = %d, body = %s, want 404", resp.StatusCode, data)
	}
	resp, data = sendWithKey("second payload")
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("resend after delete status = %d, body = %s", resp.StatusCode, data)
	}
	if decode[model.Notification](t, data).ID == createdNtf {
		t.Fatal("resend after delete reused deleted notification id")
	}
	resp, data = api.do(http.MethodDelete, "/api/v1/notifications/missing", nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("delete missing notification status = %d, body = %s, want 404", resp.StatusCode, data)
	}
}

func TestNotificationExportCSVNeutralizesFormulaCells(t *testing.T) {
	api := newTestAPI(t)
	appID := createTestApplication(t, api, "+恶意应用")
	channelID := createTestChannelID(t, api, "=公式渠道", "log", map[string]any{"level": "info"})
	routeID := createTestRouteForChannel(t, api, appID, "formula-route", channelID, "info")
	_, sendKey := createTestSendKey(t, api, appID, routeID, "formula-sender")
	for _, body := range []map[string]any{
		{"title": "=1+1", "content": "  @SUM(A1:A2)", "severity": "info"},
		{"title": "-2+3", "content": "+cmd|' /C calc'!A0", "severity": "info"},
	} {
		resp, data := api.doWithKey(http.MethodPost, "/api/v1/notifications", body, sendKey)
		if resp.StatusCode != http.StatusCreated {
			t.Fatalf("send notification status = %d, body = %s", resp.StatusCode, data)
		}
	}

	resp, data := api.do(http.MethodGet, "/api/v1/notifications/export?format=csv", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("export CSV status = %d, body = %s", resp.StatusCode, data)
	}
	records, err := csv.NewReader(bytes.NewReader(data)).ReadAll()
	if err != nil {
		t.Fatalf("parse export CSV: %v\n%s", err, data)
	}
	if len(records) != 3 {
		t.Fatalf("export CSV rows = %d, want header + 2 notifications\n%s", len(records), data)
	}
	col := make(map[string]int)
	for i, name := range records[0] {
		col[name] = i
	}
	byTitle := make(map[string][]string)
	for _, row := range records[1:] {
		if len(row) != len(records[0]) {
			t.Fatalf("export CSV row has %d columns, want %d: %v", len(row), len(records[0]), row)
		}
		byTitle[row[col["title"]]] = row
	}
	first, ok := byTitle["'=1+1"]
	if !ok {
		t.Fatalf("formula title was not neutralized: %v", byTitle)
	}
	if got := first[col["application_name"]]; got != "'+恶意应用" {
		t.Fatalf("application_name = %q, want formula-neutralized value", got)
	}
	if got := first[col["content"]]; got != "'  @SUM(A1:A2)" {
		t.Fatalf("content = %q, want leading-whitespace formula-neutralized value", got)
	}
	if got := first[col["channels"]]; got != "'=公式渠道:success" {
		t.Fatalf("channels = %q, want formula-neutralized value", got)
	}
	second, ok := byTitle["'-2+3"]
	if !ok {
		t.Fatalf("minus-prefixed title was not neutralized: %v", byTitle)
	}
	if got := second[col["content"]]; got != "'+cmd|' /C calc'!A0" {
		t.Fatalf("plus-prefixed content = %q, want formula-neutralized value", got)
	}
}

func TestDeleteNotificationRejectsProcessingAndPending(t *testing.T) {
	api := newTestAPI(t)
	now := time.Now().UTC().Truncate(time.Microsecond)
	seed := func(id string, status model.NotificationStatus, deliveryStatus model.DeliveryStatus) {
		t.Helper()
		if err := api.st.CreateNotification(t.Context(), &model.Notification{
			ID: id, Title: id, Content: "body", Severity: model.SeverityInfo,
			Metadata: json.RawMessage(`{}`), Status: status, CreatedAt: now,
		}, []model.Delivery{{
			ID: id + "-d", NotificationID: id, ChannelID: "ch_1", ChannelName: "log",
			ChannelType: model.ChannelTypeLog, Status: deliveryStatus, CreatedAt: now,
		}}); err != nil {
			t.Fatalf("seed %s: %v", id, err)
		}
	}
	seed("ntf_delete_processing", model.StatusProcessing, model.DeliveryStatusPending)
	seed("ntf_delete_pending", model.StatusPartial, model.DeliveryStatusPending)
	for _, id := range []string{"ntf_delete_processing", "ntf_delete_pending"} {
		resp, data := api.do(http.MethodDelete, "/api/v1/notifications/"+id, nil)
		if resp.StatusCode != http.StatusConflict || errorCode(t, data) != "notification_processing" {
			t.Fatalf("delete %s = %d %s, want 409 notification_processing", id, resp.StatusCode, data)
		}
		resp, data = api.do(http.MethodGet, "/api/v1/notifications/"+id, nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("get %s after rejected delete = %d %s, want still present", id, resp.StatusCode, data)
		}
	}
}

func TestRetryNotificationAPI(t *testing.T) {
	api := newTestAPI(t)
	channelID := createTestChannelID(t, api, "retry-log", "log", map[string]any{"level": "debug"})
	channelName := "retry-log"

	resp, data := api.do(http.MethodPost, "/api/v1/notifications", map[string]any{
		"title": "retry api", "content": "first fails", "severity": "info", "channels": []string{channelName},
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("send failing notification status = %d, body = %s", resp.StatusCode, data)
	}
	failed := decode[model.Notification](t, data)
	if failed.Status != model.StatusFailed || len(failed.Deliveries) != 1 || len(failed.Deliveries[0].Attempts) != 1 {
		t.Fatalf("failed notification = %+v", failed)
	}

	resp, data = api.do(http.MethodPatch, "/api/v1/channels/"+channelID, map[string]any{
		"config": map[string]any{"level": "info"},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("fix channel config status = %d, body = %s", resp.StatusCode, data)
	}
	resp, data = api.do(http.MethodPost, "/api/v1/notifications/"+failed.ID+"/retry", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("retry notification status = %d, body = %s", resp.StatusCode, data)
	}
	retried := decode[model.Notification](t, data)
	if retried.Status != model.StatusSuccess || len(retried.Deliveries) != 1 || len(retried.Deliveries[0].Attempts) != 2 ||
		retried.Deliveries[0].Attempts[0].Status != model.DeliveryStatusFailed ||
		retried.Deliveries[0].Attempts[1].Status != model.DeliveryStatusSuccess {
		t.Fatalf("retried notification = %+v", retried)
	}
	resp, data = api.do(http.MethodPost, "/api/v1/notifications/"+failed.ID+"/retry", nil)
	if resp.StatusCode != http.StatusConflict || errorCode(t, data) != "no_failed_deliveries" {
		t.Fatalf("second retry = %d %s, want 409 no_failed_deliveries", resp.StatusCode, data)
	}
	resp, data = api.do(http.MethodPost, "/api/v1/notifications/missing/retry", nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("retry missing notification = %d %s, want 404", resp.StatusCode, data)
	}
	now := time.Now().UTC().Truncate(time.Microsecond)
	seed := func(id string, status model.NotificationStatus, ds model.DeliveryStatus) {
		t.Helper()
		if err := api.st.CreateNotification(t.Context(), &model.Notification{
			ID: id, Title: id, Content: "body", Severity: model.SeverityInfo,
			Metadata: json.RawMessage(`{}`), Status: status, CreatedAt: now,
		}, []model.Delivery{{
			ID: id + "-d", NotificationID: id, ChannelID: "ch_1", ChannelName: "log",
			ChannelType: model.ChannelTypeLog, Status: ds, CreatedAt: now,
		}}); err != nil {
			t.Fatalf("seed %s: %v", id, err)
		}
	}
	seed("ntf_processing_api", model.StatusProcessing, model.DeliveryStatusPending)
	seed("ntf_pending_api", model.StatusPartial, model.DeliveryStatusPending)
	for _, id := range []string{"ntf_processing_api", "ntf_pending_api"} {
		resp, data = api.do(http.MethodPost, "/api/v1/notifications/"+id+"/retry", nil)
		if resp.StatusCode != http.StatusConflict || errorCode(t, data) != "notification_processing" {
			t.Fatalf("retry %s = %d %s, want 409 notification_processing", id, resp.StatusCode, data)
		}
	}
}

func TestIdempotencyScopeHTTP(t *testing.T) {
	api := newTestAPI(t)
	channelID := createTestChannelID(t, api, "local-log", "log", map[string]any{"level": "info"})
	appA := createTestApplication(t, api, "A 应用")
	appB := createTestApplication(t, api, "B 应用")
	routeA := createTestRouteForChannel(t, api, appA, "route-a", channelID, "info")
	routeA2 := createTestRouteForChannel(t, api, appA, "route-a2", channelID, "warning")
	routeB := createTestRouteForChannel(t, api, appB, "route-b", channelID, "info")
	_, keyA := createTestSendKey(t, api, appA, routeA, "key-a")
	_, keyA2 := createTestSendKey(t, api, appA, routeA2, "key-a2")
	_, keyB := createTestSendKey(t, api, appB, routeB, "key-b")

	send := func(apiKey, content string) (*http.Response, []byte) {
		headers := map[string]string{"Idempotency-Key": "shared-http-key"}
		body := map[string]any{
			"title": "idempotent http", "content": content, "severity": "warning",
		}
		if apiKey == "" {
			apiKey = testAPIKey
			body["channels"] = []string{channelID}
		}
		headers["X-API-Key"] = apiKey
		return api.doWithHeaders(http.MethodPost, "/api/v1/notifications", body, headers)
	}
	resp, data := send(keyA, "payload A")
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("send A status = %d, body = %s", resp.StatusCode, data)
	}
	idA := decode[model.Notification](t, data).ID
	resp, data = send(keyA2, "payload A route 2")
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("send A route 2 same key status = %d, body = %s", resp.StatusCode, data)
	}
	idA2 := decode[model.Notification](t, data).ID
	if idA2 == idA {
		t.Fatal("different routes in same application shared idempotency key")
	}
	resp, data = send(keyB, "payload B")
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("send B same key status = %d, body = %s", resp.StatusCode, data)
	}
	idB := decode[model.Notification](t, data).ID
	if idA == idB || idA2 == idB {
		t.Fatal("different applications with same idempotency key got same notification")
	}
	resp, data = send(keyA, "payload A changed")
	if resp.StatusCode != http.StatusConflict || errorCode(t, data) != "idempotency_conflict" {
		t.Fatalf("same route conflict = %d %s", resp.StatusCode, data)
	}
	resp, data = send("", "payload admin")
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("admin scope same key status = %d, body = %s", resp.StatusCode, data)
	}
	idAdmin := decode[model.Notification](t, data).ID
	if idAdmin == idA || idAdmin == idA2 || idAdmin == idB {
		t.Fatal("admin scope reused route notification id")
	}
}
