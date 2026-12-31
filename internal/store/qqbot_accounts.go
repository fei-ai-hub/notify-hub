package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"notify-hub/internal/model"
)

// CreateQQBotAccount inserts a reusable QQ bot account with its client secret
// encrypted at rest.
func (s *SQLiteStore) CreateQQBotAccount(ctx context.Context, account *model.QQBotAccount) error {
	encryptedSecret, err := s.encryptQQBotSecret(account.ClientSecret)
	if err != nil {
		return fmt.Errorf("encrypt qq bot account secret: %w", err)
	}
	_, err = s.db.ExecContext(ctx, `
		INSERT INTO qq_bot_accounts (id, name, app_id, client_secret, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?)`,
		account.ID,
		account.Name,
		account.AppID,
		encryptedSecret,
		formatTimestamp(account.CreatedAt),
		formatTimestamp(account.UpdatedAt),
	)
	return mapConstraintError(err)
}

// GetQQBotAccount fetches a QQ bot account by ID and decrypts its secret.
func (s *SQLiteStore) GetQQBotAccount(ctx context.Context, id string) (*model.QQBotAccount, error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT id, name, app_id, client_secret, created_at, updated_at
		FROM qq_bot_accounts WHERE id = ?`, id)
	account, err := scanQQBotAccount(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get qq bot account: %w", err)
	}
	if err := s.decryptQQBotAccountSecret(account); err != nil {
		return nil, fmt.Errorf("get qq bot account: %w", err)
	}
	return account, nil
}

// ListQQBotAccounts returns all QQ bot accounts ordered by name.
func (s *SQLiteStore) ListQQBotAccounts(ctx context.Context) ([]model.QQBotAccount, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, name, app_id, client_secret, created_at, updated_at
		FROM qq_bot_accounts ORDER BY name`)
	if err != nil {
		return nil, fmt.Errorf("list qq bot accounts: %w", err)
	}
	defer rows.Close()

	accounts := make([]model.QQBotAccount, 0)
	for rows.Next() {
		account, err := scanQQBotAccount(rows)
		if err != nil {
			return nil, fmt.Errorf("scan qq bot account: %w", err)
		}
		if err := s.decryptQQBotAccountSecret(account); err != nil {
			return nil, fmt.Errorf("list qq bot accounts: %w", err)
		}
		accounts = append(accounts, *account)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list qq bot accounts: %w", err)
	}
	return accounts, nil
}

// UpdateQQBotAccount updates an account's name and encrypted client secret.
// AppID is immutable at the service layer and never changed here.
func (s *SQLiteStore) UpdateQQBotAccount(ctx context.Context, account *model.QQBotAccount) error {
	encryptedSecret, err := s.encryptQQBotSecret(account.ClientSecret)
	if err != nil {
		return fmt.Errorf("encrypt qq bot account secret: %w", err)
	}
	res, err := s.db.ExecContext(ctx, `
		UPDATE qq_bot_accounts
		SET name = ?, client_secret = ?, updated_at = ?
		WHERE id = ? AND app_id = ?`,
		account.Name,
		encryptedSecret,
		formatTimestamp(account.UpdatedAt),
		account.ID,
		account.AppID,
	)
	if err != nil {
		return mapConstraintError(err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("update qq bot account: %w", err)
	}
	if affected == 0 {
		return ErrNotFound
	}
	return nil
}

// DeleteQQBotAccount removes an account by ID. Callers must check channel
// references before deleting.
func (s *SQLiteStore) DeleteQQBotAccount(ctx context.Context, id string) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM qq_bot_accounts WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("delete qq bot account: %w", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("delete qq bot account: %w", err)
	}
	if affected == 0 {
		return ErrNotFound
	}
	return nil
}

// validateQQBotAccountSecrets verifies all stored bot secrets can be decrypted
// with the active NOTIFY_SECRET_KEY during startup, matching channel and sender
// config validation so a wrong key fails fast even when only bot accounts exist.
func (s *SQLiteStore) validateQQBotAccountSecrets(ctx context.Context) error {
	rows, err := s.db.QueryContext(ctx, `SELECT id, client_secret FROM qq_bot_accounts`)
	if err != nil {
		return fmt.Errorf("read qq bot account secrets: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		var id, secret string
		if err := rows.Scan(&id, &secret); err != nil {
			return fmt.Errorf("scan qq bot account secret: %w", err)
		}
		plaintext, err := s.cipher.Decrypt(secret)
		if err != nil {
			return fmt.Errorf("decrypt existing qq bot account %s secret with NOTIFY_SECRET_KEY: %w", id, err)
		}
		if len(plaintext) == 0 {
			return fmt.Errorf("decrypt existing qq bot account %s secret with NOTIFY_SECRET_KEY: empty secret", id)
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("read qq bot account secrets: %w", err)
	}
	return nil
}

func (s *SQLiteStore) encryptQQBotSecret(secret string) (string, error) {
	if secret == "" {
		return "", errors.New("client secret is required")
	}
	return s.cipher.Encrypt([]byte(secret))
}

func (s *SQLiteStore) decryptQQBotAccountSecret(account *model.QQBotAccount) error {
	plaintext, err := s.cipher.Decrypt(account.ClientSecret)
	if err != nil {
		return fmt.Errorf("decrypt qq bot account %s secret: %w", account.ID, err)
	}
	if len(plaintext) == 0 {
		return fmt.Errorf("decrypt qq bot account %s secret: empty secret", account.ID)
	}
	account.ClientSecret = string(plaintext)
	return nil
}

func scanQQBotAccount(scanner interface{ Scan(dest ...any) error }) (*model.QQBotAccount, error) {
	var (
		account   model.QQBotAccount
		secret    string
		createdAt string
		updatedAt string
	)
	if err := scanner.Scan(&account.ID, &account.Name, &account.AppID, &secret, &createdAt, &updatedAt); err != nil {
		return nil, err
	}
	account.ClientSecret = secret
	account.CreatedAt = parseTimestamp(createdAt)
	account.UpdatedAt = parseTimestamp(updatedAt)
	return &account, nil
}
