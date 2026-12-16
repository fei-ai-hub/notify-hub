package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"notify-hub/internal/model"
	"notify-hub/internal/store"
)

const (
	adminKeyPrefix       = "nh_admin_"
	maxAdminKeyNameRunes = 100
)

// AdminKeyInput describes a new managed administrator API key.
type AdminKeyInput struct {
	Name      string
	ExpiresAt *time.Time
}

// ListAdminKeys returns all managed administrator API keys without secrets.
func (s *Service) ListAdminKeys(ctx context.Context) ([]model.AdminKey, error) {
	return s.store.ListAdminKeys(ctx)
}

// CreateAdminKey generates a new administrator API key. The plaintext key is
// returned once and only its SHA-256 hash is persisted.
func (s *Service) CreateAdminKey(ctx context.Context, in AdminKeyInput) (*model.AdminKey, string, error) {
	name := strings.TrimSpace(in.Name)
	if name == "" {
		return nil, "", fmt.Errorf("%w: admin key name is required", ErrInvalidInput)
	}
	if utf8.RuneCountInString(name) > maxAdminKeyNameRunes {
		return nil, "", fmt.Errorf("%w: admin key name must be at most %d characters", ErrInvalidInput, maxAdminKeyNameRunes)
	}
	now := s.now().UTC()
	expiresAt, err := normalizeKeyExpiry(in.ExpiresAt, now)
	if err != nil {
		return nil, "", err
	}
	plaintext, err := generateAPIKey(adminKeyPrefix)
	if err != nil {
		return nil, "", fmt.Errorf("generate admin key: %w", err)
	}
	sum := sha256.Sum256([]byte(plaintext))
	key := &model.AdminKey{
		ID:        newID(),
		Name:      name,
		KeyHash:   hex.EncodeToString(sum[:]),
		KeyHint:   adminKeyPrefix + "…" + plaintext[len(plaintext)-4:],
		ExpiresAt: expiresAt,
		CreatedAt: now,
	}
	if err := s.store.CreateAdminKey(ctx, key); err != nil {
		return nil, "", err
	}
	return key, plaintext, nil
}

// DeleteAdminKey revokes a managed administrator API key immediately.
func (s *Service) DeleteAdminKey(ctx context.Context, id string) error {
	if err := s.store.DeleteAdminKey(ctx, id); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return ErrAdminKeyNotFound
		}
		return fmt.Errorf("delete admin key %q: %w", id, err)
	}
	return nil
}

// FindAdminKeyByHash looks up a managed administrator API key by the SHA-256
// hash of a presented credential.
func (s *Service) FindAdminKeyByHash(ctx context.Context, hash string) (*model.AdminKey, error) {
	key, err := s.store.GetAdminKeyByHash(ctx, hash)
	if errors.Is(err, store.ErrNotFound) {
		return nil, ErrAdminKeyNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("find admin key: %w", err)
	}
	if keyExpired(key.ExpiresAt, s.now()) {
		return nil, ErrAdminKeyNotFound
	}
	return key, nil
}
