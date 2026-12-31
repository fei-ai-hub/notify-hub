package service_test

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"notify-hub/internal/model"
	"notify-hub/internal/service"
	"notify-hub/internal/store"
)

func TestDeleteQQBotAccountIgnoresUnrelatedMalformedChannels(t *testing.T) {
	svc, st := newTestService(t, 2*time.Second)
	ctx := t.Context()
	now := time.Now().UTC().Truncate(time.Microsecond)
	for _, account := range []*model.QQBotAccount{
		{ID: "acct-a", Name: "bot-a", AppID: "1000000001"},
		{ID: "acct-b", Name: "bot-b", AppID: "1000000002"},
	} {
		account.ClientSecret = "secret-" + account.ID
		account.CreatedAt = now
		account.UpdatedAt = now
		if err := st.CreateQQBotAccount(ctx, account); err != nil {
			t.Fatalf("seed account %s: %v", account.ID, err)
		}
	}
	for _, channel := range []*model.Channel{
		{
			ID: "ch-broken-json", Name: "a-broken-json", Type: model.ChannelTypeQQBot,
			Enabled: true, Config: json.RawMessage(`{`),
		},
		{
			ID: "ch-malformed-b", Name: "b-malformed", Type: model.ChannelTypeQQBot,
			Enabled: true, Config: json.RawMessage(`{"account_id":"acct-b","target_type":"group"}`),
		},
		{
			ID: "ch-malformed-none", Name: "c-malformed-none", Type: model.ChannelTypeQQBot,
			Enabled: true, Config: json.RawMessage(`{"target_type":"group","target_id":"gid"}`),
		},
	} {
		channel.CreatedAt = now
		channel.UpdatedAt = now
		if err := st.CreateChannel(ctx, channel); err != nil {
			t.Fatalf("seed channel %s: %v", channel.ID, err)
		}
	}

	if err := svc.DeleteQQBotAccount(ctx, "acct-a"); err != nil {
		t.Fatalf("DeleteQQBotAccount(unrelated to malformed channels) error = %v", err)
	}
	if err := svc.DeleteQQBotAccount(ctx, "acct-b"); !errors.Is(err, service.ErrQQBotAccountInUse) {
		t.Fatalf("DeleteQQBotAccount(referenced by malformed channel) error = %v, want ErrQQBotAccountInUse", err)
	}
}

func TestQQBotAccountServiceValidationAndSecretSemantics(t *testing.T) {
	svc, st := newTestService(t, 2*time.Second)
	ctx := t.Context()

	invalid := []service.QQBotAccountInput{
		{Name: " ", AppID: "1000000001", ClientSecret: "secret"},
		{Name: strings.Repeat("a", 101), AppID: "1000000001", ClientSecret: "secret"},
		{Name: "bot", AppID: "", ClientSecret: "secret"},
		{Name: "bot", AppID: "abc", ClientSecret: "secret"},
		{Name: "bot", AppID: strings.Repeat("1", 65), ClientSecret: "secret"},
		{Name: "bot", AppID: "1000000001", ClientSecret: "  "},
		{Name: "bot", AppID: "1000000001", ClientSecret: "bad\u0000secret"},
		{Name: "bot", AppID: "1000000001", ClientSecret: strings.Repeat("s", 257)},
		{Name: "bot", AppID: "1000000001", ClientSecret: "***"},
	}
	for i, input := range invalid {
		if _, err := svc.CreateQQBotAccount(ctx, input); !errors.Is(err, service.ErrInvalidInput) {
			t.Fatalf("invalid input %d error = %v, want ErrInvalidInput", i, err)
		}
	}

	created, err := svc.CreateQQBotAccount(ctx, service.QQBotAccountInput{
		Name: "  ops-bot  ", AppID: " 1000000001 ", ClientSecret: " initial-secret ",
	})
	if err != nil {
		t.Fatalf("CreateQQBotAccount() error = %v", err)
	}
	if created.ID == "" || created.Name != "ops-bot" || created.AppID != "1000000001" || created.ClientSecret != "initial-secret" {
		t.Fatalf("created account = %+v", created)
	}
	stored, err := st.GetQQBotAccount(ctx, created.ID)
	if err != nil {
		t.Fatalf("GetQQBotAccount() error = %v", err)
	}
	if stored.ClientSecret != "initial-secret" {
		t.Fatalf("stored secret = %q", stored.ClientSecret)
	}

	if _, err := svc.CreateQQBotAccount(ctx, service.QQBotAccountInput{
		Name: "duplicate-name", AppID: "1000000002", ClientSecret: "secret",
	}); err != nil {
		t.Fatalf("create second account: %v", err)
	}
	if _, err := svc.CreateQQBotAccount(ctx, service.QQBotAccountInput{
		Name: "ops-bot", AppID: "1000000003", ClientSecret: "secret",
	}); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("duplicate name error = %v, want ErrConflict", err)
	}
	if _, err := svc.CreateQQBotAccount(ctx, service.QQBotAccountInput{
		Name: "duplicate-app", AppID: "1000000001", ClientSecret: "secret",
	}); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("duplicate app_id error = %v, want ErrConflict", err)
	}

	name := "ops-bot-renamed"
	if updated, err := svc.UpdateQQBotAccount(ctx, created.ID, service.QQBotAccountPatch{Name: &name}); err != nil {
		t.Fatalf("UpdateQQBotAccount(name) error = %v", err)
	} else if updated.Name != name || updated.ClientSecret != "initial-secret" {
		t.Fatalf("UpdateQQBotAccount(name) = %+v", updated)
	}
	redacted := "***"
	if updated, err := svc.UpdateQQBotAccount(ctx, created.ID, service.QQBotAccountPatch{ClientSecret: &redacted}); err != nil {
		t.Fatalf("UpdateQQBotAccount(***) error = %v", err)
	} else if updated.ClientSecret != "initial-secret" {
		t.Fatalf("redacted PATCH changed secret: %+v", updated)
	}
	replacement := "rotated-secret"
	if updated, err := svc.UpdateQQBotAccount(ctx, created.ID, service.QQBotAccountPatch{ClientSecret: &replacement}); err != nil {
		t.Fatalf("UpdateQQBotAccount(new secret) error = %v", err)
	} else if updated.ClientSecret != replacement || updated.AppID != "1000000001" {
		t.Fatalf("UpdateQQBotAccount(new secret) = %+v", updated)
	}
	stored, _ = st.GetQQBotAccount(ctx, created.ID)
	if stored.ClientSecret != replacement {
		t.Fatalf("stored rotated secret = %q", stored.ClientSecret)
	}

	if _, err := svc.GetQQBotAccount(ctx, "missing"); !errors.Is(err, service.ErrQQBotAccountNotFound) {
		t.Fatalf("Get(missing) error = %v", err)
	}
	if _, err := svc.UpdateQQBotAccount(ctx, "missing", service.QQBotAccountPatch{Name: &name}); !errors.Is(err, service.ErrQQBotAccountNotFound) {
		t.Fatalf("Update(missing) error = %v", err)
	}
	if err := svc.DeleteQQBotAccount(ctx, "missing"); !errors.Is(err, service.ErrQQBotAccountNotFound) {
		t.Fatalf("Delete(missing) error = %v", err)
	}

	channel, err := svc.CreateChannel(ctx, service.ChannelInput{
		Name: "ops-qq", Type: model.ChannelTypeQQBot,
		Config: json.RawMessage(`{"account_id":"` + created.ID + `","target_type":"group","target_id":"group-openid"}`),
	})
	if err != nil {
		t.Fatalf("CreateChannel() error = %v", err)
	}
	if err := svc.DeleteQQBotAccount(ctx, created.ID); !errors.Is(err, service.ErrQQBotAccountInUse) {
		t.Fatalf("Delete(in use) error = %v, want ErrQQBotAccountInUse", err)
	}
	if err := svc.DeleteChannel(ctx, channel.ID); err != nil {
		t.Fatalf("DeleteChannel() error = %v", err)
	}
	if err := svc.DeleteQQBotAccount(ctx, created.ID); err != nil {
		t.Fatalf("Delete(unreferenced) error = %v", err)
	}
}
