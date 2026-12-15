package store

import (
	"context"
	"encoding/json"
	"fmt"

	"notify-hub/internal/model"
	"notify-hub/internal/secure"
)

// encryptLegacyChannelConfigs encrypts plaintext channel configs left by
// versions before at-rest encryption was introduced. Existing encrypted
// values are decrypted with the active key to fail startup early on a wrong
// key rather than discovering the mismatch during a later request.
func (s *SQLiteStore) encryptLegacyChannelConfigs(ctx context.Context) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin channel config encryption transaction: %w", err)
	}
	defer tx.Rollback()

	rows, err := tx.QueryContext(ctx, `SELECT id, config FROM channels`)
	if err != nil {
		return fmt.Errorf("read channel configs: %w", err)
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
			return fmt.Errorf("scan channel config: %w", err)
		}
		configs = append(configs, item)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return fmt.Errorf("read channel configs: %w", err)
	}
	if err := rows.Close(); err != nil {
		return fmt.Errorf("close channel config rows: %w", err)
	}

	for _, item := range configs {
		if secure.IsEncrypted(item.config) {
			if _, err := s.cipher.Decrypt(item.config); err != nil {
				return fmt.Errorf("decrypt existing channel config %s with NOTIFY_SECRET_KEY: %w", item.id, err)
			}
			continue
		}
		encrypted, err := s.encryptChannelConfig(json.RawMessage(item.config))
		if err != nil {
			return fmt.Errorf("encrypt channel config %s: %w", item.id, err)
		}
		if _, err := tx.ExecContext(ctx, `UPDATE channels SET config = ? WHERE id = ?`, encrypted, item.id); err != nil {
			return fmt.Errorf("update channel config %s: %w", item.id, err)
		}
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit channel config encryption: %w", err)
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
