package httpapi_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"strings"
	"testing"

	"notify-hub/internal/config"
)

type sessionPayload struct {
	Username           string `json:"username"`
	CSRFToken          string `json:"csrf_token"`
	ExpiresAt          string `json:"expires_at"`
	MustChangePassword bool   `json:"must_change_password"`
}

func newSessionTestClient(t *testing.T) *http.Client {
	t.Helper()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatalf("create cookie jar: %v", err)
	}
	return &http.Client{Jar: jar}
}

func sessionRequest(t *testing.T, client *http.Client, method, url string, body any, headers map[string]string) (*http.Response, []byte) {
	t.Helper()
	var reader io.Reader
	if body != nil {
		payload, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal request: %v", err)
		}
		reader = bytes.NewReader(payload)
	}
	req, err := http.NewRequest(method, url, reader)
	if err != nil {
		t.Fatalf("build request: %v", err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for name, value := range headers {
		req.Header.Set(name, value)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("request %s %s: %v", method, url, err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read response: %v", err)
	}
	return resp, data
}

func sessionRawRequest(t *testing.T, client *http.Client, method, url, contentType, body string) (*http.Response, []byte) {
	t.Helper()
	req, err := http.NewRequest(method, url, strings.NewReader(body))
	if err != nil {
		t.Fatalf("build request: %v", err)
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("request %s %s: %v", method, url, err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read response: %v", err)
	}
	return resp, data
}

func TestLoginRequiresJSONAndRejectsLooseBody(t *testing.T) {
	api := newTestAPI(t)
	client := newSessionTestClient(t)

	resp, data := sessionRawRequest(t, client, http.MethodPost, api.baseURL+"/api/v1/session",
		"text/plain", `{"username":"admin","password":"notify-hub"}`)
	if resp.StatusCode != http.StatusUnsupportedMediaType || errorCode(t, data) != "unsupported_media_type" {
		t.Fatalf("text/plain login = %d %s", resp.StatusCode, data)
	}

	resp, data = sessionRawRequest(t, client, http.MethodPost, api.baseURL+"/api/v1/session",
		"application/json", `{"username":"admin","password":"notify-hub"} {}`)
	if resp.StatusCode != http.StatusBadRequest || errorCode(t, data) != "invalid_request" {
		t.Fatalf("trailing JSON login = %d %s", resp.StatusCode, data)
	}

	resp, data = sessionRawRequest(t, client, http.MethodPost, api.baseURL+"/api/v1/session",
		"application/json", `{"username":"admin","password":"notify-hub","extra":true}`)
	if resp.StatusCode != http.StatusBadRequest || errorCode(t, data) != "invalid_request" {
		t.Fatalf("unknown field login = %d %s", resp.StatusCode, data)
	}
}

func errorCode(t *testing.T, data []byte) string {
	t.Helper()
	var body struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(data, &body); err != nil {
		t.Fatalf("decode error body: %v\n%s", err, data)
	}
	return body.Error.Code
}

func TestSessionLoginPasswordChangeAndCSRF(t *testing.T) {
	api := newTestAPI(t)
	client := newSessionTestClient(t)

	resp, _ := sessionRequest(t, client, http.MethodGet, api.baseURL+"/api/v1/session", nil, nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated session status = %d, want 401", resp.StatusCode)
	}

	resp, data := sessionRequest(t, client, http.MethodPost, api.baseURL+"/api/v1/session", map[string]string{
		"username": "admin",
		"password": "notify-hub",
	}, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("login status = %d, body = %s", resp.StatusCode, data)
	}
	login := decode[sessionPayload](t, data)
	if login.Username != "admin" || login.CSRFToken == "" || !login.MustChangePassword {
		t.Fatalf("login payload = %+v", login)
	}
	var sessionCookie *http.Cookie
	for _, cookie := range resp.Cookies() {
		if cookie.Name == "notify_hub_session" {
			sessionCookie = cookie
		}
	}
	if sessionCookie == nil || !sessionCookie.HttpOnly || sessionCookie.SameSite != http.SameSiteStrictMode {
		t.Fatalf("session cookie = %+v, want HttpOnly+SameSiteStrict", sessionCookie)
	}
	oldCookie := sessionCookie.Value

	resp, data = sessionRequest(t, client, http.MethodGet, api.baseURL+"/api/v1/channels", nil, nil)
	if resp.StatusCode != http.StatusForbidden || errorCode(t, data) != "password_change_required" {
		t.Fatalf("channels before password change = %d %s", resp.StatusCode, data)
	}

	resp, data = sessionRequest(t, client, http.MethodPost, api.baseURL+"/api/v1/session/password", map[string]string{
		"current_password": "notify-hub",
		"new_password":     "new-admin-password-123",
	}, nil)
	if resp.StatusCode != http.StatusForbidden || errorCode(t, data) != "csrf_invalid" {
		t.Fatalf("password change without CSRF = %d %s", resp.StatusCode, data)
	}
	csrf := map[string]string{"X-CSRF-Token": login.CSRFToken}
	resp, data = sessionRequest(t, client, http.MethodPost, api.baseURL+"/api/v1/session/password", map[string]string{
		"current_password": "wrong-password",
		"new_password":     "new-admin-password-123",
	}, csrf)
	if resp.StatusCode != http.StatusBadRequest || errorCode(t, data) != "invalid_password" {
		t.Fatalf("wrong current password = %d %s", resp.StatusCode, data)
	}
	resp, data = sessionRequest(t, client, http.MethodPost, api.baseURL+"/api/v1/session/password", map[string]string{
		"current_password": "notify-hub",
		"new_password":     "short",
	}, csrf)
	if resp.StatusCode != http.StatusBadRequest || errorCode(t, data) != "invalid_password" {
		t.Fatalf("short new password = %d %s", resp.StatusCode, data)
	}

	resp, data = sessionRequest(t, client, http.MethodPost, api.baseURL+"/api/v1/session/password", map[string]string{
		"current_password": "notify-hub",
		"new_password":     "new-admin-password-123",
	}, csrf)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("password change = %d, body = %s", resp.StatusCode, data)
	}
	changed := decode[sessionPayload](t, data)
	if changed.MustChangePassword || changed.CSRFToken == "" {
		t.Fatalf("changed session = %+v", changed)
	}

	resp, data = sessionRequest(t, client, http.MethodGet, api.baseURL+"/api/v1/channels", nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("channels after password change = %d %s", resp.StatusCode, data)
	}
	resp, data = sessionRequest(t, client, http.MethodPost, api.baseURL+"/api/v1/channels", map[string]any{
		"name":   "session-log",
		"type":   "log",
		"config": map[string]string{"level": "info"},
	}, nil)
	if resp.StatusCode != http.StatusForbidden || errorCode(t, data) != "csrf_invalid" {
		t.Fatalf("POST without CSRF = %d %s", resp.StatusCode, data)
	}
	resp, data = sessionRequest(t, client, http.MethodPost, api.baseURL+"/api/v1/channels", map[string]any{
		"name":   "session-log",
		"type":   "log",
		"config": map[string]string{"level": "info"},
	}, map[string]string{"X-CSRF-Token": changed.CSRFToken})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("POST with CSRF = %d %s", resp.StatusCode, data)
	}

	// The old session cookie must be invalidated by the password change.
	resp, data = sessionRequest(t, http.DefaultClient, http.MethodGet, api.baseURL+"/api/v1/channels", nil, map[string]string{
		"Cookie": "notify_hub_session=" + oldCookie,
	})
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("old session after password change = %d %s", resp.StatusCode, data)
	}

	// An explicitly provided invalid API key must not fall back to the session.
	resp, data = sessionRequest(t, client, http.MethodGet, api.baseURL+"/api/v1/channels", nil, map[string]string{
		"X-API-Key": "wrong-key",
	})
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("invalid API key with valid session = %d %s", resp.StatusCode, data)
	}

	// Login with the old password fails; login with the new password works.
	oldClient := newSessionTestClient(t)
	resp, _ = sessionRequest(t, oldClient, http.MethodPost, api.baseURL+"/api/v1/session", map[string]string{
		"username": "admin",
		"password": "notify-hub",
	}, nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("old password login = %d, want 401", resp.StatusCode)
	}
	newClient := newSessionTestClient(t)
	resp, data = sessionRequest(t, newClient, http.MethodPost, api.baseURL+"/api/v1/session", map[string]string{
		"username": "admin",
		"password": "new-admin-password-123",
	}, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("new password login = %d %s", resp.StatusCode, data)
	}
	reloaded := decode[sessionPayload](t, data)
	if reloaded.MustChangePassword {
		t.Fatalf("new password session still requires change: %+v", reloaded)
	}

	// Logout requires CSRF and clears the session.
	resp, data = sessionRequest(t, newClient, http.MethodDelete, api.baseURL+"/api/v1/session", nil, nil)
	if resp.StatusCode != http.StatusForbidden || errorCode(t, data) != "csrf_invalid" {
		t.Fatalf("logout without CSRF = %d %s", resp.StatusCode, data)
	}
	resp, _ = sessionRequest(t, newClient, http.MethodDelete, api.baseURL+"/api/v1/session", nil, map[string]string{
		"X-CSRF-Token": reloaded.CSRFToken,
	})
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("logout status = %d, want 204", resp.StatusCode)
	}
	resp, _ = sessionRequest(t, newClient, http.MethodGet, api.baseURL+"/api/v1/session", nil, nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("session after logout = %d, want 401", resp.StatusCode)
	}
}

func TestLoginFailureRateLimit(t *testing.T) {
	api := newTestAPIWithConfig(t, config.Config{
		AdminAPIKey:      testAPIKey,
		AuthFailureLimit: 2,
	})
	client := newSessionTestClient(t)

	for i := 0; i < 2; i++ {
		resp, _ := sessionRequest(t, client, http.MethodPost, api.baseURL+"/api/v1/session", map[string]string{
			"username": "admin",
			"password": "wrong-password",
		}, nil)
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("failure %d status = %d, want 401", i, resp.StatusCode)
		}
	}
	resp, data := sessionRequest(t, client, http.MethodPost, api.baseURL+"/api/v1/session", map[string]string{
		"username": "admin",
		"password": "wrong-password",
	}, nil)
	if resp.StatusCode != http.StatusTooManyRequests || !strings.Contains(errorCode(t, data), "too_many_auth_failures") {
		t.Fatalf("blocked login = %d %s", resp.StatusCode, data)
	}
}
