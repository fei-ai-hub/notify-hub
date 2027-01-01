package store

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"notify-hub/internal/model"
	"notify-hub/internal/secure"
)

func TestMigrationConvertsEncryptedLegacyEmailChannelsAndDeduplicatesSender(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "v032.db")
	key := []byte("0123456789abcdef0123456789abcdef")

	st, err := Open(ctx, path, key)
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	secretCipher, err := secure.NewCipher(key)
	if err != nil {
		t.Fatalf("NewCipher() error = %v", err)
	}
	legacyA := `{"host":"smtp.legacy.example","port":465,"username":"legacy","password":"legacy-secret-password","from":"legacy@example.com","to":["a@example.com"],"tls_mode":"implicit"}`
	legacyB := `{"host":"smtp.legacy.example","port":465,"username":"legacy","password":"legacy-secret-password","from":"legacy@example.com","to":["b@example.com"],"tls_mode":"implicit"}`
	encA, _ := secretCipher.Encrypt([]byte(legacyA))
	encB, _ := secretCipher.Encrypt([]byte(legacyB))
	now := formatTimestamp(time.Now().UTC())
	for _, item := range []struct {
		id, name, config string
	}{
		{"ch_a", "mail-a", encA},
		{"ch_b", "mail-b", encB},
	} {
		if _, err := st.db.ExecContext(ctx, `
			INSERT INTO channels (id, name, type, enabled, config, created_at, updated_at)
			VALUES (?, ?, 'email', 1, ?, ?, ?)`,
			item.id, item.name, item.config, now, now); err != nil {
			t.Fatalf("insert encrypted legacy email channel %s: %v", item.id, err)
		}
	}
	if err := st.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}

	st, err = Open(ctx, path, key)
	if err != nil {
		t.Fatalf("reopen/migrate error = %v", err)
	}
	defer st.Close()
	senders, err := st.ListSenders(ctx)
	if err != nil {
		t.Fatalf("ListSenders() error = %v", err)
	}
	if len(senders) != 1 {
		t.Fatalf("senders = %+v, want deduplicated single sender", senders)
	}
	for _, id := range []string{"ch_a", "ch_b"} {
		channel, err := st.GetChannel(ctx, id)
		if err != nil {
			t.Fatalf("GetChannel(%s) error = %v", id, err)
		}
		var target struct {
			SenderID string   `json:"sender_id"`
			To       []string `json:"to"`
		}
		if err := json.Unmarshal(channel.Config, &target); err != nil {
			t.Fatalf("decode channel %s target: %v", id, err)
		}
		if target.SenderID != senders[0].ID || len(target.To) != 1 {
			t.Fatalf("channel %s target = %+v, sender=%s", id, target, senders[0].ID)
		}
	}
}

func TestMigration010PreservesLegacyKeysWithoutExpiry(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "legacy-keys.db")

	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatalf("open legacy database: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
		CREATE TABLE schema_migrations (
			version    TEXT PRIMARY KEY,
			applied_at TEXT NOT NULL
		)`); err != nil {
		t.Fatalf("create schema_migrations: %v", err)
	}
	entries, err := fs.ReadDir(migrationFS, "migrations")
	if err != nil {
		t.Fatalf("read migrations: %v", err)
	}
	for _, entry := range entries {
		version := entry.Name()
		if version >= "010_key_expiry.sql" {
			continue
		}
		script, err := migrationFS.ReadFile("migrations/" + version)
		if err != nil {
			t.Fatalf("read migration %s: %v", version, err)
		}
		if _, err := db.ExecContext(ctx, string(script)); err != nil {
			t.Fatalf("apply migration %s: %v", version, err)
		}
		if _, err := db.ExecContext(ctx,
			`INSERT INTO schema_migrations (version, applied_at) VALUES (?, ?)`,
			version, "2026-12-16T00:00:00.000000000Z"); err != nil {
			t.Fatalf("record migration %s: %v", version, err)
		}
	}
	createdAt := "2026-12-16T10:00:00.123456789Z"
	if _, err := db.ExecContext(ctx, `
		INSERT INTO send_keys (id, name, key_hash, key_hint, allowed_channels, created_at)
		VALUES ('snd_legacy', 'legacy-send', 'legacy-send-hash', 'nh_send_…1234', '["ch_a"]', ?)`,
		createdAt); err != nil {
		t.Fatalf("insert legacy send key: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
		INSERT INTO admin_keys (id, name, key_hash, key_hint, created_at)
		VALUES ('adm_legacy', 'legacy-admin', 'legacy-admin-hash', 'nh_admin_…5678', ?)`,
		createdAt); err != nil {
		t.Fatalf("insert legacy admin key: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close legacy database: %v", err)
	}

	st, err := Open(ctx, path, testStoreKey)
	if err != nil {
		t.Fatalf("upgrade database: %v", err)
	}
	t.Cleanup(func() {
		if err := st.Close(); err != nil {
			t.Errorf("close store: %v", err)
		}
	})

	sendKey, err := st.GetSendKeyByHash(ctx, "legacy-send-hash")
	if err != nil {
		t.Fatalf("GetSendKeyByHash(legacy) error = %v", err)
	}
	if sendKey.ID != "snd_legacy" || sendKey.Name != "legacy-send" || sendKey.KeyHint != "nh_send_…1234" ||
		sendKey.RouteID != "" || sendKey.ExpiresAt != nil {
		t.Fatalf("legacy send key after migration = %+v", sendKey)
	}
	adminKey, err := st.GetAdminKeyByHash(ctx, "legacy-admin-hash")
	if err != nil {
		t.Fatalf("GetAdminKeyByHash(legacy) error = %v", err)
	}
	if adminKey.ID != "adm_legacy" || adminKey.Name != "legacy-admin" || adminKey.KeyHint != "nh_admin_…5678" || adminKey.ExpiresAt != nil {
		t.Fatalf("legacy admin key after migration = %+v", adminKey)
	}

	// The upgrade must record migration 010 so reopening does not retry ALTER TABLE.
	if err := st.Close(); err != nil {
		t.Fatalf("close upgraded store: %v", err)
	}
	reopened, err := Open(ctx, path, testStoreKey)
	if err != nil {
		t.Fatalf("reopen upgraded database: %v", err)
	}
	t.Cleanup(func() {
		if err := reopened.Close(); err != nil {
			t.Errorf("close reopened store: %v", err)
		}
	})
	if _, err := reopened.GetSendKeyByHash(ctx, "legacy-send-hash"); err != nil {
		t.Fatalf("legacy send key after reopen = %v", err)
	}
}

func TestMigration011MigratesLegacyKeysToApplications(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "legacy-applications.db")

	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatalf("open legacy database: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
		CREATE TABLE schema_migrations (
			version    TEXT PRIMARY KEY,
			applied_at TEXT NOT NULL
		)`); err != nil {
		t.Fatalf("create schema_migrations: %v", err)
	}
	entries, err := fs.ReadDir(migrationFS, "migrations")
	if err != nil {
		t.Fatalf("read migrations: %v", err)
	}
	for _, entry := range entries {
		version := entry.Name()
		if version >= "011_applications.sql" {
			continue
		}
		script, err := migrationFS.ReadFile("migrations/" + version)
		if err != nil {
			t.Fatalf("read migration %s: %v", version, err)
		}
		if _, err := db.ExecContext(ctx, string(script)); err != nil {
			t.Fatalf("apply migration %s: %v", version, err)
		}
		if _, err := db.ExecContext(ctx,
			`INSERT INTO schema_migrations (version, applied_at) VALUES (?, ?)`,
			version, "2026-12-16T00:00:00.000000000Z"); err != nil {
			t.Fatalf("record migration %s: %v", version, err)
		}
	}
	firstCreated := "2026-12-16T10:00:00.123456789Z"
	secondCreated := "2026-12-16T11:00:00.123456789Z"
	expiresAt := "2027-01-01T00:00:00.000000000Z"
	if _, err := db.ExecContext(ctx, `
		INSERT INTO send_keys (id, name, key_hash, key_hint, allowed_channels, expires_at, created_at)
		VALUES ('snd_legacy_a', 'legacy-a', 'hash-a', 'nh_send_…aaaa', '["ch_a"]', ?, ?)`,
		expiresAt, firstCreated); err != nil {
		t.Fatalf("insert legacy send key a: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
		INSERT INTO send_keys (id, name, key_hash, key_hint, allowed_channels, expires_at, created_at)
		VALUES ('snd_legacy_b', 'legacy-b', 'hash-b', 'nh_send_…bbbb', '[]', NULL, ?)`,
		secondCreated); err != nil {
		t.Fatalf("insert legacy send key b: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
		INSERT INTO notifications (id, title, content, severity, metadata, status, created_at, finished_at)
		VALUES ('ntf_legacy', 'old', 'body', 'info', '{}', 'success', ?, ?)`,
		firstCreated, firstCreated); err != nil {
		t.Fatalf("insert legacy notification: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close legacy database: %v", err)
	}

	st, err := Open(ctx, path, testStoreKey)
	if err != nil {
		t.Fatalf("upgrade database: %v", err)
	}
	t.Cleanup(func() {
		if err := st.Close(); err != nil {
			t.Errorf("close store: %v", err)
		}
	})

	apps, err := st.ListApplications(ctx)
	if err != nil {
		t.Fatalf("ListApplications() error = %v", err)
	}
	if len(apps) != 2 {
		t.Fatalf("applications = %+v, want 2", apps)
	}
	byID := make(map[string]model.Application, len(apps))
	for _, app := range apps {
		byID[app.ID] = app
	}
	wantFirstTime, _ := time.Parse(time.RFC3339Nano, firstCreated)
	wantSecondTime, _ := time.Parse(time.RFC3339Nano, secondCreated)
	if app := byID["snd_legacy_a"]; app.Name != "legacy-a" || !app.CreatedAt.Equal(wantFirstTime) || !app.UpdatedAt.Equal(wantFirstTime) {
		t.Fatalf("migrated app a = %+v", app)
	}
	if app := byID["snd_legacy_b"]; app.Name != "legacy-b" || !app.CreatedAt.Equal(wantSecondTime) || !app.UpdatedAt.Equal(wantSecondTime) {
		t.Fatalf("migrated app b = %+v", app)
	}

	gotA, err := st.GetSendKeyByHash(ctx, "hash-a")
	if err != nil {
		t.Fatalf("GetSendKeyByHash(hash-a) error = %v", err)
	}
	wantExpires, _ := time.Parse(time.RFC3339Nano, expiresAt)
	if gotA.ApplicationID != "snd_legacy_a" || gotA.ApplicationName != "legacy-a" ||
		gotA.Name != "legacy-a" || gotA.KeyHint != "nh_send_…aaaa" || gotA.RouteID != "" ||
		gotA.ExpiresAt == nil || !gotA.ExpiresAt.Equal(wantExpires) || !gotA.CreatedAt.Equal(wantFirstTime) {
		t.Fatalf("migrated send key a = %+v", gotA)
	}
	gotB, err := st.GetSendKeyByHash(ctx, "hash-b")
	if err != nil {
		t.Fatalf("GetSendKeyByHash(hash-b) error = %v", err)
	}
	if gotB.ApplicationID != "snd_legacy_b" || gotB.ApplicationName != "legacy-b" ||
		gotB.Name != "legacy-b" || gotB.ExpiresAt != nil || !gotB.CreatedAt.Equal(wantSecondTime) {
		t.Fatalf("migrated send key b = %+v", gotB)
	}

	notification, err := st.GetNotification(ctx, "ntf_legacy")
	if err != nil {
		t.Fatalf("GetNotification(legacy) error = %v", err)
	}
	if notification.ApplicationID != "" || notification.ApplicationName != "" {
		t.Fatalf("legacy notification application = %q/%q, want empty", notification.ApplicationID, notification.ApplicationName)
	}

	var migrations int
	if err := st.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM schema_migrations WHERE version = '011_applications.sql'`).Scan(&migrations); err != nil {
		t.Fatalf("check migration 011: %v", err)
	}
	if migrations != 1 {
		t.Fatalf("migration 011 records = %d, want 1", migrations)
	}

	if err := st.Close(); err != nil {
		t.Fatalf("close upgraded store: %v", err)
	}
	reopened, err := Open(ctx, path, testStoreKey)
	if err != nil {
		t.Fatalf("reopen upgraded database: %v", err)
	}
	t.Cleanup(func() {
		if err := reopened.Close(); err != nil {
			t.Errorf("close reopened store: %v", err)
		}
	})
	if _, err := reopened.GetSendKeyByHash(ctx, "hash-a"); err != nil {
		t.Fatalf("legacy send key after reopen = %v", err)
	}
}

func TestMigrationUpgradesInitialSchema(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "legacy.db")

	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatalf("open legacy database: %v", err)
	}
	script, err := migrationFS.ReadFile("migrations/001_init.sql")
	if err != nil {
		t.Fatalf("read initial migration: %v", err)
	}
	if _, err := db.ExecContext(ctx, string(script)); err != nil {
		t.Fatalf("apply initial schema: %v", err)
	}

	createdAt := "2026-12-10T12:00:00.123456789Z"
	if _, err := db.ExecContext(ctx, `
		INSERT INTO channels (id, name, type, enabled, config, created_at, updated_at)
		VALUES ('ch_old', 'legacy-mail', 'email', 1,
			'{"host":"smtp.legacy.example","username":"legacy","password":"legacy-secret-password","from":"legacy@example.com","to":["ops@example.com"]}',
			?, ?)`,
		createdAt, createdAt); err != nil {
		t.Fatalf("insert legacy channel: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
		INSERT INTO notifications (id, title, content, severity, metadata, status, created_at, finished_at)
		VALUES ('ntf_old', 'legacy', 'body', 'info', '{}', 'success', ?, ?)`,
		createdAt, createdAt); err != nil {
		t.Fatalf("insert legacy notification: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
		INSERT INTO deliveries
			(id, notification_id, channel_id, channel_name, channel_type, status, error, created_at, finished_at)
		VALUES ('dlv_old', 'ntf_old', 'ch_old', 'legacy-log', 'log', 'success', '', ?, ?)`,
		createdAt, createdAt); err != nil {
		t.Fatalf("insert legacy delivery: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close legacy database: %v", err)
	}

	st, err := Open(ctx, path, testStoreKey)
	if err != nil {
		t.Fatalf("upgrade database: %v", err)
	}
	t.Cleanup(func() {
		if err := st.Close(); err != nil {
			t.Errorf("close store: %v", err)
		}
	})

	got, err := st.GetNotification(ctx, "ntf_old")
	if err != nil {
		t.Fatalf("get upgraded notification: %v", err)
	}
	wantTime, err := time.Parse(time.RFC3339Nano, createdAt)
	if err != nil {
		t.Fatalf("parse expected time: %v", err)
	}
	if !got.CreatedAt.Equal(wantTime) {
		t.Fatalf("created_at = %s, want %s", got.CreatedAt, wantTime)
	}
	if len(got.Deliveries) != 1 {
		t.Fatalf("deliveries = %+v", got.Deliveries)
	}
	if string(got.Deliveries[0].ChannelConfig) != "{}" {
		t.Fatalf("legacy delivery channel_config = %s, want {}", got.Deliveries[0].ChannelConfig)
	}

	if _, err := st.GetNotificationByIdempotencyKey(ctx, model.IdempotencyScope{}, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("idempotency lookup on upgraded database = %v, want ErrNotFound", err)
	}

	var rawConfig string
	if err := st.db.QueryRowContext(ctx, `SELECT config FROM channels WHERE id = 'ch_old'`).Scan(&rawConfig); err != nil {
		t.Fatalf("read encrypted legacy channel config: %v", err)
	}
	if !secure.IsEncrypted(rawConfig) || strings.Contains(rawConfig, "legacy-secret-password") || strings.Contains(rawConfig, "smtp.legacy.example") {
		t.Fatalf("legacy channel config was not encrypted during migration: %q", rawConfig)
	}
	channel, err := st.GetChannel(ctx, "ch_old")
	if err != nil {
		t.Fatalf("get upgraded channel: %v", err)
	}
	var target struct {
		SenderID string   `json:"sender_id"`
		To       []string `json:"to"`
	}
	if err := json.Unmarshal(channel.Config, &target); err != nil {
		t.Fatalf("decode migrated email target: %v\n%s", err, channel.Config)
	}
	if target.SenderID == "" || len(target.To) != 1 || target.To[0] != "ops@example.com" {
		t.Fatalf("migrated email target = %+v", target)
	}
	if strings.Contains(string(channel.Config), "legacy-secret-password") || strings.Contains(string(channel.Config), "smtp.legacy.example") {
		t.Fatalf("migrated email channel still contains SMTP sender fields: %s", channel.Config)
	}

	senders, err := st.ListSenders(ctx)
	if err != nil {
		t.Fatalf("ListSenders() error = %v", err)
	}
	if len(senders) != 1 || senders[0].ID != target.SenderID || senders[0].Name != "legacy-mail" {
		t.Fatalf("migrated senders = %+v, want one sender for channel", senders)
	}
	var senderCfg struct {
		Host     string `json:"host"`
		Username string `json:"username"`
		Password string `json:"password"`
		From     string `json:"from"`
		To       []string
	}
	if err := json.Unmarshal(senders[0].Config, &senderCfg); err != nil {
		t.Fatalf("decode migrated sender config: %v", err)
	}
	if senderCfg.Host != "smtp.legacy.example" || senderCfg.Password != "legacy-secret-password" || senderCfg.From != "legacy@example.com" || len(senderCfg.To) != 0 {
		t.Fatalf("migrated sender config = %+v", senderCfg)
	}
	var rawSenderConfig string
	if err := st.db.QueryRowContext(ctx, `SELECT config FROM senders WHERE id = ?`, senders[0].ID).Scan(&rawSenderConfig); err != nil {
		t.Fatalf("read raw sender config: %v", err)
	}
	if !secure.IsEncrypted(rawSenderConfig) || strings.Contains(rawSenderConfig, "legacy-secret-password") {
		t.Fatalf("sender config is not encrypted at rest: %q", rawSenderConfig)
	}

	// The old plaintext pages must not remain in the main database, free
	// pages, WAL or SHM after migration cleanup.
	for _, suffix := range []string{"", "-wal", "-shm"} {
		data, err := os.ReadFile(path + suffix)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			t.Fatalf("read database file %s: %v", path+suffix, err)
		}
		for _, plaintext := range []string{"legacy-secret-password", "smtp.legacy.example", "ops@example.com"} {
			if bytes.Contains(data, []byte(plaintext)) {
				t.Fatalf("database file %s still contains plaintext %q after migration cleanup", path+suffix, plaintext)
			}
		}
	}

	var markerCount int
	if err := st.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM storage_meta WHERE key = ?`, channelConfigCleanupMarker).Scan(&markerCount); err != nil {
		t.Fatalf("read cleanup marker: %v", err)
	}
	if markerCount != 1 {
		t.Fatalf("cleanup marker count = %d, want 1", markerCount)
	}
}

func createLegacyDatabaseBefore(t *testing.T, path, beforeVersion string) *sql.DB {
	t.Helper()
	ctx := context.Background()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatalf("open legacy database: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
		CREATE TABLE schema_migrations (
			version    TEXT PRIMARY KEY,
			applied_at TEXT NOT NULL
		)`); err != nil {
		t.Fatalf("create schema_migrations: %v", err)
	}
	entries, err := fs.ReadDir(migrationFS, "migrations")
	if err != nil {
		t.Fatalf("read migrations: %v", err)
	}
	for _, entry := range entries {
		version := entry.Name()
		if version >= beforeVersion {
			continue
		}
		script, err := migrationFS.ReadFile("migrations/" + version)
		if err != nil {
			t.Fatalf("read migration %s: %v", version, err)
		}
		if _, err := db.ExecContext(ctx, string(script)); err != nil {
			t.Fatalf("apply migration %s: %v", version, err)
		}
		if _, err := db.ExecContext(ctx,
			`INSERT INTO schema_migrations (version, applied_at) VALUES (?, ?)`,
			version, "2026-12-17T00:00:00.000000000Z"); err != nil {
			t.Fatalf("record migration %s: %v", version, err)
		}
	}
	return db
}

func TestMigration012ApplicationControlsAndKeyUsage(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "migration012.db")
	db := createLegacyDatabaseBefore(t, path, "012_application_disable_key_usage.sql")
	createdAt := "2026-12-17T00:00:00.123456789Z"
	if _, err := db.ExecContext(ctx, `
		INSERT INTO applications (id, name, created_at, updated_at)
		VALUES ('app_legacy', 'Legacy', ?, ?)`, createdAt, createdAt); err != nil {
		t.Fatalf("insert legacy application: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
		INSERT INTO send_keys (id, application_id, name, key_hash, key_hint, allowed_channels, expires_at, created_at)
		VALUES ('snd_legacy', 'app_legacy', 'legacy-key', 'legacy-hash', 'nh_send_…abcd', '[]', NULL, ?)`,
		createdAt); err != nil {
		t.Fatalf("insert legacy send key: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close legacy db: %v", err)
	}
	st, err := Open(ctx, path, testStoreKey)
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	app, err := st.GetApplication(ctx, "app_legacy")
	if err != nil || !app.Enabled {
		t.Fatalf("migrated application = %+v, %v, want enabled", app, err)
	}
	key, err := st.GetSendKeyByID(ctx, "snd_legacy")
	if err != nil {
		t.Fatalf("GetSendKeyByID() error = %v", err)
	}
	if key.LastUsedAt != nil || key.UseCount != 0 {
		t.Fatalf("legacy key usage = %+v", key)
	}
	var count int
	if err := st.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM schema_migrations WHERE version = '012_application_disable_key_usage.sql'`).Scan(&count); err != nil {
		t.Fatalf("check migration 012: %v", err)
	}
	if count != 1 {
		t.Fatalf("migration 012 count = %d, want 1", count)
	}
}

func TestMigration013ScopesIdempotencyKeys(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "migration013.db")
	db := createLegacyDatabaseBefore(t, path, "013_idempotency_scope.sql")
	if err := db.Close(); err != nil {
		t.Fatalf("close legacy db: %v", err)
	}
	st, err := Open(ctx, path, testStoreKey)
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	var count int
	if err := st.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM schema_migrations WHERE version = '013_idempotency_scope.sql'`).Scan(&count); err != nil {
		t.Fatalf("check migration 013: %v", err)
	}
	if count != 1 {
		t.Fatalf("migration 013 count = %d, want 1", count)
	}
	now := time.Now().UTC().Truncate(time.Microsecond)
	for _, app := range []*model.Application{
		{ID: "app_a", Name: "A 应用", Enabled: true, CreatedAt: now, UpdatedAt: now},
		{ID: "app_b", Name: "B 应用", Enabled: true, CreatedAt: now, UpdatedAt: now},
	} {
		if err := st.CreateApplication(ctx, app); err != nil {
			t.Fatalf("CreateApplication(%s): %v", app.ID, err)
		}
	}
	insert := func(id, appID string) error {
		return st.CreateNotification(ctx, &model.Notification{
			ID: id, ApplicationID: appID, Title: id, Content: "body",
			Severity: model.SeverityInfo, Metadata: json.RawMessage(`{}`),
			Status: model.StatusSuccess, IdempotencyKey: "same-key", CreatedAt: now,
		}, []model.Delivery{})
	}
	if err := insert("ntf_a", "app_a"); err != nil {
		t.Fatalf("insert app_a: %v", err)
	}
	if err := insert("ntf_b", "app_b"); err != nil {
		t.Fatalf("insert app_b: %v", err)
	}
	if err := insert("ntf_a_dup", "app_a"); err == nil {
		t.Fatal("duplicate idempotency key in same scope succeeded, want error")
	}
	got, err := st.GetNotificationByIdempotencyKey(ctx, model.IdempotencyScope{ApplicationID: "app_a"}, "same-key")
	if err != nil || got.ID != "ntf_a" {
		t.Fatalf("GetNotificationByIdempotencyKey(app_a) = %+v, %v", got, err)
	}
}

func TestMigration014BackfillsDeliveryAttempts(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "migration014.db")
	db := createLegacyDatabaseBefore(t, path, "014_delivery_attempts.sql")
	createdAt := "2026-12-17T01:00:00.000000000Z"
	finishedAt := "2026-12-17T01:00:02.000000000Z"
	if _, err := db.ExecContext(ctx, `
		INSERT INTO notifications (id, title, content, severity, metadata, status, created_at, finished_at)
		VALUES ('ntf_attempts', 'legacy', 'body', 'info', '{}', 'partial', ?, ?)`,
		createdAt, finishedAt); err != nil {
		t.Fatalf("insert legacy notification: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
		INSERT INTO deliveries (id, notification_id, channel_id, channel_name, channel_type, channel_config, status, error, created_at, finished_at)
		VALUES ('dlv_ok', 'ntf_attempts', 'ch_1', 'log', 'log', '{}', 'success', '', ?, ?),
		       ('dlv_fail', 'ntf_attempts', 'ch_2', 'mail', 'email', '{}', 'failed', 'boom', ?, ?)`,
		createdAt, finishedAt, createdAt, finishedAt); err != nil {
		t.Fatalf("insert legacy deliveries: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close legacy db: %v", err)
	}
	st, err := Open(ctx, path, testStoreKey)
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	var count int
	if err := st.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM schema_migrations WHERE version = '014_delivery_attempts.sql'`).Scan(&count); err != nil {
		t.Fatalf("check migration 014: %v", err)
	}
	if count != 1 {
		t.Fatalf("migration 014 count = %d, want 1", count)
	}
	notification, err := st.GetNotification(ctx, "ntf_attempts")
	if err != nil {
		t.Fatalf("GetNotification() error = %v", err)
	}
	if len(notification.Deliveries) != 2 {
		t.Fatalf("deliveries = %+v", notification.Deliveries)
	}
	for _, delivery := range notification.Deliveries {
		if len(delivery.Attempts) != 1 {
			t.Fatalf("delivery %s attempts = %+v, want 1", delivery.ID, delivery.Attempts)
		}
		attempt := delivery.Attempts[0]
		if attempt.Attempt != 1 || attempt.Status != delivery.Status || attempt.Error != delivery.Error ||
			!attempt.StartedAt.Equal(delivery.CreatedAt) {
			t.Fatalf("delivery %s attempt = %+v, delivery = %+v", delivery.ID, attempt, delivery)
		}
		if delivery.FinishedAt == nil || attempt.FinishedAt == nil || !attempt.FinishedAt.Equal(*delivery.FinishedAt) {
			t.Fatalf("delivery %s finished_at mismatch: attempt=%v delivery=%v", delivery.ID, attempt.FinishedAt, delivery.FinishedAt)
		}
	}
}

func TestMigration015AddsSendRoutesAndPreservesLegacyScopes(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "migration015.db")
	db := createLegacyDatabaseBefore(t, path, "015_send_routes.sql")
	createdAt := "2026-12-17T02:00:00.123456789Z"
	finishedAt := "2026-12-17T02:00:01.123456789Z"
	for _, app := range []struct{ id, name string }{
		{"app_a", "A 应用"},
		{"app_b", "B 应用"},
	} {
		if _, err := db.ExecContext(ctx, `
			INSERT INTO applications (id, name, created_at, updated_at)
			VALUES (?, ?, ?, ?)`, app.id, app.name, createdAt, createdAt); err != nil {
			t.Fatalf("insert legacy application %s: %v", app.id, err)
		}
	}
	if _, err := db.ExecContext(ctx, `
		INSERT INTO channels (id, name, type, enabled, config, created_at, updated_at)
		VALUES ('ch_log', 'log', 'log', 1, '{}', ?, ?)`, createdAt, createdAt); err != nil {
		t.Fatalf("insert legacy channel: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
		INSERT INTO send_keys (id, application_id, name, key_hash, key_hint, allowed_channels, expires_at, created_at)
		VALUES ('snd_legacy', 'app_a', 'legacy', 'legacy-hash', 'nh_send_…1234', '[]', NULL, ?)`,
		createdAt); err != nil {
		t.Fatalf("insert legacy send key: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
		INSERT INTO notifications
			(id, application_id, title, content, severity, metadata, status, idempotency_key, idempotency_fingerprint, created_at, finished_at)
		VALUES
			('ntf_app_a', 'app_a', 'legacy a', 'body', 'info', '{}', 'success', 'old-key', 'fp', ?, ?),
			('ntf_app_b', 'app_b', 'legacy b', 'body', 'info', '{}', 'success', 'old-key', 'fp', ?, ?),
			('ntf_admin', NULL, 'legacy admin', 'body', 'info', '{}', 'success', 'old-key', 'fp', ?, ?)`,
		createdAt, finishedAt, createdAt, finishedAt, createdAt, finishedAt); err != nil {
		t.Fatalf("insert legacy notifications: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
		INSERT INTO deliveries
			(id, notification_id, channel_id, channel_name, channel_type, channel_config, status, error, created_at, finished_at)
		VALUES ('dlv_legacy', 'ntf_app_a', 'ch_log', 'log', 'log', '{}', 'success', '', ?, ?)`,
		createdAt, finishedAt); err != nil {
		t.Fatalf("insert legacy delivery: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close legacy database: %v", err)
	}

	st, err := Open(ctx, path, testStoreKey)
	if err != nil {
		t.Fatalf("open migrated database: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	var count int
	if err := st.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM schema_migrations WHERE version = '015_send_routes.sql'`).Scan(&count); err != nil {
		t.Fatalf("check migration 015: %v", err)
	}
	if count != 1 {
		t.Fatalf("migration 015 count = %d, want 1", count)
	}

	legacyKey, err := st.GetSendKeyByID(ctx, "snd_legacy")
	if err != nil {
		t.Fatalf("GetSendKeyByID(legacy): %v", err)
	}
	if legacyKey.RouteID != "" || legacyKey.RouteName != "" {
		t.Fatalf("legacy send key route = %q/%q, want empty", legacyKey.RouteID, legacyKey.RouteName)
	}
	var rawAllowed string
	if err := st.db.QueryRowContext(ctx, `SELECT allowed_channels FROM send_keys WHERE id = 'snd_legacy'`).Scan(&rawAllowed); err != nil {
		t.Fatalf("read preserved allowed_channels column: %v", err)
	}
	if rawAllowed != "[]" {
		t.Fatalf("legacy allowed_channels column = %q, want unchanged []", rawAllowed)
	}

	legacyNotification, err := st.GetNotification(ctx, "ntf_app_a")
	if err != nil {
		t.Fatalf("GetNotification(legacy): %v", err)
	}
	if legacyNotification.RouteID != "" || legacyNotification.RouteName != "" {
		t.Fatalf("legacy notification route = %q/%q, want empty", legacyNotification.RouteID, legacyNotification.RouteName)
	}
	if len(legacyNotification.Deliveries) != 1 || legacyNotification.Deliveries[0].SkipReason != "" ||
		legacyNotification.Deliveries[0].Status != model.DeliveryStatusSuccess {
		t.Fatalf("legacy deliveries = %+v", legacyNotification.Deliveries)
	}

	for _, tc := range []struct {
		scope  model.IdempotencyScope
		wantID string
	}{
		{model.IdempotencyScope{ApplicationID: "app_a"}, "ntf_app_a"},
		{model.IdempotencyScope{ApplicationID: "app_b"}, "ntf_app_b"},
		{model.IdempotencyScope{}, "ntf_admin"},
	} {
		got, err := st.GetNotificationByIdempotencyKey(ctx, tc.scope, "old-key")
		if err != nil || got.ID != tc.wantID {
			t.Fatalf("legacy lookup %+v = %+v, %v; want %s", tc.scope, got, err, tc.wantID)
		}
	}

	now := time.Now().UTC().Truncate(time.Microsecond)
	for _, route := range []*model.SendRoute{
		{ID: "route_a", ApplicationID: "app_a", Name: "alerts", Enabled: true, CreatedAt: now, UpdatedAt: now},
		{ID: "route_b", ApplicationID: "app_b", Name: "alerts", Enabled: true, CreatedAt: now, UpdatedAt: now},
	} {
		if err := st.CreateRoute(ctx, route); err != nil {
			t.Fatalf("CreateRoute(%s): %v", route.ID, err)
		}
	}
	insertRouteNotification := func(id, appID, routeID, key string) error {
		return st.CreateNotification(ctx, &model.Notification{
			ID: id, ApplicationID: appID, RouteID: routeID,
			Title: id, Content: "body", Severity: model.SeverityInfo,
			Metadata: json.RawMessage(`{}`), Status: model.StatusSuccess,
			IdempotencyKey: key, CreatedAt: now,
		}, nil)
	}
	if err := insertRouteNotification("ntf_route_a", "app_a", "route_a", "old-key"); err != nil {
		t.Fatalf("insert route_a notification reusing legacy app key: %v", err)
	}
	if err := insertRouteNotification("ntf_route_b", "app_b", "route_b", "old-key"); err != nil {
		t.Fatalf("insert route_b notification reusing same key: %v", err)
	}
	if err := insertRouteNotification("ntf_route_a_dup", "app_a", "route_a", "old-key"); err == nil {
		t.Fatal("duplicate route-scoped idempotency key succeeded")
	}
	for _, tc := range []struct {
		scope  model.IdempotencyScope
		wantID string
	}{
		{model.IdempotencyScope{RouteID: "route_a"}, "ntf_route_a"},
		{model.IdempotencyScope{RouteID: "route_b"}, "ntf_route_b"},
		// Legacy rows remain in their pre-upgrade application/admin scopes.
		{model.IdempotencyScope{ApplicationID: "app_a"}, "ntf_app_a"},
		{model.IdempotencyScope{}, "ntf_admin"},
	} {
		got, err := st.GetNotificationByIdempotencyKey(ctx, tc.scope, "old-key")
		if err != nil || got.ID != tc.wantID {
			t.Fatalf("post-migration lookup %+v = %+v, %v; want %s", tc.scope, got, err, tc.wantID)
		}
	}

	if err := st.DeleteChannel(ctx, "ch_log"); err != nil {
		t.Fatalf("DeleteChannel(unbound): %v", err)
	}
	// Keep the bindings table reachable by adding a new channel and route binding.
	if err := st.CreateChannel(ctx, &model.Channel{
		ID: "ch_new", Name: "new-log", Type: model.ChannelTypeLog, Enabled: true,
		Config: json.RawMessage(`{}`), CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("CreateChannel(new): %v", err)
	}
	route, err := st.GetRoute(ctx, "route_a")
	if err != nil {
		t.Fatalf("GetRoute(route_a): %v", err)
	}
	route.Channels = []model.RouteChannel{{ChannelID: "ch_new", MinSeverity: model.SeverityInfo}}
	route.UpdatedAt = now.Add(time.Minute)
	if err := st.UpdateRoute(ctx, route, true); err != nil {
		t.Fatalf("UpdateRoute(route_a bindings): %v", err)
	}
	inUse, err := st.RouteChannelInUse(ctx, "ch_new")
	if err != nil || !inUse {
		t.Fatalf("RouteChannelInUse(ch_new) = %v, %v, want true", inUse, err)
	}
}

func TestMigration016QQBotAccountsPreservesExistingData(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "migration016.db")
	db := createLegacyDatabaseBefore(t, path, "016_qq_bot_accounts.sql")
	createdAt := "2026-12-31T00:00:00.123456789Z"
	if _, err := db.ExecContext(ctx, `
		INSERT INTO channels (id, name, type, enabled, config, created_at, updated_at)
		VALUES ('ch_legacy', 'legacy-log', 'log', 1, '{}', ?, ?)`, createdAt, createdAt); err != nil {
		t.Fatalf("insert legacy channel: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close legacy database: %v", err)
	}

	st, err := Open(ctx, path, testStoreKey)
	if err != nil {
		t.Fatalf("open migrated database: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	var count int
	if err := st.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM schema_migrations WHERE version = '016_qq_bot_accounts.sql'`).Scan(&count); err != nil {
		t.Fatalf("check migration 016: %v", err)
	}
	if count != 1 {
		t.Fatalf("migration 016 count = %d, want 1", count)
	}
	if _, err := st.GetChannel(ctx, "ch_legacy"); err != nil {
		t.Fatalf("legacy channel after migration: %v", err)
	}

	var columns int
	rows, err := st.db.QueryContext(ctx, `PRAGMA table_info(qq_bot_accounts)`)
	if err != nil {
		t.Fatalf("pragma table_info: %v", err)
	}
	for rows.Next() {
		columns++
	}
	if err := rows.Close(); err != nil {
		t.Fatalf("close table_info rows: %v", err)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("table_info rows: %v", err)
	}
	if columns != 6 {
		t.Fatalf("qq_bot_accounts columns = %d, want 6", columns)
	}

	now := time.Now().UTC().Truncate(time.Microsecond)
	if err := st.CreateQQBotAccount(ctx, &model.QQBotAccount{
		ID: "qqa_legacy_db", Name: "ops", AppID: "1000000001",
		ClientSecret: "secret", CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("CreateQQBotAccount() on migrated database: %v", err)
	}
	if err := st.CreateQQBotAccount(ctx, &model.QQBotAccount{
		ID: "qqa_duplicate_name", Name: "ops", AppID: "1000000002",
		ClientSecret: "secret2", CreatedAt: now, UpdatedAt: now,
	}); !errors.Is(err, ErrConflict) {
		t.Fatalf("migrated unique name constraint error = %v, want ErrConflict", err)
	}
	if err := st.CreateQQBotAccount(ctx, &model.QQBotAccount{
		ID: "qqa_duplicate_appid", Name: "other", AppID: "1000000001",
		ClientSecret: "secret3", CreatedAt: now, UpdatedAt: now,
	}); !errors.Is(err, ErrConflict) {
		t.Fatalf("migrated unique app_id constraint error = %v, want ErrConflict", err)
	}
}

func TestMigration017RouteDeliveryModePreservesLegacyData(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "migration017.db")
	db := createLegacyDatabaseBefore(t, path, "017_route_delivery_mode.sql")
	createdAt := "2026-12-31T16:00:00.123456789Z"
	finishedAt := "2026-12-31T16:00:01.123456789Z"
	if _, err := db.ExecContext(ctx, `
		INSERT INTO applications (id, name, created_at, updated_at)
		VALUES ('app_legacy', 'Legacy', ?, ?)`, createdAt, createdAt); err != nil {
		t.Fatalf("insert legacy app: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
		INSERT INTO channels (id, name, type, enabled, config, created_at, updated_at)
		VALUES ('ch_legacy', 'legacy-log', 'log', 1, '{}', ?, ?)`, createdAt, createdAt); err != nil {
		t.Fatalf("insert legacy channel: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
		INSERT INTO send_routes (id, application_id, name, enabled, created_at, updated_at)
		VALUES ('route_legacy', 'app_legacy', 'legacy-route', 1, ?, ?)`, createdAt, createdAt); err != nil {
		t.Fatalf("insert legacy route: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
		INSERT INTO send_route_channels (route_id, channel_id, min_severity)
		VALUES ('route_legacy', 'ch_legacy', 'info')`); err != nil {
		t.Fatalf("insert legacy route binding: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
		INSERT INTO notifications
			(id, application_id, route_id, title, content, severity, metadata, status, created_at, finished_at)
		VALUES ('ntf_legacy', 'app_legacy', 'route_legacy', 'legacy', 'body', 'info', '{}', 'success', ?, ?)`,
		createdAt, finishedAt); err != nil {
		t.Fatalf("insert legacy notification: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
		INSERT INTO deliveries
			(id, notification_id, channel_id, channel_name, channel_type, channel_config, status, error, created_at, finished_at)
		VALUES ('dlv_legacy', 'ntf_legacy', 'ch_legacy', 'legacy-log', 'log', '{}', 'success', '', ?, ?)`,
		createdAt, finishedAt); err != nil {
		t.Fatalf("insert legacy delivery: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close legacy database: %v", err)
	}

	st, err := Open(ctx, path, testStoreKey)
	if err != nil {
		t.Fatalf("open migrated database: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	var count int
	if err := st.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM schema_migrations WHERE version = '017_route_delivery_mode.sql'`).Scan(&count); err != nil {
		t.Fatalf("check migration 017: %v", err)
	}
	if count != 1 {
		t.Fatalf("migration 017 count = %d, want 1", count)
	}

	route, err := st.GetRoute(ctx, "route_legacy")
	if err != nil {
		t.Fatalf("GetRoute(legacy): %v", err)
	}
	if route.DeliveryMode != model.DeliveryModeBroadcast || len(route.Channels) != 1 || route.Channels[0].Position != 0 {
		t.Fatalf("legacy route after migration = %+v", route)
	}
	notification, err := st.GetNotification(ctx, "ntf_legacy")
	if err != nil {
		t.Fatalf("GetNotification(legacy): %v", err)
	}
	if notification.DeliveryMode != model.DeliveryModeBroadcast || len(notification.Deliveries) != 1 ||
		notification.Deliveries[0].Position != 0 {
		t.Fatalf("legacy notification after migration = %+v", notification)
	}

	// New failover data round-trips after migration.
	now := time.Now().UTC().Truncate(time.Microsecond)
	newRoute := &model.SendRoute{
		ID: "route_new", ApplicationID: "app_legacy", Name: "new-failover", Enabled: true,
		DeliveryMode: model.DeliveryModeFailover,
		Channels:     []model.RouteChannel{{ChannelID: "ch_legacy", MinSeverity: model.SeverityInfo, Position: 1}},
		CreatedAt:    now, UpdatedAt: now,
	}
	if err := st.CreateRoute(ctx, newRoute); err != nil {
		t.Fatalf("CreateRoute(new failover): %v", err)
	}
	newNotification := &model.Notification{
		ID: "ntf_new", ApplicationID: "app_legacy", RouteID: "route_new", Title: "new", Content: "body",
		Severity: model.SeverityInfo, Metadata: json.RawMessage(`{}`), Status: model.StatusSuccess,
		DeliveryMode: model.DeliveryModeFailover, CreatedAt: now, FinishedAt: &now,
	}
	if err := st.CreateNotification(ctx, newNotification, []model.Delivery{{
		ID: "dlv_new", NotificationID: "ntf_new", ChannelID: "ch_legacy", ChannelName: "legacy-log",
		ChannelType: model.ChannelTypeLog, ChannelConfig: json.RawMessage(`{}`),
		Status: model.DeliveryStatusSuccess, Position: 1, CreatedAt: now, FinishedAt: &now,
	}}); err != nil {
		t.Fatalf("CreateNotification(new failover): %v", err)
	}
}
