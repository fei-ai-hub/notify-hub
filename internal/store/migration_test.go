package store

import (
	"context"
	"database/sql"
	"errors"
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
		VALUES ('ch_old', 'legacy-log', 'log', 1, '{"level":"info"}', ?, ?)`,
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
	if !secure.IsEncrypted(rawConfig) || strings.Contains(rawConfig, "legacy-log") || strings.Contains(rawConfig, `"level"`) {
		t.Fatalf("legacy channel config was not encrypted during migration: %q", rawConfig)
	}
	channel, err := st.GetChannel(ctx, "ch_old")
	if err != nil {
		t.Fatalf("get upgraded channel: %v", err)
	}
	if string(channel.Config) != `{"level":"info"}` {
		t.Fatalf("decrypted legacy channel config = %s", channel.Config)
	}
}
