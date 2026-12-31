package service_test

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"notify-hub/internal/channel"
	"notify-hub/internal/model"
	"notify-hub/internal/qqbot"
	"notify-hub/internal/service"
	"notify-hub/internal/store"
)

func newQQBotRuntimeService(t *testing.T, bridgeURL string) (*service.Service, *store.SQLiteStore) {
	t.Helper()
	st, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "qqbot-runtime.db"), []byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	registry, err := channel.NewRegistryWithPolicy(logger, nil)
	if err != nil {
		t.Fatalf("NewRegistryWithPolicy() error = %v", err)
	}
	client, err := qqbot.NewClient(bridgeURL)
	if err != nil {
		t.Fatalf("NewClient() error = %v", err)
	}
	svc := service.New(st, registry, logger, 2*time.Second, 0)
	svc.SetQQBotBridgeClient(client)
	return svc, st
}

func TestQQBotRuntimeServiceQueriesTargetsAndStatusByChannelAccountKey(t *testing.T) {
	var paths []string
	bridge := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.Method+" "+r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/internal/qqbot/accounts/acct-1:true/observed-targets":
			_, _ = w.Write([]byte(`{"groups":[{"id":"group-openid-1","last_seen_at":"2026-12-31T12:00:00Z"}],"c2c":[{"id":"user-openid-1","last_seen_at":"2026-12-31T12:01:00Z"}]}`))
		case "/internal/qqbot/accounts/acct-1:true/status":
			_, _ = w.Write([]byte(`{"account_key":"acct-1:true","state":"connected"}`))
		case "/internal/qqbot/accounts/acct-1:false/observed-targets":
			_, _ = w.Write([]byte(`{"groups":[],"c2c":[]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer bridge.Close()
	svc, st := newQQBotRuntimeService(t, bridge.URL)
	ctx := t.Context()
	seedQQBotTestAccount(t, st, "acct-1", "runtime-secret")
	channelEntity, err := svc.CreateChannel(ctx, service.ChannelInput{
		Name: "runtime-qq", Type: model.ChannelTypeQQBot,
		Config: json.RawMessage(`{"account_id":"acct-1","target_type":"group","target_id":"group-openid","sandbox":true}`),
	})
	if err != nil {
		t.Fatalf("CreateChannel() error = %v", err)
	}

	targets, err := svc.GetQQBotChannelTargets(ctx, channelEntity.ID)
	if err != nil {
		t.Fatalf("GetQQBotChannelTargets() error = %v", err)
	}
	if len(targets.Groups) != 1 || targets.Groups[0].ID != "group-openid-1" ||
		len(targets.C2C) != 1 || targets.C2C[0].ID != "user-openid-1" {
		t.Fatalf("targets = %+v", targets)
	}
	status, err := svc.GetQQBotChannelStatus(ctx, channelEntity.ID)
	if err != nil {
		t.Fatalf("GetQQBotChannelStatus() error = %v", err)
	}
	if status.AccountKey != "acct-1:true" || status.State != "connected" {
		t.Fatalf("status = %+v", status)
	}

	channelFalse, err := svc.CreateChannel(ctx, service.ChannelInput{
		Name: "runtime-qq-prod", Type: model.ChannelTypeQQBot,
		Config: json.RawMessage(`{"account_id":"acct-1","target_type":"group","target_id":"group-openid","sandbox":false}`),
	})
	if err != nil {
		t.Fatalf("CreateChannel(prod) error = %v", err)
	}
	empty, err := svc.GetQQBotChannelTargets(ctx, channelFalse.ID)
	if err != nil {
		t.Fatalf("GetQQBotChannelTargets(empty) error = %v", err)
	}
	if empty.Groups == nil || empty.C2C == nil || len(empty.Groups) != 0 || len(empty.C2C) != 0 {
		t.Fatalf("empty targets = %+v, want non-nil empty slices", empty)
	}
	if len(paths) != 3 || paths[0] != "GET /internal/qqbot/accounts/acct-1:true/observed-targets" {
		t.Fatalf("bridge paths = %v", paths)
	}
}

func TestQQBotRuntimeServiceValidationAndBridgeFailure(t *testing.T) {
	svc, st := newQQBotRuntimeService(t, "http://127.0.0.1:1")
	ctx := t.Context()
	seedQQBotTestAccount(t, st, "acct-1", "runtime-secret")
	qqChannel, err := svc.CreateChannel(ctx, service.ChannelInput{
		Name: "runtime-qq", Type: model.ChannelTypeQQBot,
		Config: json.RawMessage(`{"account_id":"acct-1","target_type":"c2c","target_id":"user-openid"}`),
	})
	if err != nil {
		t.Fatalf("CreateChannel() error = %v", err)
	}
	logChannel, err := svc.CreateChannel(ctx, service.ChannelInput{
		Name: "runtime-log", Type: model.ChannelTypeLog, Config: json.RawMessage(`{"level":"info"}`),
	})
	if err != nil {
		t.Fatalf("CreateChannel(log) error = %v", err)
	}

	if _, err := svc.GetQQBotChannelTargets(ctx, logChannel.ID); !errors.Is(err, service.ErrInvalidInput) {
		t.Fatalf("GetQQBotChannelTargets(log) error = %v, want ErrInvalidInput", err)
	}
	if _, err := svc.GetQQBotChannelStatus(ctx, logChannel.ID); !errors.Is(err, service.ErrInvalidInput) {
		t.Fatalf("GetQQBotChannelStatus(log) error = %v, want ErrInvalidInput", err)
	}
	if _, err := svc.GetQQBotChannelTargets(ctx, "missing-channel"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("GetQQBotChannelTargets(missing) error = %v, want store.ErrNotFound", err)
	}
	if _, err := svc.GetQQBotChannelTargets(ctx, qqChannel.ID); !errors.Is(err, service.ErrQQBotBridgeUnavailable) {
		t.Fatalf("GetQQBotChannelTargets(bridge down) error = %v, want ErrQQBotBridgeUnavailable", err)
	} else if strings.Contains(err.Error(), "runtime-secret") {
		t.Fatalf("bridge error leaked secret: %v", err)
	}
	if _, err := svc.GetQQBotChannelStatus(ctx, qqChannel.ID); !errors.Is(err, service.ErrQQBotBridgeUnavailable) {
		t.Fatalf("GetQQBotChannelStatus(bridge down) error = %v, want ErrQQBotBridgeUnavailable", err)
	}
}
