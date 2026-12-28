package httpapi_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"notify-hub/internal/model"
)

func TestBarkChannelAPIValidationRedactionAndPatchPreservation(t *testing.T) {
	api := newTestAPI(t)

	var created struct {
		ID     string          `json:"id"`
		Type   string          `json:"type"`
		Config json.RawMessage `json:"config"`
	}
	status, headers, data := createBarkChannel(t, api, "bark-alerts", map[string]any{
		"url":             "https://bark.example.com",
		"device_key":      "example-device-key",
		"timeout_seconds": 7,
	})
	if status != http.StatusCreated {
		t.Fatalf("create bark channel status = %d, body = %s", status, data)
	}
	if err := json.Unmarshal(data, &created); err != nil {
		t.Fatalf("decode created bark channel: %v", err)
	}
	if created.ID == "" || created.Type != "bark" || headers.Get("Location") != "/api/v1/channels/"+created.ID {
		t.Fatalf("created bark response = %+v headers=%v", created, headers)
	}
	var createdConfig map[string]any
	if err := json.Unmarshal(created.Config, &createdConfig); err != nil {
		t.Fatalf("decode created config: %v", err)
	}
	if createdConfig["url"] != "https://bark.example.com" || createdConfig["device_key"] != "***" || createdConfig["timeout_seconds"] != float64(7) {
		t.Fatalf("created redacted config = %v", createdConfig)
	}
	if strings.Contains(string(data), "example-device-key") {
		t.Fatalf("create response leaked device key: %s", data)
	}

	// The decrypted stored config keeps the real key; API responses never do.
	stored, err := api.st.GetChannel(t.Context(), created.ID)
	if err != nil {
		t.Fatalf("get stored channel: %v", err)
	}
	var storedConfig map[string]any
	if err := json.Unmarshal(stored.Config, &storedConfig); err != nil {
		t.Fatalf("decode stored config: %v", err)
	}
	if storedConfig["device_key"] != "example-device-key" {
		t.Fatalf("stored device_key = %v", storedConfig["device_key"])
	}

	for _, path := range []string{"/api/v1/channels/" + created.ID, "/api/v1/channels"} {
		resp, body := api.do(http.MethodGet, path, nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET %s status = %d, body = %s", path, resp.StatusCode, body)
		}
		if strings.Contains(string(body), "example-device-key") || !strings.Contains(string(body), `"device_key":"***"`) {
			t.Fatalf("GET %s did not redact device key: %s", path, body)
		}
	}

	// PATCH without device_key preserves the stored key.
	resp, data := api.do(http.MethodPatch, "/api/v1/channels/"+created.ID, map[string]any{
		"config": map[string]any{
			"url":             "https://bark.example.com",
			"timeout_seconds": 12,
		},
	})
	status = resp.StatusCode
	if status != http.StatusOK {
		t.Fatalf("PATCH preserve omitted key status = %d, body = %s", status, data)
	}
	assertBarkRedactedConfig(t, data, 12)
	stored, err = api.st.GetChannel(t.Context(), created.ID)
	if err != nil {
		t.Fatalf("get stored channel after omitted key patch: %v", err)
	}
	assertStoredBarkConfig(t, stored.Config, "example-device-key", 12)

	// PATCH with *** preserves the stored key too.
	resp, data = api.do(http.MethodPatch, "/api/v1/channels/"+created.ID, map[string]any{
		"config": map[string]any{
			"url":             "https://bark.example.com/push",
			"device_key":      "***",
			"timeout_seconds": 15,
		},
	})
	status = resp.StatusCode
	if status != http.StatusOK {
		t.Fatalf("PATCH marker key status = %d, body = %s", status, data)
	}
	assertBarkRedactedConfig(t, data, 15)
	stored, err = api.st.GetChannel(t.Context(), created.ID)
	if err != nil {
		t.Fatalf("get stored channel after marker key patch: %v", err)
	}
	assertStoredBarkConfig(t, stored.Config, "example-device-key", 15)

	// A new key replaces the stored key while remaining masked in responses.
	resp, data = api.do(http.MethodPatch, "/api/v1/channels/"+created.ID, map[string]any{
		"config": map[string]any{
			"url":             "https://bark.example.com",
			"device_key":      "new-example-key",
			"timeout_seconds": 10,
		},
	})
	status = resp.StatusCode
	if status != http.StatusOK {
		t.Fatalf("PATCH new key status = %d, body = %s", status, data)
	}
	assertBarkRedactedConfig(t, data, 10)
	if strings.Contains(string(data), "new-example-key") {
		t.Fatalf("PATCH response leaked new device key: %s", data)
	}
	stored, err = api.st.GetChannel(t.Context(), created.ID)
	if err != nil {
		t.Fatalf("get stored channel after new key patch: %v", err)
	}
	assertStoredBarkConfig(t, stored.Config, "new-example-key", 10)

	// Invalid create configs are rejected with the shared validation error.
	invalidConfigs := []struct {
		name   string
		config map[string]any
	}{
		{"missing device key", map[string]any{"url": "https://bark.example.com"}},
		{"blank device key", map[string]any{"url": "https://bark.example.com", "device_key": "  "}},
		{"bad scheme", map[string]any{"url": "ftp://bark.example.com", "device_key": "example-device-key"}},
		{"query in url", map[string]any{"url": "https://bark.example.com/?a=1", "device_key": "example-device-key"}},
		{"private target", map[string]any{"url": "http://127.0.0.1", "device_key": "example-device-key"}},
		{"unknown field", map[string]any{"url": "https://bark.example.com", "device_key": "example-device-key", "group": "test"}},
	}
	for _, tc := range invalidConfigs {
		resp, body := api.do(http.MethodPost, "/api/v1/channels", map[string]any{
			"name": "invalid-" + tc.name, "type": "bark", "config": tc.config,
		})
		if resp.StatusCode != http.StatusBadRequest || errorCode(t, body) != "invalid_request" {
			t.Fatalf("create invalid bark (%s) = %d %s, want 400 invalid_request", tc.name, resp.StatusCode, body)
		}
		if strings.Contains(string(body), "example-device-key") {
			t.Fatalf("invalid bark error leaked device key: %s", body)
		}
	}

	// A write-only marker without a stored value is rejected.
	noKeyChannel := &model.Channel{
		ID: "bark-no-key", Name: "bark-seeded", Type: model.ChannelTypeBark,
		Enabled: true, Config: json.RawMessage(`{"url":"https://bark.example.com"}`),
		CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC(),
	}
	if err := api.st.CreateChannel(t.Context(), noKeyChannel); err != nil {
		t.Fatalf("seed channel without device key: %v", err)
	}
	resp, data = api.do(http.MethodPatch, "/api/v1/channels/"+noKeyChannel.ID, map[string]any{
		"config": map[string]any{
			"url":        "https://bark.example.com",
			"device_key": "***",
		},
	})
	status = resp.StatusCode
	if status != http.StatusBadRequest || errorCode(t, data) != "invalid_request" {
		t.Fatalf("PATCH marker without existing key = %d %s, want 400 invalid_request", status, data)
	}
}

func createBarkChannel(t *testing.T, api *testAPI, name string, config map[string]any) (int, http.Header, []byte) {
	t.Helper()
	resp, data := api.do(http.MethodPost, "/api/v1/channels", map[string]any{
		"name": name, "type": "bark", "config": config,
	})
	return resp.StatusCode, resp.Header, data
}

func assertBarkRedactedConfig(t *testing.T, body []byte, timeout float64) {
	t.Helper()
	var response struct {
		Config map[string]any `json:"config"`
	}
	if err := json.Unmarshal(body, &response); err != nil {
		t.Fatalf("decode bark channel response: %v body=%s", err, body)
	}
	if response.Config["device_key"] != "***" || response.Config["timeout_seconds"] != timeout {
		t.Fatalf("bark channel config = %v, want redacted device_key and timeout %v", response.Config, timeout)
	}
	if strings.Contains(string(body), "example-device-key") || strings.Contains(string(body), "new-example-key") {
		t.Fatalf("bark channel response leaked device key: %s", body)
	}
}

func assertStoredBarkConfig(t *testing.T, raw json.RawMessage, wantKey string, wantTimeout float64) {
	t.Helper()
	var cfg map[string]any
	if err := json.Unmarshal(raw, &cfg); err != nil {
		t.Fatalf("decode stored bark config: %v", err)
	}
	if cfg["device_key"] != wantKey || cfg["timeout_seconds"] != wantTimeout {
		t.Fatalf("stored bark config = %v, want key %q timeout %v", cfg, wantKey, wantTimeout)
	}
}
