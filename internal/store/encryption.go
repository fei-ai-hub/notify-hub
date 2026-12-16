package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"notify-hub/internal/model"
	"notify-hub/internal/secure"
)

const channelConfigCleanupMarker = "channel_config_encryption_cleaned_v1"

type legacyEmailConfig struct {
	Host     string   `json:"host"`
	Port     int      `json:"port"`
	Username string   `json:"username"`
	Password string   `json:"password"`
	From     string   `json:"from"`
	To       []string `json:"to"`
	TLSMode  string   `json:"tls_mode"`
}

// migrateLegacyEmailChannels converts email channels that still embed SMTP
// credentials into a shared sender plus a sender_id/to channel target. It
// handles both plaintext configs (old releases) and encrypted inline configs
// (v0.3.1/v0.3.2), and deduplicates identical sender settings within the
// migration.
func (s *SQLiteStore) migrateLegacyEmailChannels(ctx context.Context) (bool, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, fmt.Errorf("begin legacy email channel migration: %w", err)
	}
	defer tx.Rollback()

	rows, err := tx.QueryContext(ctx, `SELECT id, name, config FROM channels WHERE type = 'email'`)
	if err != nil {
		return false, fmt.Errorf("read email channels: %w", err)
	}
	type emailChannelRow struct {
		id     string
		name   string
		config string
	}
	var channels []emailChannelRow
	for rows.Next() {
		var item emailChannelRow
		if err := rows.Scan(&item.id, &item.name, &item.config); err != nil {
			rows.Close()
			return false, fmt.Errorf("scan email channel: %w", err)
		}
		channels = append(channels, item)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return false, fmt.Errorf("read email channels: %w", err)
	}
	if err := rows.Close(); err != nil {
		return false, fmt.Errorf("close email channel rows: %w", err)
	}

	migrated := false
	senderByConfig := make(map[string]string)
	now := time.Now().UTC()
	for _, item := range channels {
		plaintext, err := s.decryptStoredConfig(item.config)
		if err != nil {
			return false, fmt.Errorf("decrypt email channel %s config: %w", item.id, err)
		}
		var obj map[string]json.RawMessage
		if err := json.Unmarshal(plaintext, &obj); err != nil {
			return false, fmt.Errorf("parse email channel %s config: %w", item.id, err)
		}
		if _, ok := obj["sender_id"]; ok {
			continue
		}

		var legacy legacyEmailConfig
		if err := json.Unmarshal(plaintext, &legacy); err != nil {
			return false, fmt.Errorf("parse legacy email channel %s config: %w", item.id, err)
		}
		if strings.TrimSpace(legacy.Host) == "" || len(legacy.To) == 0 {
			return false, fmt.Errorf("legacy email channel %s config is missing host or recipients", item.id)
		}
		if legacy.Port == 0 {
			legacy.Port = 587
		}
		if strings.TrimSpace(legacy.TLSMode) == "" {
			legacy.TLSMode = "starttls"
		}
		senderObject := map[string]any{
			"host":     legacy.Host,
			"port":     legacy.Port,
			"from":     legacy.From,
			"tls_mode": legacy.TLSMode,
		}
		if legacy.Username != "" || legacy.Password != "" {
			senderObject["username"] = legacy.Username
			senderObject["password"] = legacy.Password
		}
		senderConfig, err := json.Marshal(senderObject)
		if err != nil {
			return false, fmt.Errorf("encode migrated sender config for channel %s: %w", item.id, err)
		}

		key := string(senderConfig)
		senderID, ok := senderByConfig[key]
		if !ok {
			senderID = uuid.NewString()
			senderName, err := uniqueSenderNameTx(ctx, tx, item.name)
			if err != nil {
				return false, err
			}
			encryptedSender, err := s.cipher.Encrypt(senderConfig)
			if err != nil {
				return false, fmt.Errorf("encrypt migrated sender config: %w", err)
			}
			if _, err := tx.ExecContext(ctx, `
				INSERT INTO senders (id, name, config, created_at, updated_at)
				VALUES (?, ?, ?, ?, ?)`,
				senderID,
				senderName,
				encryptedSender,
				formatTimestamp(now),
				formatTimestamp(now),
			); err != nil {
				return false, mapConstraintError(err)
			}
			senderByConfig[key] = senderID
		}

		targetConfig, err := json.Marshal(map[string]any{
			"sender_id": senderID,
			"to":        legacy.To,
		})
		if err != nil {
			return false, fmt.Errorf("encode migrated email target for channel %s: %w", item.id, err)
		}
		encryptedTarget, err := s.cipher.Encrypt(targetConfig)
		if err != nil {
			return false, fmt.Errorf("encrypt migrated email target for channel %s: %w", item.id, err)
		}
		if _, err := tx.ExecContext(ctx,
			`UPDATE channels SET config = ? WHERE id = ?`, encryptedTarget, item.id); err != nil {
			return false, fmt.Errorf("update migrated email channel %s: %w", item.id, err)
		}
		migrated = true
	}
	if err := tx.Commit(); err != nil {
		return false, fmt.Errorf("commit legacy email channel migration: %w", err)
	}
	return migrated, nil
}

func uniqueSenderNameTx(ctx context.Context, tx *sql.Tx, base string) (string, error) {
	base = strings.TrimSpace(base)
	if base == "" {
		base = "sender"
	}
	candidate := base
	for i := 1; ; i++ {
		var count int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM senders WHERE name = ?`, candidate).Scan(&count); err != nil {
			return "", fmt.Errorf("check sender name %q: %w", candidate, err)
		}
		if count == 0 {
			return candidate, nil
		}
		candidate = fmt.Sprintf("%s-%d", base, i+1)
	}
}

func (s *SQLiteStore) decryptStoredConfig(raw string) ([]byte, error) {
	if secure.IsEncrypted(raw) {
		return s.cipher.Decrypt(raw)
	}
	return []byte(raw), nil
}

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

// encryptLegacySenderConfigs applies the same at-rest encryption migration and
// active-key validation to shared email sender configs. Without this check a
// deployment whose only sensitive rows are senders could start successfully
// with a mismatched NOTIFY_SECRET_KEY and fail only when delivery is attempted.
func (s *SQLiteStore) encryptLegacySenderConfigs(ctx context.Context) (bool, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, fmt.Errorf("begin sender config encryption transaction: %w", err)
	}
	defer tx.Rollback()

	rows, err := tx.QueryContext(ctx, `SELECT id, config FROM senders`)
	if err != nil {
		return false, fmt.Errorf("read sender configs: %w", err)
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
			return false, fmt.Errorf("scan sender config: %w", err)
		}
		configs = append(configs, item)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return false, fmt.Errorf("read sender configs: %w", err)
	}
	if err := rows.Close(); err != nil {
		return false, fmt.Errorf("close sender config rows: %w", err)
	}

	migrated := false
	for _, item := range configs {
		if secure.IsEncrypted(item.config) {
			if _, err := s.cipher.Decrypt(item.config); err != nil {
				return false, fmt.Errorf("decrypt existing sender config %s with NOTIFY_SECRET_KEY: %w", item.id, err)
			}
			continue
		}
		encrypted, err := s.encryptConfigValue(json.RawMessage(item.config))
		if err != nil {
			return false, fmt.Errorf("encrypt sender config %s: %w", item.id, err)
		}
		if _, err := tx.ExecContext(ctx, `UPDATE senders SET config = ? WHERE id = ?`, encrypted, item.id); err != nil {
			return false, fmt.Errorf("update sender config %s: %w", item.id, err)
		}
		migrated = true
	}

	if err := tx.Commit(); err != nil {
		return false, fmt.Errorf("commit sender config encryption: %w", err)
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

func (s *SQLiteStore) encryptConfigValue(raw json.RawMessage) (string, error) {
	plaintext := jsonOrEmpty(raw)
	encrypted, err := s.cipher.Encrypt([]byte(plaintext))
	if err != nil {
		return "", fmt.Errorf("encrypt config: %w", err)
	}
	return encrypted, nil
}

func (s *SQLiteStore) encryptChannelConfig(raw json.RawMessage) (string, error) {
	return s.encryptConfigValue(raw)
}

func (s *SQLiteStore) decryptChannelConfig(channel *model.Channel) error {
	plaintext, err := s.cipher.Decrypt(string(channel.Config))
	if err != nil {
		return fmt.Errorf("decrypt channel config %s: %w", channel.ID, err)
	}
	channel.Config = json.RawMessage(plaintext)
	return nil
}
