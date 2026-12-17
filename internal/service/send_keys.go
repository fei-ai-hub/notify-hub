package service

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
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
	sendKeyPrefix              = "nh_send_"
	apiKeyRandomBytes          = 32
	maxSendKeyNameRunes        = 100
	maxSendKeyAllowedChannels  = 100
	maxSendKeyAllowedValueSize = 200
)

// SendKeyInput describes a new managed send API key.
type SendKeyInput struct {
	ApplicationID   string
	Name            string
	AllowedChannels []string
	ExpiresAt       *time.Time
}

// ListSendKeys returns all managed send API keys without their secrets.
func (s *Service) ListSendKeys(ctx context.Context) ([]model.SendKey, error) {
	return s.store.ListSendKeys(ctx)
}

// CreateSendKey generates a new send-only API key. The plaintext key is
// returned once and only its SHA-256 hash is persisted.
func (s *Service) CreateSendKey(ctx context.Context, in SendKeyInput) (*model.SendKey, string, error) {
	applicationID := strings.TrimSpace(in.ApplicationID)
	if applicationID == "" {
		return nil, "", fmt.Errorf("%w: application_id is required", ErrInvalidInput)
	}
	app, err := s.store.GetApplication(ctx, applicationID)
	if errors.Is(err, store.ErrNotFound) {
		return nil, "", fmt.Errorf("%w: application not found", ErrInvalidInput)
	}
	if err != nil {
		return nil, "", fmt.Errorf("find application: %w", err)
	}
	if !app.Enabled {
		return nil, "", fmt.Errorf("%w: application is disabled", ErrInvalidInput)
	}
	name := strings.TrimSpace(in.Name)
	if name == "" {
		return nil, "", fmt.Errorf("%w: send key name is required", ErrInvalidInput)
	}
	if utf8.RuneCountInString(name) > maxSendKeyNameRunes {
		return nil, "", fmt.Errorf("%w: send key name must be at most %d characters", ErrInvalidInput, maxSendKeyNameRunes)
	}
	allowedChannels, err := normalizeSendKeyAllowedChannels(in.AllowedChannels)
	if err != nil {
		return nil, "", err
	}
	now := s.now().UTC()
	expiresAt, err := normalizeKeyExpiry(in.ExpiresAt, now)
	if err != nil {
		return nil, "", err
	}
	plaintext, err := generateAPIKey(sendKeyPrefix)
	if err != nil {
		return nil, "", fmt.Errorf("generate send key: %w", err)
	}
	sum := sha256.Sum256([]byte(plaintext))
	key := &model.SendKey{
		ID:              newID(),
		ApplicationID:   app.ID,
		ApplicationName: app.Name,
		Name:            name,
		KeyHash:         hex.EncodeToString(sum[:]),
		KeyHint:         sendKeyPrefix + "…" + plaintext[len(plaintext)-4:],
		AllowedChannels: allowedChannels,
		ExpiresAt:       expiresAt,
		CreatedAt:       now,
	}
	if err := s.store.CreateSendKey(ctx, key); err != nil {
		return nil, "", err
	}
	return key, plaintext, nil
}

// GetSendKeyByID returns a managed send key by ID without exposing its hash.
func (s *Service) GetSendKeyByID(ctx context.Context, id string) (*model.SendKey, error) {
	key, err := s.store.GetSendKeyByID(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return nil, ErrSendKeyNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("find send key: %w", err)
	}
	return key, nil
}

// DeleteSendKey revokes a managed send API key immediately.
func (s *Service) DeleteSendKey(ctx context.Context, id string) error {
	if err := s.store.DeleteSendKey(ctx, id); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return ErrSendKeyNotFound
		}
		return fmt.Errorf("delete send key %q: %w", id, err)
	}
	return nil
}

// FindSendKeyByHash looks up a managed send key by the SHA-256 hash of a
// presented credential.
func (s *Service) FindSendKeyByHash(ctx context.Context, hash string) (*model.SendKey, error) {
	key, err := s.store.GetSendKeyByHash(ctx, hash)
	if errors.Is(err, store.ErrNotFound) {
		return nil, ErrSendKeyNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("find send key: %w", err)
	}
	if keyExpired(key.ExpiresAt, s.now()) {
		return nil, ErrSendKeyNotFound
	}
	if err := s.store.TouchSendKeyUsage(ctx, key.ID, s.now().UTC()); err != nil {
		s.logger.Warn("record send key usage failed", "send_key_id", key.ID, "error", err)
	}
	return key, nil
}

func normalizeSendKeyAllowedChannels(raw []string) ([]string, error) {
	normalized := make([]string, 0, len(raw))
	seen := make(map[string]struct{}, len(raw))
	for _, item := range raw {
		value := strings.TrimSpace(item)
		if value == "" {
			return nil, fmt.Errorf("%w: allowed_channels must not contain empty values", ErrInvalidInput)
		}
		if len(value) > maxSendKeyAllowedValueSize {
			return nil, fmt.Errorf("%w: allowed channel value must be at most %d bytes", ErrInvalidInput, maxSendKeyAllowedValueSize)
		}
		if _, ok := seen[value]; ok {
			continue
		}
		seen[value] = struct{}{}
		normalized = append(normalized, value)
	}
	if len(normalized) > maxSendKeyAllowedChannels {
		return nil, fmt.Errorf("%w: allowed_channels must contain at most %d entries", ErrInvalidInput, maxSendKeyAllowedChannels)
	}
	return normalized, nil
}

func generateAPIKey(prefix string) (string, error) {
	buf := make([]byte, apiKeyRandomBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return prefix + base64.RawURLEncoding.EncodeToString(buf), nil
}
