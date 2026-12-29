package service_test

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"notify-hub/internal/model"
	"notify-hub/internal/service"
	"notify-hub/internal/store"
)

func TestSendKeyLifecycleAndHashing(t *testing.T) {
	svc, _ := newTestService(t, 2*time.Second)
	ctx := t.Context()
	app, err := svc.CreateApplication(ctx, service.ApplicationInput{Name: "支付系统"})
	if err != nil {
		t.Fatalf("CreateApplication() error = %v", err)
	}
	channel := createTestChannel(t, svc, "log", json.RawMessage(`{"level":"info"}`))
	route := createTestRoute(t, svc, app.ID, "alerts", routeChannel(channel.ID, model.SeverityInfo))

	created, secret, err := svc.CreateSendKey(ctx, service.SendKeyInput{
		ApplicationID: app.ID,
		RouteID:       route.ID,
		Name:          " billing-system ",
	})
	if err != nil {
		t.Fatalf("CreateSendKey() error = %v", err)
	}
	if created.ID == "" || created.Name != "billing-system" || created.ApplicationID != app.ID ||
		created.ApplicationName != "支付系统" || created.RouteID != route.ID || created.RouteName != "alerts" {
		t.Fatalf("created send key = %+v", created)
	}
	if !strings.HasPrefix(secret, "nh_send_") || len(secret) < 32 {
		t.Fatalf("generated secret format unexpected: %q", secret)
	}
	sum := sha256.Sum256([]byte(secret))
	wantHash := hex.EncodeToString(sum[:])
	if created.KeyHash != wantHash {
		t.Fatalf("KeyHash = %q, want %q", created.KeyHash, wantHash)
	}
	if created.KeyHint == secret || strings.Contains(created.KeyHint, secret) || !strings.HasSuffix(secret, strings.TrimPrefix(created.KeyHint, "nh_send_…")) {
		t.Fatalf("KeyHint = %q does not identify suffix of secret", created.KeyHint)
	}
	encoded, err := json.Marshal(created)
	if err != nil {
		t.Fatalf("marshal send key: %v", err)
	}
	if strings.Contains(string(encoded), secret) || strings.Contains(string(encoded), wantHash) {
		t.Fatalf("marshaled send key leaked secret or hash: %s", encoded)
	}
	if strings.Contains(string(encoded), "allowed_channels") {
		t.Fatalf("marshaled send key still exposes allowed_channels: %s", encoded)
	}

	items, err := svc.ListSendKeys(ctx)
	if err != nil {
		t.Fatalf("ListSendKeys() error = %v", err)
	}
	if len(items) != 1 || items[0].ID != created.ID || items[0].RouteID != route.ID || items[0].RouteName != "alerts" {
		t.Fatalf("ListSendKeys() = %+v", items)
	}

	found, err := svc.FindSendKeyByHash(ctx, wantHash)
	if err != nil {
		t.Fatalf("FindSendKeyByHash() error = %v", err)
	}
	if found.ID != created.ID || found.RouteID != route.ID || found.RouteName != "alerts" {
		t.Fatalf("FindSendKeyByHash() = %+v", found)
	}

	if _, _, err := svc.CreateSendKey(ctx, service.SendKeyInput{
		ApplicationID: app.ID, RouteID: route.ID, Name: "billing-system",
	}); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("duplicate send key name error = %v, want store.ErrConflict", err)
	}
	for _, input := range []service.SendKeyInput{
		{ApplicationID: app.ID, RouteID: route.ID, Name: " "},
		{ApplicationID: app.ID, Name: "missing-route"},
		{ApplicationID: app.ID, RouteID: "  ", Name: "blank-route"},
		{ApplicationID: app.ID, RouteID: "missing-route", Name: "unknown-route"},
	} {
		if _, _, err := svc.CreateSendKey(ctx, input); !errors.Is(err, service.ErrInvalidInput) {
			t.Fatalf("CreateSendKey(%+v) error = %v, want ErrInvalidInput", input, err)
		}
	}

	if err := svc.DeleteSendKey(ctx, created.ID); err != nil {
		t.Fatalf("DeleteSendKey() error = %v", err)
	}
	if _, err := svc.FindSendKeyByHash(ctx, wantHash); !errors.Is(err, service.ErrSendKeyNotFound) {
		t.Fatalf("FindSendKeyByHash(deleted) error = %v, want ErrSendKeyNotFound", err)
	}
	if err := svc.DeleteSendKey(ctx, created.ID); !errors.Is(err, service.ErrSendKeyNotFound) {
		t.Fatalf("DeleteSendKey(deleted) error = %v, want ErrSendKeyNotFound", err)
	}
}

func TestSendKeyRouteOwnershipAndDisabledRouteBinding(t *testing.T) {
	svc, _ := newTestService(t, 2*time.Second)
	ctx := t.Context()
	channel := createTestChannel(t, svc, "log", json.RawMessage(`{"level":"info"}`))
	appA, err := svc.CreateApplication(ctx, service.ApplicationInput{Name: "A 应用"})
	if err != nil {
		t.Fatalf("CreateApplication(A): %v", err)
	}
	appB, err := svc.CreateApplication(ctx, service.ApplicationInput{Name: "B 应用"})
	if err != nil {
		t.Fatalf("CreateApplication(B): %v", err)
	}
	routeA := createTestRoute(t, svc, appA.ID, "alerts", routeChannel(channel.ID, model.SeverityInfo))
	routeA2 := createTestRoute(t, svc, appA.ID, "audit", routeChannel(channel.ID, model.SeverityWarning))
	routeB := createTestRoute(t, svc, appB.ID, "alerts", routeChannel(channel.ID, model.SeverityInfo))

	if _, _, err := svc.CreateSendKey(ctx, service.SendKeyInput{
		ApplicationID: appA.ID, RouteID: routeB.ID, Name: "cross-app",
	}); !errors.Is(err, service.ErrInvalidInput) {
		t.Fatalf("CreateSendKey(foreign route) error = %v, want ErrInvalidInput", err)
	}

	disabled := false
	if _, err := svc.UpdateRoute(ctx, routeA2.ID, service.RoutePatch{Enabled: &disabled}); err != nil {
		t.Fatalf("disable route: %v", err)
	}
	created, _, err := svc.CreateSendKey(ctx, service.SendKeyInput{
		ApplicationID: appA.ID, RouteID: routeA2.ID, Name: "bound-disabled-route",
	})
	if err != nil {
		t.Fatalf("CreateSendKey(disabled route) error = %v", err)
	}
	if created.RouteID != routeA2.ID || created.RouteName != "audit" {
		t.Fatalf("created key = %+v", created)
	}

	patched, err := svc.PatchSendKey(ctx, created.ID, routeA.ID)
	if err != nil {
		t.Fatalf("PatchSendKey() error = %v", err)
	}
	if patched.ID != created.ID || patched.ApplicationID != appA.ID || patched.RouteID != routeA.ID || patched.RouteName != "alerts" {
		t.Fatalf("patched key = %+v", patched)
	}
	for _, routeID := range []string{"", "   ", "missing-route", routeB.ID} {
		if _, err := svc.PatchSendKey(ctx, created.ID, routeID); !errors.Is(err, service.ErrInvalidInput) {
			t.Fatalf("PatchSendKey(route=%q) error = %v, want ErrInvalidInput", routeID, err)
		}
	}
	if _, err := svc.PatchSendKey(ctx, "missing-key", routeA.ID); !errors.Is(err, service.ErrSendKeyNotFound) {
		t.Fatalf("PatchSendKey(missing key) error = %v, want ErrSendKeyNotFound", err)
	}
	items, err := svc.ListSendKeys(ctx)
	if err != nil || len(items) != 1 || items[0].RouteID != routeA.ID || items[0].RouteName != "alerts" {
		t.Fatalf("ListSendKeys(after failed patches) = %+v, %v", items, err)
	}
}

func TestGetSendKeyContext(t *testing.T) {
	svc, _ := newTestService(t, 2*time.Second)
	ctx := t.Context()
	enabled := true
	disabled := false
	create := func(name string, on *bool) *model.Channel {
		t.Helper()
		ch, err := svc.CreateChannel(ctx, service.ChannelInput{
			Name: name, Type: model.ChannelTypeLog, Enabled: on, Config: json.RawMessage(`{"level":"info"}`),
		})
		if err != nil {
			t.Fatalf("CreateChannel(%s): %v", name, err)
		}
		return ch
	}
	activeChannel := create("active", &enabled)
	offChannel := create("off", &disabled)
	app, err := svc.CreateApplication(ctx, service.ApplicationInput{Name: "支付系统"})
	if err != nil {
		t.Fatalf("CreateApplication(): %v", err)
	}
	other, err := svc.CreateApplication(ctx, service.ApplicationInput{Name: "其他"})
	if err != nil {
		t.Fatalf("CreateApplication(other): %v", err)
	}
	route := createTestRoute(t, svc, app.ID, "alerts",
		routeChannel(activeChannel.ID, model.SeverityWarning),
		routeChannel(offChannel.ID, model.SeverityInfo),
	)
	foreign := createTestRoute(t, svc, other.ID, "foreign", routeChannel(activeChannel.ID, model.SeverityInfo))
	disabledRoute := createTestRoute(t, svc, app.ID, "disabled-route", routeChannel(activeChannel.ID, model.SeverityInfo))
	if _, err := svc.UpdateRoute(ctx, disabledRoute.ID, service.RoutePatch{Enabled: &disabled}); err != nil {
		t.Fatalf("disable route: %v", err)
	}
	created, _, err := svc.CreateSendKey(ctx, service.SendKeyInput{
		ApplicationID: app.ID, RouteID: route.ID, Name: "context-key",
	})
	if err != nil {
		t.Fatalf("CreateSendKey(): %v", err)
	}

	info, err := svc.GetSendKeyContext(ctx, created)
	if err != nil {
		t.Fatalf("GetSendKeyContext() error = %v", err)
	}
	if info.KeyID != created.ID || info.KeyName != "context-key" || info.KeyHint != created.KeyHint ||
		info.ApplicationID != app.ID || info.ApplicationName != "支付系统" ||
		info.RouteID != route.ID || info.RouteName != "alerts" || !info.RouteEnabled {
		t.Fatalf("GetSendKeyContext() = %+v", info)
	}
	if len(info.Channels) != 1 || info.Channels[0].ChannelID != activeChannel.ID ||
		info.Channels[0].MinSeverity != model.SeverityWarning || !info.Channels[0].ChannelEnabled {
		t.Fatalf("GetSendKeyContext() channels = %+v", info.Channels)
	}

	disabledKey := *created
	disabledKey.ID = "disabled-key"
	disabledKey.RouteID = disabledRoute.ID
	disabledKey.RouteName = disabledRoute.Name
	info, err = svc.GetSendKeyContext(ctx, &disabledKey)
	if err != nil {
		t.Fatalf("GetSendKeyContext(disabled route) error = %v", err)
	}
	if info.RouteID != disabledRoute.ID || info.RouteName != "disabled-route" || info.RouteEnabled || info.Channels == nil || len(info.Channels) != 0 {
		t.Fatalf("GetSendKeyContext(disabled route) = %+v", info)
	}

	unbound := *created
	unbound.RouteID = ""
	unbound.RouteName = ""
	info, err = svc.GetSendKeyContext(ctx, &unbound)
	if err != nil {
		t.Fatalf("GetSendKeyContext(unbound) error = %v", err)
	}
	if info.RouteID != "" || info.RouteName != "" || info.RouteEnabled || info.Channels == nil || len(info.Channels) != 0 {
		t.Fatalf("GetSendKeyContext(unbound) = %+v", info)
	}

	missing := *created
	missing.RouteID = "missing"
	info, err = svc.GetSendKeyContext(ctx, &missing)
	if err != nil {
		t.Fatalf("GetSendKeyContext(missing) error = %v", err)
	}
	if info.RouteID != "missing" || info.RouteName != "" || info.RouteEnabled || info.Channels == nil || len(info.Channels) != 0 {
		t.Fatalf("GetSendKeyContext(missing) = %+v", info)
	}

	foreignKey := *created
	foreignKey.RouteID = foreign.ID
	info, err = svc.GetSendKeyContext(ctx, &foreignKey)
	if err != nil {
		t.Fatalf("GetSendKeyContext(foreign) error = %v", err)
	}
	if info.RouteID != foreign.ID || info.RouteName != "" || info.RouteEnabled || info.Channels == nil || len(info.Channels) != 0 {
		t.Fatalf("GetSendKeyContext(foreign) = %+v", info)
	}

	if _, err := svc.GetSendKeyContext(ctx, nil); !errors.Is(err, service.ErrInvalidInput) {
		t.Fatalf("GetSendKeyContext(nil) error = %v, want ErrInvalidInput", err)
	}
}

func TestSendKeyExpiration(t *testing.T) {
	svc, st := newTestService(t, 2*time.Second)
	ctx := t.Context()
	now := time.Now().UTC()
	future := now.Add(time.Hour).Truncate(time.Microsecond)
	app, err := svc.CreateApplication(ctx, service.ApplicationInput{Name: "支付系统"})
	if err != nil {
		t.Fatalf("CreateApplication() error = %v", err)
	}
	channel := createTestChannel(t, svc, "log", json.RawMessage(`{"level":"info"}`))
	route := createTestRoute(t, svc, app.ID, "alerts", routeChannel(channel.ID, model.SeverityInfo))

	created, _, err := svc.CreateSendKey(ctx, service.SendKeyInput{
		ApplicationID: app.ID,
		RouteID:       route.ID,
		Name:          "expiring",
		ExpiresAt:     &future,
	})
	if err != nil {
		t.Fatalf("CreateSendKey(expiring) error = %v", err)
	}
	if created.ExpiresAt == nil || !created.ExpiresAt.Equal(future) {
		t.Fatalf("ExpiresAt = %v, want %v", created.ExpiresAt, future)
	}
	items, err := svc.ListSendKeys(ctx)
	if err != nil || len(items) != 1 || items[0].ExpiresAt == nil || !items[0].ExpiresAt.Equal(future) {
		t.Fatalf("ListSendKeys() = %+v, err = %v", items, err)
	}

	past := now.Add(-time.Minute)
	if _, _, err := svc.CreateSendKey(ctx, service.SendKeyInput{
		ApplicationID: app.ID, RouteID: route.ID, Name: "expired", ExpiresAt: &past,
	}); !errors.Is(err, service.ErrInvalidInput) {
		t.Fatalf("CreateSendKey(past expiry) error = %v, want ErrInvalidInput", err)
	}

	secret := "expired-send-secret"
	sum := sha256.Sum256([]byte(secret))
	if err := st.CreateSendKey(ctx, &model.SendKey{
		ID:            "snd_expired",
		ApplicationID: app.ID,
		RouteID:       route.ID,
		Name:          "expired-seeded",
		KeyHash:       hex.EncodeToString(sum[:]),
		KeyHint:       "nh_send_…test",
		ExpiresAt:     &past,
		CreatedAt:     now,
	}); err != nil {
		t.Fatalf("seed expired send key: %v", err)
	}
	if _, err := svc.FindSendKeyByHash(ctx, hex.EncodeToString(sum[:])); !errors.Is(err, service.ErrSendKeyNotFound) {
		t.Fatalf("FindSendKeyByHash(expired) error = %v, want ErrSendKeyNotFound", err)
	}
}

func TestSendKeyRotationPreservesRouteHistory(t *testing.T) {
	svc, _ := newTestService(t, 2*time.Second)
	ctx := t.Context()
	channel := createTestChannel(t, svc, "log", json.RawMessage(`{"level":"info"}`))

	app, err := svc.CreateApplication(ctx, service.ApplicationInput{Name: "支付系统"})
	if err != nil {
		t.Fatalf("CreateApplication() error = %v", err)
	}
	route := createTestRoute(t, svc, app.ID, "alerts", routeChannel(channel.ID, model.SeverityInfo))
	firstKey, _, err := svc.CreateSendKey(ctx, service.SendKeyInput{
		ApplicationID: app.ID,
		RouteID:       route.ID,
		Name:          "primary-20261216",
	})
	if err != nil {
		t.Fatalf("CreateSendKey(first) error = %v", err)
	}
	first, err := svc.SendViaRoute(ctx, service.RouteSendInput{
		Title:         "before rotation",
		Content:       "first",
		Severity:      model.SeverityInfo,
		ApplicationID: firstKey.ApplicationID,
		RouteID:       firstKey.RouteID,
	})
	if err != nil {
		t.Fatalf("Send(first) error = %v", err)
	}
	if err := svc.DeleteSendKey(ctx, firstKey.ID); err != nil {
		t.Fatalf("DeleteSendKey(first) error = %v", err)
	}

	secondKey, _, err := svc.CreateSendKey(ctx, service.SendKeyInput{
		ApplicationID: app.ID,
		RouteID:       route.ID,
		Name:          "primary-rotated",
	})
	if err != nil {
		t.Fatalf("CreateSendKey(second) error = %v", err)
	}
	second, err := svc.SendViaRoute(ctx, service.RouteSendInput{
		Title:         "after rotation",
		Content:       "second",
		Severity:      model.SeverityInfo,
		ApplicationID: secondKey.ApplicationID,
		RouteID:       secondKey.RouteID,
	})
	if err != nil {
		t.Fatalf("Send(second) error = %v", err)
	}
	unattributed, err := svc.Send(ctx, service.SendInput{
		Title:    "admin send",
		Content:  "no application",
		Severity: model.SeverityInfo,
		Channels: []string{"log"},
	})
	if err != nil {
		t.Fatalf("Send(unattributed) error = %v", err)
	}

	items, total, err := svc.ListNotifications(ctx, model.NotificationFilter{ApplicationID: app.ID})
	if err != nil {
		t.Fatalf("ListNotifications(app) error = %v", err)
	}
	if total != 2 || len(items) != 2 {
		t.Fatalf("ListNotifications(app) total=%d items=%+v, want 2", total, items)
	}
	ids := map[string]bool{items[0].ID: true, items[1].ID: true}
	if !ids[first.ID] || !ids[second.ID] || ids[unattributed.ID] {
		t.Fatalf("application notifications ids = %+v, want first+second only", ids)
	}
	for _, item := range items {
		if item.ApplicationID != app.ID || item.ApplicationName != "支付系统" ||
			item.RouteID != route.ID || item.RouteName != "alerts" {
			t.Fatalf("notification application/route = %q/%q/%q/%q", item.ApplicationID, item.ApplicationName, item.RouteID, item.RouteName)
		}
	}
	routeItems, routeTotal, err := svc.ListNotifications(ctx, model.NotificationFilter{RouteID: route.ID})
	if err != nil || routeTotal != 2 || len(routeItems) != 2 {
		t.Fatalf("ListNotifications(route) total=%d items=%+v err=%v", routeTotal, routeItems, err)
	}
}

func TestSendKeyUsageTracking(t *testing.T) {
	svc, st := newTestService(t, 2*time.Second)
	ctx := t.Context()

	app, err := svc.CreateApplication(ctx, service.ApplicationInput{Name: "支付系统"})
	if err != nil {
		t.Fatalf("CreateApplication() error = %v", err)
	}
	channel := createTestChannel(t, svc, "log", json.RawMessage(`{"level":"info"}`))
	route := createTestRoute(t, svc, app.ID, "alerts", routeChannel(channel.ID, model.SeverityInfo))
	created, secret, err := svc.CreateSendKey(ctx, service.SendKeyInput{
		ApplicationID: app.ID, RouteID: route.ID, Name: "primary",
	})
	if err != nil {
		t.Fatalf("CreateSendKey() error = %v", err)
	}
	sum := sha256.Sum256([]byte(secret))
	hash := hex.EncodeToString(sum[:])
	if _, err := svc.FindSendKeyByHash(ctx, hash); err != nil {
		t.Fatalf("FindSendKeyByHash(first) error = %v", err)
	}
	if _, err := svc.FindSendKeyByHash(ctx, hash); err != nil {
		t.Fatalf("FindSendKeyByHash(second) error = %v", err)
	}
	if _, err := svc.FindSendKeyByHash(ctx, "missing-hash"); !errors.Is(err, service.ErrSendKeyNotFound) {
		t.Fatalf("FindSendKeyByHash(missing) error = %v, want ErrSendKeyNotFound", err)
	}
	past := time.Now().UTC().Add(-time.Hour)
	expiredSecret := "expired-usage-secret"
	expiredSum := sha256.Sum256([]byte(expiredSecret))
	if err := st.CreateSendKey(ctx, &model.SendKey{
		ID: "snd_expired_usage", ApplicationID: app.ID, RouteID: route.ID, Name: "expired",
		KeyHash: hex.EncodeToString(expiredSum[:]), KeyHint: "nh_send_…test",
		ExpiresAt: &past, CreatedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatalf("seed expired key: %v", err)
	}
	if _, err := svc.FindSendKeyByHash(ctx, hex.EncodeToString(expiredSum[:])); !errors.Is(err, service.ErrSendKeyNotFound) {
		t.Fatalf("FindSendKeyByHash(expired) error = %v, want ErrSendKeyNotFound", err)
	}
	items, err := svc.ListSendKeys(ctx)
	if err != nil {
		t.Fatalf("ListSendKeys() error = %v", err)
	}
	byID := make(map[string]model.SendKey, len(items))
	for _, item := range items {
		byID[item.ID] = item
	}
	used := byID[created.ID]
	if used.UseCount != 2 || used.LastUsedAt == nil {
		t.Fatalf("used key = %+v, want use_count=2 and last_used_at set", used)
	}
	expired := byID["snd_expired_usage"]
	if expired.UseCount != 0 || expired.LastUsedAt != nil {
		t.Fatalf("expired key = %+v, want no usage recorded", expired)
	}
}
