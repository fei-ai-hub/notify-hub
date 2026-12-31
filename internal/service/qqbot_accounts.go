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

// QQBotAccountInput describes a new shared QQ bot account. BindSessionID and
// Principal are temporary control fields used only for QR binding.
type QQBotAccountInput struct {
	Name          string
	AppID         string
	ClientSecret  string
	BindSessionID string
	Principal     string
}

// QQBotAccountPatch describes a partial QQ bot account update. AppID is
// intentionally absent because it is immutable after creation.
type QQBotAccountPatch struct {
	Name          *string
	ClientSecret  *string
	BindSessionID *string
	Principal     string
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
	bindSessionID := strings.TrimSpace(in.BindSessionID)
	var appID, secret string
	if bindSessionID != "" {
		if strings.TrimSpace(in.ClientSecret) != "" {
			return nil, fmt.Errorf("%w: client_secret and bind_session_id cannot be combined", ErrInvalidInput)
		}
		explicitAppID := ""
		if strings.TrimSpace(in.AppID) != "" {
			explicitAppID, err = validateQQBotAppID(in.AppID)
			if err != nil {
				return nil, err
			}
		}
		credentials, err := s.consumeQQBotBindSession(in.Principal, bindSessionID)
		if err != nil {
			return nil, err
		}
		appID, err = validateQQBotAppID(credentials.AppID)
		if err != nil {
			return nil, fmt.Errorf("%w: scanned QR binding credentials are invalid", ErrInvalidInput)
		}
		secret, err = validateQQBotClientSecret(credentials.ClientSecret)
		if err != nil || secret == channel.RedactedValue {
			return nil, fmt.Errorf("%w: scanned QR binding credentials are invalid", ErrInvalidInput)
		}
		if explicitAppID != "" && explicitAppID != appID {
			return nil, fmt.Errorf("%w: app_id does not match scanned QR binding credentials", ErrInvalidInput)
		}
	} else {
		appID, err = validateQQBotAppID(in.AppID)
		if err != nil {
			return nil, err
		}
		secret, err = validateQQBotClientSecret(in.ClientSecret)
		if err != nil {
			return nil, err
		}
		if secret == channel.RedactedValue {
			return nil, fmt.Errorf("%w: client_secret must be a real secret, not the redacted marker", ErrInvalidInput)
		}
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
	if bindSessionID != "" {
		s.activateQQBotBoundAccount(account.ID)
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
	bindSessionID := ""
	if patch.BindSessionID != nil {
		bindSessionID = strings.TrimSpace(*patch.BindSessionID)
		if bindSessionID == "" {
			return nil, fmt.Errorf("%w: bind_session_id must not be empty", ErrInvalidInput)
		}
		if patch.ClientSecret != nil {
			return nil, fmt.Errorf("%w: client_secret and bind_session_id cannot be combined", ErrInvalidInput)
		}
	}
	if bindSessionID != "" {
		credentials, err := s.consumeQQBotBindSession(patch.Principal, bindSessionID)
		if err != nil {
			return nil, err
		}
		appID, err := validateQQBotAppID(credentials.AppID)
		if err != nil {
			return nil, fmt.Errorf("%w: scanned QR binding credentials are invalid", ErrInvalidInput)
		}
		secret, err := validateQQBotClientSecret(credentials.ClientSecret)
		if err != nil || secret == channel.RedactedValue {
			return nil, fmt.Errorf("%w: scanned QR binding credentials are invalid", ErrInvalidInput)
		}
		if appID != existing.AppID {
			return nil, fmt.Errorf("%w: scanned app_id %s does not match account app_id", ErrQQBotAccountAppIDMismatch, appID)
		}
		existing.ClientSecret = secret
	} else if patch.ClientSecret != nil {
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
	if bindSessionID != "" {
		s.activateQQBotBoundAccount(existing.ID)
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
