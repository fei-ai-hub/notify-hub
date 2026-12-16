package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"notify-hub/internal/model"
	"notify-hub/internal/secure"
)

var testStoreKey = []byte("0123456789abcdef0123456789abcdef")

func newTestStore(t *testing.T) *SQLiteStore {
	t.Helper()
	st, err := Open(context.Background(), filepath.Join(t.TempDir(), "notify.db"), testStoreKey)
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	t.Cleanup(func() {
		if err := st.Close(); err != nil {
			t.Errorf("Close() error = %v", err)
		}
	})
	return st
}

func TestChannelLifecycle(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Microsecond)

	created := &model.Channel{
		ID:        "ch_1",
		Name:      "ops",
		Type:      model.ChannelTypeLog,
		Enabled:   true,
		Config:    json.RawMessage(`{"level":"info"}`),
		CreatedAt: now,
		UpdatedAt: now,
	}
	if err := st.CreateChannel(ctx, created); err != nil {
		t.Fatalf("CreateChannel() error = %v", err)
	}

	if _, err := st.GetChannel(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetChannel(missing) error = %v, want ErrNotFound", err)
	}

	got, err := st.GetChannelByName(ctx, "ops")
	if err != nil {
		t.Fatalf("GetChannelByName() error = %v", err)
	}
	if got.ID != "ch_1" || !got.Enabled || got.Type != model.ChannelTypeLog {
		t.Fatalf("unexpected channel: %+v", got)
	}

	duplicate := *created
	duplicate.ID = "ch_2"
	if err := st.CreateChannel(ctx, &duplicate); !errors.Is(err, ErrConflict) {
		t.Fatalf("CreateChannel(duplicate) error = %v, want ErrConflict", err)
	}

	created.Enabled = false
	created.UpdatedAt = now.Add(time.Minute)
	if err := st.UpdateChannel(ctx, created); err != nil {
		t.Fatalf("UpdateChannel() error = %v", err)
	}
	got, err = st.GetChannel(ctx, "ch_1")
	if err != nil {
		t.Fatalf("GetChannel() error = %v", err)
	}
	if got.Enabled {
		t.Fatal("channel should be disabled")
	}

	channels, err := st.ListChannels(ctx)
	if err != nil {
		t.Fatalf("ListChannels() error = %v", err)
	}
	if len(channels) != 1 {
		t.Fatalf("ListChannels() len = %d, want 1", len(channels))
	}

	if err := st.DeleteChannel(ctx, "ch_1"); err != nil {
		t.Fatalf("DeleteChannel() error = %v", err)
	}
	if err := st.DeleteChannel(ctx, "ch_1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("DeleteChannel() error = %v, want ErrNotFound", err)
	}
}

func TestChannelConfigEncryptedAtRest(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Microsecond)
	config := json.RawMessage(`{"host":"smtp.example.com","username":"notify","password":"super-secret-password"}`)

	created := &model.Channel{
		ID:        "ch_secret",
		Name:      "mail",
		Type:      model.ChannelTypeEmail,
		Enabled:   true,
		Config:    config,
		CreatedAt: now,
		UpdatedAt: now,
	}
	if err := st.CreateChannel(ctx, created); err != nil {
		t.Fatalf("CreateChannel() error = %v", err)
	}

	var rawConfig string
	if err := st.db.QueryRowContext(ctx, `SELECT config FROM channels WHERE id = ?`, created.ID).Scan(&rawConfig); err != nil {
		t.Fatalf("read raw channel config: %v", err)
	}
	if !secure.IsEncrypted(rawConfig) {
		t.Fatalf("raw channel config is not encrypted: %q", rawConfig)
	}
	if strings.Contains(rawConfig, "super-secret-password") || strings.Contains(rawConfig, "smtp.example.com") {
		t.Fatalf("raw channel config leaked plaintext: %q", rawConfig)
	}

	got, err := st.GetChannel(ctx, created.ID)
	if err != nil {
		t.Fatalf("GetChannel() error = %v", err)
	}
	if string(got.Config) != string(config) {
		t.Fatalf("decrypted config = %s, want %s", got.Config, config)
	}

	updatedConfig := json.RawMessage(`{"host":"smtp.example.com","username":"notify","password":"new-secret-password"}`)
	got.Config = updatedConfig
	got.UpdatedAt = now.Add(time.Minute)
	if err := st.UpdateChannel(ctx, got); err != nil {
		t.Fatalf("UpdateChannel() error = %v", err)
	}
	if err := st.db.QueryRowContext(ctx, `SELECT config FROM channels WHERE id = ?`, created.ID).Scan(&rawConfig); err != nil {
		t.Fatalf("read updated raw channel config: %v", err)
	}
	if !secure.IsEncrypted(rawConfig) || strings.Contains(rawConfig, "new-secret-password") {
		t.Fatalf("updated raw channel config is not encrypted: %q", rawConfig)
	}
	got, err = st.GetChannel(ctx, created.ID)
	if err != nil {
		t.Fatalf("GetChannel() after update error = %v", err)
	}
	if string(got.Config) != string(updatedConfig) {
		t.Fatalf("updated decrypted config = %s, want %s", got.Config, updatedConfig)
	}
}

func TestSenderConfigEncryptedAtRest(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Microsecond)
	config := json.RawMessage(`{"host":"smtp.163.com","username":"notify","password":"sender-secret"}`)
	sender := &model.Sender{
		ID:        "snd_secret",
		Name:      "163 sender",
		Config:    config,
		CreatedAt: now,
		UpdatedAt: now,
	}
	if err := st.CreateSender(ctx, sender); err != nil {
		t.Fatalf("CreateSender() error = %v", err)
	}
	var rawConfig string
	if err := st.db.QueryRowContext(ctx, `SELECT config FROM senders WHERE id = ?`, sender.ID).Scan(&rawConfig); err != nil {
		t.Fatalf("read raw sender config: %v", err)
	}
	if !secure.IsEncrypted(rawConfig) || strings.Contains(rawConfig, "sender-secret") || strings.Contains(rawConfig, "smtp.163.com") {
		t.Fatalf("raw sender config is not encrypted: %q", rawConfig)
	}
	got, err := st.GetSender(ctx, sender.ID)
	if err != nil {
		t.Fatalf("GetSender() error = %v", err)
	}
	if string(got.Config) != string(config) {
		t.Fatalf("decrypted sender config = %s, want %s", got.Config, config)
	}
}

func TestChannelConfigEncryptionRequiresMatchingKey(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "key-check.db")
	keyA := []byte("0123456789abcdef0123456789abcdef")
	keyB := []byte("fedcba9876543210fedcba9876543210")

	st, err := Open(ctx, path, keyA)
	if err != nil {
		t.Fatalf("Open(keyA) error = %v", err)
	}
	now := time.Now().UTC()
	if err := st.CreateChannel(ctx, &model.Channel{
		ID: "ch_key", Name: "log", Type: model.ChannelTypeLog, Enabled: true,
		Config: json.RawMessage(`{"level":"info"}`), CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("CreateChannel() error = %v", err)
	}
	if err := st.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}

	bad, err := Open(ctx, path, keyB)
	if err == nil {
		bad.Close()
		t.Fatal("Open() with wrong encryption key succeeded")
	}
	if !strings.Contains(err.Error(), "NOTIFY_SECRET_KEY") {
		t.Fatalf("Open() wrong key error = %v, want NOTIFY_SECRET_KEY hint", err)
	}
}

func TestLegacyPlaintextSenderConfigEncryptedOnOpen(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "legacy-sender.db")
	key := []byte("0123456789abcdef0123456789abcdef")
	plaintext := `{"host":"smtp.legacy.example","password":"plaintext-sender-secret"}`

	st, err := Open(ctx, path, key)
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	now := formatTimestamp(time.Now().UTC())
	if _, err := st.db.ExecContext(ctx, `
		INSERT INTO senders (id, name, config, created_at, updated_at)
		VALUES ('snd_legacy', 'legacy', ?, ?, ?)`, plaintext, now, now); err != nil {
		t.Fatalf("insert legacy plaintext sender: %v", err)
	}
	if err := st.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}

	st, err = Open(ctx, path, key)
	if err != nil {
		t.Fatalf("Open() migration error = %v", err)
	}
	defer st.Close()
	var raw string
	if err := st.db.QueryRowContext(ctx, `SELECT config FROM senders WHERE id = 'snd_legacy'`).Scan(&raw); err != nil {
		t.Fatalf("read migrated sender config: %v", err)
	}
	if !secure.IsEncrypted(raw) || strings.Contains(raw, "plaintext-sender-secret") {
		t.Fatalf("legacy sender config was not encrypted: %q", raw)
	}
	sender, err := st.GetSender(ctx, "snd_legacy")
	if err != nil {
		t.Fatalf("GetSender() error = %v", err)
	}
	if string(sender.Config) != plaintext {
		t.Fatalf("decrypted sender config = %s, want %s", sender.Config, plaintext)
	}
}

func TestSenderConfigEncryptionRequiresMatchingKey(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "sender-key-check.db")
	keyA := []byte("0123456789abcdef0123456789abcdef")
	keyB := []byte("fedcba9876543210fedcba9876543210")

	st, err := Open(ctx, path, keyA)
	if err != nil {
		t.Fatalf("Open(keyA) error = %v", err)
	}
	now := time.Now().UTC()
	if err := st.CreateSender(ctx, &model.Sender{
		ID: "snd_key", Name: "mail", Config: json.RawMessage(`{"host":"smtp.example.com"}`),
		CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("CreateSender() error = %v", err)
	}
	if err := st.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}

	bad, err := Open(ctx, path, keyB)
	if err == nil {
		bad.Close()
		t.Fatal("Open() with wrong encryption key succeeded with sender configs present")
	}
	if !strings.Contains(err.Error(), "NOTIFY_SECRET_KEY") {
		t.Fatalf("Open() wrong key error = %v, want NOTIFY_SECRET_KEY hint", err)
	}
}

func TestDeleteChannelCascadesAssociatedNotifications(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Microsecond)

	for _, ch := range []*model.Channel{
		{ID: "ch_a", Name: "channel-a", Type: model.ChannelTypeLog, Enabled: true, Config: json.RawMessage(`{"level":"info"}`)},
		{ID: "ch_b", Name: "channel-b", Type: model.ChannelTypeLog, Enabled: true, Config: json.RawMessage(`{"level":"info"}`)},
	} {
		ch.CreatedAt = now
		ch.UpdatedAt = now
		if err := st.CreateChannel(ctx, ch); err != nil {
			t.Fatalf("CreateChannel(%s) error = %v", ch.ID, err)
		}
	}

	createNotification := func(id string, channelIDs ...string) {
		t.Helper()
		notification := &model.Notification{
			ID: id, Title: id, Content: "body", Severity: model.SeverityInfo,
			Metadata: json.RawMessage(`{}`), Status: model.StatusProcessing, CreatedAt: now,
		}
		deliveries := make([]model.Delivery, len(channelIDs))
		for i, channelID := range channelIDs {
			deliveries[i] = model.Delivery{
				ID:             id + "_dlv_" + channelID,
				NotificationID: id,
				ChannelID:      channelID,
				ChannelName:    channelID,
				ChannelType:    model.ChannelTypeLog,
				Status:         model.DeliveryStatusPending,
				CreatedAt:      now,
			}
		}
		if err := st.CreateNotification(ctx, notification, deliveries); err != nil {
			t.Fatalf("CreateNotification(%s) error = %v", id, err)
		}
	}
	createNotification("ntf_ab", "ch_a", "ch_b")
	createNotification("ntf_a", "ch_a")
	createNotification("ntf_b", "ch_b")

	if err := st.DeleteChannel(ctx, "ch_a"); err != nil {
		t.Fatalf("DeleteChannel(ch_a) error = %v", err)
	}
	if _, err := st.GetChannel(ctx, "ch_a"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetChannel(ch_a) error = %v, want ErrNotFound", err)
	}
	if _, err := st.GetChannel(ctx, "ch_b"); err != nil {
		t.Fatalf("GetChannel(ch_b) error = %v, want surviving channel", err)
	}
	for _, id := range []string{"ntf_ab", "ntf_a"} {
		if _, err := st.GetNotification(ctx, id); !errors.Is(err, ErrNotFound) {
			t.Fatalf("GetNotification(%s) error = %v, want ErrNotFound", id, err)
		}
	}
	if _, err := st.GetNotification(ctx, "ntf_b"); err != nil {
		t.Fatalf("GetNotification(ntf_b) error = %v, want unrelated notification kept", err)
	}

	var deliveries int
	if err := st.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM deliveries WHERE notification_id IN ('ntf_ab', 'ntf_a')`).Scan(&deliveries); err != nil {
		t.Fatalf("count deleted deliveries: %v", err)
	}
	if deliveries != 0 {
		t.Fatalf("deleted notifications left %d delivery rows", deliveries)
	}
	if err := st.DeleteChannel(ctx, "ch_a"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second DeleteChannel(ch_a) error = %v, want ErrNotFound", err)
	}
}

func TestNotificationLifecycle(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Microsecond)

	notification := &model.Notification{
		ID:        "ntf_1",
		Title:     "deploy finished",
		Content:   "v0.6.0 is live",
		Severity:  model.SeverityWarning,
		Metadata:  json.RawMessage(`{"env":"prod"}`),
		Status:    model.StatusProcessing,
		CreatedAt: now,
	}
	deliveries := []model.Delivery{
		{
			ID:             "dlv_1",
			NotificationID: "ntf_1",
			ChannelID:      "ch_1",
			ChannelName:    "ops",
			ChannelType:    model.ChannelTypeLog,
			Status:         model.DeliveryStatusPending,
			CreatedAt:      now,
		},
		{
			ID:             "dlv_2",
			NotificationID: "ntf_1",
			ChannelID:      "ch_2",
			ChannelName:    "mail",
			ChannelType:    model.ChannelTypeEmail,
			Status:         model.DeliveryStatusPending,
			CreatedAt:      now,
		},
	}
	if err := st.CreateNotification(ctx, notification, deliveries); err != nil {
		t.Fatalf("CreateNotification() error = %v", err)
	}

	finishedAt := now.Add(time.Second)
	if err := st.UpdateDeliveryResult(ctx, "dlv_1", model.DeliveryStatusSuccess, "", finishedAt); err != nil {
		t.Fatalf("UpdateDeliveryResult() error = %v", err)
	}
	if err := st.UpdateDeliveryResult(ctx, "dlv_2", model.DeliveryStatusFailed, "boom", finishedAt); err != nil {
		t.Fatalf("UpdateDeliveryResult() error = %v", err)
	}
	if err := st.UpdateNotificationResult(ctx, "ntf_1", model.StatusPartial, finishedAt); err != nil {
		t.Fatalf("UpdateNotificationResult() error = %v", err)
	}

	got, err := st.GetNotification(ctx, "ntf_1")
	if err != nil {
		t.Fatalf("GetNotification() error = %v", err)
	}
	if got.Status != model.StatusPartial {
		t.Fatalf("status = %q, want partial", got.Status)
	}
	if got.FinishedAt == nil || !got.FinishedAt.Equal(finishedAt) {
		t.Fatalf("finished_at = %v, want %v", got.FinishedAt, finishedAt)
	}
	if len(got.Deliveries) != 2 {
		t.Fatalf("deliveries len = %d, want 2", len(got.Deliveries))
	}
	if got.Deliveries[1].Error != "boom" {
		t.Fatalf("delivery error = %q, want boom", got.Deliveries[1].Error)
	}

	items, total, err := st.ListNotifications(ctx, model.NotificationFilter{
		Status: model.StatusPartial,
		Limit:  10,
	})
	if err != nil {
		t.Fatalf("ListNotifications() error = %v", err)
	}
	if total != 1 || len(items) != 1 {
		t.Fatalf("total = %d, items = %d, want 1/1", total, len(items))
	}

	_, total, err = st.ListNotifications(ctx, model.NotificationFilter{
		Severity: model.SeverityInfo,
		Limit:    10,
	})
	if err != nil {
		t.Fatalf("ListNotifications(severity) error = %v", err)
	}
	if total != 0 {
		t.Fatalf("total = %d, want 0", total)
	}

	if _, err := st.GetNotification(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetNotification(missing) error = %v, want ErrNotFound", err)
	}
}

func TestNotificationApplicationAttributionAndFilter(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Microsecond)

	for _, app := range []*model.Application{
		{ID: "app_a", Name: "A 应用", CreatedAt: now, UpdatedAt: now},
		{ID: "app_b", Name: "B 应用", CreatedAt: now, UpdatedAt: now},
	} {
		if err := st.CreateApplication(ctx, app); err != nil {
			t.Fatalf("CreateApplication(%s) error = %v", app.ID, err)
		}
	}

	insert := func(id, appID string) {
		t.Helper()
		notification := &model.Notification{
			ID:            id,
			Title:         id,
			Content:       "body",
			Severity:      model.SeverityInfo,
			Metadata:      json.RawMessage(`{}`),
			Status:        model.StatusSuccess,
			ApplicationID: appID,
			CreatedAt:     now,
		}
		if err := st.CreateNotification(ctx, notification, []model.Delivery{}); err != nil {
			t.Fatalf("CreateNotification(%s) error = %v", id, err)
		}
	}
	insert("ntf_a", "app_a")
	insert("ntf_b", "app_b")
	insert("ntf_none", "")

	got, err := st.GetNotification(ctx, "ntf_a")
	if err != nil {
		t.Fatalf("GetNotification(ntf_a) error = %v", err)
	}
	if got.ApplicationID != "app_a" || got.ApplicationName != "A 应用" {
		t.Fatalf("GetNotification(ntf_a) application = %q/%q", got.ApplicationID, got.ApplicationName)
	}
	items, total, err := st.ListNotifications(ctx, model.NotificationFilter{ApplicationID: "app_a", Limit: 10})
	if err != nil {
		t.Fatalf("ListNotifications(app_a) error = %v", err)
	}
	if total != 1 || len(items) != 1 || items[0].ID != "ntf_a" || items[0].ApplicationName != "A 应用" {
		t.Fatalf("ListNotifications(app_a) = total %d items %+v", total, items)
	}

	if err := st.UpdateApplication(ctx, &model.Application{
		ID: "app_a", Name: "A 应用-新", CreatedAt: now, UpdatedAt: now.Add(time.Minute),
	}); err != nil {
		t.Fatalf("UpdateApplication(app_a) error = %v", err)
	}
	renamed, err := st.GetNotification(ctx, "ntf_a")
	if err != nil {
		t.Fatalf("GetNotification(ntf_a renamed) error = %v", err)
	}
	if renamed.ApplicationName != "A 应用-新" {
		t.Fatalf("renamed application name = %q, want A 应用-新", renamed.ApplicationName)
	}
	none, err := st.GetNotification(ctx, "ntf_none")
	if err != nil {
		t.Fatalf("GetNotification(ntf_none) error = %v", err)
	}
	if none.ApplicationID != "" || none.ApplicationName != "" {
		t.Fatalf("unattributed notification application = %q/%q, want empty", none.ApplicationID, none.ApplicationName)
	}
}

func TestPurgeNotificationsBefore(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Microsecond)

	insert := func(id string, createdAt time.Time) {
		t.Helper()
		notification := &model.Notification{
			ID:        id,
			Title:     "retention",
			Content:   "old or new",
			Severity:  model.SeverityInfo,
			Metadata:  json.RawMessage(`{}`),
			Status:    model.StatusSuccess,
			CreatedAt: createdAt,
		}
		deliveries := []model.Delivery{{
			ID:             id + "-d0",
			NotificationID: id,
			ChannelID:      "ch_1",
			ChannelName:    "log",
			ChannelType:    model.ChannelTypeLog,
			Status:         model.DeliveryStatusSuccess,
			CreatedAt:      createdAt,
		}}
		if err := st.CreateNotification(ctx, notification, deliveries); err != nil {
			t.Fatalf("CreateNotification(%s) error = %v", id, err)
		}
	}

	insert("ntf_old", now.Add(-48*time.Hour))
	insert("ntf_new", now.Add(-time.Hour))

	removed, err := st.PurgeNotificationsBefore(ctx, now.Add(-24*time.Hour))
	if err != nil {
		t.Fatalf("PurgeNotificationsBefore() error = %v", err)
	}
	if removed != 1 {
		t.Fatalf("removed = %d, want 1", removed)
	}

	if _, err := st.GetNotification(ctx, "ntf_old"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetNotification(old) error = %v, want ErrNotFound", err)
	}
	if _, err := st.GetNotification(ctx, "ntf_new"); err != nil {
		t.Fatalf("GetNotification(new) error = %v", err)
	}

	var deliveries int
	if err := st.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM deliveries WHERE notification_id = ?`, "ntf_old").Scan(&deliveries); err != nil {
		t.Fatalf("count old deliveries: %v", err)
	}
	if deliveries != 0 {
		t.Fatalf("old deliveries = %d, want 0", deliveries)
	}
}

func TestRecoverInterruptedNotifications(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	createdAt := time.Now().UTC().Truncate(time.Microsecond)

	insert := func(id string, statuses ...model.DeliveryStatus) {
		t.Helper()
		notification := &model.Notification{
			ID:        id,
			Title:     "interrupted",
			Content:   "delivery was in flight",
			Severity:  model.SeverityInfo,
			Metadata:  json.RawMessage(`{}`),
			Status:    model.StatusProcessing,
			CreatedAt: createdAt,
		}
		deliveries := make([]model.Delivery, len(statuses))
		for i, status := range statuses {
			deliveries[i] = model.Delivery{
				ID:             fmt.Sprintf("%s-d%d", id, i),
				NotificationID: id,
				ChannelID:      "ch_1",
				ChannelName:    "log",
				ChannelType:    model.ChannelTypeLog,
				Status:         status,
				CreatedAt:      createdAt,
			}
		}
		if err := st.CreateNotification(ctx, notification, deliveries); err != nil {
			t.Fatalf("CreateNotification(%s) error = %v", id, err)
		}
	}

	insert("ntf_failed", model.DeliveryStatusPending, model.DeliveryStatusPending)
	insert("ntf_partial", model.DeliveryStatusPending, model.DeliveryStatusPending)
	insert("ntf_success", model.DeliveryStatusPending)
	insert("ntf_done", model.DeliveryStatusSuccess)
	insert("ntf_inconsistent", model.DeliveryStatusPending, model.DeliveryStatusPending)

	if err := st.UpdateDeliveryResult(ctx, "ntf_partial-d0", model.DeliveryStatusSuccess, "", createdAt.Add(time.Second)); err != nil {
		t.Fatalf("complete partial delivery: %v", err)
	}
	if err := st.UpdateDeliveryResult(ctx, "ntf_success-d0", model.DeliveryStatusSuccess, "", createdAt.Add(time.Second)); err != nil {
		t.Fatalf("complete successful delivery: %v", err)
	}
	if err := st.UpdateDeliveryResult(ctx, "ntf_inconsistent-d0", model.DeliveryStatusSuccess, "", createdAt.Add(time.Second)); err != nil {
		t.Fatalf("complete inconsistent delivery: %v", err)
	}
	completedAt := createdAt.Add(2 * time.Second)
	if err := st.UpdateNotificationResult(ctx, "ntf_done", model.StatusSuccess, completedAt); err != nil {
		t.Fatalf("complete notification: %v", err)
	}
	// Simulate a finalized notification whose delivery result write failed.
	if err := st.UpdateNotificationResult(ctx, "ntf_inconsistent", model.StatusSuccess, completedAt); err != nil {
		t.Fatalf("finalize inconsistent notification: %v", err)
	}

	recoveredAt := createdAt.Add(3 * time.Second)
	count, err := st.RecoverInterrupted(ctx, recoveredAt)
	if err != nil {
		t.Fatalf("RecoverInterrupted() error = %v", err)
	}
	if count != 4 {
		t.Fatalf("recovered = %d, want 4", count)
	}

	tests := []struct {
		id           string
		wantStatus   model.NotificationStatus
		wantFinished time.Time
	}{
		{"ntf_failed", model.StatusFailed, recoveredAt},
		{"ntf_partial", model.StatusPartial, recoveredAt},
		{"ntf_success", model.StatusSuccess, recoveredAt},
		{"ntf_done", model.StatusSuccess, completedAt},
		{"ntf_inconsistent", model.StatusPartial, completedAt},
	}
	for _, tc := range tests {
		got, err := st.GetNotification(ctx, tc.id)
		if err != nil {
			t.Fatalf("GetNotification(%s) error = %v", tc.id, err)
		}
		if got.Status != tc.wantStatus {
			t.Fatalf("%s status = %q, want %q", tc.id, got.Status, tc.wantStatus)
		}
		if got.FinishedAt == nil || !got.FinishedAt.Equal(tc.wantFinished) {
			t.Fatalf("%s finished_at = %v, want %v", tc.id, got.FinishedAt, tc.wantFinished)
		}
		for _, delivery := range got.Deliveries {
			if delivery.Status == model.DeliveryStatusSuccess {
				continue
			}
			if delivery.Status != model.DeliveryStatusFailed {
				t.Fatalf("%s delivery %s status = %q, want failed", tc.id, delivery.ID, delivery.Status)
			}
			if delivery.Error == "" {
				t.Fatalf("%s delivery %s has no error", tc.id, delivery.ID)
			}
		}
	}

	failed, err := st.GetNotification(ctx, "ntf_failed")
	if err != nil {
		t.Fatalf("GetNotification(failed) error = %v", err)
	}
	for _, delivery := range failed.Deliveries {
		if delivery.Error != recoverInterruptedError {
			t.Fatalf("recovery error = %q, want %q", delivery.Error, recoverInterruptedError)
		}
	}

	count, err = st.RecoverInterrupted(ctx, recoveredAt.Add(time.Second))
	if err != nil {
		t.Fatalf("second RecoverInterrupted() error = %v", err)
	}
	if count != 0 {
		t.Fatalf("second recovered = %d, want 0", count)
	}
}
