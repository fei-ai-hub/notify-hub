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
		Content:   "v0.9.1 is live",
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
	if err := st.RecordDeliveryAttempt(ctx, "dlv_1", model.DeliveryStatusSuccess, "", now, finishedAt); err != nil {
		t.Fatalf("RecordDeliveryAttempt(dlv_1) error = %v", err)
	}
	if err := st.RecordDeliveryAttempt(ctx, "dlv_2", model.DeliveryStatusFailed, "boom", now, finishedAt); err != nil {
		t.Fatalf("RecordDeliveryAttempt(dlv_2) error = %v", err)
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
	byID := make(map[string]model.Delivery, len(got.Deliveries))
	for _, delivery := range got.Deliveries {
		byID[delivery.ID] = delivery
	}
	if byID["dlv_1"].Status != model.DeliveryStatusSuccess {
		t.Fatalf("dlv_1 = %+v, want success", byID["dlv_1"])
	}
	if byID["dlv_2"].Error != "boom" || byID["dlv_2"].Status != model.DeliveryStatusFailed {
		t.Fatalf("dlv_2 = %+v, want failed with boom", byID["dlv_2"])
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

	if err := st.RecordDeliveryAttempt(ctx, "ntf_partial-d0", model.DeliveryStatusSuccess, "", createdAt, createdAt.Add(time.Second)); err != nil {
		t.Fatalf("complete partial delivery: %v", err)
	}
	if err := st.RecordDeliveryAttempt(ctx, "ntf_success-d0", model.DeliveryStatusSuccess, "", createdAt, createdAt.Add(time.Second)); err != nil {
		t.Fatalf("complete successful delivery: %v", err)
	}
	if err := st.RecordDeliveryAttempt(ctx, "ntf_inconsistent-d0", model.DeliveryStatusSuccess, "", createdAt, createdAt.Add(time.Second)); err != nil {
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
		if len(delivery.Attempts) == 0 {
			t.Fatalf("recovered delivery %s has no attempts", delivery.ID)
		}
		lastAttempt := delivery.Attempts[len(delivery.Attempts)-1]
		if lastAttempt.Status != model.DeliveryStatusFailed || lastAttempt.Error != recoverInterruptedError {
			t.Fatalf("recovered delivery %s last attempt = %+v", delivery.ID, lastAttempt)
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

func TestNotificationIdempotencyScope(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Microsecond)

	for _, app := range []*model.Application{
		{ID: "app_a", Name: "A 应用", Enabled: true, CreatedAt: now, UpdatedAt: now},
		{ID: "app_b", Name: "B 应用", Enabled: true, CreatedAt: now, UpdatedAt: now},
	} {
		if err := st.CreateApplication(ctx, app); err != nil {
			t.Fatalf("CreateApplication(%s): %v", app.ID, err)
		}
	}
	insert := func(id, appID, key string) error {
		return st.CreateNotification(ctx, &model.Notification{
			ID: id, ApplicationID: appID, Title: id, Content: "body",
			Severity: model.SeverityInfo, Metadata: json.RawMessage(`{}`),
			Status: model.StatusSuccess, IdempotencyKey: key, CreatedAt: now,
		}, []model.Delivery{})
	}
	if err := insert("ntf_a", "app_a", "shared-key"); err != nil {
		t.Fatalf("insert app_a: %v", err)
	}
	if err := insert("ntf_b", "app_b", "shared-key"); err != nil {
		t.Fatalf("insert app_b same key: %v", err)
	}
	if err := insert("ntf_admin", "", "shared-key"); err != nil {
		t.Fatalf("insert admin scope same key: %v", err)
	}
	if err := insert("ntf_a_dup", "app_a", "shared-key"); err == nil {
		t.Fatal("duplicate idempotency key in same scope succeeded, want error")
	}
	for _, tc := range []struct {
		scope  model.IdempotencyScope
		wantID string
	}{
		{model.IdempotencyScope{ApplicationID: "app_a"}, "ntf_a"},
		{model.IdempotencyScope{ApplicationID: "app_b"}, "ntf_b"},
		{model.IdempotencyScope{}, "ntf_admin"},
	} {
		got, err := st.GetNotificationByIdempotencyKey(ctx, tc.scope, "shared-key")
		if err != nil {
			t.Fatalf("GetNotificationByIdempotencyKey(%+v) error = %v", tc.scope, err)
		}
		if got.ID != tc.wantID {
			t.Fatalf("GetNotificationByIdempotencyKey(%+v) ID = %q, want %q", tc.scope, got.ID, tc.wantID)
		}
	}
	if _, err := st.GetNotificationByIdempotencyKey(ctx, model.IdempotencyScope{ApplicationID: "missing-app"}, "shared-key"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing scope error = %v, want ErrNotFound", err)
	}
}

func TestNotificationSearchExportDelete(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	base := time.Date(2026, 12, 17, 8, 0, 0, 0, time.UTC)

	for _, app := range []*model.Application{
		{ID: "app_a", Name: "A 应用", Enabled: true, CreatedAt: base, UpdatedAt: base},
		{ID: "app_b", Name: "B 应用", Enabled: true, CreatedAt: base, UpdatedAt: base},
	} {
		if err := st.CreateApplication(ctx, app); err != nil {
			t.Fatalf("CreateApplication(%s): %v", app.ID, err)
		}
	}
	create := func(id, appID, title, content string, createdAt time.Time, status model.NotificationStatus, delivs []model.Delivery) {
		t.Helper()
		if err := st.CreateNotification(ctx, &model.Notification{
			ID: id, ApplicationID: appID, Title: title, Content: content,
			Severity: model.SeverityInfo, Metadata: json.RawMessage(`{}`),
			Status: status, CreatedAt: createdAt,
		}, delivs); err != nil {
			t.Fatalf("CreateNotification(%s): %v", id, err)
		}
	}
	delivery := func(id, notificationID, channelID, channelName string) model.Delivery {
		return model.Delivery{
			ID: id, NotificationID: notificationID, ChannelID: channelID,
			ChannelName: channelName, ChannelType: model.ChannelTypeLog,
			Status: model.DeliveryStatusPending, CreatedAt: base,
		}
	}
	t1 := base.Add(-2 * time.Hour)
	t2 := base.Add(-time.Hour)
	t3 := base.Add(-30 * time.Minute)
	create("ntf_ab", "app_a", "Deploy OK", "service deploy finished", t1, model.StatusPartial, []model.Delivery{
		delivery("d_a_ok", "ntf_ab", "ch_a", "channel-a"),
		delivery("d_b_fail", "ntf_ab", "ch_b", "channel-b"),
	})
	create("ntf_a_fail", "app_b", "Alert", "High CPU usage", t2, model.StatusFailed, []model.Delivery{
		delivery("d_af", "ntf_a_fail", "ch_a", "channel-a"),
	})
	create("ntf_a_ok", "app_a", "Quiet", "all good", t3, model.StatusSuccess, []model.Delivery{
		delivery("d_aok", "ntf_a_ok", "ch_a", "channel-a"),
	})
	attemptSetup := []struct {
		id         string
		status     model.DeliveryStatus
		errMessage string
	}{
		{"d_a_ok", model.DeliveryStatusSuccess, ""},
		{"d_b_fail", model.DeliveryStatusFailed, "boom"},
		{"d_af", model.DeliveryStatusFailed, "fail"},
		{"d_aok", model.DeliveryStatusSuccess, ""},
	}
	for _, item := range attemptSetup {
		if err := st.RecordDeliveryAttempt(ctx, item.id, item.status, item.errMessage, base, base.Add(time.Second)); err != nil {
			t.Fatalf("RecordDeliveryAttempt(%s): %v", item.id, err)
		}
	}
	for id, status := range map[string]model.NotificationStatus{
		"ntf_ab": model.StatusPartial, "ntf_a_fail": model.StatusFailed, "ntf_a_ok": model.StatusSuccess,
	} {
		if err := st.UpdateNotificationResult(ctx, id, status, base.Add(time.Second)); err != nil {
			t.Fatalf("UpdateNotificationResult(%s): %v", id, err)
		}
	}

	listIDs := func(filter model.NotificationFilter) map[string]bool {
		t.Helper()
		items, total, err := st.ListNotifications(ctx, filter)
		if err != nil {
			t.Fatalf("ListNotifications(%+v): %v", filter, err)
		}
		if total != len(items) {
			t.Fatalf("ListNotifications(%+v) total=%d len=%d", filter, total, len(items))
		}
		ids := make(map[string]bool, len(items))
		for _, item := range items {
			ids[item.ID] = true
		}
		return ids
	}
	if ids := listIDs(model.NotificationFilter{From: &t1, To: &t2, Limit: 10}); len(ids) != 2 || !ids["ntf_ab"] || !ids["ntf_a_fail"] {
		t.Fatalf("from/to filter = %+v", ids)
	}
	if ids := listIDs(model.NotificationFilter{Keyword: "DEPLOY", Limit: 10}); len(ids) != 1 || !ids["ntf_ab"] {
		t.Fatalf("keyword title filter = %+v", ids)
	}
	if ids := listIDs(model.NotificationFilter{Keyword: "cpu", Limit: 10}); len(ids) != 1 || !ids["ntf_a_fail"] {
		t.Fatalf("keyword content filter = %+v", ids)
	}
	if ids := listIDs(model.NotificationFilter{Channel: "ch_a", Limit: 10}); len(ids) != 3 {
		t.Fatalf("channel id filter = %+v", ids)
	}
	if ids := listIDs(model.NotificationFilter{DeliveryStatus: model.DeliveryStatusFailed, Limit: 10}); len(ids) != 2 || !ids["ntf_ab"] || !ids["ntf_a_fail"] {
		t.Fatalf("delivery_status filter = %+v", ids)
	}
	if ids := listIDs(model.NotificationFilter{Channel: "channel-a", DeliveryStatus: model.DeliveryStatusFailed, Limit: 10}); len(ids) != 1 || !ids["ntf_a_fail"] {
		t.Fatalf("same-delivery channel+status filter = %+v, want only ntf_a_fail", ids)
	}
	if ids := listIDs(model.NotificationFilter{Channel: "channel-b", DeliveryStatus: model.DeliveryStatusFailed, Limit: 10}); len(ids) != 1 || !ids["ntf_ab"] {
		t.Fatalf("channel-b failed filter = %+v, want ntf_ab", ids)
	}

	exported, err := st.ExportNotifications(ctx, model.NotificationFilter{ApplicationID: "app_a"})
	if err != nil {
		t.Fatalf("ExportNotifications() error = %v", err)
	}
	if len(exported) != 2 {
		t.Fatalf("ExportNotifications(app_a) len = %d, want 2", len(exported))
	}
	foundAttempt := false
	for _, item := range exported {
		for _, delivery := range item.Deliveries {
			if len(delivery.Attempts) > 0 {
				foundAttempt = true
			}
		}
	}
	if !foundAttempt {
		t.Fatalf("ExportNotifications() did not include attempts: %+v", exported)
	}

	if err := st.DeleteNotification(ctx, "ntf_ab"); err != nil {
		t.Fatalf("DeleteNotification() error = %v", err)
	}
	if _, err := st.GetNotification(ctx, "ntf_ab"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetNotification(deleted) error = %v, want ErrNotFound", err)
	}
	var deliveries, attempts int
	if err := st.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM deliveries WHERE notification_id = 'ntf_ab'`).Scan(&deliveries); err != nil {
		t.Fatalf("count deliveries: %v", err)
	}
	if err := st.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM delivery_attempts WHERE delivery_id IN ('d_a_ok', 'd_b_fail')`).Scan(&attempts); err != nil {
		t.Fatalf("count attempts: %v", err)
	}
	if deliveries != 0 || attempts != 0 {
		t.Fatalf("delete notification left deliveries=%d attempts=%d, want 0", deliveries, attempts)
	}
	if err := st.DeleteNotification(ctx, "ntf_ab"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second DeleteNotification() error = %v, want ErrNotFound", err)
	}
}

func TestStreamExportNotificationsYieldsAndStopsEarly(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	base := time.Date(2026, 12, 17, 8, 0, 0, 0, time.UTC)
	for _, app := range []*model.Application{
		{ID: "app_export", Name: "导出应用", Enabled: true, CreatedAt: base, UpdatedAt: base},
		{ID: "app_other", Name: "其他应用", Enabled: true, CreatedAt: base, UpdatedAt: base},
	} {
		if err := st.CreateApplication(ctx, app); err != nil {
			t.Fatalf("CreateApplication(%s): %v", app.ID, err)
		}
	}
	seed := func(id, appID string, createdAt time.Time) {
		t.Helper()
		deliveryID := "d_" + id
		if err := st.CreateNotification(ctx, &model.Notification{
			ID: id, ApplicationID: appID, Title: id, Content: "body",
			Severity: model.SeverityInfo, Metadata: json.RawMessage(`{}`),
			Status: model.StatusSuccess, CreatedAt: createdAt,
		}, []model.Delivery{{
			ID: deliveryID, NotificationID: id, ChannelID: "ch_export", ChannelName: "log",
			ChannelType: model.ChannelTypeLog, ChannelConfig: json.RawMessage(`{"level":"info"}`),
			Status: model.DeliveryStatusPending, CreatedAt: createdAt,
		}}); err != nil {
			t.Fatalf("CreateNotification(%s): %v", id, err)
		}
		if err := st.RecordDeliveryAttempt(ctx, deliveryID, model.DeliveryStatusSuccess, "", createdAt, createdAt.Add(time.Second)); err != nil {
			t.Fatalf("RecordDeliveryAttempt(%s): %v", deliveryID, err)
		}
	}
	seed("ntf_export_old", "app_export", base)
	seed("ntf_export_mid", "app_export", base.Add(time.Minute))
	seed("ntf_export_new", "app_export", base.Add(2*time.Minute))
	seed("ntf_export_other", "app_other", base.Add(3*time.Minute))

	stop := errors.New("stop early")
	seen := 0
	err := st.StreamExportNotifications(ctx, model.NotificationFilter{ApplicationID: "app_export"}, func(item *model.Notification) error {
		seen++
		if seen == 1 && item.ID != "ntf_export_new" {
			t.Fatalf("first streamed item = %q, want newest ntf_export_new", item.ID)
		}
		if len(item.Deliveries) != 1 || len(item.Deliveries[0].Attempts) != 1 {
			t.Fatalf("streamed item %s missing deliveries/attempts: %+v", item.ID, item)
		}
		return stop
	})
	if !errors.Is(err, stop) || seen != 1 {
		t.Fatalf("StreamExportNotifications early stop error=%v seen=%d, want stop sentinel after 1 item", err, seen)
	}

	var ids []string
	if err := st.StreamExportNotifications(ctx, model.NotificationFilter{ApplicationID: "app_export"}, func(item *model.Notification) error {
		ids = append(ids, item.ID)
		return nil
	}); err != nil {
		t.Fatalf("StreamExportNotifications(): %v", err)
	}
	want := []string{"ntf_export_new", "ntf_export_mid", "ntf_export_old"}
	if len(ids) != len(want) {
		t.Fatalf("streamed ids = %v, want %v", ids, want)
	}
	for i := range want {
		if ids[i] != want[i] {
			t.Fatalf("streamed ids = %v, want %v", ids, want)
		}
	}
}

func TestStreamExportNotificationsConcurrentDoesNotDeadlock(t *testing.T) {
	st := newTestStore(t)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	now := time.Now().UTC()
	for i := 0; i < 4; i++ {
		id := fmt.Sprintf("ntf_export_concurrent_%d", i)
		deliveryID := "d_" + id
		if err := st.CreateNotification(ctx, &model.Notification{
			ID: id, Title: id, Content: "body", Severity: model.SeverityInfo,
			Metadata: json.RawMessage(`{}`), Status: model.StatusSuccess,
			CreatedAt: now.Add(time.Duration(i) * time.Second),
		}, []model.Delivery{{
			ID: deliveryID, NotificationID: id, ChannelID: "ch_concurrent",
			ChannelName: "log", ChannelType: model.ChannelTypeLog,
			Status: model.DeliveryStatusSuccess, CreatedAt: now,
		}}); err != nil {
			t.Fatalf("CreateNotification(%s): %v", id, err)
		}
		if err := st.RecordDeliveryAttempt(ctx, deliveryID, model.DeliveryStatusSuccess, "", now, now); err != nil {
			t.Fatalf("RecordDeliveryAttempt(%s): %v", deliveryID, err)
		}
	}

	const workers = 8
	done := make(chan error, workers)
	for i := 0; i < workers; i++ {
		go func() {
			done <- st.StreamExportNotifications(ctx, model.NotificationFilter{}, func(*model.Notification) error {
				return nil
			})
		}()
	}
	deadline := time.After(2 * time.Second)
	for i := 0; i < workers; i++ {
		select {
		case err := <-done:
			if err != nil {
				t.Fatalf("StreamExportNotifications() error = %v", err)
			}
		case <-deadline:
			cancel()
			t.Fatal("concurrent stream exports deadlocked or exceeded 2s")
		}
	}
}

func TestDeliveryAttemptsAndRetryStorage(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Microsecond)
	notification := &model.Notification{
		ID: "ntf_attempt", Title: "attempts", Content: "body",
		Severity: model.SeverityInfo, Metadata: json.RawMessage(`{}`),
		Status: model.StatusProcessing, CreatedAt: now,
	}
	delivery := model.Delivery{
		ID: "dlv_attempt", NotificationID: "ntf_attempt", ChannelID: "ch_1",
		ChannelName: "log", ChannelType: model.ChannelTypeLog,
		Status: model.DeliveryStatusPending, CreatedAt: now,
	}
	if err := st.CreateNotification(ctx, notification, []model.Delivery{delivery}); err != nil {
		t.Fatalf("CreateNotification(): %v", err)
	}
	started1, finished1 := now.Add(time.Second), now.Add(2*time.Second)
	if err := st.RecordDeliveryAttempt(ctx, delivery.ID, model.DeliveryStatusFailed, "first failure", started1, finished1); err != nil {
		t.Fatalf("RecordDeliveryAttempt(1): %v", err)
	}
	started2, finished2 := now.Add(3*time.Second), now.Add(4*time.Second)
	if err := st.RecordDeliveryAttempt(ctx, delivery.ID, model.DeliveryStatusSuccess, "", started2, finished2); err != nil {
		t.Fatalf("RecordDeliveryAttempt(2): %v", err)
	}
	if err := st.RecordDeliveryAttempt(ctx, "missing", model.DeliveryStatusSuccess, "", started2, finished2); !errors.Is(err, ErrNotFound) {
		t.Fatalf("RecordDeliveryAttempt(missing) error = %v, want ErrNotFound", err)
	}
	got, err := st.GetNotification(ctx, "ntf_attempt")
	if err != nil {
		t.Fatalf("GetNotification(): %v", err)
	}
	if len(got.Deliveries) != 1 {
		t.Fatalf("deliveries = %+v", got.Deliveries)
	}
	d := got.Deliveries[0]
	if d.Status != model.DeliveryStatusSuccess || d.Error != "" || d.FinishedAt == nil || !d.FinishedAt.Equal(finished2) {
		t.Fatalf("delivery = %+v", d)
	}
	if len(d.Attempts) != 2 {
		t.Fatalf("attempts = %+v, want 2", d.Attempts)
	}
	a1, a2 := d.Attempts[0], d.Attempts[1]
	if a1.Attempt != 1 || a1.Status != model.DeliveryStatusFailed || a1.Error != "first failure" ||
		!a1.StartedAt.Equal(started1) || a1.FinishedAt == nil || !a1.FinishedAt.Equal(finished1) {
		t.Fatalf("attempt 1 = %+v", a1)
	}
	if a2.Attempt != 2 || a2.Status != model.DeliveryStatusSuccess || a2.Error != "" ||
		!a2.StartedAt.Equal(started2) || a2.FinishedAt == nil || !a2.FinishedAt.Equal(finished2) {
		t.Fatalf("attempt 2 = %+v", a2)
	}
}
