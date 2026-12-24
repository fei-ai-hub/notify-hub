package service_test

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"notify-hub/internal/model"
	"notify-hub/internal/service"
)

const testSenderConfig = `{"host":"smtp.example.com","port":587,"username":"notify","password":"sender-secret","from":"notify@example.com","tls_mode":"starttls"}`

func TestSenderCRUDAndChannelReferences(t *testing.T) {
	svc, st := newTestService(t, 2*time.Second)
	sender, err := svc.CreateSender(t.Context(), service.SenderInput{
		Name:   "shared-smtp",
		Config: json.RawMessage(testSenderConfig),
	})
	if err != nil {
		t.Fatalf("CreateSender() error = %v", err)
	}
	if sender.ID == "" || sender.Name != "shared-smtp" {
		t.Fatalf("created sender = %+v", sender)
	}
	if _, err := svc.CreateSender(t.Context(), service.SenderInput{Name: "shared-smtp", Config: json.RawMessage(testSenderConfig)}); err == nil {
		t.Fatal("duplicate sender name succeeded")
	}

	// Password remains write-only and omitted/*** preserves the old secret.
	updated, err := svc.UpdateSender(t.Context(), sender.ID, service.SenderPatch{
		Config: json.RawMessage(`{"host":"smtp.example.com","port":2525,"username":"notify","password":"***","from":"notify@example.com","tls_mode":"starttls"}`),
	})
	if err != nil {
		t.Fatalf("UpdateSender() error = %v", err)
	}
	if updated.Name != "shared-smtp" {
		t.Fatalf("updated sender = %+v", updated)
	}
	stored, err := st.GetSender(t.Context(), sender.ID)
	if err != nil {
		t.Fatalf("GetSender() error = %v", err)
	}
	var cfg map[string]any
	if err := json.Unmarshal(stored.Config, &cfg); err != nil {
		t.Fatalf("decode sender config: %v", err)
	}
	if cfg["password"] != "sender-secret" || cfg["port"] != float64(2525) {
		t.Fatalf("stored sender config = %+v", cfg)
	}

	// Multiple email channels can share one sender with different targets.
	ops, err := svc.CreateChannel(t.Context(), service.ChannelInput{
		Name:   "ops-mail",
		Type:   model.ChannelTypeEmail,
		Config: json.RawMessage(`{"sender_id":"` + sender.ID + `","to":["ops@example.com"]}`),
	})
	if err != nil {
		t.Fatalf("CreateChannel(ops) error = %v", err)
	}
	dev, err := svc.CreateChannel(t.Context(), service.ChannelInput{
		Name:   "dev-mail",
		Type:   model.ChannelTypeEmail,
		Config: json.RawMessage(`{"sender_id":"` + sender.ID + `","to":["dev@example.com","dev2@example.com"]}`),
	})
	if err != nil {
		t.Fatalf("CreateChannel(dev) error = %v", err)
	}
	if ops.Config == nil || dev.Config == nil {
		t.Fatal("email channels missing config")
	}

	if err := svc.DeleteSender(t.Context(), sender.ID); !errors.Is(err, service.ErrSenderInUse) {
		t.Fatalf("DeleteSender(in use) error = %v, want ErrSenderInUse", err)
	}
	if _, err := svc.CreateChannel(t.Context(), service.ChannelInput{
		Name:   "missing-sender-mail",
		Type:   model.ChannelTypeEmail,
		Config: json.RawMessage(`{"sender_id":"missing","to":["x@example.com"]}`),
	}); !errors.Is(err, service.ErrInvalidInput) {
		t.Fatalf("CreateChannel(missing sender) error = %v, want ErrInvalidInput", err)
	}

	unused, err := svc.CreateSender(t.Context(), service.SenderInput{
		Name:   "unused-smtp",
		Config: json.RawMessage(testSenderConfig),
	})
	if err != nil {
		t.Fatalf("CreateSender(unused) error = %v", err)
	}
	if err := svc.DeleteSender(t.Context(), unused.ID); err != nil {
		t.Fatalf("DeleteSender(unused) error = %v", err)
	}
	if _, err := svc.GetSender(t.Context(), unused.ID); !errors.Is(err, service.ErrSenderNotFound) {
		t.Fatalf("GetSender(deleted) error = %v, want ErrSenderNotFound", err)
	}
}

func TestEmailDeliveryUsesSharedSenderAndRedactsSnapshot(t *testing.T) {
	svc, _ := newTestService(t, 2*time.Second)
	sender, err := svc.CreateSender(t.Context(), service.SenderInput{
		Name:   "loopback-sender",
		Config: json.RawMessage(`{"host":"127.0.0.1","port":1,"username":"notify","password":"sender-secret","from":"notify@example.com","tls_mode":"none"}`),
	})
	if err != nil {
		t.Fatalf("CreateSender() error = %v", err)
	}
	channel, err := svc.CreateChannel(t.Context(), service.ChannelInput{
		Name:   "loopback-mail",
		Type:   model.ChannelTypeEmail,
		Config: json.RawMessage(`{"sender_id":"` + sender.ID + `","to":["ops@example.com"]}`),
	})
	if err != nil {
		t.Fatalf("CreateChannel() error = %v", err)
	}
	notification, err := svc.Send(t.Context(), service.SendInput{Severity: model.SeverityInfo,
		Title:    "mail test",
		Content:  "body",
		Channels: []string{channel.ID},
	})
	if err != nil {
		t.Fatalf("Send() error = %v", err)
	}
	if len(notification.Deliveries) != 1 {
		t.Fatalf("deliveries = %+v", notification.Deliveries)
	}
	snapshot := string(notification.Deliveries[0].ChannelConfig)
	if strings.Contains(snapshot, "sender-secret") || !strings.Contains(snapshot, `"password":"***"`) {
		t.Fatalf("delivery snapshot not redacted: %s", snapshot)
	}
	if !strings.Contains(snapshot, `"host":"127.0.0.1"`) || !strings.Contains(snapshot, "ops@example.com") {
		t.Fatalf("delivery snapshot missing resolved sender/recipient: %s", snapshot)
	}
}
