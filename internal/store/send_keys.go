package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"notify-hub/internal/model"
)

// CreateSendKey inserts a managed send API key. Only its hash and hint are
// stored; the plaintext key is returned by the service layer once.
func (s *SQLiteStore) CreateSendKey(ctx context.Context, key *model.SendKey) error {
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO send_keys (id, application_id, route_id, name, key_hash, key_hint, expires_at, last_used_at, use_count, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		key.ID,
		key.ApplicationID,
		nullableString(key.RouteID),
		key.Name,
		key.KeyHash,
		key.KeyHint,
		nullableTimestamp(key.ExpiresAt),
		nullableTimestamp(key.LastUsedAt),
		key.UseCount,
		formatTimestamp(key.CreatedAt),
	)
	return mapConstraintError(err)
}

// GetSendKeyByHash fetches a managed send key by its SHA-256 hash.
func (s *SQLiteStore) GetSendKeyByHash(ctx context.Context, hash string) (*model.SendKey, error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT k.id, k.application_id, a.name, COALESCE(k.route_id, ''), COALESCE(r.name, ''),
		       k.name, k.key_hash, k.key_hint, k.expires_at, k.last_used_at, k.use_count, k.created_at
		FROM send_keys k
		JOIN applications a ON a.id = k.application_id
		LEFT JOIN send_routes r ON r.id = k.route_id
		WHERE k.key_hash = ? AND a.enabled = 1`, hash)
	key, err := scanSendKey(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get send key by hash: %w", err)
	}
	return key, nil
}

// GetSendKeyByID fetches a managed send key by ID.
func (s *SQLiteStore) GetSendKeyByID(ctx context.Context, id string) (*model.SendKey, error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT k.id, k.application_id, a.name, COALESCE(k.route_id, ''), COALESCE(r.name, ''),
		       k.name, k.key_hash, k.key_hint, k.expires_at, k.last_used_at, k.use_count, k.created_at
		FROM send_keys k
		JOIN applications a ON a.id = k.application_id
		LEFT JOIN send_routes r ON r.id = k.route_id
		WHERE k.id = ?`, id)
	key, err := scanSendKey(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get send key by id: %w", err)
	}
	return key, nil
}

// ListSendKeys returns all managed send keys ordered by application and key name.
func (s *SQLiteStore) ListSendKeys(ctx context.Context) ([]model.SendKey, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT k.id, k.application_id, a.name, COALESCE(k.route_id, ''), COALESCE(r.name, ''),
		       k.name, k.key_hash, k.key_hint, k.expires_at, k.last_used_at, k.use_count, k.created_at
		FROM send_keys k
		JOIN applications a ON a.id = k.application_id
		LEFT JOIN send_routes r ON r.id = k.route_id
		ORDER BY a.name, k.name`)
	if err != nil {
		return nil, fmt.Errorf("list send keys: %w", err)
	}
	defer rows.Close()

	keys := make([]model.SendKey, 0)
	for rows.Next() {
		key, err := scanSendKey(rows)
		if err != nil {
			return nil, fmt.Errorf("scan send key: %w", err)
		}
		keys = append(keys, *key)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list send keys: %w", err)
	}
	return keys, nil
}

// UpdateSendKeyRoute binds a send key to a task route.
func (s *SQLiteStore) UpdateSendKeyRoute(ctx context.Context, id, routeID string) error {
	res, err := s.db.ExecContext(ctx, `
		UPDATE send_keys SET route_id = ? WHERE id = ?`, nullableString(routeID), id)
	if err != nil {
		return mapConstraintError(err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("update send key route: %w", err)
	}
	if affected == 0 {
		return ErrNotFound
	}
	return nil
}

// TouchSendKeyUsage updates last_used_at and increments use_count.
func (s *SQLiteStore) TouchSendKeyUsage(ctx context.Context, id string, usedAt time.Time) error {
	res, err := s.db.ExecContext(ctx, `
		UPDATE send_keys SET last_used_at = ?, use_count = use_count + 1 WHERE id = ?`,
		formatTimestamp(usedAt), id)
	if err != nil {
		return fmt.Errorf("touch send key usage: %w", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("touch send key usage: %w", err)
	}
	if affected == 0 {
		return ErrNotFound
	}
	return nil
}

// DeleteSendKey removes a managed send key by ID.
func (s *SQLiteStore) DeleteSendKey(ctx context.Context, id string) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM send_keys WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("delete send key: %w", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("delete send key: %w", err)
	}
	if affected == 0 {
		return ErrNotFound
	}
	return nil
}

func scanSendKey(scanner interface{ Scan(dest ...any) error }) (*model.SendKey, error) {
	var (
		key        model.SendKey
		expiresAt  sql.NullString
		lastUsedAt sql.NullString
		useCount   int64
		createdAt  string
	)
	if err := scanner.Scan(
		&key.ID,
		&key.ApplicationID,
		&key.ApplicationName,
		&key.RouteID,
		&key.RouteName,
		&key.Name,
		&key.KeyHash,
		&key.KeyHint,
		&expiresAt,
		&lastUsedAt,
		&useCount,
		&createdAt,
	); err != nil {
		return nil, err
	}
	key.ExpiresAt = parseOptionalTimestamp(expiresAt)
	key.LastUsedAt = parseOptionalTimestamp(lastUsedAt)
	key.UseCount = useCount
	key.CreatedAt = parseTimestamp(createdAt)
	return &key, nil
}
