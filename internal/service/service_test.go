package service_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"notify-hub/internal/channel"
	"notify-hub/internal/model"
	"notify-hub/internal/service"
	"notify-hub/internal/store"
)

func newTestService(t *testing.T, dispatchTimeout time.Duration) (*service.Service, *store.SQLiteStore) {
	t.Helper()
	return newTestServiceWithLimit(t, dispatchTimeout, 0)
}

func newTestServiceWithLimit(t *testing.T, dispatchTimeout time.Duration, maxConcurrent int) (*service.Service, *store.SQLiteStore) {
	t.Helper()

	st, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "service.db"), []byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() {
		if err := st.Close(); err != nil {
			t.Errorf("close store: %v", err)
		}
	})

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	registry, err := channel.NewRegistryWithPolicy(logger, []string{"127.0.0.1"})
	if err != nil {
		t.Fatalf("build channel registry: %v", err)
	}
	svc := service.New(st, registry, logger, dispatchTimeout, maxConcurrent)
	return svc, st
}

func webhookConfig(t *testing.T, url string, headers map[string]string) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(map[string]any{
		"url":             url,
		"headers":         headers,
		"timeout_seconds": 5,
	})
	if err != nil {
		t.Fatalf("marshal webhook config: %v", err)
	}
	return raw
}

func TestSendAggregatesDeliveryResults(t *testing.T) {
	okServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer okServer.Close()
	failServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "upstream down", http.StatusServiceUnavailable)
	}))
	defer failServer.Close()

	svc, st := newTestService(t, 2*time.Second)
	createTestChannel(t, svc, "ok", webhookConfig(t, okServer.URL, map[string]string{"Authorization": "Bearer secret"}))
	createTestChannel(t, svc, "fail", webhookConfig(t, failServer.URL, nil))

	notification, err := svc.Send(t.Context(), service.SendInput{
		Title:    "partial",
		Content:  "one ok, one fail",
		Channels: []string{"ok", "fail"},
	})
	if err != nil {
		t.Fatalf("send: %v", err)
	}
	if notification.Status != model.StatusPartial {
		t.Fatalf("status = %q, want partial", notification.Status)
	}
	if len(notification.Deliveries) != 2 {
		t.Fatalf("deliveries = %+v", notification.Deliveries)
	}

	byName := make(map[string]model.Delivery, len(notification.Deliveries))
	for _, delivery := range notification.Deliveries {
		byName[delivery.ChannelName] = delivery
	}
	if byName["ok"].Status != model.DeliveryStatusSuccess {
		t.Fatalf("ok delivery = %+v", byName["ok"])
	}
	if byName["fail"].Status != model.DeliveryStatusFailed || !strings.Contains(byName["fail"].Error, "503") {
		t.Fatalf("fail delivery = %+v", byName["fail"])
	}
	if !strings.Contains(string(byName["ok"].ChannelConfig), `"Authorization":"***"`) {
		t.Fatalf("webhook snapshot leaked headers: %s", byName["ok"].ChannelConfig)
	}

	stored, err := st.GetNotification(t.Context(), notification.ID)
	if err != nil {
		t.Fatalf("get stored notification: %v", err)
	}
	if stored.Status != model.StatusPartial || len(stored.Deliveries) != 2 {
		t.Fatalf("stored notification = %+v", stored)
	}
}

func TestSendLimitsConcurrentDeliveries(t *testing.T) {
	var active, maxActive atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		current := active.Add(1)
		defer active.Add(-1)
		for {
			observed := maxActive.Load()
			if current <= observed || maxActive.CompareAndSwap(observed, current) {
				break
			}
		}
		time.Sleep(50 * time.Millisecond)
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	svc, _ := newTestServiceWithLimit(t, 2*time.Second, 2)
	targets := make([]string, 6)
	for i := range targets {
		targets[i] = fmt.Sprintf("hook-%d", i)
		createTestChannel(t, svc, targets[i], webhookConfig(t, server.URL, nil))
	}

	notification, err := svc.Send(t.Context(), service.SendInput{
		Title:    "limited",
		Content:  "fan out",
		Channels: targets,
	})
	if err != nil {
		t.Fatalf("send: %v", err)
	}
	if notification.Status != model.StatusSuccess {
		t.Fatalf("status = %q, deliveries = %+v", notification.Status, notification.Deliveries)
	}
	if got := maxActive.Load(); got > 2 {
		t.Fatalf("max concurrent deliveries = %d, want <= 2", got)
	}
}

func TestSendRestrictsAllowedChannels(t *testing.T) {
	svc, _ := newTestService(t, 2*time.Second)

	createLog := func(name string) *model.Channel {
		t.Helper()
		created, err := svc.CreateChannel(t.Context(), service.ChannelInput{
			Name:   name,
			Type:   model.ChannelTypeLog,
			Config: json.RawMessage(`{"level":"info"}`),
		})
		if err != nil {
			t.Fatalf("create channel %s: %v", name, err)
		}
		return created
	}
	allowed := createLog("allowed")
	blocked := createLog("blocked")

	if _, err := svc.Send(t.Context(), service.SendInput{
		Title:           "forbidden",
		Content:         "explicit target",
		Channels:        []string{blocked.ID},
		AllowedChannels: []string{allowed.ID},
	}); !errors.Is(err, service.ErrChannelForbidden) {
		t.Fatalf("explicit forbidden channel error = %v, want ErrChannelForbidden", err)
	}

	notification, err := svc.Send(t.Context(), service.SendInput{
		Title:           "allowed",
		Content:         "explicit allowed channel",
		Channels:        []string{allowed.Name},
		AllowedChannels: []string{allowed.ID},
	})
	if err != nil {
		t.Fatalf("allowed channel: %v", err)
	}
	if len(notification.Deliveries) != 1 || notification.Deliveries[0].ChannelName != "allowed" {
		t.Fatalf("allowed deliveries = %+v, want only allowed", notification.Deliveries)
	}

	if _, err := svc.Send(t.Context(), service.SendInput{
		Title:           "none",
		Content:         "no allowed channels",
		Channels:        []string{allowed.ID},
		AllowedChannels: []string{"missing"},
	}); !errors.Is(err, service.ErrChannelForbidden) {
		t.Fatalf("explicit channel outside allowlist error = %v, want ErrChannelForbidden", err)
	}
}

func TestListSupportedChannels(t *testing.T) {
	svc, _ := newTestService(t, 2*time.Second)

	create := func(name string, enabled bool) *model.Channel {
		t.Helper()
		created, err := svc.CreateChannel(t.Context(), service.ChannelInput{
			Name:    name,
			Type:    model.ChannelTypeLog,
			Enabled: &enabled,
			Config:  json.RawMessage(`{"level":"info"}`),
		})
		if err != nil {
			t.Fatalf("create channel %s: %v", name, err)
		}
		return created
	}
	first := create("a-enabled", true)
	second := create("b-enabled", true)
	disabled := create("c-disabled", false)

	tests := []struct {
		name    string
		allowed []string
		want    string
	}{
		{name: "all enabled without allowlist", allowed: nil, want: "a-enabled,b-enabled"},
		{name: "allowlist by id", allowed: []string{first.ID}, want: "a-enabled"},
		{name: "allowlist by name", allowed: []string{second.Name}, want: "b-enabled"},
		{name: "disabled channel excluded", allowed: []string{disabled.ID}, want: ""},
		{name: "unknown allowlist entry excluded", allowed: []string{"missing"}, want: ""},
		{name: "blank allowlist entry ignored", allowed: []string{" "}, want: "a-enabled,b-enabled"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			channels, err := svc.ListSupportedChannels(t.Context(), tc.allowed)
			if err != nil {
				t.Fatalf("ListSupportedChannels() error = %v", err)
			}
			names := make([]string, 0, len(channels))
			for _, channel := range channels {
				names = append(names, channel.Name)
			}
			if got := strings.Join(names, ","); got != tc.want {
				t.Fatalf("supported channels = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestPurgeExpired(t *testing.T) {
	svc, _ := newTestService(t, 2*time.Second)
	createTestChannel(t, svc, "log", json.RawMessage(`{"level":"info"}`))

	if _, err := svc.Send(t.Context(), service.SendInput{
		Title:    "fresh",
		Content:  "must not be purged",
		Channels: []string{"log"},
	}); err != nil {
		t.Fatalf("send: %v", err)
	}

	removed, err := svc.PurgeExpired(t.Context(), 0)
	if err != nil || removed != 0 {
		t.Fatalf("PurgeExpired(0) = %d, %v; want 0, nil", removed, err)
	}

	removed, err = svc.PurgeExpired(t.Context(), time.Hour)
	if err != nil {
		t.Fatalf("PurgeExpired(1h) error = %v", err)
	}
	if removed != 0 {
		t.Fatalf("PurgeExpired(1h) removed = %d, want 0", removed)
	}

	_, total, err := svc.ListNotifications(t.Context(), model.NotificationFilter{})
	if err != nil || total != 1 {
		t.Fatalf("total = %d, err = %v; want 1", total, err)
	}
}

func TestSendIsIdempotent(t *testing.T) {
	svc, _ := newTestService(t, 2*time.Second)
	createTestChannel(t, svc, "log", json.RawMessage(`{"level":"info"}`))

	input := service.SendInput{
		Title:          "idempotent",
		Content:        "only once",
		Channels:       []string{"log"},
		IdempotencyKey: "deploy-1",
	}
	first, err := svc.Send(t.Context(), input)
	if err != nil {
		t.Fatalf("first send: %v", err)
	}
	second, err := svc.Send(t.Context(), input)
	if err != nil {
		t.Fatalf("second send: %v", err)
	}
	if first.ID != second.ID {
		t.Fatalf("ids differ: %q vs %q", first.ID, second.ID)
	}

	conflict := input
	conflict.Content = "a different payload"
	if _, err := svc.Send(t.Context(), conflict); !errors.Is(err, service.ErrIdempotencyConflict) {
		t.Fatalf("reused key error = %v, want ErrIdempotencyConflict", err)
	}

	_, total, err := svc.ListNotifications(t.Context(), model.NotificationFilter{})
	if err != nil {
		t.Fatalf("list notifications: %v", err)
	}
	if total != 1 {
		t.Fatalf("total = %d, want 1", total)
	}
}

func TestIdempotentReplayRespectsAllowedChannels(t *testing.T) {
	svc, _ := newTestService(t, 2*time.Second)
	createLog := func(name string) {
		t.Helper()
		if _, err := svc.CreateChannel(t.Context(), service.ChannelInput{
			Name: name, Type: model.ChannelTypeLog,
			Config: json.RawMessage(`{"level":"info"}`),
		}); err != nil {
			t.Fatalf("create channel %s: %v", name, err)
		}
	}
	createLog("allowed")
	createLog("blocked")

	replayInput := service.SendInput{
		Title:          "idempotent replay",
		Content:        "same payload",
		Channels:       []string{"blocked"},
		IdempotencyKey: "shared-key",
	}
	adminNotification, err := svc.Send(t.Context(), replayInput)
	if err != nil {
		t.Fatalf("admin send: %v", err)
	}

	restricted := replayInput
	restricted.AllowedChannels = []string{"allowed"}
	if _, err := svc.Send(t.Context(), restricted); !errors.Is(err, service.ErrChannelForbidden) {
		t.Fatalf("restricted replay error = %v, want ErrChannelForbidden", err)
	}

	allowedInput := service.SendInput{
		Title:           "allowed replay",
		Content:         "same payload",
		Channels:        []string{"allowed"},
		IdempotencyKey:  "allowed-key",
		AllowedChannels: []string{"allowed"},
	}
	first, err := svc.Send(t.Context(), allowedInput)
	if err != nil {
		t.Fatalf("first allowed send: %v", err)
	}
	second, err := svc.Send(t.Context(), allowedInput)
	if err != nil {
		t.Fatalf("allowed replay: %v", err)
	}
	if first.ID != second.ID {
		t.Fatalf("allowed replay IDs = %q / %q, want same", first.ID, second.ID)
	}
	if first.ID == adminNotification.ID {
		t.Fatal("unexpected notification identity reuse")
	}
	_, total, err := svc.ListNotifications(t.Context(), model.NotificationFilter{})
	if err != nil || total != 2 {
		t.Fatalf("notification total = %d, err = %v, want 2", total, err)
	}
}

func TestSendIdempotentConcurrent(t *testing.T) {
	svc, _ := newTestService(t, 2*time.Second)
	createTestChannel(t, svc, "log", json.RawMessage(`{"level":"info"}`))

	input := service.SendInput{
		Title:          "concurrent",
		Content:        "same key",
		Channels:       []string{"log"},
		IdempotencyKey: "concurrent-1",
	}

	const attempts = 8
	var wg sync.WaitGroup
	ids := make([]string, attempts)
	errs := make([]error, attempts)
	for i := 0; i < attempts; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			notification, err := svc.Send(context.Background(), input)
			if err != nil {
				errs[index] = err
				return
			}
			ids[index] = notification.ID
		}(i)
	}
	wg.Wait()

	for i, err := range errs {
		if err != nil {
			t.Fatalf("attempt %d error = %v", i, err)
		}
	}
	for i := 1; i < attempts; i++ {
		if ids[i] != ids[0] {
			t.Fatalf("attempt %d id = %q, want %q", i, ids[i], ids[0])
		}
	}

	_, total, err := svc.ListNotifications(context.Background(), model.NotificationFilter{})
	if err != nil {
		t.Fatalf("list notifications: %v", err)
	}
	if total != 1 {
		t.Fatalf("total = %d, want 1", total)
	}
}

func TestSendConcurrentIdempotencyConflict(t *testing.T) {
	svc, _ := newTestService(t, 2*time.Second)
	createTestChannel(t, svc, "log", json.RawMessage(`{"level":"info"}`))

	const attempts = 2
	var wg sync.WaitGroup
	errs := make([]error, attempts)
	for i := 0; i < attempts; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			_, errs[index] = svc.Send(context.Background(), service.SendInput{
				Title:          "conflict",
				Content:        fmt.Sprintf("payload %d", index),
				Channels:       []string{"log"},
				IdempotencyKey: "conflict-1",
			})
		}(i)
	}
	wg.Wait()

	successes, conflicts := 0, 0
	for _, err := range errs {
		switch {
		case err == nil:
			successes++
		case errors.Is(err, service.ErrIdempotencyConflict):
			conflicts++
		default:
			t.Fatalf("unexpected error: %v", err)
		}
	}
	if successes != 1 || conflicts != 1 {
		t.Fatalf("successes = %d, conflicts = %d, want 1/1", successes, conflicts)
	}

	_, total, err := svc.ListNotifications(context.Background(), model.NotificationFilter{})
	if err != nil {
		t.Fatalf("list notifications: %v", err)
	}
	if total != 1 {
		t.Fatalf("total = %d, want 1", total)
	}
}

func TestSendValidation(t *testing.T) {
	svc, _ := newTestService(t, 2*time.Second)
	createTestChannel(t, svc, "log", json.RawMessage(`{"level":"info"}`))

	disabled, err := svc.CreateChannel(t.Context(), service.ChannelInput{
		Name:    "disabled",
		Type:    model.ChannelTypeLog,
		Enabled: boolPtr(false),
		Config:  json.RawMessage(`{"level":"info"}`),
	})
	if err != nil {
		t.Fatalf("create disabled channel: %v", err)
	}

	tests := []struct {
		name    string
		input   service.SendInput
		wantErr error
	}{
		{
			name:    "missing title",
			input:   service.SendInput{Content: "content", Channels: []string{"log"}},
			wantErr: service.ErrInvalidInput,
		},
		{
			name:    "missing content",
			input:   service.SendInput{Title: "title", Channels: []string{"log"}},
			wantErr: service.ErrInvalidInput,
		},
		{
			name:    "invalid severity",
			input:   service.SendInput{Title: "title", Content: "content", Severity: "loud", Channels: []string{"log"}},
			wantErr: service.ErrInvalidInput,
		},
		{
			name:    "metadata is not an object",
			input:   service.SendInput{Title: "title", Content: "content", Metadata: json.RawMessage(`[1]`), Channels: []string{"log"}},
			wantErr: service.ErrInvalidInput,
		},
		{
			name:    "unknown channel",
			input:   service.SendInput{Title: "title", Content: "content", Channels: []string{"missing"}},
			wantErr: service.ErrChannelNotFound,
		},
		{
			name:    "disabled channel",
			input:   service.SendInput{Title: "title", Content: "content", Channels: []string{disabled.ID}},
			wantErr: service.ErrChannelUnavailable,
		},
		{
			name:    "empty idempotency key is ignored",
			input:   service.SendInput{Title: "title", Content: "content", Channels: []string{"log"}, IdempotencyKey: " "},
			wantErr: nil,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := svc.Send(t.Context(), tc.input)
			if tc.wantErr == nil {
				if err != nil {
					t.Fatalf("send: %v", err)
				}
				return
			}
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("error = %v, want %v", err, tc.wantErr)
			}
		})
	}
}

func TestSendRequiresChannels(t *testing.T) {
	svc, st := newTestService(t, 2*time.Second)
	createTestChannel(t, svc, "log", json.RawMessage(`{"level":"info"}`))

	for _, channels := range [][]string{nil, {}} {
		_, err := svc.Send(context.Background(), service.SendInput{
			Title:    "missing channels",
			Content:  "must not send",
			Channels: channels,
		})
		if !errors.Is(err, service.ErrInvalidInput) {
			t.Fatalf("channels=%v error = %v, want ErrInvalidInput", channels, err)
		}
	}
	_, total, err := st.ListNotifications(context.Background(), model.NotificationFilter{})
	if err != nil {
		t.Fatalf("ListNotifications() error = %v", err)
	}
	if total != 0 {
		t.Fatalf("notifications created without channels = %d, want 0", total)
	}
}

func TestSendDispatchTimeout(t *testing.T) {
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-time.After(500 * time.Millisecond):
			w.WriteHeader(http.StatusOK)
		case <-r.Context().Done():
		}
	}))
	defer slow.Close()

	svc, _ := newTestService(t, 50*time.Millisecond)
	createTestChannel(t, svc, "slow", webhookConfig(t, slow.URL, nil))

	notification, err := svc.Send(t.Context(), service.SendInput{
		Title:    "timeout",
		Content:  "dispatch must give up",
		Channels: []string{"slow"},
	})
	if err != nil {
		t.Fatalf("send: %v", err)
	}
	if notification.Status != model.StatusFailed {
		t.Fatalf("status = %q, want failed", notification.Status)
	}
	if len(notification.Deliveries) != 1 || notification.Deliveries[0].Status != model.DeliveryStatusFailed {
		t.Fatalf("deliveries = %+v", notification.Deliveries)
	}
}

func TestChannelValidationAndImmutableType(t *testing.T) {
	svc, _ := newTestService(t, 2*time.Second)

	if _, err := svc.CreateChannel(t.Context(), service.ChannelInput{
		Name:   "bad-config",
		Type:   model.ChannelTypeLog,
		Config: json.RawMessage(``),
	}); !errors.Is(err, service.ErrInvalidInput) {
		t.Fatalf("empty config error = %v", err)
	}

	if _, err := svc.CreateChannel(t.Context(), service.ChannelInput{
		Name: "bad-email",
		Type: model.ChannelTypeEmail,
		Config: json.RawMessage(`{
			"host":"smtp.example.com:587","port":587,
			"from":"a@example.com","to":["b@example.com"]
		}`),
	}); !errors.Is(err, service.ErrInvalidInput) {
		t.Fatalf("host:port error = %v", err)
	}

	created, err := svc.CreateChannel(t.Context(), service.ChannelInput{
		Name:   "log",
		Type:   model.ChannelTypeLog,
		Config: json.RawMessage(`{"level":"info"}`),
	})
	if err != nil {
		t.Fatalf("create log: %v", err)
	}

	webhookType := model.ChannelTypeWebhook
	if _, err := svc.UpdateChannel(t.Context(), created.ID, service.ChannelPatch{Type: &webhookType}); !errors.Is(err, service.ErrInvalidInput) {
		t.Fatalf("type change error = %v", err)
	}
}

func createTestChannel(t *testing.T, svc *service.Service, name string, config json.RawMessage) *model.Channel {
	t.Helper()
	kind := model.ChannelTypeWebhook
	if name == "log" {
		kind = model.ChannelTypeLog
	}
	created, err := svc.CreateChannel(t.Context(), service.ChannelInput{
		Name:   name,
		Type:   kind,
		Config: config,
	})
	if err != nil {
		t.Fatalf("create channel %s: %v", name, err)
	}
	return created
}

func boolPtr(value bool) *bool {
	return &value
}

func TestSendIdempotencyScopedByApplication(t *testing.T) {
	svc, _ := newTestService(t, 2*time.Second)
	ctx := t.Context()
	createTestChannel(t, svc, "log", json.RawMessage(`{"level":"info"}`))

	appA, err := svc.CreateApplication(ctx, service.ApplicationInput{Name: "A 应用"})
	if err != nil {
		t.Fatalf("CreateApplication(A): %v", err)
	}
	appB, err := svc.CreateApplication(ctx, service.ApplicationInput{Name: "B 应用"})
	if err != nil {
		t.Fatalf("CreateApplication(B): %v", err)
	}
	base := service.SendInput{
		Title:          "idempotent",
		Content:        "first payload",
		Channels:       []string{"log"},
		IdempotencyKey: "same-key",
	}
	inputA := base
	inputA.ApplicationID = appA.ID
	firstA, err := svc.Send(ctx, inputA)
	if err != nil {
		t.Fatalf("Send(A): %v", err)
	}
	inputB := base
	inputB.ApplicationID = appB.ID
	inputB.Content = "second payload"
	firstB, err := svc.Send(ctx, inputB)
	if err != nil {
		t.Fatalf("Send(B same key): %v", err)
	}
	if firstA.ID == firstB.ID {
		t.Fatalf("app A/B same idempotency key returned same notification %q", firstA.ID)
	}
	replayA, err := svc.Send(ctx, inputA)
	if err != nil {
		t.Fatalf("Send(A replay): %v", err)
	}
	if replayA.ID != firstA.ID {
		t.Fatalf("replay A ID = %q, want %q", replayA.ID, firstA.ID)
	}
	conflictA := inputA
	conflictA.Content = "different payload"
	if _, err := svc.Send(ctx, conflictA); !errors.Is(err, service.ErrIdempotencyConflict) {
		t.Fatalf("Send(A conflict) error = %v, want ErrIdempotencyConflict", err)
	}
	adminInput := base
	adminInput.Content = "admin payload"
	adminFirst, err := svc.Send(ctx, adminInput)
	if err != nil {
		t.Fatalf("Send(admin scope): %v", err)
	}
	if adminFirst.ID == firstA.ID || adminFirst.ID == firstB.ID {
		t.Fatalf("admin scope reused application notification id %q", adminFirst.ID)
	}
}
