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

const (
	maxChannelNameRunes = 100
	maxChannelConfig    = 256 * 1024
)

// ChannelInput describes a new channel.
type ChannelInput struct {
	Name    string
	Type    model.ChannelType
	Enabled *bool
	Config  json.RawMessage
}

// ChannelPatch describes a partial channel update.
type ChannelPatch struct {
	Name    *string
	Type    *model.ChannelType
	Enabled *bool
	Config  json.RawMessage
}

// ListChannels returns all channels.
func (s *Service) ListChannels(ctx context.Context) ([]model.Channel, error) {
	return s.store.ListChannels(ctx)
}

// GetChannel returns one channel.
func (s *Service) GetChannel(ctx context.Context, id string) (*model.Channel, error) {
	return s.store.GetChannel(ctx, id)
}

// CreateChannel validates and persists a new channel.
func (s *Service) CreateChannel(ctx context.Context, in ChannelInput) (*model.Channel, error) {
	name, err := validateChannelName(in.Name)
	if err != nil {
		return nil, err
	}
	if !in.Type.Valid() {
		return nil, fmt.Errorf("%w: type must be webhook, email, log, im_push_bridge, bark or qq_bot", ErrInvalidInput)
	}
	if len(in.Config) > maxChannelConfig {
		return nil, fmt.Errorf("%w: channel config must be at most 256KB", ErrInvalidInput)
	}
	if len(in.Config) == 0 || strings.TrimSpace(string(in.Config)) == "null" {
		return nil, fmt.Errorf("%w: channel config must be a JSON object", ErrInvalidInput)
	}
	if err := s.channels.ValidateConfig(in.Type, in.Config); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}
	if in.Type == model.ChannelTypeQQBot {
		normalized, err := channel.NormalizeQQBotConfig(in.Config)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrInvalidInput, err)
		}
		in.Config = normalized
	}
	if in.Type == model.ChannelTypeEmail {
		if err := s.ensureSenderExists(ctx, in.Config); err != nil {
			return nil, err
		}
	}
	if in.Type == model.ChannelTypeQQBot {
		if err := s.ensureQQBotAccountExists(ctx, in.Config); err != nil {
			return nil, err
		}
	}

	enabled := true
	if in.Enabled != nil {
		enabled = *in.Enabled
	}
	now := s.now().UTC()
	created := &model.Channel{
		ID:        newID(),
		Name:      name,
		Type:      in.Type,
		Enabled:   enabled,
		Config:    in.Config,
		CreatedAt: now,
		UpdatedAt: now,
	}
	if err := s.store.CreateChannel(ctx, created); err != nil {
		return nil, err
	}
	s.notifyQQBotChanged()
	return created, nil
}

// UpdateChannel applies a partial update to an existing channel.
func (s *Service) UpdateChannel(ctx context.Context, id string, patch ChannelPatch) (*model.Channel, error) {
	existing, err := s.store.GetChannel(ctx, id)
	if err != nil {
		return nil, err
	}

	if patch.Name != nil {
		name, err := validateChannelName(*patch.Name)
		if err != nil {
			return nil, err
		}
		existing.Name = name
	}
	if patch.Type != nil && *patch.Type != existing.Type {
		return nil, fmt.Errorf("%w: channel type cannot be changed", ErrInvalidInput)
	}
	if patch.Enabled != nil {
		existing.Enabled = *patch.Enabled
	}
	if len(patch.Config) > 0 {
		if len(patch.Config) > maxChannelConfig {
			return nil, fmt.Errorf("%w: channel config must be at most 256KB", ErrInvalidInput)
		}
		if strings.TrimSpace(string(patch.Config)) == "null" {
			return nil, fmt.Errorf("%w: channel config must be a JSON object", ErrInvalidInput)
		}
		merged, err := channel.MergeRedactedConfig(existing.Type, existing.Config, patch.Config)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrInvalidInput, err)
		}
		if err := s.channels.ValidateConfig(existing.Type, merged); err != nil {
			return nil, fmt.Errorf("%w: %v", ErrInvalidInput, err)
		}
		if existing.Type == model.ChannelTypeQQBot {
			normalized, err := channel.NormalizeQQBotConfig(merged)
			if err != nil {
				return nil, fmt.Errorf("%w: %v", ErrInvalidInput, err)
			}
			merged = normalized
		}
		if existing.Type == model.ChannelTypeEmail {
			if err := s.ensureSenderExists(ctx, merged); err != nil {
				return nil, err
			}
		}
		if existing.Type == model.ChannelTypeQQBot {
			if err := s.ensureQQBotAccountExists(ctx, merged); err != nil {
				return nil, err
			}
		}
		existing.Config = merged
	}

	existing.UpdatedAt = s.now().UTC()
	if err := s.store.UpdateChannel(ctx, existing); err != nil {
		return nil, err
	}
	s.notifyQQBotChanged()
	return existing, nil
}

// DeleteChannel removes a channel together with all notifications that have a
// delivery to it (and all deliveries of those notifications). Deletion is
// rejected while any route still binds the channel. After that it is
// serialized with manual retry and rejected while any affected notification is
// still processing or has a pending delivery, so an in-flight delivery cannot
// race with cascade deletion and idempotency-key release.
func (s *Service) DeleteChannel(ctx context.Context, id string) error {
	s.retryMu.Lock()
	defer s.retryMu.Unlock()

	inUse, err := s.store.RouteChannelInUse(ctx, id)
	if err != nil {
		return fmt.Errorf("check route bindings for channel %q: %w", id, err)
	}
	if inUse {
		return ErrRouteChannelInUse
	}
	active, err := s.store.ChannelHasActiveNotifications(ctx, id)
	if err != nil {
		return fmt.Errorf("check active notifications for channel %q: %w", id, err)
	}
	if active {
		return ErrNotificationProcessing
	}
	if err := s.store.DeleteChannel(ctx, id); err != nil {
		return err
	}
	s.notifyQQBotChanged()
	return nil
}

func (s *Service) ensureQQBotAccountExists(ctx context.Context, raw json.RawMessage) error {
	accountID, err := channel.QQBotAccountID(raw)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}
	if _, err := s.store.GetQQBotAccount(ctx, accountID); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return fmt.Errorf("%w: qq_bot account %q not found", ErrInvalidInput, accountID)
		}
		return fmt.Errorf("get qq_bot account %q: %w", accountID, err)
	}
	return nil
}

func validateChannelName(raw string) (string, error) {
	name := strings.TrimSpace(raw)
	if name == "" {
		return "", fmt.Errorf("%w: channel name is required", ErrInvalidInput)
	}
	if utf8.RuneCountInString(name) > maxChannelNameRunes {
		return "", fmt.Errorf("%w: channel name must be at most %d characters", ErrInvalidInput, maxChannelNameRunes)
	}
	return name, nil
}
