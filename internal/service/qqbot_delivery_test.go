package service_test

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"notify-hub/internal/channel"
	"notify-hub/internal/model"
	"notify-hub/internal/qqbot"
	"notify-hub/internal/service"
	"notify-hub/internal/store"
)

func newQQBotTestService(t *testing.T, bridgeURL string) (*service.Service, *store.SQLiteStore) {
	t.Helper()
	st, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "qqbot-service.db"), []byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	client, err := qqbot.NewClient(bridgeURL)
	if err != nil {
		t.Fatalf("NewClient() error = %v", err)
	}
	registry, err := channel.NewRegistryWithOptions(logger, nil, channel.RegistryOptions{
		ExtraSenders: map[model.ChannelType]channel.Sender{
			model.ChannelTypeQQBot: &qqbot.Sender{Accounts: st, Client: client, Logger: logger},
		},
	})
	if err != nil {
		t.Fatalf("NewRegistryWithOptions() error = %v", err)
	}
	return service.New(st, registry, logger, 2*time.Second, 0), st
}

func seedQQBotTestAccount(t *testing.T, st *store.SQLiteStore, id, secret string) {
	t.Helper()
	now := time.Now().UTC().Truncate(time.Microsecond)
	if err := st.CreateQQBotAccount(t.Context(), &model.QQBotAccount{
		ID: id, Name: "bot-" + id, AppID: "1000000001", ClientSecret: secret,
		CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("seed account: %v", err)
	}
}

func TestQQBotRouteDeliverySuccessAndSnapshotRedaction(t *testing.T) {
	var (
		mu       sync.Mutex
		requests []map[string]any
	)
	bridge := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode bridge request: %v", err)
		}
		mu.Lock()
		requests = append(requests, body)
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":"sent"}`))
	}))
	defer bridge.Close()

	svc, st := newQQBotTestService(t, bridge.URL)
	ctx := t.Context()
	seedQQBotTestAccount(t, st, "acct-1", "qqbot-delivery-secret")
	channelEntity, err := svc.CreateChannel(ctx, service.ChannelInput{
		Name: "ops-qq-group", Type: model.ChannelTypeQQBot,
		Config: json.RawMessage(`{"account_id":"acct-1","target_type":"group","target_id":"group-openid","sandbox":true,"timeout_seconds":7}`),
	})
	if err != nil {
		t.Fatalf("CreateChannel() error = %v", err)
	}
	app, err := svc.CreateApplication(ctx, service.ApplicationInput{Name: "ops"})
	if err != nil {
		t.Fatalf("CreateApplication() error = %v", err)
	}
	route := createTestRoute(t, svc, app.ID, "qq-route", routeChannel(channelEntity.ID, model.SeverityInfo))
	notification, err := svc.SendViaRoute(ctx, service.RouteSendInput{
		Title: "deploy done", Content: "version v1", Severity: model.SeverityInfo,
		RouteID: route.ID, ApplicationID: app.ID,
	})
	if err != nil {
		t.Fatalf("SendViaRoute() error = %v", err)
	}
	if notification.Status != model.StatusSuccess || len(notification.Deliveries) != 1 {
		t.Fatalf("notification = %+v", notification)
	}
	delivery := notification.Deliveries[0]
	if delivery.Status != model.DeliveryStatusSuccess || len(delivery.Attempts) != 1 || delivery.Attempts[0].Status != model.DeliveryStatusSuccess {
		t.Fatalf("delivery = %+v", delivery)
	}
	snapshot := string(delivery.ChannelConfig)
	if strings.Contains(snapshot, "qqbot-delivery-secret") || strings.Contains(snapshot, "1000000001") ||
		strings.Contains(snapshot, "client_secret") || strings.Contains(snapshot, "app_id") {
		t.Fatalf("snapshot leaked account credentials: %s", snapshot)
	}
	for _, field := range []string{`"account_id":"acct-1"`, `"target_type":"group"`, `"target_id":"group-openid"`, `"sandbox":true`, `"timeout_seconds":7`} {
		if !strings.Contains(snapshot, field) {
			t.Fatalf("snapshot missing %s: %s", field, snapshot)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if len(requests) != 1 {
		t.Fatalf("bridge requests = %d, want 1", len(requests))
	}
	body := requests[0]
	text, _ := body["text"].(string)
	textWithTime := regexp.MustCompile(`^deploy done\nversion v1\n发送时间：\d{4}-\d{2}-\d{2} \d{2}:\d{2}:\d{2}$`)
	if body["account_key"] != "acct-1:true" || body["target_type"] != "group" ||
		body["target_id"] != "group-openid" || !textWithTime.MatchString(text) ||
		body["timeout_seconds"] != float64(7) {
		t.Fatalf("bridge request = %+v", body)
	}
}

func TestQQBotDisabledChannelSkipsWithoutBridgeCall(t *testing.T) {
	var calls atomic.Int32
	bridge := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer bridge.Close()
	svc, st := newQQBotTestService(t, bridge.URL)
	ctx := t.Context()
	seedQQBotTestAccount(t, st, "acct-1", "secret")
	disabled := false
	channelEntity, err := svc.CreateChannel(ctx, service.ChannelInput{
		Name: "disabled-qq", Type: model.ChannelTypeQQBot, Enabled: &disabled,
		Config: json.RawMessage(`{"account_id":"acct-1","target_type":"c2c","target_id":"user-openid"}`),
	})
	if err != nil {
		t.Fatalf("CreateChannel() error = %v", err)
	}
	app, _ := svc.CreateApplication(ctx, service.ApplicationInput{Name: "ops"})
	route := createTestRoute(t, svc, app.ID, "qq-route", routeChannel(channelEntity.ID, model.SeverityInfo))
	notification, err := svc.SendViaRoute(ctx, service.RouteSendInput{
		Title: "t", Content: "c", Severity: model.SeverityInfo, RouteID: route.ID, ApplicationID: app.ID,
	})
	if err != nil {
		t.Fatalf("SendViaRoute() error = %v", err)
	}
	if notification.Status != model.StatusSkipped || len(notification.Deliveries) != 1 {
		t.Fatalf("notification = %+v", notification)
	}
	delivery := notification.Deliveries[0]
	if delivery.Status != model.DeliveryStatusSkipped || delivery.SkipReason != model.SkipReasonChannelDisabled || len(delivery.Attempts) != 0 {
		t.Fatalf("delivery = %+v", delivery)
	}
	if calls.Load() != 0 {
		t.Fatalf("bridge calls = %d, want 0", calls.Load())
	}
}

func TestQQBotMissingAccountSkipsChannelUnavailable(t *testing.T) {
	var calls atomic.Int32
	bridge := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer bridge.Close()
	svc, st := newQQBotTestService(t, bridge.URL)
	ctx := t.Context()
	now := time.Now().UTC().Truncate(time.Microsecond)
	if err := st.CreateChannel(ctx, &model.Channel{
		ID: "ch_broken_qq", Name: "broken-qq", Type: model.ChannelTypeQQBot, Enabled: true,
		Config:    json.RawMessage(`{"account_id":"missing-account","target_type":"group","target_id":"group-openid"}`),
		CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("seed broken channel: %v", err)
	}
	app, _ := svc.CreateApplication(ctx, service.ApplicationInput{Name: "ops"})
	route := createTestRoute(t, svc, app.ID, "qq-route", routeChannel("ch_broken_qq", model.SeverityInfo))
	notification, err := svc.SendViaRoute(ctx, service.RouteSendInput{
		Title: "t", Content: "c", Severity: model.SeverityInfo, RouteID: route.ID, ApplicationID: app.ID,
	})
	if err != nil {
		t.Fatalf("SendViaRoute() error = %v", err)
	}
	if notification.Status != model.StatusSkipped || len(notification.Deliveries) != 1 {
		t.Fatalf("notification = %+v", notification)
	}
	delivery := notification.Deliveries[0]
	if delivery.Status != model.DeliveryStatusSkipped || delivery.SkipReason != model.SkipReasonChannelUnavailable || len(delivery.Attempts) != 0 {
		t.Fatalf("delivery = %+v", delivery)
	}
	if calls.Load() != 0 {
		t.Fatalf("bridge calls = %d, want 0", calls.Load())
	}
}

func TestQQBotFailedDeliveryRecordsAttemptAndRetryUsesCurrentChannel(t *testing.T) {
	var (
		mu       sync.Mutex
		fail     = true
		requests []map[string]any
	)
	bridge := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		mu.Lock()
		requests = append(requests, body)
		currentFail := fail
		mu.Unlock()
		if currentFail {
			w.WriteHeader(http.StatusBadGateway)
			_, _ = w.Write([]byte(`{"error":{"code":"platform_error","message":"platform rejected qqbot-delivery-secret body-secret"}}`))
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":"sent"}`))
	}))
	defer bridge.Close()

	svc, st := newQQBotTestService(t, bridge.URL)
	ctx := t.Context()
	seedQQBotTestAccount(t, st, "acct-1", "qqbot-delivery-secret")
	channelEntity, err := svc.CreateChannel(ctx, service.ChannelInput{
		Name: "ops-qq", Type: model.ChannelTypeQQBot,
		Config: json.RawMessage(`{"account_id":"acct-1","target_type":"c2c","target_id":"old-target","timeout_seconds":5}`),
	})
	if err != nil {
		t.Fatalf("CreateChannel() error = %v", err)
	}
	app, _ := svc.CreateApplication(ctx, service.ApplicationInput{Name: "ops"})
	route := createTestRoute(t, svc, app.ID, "qq-route", routeChannel(channelEntity.ID, model.SeverityInfo))
	notification, err := svc.SendViaRoute(ctx, service.RouteSendInput{
		Title: "retry", Content: "body-secret", Severity: model.SeverityInfo,
		RouteID: route.ID, ApplicationID: app.ID,
	})
	if err != nil {
		t.Fatalf("SendViaRoute() error = %v", err)
	}
	if notification.Status != model.StatusFailed || len(notification.Deliveries) != 1 {
		t.Fatalf("notification = %+v", notification)
	}
	delivery := notification.Deliveries[0]
	if delivery.Status != model.DeliveryStatusFailed || len(delivery.Attempts) != 1 ||
		delivery.Attempts[0].Status != model.DeliveryStatusFailed {
		t.Fatalf("failed delivery = %+v", delivery)
	}
	if strings.Contains(delivery.Error, "qqbot-delivery-secret") || strings.Contains(delivery.Error, "body-secret") {
		t.Fatalf("delivery error leaked secret/text: %q", delivery.Error)
	}

	if _, err := svc.UpdateChannel(ctx, channelEntity.ID, service.ChannelPatch{
		Config: json.RawMessage(`{"account_id":"acct-1","target_type":"c2c","target_id":"new-target","timeout_seconds":5}`),
	}); err != nil {
		t.Fatalf("UpdateChannel() error = %v", err)
	}
	mu.Lock()
	fail = false
	mu.Unlock()
	retried, err := svc.RetryNotification(ctx, notification.ID)
	if err != nil {
		t.Fatalf("RetryNotification() error = %v", err)
	}
	if retried.Status != model.StatusSuccess || len(retried.Deliveries) != 1 {
		t.Fatalf("retried = %+v", retried)
	}
	retriedDelivery := retried.Deliveries[0]
	if retriedDelivery.Status != model.DeliveryStatusSuccess || len(retriedDelivery.Attempts) != 2 ||
		retriedDelivery.Attempts[1].Status != model.DeliveryStatusSuccess {
		t.Fatalf("retried delivery = %+v", retriedDelivery)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(requests) != 2 {
		t.Fatalf("bridge requests = %d, want 2", len(requests))
	}
	if requests[0]["target_id"] != "old-target" || requests[1]["target_id"] != "new-target" {
		t.Fatalf("request targets = %v, %v", requests[0]["target_id"], requests[1]["target_id"])
	}

	noRetry, err := svc.RetryNotification(ctx, notification.ID)
	if !errors.Is(err, service.ErrNoFailedDeliveries) || noRetry != nil {
		t.Fatalf("retry with no failures = %+v, %v", noRetry, err)
	}
}
