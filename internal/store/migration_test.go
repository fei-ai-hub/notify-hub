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
		len(sendKey.AllowedChannels) != 1 || sendKey.AllowedChannels[0] != "ch_a" || sendKey.ExpiresAt != nil {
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

	if _, err := st.GetNotificationByIdempotencyKey(ctx, "missing"); !errors.Is(err, ErrNotFound) {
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
