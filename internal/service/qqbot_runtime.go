package service

import (
	"context"
	"fmt"
	"time"

	"notify-hub/internal/channel"
	"notify-hub/internal/model"
	"notify-hub/internal/qqbot"
)

const qqbotRuntimeBridgeTimeout = 10 * time.Second

func (s *Service) qqbotChannelRuntimeConfig(ctx context.Context, channelID string) (channel.QQBotConfig, error) {
	channelEntity, err := s.store.GetChannel(ctx, channelID)
	if err != nil {
		return channel.QQBotConfig{}, err
	}
	if channelEntity.Type != model.ChannelTypeQQBot {
		return channel.QQBotConfig{}, fmt.Errorf("%w: channel is not a qq_bot channel", ErrInvalidInput)
	}
	cfg, err := channel.ParseQQBotConfig(channelEntity.Config)
	if err != nil {
		return channel.QQBotConfig{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}
	return cfg, nil
}

// GetQQBotChannelTargets returns recently observed group/c2c targets for the
// channel's account and sandbox key.
func (s *Service) GetQQBotChannelTargets(ctx context.Context, channelID string) (qqbot.ObservedTargets, error) {
	cfg, err := s.qqbotChannelRuntimeConfig(ctx, channelID)
	if err != nil {
		return qqbot.ObservedTargets{}, err
	}
	if s.qqbotBridge == nil {
		return qqbot.ObservedTargets{}, fmt.Errorf("%w: bridge client is not configured", ErrQQBotBridgeUnavailable)
	}
	callCtx, cancel := context.WithTimeout(ctx, qqbotRuntimeBridgeTimeout)
	defer cancel()
	targets, err := s.qqbotBridge.GetObservedTargets(callCtx, qqbot.AccountKey(cfg.AccountID, cfg.Sandbox))
	if err != nil {
		return qqbot.ObservedTargets{}, fmt.Errorf("%w: %v", ErrQQBotBridgeUnavailable, err)
	}
	if targets == nil {
		return qqbot.ObservedTargets{Groups: []qqbot.ObservedTarget{}, C2C: []qqbot.ObservedTarget{}}, nil
	}
	if targets.Groups == nil {
		targets.Groups = []qqbot.ObservedTarget{}
	}
	if targets.C2C == nil {
		targets.C2C = []qqbot.ObservedTarget{}
	}
	return *targets, nil
}

// GetQQBotChannelStatus returns the credential-free runtime status for the
// channel's account and sandbox key.
func (s *Service) GetQQBotChannelStatus(ctx context.Context, channelID string) (*qqbot.AccountStatus, error) {
	cfg, err := s.qqbotChannelRuntimeConfig(ctx, channelID)
	if err != nil {
		return nil, err
	}
	if s.qqbotBridge == nil {
		return nil, fmt.Errorf("%w: bridge client is not configured", ErrQQBotBridgeUnavailable)
	}
	callCtx, cancel := context.WithTimeout(ctx, qqbotRuntimeBridgeTimeout)
	defer cancel()
	status, err := s.qqbotBridge.GetAccountStatus(callCtx, qqbot.AccountKey(cfg.AccountID, cfg.Sandbox))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrQQBotBridgeUnavailable, err)
	}
	return status, nil
}
