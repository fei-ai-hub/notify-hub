package service_test

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"notify-hub/internal/service"
	"notify-hub/internal/store"
)

func TestSendKeyLifecycleAndHashing(t *testing.T) {
	svc, _ := newTestService(t, 2*time.Second)
	ctx := t.Context()

	created, secret, err := svc.CreateSendKey(ctx, service.SendKeyInput{
		Name:            " billing-system ",
		AllowedChannels: []string{" channel-a ", "channel-a", "channel-b"},
	})
	if err != nil {
		t.Fatalf("CreateSendKey() error = %v", err)
	}
	if created.ID == "" || created.Name != "billing-system" {
		t.Fatalf("created send key = %+v", created)
	}
	if !strings.HasPrefix(secret, "nh_send_") || len(secret) < 32 {
		t.Fatalf("generated secret format unexpected: %q", secret)
	}
	sum := sha256.Sum256([]byte(secret))
	wantHash := hex.EncodeToString(sum[:])
	if created.KeyHash != wantHash {
		t.Fatalf("KeyHash = %q, want %q", created.KeyHash, wantHash)
	}
	if created.KeyHint == secret || strings.Contains(created.KeyHint, secret) || !strings.HasSuffix(secret, strings.TrimPrefix(created.KeyHint, "nh_send_…")) {
		t.Fatalf("KeyHint = %q does not identify suffix of secret", created.KeyHint)
	}
	if got := strings.Join(created.AllowedChannels, ","); got != "channel-a,channel-b" {
		t.Fatalf("AllowedChannels = %v, want normalized list", created.AllowedChannels)
	}
	encoded, err := json.Marshal(created)
	if err != nil {
		t.Fatalf("marshal send key: %v", err)
	}
	if strings.Contains(string(encoded), secret) || strings.Contains(string(encoded), wantHash) {
		t.Fatalf("marshaled send key leaked secret or hash: %s", encoded)
	}

	items, err := svc.ListSendKeys(ctx)
	if err != nil {
		t.Fatalf("ListSendKeys() error = %v", err)
	}
	if len(items) != 1 || items[0].ID != created.ID {
		t.Fatalf("ListSendKeys() = %+v", items)
	}

	found, err := svc.FindSendKeyByHash(ctx, wantHash)
	if err != nil {
		t.Fatalf("FindSendKeyByHash() error = %v", err)
	}
	if found.ID != created.ID || strings.Join(found.AllowedChannels, ",") != "channel-a,channel-b" {
		t.Fatalf("FindSendKeyByHash() = %+v", found)
	}

	if _, _, err := svc.CreateSendKey(ctx, service.SendKeyInput{Name: "billing-system"}); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("duplicate send key name error = %v, want store.ErrConflict", err)
	}
	for _, input := range []service.SendKeyInput{
		{Name: " "},
		{Name: "empty-channel", AllowedChannels: []string{""}},
	} {
		if _, _, err := svc.CreateSendKey(ctx, input); !errors.Is(err, service.ErrInvalidInput) {
			t.Fatalf("CreateSendKey(%+v) error = %v, want ErrInvalidInput", input, err)
		}
	}

	if err := svc.DeleteSendKey(ctx, created.ID); err != nil {
		t.Fatalf("DeleteSendKey() error = %v", err)
	}
	if _, err := svc.FindSendKeyByHash(ctx, wantHash); !errors.Is(err, service.ErrSendKeyNotFound) {
		t.Fatalf("FindSendKeyByHash(deleted) error = %v, want ErrSendKeyNotFound", err)
	}
	if err := svc.DeleteSendKey(ctx, created.ID); !errors.Is(err, service.ErrSendKeyNotFound) {
		t.Fatalf("DeleteSendKey(deleted) error = %v, want ErrSendKeyNotFound", err)
	}
}
