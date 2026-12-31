package service

import (
	"context"
	"errors"
	"fmt"

	"notify-hub/internal/qqbot"
)

// CreateQQBotBindSession creates a QR binding session owned by principal.
func (s *Service) CreateQQBotBindSession(ctx context.Context, principal string) (qqbot.BindSessionCreated, error) {
	if s.qqbotBindSessions == nil {
		return qqbot.BindSessionCreated{}, fmt.Errorf("%w: bind sessions are not configured", ErrQQBotBridgeUnavailable)
	}
	created, err := s.qqbotBindSessions.Create(ctx, principal)
	if err != nil {
		return qqbot.BindSessionCreated{}, mapQQBotBindError(err)
	}
	return created, nil
}

// PollQQBotBindSession refreshes one QR binding session without revealing secrets.
func (s *Service) PollQQBotBindSession(ctx context.Context, principal, id string) (qqbot.BindSessionPollResult, error) {
	if s.qqbotBindSessions == nil {
		return qqbot.BindSessionPollResult{}, fmt.Errorf("%w: bind sessions are not configured", ErrQQBotBridgeUnavailable)
	}
	result, err := s.qqbotBindSessions.Poll(ctx, principal, id)
	if err != nil {
		return qqbot.BindSessionPollResult{}, mapQQBotBindError(err)
	}
	return result, nil
}

// QQBotBindSessionQRCode returns the SVG QR code for a session owned by principal.
func (s *Service) QQBotBindSessionQRCode(principal, id string) ([]byte, error) {
	if s.qqbotBindSessions == nil {
		return nil, fmt.Errorf("%w: bind sessions are not configured", ErrQQBotBridgeUnavailable)
	}
	svg, err := s.qqbotBindSessions.QRCode(principal, id)
	if err != nil {
		return nil, mapQQBotBindError(err)
	}
	return svg, nil
}

// CancelQQBotBindSession cancels a session owned by principal.
func (s *Service) CancelQQBotBindSession(ctx context.Context, principal, id string) error {
	if s.qqbotBindSessions == nil {
		return fmt.Errorf("%w: bind sessions are not configured", ErrQQBotBridgeUnavailable)
	}
	if err := s.qqbotBindSessions.Cancel(ctx, principal, id); err != nil {
		return mapQQBotBindError(err)
	}
	return nil
}

func (s *Service) consumeQQBotBindSession(principal, id string) (qqbot.BindSessionCredentials, error) {
	if s.qqbotBindSessions == nil {
		return qqbot.BindSessionCredentials{}, fmt.Errorf("%w: bind sessions are not configured", ErrQQBotBridgeUnavailable)
	}
	credentials, err := s.qqbotBindSessions.Consume(principal, id)
	if err != nil {
		return qqbot.BindSessionCredentials{}, mapQQBotBindError(err)
	}
	return credentials, nil
}

func mapQQBotBindError(err error) error {
	switch {
	case errors.Is(err, qqbot.ErrBindSessionExpired):
		return fmt.Errorf("%w: %v", ErrQQBotBindSessionExpired, err)
	case errors.Is(err, qqbot.ErrBindSessionNotReady):
		return fmt.Errorf("%w: qq bot bind session is not ready", ErrInvalidInput)
	case errors.Is(err, qqbot.ErrBindSessionInvalid):
		return fmt.Errorf("%w: %v", ErrInvalidInput, err)
	default:
		return fmt.Errorf("%w: %v", ErrQQBotBridgeUnavailable, err)
	}
}
