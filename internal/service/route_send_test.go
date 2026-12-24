package service_test

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"notify-hub/internal/metrics"
	"notify-hub/internal/model"
	"notify-hub/internal/service"
)

func createLogChannel(t *testing.T, svc *service.Service, name string, enabled bool) *model.Channel {
	t.Helper()
	created, err := svc.CreateChannel(t.Context(), service.ChannelInput{
		Name: name, Type: model.ChannelTypeLog, Enabled: &enabled,
		Config: json.RawMessage(`{"level":"info"}`),
	})
	if err != nil {
		t.Fatalf("create log channel %q: %v", name, err)
	}
	return created
}

func TestSendViaRouteAllSkippedPersistsWithoutOutboundCalls(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	svc, st := newTestService(t, 2*time.Second)
	ctx := t.Context()
	app, err := svc.CreateApplication(ctx, service.ApplicationInput{Name: "支付系统"})
	if err != nil {
		t.Fatalf("CreateApplication(): %v", err)
	}

	disabled := false
	disabledHook, err := svc.CreateChannel(ctx, service.ChannelInput{
		Name: "disabled-hook", Type: model.ChannelTypeWebhook, Enabled: &disabled,
		Config: webhookConfig(t, server.URL, map[string]string{"Authorization": "Bearer disabled-secret"}),
	})
	if err != nil {
		t.Fatalf("CreateChannel(disabled-hook): %v", err)
	}
	warningOnlyHook, err := svc.CreateChannel(ctx, service.ChannelInput{
		Name: "warning-hook", Type: model.ChannelTypeWebhook,
		Config: webhookConfig(t, server.URL, map[string]string{"Authorization": "Bearer warning-secret"}),
	})
	if err != nil {
		t.Fatalf("CreateChannel(warning-hook): %v", err)
	}
	now := time.Now().UTC().Truncate(time.Microsecond)
	if err := st.CreateChannel(ctx, &model.Channel{
		ID: "ch_missing_sender", Name: "broken-mail", Type: model.ChannelTypeEmail, Enabled: true,
		Config:    json.RawMessage(`{"sender_id":"missing-sender","to":["ops@example.com"]}`),
		CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("seed broken email channel: %v", err)
	}

	route := createTestRoute(t, svc, app.ID, "all-skipped",
		routeChannel(disabledHook.ID, model.SeverityInfo),
		routeChannel(warningOnlyHook.ID, model.SeverityWarning),
		routeChannel("ch_missing_sender", model.SeverityInfo),
	)

	notificationsBefore := metricCounterValue(t, metrics.NotificationsTotal.WithLabelValues(string(model.StatusSkipped)))
	skippedDisabledBefore := metricCounterValue(t, metrics.DeliveriesSkippedTotal.WithLabelValues(string(model.ChannelTypeWebhook), model.SkipReasonChannelDisabled))
	skippedSeverityBefore := metricCounterValue(t, metrics.DeliveriesSkippedTotal.WithLabelValues(string(model.ChannelTypeWebhook), model.SkipReasonSeverityBelowMinimum))
	skippedUnavailableBefore := metricCounterValue(t, metrics.DeliveriesSkippedTotal.WithLabelValues(string(model.ChannelTypeEmail), model.SkipReasonChannelUnavailable))
	deliveriesSuccessBefore := metricCounterValue(t, metrics.DeliveriesTotal.WithLabelValues(string(model.ChannelTypeWebhook), string(model.DeliveryStatusSuccess)))
	deliveriesFailedBefore := metricCounterValue(t, metrics.DeliveriesTotal.WithLabelValues(string(model.ChannelTypeWebhook), string(model.DeliveryStatusFailed)))

	notification, err := svc.SendViaRoute(ctx, service.RouteSendInput{
		Title: "low priority", Content: "nothing should be sent", Severity: model.SeverityInfo,
		Metadata: json.RawMessage(`{"service":"payment"}`),
		RouteID:  route.ID, ApplicationID: app.ID, IdempotencyKey: "all-skipped-key",
	})
	if err != nil {
		t.Fatalf("SendViaRoute() error = %v", err)
	}
	if requests.Load() != 0 {
		t.Fatalf("outbound requests = %d, want 0", requests.Load())
	}
	if notification.Status != model.StatusSkipped || notification.FinishedAt == nil ||
		!notification.FinishedAt.Equal(notification.CreatedAt) {
		t.Fatalf("all-skipped notification = %+v", notification)
	}
	if notification.ApplicationID != app.ID || notification.ApplicationName != "支付系统" ||
		notification.RouteID != route.ID || notification.RouteName != "all-skipped" {
		t.Fatalf("route attribution = %+v", notification)
	}
	if len(notification.Deliveries) != 3 {
		t.Fatalf("deliveries = %+v, want 3", notification.Deliveries)
	}
	byID := make(map[string]model.Delivery, len(notification.Deliveries))
	for _, d := range notification.Deliveries {
		byID[d.ChannelID] = d
		if d.Status != model.DeliveryStatusSkipped || d.Error != "" || len(d.Attempts) != 0 ||
			d.FinishedAt == nil || !d.FinishedAt.Equal(notification.CreatedAt) {
			t.Fatalf("skipped delivery = %+v", d)
		}
	}
	disabledDelivery := byID[disabledHook.ID]
	if disabledDelivery.SkipReason != model.SkipReasonChannelDisabled {
		t.Fatalf("disabled skip reason = %q", disabledDelivery.SkipReason)
	}
	if strings.Contains(string(disabledDelivery.ChannelConfig), "disabled-secret") ||
		!strings.Contains(string(disabledDelivery.ChannelConfig), `"***"`) {
		t.Fatalf("disabled delivery config not redacted: %s", disabledDelivery.ChannelConfig)
	}
	warningDelivery := byID[warningOnlyHook.ID]
	if warningDelivery.SkipReason != model.SkipReasonSeverityBelowMinimum {
		t.Fatalf("severity skip reason = %q", warningDelivery.SkipReason)
	}
	if strings.Contains(string(warningDelivery.ChannelConfig), "warning-secret") ||
		!strings.Contains(string(warningDelivery.ChannelConfig), `"***"`) {
		t.Fatalf("severity delivery config not redacted: %s", warningDelivery.ChannelConfig)
	}
	brokenDelivery := byID["ch_missing_sender"]
	if brokenDelivery.SkipReason != model.SkipReasonChannelUnavailable || brokenDelivery.ChannelType != model.ChannelTypeEmail {
		t.Fatalf("unavailable delivery = %+v", brokenDelivery)
	}
	// Deliveries are ordered by channel name then id.
	if got := []string{notification.Deliveries[0].ChannelName, notification.Deliveries[1].ChannelName, notification.Deliveries[2].ChannelName}; strings.Join(got, ",") != "broken-mail,disabled-hook,warning-hook" {
		t.Fatalf("delivery order = %v", got)
	}

	if got := metricCounterValue(t, metrics.NotificationsTotal.WithLabelValues(string(model.StatusSkipped))) - notificationsBefore; got != 1 {
		t.Fatalf("NotificationsTotal skipped delta = %v, want 1", got)
	}
	if got := metricCounterValue(t, metrics.DeliveriesSkippedTotal.WithLabelValues(string(model.ChannelTypeWebhook), model.SkipReasonChannelDisabled)) - skippedDisabledBefore; got != 1 {
		t.Fatalf("skipped channel_disabled delta = %v, want 1", got)
	}
	if got := metricCounterValue(t, metrics.DeliveriesSkippedTotal.WithLabelValues(string(model.ChannelTypeWebhook), model.SkipReasonSeverityBelowMinimum)) - skippedSeverityBefore; got != 1 {
		t.Fatalf("skipped severity_below_minimum delta = %v, want 1", got)
	}
	if got := metricCounterValue(t, metrics.DeliveriesSkippedTotal.WithLabelValues(string(model.ChannelTypeEmail), model.SkipReasonChannelUnavailable)) - skippedUnavailableBefore; got != 1 {
		t.Fatalf("skipped channel_unavailable delta = %v, want 1", got)
	}
	if got := metricCounterValue(t, metrics.DeliveriesTotal.WithLabelValues(string(model.ChannelTypeWebhook), string(model.DeliveryStatusSuccess))) - deliveriesSuccessBefore; got != 0 {
		t.Fatalf("DeliveriesTotal success delta after skip = %v, want 0", got)
	}
	if got := metricCounterValue(t, metrics.DeliveriesTotal.WithLabelValues(string(model.ChannelTypeWebhook), string(model.DeliveryStatusFailed))) - deliveriesFailedBefore; got != 0 {
		t.Fatalf("DeliveriesTotal failed delta after skip = %v, want 0", got)
	}

	// Replaying the all-skipped idempotency key returns the original record
	// without incrementing skipped metrics again.
	replay, err := svc.SendViaRoute(ctx, service.RouteSendInput{
		Title: "low priority", Content: "nothing should be sent", Severity: model.SeverityInfo,
		Metadata: json.RawMessage(`{"service":"payment"}`),
		RouteID:  route.ID, ApplicationID: app.ID, IdempotencyKey: "all-skipped-key",
	})
	if err != nil || replay.ID != notification.ID || replay.Status != model.StatusSkipped {
		t.Fatalf("replay = %+v, %v", replay, err)
	}
	if got := metricCounterValue(t, metrics.NotificationsTotal.WithLabelValues(string(model.StatusSkipped))) - notificationsBefore; got != 1 {
		t.Fatalf("NotificationsTotal skipped changed on replay: delta %v", got)
	}
	// Retrying an all-skipped notification has no failed deliveries.
	if _, err := svc.RetryNotification(ctx, notification.ID); !errors.Is(err, service.ErrNoFailedDeliveries) {
		t.Fatalf("RetryNotification(all skipped) error = %v, want ErrNoFailedDeliveries", err)
	}
}

func TestSendViaRouteMixedOutcomesIgnoreSkippedAndRetryOnlyFailed(t *testing.T) {
	var fail atomic.Bool
	fail.Store(true)
	var failRequests atomic.Int32
	failServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		failRequests.Add(1)
		if fail.Load() {
			http.Error(w, "upstream down", http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer failServer.Close()
	okServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer okServer.Close()

	svc, _ := newTestService(t, 2*time.Second)
	ctx := t.Context()
	app, err := svc.CreateApplication(ctx, service.ApplicationInput{Name: "告警系统"})
	if err != nil {
		t.Fatalf("CreateApplication(): %v", err)
	}
	okLog := createLogChannel(t, svc, "a-ok-log", true)
	okHook := createTestChannel(t, svc, "b-ok-hook", webhookConfig(t, okServer.URL, nil))
	failHook := createTestChannel(t, svc, "c-fail-hook", webhookConfig(t, failServer.URL, nil))
	criticalLog := createLogChannel(t, svc, "d-critical-log", true)
	route := createTestRoute(t, svc, app.ID, "mixed",
		routeChannel(okLog.ID, model.SeverityInfo),
		routeChannel(okHook.ID, model.SeverityInfo),
		routeChannel(failHook.ID, model.SeverityInfo),
		routeChannel(criticalLog.ID, model.SeverityCritical),
	)
	key, _, err := svc.CreateSendKey(ctx, service.SendKeyInput{ApplicationID: app.ID, RouteID: route.ID, Name: "mixed-key"})
	if err != nil {
		t.Fatalf("CreateSendKey(): %v", err)
	}

	notification, err := svc.SendViaRoute(ctx, service.RouteSendInput{
		Title: "warning event", Content: "one failure allowed", Severity: model.SeverityWarning,
		RouteID: key.RouteID, ApplicationID: key.ApplicationID,
	})
	if err != nil {
		t.Fatalf("SendViaRoute(): %v", err)
	}
	if notification.Status != model.StatusPartial || notification.FinishedAt == nil {
		t.Fatalf("mixed notification = %+v", notification)
	}
	if failRequests.Load() != 1 {
		t.Fatalf("fail server requests = %d, want 1", failRequests.Load())
	}
	statuses := make(map[string]string, len(notification.Deliveries))
	for _, d := range notification.Deliveries {
		statuses[d.ChannelName] = string(d.Status)
		if d.ChannelName == "d-critical-log" {
			if d.Status != model.DeliveryStatusSkipped || d.SkipReason != model.SkipReasonSeverityBelowMinimum || len(d.Attempts) != 0 {
				t.Fatalf("critical log delivery = %+v", d)
			}
		}
	}
	if statuses["a-ok-log"] != "success" || statuses["b-ok-hook"] != "success" ||
		statuses["c-fail-hook"] != "failed" || statuses["d-critical-log"] != "skipped" {
		t.Fatalf("delivery statuses = %+v", statuses)
	}
	originalSkipped := notification.Deliveries[0]
	for _, d := range notification.Deliveries {
		if d.ChannelName == "d-critical-log" {
			originalSkipped = d
		}
	}
	fail.Store(false)
	retried, err := svc.RetryNotification(ctx, notification.ID)
	if err != nil {
		t.Fatalf("RetryNotification(): %v", err)
	}
	if retried.Status != model.StatusSuccess {
		t.Fatalf("retried status = %q, want success (skipped ignored)", retried.Status)
	}
	if failRequests.Load() != 2 {
		t.Fatalf("fail server requests after retry = %d, want 2", failRequests.Load())
	}
	for _, d := range retried.Deliveries {
		switch d.ChannelName {
		case "c-fail-hook":
			if d.Status != model.DeliveryStatusSuccess || len(d.Attempts) != 2 {
				t.Fatalf("retried failed delivery = %+v", d)
			}
		case "d-critical-log":
			if d.Status != model.DeliveryStatusSkipped || d.SkipReason != model.SkipReasonSeverityBelowMinimum ||
				len(d.Attempts) != 0 || d.FinishedAt == nil || originalSkipped.FinishedAt == nil ||
				!d.FinishedAt.Equal(*originalSkipped.FinishedAt) {
				t.Fatalf("skipped delivery changed by retry = %+v", d)
			}
		}
	}
}

func TestSendViaRouteDerivesSuccessAndFailedWithSkipped(t *testing.T) {
	failServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "down", http.StatusInternalServerError)
	}))
	defer failServer.Close()

	svc, _ := newTestService(t, 2*time.Second)
	ctx := t.Context()
	app, err := svc.CreateApplication(ctx, service.ApplicationInput{Name: "派生状态"})
	if err != nil {
		t.Fatalf("CreateApplication(): %v", err)
	}
	logChannel := createLogChannel(t, svc, "success-log", true)
	failHook := createTestChannel(t, svc, "failing-hook", webhookConfig(t, failServer.URL, nil))
	criticalOnly := createLogChannel(t, svc, "critical-only", true)

	successRoute := createTestRoute(t, svc, app.ID, "success-with-skip",
		routeChannel(logChannel.ID, model.SeverityInfo),
		routeChannel(criticalOnly.ID, model.SeverityCritical),
	)
	notification, err := svc.SendViaRoute(ctx, service.RouteSendInput{
		Title: "success", Content: "with skip", Severity: model.SeverityInfo,
		RouteID: successRoute.ID, ApplicationID: app.ID,
	})
	if err != nil || notification.Status != model.StatusSuccess {
		t.Fatalf("success route notification = %+v, %v", notification, err)
	}

	failedRoute := createTestRoute(t, svc, app.ID, "failed-with-skip",
		routeChannel(failHook.ID, model.SeverityInfo),
		routeChannel(criticalOnly.ID, model.SeverityCritical),
	)
	notification, err = svc.SendViaRoute(ctx, service.RouteSendInput{
		Title: "failed", Content: "with skip", Severity: model.SeverityInfo,
		RouteID: failedRoute.ID, ApplicationID: app.ID,
	})
	if err != nil || notification.Status != model.StatusFailed {
		t.Fatalf("failed route notification = %+v, %v", notification, err)
	}
}

func TestSendViaRouteIdempotencyScopingRotationAndDisabledRoute(t *testing.T) {
	svc, st := newTestService(t, 2*time.Second)
	ctx := t.Context()
	app, err := svc.CreateApplication(ctx, service.ApplicationInput{Name: "支付系统"})
	if err != nil {
		t.Fatalf("CreateApplication(): %v", err)
	}
	logA := createLogChannel(t, svc, "route-a-log", true)
	logB := createLogChannel(t, svc, "route-b-log", true)
	logC := createLogChannel(t, svc, "route-c-log", true)
	routeA := createTestRoute(t, svc, app.ID, "route-a", routeChannel(logA.ID, model.SeverityInfo))
	routeB := createTestRoute(t, svc, app.ID, "route-b", routeChannel(logB.ID, model.SeverityInfo))
	routeC := createTestRoute(t, svc, app.ID, "route-c", routeChannel(logC.ID, model.SeverityInfo))

	firstKey, _, err := svc.CreateSendKey(ctx, service.SendKeyInput{ApplicationID: app.ID, RouteID: routeA.ID, Name: "primary-v1"})
	if err != nil {
		t.Fatalf("CreateSendKey(v1): %v", err)
	}
	base := service.RouteSendInput{
		Title: "deploy", Content: "same payload", Severity: model.SeverityWarning,
		Metadata: json.RawMessage(`{"build":42}`), IdempotencyKey: "shared-event",
		RouteID: firstKey.RouteID, ApplicationID: firstKey.ApplicationID,
	}
	first, err := svc.SendViaRoute(ctx, base)
	if err != nil {
		t.Fatalf("SendViaRoute(A): %v", err)
	}
	// Same key on a different route of the same application is isolated.
	otherRouteInput := base
	otherRouteInput.RouteID = routeB.ID
	other, err := svc.SendViaRoute(ctx, otherRouteInput)
	if err != nil {
		t.Fatalf("SendViaRoute(B): %v", err)
	}
	if other.ID == first.ID || other.RouteID != routeB.ID || other.RouteName != "route-b" {
		t.Fatalf("different route replayed or misattributed: %+v", other)
	}
	// Same route, same payload replays.
	replay, err := svc.SendViaRoute(ctx, base)
	if err != nil || replay.ID != first.ID {
		t.Fatalf("replay = %+v, %v, want %s", replay, err, first.ID)
	}
	// Same route, different payload conflicts.
	conflict := base
	conflict.Content = "different"
	conflict.RouteID = routeA.ID
	if _, err := svc.SendViaRoute(ctx, conflict); !errors.Is(err, service.ErrIdempotencyConflict) {
		t.Fatalf("different payload error = %v, want ErrIdempotencyConflict", err)
	}

	// Rotating the key on the same route keeps the idempotency scope.
	if err := svc.DeleteSendKey(ctx, firstKey.ID); err != nil {
		t.Fatalf("DeleteSendKey(v1): %v", err)
	}
	secondKey, _, err := svc.CreateSendKey(ctx, service.SendKeyInput{ApplicationID: app.ID, RouteID: routeA.ID, Name: "primary-v2"})
	if err != nil {
		t.Fatalf("CreateSendKey(v2): %v", err)
	}
	rotatedReplayInput := base
	rotatedReplayInput.RouteID = secondKey.RouteID
	rotatedReplayInput.ApplicationID = secondKey.ApplicationID
	replay, err = svc.SendViaRoute(ctx, rotatedReplayInput)
	if err != nil || replay.ID != first.ID {
		t.Fatalf("key rotation replay = %+v, %v, want %s", replay, err, first.ID)
	}

	// Renaming the route reflects the live route name, and changing route rules
	// does not alter the idempotency scope.
	newName := "route-a-renamed"
	updatedName := newName
	if _, err := svc.UpdateRoute(ctx, routeA.ID, service.RoutePatch{Name: &updatedName}); err != nil {
		t.Fatalf("rename route: %v", err)
	}
	reloaded, err := st.GetNotification(ctx, first.ID)
	if err != nil || reloaded.RouteName != newName {
		t.Fatalf("notification route name after rename = %+v, %v", reloaded, err)
	}
	replay, err = svc.SendViaRoute(ctx, rotatedReplayInput)
	if err != nil || replay.ID != first.ID || replay.RouteName != newName {
		t.Fatalf("replay after rename = %+v, %v", replay, err)
	}

	// Disabling a route still allows idempotent replay and conflicts, but
	// rejects a new event.
	disabled := false
	if _, err := svc.UpdateRoute(ctx, routeA.ID, service.RoutePatch{Enabled: &disabled}); err != nil {
		t.Fatalf("disable route: %v", err)
	}
	replay, err = svc.SendViaRoute(ctx, rotatedReplayInput)
	if err != nil || replay.ID != first.ID {
		t.Fatalf("replay after disable = %+v, %v", replay, err)
	}
	if _, err := svc.SendViaRoute(ctx, conflict); !errors.Is(err, service.ErrIdempotencyConflict) {
		t.Fatalf("conflict after disable error = %v, want ErrIdempotencyConflict", err)
	}
	newEvent := rotatedReplayInput
	newEvent.IdempotencyKey = "new-event-on-disabled-route"
	if _, err := svc.SendViaRoute(ctx, newEvent); !errors.Is(err, service.ErrRouteDisabled) {
		t.Fatalf("new event on disabled route error = %v, want ErrRouteDisabled", err)
	}

	// New events use the current route configuration.
	thirdKey, _, err := svc.CreateSendKey(ctx, service.SendKeyInput{ApplicationID: app.ID, RouteID: routeC.ID, Name: "route-c-key"})
	if err != nil {
		t.Fatalf("CreateSendKey(C): %v", err)
	}
	third, err := svc.SendViaRoute(ctx, service.RouteSendInput{
		Title: "event", Content: "route c", Severity: model.SeverityInfo, IdempotencyKey: "shared-event",
		RouteID: thirdKey.RouteID, ApplicationID: thirdKey.ApplicationID,
	})
	if err != nil || third.ID == first.ID || third.RouteID != routeC.ID {
		t.Fatalf("route C shared key = %+v, %v", third, err)
	}
}

func TestSendViaRouteRejectsUnboundOrForeignRouteAndRequiresSeverity(t *testing.T) {
	svc, st := newTestService(t, 2*time.Second)
	ctx := t.Context()
	appA, err := svc.CreateApplication(ctx, service.ApplicationInput{Name: "A 应用"})
	if err != nil {
		t.Fatalf("CreateApplication(A): %v", err)
	}
	appB, err := svc.CreateApplication(ctx, service.ApplicationInput{Name: "B 应用"})
	if err != nil {
		t.Fatalf("CreateApplication(B): %v", err)
	}
	logChannel := createLogChannel(t, svc, "shared-log", true)
	routeA := createTestRoute(t, svc, appA.ID, "route-a", routeChannel(logChannel.ID, model.SeverityInfo))
	routeB := createTestRoute(t, svc, appB.ID, "route-b", routeChannel(logChannel.ID, model.SeverityInfo))

	// A legacy key with no route binding fails as not configured.
	legacySecret := "legacy-send-secret"
	sum := sha256Sum(legacySecret)
	if err := st.CreateSendKey(ctx, &model.SendKey{
		ID: "snd_legacy_no_route", ApplicationID: appA.ID, Name: "legacy",
		KeyHash: sum, KeyHint: "nh_send_…test", CreatedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatalf("seed legacy key: %v", err)
	}
	legacy, err := svc.FindSendKeyByHash(ctx, sum)
	if err != nil || legacy.RouteID != "" {
		t.Fatalf("legacy key = %+v, %v", legacy, err)
	}
	if _, err := svc.SendViaRoute(ctx, service.RouteSendInput{
		Title: "legacy", Content: "no route", Severity: model.SeverityInfo,
		RouteID: legacy.RouteID, ApplicationID: legacy.ApplicationID,
	}); !errors.Is(err, service.ErrRouteNotConfigured) {
		t.Fatalf("unbound route error = %v, want ErrRouteNotConfigured", err)
	}
	if _, err := svc.SendViaRoute(ctx, service.RouteSendInput{
		Title: "foreign", Content: "wrong app", Severity: model.SeverityInfo,
		RouteID: routeB.ID, ApplicationID: appA.ID,
	}); !errors.Is(err, service.ErrRouteUnavailable) {
		t.Fatalf("foreign route error = %v, want ErrRouteUnavailable", err)
	}
	if _, err := svc.SendViaRoute(ctx, service.RouteSendInput{
		Title: "missing", Content: "route gone", Severity: model.SeverityInfo,
		RouteID: "missing-route", ApplicationID: appA.ID,
	}); !errors.Is(err, service.ErrRouteUnavailable) {
		t.Fatalf("missing route error = %v, want ErrRouteUnavailable", err)
	}
	if _, err := svc.SendViaRoute(ctx, service.RouteSendInput{
		Title: "no severity", Content: "must fail", RouteID: routeA.ID, ApplicationID: appA.ID,
	}); !errors.Is(err, service.ErrInvalidInput) {
		t.Fatalf("missing severity error = %v, want ErrInvalidInput", err)
	}
	if _, err := svc.SendViaRoute(ctx, service.RouteSendInput{
		Title: "bad severity", Content: "must fail", Severity: "loud", RouteID: routeA.ID, ApplicationID: appA.ID,
	}); !errors.Is(err, service.ErrInvalidInput) {
		t.Fatalf("invalid severity error = %v, want ErrInvalidInput", err)
	}
	if _, err := svc.SendViaRoute(ctx, service.RouteSendInput{
		Title: "bad metadata", Content: "must fail", Severity: model.SeverityInfo,
		Metadata: json.RawMessage(`[]`), RouteID: routeA.ID, ApplicationID: appA.ID,
	}); !errors.Is(err, service.ErrInvalidInput) {
		t.Fatalf("invalid metadata error = %v, want ErrInvalidInput", err)
	}
}

func sha256Sum(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}
