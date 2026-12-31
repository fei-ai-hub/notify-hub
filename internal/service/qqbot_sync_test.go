package service_test

import (
	"sync/atomic"
	"testing"
	"time"

	"notify-hub/internal/model"
	"notify-hub/internal/service"
)

type recordingQQBotSyncNotifier struct {
	count     atomic.Int32
	activated []string
}

func (n *recordingQQBotSyncNotifier) Trigger() {
	n.count.Add(1)
}

func (n *recordingQQBotSyncNotifier) ActivateBoundAccount(accountID string) {
	n.activated = append(n.activated, accountID)
}

func TestQQBotServiceMutationsTriggerSync(t *testing.T) {
	svc, _ := newTestService(t, 2*time.Second)
	ctx := t.Context()
	notifier := &recordingQQBotSyncNotifier{}
	svc.SetQQBotSyncNotifier(notifier)
	if notifier.count.Load() != 0 {
		t.Fatalf("initial trigger count = %d", notifier.count.Load())
	}

	account, err := svc.CreateQQBotAccount(ctx, service.QQBotAccountInput{
		Name: "ops-bot", AppID: "1000000001", ClientSecret: "secret",
	})
	if err != nil {
		t.Fatalf("CreateQQBotAccount() error = %v", err)
	}
	if got := notifier.count.Load(); got != 1 {
		t.Fatalf("trigger count after account create = %d, want 1", got)
	}
	name := "ops-bot-2"
	if _, err := svc.UpdateQQBotAccount(ctx, account.ID, service.QQBotAccountPatch{Name: &name}); err != nil {
		t.Fatalf("UpdateQQBotAccount() error = %v", err)
	}
	if got := notifier.count.Load(); got != 2 {
		t.Fatalf("trigger count after account update = %d, want 2", got)
	}

	if _, err := svc.CreateChannel(ctx, service.ChannelInput{
		Name: "log-channel", Type: model.ChannelTypeLog, Config: []byte(`{"level":"info"}`),
	}); err != nil {
		t.Fatalf("CreateChannel(log) error = %v", err)
	}
	if got := notifier.count.Load(); got != 3 {
		t.Fatalf("trigger count after channel create = %d, want 3", got)
	}

	channel, err := svc.CreateChannel(ctx, service.ChannelInput{
		Name: "qq-channel", Type: model.ChannelTypeQQBot,
		Config: []byte(`{"account_id":"` + account.ID + `","target_type":"group","target_id":"gid"}`),
	})
	if err != nil {
		t.Fatalf("CreateChannel(qq_bot) error = %v", err)
	}
	if got := notifier.count.Load(); got != 4 {
		t.Fatalf("trigger count after qq channel create = %d, want 4", got)
	}
	enabled := false
	if _, err := svc.UpdateChannel(ctx, channel.ID, service.ChannelPatch{Enabled: &enabled}); err != nil {
		t.Fatalf("UpdateChannel(qq_bot) error = %v", err)
	}
	if got := notifier.count.Load(); got != 5 {
		t.Fatalf("trigger count after channel update = %d, want 5", got)
	}
	if err := svc.DeleteChannel(ctx, channel.ID); err != nil {
		t.Fatalf("DeleteChannel(qq_bot) error = %v", err)
	}
	if got := notifier.count.Load(); got != 6 {
		t.Fatalf("trigger count after channel delete = %d, want 6", got)
	}
	if err := svc.DeleteQQBotAccount(ctx, account.ID); err != nil {
		t.Fatalf("DeleteQQBotAccount() error = %v", err)
	}
	if got := notifier.count.Load(); got != 7 {
		t.Fatalf("trigger count after account delete = %d, want 7", got)
	}
}
