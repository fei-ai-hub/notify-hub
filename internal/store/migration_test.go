package store

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"notify-hub/internal/secure"
)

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
	wantConfig := `{"host":"smtp.legacy.example","username":"legacy","password":"legacy-secret-password","from":"legacy@example.com","to":["ops@example.com"]}`
	if string(channel.Config) != wantConfig {
		t.Fatalf("decrypted legacy channel config = %s, want %s", channel.Config, wantConfig)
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
