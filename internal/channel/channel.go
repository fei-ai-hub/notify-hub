package channel

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"time"

	"notify-hub/internal/model"
)

// Message is the normalized payload handed to a channel sender.
type Message struct {
	NotificationID string
	Title          string
	Content        string
	// OriginalContent is the undecorated notification content before the
	// registry appends the per-attempt send time footer. Senders use it for
	// error redaction without changing the wire content.
	OriginalContent string
	Severity        model.Severity
	Metadata        json.RawMessage
	SentAt          time.Time
	AttemptAt       time.Time
}

// Sender delivers a message using a channel-specific configuration.
type Sender interface {
	Send(ctx context.Context, config json.RawMessage, msg Message) error
}

// Registry dispatches messages to the sender registered for a channel type.
type Registry struct {
	senders       map[model.ChannelType]Sender
	webhookPolicy *webhookHostPolicy
	now           func() time.Time
}

const sendTimeLayout = "2006-01-02 15:04:05"

var sendTimeLocation = time.FixedZone("Asia/Shanghai", 8*60*60)

func formatSendTime(sentAt time.Time) string {
	return sentAt.In(sendTimeLocation).Format(sendTimeLayout)
}

// AppendSendTime appends the human-readable Beijing send time footer to a
// channel message body. The stored notification content remains unchanged.
func AppendSendTime(content string, sentAt time.Time) string {
	return content + "\n发送时间：" + formatSendTime(sentAt)
}

// NewRegistry builds a registry with all built-in senders and the default
// webhook policy: public HTTP(S) targets only.
func NewRegistry(logger *slog.Logger) *Registry {
	registry, err := NewRegistryWithPolicy(logger, nil)
	if err != nil {
		// A nil allowlist cannot fail validation.
		panic(err)
	}
	return registry
}

// RegistryOptions customizes sender registration without changing built-ins.
type RegistryOptions struct {
	ExtraSenders map[model.ChannelType]Sender
	// Now optionally overrides the clock used for per-attempt send time
	// footers. Nil selects time.Now.
	Now func() time.Time
}

// NewRegistryWithPolicy builds a registry whose webhook and IM push bridge
// senders only accept hosts matching the optional allowlist. Without an
// allowlist, public hosts are allowed and private or reserved addresses are
// rejected.
func NewRegistryWithPolicy(logger *slog.Logger, webhookAllowedHosts []string) (*Registry, error) {
	return NewRegistryWithOptions(logger, webhookAllowedHosts, RegistryOptions{})
}

// NewRegistryWithOptions builds a registry with built-in senders plus optional
// injected senders such as the qq_bot bridge sender.
func NewRegistryWithOptions(logger *slog.Logger, webhookAllowedHosts []string, opts RegistryOptions) (*Registry, error) {
	if logger == nil {
		logger = slog.Default()
	}
	policy, err := newWebhookHostPolicy(webhookAllowedHosts)
	if err != nil {
		return nil, err
	}
	senders := map[model.ChannelType]Sender{
		model.ChannelTypeWebhook:      &WebhookSender{policy: policy},
		model.ChannelTypeEmail:        &EmailSender{},
		model.ChannelTypeLog:          &LogSender{Logger: logger},
		model.ChannelTypeIMPushBridge: &IMPushBridgeSender{policy: policy},
		model.ChannelTypeBark:         &BarkSender{policy: policy},
	}
	for channelType, sender := range opts.ExtraSenders {
		if sender != nil {
			senders[channelType] = sender
		}
	}
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	return &Registry{
		senders:       senders,
		webhookPolicy: policy,
		now:           now,
	}, nil
}

// Send delivers msg through the sender matching channel.Type.
func (r *Registry) Send(ctx context.Context, channel *model.Channel, msg Message) error {
	sender, ok := r.senders[channel.Type]
	if !ok {
		return fmt.Errorf("unsupported channel type %q", channel.Type)
	}
	now := r.now
	if now == nil {
		now = time.Now
	}
	// Each actual delivery attempt gets the current Beijing time appended to
	// its body; retries and fallback attempts therefore carry their own time.
	attemptAt := now()
	msg.OriginalContent = msg.Content
	msg.AttemptAt = attemptAt
	if channel.Type != model.ChannelTypeEmail {
		msg.Content = AppendSendTime(msg.Content, attemptAt)
	}
	return sender.Send(ctx, channel.Config, msg)
}

// ValidateConfig parses and validates channel configuration, including the
// configured webhook host allowlist.
func (r *Registry) ValidateConfig(channelType model.ChannelType, raw json.RawMessage) error {
	if err := ValidateConfig(channelType, raw); err != nil {
		return err
	}
	switch channelType {
	case model.ChannelTypeWebhook:
		cfg, err := parseWebhookConfig(raw)
		if err != nil {
			return err
		}
		return r.webhookPolicy.validate(cfg)
	case model.ChannelTypeIMPushBridge:
		cfg, err := parseIMPushBridgeConfig(raw)
		if err != nil {
			return err
		}
		if err := r.webhookPolicy.validateHost(cfg.hostname); err != nil {
			return fmt.Errorf("im_push_bridge config: %w", err)
		}
		return nil
	case model.ChannelTypeBark:
		cfg, err := parseBarkConfig(raw)
		if err != nil {
			return err
		}
		if err := r.webhookPolicy.validateHost(cfg.hostname); err != nil {
			return fmt.Errorf("bark config: %w", err)
		}
		return nil
	default:
		return nil
	}
}

// ValidateConfig parses and validates channel configuration for the given type.
func ValidateConfig(channelType model.ChannelType, raw json.RawMessage) error {
	if len(raw) == 0 {
		return fmt.Errorf("config is required")
	}
	switch channelType {
	case model.ChannelTypeWebhook:
		_, err := parseWebhookConfig(raw)
		return err
	case model.ChannelTypeEmail:
		_, err := parseEmailChannelConfig(raw)
		return err
	case model.ChannelTypeLog:
		_, err := parseLogConfig(raw)
		return err
	case model.ChannelTypeIMPushBridge:
		_, err := parseIMPushBridgeConfig(raw)
		return err
	case model.ChannelTypeBark:
		_, err := parseBarkConfig(raw)
		return err
	case model.ChannelTypeQQBot:
		_, err := ParseQQBotConfig(raw)
		return err
	default:
		return fmt.Errorf("unsupported channel type %q", channelType)
	}
}

func metadataOrEmpty(raw json.RawMessage) json.RawMessage {
	if len(raw) == 0 {
		return json.RawMessage(`{}`)
	}
	return raw
}

// decodeConfig decodes a channel config and rejects unknown fields so that a
// misspelled key cannot silently fall back to a default value.
func decodeConfig(raw json.RawMessage, dst any) error {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(dst); err != nil {
		return err
	}
	if decoder.More() {
		return fmt.Errorf("unexpected trailing JSON value")
	}
	return nil
}
