package httpapi_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"notify-hub/internal/model"
)

func TestRouteAPIValidationAndCRUD(t *testing.T) {
	api := newTestAPI(t)
	appA := createTestApplication(t, api, "A 应用")
	appB := createTestApplication(t, api, "B 应用")
	channelA := createTestChannelID(t, api, "route-channel-a", "log", map[string]any{"level": "info"})
	channelB := createTestChannelID(t, api, "route-channel-b", "log", map[string]any{"level": "debug"})
	disabledChannel := createTestChannelID(t, api, "route-channel-disabled", "log", map[string]any{"level": "info"})
	resp, data := api.do(http.MethodPatch, "/api/v1/channels/"+disabledChannel, map[string]any{"enabled": false})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("disable channel status = %d, body = %s", resp.StatusCode, data)
	}

	// Invalid create payloads.
	for _, tc := range []struct {
		name string
		body map[string]any
		code string
	}{
		{"missing application", map[string]any{"name": "r", "channels": []map[string]any{{"channel_id": channelA}}}, "invalid_request"},
		{"unknown application", map[string]any{"application_id": "missing", "name": "r", "channels": []map[string]any{{"channel_id": channelA}}}, "invalid_request"},
		{"blank name", map[string]any{"application_id": appA, "name": "   ", "channels": []map[string]any{{"channel_id": channelA}}}, "invalid_request"},
		{"long name", map[string]any{"application_id": appA, "name": strings.Repeat("路", 101), "channels": []map[string]any{{"channel_id": channelA}}}, "invalid_request"},
		{"missing channels", map[string]any{"application_id": appA, "name": "r"}, "invalid_request"},
		{"empty channels", map[string]any{"application_id": appA, "name": "r", "channels": []map[string]any{}}, "invalid_request"},
		{"blank channel id", map[string]any{"application_id": appA, "name": "r", "channels": []map[string]any{{"channel_id": " "}}}, "invalid_request"},
		{"unknown channel", map[string]any{"application_id": appA, "name": "r", "channels": []map[string]any{{"channel_id": "missing"}}}, "invalid_request"},
		{"duplicate channel", map[string]any{"application_id": appA, "name": "r", "channels": []map[string]any{{"channel_id": channelA}, {"channel_id": channelA}}}, "invalid_request"},
		{"invalid min severity", map[string]any{"application_id": appA, "name": "r", "channels": []map[string]any{{"channel_id": channelA, "min_severity": "loud"}}}, "invalid_request"},
		{"unknown create field", map[string]any{"application_id": appA, "name": "r", "channels": []map[string]any{{"channel_id": channelA}}, "extra": true}, "invalid_request"},
		{"unknown channel field", map[string]any{"application_id": appA, "name": "r", "channels": []map[string]any{{"channel_id": channelA, "extra": true}}}, "invalid_request"},
		{"channels null", map[string]any{"application_id": appA, "name": "r", "channels": nil}, "invalid_request"},
	} {
		resp, data = api.do(http.MethodPost, "/api/v1/routes", tc.body)
		if resp.StatusCode != http.StatusBadRequest || errorCode(t, data) != tc.code {
			t.Fatalf("create route %s status = %d, body = %s, want 400 %s", tc.name, resp.StatusCode, data, tc.code)
		}
	}
	tooMany := make([]map[string]any, 101)
	for i := range tooMany {
		tooMany[i] = map[string]any{"channel_id": channelA}
	}
	resp, data = api.do(http.MethodPost, "/api/v1/routes", map[string]any{
		"application_id": appA, "name": "too-many", "channels": tooMany,
	})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("create route too many channels status = %d, body = %s, want 400", resp.StatusCode, data)
	}

	// Create route with defaults, disabled channel binding, and explicit values.
	resp, data = api.do(http.MethodPost, "/api/v1/routes", map[string]any{
		"application_id": appA,
		"name":           "  payment-alerts  ",
		"channels": []map[string]any{
			{"channel_id": channelA},
			{"channel_id": disabledChannel, "min_severity": "warning"},
		},
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create route status = %d, body = %s", resp.StatusCode, data)
	}
	created := decode[model.SendRoute](t, data)
	if created.ID == "" || created.ApplicationID != appA || created.ApplicationName != "A 应用" ||
		created.Name != "payment-alerts" || !created.Enabled || len(created.Channels) != 2 ||
		created.CreatedAt.IsZero() || created.UpdatedAt.IsZero() {
		t.Fatalf("created route = %+v", created)
	}
	byChannel := make(map[string]model.RouteChannel)
	for _, binding := range created.Channels {
		byChannel[binding.ChannelID] = binding
	}
	if got := byChannel[channelA]; got.ChannelName != "route-channel-a" || got.ChannelType != model.ChannelTypeLog ||
		!got.ChannelEnabled || got.MinSeverity != model.SeverityInfo {
		t.Fatalf("default binding = %+v", got)
	}
	if got := byChannel[disabledChannel]; got.ChannelEnabled || got.MinSeverity != model.SeverityWarning {
		t.Fatalf("disabled binding = %+v", got)
	}
	if strings.Contains(string(data), `"config"`) || strings.Contains(string(data), `"channel_config"`) {
		t.Fatalf("route response leaked channel config: %s", data)
	}

	// Duplicate names conflict within an application but not across applications.
	resp, data = api.do(http.MethodPost, "/api/v1/routes", map[string]any{
		"application_id": appA, "name": "payment-alerts",
		"channels": []map[string]any{{"channel_id": channelA}},
	})
	if resp.StatusCode != http.StatusConflict || errorCode(t, data) != "conflict" {
		t.Fatalf("duplicate route status = %d, body = %s, want 409 conflict", resp.StatusCode, data)
	}
	resp, data = api.do(http.MethodPost, "/api/v1/routes", map[string]any{
		"application_id": appB, "name": "payment-alerts", "enabled": false,
		"channels": []map[string]any{{"channel_id": channelB, "min_severity": "critical"}},
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("same name other app status = %d, body = %s", resp.StatusCode, data)
	}
	other := decode[model.SendRoute](t, data)
	if other.Enabled || other.ApplicationID != appB || other.ApplicationName != "B 应用" ||
		len(other.Channels) != 1 || other.Channels[0].MinSeverity != model.SeverityCritical {
		t.Fatalf("other application route = %+v", other)
	}

	// Get and list routes, including application filter and missing route.
	resp, data = api.do(http.MethodGet, "/api/v1/routes/"+created.ID, nil)
	if resp.StatusCode != http.StatusOK || decode[model.SendRoute](t, data).ID != created.ID {
		t.Fatalf("get route status = %d, body = %s", resp.StatusCode, data)
	}
	resp, data = api.do(http.MethodGet, "/api/v1/routes/missing", nil)
	if resp.StatusCode != http.StatusNotFound || errorCode(t, data) != "route_not_found" {
		t.Fatalf("get missing route = %d %s, want 404 route_not_found", resp.StatusCode, data)
	}
	resp, data = api.do(http.MethodGet, "/api/v1/routes", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list routes status = %d, body = %s", resp.StatusCode, data)
	}
	allRoutes := decode[struct {
		Items []model.SendRoute `json:"items"`
	}](t, data)
	if len(allRoutes.Items) != 2 {
		t.Fatalf("listed routes = %+v", allRoutes.Items)
	}
	resp, data = api.do(http.MethodGet, "/api/v1/routes?application_id="+appB, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("filter routes status = %d, body = %s", resp.StatusCode, data)
	}
	filtered := decode[struct {
		Items []model.SendRoute `json:"items"`
	}](t, data)
	if len(filtered.Items) != 1 || filtered.Items[0].ID != other.ID {
		t.Fatalf("filtered routes = %+v", filtered.Items)
	}

	// Invalid patch payloads.
	for _, tc := range []struct {
		name string
		path string
		body map[string]any
		code string
	}{
		{"missing route", "/api/v1/routes/missing", map[string]any{"enabled": true}, "route_not_found"},
		{"empty patch", "/api/v1/routes/" + created.ID, map[string]any{}, "invalid_request"},
		{"channels null", "/api/v1/routes/" + created.ID, map[string]any{"channels": nil}, "invalid_request"},
		{"channels empty", "/api/v1/routes/" + created.ID, map[string]any{"channels": []map[string]any{}}, "invalid_request"},
		{"channels object", "/api/v1/routes/" + created.ID, map[string]any{"channels": map[string]any{"channel_id": channelA}}, "invalid_request"},
		{"channels string", "/api/v1/routes/" + created.ID, map[string]any{"channels": "bad"}, "invalid_request"},
		{"missing min severity in replacement", "/api/v1/routes/" + created.ID, map[string]any{"channels": []map[string]any{{"channel_id": channelA}}}, "invalid_request"},
		{"null min severity in replacement", "/api/v1/routes/" + created.ID, map[string]any{"channels": []map[string]any{{"channel_id": channelA, "min_severity": nil}}}, "invalid_request"},
		{"unknown patch field", "/api/v1/routes/" + created.ID, map[string]any{"enabled": true, "extra": 1}, "invalid_request"},
		{"unknown nested field", "/api/v1/routes/" + created.ID, map[string]any{"channels": []map[string]any{{"channel_id": channelA, "min_severity": "info", "extra": 1}}}, "invalid_request"},
		{"unknown channel", "/api/v1/routes/" + created.ID, map[string]any{"channels": []map[string]any{{"channel_id": "missing", "min_severity": "info"}}}, "invalid_request"},
		{"duplicate channel", "/api/v1/routes/" + created.ID, map[string]any{"channels": []map[string]any{{"channel_id": channelA, "min_severity": "info"}, {"channel_id": channelA, "min_severity": "warning"}}}, "invalid_request"},
		{"invalid min severity", "/api/v1/routes/" + created.ID, map[string]any{"channels": []map[string]any{{"channel_id": channelA, "min_severity": "loud"}}}, "invalid_request"},
	} {
		resp, data = api.do(http.MethodPatch, tc.path, tc.body)
		if resp.StatusCode != http.StatusBadRequest && tc.code == "invalid_request" {
			t.Fatalf("patch route %s status = %d, body = %s, want 400", tc.name, resp.StatusCode, data)
		}
		if resp.StatusCode != http.StatusNotFound && tc.code == "route_not_found" {
			t.Fatalf("patch route %s status = %d, body = %s, want 404", tc.name, resp.StatusCode, data)
		}
		if errorCode(t, data) != tc.code {
			t.Fatalf("patch route %s error code = %s, body = %s, want %s", tc.name, errorCode(t, data), data, tc.code)
		}
	}

	// Partial updates and channel replacement.
	resp, data = api.do(http.MethodPatch, "/api/v1/routes/"+created.ID, map[string]any{
		"name": "  renamed-route ", "enabled": false,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("rename route status = %d, body = %s", resp.StatusCode, data)
	}
	updated := decode[model.SendRoute](t, data)
	if updated.Name != "renamed-route" || updated.Enabled || len(updated.Channels) != 2 {
		t.Fatalf("partially updated route = %+v", updated)
	}
	if updated.UpdatedAt.Before(created.UpdatedAt) {
		t.Fatalf("updated_at = %v before created updated_at %v", updated.UpdatedAt, created.UpdatedAt)
	}
	resp, data = api.do(http.MethodPatch, "/api/v1/routes/"+created.ID, map[string]any{
		"enabled": true,
		"channels": []map[string]any{
			{"channel_id": channelB, "min_severity": "warning"},
		},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("replace route channels status = %d, body = %s", resp.StatusCode, data)
	}
	replaced := decode[model.SendRoute](t, data)
	if !replaced.Enabled || len(replaced.Channels) != 1 || replaced.Channels[0].ChannelID != channelB ||
		replaced.Channels[0].MinSeverity != model.SeverityWarning {
		t.Fatalf("replaced route = %+v", replaced)
	}
	// Rename conflict within application.
	resp, data = api.do(http.MethodPost, "/api/v1/routes", map[string]any{
		"application_id": appA, "name": "second-route",
		"channels": []map[string]any{{"channel_id": channelA}},
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create second route status = %d, body = %s", resp.StatusCode, data)
	}
	resp, data = api.do(http.MethodPatch, "/api/v1/routes/"+created.ID, map[string]any{"name": "second-route"})
	if resp.StatusCode != http.StatusConflict || errorCode(t, data) != "conflict" {
		t.Fatalf("rename route conflict = %d %s, want 409 conflict", resp.StatusCode, data)
	}
	// No delete endpoint.
	resp, data = api.do(http.MethodDelete, "/api/v1/routes/"+created.ID, nil)
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("delete route status = %d, body = %s, want 405", resp.StatusCode, data)
	}
}

func TestRouteSendHTTPAllSkippedDisabledReplayAndErrors(t *testing.T) {
	api := newTestAPI(t)
	appID := createTestApplication(t, api, "路由发送应用")
	logChannel := createTestChannelID(t, api, "normal-log", "log", map[string]any{"level": "info"})
	highChannel := createTestChannelID(t, api, "high-log", "log", map[string]any{"level": "debug"})
	disabledChannel := createTestChannelID(t, api, "disabled-log", "log", map[string]any{"level": "info"})
	resp, data := api.do(http.MethodPatch, "/api/v1/channels/"+disabledChannel, map[string]any{"enabled": false})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("disable channel status = %d, body = %s", resp.StatusCode, data)
	}

	mixedRouteID := createTestRoute(t, api, appID, "mixed-route",
		map[string]any{"channel_id": logChannel, "min_severity": "info"},
		map[string]any{"channel_id": highChannel, "min_severity": "warning"},
		map[string]any{"channel_id": disabledChannel, "min_severity": "info"},
	)
	_, mixedKey := createTestSendKey(t, api, appID, mixedRouteID, "mixed-key")
	resp, data = api.doWithKey(http.MethodPost, "/api/v1/notifications", map[string]any{
		"title": "mixed", "content": "one success with skips", "severity": "info",
	}, mixedKey)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("mixed route send status = %d, body = %s", resp.StatusCode, data)
	}
	mixed := decode[model.Notification](t, data)
	if mixed.Status != model.StatusSuccess || mixed.RouteID != mixedRouteID || mixed.ApplicationID != appID ||
		len(mixed.Deliveries) != 3 {
		t.Fatalf("mixed route send = %+v", mixed)
	}
	deliveries := make(map[string]model.Delivery, len(mixed.Deliveries))
	for _, delivery := range mixed.Deliveries {
		deliveries[delivery.ChannelID] = delivery
		if delivery.ChannelName == "" || delivery.Error != "" || delivery.CreatedAt.IsZero() {
			t.Fatalf("unexpected route delivery = %+v", delivery)
		}
	}
	if got := deliveries[logChannel]; got.Status != model.DeliveryStatusSuccess || len(got.Attempts) != 1 {
		t.Fatalf("log delivery = %+v", got)
	}
	if got := deliveries[highChannel]; got.Status != model.DeliveryStatusSkipped ||
		got.SkipReason != model.SkipReasonSeverityBelowMinimum || len(got.Attempts) != 0 ||
		got.FinishedAt == nil || !got.FinishedAt.Equal(got.CreatedAt) {
		t.Fatalf("severity-skipped delivery = %+v", got)
	}
	if got := deliveries[disabledChannel]; got.Status != model.DeliveryStatusSkipped ||
		got.SkipReason != model.SkipReasonChannelDisabled || len(got.Attempts) != 0 ||
		got.FinishedAt == nil || !got.FinishedAt.Equal(got.CreatedAt) {
		t.Fatalf("disabled-skipped delivery = %+v", got)
	}
	var rawMixed struct {
		Deliveries []map[string]json.RawMessage `json:"deliveries"`
	}
	if err := json.Unmarshal(data, &rawMixed); err != nil {
		t.Fatalf("decode mixed send: %v", err)
	}
	for _, raw := range rawMixed.Deliveries {
		if _, ok := raw["channel_config"]; ok {
			t.Fatalf("send key response leaked channel_config: %s", data)
		}
	}

	// All skipped returns 201 skipped with no attempts and no external calls.
	allSkippedRouteID := createTestTemplateRoute(t, api, appID, "all-skipped-route",
		map[string]any{"channel_id": highChannel, "min_severity": "critical"},
		map[string]any{"channel_id": disabledChannel, "min_severity": "info"},
	)
	_, allSkippedKey := createTestSendKey(t, api, appID, allSkippedRouteID, "all-skipped-key")
	resp, data = api.doWithKey(http.MethodPost, "/api/v1/notifications", map[string]any{
		"title": "all skipped", "content": "nothing sent", "severity": "warning",
	}, allSkippedKey)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("all-skipped send status = %d, body = %s", resp.StatusCode, data)
	}
	skipped := decode[model.Notification](t, data)
	if skipped.Status != model.StatusSkipped || skipped.FinishedAt == nil ||
		!skipped.FinishedAt.Equal(skipped.CreatedAt) || len(skipped.Deliveries) != 2 {
		t.Fatalf("all-skipped notification = %+v", skipped)
	}
	for _, delivery := range skipped.Deliveries {
		if delivery.Status != model.DeliveryStatusSkipped || delivery.Error != "" ||
			delivery.SkipReason == "" || len(delivery.Attempts) != 0 ||
			delivery.FinishedAt == nil || !delivery.FinishedAt.Equal(skipped.CreatedAt) {
			t.Fatalf("all-skipped delivery = %+v", delivery)
		}
	}
	// All-skipped notification has no failed deliveries to retry.
	resp, data = api.do(http.MethodPost, "/api/v1/notifications/"+skipped.ID+"/retry", nil)
	if resp.StatusCode != http.StatusConflict || errorCode(t, data) != "no_failed_deliveries" {
		t.Fatalf("retry all-skipped = %d %s, want 409 no_failed_deliveries", resp.StatusCode, data)
	}

	// Replay works across key rotation on the same route and after route disable.
	replayRouteID := createTestRouteForChannel(t, api, appID, "replay-route", logChannel, "info")
	_, replayKey1 := createTestSendKey(t, api, appID, replayRouteID, "replay-key-1")
	replayPayload := map[string]any{
		"title": "replay event", "content": "same payload", "severity": "info",
	}
	replayHeaders := map[string]string{"Idempotency-Key": "replay-http-key"}
	doReplaySend := func(key string, payload map[string]any) (*http.Response, []byte) {
		headers := map[string]string{"X-API-Key": key, "Idempotency-Key": replayHeaders["Idempotency-Key"]}
		return api.doWithHeaders(http.MethodPost, "/api/v1/notifications", payload, headers)
	}
	resp, data = doReplaySend(replayKey1, replayPayload)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("initial replay route send status = %d, body = %s", resp.StatusCode, data)
	}
	original := decode[model.Notification](t, data)
	_, replayKey2 := createTestSendKey(t, api, appID, replayRouteID, "replay-key-2")
	resp, data = doReplaySend(replayKey2, replayPayload)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("rotated key replay status = %d, body = %s", resp.StatusCode, data)
	}
	if replayed := decode[model.Notification](t, data); replayed.ID != original.ID {
		t.Fatalf("rotated key replay id = %q, want %q", replayed.ID, original.ID)
	}

	resp, data = api.do(http.MethodPatch, "/api/v1/routes/"+replayRouteID, map[string]any{"enabled": false})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("disable replay route status = %d, body = %s", resp.StatusCode, data)
	}
	// A disabled route still allows creating/rotating keys, but new sends fail.
	resp, data = api.do(http.MethodPost, "/api/v1/send-keys", map[string]any{
		"application_id": appID, "route_id": replayRouteID, "name": "disabled-route-key",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create key on disabled route status = %d, body = %s", resp.StatusCode, data)
	}
	disabledRouteKey := decode[struct {
		APIKey string `json:"api_key"`
	}](t, data).APIKey
	resp, data = api.doWithKey(http.MethodGet, "/api/v1/send/context", nil, disabledRouteKey)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("disabled route send/context = %d %s, want 200", resp.StatusCode, data)
	}
	disabledContext := decodeSendContext(t, data)
	if disabledContext.RouteID != replayRouteID || disabledContext.RouteName != "replay-route" ||
		disabledContext.RouteEnabled || disabledContext.Channels == nil || len(disabledContext.Channels) != 0 {
		t.Fatalf("disabled route send/context = %+v", disabledContext)
	}
	resp, data = doReplaySend(replayKey2, replayPayload)
	if resp.StatusCode != http.StatusCreated || decode[model.Notification](t, data).ID != original.ID {
		t.Fatalf("replay after disable = %d %s, want 201 original", resp.StatusCode, data)
	}
	conflictPayload := map[string]any{
		"title": "replay event", "content": "different payload", "severity": "info",
	}
	resp, data = doReplaySend(replayKey2, conflictPayload)
	if resp.StatusCode != http.StatusConflict || errorCode(t, data) != "idempotency_conflict" {
		t.Fatalf("conflict after disable = %d %s, want 409 idempotency_conflict", resp.StatusCode, data)
	}
	newPayload := map[string]any{
		"title": "new event", "content": "must be rejected", "severity": "info",
	}
	headers := map[string]string{"X-API-Key": replayKey2, "Idempotency-Key": "new-event-key"}
	resp, data = api.doWithHeaders(http.MethodPost, "/api/v1/notifications", newPayload, headers)
	if resp.StatusCode != http.StatusForbidden || errorCode(t, data) != "route_disabled" {
		t.Fatalf("new send on disabled route = %d %s, want 403 route_disabled", resp.StatusCode, data)
	}
	// Body validation happens before enabled check.
	channelsPayload := map[string]any{
		"title": "new event", "content": "must reject channels", "severity": "info", "channels": []string{},
	}
	resp, data = api.doWithHeaders(http.MethodPost, "/api/v1/notifications", channelsPayload, headers)
	if resp.StatusCode != http.StatusBadRequest || errorCode(t, data) != "invalid_request" {
		t.Fatalf("disabled route channels submission = %d %s, want 400 invalid_request", resp.StatusCode, data)
	}

	// A key pointing to a route owned by another application returns route_unavailable.
	foreignAppID := createTestApplication(t, api, "其他应用")
	foreignRouteID := createTestRouteForChannel(t, api, foreignAppID, "foreign-route", logChannel, "info")
	missingRouteSecret := "missing-route-secret"
	secretHash := sha256Hex(missingRouteSecret)
	if err := api.st.CreateSendKey(t.Context(), &model.SendKey{
		ID: "key-missing-route", ApplicationID: appID, RouteID: foreignRouteID,
		Name: "missing-route-key", KeyHash: secretHash, KeyHint: "nh_send_…test",
		CreatedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatalf("seed key with foreign route: %v", err)
	}
	resp, data = api.doWithKey(http.MethodGet, "/api/v1/send/context", nil, missingRouteSecret)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("foreign route send/context = %d %s, want 200", resp.StatusCode, data)
	}
	foreignContext := decodeSendContext(t, data)
	if foreignContext.RouteID != foreignRouteID || foreignContext.RouteName != "" ||
		foreignContext.RouteEnabled || foreignContext.Channels == nil || len(foreignContext.Channels) != 0 {
		t.Fatalf("foreign route send/context = %+v", foreignContext)
	}
	resp, data = api.doWithKey(http.MethodPost, "/api/v1/notifications", map[string]any{
		"title": "missing route", "content": "unavailable", "severity": "info",
	}, missingRouteSecret)
	if resp.StatusCode != http.StatusForbidden || errorCode(t, data) != "route_unavailable" {
		t.Fatalf("missing route send = %d %s, want 403 route_unavailable", resp.StatusCode, data)
	}
}

// createTestTemplateRoute is an alias used by skipped-route tests to keep the
// setup readable when passing multiple binding maps.
func createTestTemplateRoute(t *testing.T, api *testAPI, applicationID, name string, channels ...map[string]any) string {
	t.Helper()
	return createTestRoute(t, api, applicationID, name, channels...)
}

func sha256Hex(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}

func TestRouteNotificationFiltersAndExportHTTP(t *testing.T) {
	api := newTestAPI(t)
	appID := createTestApplication(t, api, "支付应用")
	channelID := createTestChannelID(t, api, "channel-log", "log", map[string]any{"level": "info"})
	routeA := createTestRouteForChannel(t, api, appID, "支付路由", channelID, "critical")
	routeB := createTestRouteForChannel(t, api, appID, "审计路由", channelID, "info")
	_, keyA := createTestSendKey(t, api, appID, routeA, "route-a-key")
	_, keyB := createTestSendKey(t, api, appID, routeB, "route-b-key")

	resp, data := api.doWithKey(http.MethodPost, "/api/v1/notifications", map[string]any{
		"title": "skipped event", "content": "below critical", "severity": "warning",
	}, keyA)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("route A send status = %d, body = %s", resp.StatusCode, data)
	}
	skipped := decode[model.Notification](t, data)
	if skipped.Status != model.StatusSkipped || skipped.RouteID != routeA || skipped.RouteName != "支付路由" {
		t.Fatalf("route A notification = %+v", skipped)
	}

	resp, data = api.doWithKey(http.MethodPost, "/api/v1/notifications", map[string]any{
		"title": "successful event", "content": "audit", "severity": "info",
	}, keyB)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("route B send status = %d, body = %s", resp.StatusCode, data)
	}
	success := decode[model.Notification](t, data)
	if success.Status != model.StatusSuccess || success.RouteID != routeB || success.RouteName != "审计路由" {
		t.Fatalf("route B notification = %+v", success)
	}

	resp, data = api.do(http.MethodPost, "/api/v1/notifications", map[string]any{
		"title": "manual admin", "content": "explicit channel", "severity": "info", "channels": []string{channelID},
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("admin manual send status = %d, body = %s", resp.StatusCode, data)
	}
	manual := decode[model.Notification](t, data)
	if manual.ApplicationID != "" || manual.RouteID != "" || manual.Status != model.StatusSuccess {
		t.Fatalf("manual admin notification = %+v", manual)
	}

	// Renaming a route updates historical notification attribution.
	resp, data = api.do(http.MethodPatch, "/api/v1/routes/"+routeA, map[string]any{"name": "支付路由-新"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("rename route A status = %d, body = %s", resp.StatusCode, data)
	}
	resp, data = api.do(http.MethodGet, "/api/v1/notifications/"+skipped.ID, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("get skipped notification status = %d, body = %s", resp.StatusCode, data)
	}
	detail := decode[model.Notification](t, data)
	if detail.RouteName != "支付路由-新" || detail.ApplicationName != "支付应用" ||
		detail.FinishedAt == nil || !detail.FinishedAt.Equal(detail.CreatedAt) {
		t.Fatalf("skipped notification detail = %+v", detail)
	}
	if len(detail.Deliveries) != 1 {
		t.Fatalf("skipped notification deliveries = %+v", detail.Deliveries)
	}
	delivery := detail.Deliveries[0]
	if delivery.Status != model.DeliveryStatusSkipped || delivery.SkipReason != model.SkipReasonSeverityBelowMinimum ||
		delivery.Error != "" || len(delivery.Attempts) != 0 || delivery.FinishedAt == nil ||
		!delivery.FinishedAt.Equal(detail.CreatedAt) || !bytes.Contains(delivery.ChannelConfig, []byte(`"level":"info"`)) {
		t.Fatalf("skipped notification delivery = %+v", delivery)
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
	if status, items, total := list("route_id=" + routeA); status != 200 || total != 1 || items[0].ID != skipped.ID || items[0].RouteName != "支付路由-新" {
		t.Fatalf("route A filter = %d total=%d items=%+v", status, total, items)
	}
	if status, items, total := list("route_id=" + routeB); status != 200 || total != 1 || items[0].ID != success.ID {
		t.Fatalf("route B filter = %d total=%d items=%+v", status, total, items)
	}
	if status, items, total := list("status=skipped"); status != 200 || total != 1 || items[0].ID != skipped.ID {
		t.Fatalf("status=skipped filter = %d total=%d items=%+v", status, total, items)
	}
	if status, items, total := list("delivery_status=skipped"); status != 200 || total != 1 || items[0].ID != skipped.ID {
		t.Fatalf("delivery_status=skipped filter = %d total=%d items=%+v", status, total, items)
	}
	if status, _, total := list("route_id=" + routeB + "&delivery_status=skipped"); status != 200 || total != 0 {
		t.Fatalf("route B delivery_status=skipped filter = %d total=%d, want 0", status, total)
	}
	if status, _, total := list("application_id=" + appID + "&route_id=" + routeA + "&status=skipped&delivery_status=skipped"); status != 200 || total != 1 {
		t.Fatalf("combined route filters = %d total=%d, want 1", status, total)
	}
	if status, _, total := list("status=unknown"); status != 400 || total != 0 {
		t.Fatalf("invalid status filter = %d, want 400", status)
	}
	if status, _, total := list("delivery_status=unknown"); status != 400 || total != 0 {
		t.Fatalf("invalid delivery_status filter = %d, want 400", status)
	}

	// CSV export uses the fixed column order and includes route/skip data.
	resp, data = api.do(http.MethodGet, "/api/v1/notifications/export?format=csv", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("export CSV status = %d, body = %s", resp.StatusCode, data)
	}
	records, err := csv.NewReader(bytes.NewReader(data)).ReadAll()
	if err != nil {
		t.Fatalf("parse export CSV: %v\n%s", err, data)
	}
	header := []string{
		"id", "application_id", "application_name", "route_id", "route_name", "title", "content", "severity",
		"status", "created_at", "finished_at", "delivery_count", "success_count", "failed_count", "pending_count",
		"skipped_count", "channels",
	}
	if strings.Join(records[0], ",") != strings.Join(header, ",") {
		t.Fatalf("CSV header = %v, want %v", records[0], header)
	}
	col := make(map[string]int, len(header))
	for i, name := range header {
		col[name] = i
	}
	rows := make(map[string][]string)
	for _, row := range records[1:] {
		rows[row[col["id"]]] = row
	}
	if len(rows) != 3 {
		t.Fatalf("CSV export rows = %d, want 3", len(rows))
	}
	skippedRow := rows[skipped.ID]
	if skippedRow == nil {
		t.Fatalf("CSV export missing skipped notification: %v", rows)
	}
	if skippedRow[col["application_id"]] != appID || skippedRow[col["application_name"]] != "支付应用" ||
		skippedRow[col["route_id"]] != routeA || skippedRow[col["route_name"]] != "支付路由-新" ||
		skippedRow[col["severity"]] != "warning" || skippedRow[col["status"]] != "skipped" ||
		skippedRow[col["finished_at"]] == "" || skippedRow[col["delivery_count"]] != "1" ||
		skippedRow[col["success_count"]] != "0" || skippedRow[col["failed_count"]] != "0" ||
		skippedRow[col["pending_count"]] != "0" || skippedRow[col["skipped_count"]] != "1" ||
		skippedRow[col["channels"]] != "channel-log:skipped" {
		t.Fatalf("CSV skipped row = %v", skippedRow)
	}
	successRow := rows[success.ID]
	if successRow[col["route_id"]] != routeB || successRow[col["route_name"]] != "审计路由" ||
		successRow[col["delivery_count"]] != "1" || successRow[col["success_count"]] != "1" ||
		successRow[col["skipped_count"]] != "0" || successRow[col["channels"]] != "channel-log:success" {
		t.Fatalf("CSV success row = %v", successRow)
	}
	manualRow := rows[manual.ID]
	if manualRow[col["application_id"]] != "" || manualRow[col["application_name"]] != "" ||
		manualRow[col["route_id"]] != "" || manualRow[col["route_name"]] != "" ||
		manualRow[col["status"]] != "success" || manualRow[col["skipped_count"]] != "0" {
		t.Fatalf("CSV manual row = %v", manualRow)
	}

	// JSON export includes route/skip metadata, omits channel_config and slot fields.
	resp, data = api.do(http.MethodGet, "/api/v1/notifications/export?format=json&route_id="+routeA, nil)
	if resp.StatusCode != http.StatusOK || strings.Contains(string(data), "channel_config") {
		t.Fatalf("export JSON status = %d body = %s", resp.StatusCode, data)
	}
	exported := decode[struct {
		Items []model.Notification `json:"items"`
	}](t, data)
	if len(exported.Items) != 1 {
		t.Fatalf("filtered export JSON items = %+v", exported.Items)
	}
	item := exported.Items[0]
	if item.ID != skipped.ID || item.RouteID != routeA || item.RouteName != "支付路由-新" ||
		item.Status != model.StatusSkipped || len(item.Deliveries) != 1 ||
		item.Deliveries[0].SkipReason != model.SkipReasonSeverityBelowMinimum ||
		item.Deliveries[0].ChannelConfig != nil || len(item.Deliveries[0].Attempts) != 0 {
		t.Fatalf("exported skipped notification = %+v", item)
	}
}

func TestChannelDeleteRouteInUsePrecedesProcessingHTTP(t *testing.T) {
	api := newTestAPI(t)
	channelA := createTestChannelID(t, api, "delete-route-a", "log", map[string]any{"level": "info"})
	channelB := createTestChannelID(t, api, "delete-route-b", "log", map[string]any{"level": "info"})
	appID := createTestApplication(t, api, "删除顺序应用")
	routeID := createTestRouteForChannel(t, api, appID, "delete-order-route", channelA, "info")
	now := time.Now().UTC().Truncate(time.Microsecond)
	if err := api.st.CreateNotification(t.Context(), &model.Notification{
		ID: "ntf_delete_order_processing", Title: "processing", Content: "body", Severity: model.SeverityInfo,
		Metadata: json.RawMessage(`{}`), Status: model.StatusProcessing, CreatedAt: now,
	}, []model.Delivery{{
		ID: "dlv_delete_order_pending", NotificationID: "ntf_delete_order_processing",
		ChannelID: channelA, ChannelName: "delete-route-a", ChannelType: model.ChannelTypeLog,
		Status: model.DeliveryStatusPending, CreatedAt: now,
	}}); err != nil {
		t.Fatalf("seed processing notification: %v", err)
	}

	resp, data := api.do(http.MethodDelete, "/api/v1/channels/"+channelA, nil)
	if resp.StatusCode != http.StatusConflict || errorCode(t, data) != "channel_in_use" {
		t.Fatalf("delete route-bound processing channel = %d %s, want 409 channel_in_use", resp.StatusCode, data)
	}
	resp, data = api.do(http.MethodGet, "/api/v1/channels/"+channelA, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("channel disappeared after route-in-use rejection = %d %s", resp.StatusCode, data)
	}
	resp, data = api.do(http.MethodPatch, "/api/v1/routes/"+routeID, map[string]any{
		"channels": []map[string]any{{"channel_id": channelB, "min_severity": "info"}},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("replace route binding status = %d, body = %s", resp.StatusCode, data)
	}
	resp, data = api.do(http.MethodDelete, "/api/v1/channels/"+channelA, nil)
	if resp.StatusCode != http.StatusConflict || errorCode(t, data) != "notification_processing" {
		t.Fatalf("delete unbound processing channel = %d %s, want 409 notification_processing", resp.StatusCode, data)
	}
	resp, data = api.do(http.MethodDelete, "/api/v1/channels/"+channelB, nil)
	if resp.StatusCode != http.StatusConflict || errorCode(t, data) != "channel_in_use" {
		t.Fatalf("delete newly route-bound channel = %d %s, want 409 channel_in_use", resp.StatusCode, data)
	}
	if err := api.st.RecordDeliveryAttempt(t.Context(), "dlv_delete_order_pending", model.DeliveryStatusSuccess, "", now, now.Add(time.Second)); err != nil {
		t.Fatalf("record delivery attempt: %v", err)
	}
	if err := api.st.UpdateNotificationResult(t.Context(), "ntf_delete_order_processing", model.StatusSuccess, now.Add(time.Second)); err != nil {
		t.Fatalf("update notification result: %v", err)
	}
	resp, data = api.do(http.MethodDelete, "/api/v1/channels/"+channelA, nil)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("delete unbound completed channel = %d %s, want 204", resp.StatusCode, data)
	}
	resp, data = api.do(http.MethodGet, "/api/v1/channels/"+channelA, nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("get deleted channel = %d %s, want 404", resp.StatusCode, data)
	}
}

func TestRouteAPIDeliveryModeAndFailoverOrder(t *testing.T) {
	api := newTestAPI(t)
	appID := createTestApplication(t, api, "模式应用")
	channelA := createTestChannelID(t, api, "z-primary", "log", map[string]any{"level": "info"})
	channelB := createTestChannelID(t, api, "a-backup", "log", map[string]any{"level": "info"})

	resp, data := api.do(http.MethodPost, "/api/v1/routes", map[string]any{
		"application_id": appID,
		"name":           "failover-api",
		"delivery_mode":  "failover",
		"channels": []map[string]any{
			{"channel_id": channelA, "min_severity": "warning"},
			{"channel_id": channelB, "min_severity": "info"},
		},
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create failover route status = %d, body = %s", resp.StatusCode, data)
	}
	created := decode[model.SendRoute](t, data)
	if created.DeliveryMode != model.DeliveryModeFailover || len(created.Channels) != 2 ||
		created.Channels[0].ChannelID != channelA || created.Channels[1].ChannelID != channelB {
		t.Fatalf("created failover route = %+v", created)
	}

	for _, body := range []map[string]any{
		{"application_id": appID, "name": "bad-create", "delivery_mode": "round-robin", "channels": []map[string]any{{"channel_id": channelA}}},
	} {
		resp, data := api.do(http.MethodPost, "/api/v1/routes", body)
		if resp.StatusCode != http.StatusBadRequest || errorCode(t, data) != "invalid_request" {
			t.Fatalf("invalid create body=%v status = %d, body = %s", body, resp.StatusCode, data)
		}
	}

	resp, data = api.do(http.MethodPatch, "/api/v1/routes/"+created.ID, map[string]any{"delivery_mode": "broadcast"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("patch mode only status = %d, body = %s", resp.StatusCode, data)
	}
	updated := decode[model.SendRoute](t, data)
	if updated.DeliveryMode != model.DeliveryModeBroadcast || len(updated.Channels) != 2 ||
		updated.Channels[0].ChannelID != channelB {
		t.Fatalf("updated broadcast route = %+v", updated)
	}
	resp, data = api.do(http.MethodPatch, "/api/v1/routes/"+created.ID, map[string]any{"delivery_mode": "invalid"})
	if resp.StatusCode != http.StatusBadRequest || errorCode(t, data) != "invalid_request" {
		t.Fatalf("invalid patch mode status = %d, body = %s", resp.StatusCode, data)
	}
	resp, data = api.do(http.MethodPatch, "/api/v1/routes/"+created.ID, map[string]any{"delivery_mode": ""})
	if resp.StatusCode != http.StatusBadRequest || errorCode(t, data) != "invalid_request" {
		t.Fatalf("blank patch mode status = %d, body = %s", resp.StatusCode, data)
	}
	for _, body := range []map[string]any{
		{"delivery_mode": nil},
		{"delivery_mode": ""},
		{"delivery_mode": "   "},
	} {
		resp, data = api.do(http.MethodPost, "/api/v1/routes", map[string]any{
			"application_id": appID, "name": "bad-null-mode", "delivery_mode": body["delivery_mode"],
			"channels": []map[string]any{{"channel_id": channelA}},
		})
		if resp.StatusCode != http.StatusBadRequest || errorCode(t, data) != "invalid_request" {
			t.Fatalf("invalid create delivery_mode=%v status = %d, body = %s", body["delivery_mode"], resp.StatusCode, data)
		}
		resp, data = api.do(http.MethodPatch, "/api/v1/routes/"+created.ID, map[string]any{
			"enabled": true, "delivery_mode": body["delivery_mode"],
		})
		if resp.StatusCode != http.StatusBadRequest || errorCode(t, data) != "invalid_request" {
			t.Fatalf("invalid patch delivery_mode=%v status = %d, body = %s", body["delivery_mode"], resp.StatusCode, data)
		}
	}
}

func TestSendContextIncludesDeliveryModeAndFailoverOrder(t *testing.T) {
	api := newTestAPI(t)
	appID := createTestApplication(t, api, "上下文应用")
	firstID := createTestChannelID(t, api, "z-first", "log", map[string]any{"level": "info"})
	secondID := createTestChannelID(t, api, "a-second", "log", map[string]any{"level": "info"})

	resp, data := api.do(http.MethodPost, "/api/v1/routes", map[string]any{
		"application_id": appID,
		"name":           "failover-context",
		"delivery_mode":  "failover",
		"channels": []map[string]any{
			{"channel_id": firstID, "min_severity": "warning"},
			{"channel_id": secondID, "min_severity": "info"},
		},
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create route status = %d, body = %s", resp.StatusCode, data)
	}
	route := decode[model.SendRoute](t, data)
	_, sendKey := createTestSendKey(t, api, appID, route.ID, "context-key")

	resp, data = api.doWithKey(http.MethodGet, "/api/v1/send/context", nil, sendKey)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("send context status = %d, body = %s", resp.StatusCode, data)
	}
	contextView := decodeSendContext(t, data)
	if contextView.DeliveryMode != string(model.DeliveryModeFailover) {
		t.Fatalf("send context delivery_mode = %q", contextView.DeliveryMode)
	}
	if len(contextView.Channels) != 2 || contextView.Channels[0].ID != firstID || contextView.Channels[1].ID != secondID {
		t.Fatalf("send context failover channels = %+v", contextView.Channels)
	}
}

func TestSendViaFailoverRouteHTTPStopsAfterFirstSuccess(t *testing.T) {
	api := newTestAPI(t)
	appID := createTestApplication(t, api, "故障转移应用")
	firstID := createTestChannelID(t, api, "failover-primary", "log", map[string]any{"level": "info"})
	secondID := createTestChannelID(t, api, "failover-backup", "log", map[string]any{"level": "info"})
	resp, data := api.do(http.MethodPost, "/api/v1/routes", map[string]any{
		"application_id": appID,
		"name":           "failover-send",
		"delivery_mode":  "failover",
		"channels": []map[string]any{
			{"channel_id": firstID, "min_severity": "info"},
			{"channel_id": secondID, "min_severity": "info"},
		},
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create failover route status = %d, body = %s", resp.StatusCode, data)
	}
	route := decode[model.SendRoute](t, data)
	_, sendKey := createTestSendKey(t, api, appID, route.ID, "failover-send-key")
	headers := map[string]string{"X-API-Key": sendKey, "Idempotency-Key": "failover-http-key"}
	body := map[string]any{"title": "failover", "content": "first succeeds", "severity": "info"}
	resp, data = api.doWithHeaders(http.MethodPost, "/api/v1/notifications", body, headers)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("send failover status = %d, body = %s", resp.StatusCode, data)
	}
	notification := decode[model.Notification](t, data)
	if notification.Status != model.StatusSuccess || notification.DeliveryMode != model.DeliveryModeFailover {
		t.Fatalf("failover notification = %+v", notification)
	}
	if len(notification.Deliveries) != 2 ||
		notification.Deliveries[0].Position != 1 || notification.Deliveries[0].ChannelID != firstID ||
		notification.Deliveries[0].Status != model.DeliveryStatusSuccess ||
		notification.Deliveries[1].Position != 2 || notification.Deliveries[1].ChannelID != secondID ||
		notification.Deliveries[1].Status != model.DeliveryStatusSkipped ||
		notification.Deliveries[1].SkipReason != model.SkipReasonPreviousChannelSucceeded ||
		len(notification.Deliveries[1].Attempts) != 0 {
		t.Fatalf("failover deliveries = %+v", notification.Deliveries)
	}
	resp, data = api.doWithHeaders(http.MethodPost, "/api/v1/notifications", body, headers)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("replay failover status = %d, body = %s", resp.StatusCode, data)
	}
	replay := decode[model.Notification](t, data)
	if replay.ID != notification.ID || replay.Status != model.StatusSuccess {
		t.Fatalf("replay failover = %+v, want id %s", replay, notification.ID)
	}
}
