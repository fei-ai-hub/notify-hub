package service_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"notify-hub/internal/model"
	"notify-hub/internal/service"
	"notify-hub/internal/store"
)

func TestDeleteNotificationGuardsProcessingAndPending(t *testing.T) {
	svc, st := newTestService(t, 2*time.Second)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Microsecond)
	seed := func(id string, status model.NotificationStatus, deliveryStatus model.DeliveryStatus) {
		t.Helper()
		if err := st.CreateNotification(ctx, &model.Notification{
			ID: id, Title: id, Content: "body", Severity: model.SeverityInfo,
			Metadata: []byte(`{}`), Status: status, CreatedAt: now,
		}, []model.Delivery{{
			ID: id + "-d", NotificationID: id, ChannelID: "ch_1", ChannelName: "log",
			ChannelType: model.ChannelTypeLog, Status: deliveryStatus, CreatedAt: now,
		}}); err != nil {
			t.Fatalf("seed %s: %v", id, err)
		}
	}
	seed("ntf_processing_delete", model.StatusProcessing, model.DeliveryStatusPending)
	seed("ntf_pending_delete", model.StatusPartial, model.DeliveryStatusPending)
	seed("ntf_done_delete", model.StatusSuccess, model.DeliveryStatusSuccess)
	for _, id := range []string{"ntf_processing_delete", "ntf_pending_delete"} {
		if err := svc.DeleteNotification(ctx, id); !errors.Is(err, service.ErrNotificationProcessing) {
			t.Fatalf("DeleteNotification(%s) error = %v, want ErrNotificationProcessing", id, err)
		}
		if _, err := st.GetNotification(ctx, id); err != nil {
			t.Fatalf("notification %s disappeared after rejected delete: %v", id, err)
		}
	}
	if err := svc.DeleteNotification(ctx, "ntf_done_delete"); err != nil {
		t.Fatalf("DeleteNotification(completed) error = %v", err)
	}
	if _, err := st.GetNotification(ctx, "ntf_done_delete"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("GetNotification(deleted) error = %v, want ErrNotFound", err)
	}
}

func TestDeleteNotificationWaitsForManualRetry(t *testing.T) {
	var attempts atomic.Int32
	secondStarted := make(chan struct{})
	releaseSecond := make(chan struct{})
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(releaseSecond) }) }
	defer release()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if attempts.Add(1) == 1 {
			http.Error(w, "first fails", http.StatusInternalServerError)
			return
		}
		close(secondStarted)
		<-releaseSecond
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	svc, st := newTestService(t, 2*time.Second)
	ctx := t.Context()
	createTestChannel(t, svc, "retry-delete-webhook", webhookConfig(t, server.URL, nil))
	notification, err := svc.Send(ctx, service.SendInput{Severity: model.SeverityInfo,
		Title: "retry then delete", Content: "first fails", Channels: []string{"retry-delete-webhook"},
	})
	if err != nil {
		t.Fatalf("Send() error = %v", err)
	}

	retryDone := make(chan error, 1)
	go func() {
		_, err := svc.RetryNotification(ctx, notification.ID)
		retryDone <- err
	}()
	select {
	case <-secondStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("manual retry did not start second outbound attempt")
	}

	deleteDone := make(chan error, 1)
	go func() { deleteDone <- svc.DeleteNotification(ctx, notification.ID) }()
	select {
	case err := <-deleteDone:
		release()
		t.Fatalf("DeleteNotification completed while retry was in flight: %v", err)
	case <-time.After(100 * time.Millisecond):
	}

	release()
	if err := <-retryDone; err != nil {
		t.Fatalf("RetryNotification() error = %v", err)
	}
	if err := <-deleteDone; err != nil {
		t.Fatalf("DeleteNotification() error = %v", err)
	}
	if _, err := st.GetNotification(ctx, notification.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("GetNotification(after delete) error = %v, want ErrNotFound", err)
	}
}

func TestDeleteChannelWaitsForManualRetry(t *testing.T) {
	var attempts atomic.Int32
	secondStarted := make(chan struct{})
	releaseSecond := make(chan struct{})
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(releaseSecond) }) }
	defer release()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if attempts.Add(1) == 1 {
			http.Error(w, "first fails", http.StatusInternalServerError)
			return
		}
		close(secondStarted)
		<-releaseSecond
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	svc, st := newTestService(t, 2*time.Second)
	ctx := t.Context()
	channelEntity := createTestChannel(t, svc, "retry-delete-channel-webhook", webhookConfig(t, server.URL, nil))
	notification, err := svc.Send(ctx, service.SendInput{Severity: model.SeverityInfo,
		Title: "retry then delete channel", Content: "first fails", Channels: []string{"retry-delete-channel-webhook"},
	})
	if err != nil {
		t.Fatalf("Send() error = %v", err)
	}

	retryDone := make(chan error, 1)
	go func() {
		_, err := svc.RetryNotification(ctx, notification.ID)
		retryDone <- err
	}()
	select {
	case <-secondStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("manual retry did not start second outbound attempt")
	}

	deleteDone := make(chan error, 1)
	go func() { deleteDone <- svc.DeleteChannel(ctx, channelEntity.ID) }()
	select {
	case err := <-deleteDone:
		release()
		t.Fatalf("DeleteChannel completed while retry was in flight: %v", err)
	case <-time.After(100 * time.Millisecond):
	}

	release()
	if err := <-retryDone; err != nil {
		t.Fatalf("RetryNotification() error = %v", err)
	}
	if err := <-deleteDone; err != nil {
		t.Fatalf("DeleteChannel() error = %v", err)
	}
	if _, err := st.GetChannel(ctx, channelEntity.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("GetChannel(after delete) error = %v, want ErrNotFound", err)
	}
	if _, err := st.GetNotification(ctx, notification.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("GetNotification(after channel delete) error = %v, want ErrNotFound", err)
	}
}

func TestDeleteChannelRouteBindingPrecedesProcessingNotification(t *testing.T) {
	svc, st := newTestService(t, 2*time.Second)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Microsecond)
	bound := createLogChannel(t, svc, "route-bound-log", true)
	replacement := createLogChannel(t, svc, "replacement-log", true)
	app, err := svc.CreateApplication(ctx, service.ApplicationInput{Name: "删除顺序"})
	if err != nil {
		t.Fatalf("CreateApplication(): %v", err)
	}
	route := createTestRoute(t, svc, app.ID, "alerts", routeChannel(bound.ID, model.SeverityInfo))

	notificationID := "ntf_route_delete_precedence"
	if err := st.CreateNotification(ctx, &model.Notification{
		ID: notificationID, ApplicationID: app.ID, Title: "processing", Content: "body",
		Severity: model.SeverityInfo, Metadata: json.RawMessage(`{}`),
		Status: model.StatusProcessing, CreatedAt: now,
	}, []model.Delivery{{
		ID: "dlv_route_delete_precedence", NotificationID: notificationID,
		ChannelID: bound.ID, ChannelName: bound.Name, ChannelType: bound.Type,
		Status: model.DeliveryStatusPending, CreatedAt: now,
	}}); err != nil {
		t.Fatalf("seed processing notification: %v", err)
	}

	if err := svc.DeleteChannel(ctx, bound.ID); !errors.Is(err, service.ErrRouteChannelInUse) {
		t.Fatalf("DeleteChannel(bound + processing) error = %v, want ErrRouteChannelInUse", err)
	}
	if _, err := st.GetChannel(ctx, bound.ID); err != nil {
		t.Fatalf("channel disappeared after route-in-use rejection: %v", err)
	}

	replacementChannels := []service.RouteChannelInput{{ChannelID: replacement.ID, MinSeverity: model.SeverityInfo}}
	if _, err := svc.UpdateRoute(ctx, route.ID, service.RoutePatch{Channels: &replacementChannels}); err != nil {
		t.Fatalf("UpdateRoute(replace channel): %v", err)
	}
	if err := svc.DeleteChannel(ctx, bound.ID); !errors.Is(err, service.ErrNotificationProcessing) {
		t.Fatalf("DeleteChannel(unbound + processing) error = %v, want ErrNotificationProcessing", err)
	}
	if err := st.RecordDeliveryAttempt(ctx, "dlv_route_delete_precedence", model.DeliveryStatusSuccess, "", now, now.Add(time.Second)); err != nil {
		t.Fatalf("record delivery attempt: %v", err)
	}
	if err := st.UpdateNotificationResult(ctx, notificationID, model.StatusSuccess, now.Add(time.Second)); err != nil {
		t.Fatalf("update notification result: %v", err)
	}
	if err := svc.DeleteChannel(ctx, bound.ID); err != nil {
		t.Fatalf("DeleteChannel(unbound + completed) error = %v", err)
	}
}
