package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"notify-hub/internal/model"
)

const userSelect = `SELECT
		username, password_hash, must_change_password, bootstrap_hash,
		password_updated_at, created_at, updated_at
		FROM users WHERE id = 1`

// GetUser returns the Web UI administrator credential.
func (s *SQLiteStore) GetUser(ctx context.Context) (*model.User, error) {
	row := s.db.QueryRowContext(ctx, userSelect)
	user, err := scanUser(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get user: %w", err)
	}
	return user, nil
}

// SaveUser inserts or updates the Web UI administrator credential.
func (s *SQLiteStore) SaveUser(ctx context.Context, user *model.User) error {
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO users (
			id, username, password_hash, must_change_password, bootstrap_hash,
			password_updated_at, created_at, updated_at
		) VALUES (1, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			username = excluded.username,
			password_hash = excluded.password_hash,
			must_change_password = excluded.must_change_password,
			bootstrap_hash = excluded.bootstrap_hash,
			password_updated_at = excluded.password_updated_at,
			updated_at = excluded.updated_at`,
		user.Username,
		string(user.PasswordHash),
		boolToInt(user.MustChangePassword),
		user.BootstrapHash,
		formatTimestamp(user.PasswordUpdatedAt),
		formatTimestamp(user.CreatedAt),
		formatTimestamp(user.UpdatedAt),
	)
	return mapConstraintError(err)
}

func scanUser(scanner interface{ Scan(dest ...any) error }) (*model.User, error) {
	var (
		user           model.User
		passwordHash   string
		mustChange     int
		passwordUpdate string
		createdAt      string
		updatedAt      string
	)
	if err := scanner.Scan(
		&user.Username,
		&passwordHash,
		&mustChange,
		&user.BootstrapHash,
		&passwordUpdate,
		&createdAt,
		&updatedAt,
	); err != nil {
		return nil, err
	}
	user.PasswordHash = []byte(passwordHash)
	user.MustChangePassword = mustChange != 0
	user.PasswordUpdatedAt = parseTimestamp(passwordUpdate)
	user.CreatedAt = parseTimestamp(createdAt)
	user.UpdatedAt = parseTimestamp(updatedAt)
	return &user, nil
}
