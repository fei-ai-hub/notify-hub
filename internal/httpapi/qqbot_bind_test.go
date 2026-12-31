package httpapi_test

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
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

const testAPIKey2 = "test-key-second-admin"

type httpBindBridge struct {
	mu         sync.Mutex
	nextID     int
	status     string
	qrURL      string
	appID      string
	secret     string
	gets       int
	deletes    []string
	failCreate bool
}

func (b *httpBindBridge) handler(w http.ResponseWriter, r *http.Request) {
	const prefix = "/internal/qqbot/bind-sessions"
	w.Header().Set("Content-Type", "application/json")
	switch {
	case r.Method == http.MethodPost && r.URL.Path == prefix:
		b.mu.Lock()
		if b.failCreate {
			b.mu.Unlock()
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"error":{"code":"bridge_busy","message":"too many bind sessions"}}`))
			return
		}
		b.nextID++
		id := fmt.Sprintf("http-sess-%d", b.nextID)
		qrURL := "https://q.qq.com/connect?task=" + id
		b.qrURL = qrURL
		expires := time.Now().UTC().Add(5 * time.Minute).Format(time.RFC3339Nano)
		b.mu.Unlock()
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": id, "qr_url": qrURL, "expires_at": expires,
		})
	case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, prefix+"/"):
		b.mu.Lock()
		b.gets++
		status, qrURL, appID, secret := b.status, b.qrURL, b.appID, b.secret
		b.mu.Unlock()
		if status == "expired" {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":{"code":"bind_session_expired","message":"expired"}}`))
			return
		}
		payload := map[string]any{"status": status}
		if status == "pending" {
			if qrURL == "" {
				qrURL = "https://q.qq.com/connect?task=pending"
			}
			payload["qr_url"] = qrURL
			payload["expires_at"] = time.Now().UTC().Add(5 * time.Minute).Format(time.RFC3339Nano)
		}
		if status == "succeeded" {
			payload["app_id"] = appID
			payload["client_secret"] = secret
		}
		if status == "failed" {
			payload["error"] = "qr failed token=leak-token"
		}
		_ = json.NewEncoder(w).Encode(payload)
	case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, prefix+"/"):
		b.mu.Lock()
		b.deletes = append(b.deletes, strings.TrimPrefix(r.URL.Path, prefix+"/"))
		b.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	default:
		http.NotFound(w, r)
	}
}

func newQQBotBindAPI(t *testing.T) (*testAPI, *httpBindBridge) {
	t.Helper()
	st, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "qqbot-bind-api.db"), testStoreKey)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	seedTestAdminKey(t, st, testAPIKey)
	sum := sha256.Sum256([]byte(testAPIKey2))
	if err := st.CreateAdminKey(t.Context(), &model.AdminKey{
		ID: "seeded-test-admin-key-2", Name: "seeded-admin-2",
		KeyHash: hex.EncodeToString(sum[:]), KeyHint: "nh_admin_…second",
		CreatedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatalf("seed second admin key: %v", err)
	}

	bridge := &httpBindBridge{status: "pending", appID: "1000000001", secret: "api-bind-secret"}
	bridgeServer := httptest.NewServer(http.HandlerFunc(bridge.handler))
	t.Cleanup(bridgeServer.Close)
	client, err := qqbot.NewClient(bridgeServer.URL)
	if err != nil {
		t.Fatalf("NewClient() error = %v", err)
	}
	manager := qqbot.NewBindSessionManager(client, 5*time.Minute)

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	svc := service.New(st, channel.NewRegistry(logger), logger, 5*time.Second, 0)
	svc.SetQQBotBindSessionManager(manager)
	creds := newTestCredentials(t, st, config.Config{})
	apiServer := httptest.NewServer(httpapi.NewRouter(config.Config{}, svc, creds, logger))
	t.Cleanup(apiServer.Close)
	return &testAPI{baseURL: apiServer.URL, st: st, t: t}, bridge
}

type bindSessionCreateView struct {
	ID        string    `json:"id"`
	QRSVGURL  string    `json:"qr_svg_url"`
	ExpiresAt time.Time `json:"expires_at"`
}

type bindSessionPollView struct {
	Status   string `json:"status"`
	AppID    string `json:"app_id"`
	Error    string `json:"error"`
	QRSVGURL string `json:"qr_svg_url"`
}

func TestQQBotBindSessionAdminAPIFlow(t *testing.T) {
	api, bridge := newQQBotBindAPI(t)

	// Unauthenticated access is rejected.
	resp, data := api.doWithKey(http.MethodPost, "/api/v1/qqbot/bind-sessions", nil, "")
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated create bind session = %d %s", resp.StatusCode, data)
	}

	resp, data = api.do(http.MethodPost, "/api/v1/qqbot/bind-sessions", nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create bind session = %d %s", resp.StatusCode, data)
	}
	if strings.Contains(string(data), "api-bind-secret") {
		t.Fatalf("create bind session response leaked secret: %s", data)
	}
	created := decode[bindSessionCreateView](t, data)
	if created.ID == "" || created.QRSVGURL != "/api/v1/qqbot/bind-sessions/"+created.ID+"/qr" {
		t.Fatalf("created bind session = %s", data)
	}

	resp, data = api.do(http.MethodGet, "/api/v1/qqbot/bind-sessions/"+created.ID, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("poll pending bind session = %d %s", resp.StatusCode, data)
	}
	pendingPoll := decode[bindSessionPollView](t, data)
	if pendingPoll.Status != "pending" || pendingPoll.AppID != "" ||
		pendingPoll.QRSVGURL != "/api/v1/qqbot/bind-sessions/"+created.ID+"/qr?v=1" {
		t.Fatalf("pending poll = %s", data)
	}
	bridge.mu.Lock()
	bridge.qrURL = "https://q.qq.com/connect?task=rotated"
	bridge.mu.Unlock()
	resp, data = api.do(http.MethodGet, "/api/v1/qqbot/bind-sessions/"+created.ID, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("poll rotated bind session = %d %s", resp.StatusCode, data)
	}
	rotatedPoll := decode[bindSessionPollView](t, data)
	if rotatedPoll.Status != "pending" ||
		rotatedPoll.QRSVGURL != "/api/v1/qqbot/bind-sessions/"+created.ID+"/qr?v=2" {
		t.Fatalf("rotated poll = %s", data)
	}

	resp, data = api.do(http.MethodGet, created.QRSVGURL, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("bind session QR = %d %s", resp.StatusCode, data)
	}
	if contentType := resp.Header.Get("Content-Type"); !strings.HasPrefix(contentType, "image/svg+xml") {
		t.Fatalf("QR content-type = %q", contentType)
	}
	if resp.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("QR Cache-Control = %q, want no-store", resp.Header.Get("Cache-Control"))
	}
	if !strings.Contains(string(data), "<svg") {
		t.Fatalf("QR response is not SVG: %s", data)
	}

	bridge.mu.Lock()
	bridge.status = "succeeded"
	bridge.mu.Unlock()
	resp, data = api.do(http.MethodGet, "/api/v1/qqbot/bind-sessions/"+created.ID, nil)
	if resp.StatusCode != http.StatusOK || strings.Contains(string(data), "api-bind-secret") {
		t.Fatalf("poll succeeded bind session = %d %s", resp.StatusCode, data)
	}
	if poll := decode[bindSessionPollView](t, data); poll.Status != "succeeded" || poll.AppID != "1000000001" {
		t.Fatalf("succeeded poll = %s", data)
	}

	// Create an account using the consumed bind session; the response stays redacted.
	resp, data = api.do(http.MethodPost, "/api/v1/qqbot-accounts", map[string]any{
		"name": "api-scanned-bot", "bind_session_id": created.ID,
	})
	if resp.StatusCode != http.StatusCreated || strings.Contains(string(data), "api-bind-secret") {
		t.Fatalf("create account from bind session = %d %s", resp.StatusCode, data)
	}
	account := decode[qqBotAccountView](t, data)
	if account.AppID != "1000000001" || account.ClientSecret != channel.RedactedValue {
		t.Fatalf("created account = %+v", account)
	}
	stored, err := api.st.GetQQBotAccount(t.Context(), account.ID)
	if err != nil || stored.ClientSecret != "api-bind-secret" {
		t.Fatalf("stored scanned account = %+v, %v", stored, err)
	}
	resp, data = api.do(http.MethodPost, "/api/v1/qqbot-accounts", map[string]any{
		"name": "api-scanned-reuse", "bind_session_id": created.ID,
	})
	if resp.StatusCode != http.StatusBadRequest || errorCode(t, data) != "bind_session_expired" {
		t.Fatalf("reuse consumed bind session = %d %s", resp.StatusCode, data)
	}

	// PATCH with a fresh scan rotates the secret and allows a name update.
	bridge.mu.Lock()
	bridge.status = "succeeded"
	bridge.appID = "1000000001"
	bridge.secret = "api-rotated-secret"
	bridge.mu.Unlock()
	resp, data = api.do(http.MethodPost, "/api/v1/qqbot/bind-sessions", nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create update bind session = %d %s", resp.StatusCode, data)
	}
	updateSession := decode[bindSessionCreateView](t, data)
	resp, data = api.do(http.MethodGet, "/api/v1/qqbot/bind-sessions/"+updateSession.ID, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("poll update bind session = %d %s", resp.StatusCode, data)
	}
	resp, data = api.do(http.MethodPatch, "/api/v1/qqbot-accounts/"+account.ID, map[string]any{
		"name": "api-scanned-renamed", "bind_session_id": updateSession.ID,
	})
	if resp.StatusCode != http.StatusOK || strings.Contains(string(data), "api-rotated-secret") {
		t.Fatalf("patch account from bind session = %d %s", resp.StatusCode, data)
	}
	stored, _ = api.st.GetQQBotAccount(t.Context(), account.ID)
	if stored.ClientSecret != "api-rotated-secret" || stored.Name != "api-scanned-renamed" {
		t.Fatalf("stored updated account = %+v", stored)
	}

	// A scan for a different AppID on PATCH returns 409 and consumes the session.
	bridge.mu.Lock()
	bridge.appID = "1000000002"
	bridge.secret = "api-other-secret"
	bridge.mu.Unlock()
	resp, data = api.do(http.MethodPost, "/api/v1/qqbot/bind-sessions", nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create mismatch bind session = %d %s", resp.StatusCode, data)
	}
	mismatchSession := decode[bindSessionCreateView](t, data)
	api.do(http.MethodGet, "/api/v1/qqbot/bind-sessions/"+mismatchSession.ID, nil)
	resp, data = api.do(http.MethodPatch, "/api/v1/qqbot-accounts/"+account.ID, map[string]any{
		"bind_session_id": mismatchSession.ID,
	})
	if resp.StatusCode != http.StatusConflict || errorCode(t, data) != "qq_bot_account_app_id_mismatch" {
		t.Fatalf("patch mismatch bind session = %d %s", resp.StatusCode, data)
	}
	resp, data = api.do(http.MethodPatch, "/api/v1/qqbot-accounts/"+account.ID, map[string]any{
		"bind_session_id": mismatchSession.ID,
	})
	if resp.StatusCode != http.StatusBadRequest || errorCode(t, data) != "bind_session_expired" {
		t.Fatalf("reuse mismatch bind session = %d %s", resp.StatusCode, data)
	}

	// Another administrator credential cannot poll, read the QR, or cancel.
	resp, data = api.do(http.MethodPost, "/api/v1/qqbot/bind-sessions", nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create principal bind session = %d %s", resp.StatusCode, data)
	}
	principalSession := decode[bindSessionCreateView](t, data)
	resp, data = api.doWithKey(http.MethodGet, "/api/v1/qqbot/bind-sessions/"+principalSession.ID, nil, testAPIKey2)
	if resp.StatusCode != http.StatusNotFound || errorCode(t, data) != "bind_session_expired" {
		t.Fatalf("other principal GET = %d %s", resp.StatusCode, data)
	}
	resp, data = api.doWithKey(http.MethodGet, principalSession.QRSVGURL, nil, testAPIKey2)
	if resp.StatusCode != http.StatusNotFound || errorCode(t, data) != "bind_session_expired" {
		t.Fatalf("other principal QR = %d %s", resp.StatusCode, data)
	}
	resp, data = api.doWithKey(http.MethodDelete, "/api/v1/qqbot/bind-sessions/"+principalSession.ID, nil, testAPIKey2)
	if resp.StatusCode != http.StatusNotFound || errorCode(t, data) != "bind_session_expired" {
		t.Fatalf("other principal DELETE = %d %s", resp.StatusCode, data)
	}

	// Canceling a pending session works and removes it.
	resp, _ = api.do(http.MethodDelete, "/api/v1/qqbot/bind-sessions/"+principalSession.ID, nil)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("cancel bind session status = %d", resp.StatusCode)
	}
	resp, data = api.do(http.MethodGet, "/api/v1/qqbot/bind-sessions/"+principalSession.ID, nil)
	if resp.StatusCode != http.StatusNotFound || errorCode(t, data) != "bind_session_expired" {
		t.Fatalf("poll canceled bind session = %d %s", resp.StatusCode, data)
	}
}

func TestQQBotBindSessionEndpointsRequireAdminCSRFAndBridgeAvailability(t *testing.T) {
	api, bridge := newQQBotBindAPI(t)

	// Send-only keys are forbidden.
	appID := createTestApplication(t, api, "bind-send-key-app")
	channelID := createTestChannelID(t, api, "bind-log", "log", map[string]any{"level": "info"})
	routeID := createTestRouteForChannel(t, api, appID, "bind-route", channelID, "info")
	_, sendKey := createTestSendKey(t, api, appID, routeID, "bind-send-key")
	resp, _ := api.doWithKey(http.MethodPost, "/api/v1/qqbot/bind-sessions", nil, sendKey)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("send key create bind session status = %d, want 403", resp.StatusCode)
	}

	// Session cookie flow requires CSRF for mutating bind requests.
	client := newSessionTestClient(t)
	resp, data := sessionRequest(t, client, http.MethodPost, api.baseURL+"/api/v1/session", map[string]string{
		"username": "admin", "password": "notify-hub",
	}, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("login status = %d, body = %s", resp.StatusCode, data)
	}
	login := decode[sessionPayload](t, data)
	resp, data = sessionRequest(t, client, http.MethodPost, api.baseURL+"/api/v1/session/password", map[string]string{
		"current_password": "notify-hub", "new_password": "bind-admin-password-123",
	}, map[string]string{"X-CSRF-Token": login.CSRFToken})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("change password status = %d, body = %s", resp.StatusCode, data)
	}
	login = decode[sessionPayload](t, data)
	resp, data = sessionRequest(t, client, http.MethodPost, api.baseURL+"/api/v1/qqbot/bind-sessions", nil, nil)
	if resp.StatusCode != http.StatusForbidden || errorCode(t, data) != "csrf_invalid" {
		t.Fatalf("create bind session without CSRF = %d %s", resp.StatusCode, data)
	}
	resp, data = sessionRequest(t, client, http.MethodPost, api.baseURL+"/api/v1/qqbot/bind-sessions", nil, map[string]string{
		"X-CSRF-Token": login.CSRFToken,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create bind session with session CSRF = %d %s", resp.StatusCode, data)
	}

	// Bridge failure maps to 503 qq_bot_bridge_unavailable, not a secret.
	bridge.mu.Lock()
	bridge.failCreate = true
	bridge.mu.Unlock()
	resp, data = api.do(http.MethodPost, "/api/v1/qqbot/bind-sessions", nil)
	if resp.StatusCode != http.StatusServiceUnavailable || errorCode(t, data) != "qq_bot_bridge_unavailable" {
		t.Fatalf("create bind session with bridge down = %d %s", resp.StatusCode, data)
	}

	// A pending session cannot be used to create an account yet.
	bridge.mu.Lock()
	bridge.failCreate = false
	bridge.status = "pending"
	bridge.mu.Unlock()
	resp, data = api.do(http.MethodPost, "/api/v1/qqbot/bind-sessions", nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create pending bind session = %d %s", resp.StatusCode, data)
	}
	pending := decode[bindSessionCreateView](t, data)
	resp, data = api.do(http.MethodPost, "/api/v1/qqbot-accounts", map[string]any{
		"name": "pending-bot", "bind_session_id": pending.ID,
	})
	if resp.StatusCode != http.StatusBadRequest || errorCode(t, data) != "invalid_request" {
		t.Fatalf("account create with pending bind session = %d %s", resp.StatusCode, data)
	}
	resp, data = api.do(http.MethodPost, "/api/v1/qqbot-accounts", map[string]any{
		"name": "unknown-bot", "bind_session_id": "missing-session",
	})
	if resp.StatusCode != http.StatusBadRequest || errorCode(t, data) != "bind_session_expired" {
		t.Fatalf("account create with expired bind session = %d %s", resp.StatusCode, data)
	}
}

func TestQQBotBindSessionAPIUsesServiceBridgeErrorMapping(t *testing.T) {
	api, bridge := newQQBotBindAPI(t)
	resp, data := api.do(http.MethodPost, "/api/v1/qqbot/bind-sessions", nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create = %d %s", resp.StatusCode, data)
	}
	created := decode[bindSessionCreateView](t, data)
	bridge.mu.Lock()
	bridge.status = "expired"
	bridge.mu.Unlock()
	resp, data = api.do(http.MethodGet, "/api/v1/qqbot/bind-sessions/"+created.ID, nil)
	if resp.StatusCode != http.StatusNotFound || errorCode(t, data) != "bind_session_expired" {
		t.Fatalf("poll bridge-expired bind session = %d %s", resp.StatusCode, data)
	}
	resp, data = api.do(http.MethodGet, "/api/v1/qqbot/bind-sessions/missing", nil)
	if resp.StatusCode != http.StatusNotFound || errorCode(t, data) != "bind_session_expired" {
		t.Fatalf("poll unknown bind session = %d %s", resp.StatusCode, data)
	}
}
