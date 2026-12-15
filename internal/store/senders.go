package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"notify-hub/internal/model"
)

// CreateSender inserts a reusable email sender configuration.
func (s *SQLiteStore) CreateSender(ctx context.Context, sender *model.Sender) error {
	encryptedConfig, err := s.encryptConfigValue(sender.Config)
	if err != nil {
		return fmt.Errorf("encrypt sender config: %w", err)
	}
	_, err = s.db.ExecContext(ctx, `
		INSERT INTO senders (id, name, config, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?)`,
		sender.ID,
		sender.Name,
		encryptedConfig,
		formatTimestamp(sender.CreatedAt),
		formatTimestamp(sender.UpdatedAt),
	)
	return mapConstraintError(err)
}

// GetSender fetches a sender by ID.
func (s *SQLiteStore) GetSender(ctx context.Context, id string) (*model.Sender, error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT id, name, config, created_at, updated_at
		FROM senders WHERE id = ?`, id)
	sender, err := scanSender(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get sender: %w", err)
	}
	if err := s.decryptSenderConfig(sender); err != nil {
		return nil, fmt.Errorf("get sender: %w", err)
	}
	return sender, nil
}

// ListSenders returns all senders ordered by name.
func (s *SQLiteStore) ListSenders(ctx context.Context) ([]model.Sender, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, name, config, created_at, updated_at
		FROM senders ORDER BY name`)
	if err != nil {
		return nil, fmt.Errorf("list senders: %w", err)
	}
	defer rows.Close()

	senders := make([]model.Sender, 0)
	for rows.Next() {
		sender, err := scanSender(rows)
		if err != nil {
			return nil, fmt.Errorf("scan sender: %w", err)
		}
		if err := s.decryptSenderConfig(sender); err != nil {
			return nil, fmt.Errorf("list senders: %w", err)
		}
		senders = append(senders, *sender)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list senders: %w", err)
	}
	return senders, nil
}

// UpdateSender updates a sender's name and configuration.
func (s *SQLiteStore) UpdateSender(ctx context.Context, sender *model.Sender) error {
	encryptedConfig, err := s.encryptConfigValue(sender.Config)
	if err != nil {
		return fmt.Errorf("encrypt sender config: %w", err)
	}
	res, err := s.db.ExecContext(ctx, `
		UPDATE senders SET name = ?, config = ?, updated_at = ? WHERE id = ?`,
		sender.Name,
		encryptedConfig,
		formatTimestamp(sender.UpdatedAt),
		sender.ID,
	)
	if err != nil {
		return mapConstraintError(err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("update sender: %w", err)
	}
	if affected == 0 {
		return ErrNotFound
	}
	return nil
}

// DeleteSender removes a sender by ID. Callers must check channel references
// before deleting.
func (s *SQLiteStore) DeleteSender(ctx context.Context, id string) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM senders WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("delete sender: %w", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("delete sender: %w", err)
	}
	if affected == 0 {
		return ErrNotFound
	}
	return nil
}

func scanSender(scanner interface{ Scan(dest ...any) error }) (*model.Sender, error) {
	var (
		sender    model.Sender
		config    string
		createdAt string
		updatedAt string
	)
	if err := scanner.Scan(&sender.ID, &sender.Name, &config, &createdAt, &updatedAt); err != nil {
		return nil, err
	}
	sender.Config = json.RawMessage(config)
	sender.CreatedAt = parseTimestamp(createdAt)
	sender.UpdatedAt = parseTimestamp(updatedAt)
	return &sender, nil
}

func (s *SQLiteStore) decryptSenderConfig(sender *model.Sender) error {
	plaintext, err := s.cipher.Decrypt(string(sender.Config))
	if err != nil {
		return fmt.Errorf("decrypt sender config %s: %w", sender.ID, err)
	}
	sender.Config = json.RawMessage(plaintext)
	return nil
}
