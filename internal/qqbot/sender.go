package qqbot

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"
	"unicode/utf16"

	"notify-hub/internal/channel"
	"notify-hub/internal/model"
)

const maxTextUTF16Units = 5000

// AccountStore reads shared QQ bot account credentials for delivery.
type AccountStore interface {
	GetQQBotAccount(ctx context.Context, id string) (*model.QQBotAccount, error)
}

// Resyncer asks notify-hub to synchronize one account to bot-bridge again when
// the bridge reports that the account is not loaded.
type Resyncer interface {
	SyncAccount(ctx context.Context, accountID string, sandbox bool) error
}

// Sender implements channel.Sender for qq_bot channels.
type Sender struct {
	Accounts AccountStore
	Client   *Client
	Resyncer Resyncer
	Logger   *slog.Logger
}

// Send implements channel.Sender.
func (s *Sender) Send(ctx context.Context, raw json.RawMessage, msg channel.Message) error {
	cfg, err := channel.ParseQQBotConfig(raw)
	if err != nil {
		return err
	}
	account, err := s.Accounts.GetQQBotAccount(ctx, cfg.AccountID)
	if err != nil {
		return fmt.Errorf("load qq_bot account %q: %w", cfg.AccountID, err)
	}

	text := msg.Title + "\n" + msg.Content
	if len(utf16.Encode([]rune(text))) > maxTextUTF16Units {
		return fmt.Errorf("qq_bot message exceeds %d UTF-16 code units", maxTextUTF16Units)
	}

	timeout := time.Duration(cfg.TimeoutSeconds) * time.Second
	callCtx, cancel := context.WithTimeout(ctx, timeout+time.Second)
	defer cancel()

	request := SendRequest{
		AccountKey:     AccountKey(account.ID, cfg.Sandbox),
		TargetType:     cfg.TargetType,
		TargetID:       cfg.TargetID,
		Text:           text,
		TimeoutSeconds: cfg.TimeoutSeconds,
	}
	err = s.Client.Send(callCtx, request)
	if err != nil && isAccountUnavailable(err) && s.Resyncer != nil {
		if syncErr := s.Resyncer.SyncAccount(callCtx, cfg.AccountID, cfg.Sandbox); syncErr != nil {
			s.logger().Warn("qq bot account resync failed",
				"account_id", cfg.AccountID,
				"sandbox", cfg.Sandbox,
				"error", sanitizeText(syncErr.Error(), account.ClientSecret, text, msg.Content, msg.OriginalContent, msg.Title))
		} else {
			err = s.Client.Send(callCtx, request)
		}
	}
	if err == nil {
		return nil
	}
	return sanitizedSendError(err, account.ClientSecret, text, msg.Content, msg.OriginalContent, msg.Title)
}

func (s *Sender) logger() *slog.Logger {
	if s.Logger != nil {
		return s.Logger
	}
	return slog.Default()
}

func isAccountUnavailable(err error) bool {
	var bridgeErr *BridgeError
	return errors.As(err, &bridgeErr) && bridgeErr.Code == ErrorCodeAccountUnavailable
}

func sanitizedSendError(err error, secrets ...string) error {
	var bridgeErr *BridgeError
	if errors.As(err, &bridgeErr) {
		return &BridgeError{
			StatusCode: bridgeErr.StatusCode,
			Code:       bridgeErr.Code,
			Message:    sanitizeText(bridgeErr.Message, secrets...),
		}
	}
	return errors.New(sanitizeText(err.Error(), secrets...))
}
