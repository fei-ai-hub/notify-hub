package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
)

const qqBotPendingDeleteKeysMetaKey = "qqbot_pending_delete_keys"

// ListQQBotPendingDeleteKeys returns the persisted bot-bridge account keys
// whose channel references were removed and whose bridge cleanup is pending.
func (s *SQLiteStore) ListQQBotPendingDeleteKeys(ctx context.Context) ([]string, error) {
	var raw string
	err := s.db.QueryRowContext(ctx,
		`SELECT value FROM storage_meta WHERE key = ?`, qqBotPendingDeleteKeysMetaKey).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return []string{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("load qq bot pending deletes: %w", err)
	}
	var keys []string
	if err := json.Unmarshal([]byte(raw), &keys); err != nil {
		return nil, fmt.Errorf("decode qq bot pending deletes: %w", err)
	}
	normalized := normalizeQQBotPendingDeleteKeys(keys)
	return normalized, nil
}

// ReplaceQQBotPendingDeleteKeys atomically replaces the persisted pending
// cleanup set so failed DELETEs survive a notify-hub restart.
func (s *SQLiteStore) ReplaceQQBotPendingDeleteKeys(ctx context.Context, keys []string) error {
	normalized := normalizeQQBotPendingDeleteKeys(keys)
	if len(normalized) == 0 {
		if _, err := s.db.ExecContext(ctx,
			`DELETE FROM storage_meta WHERE key = ?`, qqBotPendingDeleteKeysMetaKey); err != nil {
			return fmt.Errorf("clear qq bot pending deletes: %w", err)
		}
		return nil
	}
	encoded, err := json.Marshal(normalized)
	if err != nil {
		return fmt.Errorf("encode qq bot pending deletes: %w", err)
	}
	if _, err := s.db.ExecContext(ctx, `
		INSERT INTO storage_meta (key, value) VALUES (?, ?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value`,
		qqBotPendingDeleteKeysMetaKey, string(encoded)); err != nil {
		return fmt.Errorf("persist qq bot pending deletes: %w", err)
	}
	return nil
}

func normalizeQQBotPendingDeleteKeys(keys []string) []string {
	normalized := make([]string, 0, len(keys))
	for _, key := range keys {
		if strings.TrimSpace(key) == "" {
			continue
		}
		normalized = append(normalized, key)
	}
	sort.Strings(normalized)
	if len(normalized) < 2 {
		return normalized
	}
	deduped := normalized[:1]
	for _, key := range normalized[1:] {
		if key != deduped[len(deduped)-1] {
			deduped = append(deduped, key)
		}
	}
	return deduped
}
