package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"notify-hub/internal/channel"
	"notify-hub/internal/model"
	"notify-hub/internal/store"
)

const (
	maxQQBotAccountNameRunes   = 100
	maxQQBotAccountAppIDRunes  = 64
	maxQQBotAccountSecretRunes = 256
)

// QQBotAccountInput describes a new shared QQ bot account.
type QQBotAccountInput struct {
	Name         string
	AppID        string
	ClientSecret string
}

// QQBotAccountPatch describes a partial QQ bot account update. AppID is
// intentionally absent because it is immutable after creation.
type QQBotAccountPatch struct {
	Name         *string
	ClientSecret *string
}

// ListQQBotAccounts returns all shared QQ bot accounts.
func (s *Service) ListQQBotAccounts(ctx context.Context) ([]model.QQBotAccount, error) {
	return s.store.ListQQBotAccounts(ctx)
}

// GetQQBotAccount returns one shared QQ bot account.
func (s *Service) GetQQBotAccount(ctx context.Context, id string) (*model.QQBotAccount, error) {
	account, err := s.store.GetQQBotAccount(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return nil, ErrQQBotAccountNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get qq bot account %q: %w", id, err)
	}
	return account, nil
}

// CreateQQBotAccount validates and persists a new shared QQ bot account.
func (s *Service) CreateQQBotAccount(ctx context.Context, in QQBotAccountInput) (*model.QQBotAccount, error) {
	name, err := validateQQBotAccountName(in.Name)
	if err != nil {
		return nil, err
	}
	appID, err := validateQQBotAppID(in.AppID)
	if err != nil {
		return nil, err
	}
	secret, err := validateQQBotClientSecret(in.ClientSecret)
	if err != nil {
		return nil, err
	}
	if secret == channel.RedactedValue {
		return nil, fmt.Errorf("%w: client_secret must be a real secret, not the redacted marker", ErrInvalidInput)
	}
	now := s.now().UTC()
	account := &model.QQBotAccount{
		ID:           newID(),
		Name:         name,
		AppID:        appID,
		ClientSecret: secret,
		CreatedAt:    now,
		UpdatedAt:    now,
	}
	if err := s.store.CreateQQBotAccount(ctx, account); err != nil {
		return nil, fmt.Errorf("create qq bot account: %w", err)
	}
	s.notifyQQBotChanged()
	return account, nil
}

// UpdateQQBotAccount updates an account's name and/or client secret. An
// omitted secret or the redacted marker preserves the existing secret, and
// AppID can never change.
func (s *Service) UpdateQQBotAccount(ctx context.Context, id string, patch QQBotAccountPatch) (*model.QQBotAccount, error) {
	existing, err := s.store.GetQQBotAccount(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return nil, ErrQQBotAccountNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get qq bot account %q: %w", id, err)
	}

	if patch.Name != nil {
		name, err := validateQQBotAccountName(*patch.Name)
		if err != nil {
			return nil, err
		}
		existing.Name = name
	}
	if patch.ClientSecret != nil {
		secret, err := validateQQBotClientSecret(*patch.ClientSecret)
		if err != nil {
			return nil, err
		}
		if secret != channel.RedactedValue {
			existing.ClientSecret = secret
		}
	}
	existing.UpdatedAt = s.now().UTC()
	if err := s.store.UpdateQQBotAccount(ctx, existing); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, ErrQQBotAccountNotFound
		}
		return nil, fmt.Errorf("update qq bot account %q: %w", id, err)
	}
	s.notifyQQBotChanged()
	return existing, nil
}

// DeleteQQBotAccount removes an account only when no qq_bot channel still
// references it.
func (s *Service) DeleteQQBotAccount(ctx context.Context, id string) error {
	channels, err := s.store.ListChannels(ctx)
	if err != nil {
		return fmt.Errorf("list channels before deleting qq bot account %q: %w", id, err)
	}
	for i := range channels {
		if channels[i].Type != model.ChannelTypeQQBot {
			continue
		}
		accountID, err := channel.QQBotAccountID(channels[i].Config)
		if err != nil {
			s.logger.Warn("skip malformed qq_bot channel while checking account references",
				"channel_id", channels[i].ID,
				"channel_name", channels[i].Name,
				"error", err)
			rawAccountID, ok := rawQQBotAccountID(channels[i].Config)
			if !ok {
				continue
			}
			accountID = rawAccountID
		}
		if accountID == id {
			return fmt.Errorf("%w: qq bot account is referenced by channel %q", ErrQQBotAccountInUse, channels[i].Name)
		}
	}
	if err := s.store.DeleteQQBotAccount(ctx, id); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return ErrQQBotAccountNotFound
		}
		return fmt.Errorf("delete qq bot account %q: %w", id, err)
	}
	s.notifyQQBotChanged()
	return nil
}

func rawQQBotAccountID(raw json.RawMessage) (string, bool) {
	var probe struct {
		AccountID string `json:"account_id"`
	}
	if err := json.Unmarshal(raw, &probe); err != nil {
		return "", false
	}
	accountID := strings.TrimSpace(probe.AccountID)
	if accountID == "" {
		return "", false
	}
	return accountID, true
}

func validateQQBotAccountName(raw string) (string, error) {
	name := strings.TrimSpace(raw)
	if name == "" {
		return "", fmt.Errorf("%w: qq bot account name is required", ErrInvalidInput)
	}
	if utf8.RuneCountInString(name) > maxQQBotAccountNameRunes {
		return "", fmt.Errorf("%w: qq bot account name must be at most %d characters", ErrInvalidInput, maxQQBotAccountNameRunes)
	}
	return name, nil
}

func validateQQBotAppID(raw string) (string, error) {
	appID := strings.TrimSpace(raw)
	if appID == "" {
		return "", fmt.Errorf("%w: app_id is required", ErrInvalidInput)
	}
	if len(appID) > maxQQBotAccountAppIDRunes {
		return "", fmt.Errorf("%w: app_id must be at most %d digits", ErrInvalidInput, maxQQBotAccountAppIDRunes)
	}
	for _, r := range appID {
		if r < '0' || r > '9' {
			return "", fmt.Errorf("%w: app_id must contain digits only", ErrInvalidInput)
		}
	}
	return appID, nil
}

func validateQQBotClientSecret(raw string) (string, error) {
	secret := strings.TrimSpace(raw)
	if secret == "" {
		return "", fmt.Errorf("%w: client_secret is required", ErrInvalidInput)
	}
	if utf8.RuneCountInString(secret) > maxQQBotAccountSecretRunes {
		return "", fmt.Errorf("%w: client_secret must be at most %d characters", ErrInvalidInput, maxQQBotAccountSecretRunes)
	}
	if strings.IndexFunc(secret, unicode.IsControl) >= 0 {
		return "", fmt.Errorf("%w: client_secret must not contain control characters", ErrInvalidInput)
	}
	return secret, nil
}
