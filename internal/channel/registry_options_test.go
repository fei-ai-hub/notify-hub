package channel

import (
	"context"
	"encoding/json"
	"testing"

	"notify-hub/internal/model"
)

type recordingSender struct {
	calls int
	last  json.RawMessage
}

func (s *recordingSender) Send(_ context.Context, raw json.RawMessage, _ Message) error {
	s.calls++
	s.last = append(json.RawMessage(nil), raw...)
	return nil
}

func TestRegistryOptionsAddsExtraSenderAndKeepsBuiltins(t *testing.T) {
	extra := &recordingSender{}
	registry, err := NewRegistryWithOptions(nil, nil, RegistryOptions{
		ExtraSenders: map[model.ChannelType]Sender{model.ChannelTypeQQBot: extra},
	})
	if err != nil {
		t.Fatalf("NewRegistryWithOptions() error = %v", err)
	}
	channel := &model.Channel{
		Type:   model.ChannelTypeQQBot,
		Config: json.RawMessage(`{"account_id":"a","target_type":"group","target_id":"g"}`),
	}
	if err := registry.Send(context.Background(), channel, Message{Title: "t", Content: "c"}); err != nil {
		t.Fatalf("Send(qq_bot) error = %v", err)
	}
	if extra.calls != 1 || string(extra.last) != string(channel.Config) {
		t.Fatalf("extra sender calls=%d last=%s", extra.calls, extra.last)
	}
	if registry.senders[model.ChannelTypeLog] == nil || registry.senders[model.ChannelTypeBark] == nil {
		t.Fatal("built-in senders were removed")
	}
}
