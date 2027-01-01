package service_test

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"notify-hub/internal/metrics"
	"notify-hub/internal/model"
	"notify-hub/internal/service"
)

func createTestFailoverRoute(t *testing.T, svc *service.Service, applicationID, name string, channels ...service.RouteChannelInput) *model.SendRoute {
	t.Helper()
	created, err := svc.CreateRoute(t.Context(), service.RouteInput{
		ApplicationID: applicationID,
		Name:          name,
		DeliveryMode:  model.DeliveryModeFailover,
		Channels:      channels,
	})
	if err != nil {
		t.Fatalf("create failover route %s: %v", name, err)
	}
	return created
}

func TestSendViaRouteFailoverFirstSuccessStopsLaterChannels(t *testing.T) {
	var failRequests atomic.Int32
	failServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		failRequests.Add(1)
		http.Error(w, "primary down", http.StatusServiceUnavailable)
	}))
	defer failServer.Close()
	var okRequests atomic.Int32
	okServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		okRequests.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer okServer.Close()
	var unusedRequests atomic.Int32
	unusedServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		unusedRequests.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer unusedServer.Close()

	svc, _ := newTestService(t, 2*time.Second)
	ctx := t.Context()
	app, err := svc.CreateApplication(ctx, service.ApplicationInput{Name: "顺序发送"})
	if err != nil {
		t.Fatalf("CreateApplication(): %v", err)
	}
	disabled := false
	disabledHook, err := svc.CreateChannel(ctx, service.ChannelInput{
		Name: "00-disabled", Type: model.ChannelTypeWebhook, Enabled: &disabled,
		Config: webhookConfig(t, failServer.URL, nil),
	})
	if err != nil {
		t.Fatalf("CreateChannel(disabled): %v", err)
	}
	firstFail := createTestChannel(t, svc, "01-primary", webhookConfig(t, failServer.URL, nil))
	secondOK := createTestChannel(t, svc, "02-backup", webhookConfig(t, okServer.URL, nil))
	thirdUnused := createTestChannel(t, svc, "03-last-resort", webhookConfig(t, unusedServer.URL, nil))
	route := createTestFailoverRoute(t, svc, app.ID, "primary-backup",
		routeChannel(disabledHook.ID, model.SeverityInfo),
		routeChannel(firstFail.ID, model.SeverityInfo),
		routeChannel(secondOK.ID, model.SeverityInfo),
		routeChannel(thirdUnused.ID, model.SeverityInfo),
	)
	key, _, err := svc.CreateSendKey(ctx, service.SendKeyInput{ApplicationID: app.ID, RouteID: route.ID, Name: "failover-key"})
	if err != nil {
		t.Fatalf("CreateSendKey(): %v", err)
	}

	skippedPreviousBefore := metricCounterValue(t, metrics.DeliveriesSkippedTotal.WithLabelValues(string(model.ChannelTypeWebhook), model.SkipReasonPreviousChannelSucceeded))
	notifySuccessBefore := metricCounterValue(t, metrics.NotificationsTotal.WithLabelValues(string(model.StatusSuccess)))
	input := service.RouteSendInput{
		Title: "failover", Content: "primary fails then backup succeeds", Severity: model.SeverityInfo,
		Metadata: json.RawMessage(`{}`), IdempotencyKey: "failover-first-success",
		RouteID: key.RouteID, ApplicationID: key.ApplicationID,
	}
	notification, err := svc.SendViaRoute(ctx, input)
	if err != nil {
		t.Fatalf("SendViaRoute(): %v", err)
	}
	if notification.Status != model.StatusSuccess || notification.DeliveryMode != model.DeliveryModeFailover {
		t.Fatalf("failover notification = %+v", notification)
	}
	if failRequests.Load() != 1 || okRequests.Load() != 1 || unusedRequests.Load() != 0 {
		t.Fatalf("outbound requests fail=%d ok=%d unused=%d, want 1/1/0",
			failRequests.Load(), okRequests.Load(), unusedRequests.Load())
	}
	if got := metricCounterValue(t, metrics.DeliveriesSkippedTotal.WithLabelValues(string(model.ChannelTypeWebhook), model.SkipReasonPreviousChannelSucceeded)) - skippedPreviousBefore; got != 1 {
		t.Fatalf("skipped previous_channel_succeeded delta = %v, want 1", got)
	}
	if got := metricCounterValue(t, metrics.NotificationsTotal.WithLabelValues(string(model.StatusSuccess))) - notifySuccessBefore; got != 1 {
		t.Fatalf("NotificationsTotal success delta = %v, want 1", got)
	}
	if len(notification.Deliveries) != 4 {
		t.Fatalf("deliveries = %+v, want 4", notification.Deliveries)
	}
	byName := make(map[string]model.Delivery, len(notification.Deliveries))
	for i, d := range notification.Deliveries {
		if d.Position != i+1 {
			t.Fatalf("delivery %s position = %d, want %d", d.ChannelName, d.Position, i+1)
		}
		byName[d.ChannelName] = d
	}
	if d := byName["00-disabled"]; d.Status != model.DeliveryStatusSkipped || d.SkipReason != model.SkipReasonChannelDisabled || len(d.Attempts) != 0 {
		t.Fatalf("disabled delivery = %+v", d)
	}
	if d := byName["01-primary"]; d.Status != model.DeliveryStatusFailed || len(d.Attempts) != 1 {
		t.Fatalf("primary delivery = %+v", d)
	}
	if d := byName["02-backup"]; d.Status != model.DeliveryStatusSuccess || len(d.Attempts) != 1 {
		t.Fatalf("backup delivery = %+v", d)
	}
	if d := byName["03-last-resort"]; d.Status != model.DeliveryStatusSkipped ||
		d.SkipReason != model.SkipReasonPreviousChannelSucceeded || len(d.Attempts) != 0 ||
		d.Error != "" || d.FinishedAt == nil {
		t.Fatalf("skipped later delivery = %+v", d)
	}

	// Replaying the same idempotency key returns the original notification
	// without attempting any channel again.
	replay, err := svc.SendViaRoute(ctx, input)
	if err != nil || replay.ID != notification.ID || replay.Status != model.StatusSuccess {
		t.Fatalf("replay = %+v, %v", replay, err)
	}
	if failRequests.Load() != 1 || okRequests.Load() != 1 || unusedRequests.Load() != 0 {
		t.Fatalf("replay caused outbound requests fail=%d ok=%d unused=%d",
			failRequests.Load(), okRequests.Load(), unusedRequests.Load())
	}

	// A failover notification that already succeeded must not retry its failed primary.
	if _, err := svc.RetryNotification(ctx, notification.ID); !errors.Is(err, service.ErrNoFailedDeliveries) {
		t.Fatalf("RetryNotification(successful failover) error = %v, want ErrNoFailedDeliveries", err)
	}
	if failRequests.Load() != 1 || okRequests.Load() != 1 {
		t.Fatalf("rejected retry still sent: fail=%d ok=%d", failRequests.Load(), okRequests.Load())
	}
}

func TestSendViaRouteFailoverAllFailedAndAllSkipped(t *testing.T) {
	var requests atomic.Int32
	failServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		http.Error(w, "down", http.StatusServiceUnavailable)
	}))
	defer failServer.Close()

	svc, _ := newTestService(t, 2*time.Second)
	ctx := t.Context()
	app, err := svc.CreateApplication(ctx, service.ApplicationInput{Name: "全部失败"})
	if err != nil {
		t.Fatalf("CreateApplication(): %v", err)
	}
	first := createTestChannel(t, svc, "a-fail", webhookConfig(t, failServer.URL, nil))
	second := createTestChannel(t, svc, "b-fail", webhookConfig(t, failServer.URL, nil))
	route := createTestFailoverRoute(t, svc, app.ID, "all-fail",
		routeChannel(first.ID, model.SeverityInfo),
		routeChannel(second.ID, model.SeverityInfo),
	)
	notification, err := svc.SendViaRoute(ctx, service.RouteSendInput{
		Title: "all fail", Content: "both fail", Severity: model.SeverityInfo,
		RouteID: route.ID, ApplicationID: app.ID,
	})
	if err != nil {
		t.Fatalf("SendViaRoute(all fail): %v", err)
	}
	if notification.Status != model.StatusFailed || requests.Load() != 2 {
		t.Fatalf("all-fail notification = %+v requests=%d", notification, requests.Load())
	}
	if len(notification.Deliveries) != 2 || notification.Deliveries[0].Position != 1 || notification.Deliveries[1].Position != 2 ||
		notification.Deliveries[0].Status != model.DeliveryStatusFailed || notification.Deliveries[1].Status != model.DeliveryStatusFailed {
		t.Fatalf("all-fail deliveries = %+v", notification.Deliveries)
	}

	disabled := false
	disabledChannel, err := svc.CreateChannel(ctx, service.ChannelInput{
		Name: "disabled-only", Type: model.ChannelTypeLog, Enabled: &disabled, Config: json.RawMessage(`{"level":"info"}`),
	})
	if err != nil {
		t.Fatalf("CreateChannel(disabled): %v", err)
	}
	skippedRoute := createTestFailoverRoute(t, svc, app.ID, "all-skipped",
		routeChannel(disabledChannel.ID, model.SeverityInfo),
		routeChannel(first.ID, model.SeverityCritical),
	)
	skippedNotification, err := svc.SendViaRoute(ctx, service.RouteSendInput{
		Title: "all skipped", Content: "nothing eligible", Severity: model.SeverityInfo,
		RouteID: skippedRoute.ID, ApplicationID: app.ID,
	})
	if err != nil {
		t.Fatalf("SendViaRoute(all skipped): %v", err)
	}
	if skippedNotification.Status != model.StatusSkipped || requests.Load() != 2 {
		t.Fatalf("all-skipped notification = %+v requests=%d", skippedNotification, requests.Load())
	}
}

func TestSendViaRouteFailoverTimeoutSkipsRemaining(t *testing.T) {
	var slowRequests atomic.Int32
	slowServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		slowRequests.Add(1)
		select {
		case <-r.Context().Done():
		case <-time.After(500 * time.Millisecond):
		}
	}))
	defer slowServer.Close()
	var unusedRequests atomic.Int32
	unusedServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		unusedRequests.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer unusedServer.Close()

	svc, _ := newTestService(t, 150*time.Millisecond)
	ctx := t.Context()
	app, err := svc.CreateApplication(ctx, service.ApplicationInput{Name: "超时"})
	if err != nil {
		t.Fatalf("CreateApplication(): %v", err)
	}
	slow := createTestChannel(t, svc, "a-slow", webhookConfig(t, slowServer.URL, nil))
	unused := createTestChannel(t, svc, "b-unused", webhookConfig(t, unusedServer.URL, nil))
	route := createTestFailoverRoute(t, svc, app.ID, "timeout",
		routeChannel(slow.ID, model.SeverityInfo),
		routeChannel(unused.ID, model.SeverityInfo),
	)
	notification, err := svc.SendViaRoute(ctx, service.RouteSendInput{
		Title: "timeout", Content: "slow first", Severity: model.SeverityInfo,
		RouteID: route.ID, ApplicationID: app.ID,
	})
	if err != nil {
		t.Fatalf("SendViaRoute(timeout): %v", err)
	}
	if notification.Status != model.StatusFailed || len(notification.Deliveries) != 2 {
		t.Fatalf("timeout notification = %+v", notification)
	}
	if slowRequests.Load() != 1 || unusedRequests.Load() != 0 {
		t.Fatalf("timeout requests slow=%d unused=%d, want 1/0", slowRequests.Load(), unusedRequests.Load())
	}
	first, second := notification.Deliveries[0], notification.Deliveries[1]
	if first.Status != model.DeliveryStatusFailed || first.FinishedAt == nil {
		t.Fatalf("slow delivery = %+v", first)
	}
	if second.Status != model.DeliveryStatusSkipped || second.SkipReason != model.SkipReasonDispatchTimeout ||
		len(second.Attempts) != 0 || second.FinishedAt == nil {
		t.Fatalf("remaining delivery = %+v", second)
	}
}

func TestFailoverRetryStopsOnFirstSuccessAndDoesNotDuplicate(t *testing.T) {
	var firstRequests atomic.Int32
	firstServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		firstRequests.Add(1)
		http.Error(w, "primary down", http.StatusServiceUnavailable)
	}))
	defer firstServer.Close()
	var secondRequests atomic.Int32
	var secondFail atomic.Bool
	secondFail.Store(true)
	secondServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		secondRequests.Add(1)
		if secondFail.Load() {
			http.Error(w, "backup down", http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer secondServer.Close()
	var thirdRequests atomic.Int32
	thirdServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		thirdRequests.Add(1)
		http.Error(w, "third down", http.StatusServiceUnavailable)
	}))
	defer thirdServer.Close()

	svc, _ := newTestService(t, 2*time.Second)
	ctx := t.Context()
	app, err := svc.CreateApplication(ctx, service.ApplicationInput{Name: "重试顺序"})
	if err != nil {
		t.Fatalf("CreateApplication(): %v", err)
	}
	first := createTestChannel(t, svc, "01-first", webhookConfig(t, firstServer.URL, nil))
	second := createTestChannel(t, svc, "02-second", webhookConfig(t, secondServer.URL, nil))
	third := createTestChannel(t, svc, "03-third", webhookConfig(t, thirdServer.URL, nil))
	route := createTestFailoverRoute(t, svc, app.ID, "retry-failover",
		routeChannel(first.ID, model.SeverityInfo),
		routeChannel(second.ID, model.SeverityInfo),
		routeChannel(third.ID, model.SeverityInfo),
	)
	notification, err := svc.SendViaRoute(ctx, service.RouteSendInput{
		Title: "retry", Content: "all fail initially", Severity: model.SeverityInfo,
		RouteID: route.ID, ApplicationID: app.ID,
	})
	if err != nil {
		t.Fatalf("SendViaRoute(): %v", err)
	}
	if notification.Status != model.StatusFailed ||
		firstRequests.Load() != 1 || secondRequests.Load() != 1 || thirdRequests.Load() != 1 {
		t.Fatalf("initial failover notification = %+v requests=%d/%d/%d",
			notification, firstRequests.Load(), secondRequests.Load(), thirdRequests.Load())
	}

	secondFail.Store(false)
	retried, err := svc.RetryNotification(ctx, notification.ID)
	if err != nil {
		t.Fatalf("RetryNotification(): %v", err)
	}
	if retried.Status != model.StatusSuccess {
		t.Fatalf("retried failover status = %q, want success", retried.Status)
	}
	if firstRequests.Load() != 2 || secondRequests.Load() != 2 || thirdRequests.Load() != 1 {
		t.Fatalf("retry requests first=%d second=%d third=%d, want 2/2/1",
			firstRequests.Load(), secondRequests.Load(), thirdRequests.Load())
	}
	if len(retried.Deliveries) != 3 {
		t.Fatalf("retried deliveries = %+v", retried.Deliveries)
	}
	for i, d := range retried.Deliveries {
		if d.Position != i+1 {
			t.Fatalf("retried delivery %s position = %d, want %d", d.ChannelName, d.Position, i+1)
		}
	}
	if d := retried.Deliveries[0]; d.Status != model.DeliveryStatusFailed || len(d.Attempts) != 2 {
		t.Fatalf("first retried delivery = %+v", d)
	}
	if d := retried.Deliveries[1]; d.Status != model.DeliveryStatusSuccess || len(d.Attempts) != 2 {
		t.Fatalf("second retried delivery = %+v", d)
	}
	if d := retried.Deliveries[2]; d.Status != model.DeliveryStatusFailed || len(d.Attempts) != 1 {
		t.Fatalf("third delivery should not be retried after success: %+v", d)
	}
	if _, err := svc.RetryNotification(ctx, notification.ID); !errors.Is(err, service.ErrNoFailedDeliveries) {
		t.Fatalf("second retry error = %v, want ErrNoFailedDeliveries", err)
	}
	if firstRequests.Load() != 2 || secondRequests.Load() != 2 || thirdRequests.Load() != 1 {
		t.Fatalf("rejected second retry sent requests")
	}
}

func TestFailoverRetryTimeoutDoesNotRecordUnattemptedDelivery(t *testing.T) {
	var slow atomic.Bool
	var firstRequests atomic.Int32
	firstServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		firstRequests.Add(1)
		if slow.Load() {
			select {
			case <-r.Context().Done():
			case <-time.After(500 * time.Millisecond):
			}
			return
		}
		http.Error(w, "down", http.StatusServiceUnavailable)
	}))
	defer firstServer.Close()
	var secondRequests atomic.Int32
	secondServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		secondRequests.Add(1)
		http.Error(w, "down", http.StatusServiceUnavailable)
	}))
	defer secondServer.Close()

	svc, _ := newTestService(t, 150*time.Millisecond)
	ctx := t.Context()
	app, err := svc.CreateApplication(ctx, service.ApplicationInput{Name: "重试超时"})
	if err != nil {
		t.Fatalf("CreateApplication(): %v", err)
	}
	first := createTestChannel(t, svc, "01-first", webhookConfig(t, firstServer.URL, nil))
	second := createTestChannel(t, svc, "02-second", webhookConfig(t, secondServer.URL, nil))
	route := createTestFailoverRoute(t, svc, app.ID, "retry-timeout",
		routeChannel(first.ID, model.SeverityInfo),
		routeChannel(second.ID, model.SeverityInfo),
	)
	notification, err := svc.SendViaRoute(ctx, service.RouteSendInput{
		Title: "retry timeout", Content: "initial fails", Severity: model.SeverityInfo,
		RouteID: route.ID, ApplicationID: app.ID,
	})
	if err != nil || notification.Status != model.StatusFailed {
		t.Fatalf("SendViaRoute() = %+v, %v", notification, err)
	}
	slow.Store(true)
	retried, err := svc.RetryNotification(ctx, notification.ID)
	if err != nil {
		t.Fatalf("RetryNotification(): %v", err)
	}
	if retried.Status != model.StatusFailed {
		t.Fatalf("retried status = %q, want failed", retried.Status)
	}
	if firstRequests.Load() != 2 || secondRequests.Load() != 1 {
		t.Fatalf("requests first=%d second=%d, want 2/1 (second not retried after timeout)",
			firstRequests.Load(), secondRequests.Load())
	}
	if len(retried.Deliveries) != 2 {
		t.Fatalf("deliveries = %+v", retried.Deliveries)
	}
	if len(retried.Deliveries[0].Attempts) != 2 {
		t.Fatalf("first retry attempts = %+v, want 2", retried.Deliveries[0].Attempts)
	}
	if len(retried.Deliveries[1].Attempts) != 1 {
		t.Fatalf("second delivery attempts = %+v, want unchanged 1", retried.Deliveries[1].Attempts)
	}
}
