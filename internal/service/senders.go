package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"notify-hub/internal/channel"
	"notify-hub/internal/model"
	"notify-hub/internal/store"
)

const maxSenderNameRunes = 100

// SenderInput describes a new reusable email sender.
type SenderInput struct {
	Name   string
	Config json.RawMessage
}

// SenderPatch describes a partial sender update.
type SenderPatch struct {
	Name   *string
	Config json.RawMessage
}

// ListSenders returns all reusable email senders.
func (s *Service) ListSenders(ctx context.Context) ([]model.Sender, error) {
	return s.store.ListSenders(ctx)
}

// GetSender returns one reusable email sender.
func (s *Service) GetSender(ctx context.Context, id string) (*model.Sender, error) {
	sender, err := s.store.GetSender(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return nil, ErrSenderNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get sender %q: %w", id, err)
	}
	return sender, nil
}

// CreateSender validates and persists a reusable email sender.
func (s *Service) CreateSender(ctx context.Context, in SenderInput) (*model.Sender, error) {
	name, err := validateSenderName(in.Name)
	if err != nil {
		return nil, err
	}
	if err := validateSenderConfigRaw(in.Config); err != nil {
		return nil, err
	}
	if err := channel.ValidateSenderConfig(in.Config); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}
	now := s.now().UTC()
	created := &model.Sender{
		ID:        newID(),
		Name:      name,
		Config:    in.Config,
		CreatedAt: now,
		UpdatedAt: now,
	}
	if err := s.store.CreateSender(ctx, created); err != nil {
		return nil, err
	}
	return created, nil
}

// UpdateSender applies a partial update to a reusable email sender. Omitted
// password or the redacted marker preserves the existing SMTP password.
func (s *Service) UpdateSender(ctx context.Context, id string, patch SenderPatch) (*model.Sender, error) {
	existing, err := s.store.GetSender(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return nil, ErrSenderNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get sender %q: %w", id, err)
	}
	if patch.Name != nil {
		name, err := validateSenderName(*patch.Name)
		if err != nil {
			return nil, err
		}
		existing.Name = name
	}
	if len(patch.Config) > 0 {
		if err := validateSenderConfigRaw(patch.Config); err != nil {
			return nil, err
		}
		merged, err := channel.MergeRedactedConfig(model.ChannelTypeEmail, existing.Config, patch.Config)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrInvalidInput, err)
		}
		if err := channel.ValidateSenderConfig(merged); err != nil {
			return nil, fmt.Errorf("%w: %v", ErrInvalidInput, err)
		}
		existing.Config = merged
	}
	existing.UpdatedAt = s.now().UTC()
	if err := s.store.UpdateSender(ctx, existing); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, ErrSenderNotFound
		}
		return nil, err
	}
	return existing, nil
}

// DeleteSender removes a reusable email sender only when no channel still
// references it.
func (s *Service) DeleteSender(ctx context.Context, id string) error {
	channels, err := s.store.ListChannels(ctx)
	if err != nil {
		return fmt.Errorf("list channels before deleting sender: %w", err)
	}
	for i := range channels {
		if channels[i].Type != model.ChannelTypeEmail {
			continue
		}
		senderID, err := channel.EmailSenderID(channels[i].Config)
		if err != nil {
			return fmt.Errorf("inspect email channel %q: %w", channels[i].Name, err)
		}
		if senderID == id {
			return fmt.Errorf("%w: sender is referenced by channel %q", ErrSenderInUse, channels[i].Name)
		}
	}
	if err := s.store.DeleteSender(ctx, id); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return ErrSenderNotFound
		}
		return fmt.Errorf("delete sender %q: %w", id, err)
	}
	return nil
}

func validateSenderName(raw string) (string, error) {
	name := strings.TrimSpace(raw)
	if name == "" {
		return "", fmt.Errorf("%w: sender name is required", ErrInvalidInput)
	}
	if utf8.RuneCountInString(name) > maxSenderNameRunes {
		return "", fmt.Errorf("%w: sender name must be at most %d characters", ErrInvalidInput, maxSenderNameRunes)
	}
	return name, nil
}

func validateSenderConfigRaw(raw json.RawMessage) error {
	if len(raw) > maxChannelConfig {
		return fmt.Errorf("%w: sender config must be at most 256KB", ErrInvalidInput)
	}
	trimmed := strings.TrimSpace(string(raw))
	if len(raw) == 0 || trimmed == "" || trimmed == "null" {
		return fmt.Errorf("%w: sender config must be a JSON object", ErrInvalidInput)
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil || obj == nil {
		return fmt.Errorf("%w: sender config must be a JSON object", ErrInvalidInput)
	}
	return nil
}

func (s *Service) ensureSenderExists(ctx context.Context, channelConfig json.RawMessage) error {
	senderID, err := channel.EmailSenderID(channelConfig)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}
	if _, err := s.store.GetSender(ctx, senderID); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return fmt.Errorf("%w: email sender %q not found", ErrInvalidInput, senderID)
		}
		return fmt.Errorf("get email sender %q: %w", senderID, err)
	}
	return nil
}
