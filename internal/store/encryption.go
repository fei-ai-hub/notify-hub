package store

import (
	"context"
	"encoding/json"
	"fmt"

	"notify-hub/internal/model"
	"notify-hub/internal/secure"
)

const channelConfigCleanupMarker = "channel_config_encryption_cleaned_v1"

// encryptLegacyChannelConfigs encrypts plaintext channel configs left by
// versions before at-rest encryption was introduced. Existing encrypted
// values are decrypted with the active key to fail startup early on a wrong
// key rather than discovering the mismatch during a later request. The return
// value reports whether any legacy rows were migrated.
func (s *SQLiteStore) encryptLegacyChannelConfigs(ctx context.Context) (bool, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, fmt.Errorf("begin channel config encryption transaction: %w", err)
	}
	defer tx.Rollback()

	rows, err := tx.QueryContext(ctx, `SELECT id, config FROM channels`)
	if err != nil {
		return false, fmt.Errorf("read channel configs: %w", err)
	}
	type legacyConfig struct {
		id     string
		config string
	}
	var configs []legacyConfig
	for rows.Next() {
		var item legacyConfig
		if err := rows.Scan(&item.id, &item.config); err != nil {
			rows.Close()
			return false, fmt.Errorf("scan channel config: %w", err)
		}
		configs = append(configs, item)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return false, fmt.Errorf("read channel configs: %w", err)
	}
	if err := rows.Close(); err != nil {
		return false, fmt.Errorf("close channel config rows: %w", err)
	}

	migrated := false
	for _, item := range configs {
		if secure.IsEncrypted(item.config) {
			if _, err := s.cipher.Decrypt(item.config); err != nil {
				return false, fmt.Errorf("decrypt existing channel config %s with NOTIFY_SECRET_KEY: %w", item.id, err)
			}
			continue
		}
		encrypted, err := s.encryptChannelConfig(json.RawMessage(item.config))
		if err != nil {
			return false, fmt.Errorf("encrypt channel config %s: %w", item.id, err)
		}
		if _, err := tx.ExecContext(ctx, `UPDATE channels SET config = ? WHERE id = ?`, encrypted, item.id); err != nil {
			return false, fmt.Errorf("update channel config %s: %w", item.id, err)
		}
		migrated = true
	}

	if err := tx.Commit(); err != nil {
		return false, fmt.Errorf("commit channel config encryption: %w", err)
	}
	return migrated, nil
}

// cleanupChannelConfigRemnants removes old plaintext pages left in SQLite main
// file, free pages and WAL after encrypting legacy channel configs. The marker
// makes the VACUUM one-time for fresh installations while still forcing a new
// cleanup whenever another legacy row is migrated (force=true).
func (s *SQLiteStore) cleanupChannelConfigRemnants(ctx context.Context, force bool) error {
	var markerCount int
	if err := s.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM storage_meta WHERE key = ?`, channelConfigCleanupMarker).Scan(&markerCount); err != nil {
		return fmt.Errorf("check channel config cleanup marker: %w", err)
	}
	if markerCount > 0 && !force {
		return nil
	}

	if _, err := s.db.ExecContext(ctx, `VACUUM`); err != nil {
		return fmt.Errorf("vacuum database after channel config encryption: %w", err)
	}
	if _, err := s.db.ExecContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`); err != nil {
		return fmt.Errorf("checkpoint WAL after channel config encryption: %w", err)
	}
	if _, err := s.db.ExecContext(ctx, `
		INSERT INTO storage_meta (key, value) VALUES (?, 'done')
		ON CONFLICT(key) DO UPDATE SET value = excluded.value`,
		channelConfigCleanupMarker); err != nil {
		return fmt.Errorf("record channel config cleanup: %w", err)
	}
	return nil
}

func (s *SQLiteStore) encryptChannelConfig(raw json.RawMessage) (string, error) {
	plaintext := jsonOrEmpty(raw)
	encrypted, err := s.cipher.Encrypt([]byte(plaintext))
	if err != nil {
		return "", fmt.Errorf("encrypt channel config: %w", err)
	}
	return encrypted, nil
}

func (s *SQLiteStore) decryptChannelConfig(channel *model.Channel) error {
	plaintext, err := s.cipher.Decrypt(string(channel.Config))
	if err != nil {
		return fmt.Errorf("decrypt channel config %s: %w", channel.ID, err)
	}
	channel.Config = json.RawMessage(plaintext)
	return nil
}
