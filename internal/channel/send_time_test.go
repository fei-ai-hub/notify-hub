package channel

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"notify-hub/internal/model"
)

type captureMessageSender struct {
	mu       sync.Mutex
	messages []Message
}

func (s *captureMessageSender) Send(_ context.Context, _ json.RawMessage, msg Message) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.messages = append(s.messages, msg)
	return nil
}

func (s *captureMessageSender) list() []Message {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Message(nil), s.messages...)
}

func TestRegistryAppendsBeijingSendTimePerAttempt(t *testing.T) {
	now := time.Date(2027, 1, 1, 12, 34, 56, 0, time.UTC)
	capture := &captureMessageSender{}
	registry, err := NewRegistryWithOptions(nil, nil, RegistryOptions{
		ExtraSenders: map[model.ChannelType]Sender{model.ChannelTypeQQBot: capture},
		Now:          func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewRegistryWithOptions() error = %v", err)
	}
	channel := &model.Channel{Type: model.ChannelTypeQQBot, Config: json.RawMessage(`{}`)}
	if err := registry.Send(context.Background(), channel, Message{Title: "标题", Content: "正文"}); err != nil {
		t.Fatalf("Send(first) error = %v", err)
	}
	now = time.Date(2027, 1, 1, 12, 35, 0, 0, time.UTC)
	if err := registry.Send(context.Background(), channel, Message{Title: "标题", Content: "正文"}); err != nil {
		t.Fatalf("Send(second) error = %v", err)
	}
	messages := capture.list()
	if len(messages) != 2 {
		t.Fatalf("captured messages = %d, want 2", len(messages))
	}
	if messages[0].Content != "正文\n发送时间：2027-01-01 20:34:56" {
		t.Fatalf("first content = %q", messages[0].Content)
	}
	if messages[1].Content != "正文\n发送时间：2027-01-01 20:35:00" {
		t.Fatalf("second content = %q", messages[1].Content)
	}
	if messages[0].Title != "标题" {
		t.Fatalf("title changed = %q", messages[0].Title)
	}
}
