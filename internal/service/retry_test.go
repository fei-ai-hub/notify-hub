package service_test

import (
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"

	"notify-hub/internal/channel"
	"notify-hub/internal/metrics"
	"notify-hub/internal/model"
	"notify-hub/internal/service"
	"notify-hub/internal/store"
)

func metricCounterValue(t *testing.T, counter prometheus.Counter) float64 {
	t.Helper()
	var metric dto.Metric
	if err := counter.Write(&metric); err != nil {
		t.Fatalf("read metric: %v", err)
	}
	return metric.GetCounter().GetValue()
}

func TestRetryNotificationSuccessAndMetrics(t *testing.T) {
	var fail atomic.Bool
	fail.Store(true)
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if fail.Load() {
			http.Error(w, "down", http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	svc, _ := newTestService(t, 2*time.Second)
	ctx := t.Context()
	channelEntity := createTestChannel(t, svc, "retry-webhook", webhookConfig(t, server.URL, nil))

	notifyFailedBefore := metricCounterValue(t, metrics.NotificationsTotal.WithLabelValues(string(model.StatusFailed)))
	notifySuccessBefore := metricCounterValue(t, metrics.NotificationsTotal.WithLabelValues(string(model.StatusSuccess)))
	retrySuccessBefore := metricCounterValue(t, metrics.NotificationRetriesTotal.WithLabelValues(string(model.StatusSuccess)))
	deliveryFailedBefore := metricCounterValue(t, metrics.DeliveriesTotal.WithLabelValues(string(channelEntity.Type), string(model.DeliveryStatusFailed)))
	deliverySuccessBefore := metricCounterValue(t, metrics.DeliveriesTotal.WithLabelValues(string(channelEntity.Type), string(model.DeliveryStatusSuccess)))

	notification, err := svc.Send(ctx, service.SendInput{Severity: model.SeverityInfo,
		Title: "retry me", Content: "first attempt fails", Channels: []string{"retry-webhook"},
	})
	if err != nil {
		t.Fatalf("Send(): %v", err)
	}
	if notification.Status != model.StatusFailed || len(notification.Deliveries) != 1 ||
		notification.Deliveries[0].Status != model.DeliveryStatusFailed ||
		len(notification.Deliveries[0].Attempts) != 1 ||
		notification.Deliveries[0].Attempts[0].Status != model.DeliveryStatusFailed {
		t.Fatalf("failed notification = %+v", notification)
	}
	if got := metricCounterValue(t, metrics.NotificationsTotal.WithLabelValues(string(model.StatusFailed))) - notifyFailedBefore; got != 1 {
		t.Fatalf("NotificationsTotal failed delta = %v, want 1", got)
	}
	if got := metricCounterValue(t, metrics.NotificationsTotal.WithLabelValues(string(model.StatusSuccess))) - notifySuccessBefore; got != 0 {
		t.Fatalf("NotificationsTotal success delta after send = %v, want 0", got)
	}
	if got := metricCounterValue(t, metrics.DeliveriesTotal.WithLabelValues(string(channelEntity.Type), string(model.DeliveryStatusFailed))) - deliveryFailedBefore; got != 1 {
		t.Fatalf("DeliveriesTotal failed delta = %v, want 1", got)
	}

	fail.Store(false)
	notifyFailedAfterSend := metricCounterValue(t, metrics.NotificationsTotal.WithLabelValues(string(model.StatusFailed)))
	notifySuccessAfterSend := metricCounterValue(t, metrics.NotificationsTotal.WithLabelValues(string(model.StatusSuccess)))
	retried, err := svc.RetryNotification(ctx, notification.ID)
	if err != nil {
		t.Fatalf("RetryNotification(): %v", err)
	}
	if retried.Status != model.StatusSuccess || len(retried.Deliveries) != 1 {
		t.Fatalf("retried notification = %+v", retried)
	}
	delivery := retried.Deliveries[0]
	if delivery.Status != model.DeliveryStatusSuccess || delivery.Error != "" ||
		len(delivery.Attempts) != 2 ||
		delivery.Attempts[0].Status != model.DeliveryStatusFailed ||
		delivery.Attempts[0].Attempt != 1 ||
		delivery.Attempts[1].Status != model.DeliveryStatusSuccess ||
		delivery.Attempts[1].Attempt != 2 {
		t.Fatalf("retried delivery = %+v", delivery)
	}
	if retried.FinishedAt == nil || notification.FinishedAt == nil || !retried.FinishedAt.After(*notification.FinishedAt) {
		t.Fatalf("retry finished_at = %v, original = %v", retried.FinishedAt, notification.FinishedAt)
	}
	if got := metricCounterValue(t, metrics.NotificationRetriesTotal.WithLabelValues(string(model.StatusSuccess))) - retrySuccessBefore; got != 1 {
		t.Fatalf("NotificationRetriesTotal success delta = %v, want 1", got)
	}
	if got := metricCounterValue(t, metrics.NotificationsTotal.WithLabelValues(string(model.StatusFailed))) - notifyFailedAfterSend; got != 0 {
		t.Fatalf("NotificationsTotal failed changed by retry: %v", got)
	}
	if got := metricCounterValue(t, metrics.NotificationsTotal.WithLabelValues(string(model.StatusSuccess))) - notifySuccessAfterSend; got != 0 {
		t.Fatalf("NotificationsTotal success changed by retry: %v", got)
	}
	if got := metricCounterValue(t, metrics.DeliveriesTotal.WithLabelValues(string(channelEntity.Type), string(model.DeliveryStatusSuccess))) - deliverySuccessBefore; got != 1 {
		t.Fatalf("DeliveriesTotal success delta = %v, want 1", got)
	}
	if requests.Load() != 2 {
		t.Fatalf("webhook requests = %d, want 2", requests.Load())
	}
}

func TestRetryNotificationRejectsProcessingAndNoFailures(t *testing.T) {
	svc, st := newTestService(t, 2*time.Second)
	ctx := t.Context()
	now := time.Now().UTC().Truncate(time.Microsecond)

	seed := func(id string, status model.NotificationStatus, deliveryStatuses ...model.DeliveryStatus) {
		t.Helper()
		deliveries := make([]model.Delivery, len(deliveryStatuses))
		for i, ds := range deliveryStatuses {
			deliveries[i] = model.Delivery{
				ID: id + "-d" + string(rune('0'+i)), NotificationID: id,
				ChannelID: "ch_1", ChannelName: "local", ChannelType: model.ChannelTypeLog,
				Status: ds, CreatedAt: now,
			}
		}
		if err := st.CreateNotification(ctx, &model.Notification{
			ID: id, Title: id, Content: "body", Severity: model.SeverityInfo,
			Metadata: []byte(`{}`), Status: status, CreatedAt: now,
		}, deliveries); err != nil {
			t.Fatalf("CreateNotification(%s): %v", id, err)
		}
	}
	seed("ntf_processing", model.StatusProcessing, model.DeliveryStatusPending)
	seed("ntf_pending", model.StatusPartial, model.DeliveryStatusPending, model.DeliveryStatusFailed)
	seed("ntf_no_failed", model.StatusSuccess, model.DeliveryStatusSuccess)

	for _, id := range []string{"ntf_processing", "ntf_pending"} {
		if _, err := svc.RetryNotification(ctx, id); !errors.Is(err, service.ErrNotificationProcessing) {
			t.Fatalf("RetryNotification(%s) error = %v, want ErrNotificationProcessing", id, err)
		}
	}
	if _, err := svc.RetryNotification(ctx, "ntf_no_failed"); !errors.Is(err, service.ErrNoFailedDeliveries) {
		t.Fatalf("RetryNotification(no failed) error = %v, want ErrNoFailedDeliveries", err)
	}
	if _, err := svc.RetryNotification(ctx, "missing"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("RetryNotification(missing) error = %v, want store.ErrNotFound", err)
	}
}

func TestRetryUnavailableChannelRecordsFailedAttempt(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		http.Error(w, "down", http.StatusInternalServerError)
	}))
	defer server.Close()

	st, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "retry-disabled.db"), []byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	registry, err := channel.NewRegistryWithPolicy(logger, []string{"127.0.0.1"})
	if err != nil {
		t.Fatalf("build registry: %v", err)
	}
	svc := service.New(st, registry, logger, 2*time.Second, 0)
	ctx := t.Context()
	if _, err := svc.CreateChannel(ctx, service.ChannelInput{
		Name: "retry-disabled-webhook", Type: model.ChannelTypeWebhook,
		Config: webhookConfig(t, server.URL, nil),
	}); err != nil {
		t.Fatalf("CreateChannel(): %v", err)
	}
	notification, err := svc.Send(ctx, service.SendInput{Severity: model.SeverityInfo,
		Title: "retry disabled", Content: "initial fails", Channels: []string{"retry-disabled-webhook"},
	})
	if err != nil {
		t.Fatalf("Send(): %v", err)
	}
	channelEntity, err := svc.GetChannel(ctx, notification.Deliveries[0].ChannelID)
	if err != nil {
		t.Fatalf("GetChannel(): %v", err)
	}
	disabled := false
	if _, err := svc.UpdateChannel(ctx, channelEntity.ID, service.ChannelPatch{Enabled: &disabled}); err != nil {
		t.Fatalf("UpdateChannel(disable): %v", err)
	}
	retried, err := svc.RetryNotification(ctx, notification.ID)
	if err != nil {
		t.Fatalf("RetryNotification(): %v", err)
	}
	if retried.Status != model.StatusFailed || len(retried.Deliveries) != 1 {
		t.Fatalf("retried notification = %+v", retried)
	}
	delivery := retried.Deliveries[0]
	if delivery.Status != model.DeliveryStatusFailed || len(delivery.Attempts) != 2 {
		t.Fatalf("retried delivery = %+v", delivery)
	}
	lastAttempt := delivery.Attempts[1]
	if lastAttempt.Status != model.DeliveryStatusFailed || !strings.Contains(strings.ToLower(lastAttempt.Error), "disabled") {
		t.Fatalf("last attempt = %+v, want failed with disabled error", lastAttempt)
	}
	if requests.Load() != 1 {
		t.Fatalf("webhook requests = %d, want only initial attempt", requests.Load())
	}
}
