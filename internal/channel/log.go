package channel

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
)

type logConfig struct {
	Level slog.Level
}

func parseLogConfig(raw json.RawMessage) (logConfig, error) {
	var input struct {
		Level string `json:"level"`
	}
	if len(raw) > 0 {
		if err := decodeConfig(raw, &input); err != nil {
			return logConfig{}, fmt.Errorf("invalid log config: %w", err)
		}
	}

	levelName := strings.ToLower(strings.TrimSpace(input.Level))
	if levelName == "" {
		levelName = "info"
	}
	var level slog.Level
	if err := level.UnmarshalText([]byte(strings.ToUpper(levelName))); err != nil {
		return logConfig{}, fmt.Errorf("log config: invalid level %q", levelName)
	}
	return logConfig{Level: level}, nil
}

// LogSender writes notifications to the application log.
type LogSender struct {
	Logger *slog.Logger
}

// Send implements Sender.
func (s *LogSender) Send(ctx context.Context, raw json.RawMessage, msg Message) error {
	cfg, err := parseLogConfig(raw)
	if err != nil {
		return err
	}
	logger := s.Logger
	if logger == nil {
		logger = slog.Default()
	}
	if !logger.Enabled(ctx, cfg.Level) {
		return fmt.Errorf("log channel level %s is filtered by the application log level", cfg.Level)
	}
	logger.Log(ctx, cfg.Level, "notification dispatched",
		"notification_id", msg.NotificationID,
		"title", msg.Title,
		"severity", string(msg.Severity),
		"content", msg.Content,
		"metadata", string(metadataOrEmpty(msg.Metadata)),
	)
	return nil
}
