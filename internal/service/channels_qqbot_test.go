package service_test

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"notify-hub/internal/model"
	"notify-hub/internal/service"
)

func TestCreateQQBotChannelRequiresExistingAccountWithoutStoringSecret(t *testing.T) {
	svc, st := newTestService(t, 2*time.Second)
	ctx := t.Context()

	config := json.RawMessage(`{
		"account_id":"missing-account",
		"target_type":"group",
		"target_id":"group-openid",
		"sandbox":false,
		"timeout_seconds":10
	}`)
	_, err := svc.CreateChannel(ctx, service.ChannelInput{
		Name: "missing-account-channel", Type: model.ChannelTypeQQBot, Config: config,
	})
	if !errors.Is(err, service.ErrInvalidInput) {
		t.Fatalf("CreateChannel(missing account) error = %v, want ErrInvalidInput", err)
	}

	now := time.Now().UTC().Truncate(time.Microsecond)
	if err := st.CreateQQBotAccount(ctx, &model.QQBotAccount{
		ID: "acct-1", Name: "ops-bot", AppID: "1000000001",
		ClientSecret: "channel-test-secret", CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("seed qq bot account: %v", err)
	}
	config = json.RawMessage(`{
		"account_id":"acct-1",
		"target_type":"c2c",
		"target_id":"user-openid",
		"sandbox":true,
		"timeout_seconds":30
	}`)
	created, err := svc.CreateChannel(ctx, service.ChannelInput{
		Name: "ops-qq", Type: model.ChannelTypeQQBot, Config: config,
	})
	if err != nil {
		t.Fatalf("CreateChannel(valid account) error = %v", err)
	}
	if created.Type != model.ChannelTypeQQBot || !created.Enabled {
		t.Fatalf("created = %+v", created)
	}
	if !jsonEqual(t, created.Config, config) {
		t.Fatalf("stored channel config = %s, want original %s", created.Config, config)
	}
	if strings.Contains(string(created.Config), "channel-test-secret") ||
		strings.Contains(string(created.Config), "1000000001") ||
		strings.Contains(string(created.Config), "client_secret") {
		t.Fatalf("channel config leaked account secret fields: %s", created.Config)
	}

	replacement := json.RawMessage(`{
		"account_id":"missing-account",
		"target_type":"group",
		"target_id":"group-openid",
		"sandbox":false,
		"timeout_seconds":10
	}`)
	if _, err := svc.UpdateChannel(ctx, created.ID, service.ChannelPatch{Config: replacement}); !errors.Is(err, service.ErrInvalidInput) {
		t.Fatalf("UpdateChannel(missing account) error = %v, want ErrInvalidInput", err)
	}
	updated, err := st.GetChannel(ctx, created.ID)
	if err != nil {
		t.Fatalf("GetChannel() error = %v", err)
	}
	if !jsonEqual(t, updated.Config, config) {
		t.Fatalf("failed update mutated channel config: %s", updated.Config)
	}

	validReplacement := json.RawMessage(`{
		"account_id":"acct-1",
		"target_type":"group",
		"target_id":"group-openid",
		"sandbox":false,
		"timeout_seconds":5
	}`)
	updated, err = svc.UpdateChannel(ctx, created.ID, service.ChannelPatch{Config: validReplacement})
	if err != nil {
		t.Fatalf("UpdateChannel(valid) error = %v", err)
	}
	if !jsonEqual(t, updated.Config, validReplacement) {
		t.Fatalf("updated config = %s, want %s", updated.Config, validReplacement)
	}
}

func TestQQBotChannelPersistsNormalizedDefaultsOnCreateAndUpdate(t *testing.T) {
	svc, st := newTestService(t, 2*time.Second)
	ctx := t.Context()
	now := time.Now().UTC().Truncate(time.Microsecond)
	if err := st.CreateQQBotAccount(ctx, &model.QQBotAccount{
		ID: "acct-1", Name: "ops-bot", AppID: "1000000001",
		ClientSecret: "channel-default-secret", CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("seed qq bot account: %v", err)
	}

	created, err := svc.CreateChannel(ctx, service.ChannelInput{
		Name: "defaults-qq", Type: model.ChannelTypeQQBot,
		Config: json.RawMessage(`{"account_id":" acct-1 ","target_type":" C2C ","target_id":" user-openid "}`),
	})
	if err != nil {
		t.Fatalf("CreateChannel() error = %v", err)
	}
	assertNormalizedQQBotConfig(t, created.Config, map[string]any{
		"account_id": "acct-1", "target_type": "c2c", "target_id": "user-openid",
		"sandbox": false, "timeout_seconds": float64(10),
	})
	stored, err := st.GetChannel(ctx, created.ID)
	if err != nil {
		t.Fatalf("GetChannel() error = %v", err)
	}
	assertNormalizedQQBotConfig(t, stored.Config, map[string]any{
		"account_id": "acct-1", "target_type": "c2c", "target_id": "user-openid",
		"sandbox": false, "timeout_seconds": float64(10),
	})

	updated, err := svc.UpdateChannel(ctx, created.ID, service.ChannelPatch{
		Config: json.RawMessage(`{"account_id":"acct-1","target_type":" GROUP ","target_id":" group-openid "}`),
	})
	if err != nil {
		t.Fatalf("UpdateChannel() error = %v", err)
	}
	assertNormalizedQQBotConfig(t, updated.Config, map[string]any{
		"account_id": "acct-1", "target_type": "group", "target_id": "group-openid",
		"sandbox": false, "timeout_seconds": float64(10),
	})
	stored, err = st.GetChannel(ctx, created.ID)
	if err != nil {
		t.Fatalf("GetChannel(after update) error = %v", err)
	}
	assertNormalizedQQBotConfig(t, stored.Config, map[string]any{
		"account_id": "acct-1", "target_type": "group", "target_id": "group-openid",
		"sandbox": false, "timeout_seconds": float64(10),
	})
}

func assertNormalizedQQBotConfig(t *testing.T, raw json.RawMessage, want map[string]any) {
	t.Helper()
	var got map[string]any
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("decode qq_bot config %s: %v", raw, err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("qq_bot config = %s (%+v), want %+v", raw, got, want)
	}
}

func jsonEqual(t *testing.T, left, right json.RawMessage) bool {
	t.Helper()
	var leftValue, rightValue any
	if err := json.Unmarshal(left, &leftValue); err != nil {
		t.Fatalf("decode left JSON: %v", err)
	}
	if err := json.Unmarshal(right, &rightValue); err != nil {
		t.Fatalf("decode right JSON: %v", err)
	}
	return reflect.DeepEqual(leftValue, rightValue)
}
