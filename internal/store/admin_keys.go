package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"notify-hub/internal/model"
)

// CreateAdminKey inserts a managed administrator API key. Only its hash and
// hint are stored; the plaintext key is returned by the service layer once.
func (s *SQLiteStore) CreateAdminKey(ctx context.Context, key *model.AdminKey) error {
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO admin_keys (id, name, key_hash, key_hint, expires_at, created_at)
		VALUES (?, ?, ?, ?, ?, ?)`,
		key.ID,
		key.Name,
		key.KeyHash,
		key.KeyHint,
		nullableTimestamp(key.ExpiresAt),
		formatTimestamp(key.CreatedAt),
	)
	return mapConstraintError(err)
}

// GetAdminKeyByHash fetches a managed administrator key by its SHA-256 hash.
func (s *SQLiteStore) GetAdminKeyByHash(ctx context.Context, hash string) (*model.AdminKey, error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT id, name, key_hash, key_hint, expires_at, created_at
		FROM admin_keys WHERE key_hash = ?`, hash)
	key, err := scanAdminKey(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get admin key by hash: %w", err)
	}
	return key, nil
}

// ListAdminKeys returns all managed administrator keys ordered by name.
func (s *SQLiteStore) ListAdminKeys(ctx context.Context) ([]model.AdminKey, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, name, key_hash, key_hint, expires_at, created_at
		FROM admin_keys ORDER BY name`)
	if err != nil {
		return nil, fmt.Errorf("list admin keys: %w", err)
	}
	defer rows.Close()

	keys := make([]model.AdminKey, 0)
	for rows.Next() {
		key, err := scanAdminKey(rows)
		if err != nil {
			return nil, fmt.Errorf("scan admin key: %w", err)
		}
		keys = append(keys, *key)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list admin keys: %w", err)
	}
	return keys, nil
}

// DeleteAdminKey removes a managed administrator key by ID.
func (s *SQLiteStore) DeleteAdminKey(ctx context.Context, id string) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM admin_keys WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("delete admin key: %w", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("delete admin key: %w", err)
	}
	if affected == 0 {
		return ErrNotFound
	}
	return nil
}

func scanAdminKey(scanner interface{ Scan(dest ...any) error }) (*model.AdminKey, error) {
	var (
		key       model.AdminKey
		expiresAt sql.NullString
		createdAt string
	)
	if err := scanner.Scan(
		&key.ID,
		&key.Name,
		&key.KeyHash,
		&key.KeyHint,
		&expiresAt,
		&createdAt,
	); err != nil {
		return nil, err
	}
	key.ExpiresAt = parseOptionalTimestamp(expiresAt)
	key.CreatedAt = parseTimestamp(createdAt)
	return &key, nil
}
