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

	created, secret, err := svc.CreateSendKey(ctx, service.SendKeyInput{
		ApplicationID:   app.ID,
		Name:            " billing-system ",
		AllowedChannels: []string{" channel-a ", "channel-a", "channel-b"},
	})
	if err != nil {
		t.Fatalf("CreateSendKey() error = %v", err)
	}
	if created.ID == "" || created.Name != "billing-system" || created.ApplicationID != app.ID || created.ApplicationName != "支付系统" {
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
	if got := strings.Join(created.AllowedChannels, ","); got != "channel-a,channel-b" {
		t.Fatalf("AllowedChannels = %v, want normalized list", created.AllowedChannels)
	}
	encoded, err := json.Marshal(created)
	if err != nil {
		t.Fatalf("marshal send key: %v", err)
	}
	if strings.Contains(string(encoded), secret) || strings.Contains(string(encoded), wantHash) {
		t.Fatalf("marshaled send key leaked secret or hash: %s", encoded)
	}

	items, err := svc.ListSendKeys(ctx)
	if err != nil {
		t.Fatalf("ListSendKeys() error = %v", err)
	}
	if len(items) != 1 || items[0].ID != created.ID {
		t.Fatalf("ListSendKeys() = %+v", items)
	}

	found, err := svc.FindSendKeyByHash(ctx, wantHash)
	if err != nil {
		t.Fatalf("FindSendKeyByHash() error = %v", err)
	}
	if found.ID != created.ID || strings.Join(found.AllowedChannels, ",") != "channel-a,channel-b" {
		t.Fatalf("FindSendKeyByHash() = %+v", found)
	}

	if _, _, err := svc.CreateSendKey(ctx, service.SendKeyInput{ApplicationID: app.ID, Name: "billing-system"}); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("duplicate send key name error = %v, want store.ErrConflict", err)
	}
	for _, input := range []service.SendKeyInput{
		{ApplicationID: app.ID, Name: " "},
		{ApplicationID: app.ID, Name: "empty-channel", AllowedChannels: []string{""}},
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

func TestSendKeyExpiration(t *testing.T) {
	svc, st := newTestService(t, 2*time.Second)
	ctx := t.Context()
	now := time.Now().UTC()
	future := now.Add(time.Hour).Truncate(time.Microsecond)
	app, err := svc.CreateApplication(ctx, service.ApplicationInput{Name: "支付系统"})
	if err != nil {
		t.Fatalf("CreateApplication() error = %v", err)
	}

	created, _, err := svc.CreateSendKey(ctx, service.SendKeyInput{
		ApplicationID: app.ID,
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
	if _, _, err := svc.CreateSendKey(ctx, service.SendKeyInput{ApplicationID: app.ID, Name: "expired", ExpiresAt: &past}); !errors.Is(err, service.ErrInvalidInput) {
		t.Fatalf("CreateSendKey(past expiry) error = %v, want ErrInvalidInput", err)
	}

	secret := "expired-send-secret"
	sum := sha256.Sum256([]byte(secret))
	if err := st.CreateSendKey(ctx, &model.SendKey{
		ID:              "snd_expired",
		ApplicationID:   app.ID,
		Name:            "expired-seeded",
		KeyHash:         hex.EncodeToString(sum[:]),
		KeyHint:         "nh_send_…test",
		AllowedChannels: []string{},
		ExpiresAt:       &past,
		CreatedAt:       now,
	}); err != nil {
		t.Fatalf("seed expired send key: %v", err)
	}
	if _, err := svc.FindSendKeyByHash(ctx, hex.EncodeToString(sum[:])); !errors.Is(err, service.ErrSendKeyNotFound) {
		t.Fatalf("FindSendKeyByHash(expired) error = %v, want ErrSendKeyNotFound", err)
	}
}

func TestSendKeyRotationPreservesApplicationHistory(t *testing.T) {
	svc, _ := newTestService(t, 2*time.Second)
	ctx := t.Context()
	createTestChannel(t, svc, "log", json.RawMessage(`{"level":"info"}`))

	app, err := svc.CreateApplication(ctx, service.ApplicationInput{Name: "支付系统"})
	if err != nil {
		t.Fatalf("CreateApplication() error = %v", err)
	}
	firstKey, _, err := svc.CreateSendKey(ctx, service.SendKeyInput{
		ApplicationID:   app.ID,
		Name:            "primary-20261216",
		AllowedChannels: []string{"log"},
	})
	if err != nil {
		t.Fatalf("CreateSendKey(first) error = %v", err)
	}
	first, err := svc.Send(ctx, service.SendInput{
		Title:         "before rotation",
		Content:       "first",
		Channels:      []string{"log"},
		ApplicationID: firstKey.ApplicationID,
	})
	if err != nil {
		t.Fatalf("Send(first) error = %v", err)
	}
	if err := svc.DeleteSendKey(ctx, firstKey.ID); err != nil {
		t.Fatalf("DeleteSendKey(first) error = %v", err)
	}

	secondKey, _, err := svc.CreateSendKey(ctx, service.SendKeyInput{
		ApplicationID:   app.ID,
		Name:            "primary-rotated",
		AllowedChannels: []string{"log"},
	})
	if err != nil {
		t.Fatalf("CreateSendKey(second) error = %v", err)
	}
	second, err := svc.Send(ctx, service.SendInput{
		Title:         "after rotation",
		Content:       "second",
		Channels:      []string{"log"},
		ApplicationID: secondKey.ApplicationID,
	})
	if err != nil {
		t.Fatalf("Send(second) error = %v", err)
	}
	unattributed, err := svc.Send(ctx, service.SendInput{
		Title:    "admin send",
		Content:  "no application",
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
		if item.ApplicationID != app.ID || item.ApplicationName != "支付系统" {
			t.Fatalf("notification application = %q/%q", item.ApplicationID, item.ApplicationName)
		}
	}
}

func TestSendKeyUsageTracking(t *testing.T) {
	svc, st := newTestService(t, 2*time.Second)
	ctx := t.Context()

	app, err := svc.CreateApplication(ctx, service.ApplicationInput{Name: "支付系统"})
	if err != nil {
		t.Fatalf("CreateApplication() error = %v", err)
	}
	created, secret, err := svc.CreateSendKey(ctx, service.SendKeyInput{Name: "primary", ApplicationID: app.ID})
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
		ID: "snd_expired_usage", ApplicationID: app.ID, Name: "expired",
		KeyHash: hex.EncodeToString(expiredSum[:]), KeyHint: "nh_send_…test",
		AllowedChannels: []string{}, ExpiresAt: &past, CreatedAt: time.Now().UTC(),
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
