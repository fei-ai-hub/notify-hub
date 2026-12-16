package store

import (
	"context"
	"errors"
	"testing"
	"time"

	"notify-hub/internal/model"
)

func TestSendKeyStoreLifecycle(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Microsecond)
	expiresAt := now.Add(24 * time.Hour)

	key := &model.SendKey{
		ID:              "send-key-1",
		Name:            "billing",
		KeyHash:         "hash-1",
		KeyHint:         "nh_send_…abcd",
		AllowedChannels: []string{"log", "mail"},
		ExpiresAt:       &expiresAt,
		CreatedAt:       now,
	}
	if err := st.CreateSendKey(ctx, key); err != nil {
		t.Fatalf("CreateSendKey() error = %v", err)
	}
	duplicateName := *key
	duplicateName.ID = "send-key-2"
	duplicateName.KeyHash = "hash-2"
	if err := st.CreateSendKey(ctx, &duplicateName); !errors.Is(err, ErrConflict) {
		t.Fatalf("CreateSendKey(duplicate name) error = %v, want ErrConflict", err)
	}
	duplicateHash := *key
	duplicateHash.ID = "send-key-3"
	duplicateHash.Name = "other"
	if err := st.CreateSendKey(ctx, &duplicateHash); !errors.Is(err, ErrConflict) {
		t.Fatalf("CreateSendKey(duplicate hash) error = %v, want ErrConflict", err)
	}

	found, err := st.GetSendKeyByHash(ctx, "hash-1")
	if err != nil {
		t.Fatalf("GetSendKeyByHash() error = %v", err)
	}
	if found.ID != key.ID || found.Name != "billing" || len(found.AllowedChannels) != 2 || found.ExpiresAt == nil || !found.ExpiresAt.Equal(expiresAt) {
		t.Fatalf("GetSendKeyByHash() = %+v", found)
	}
	if _, err := st.GetSendKeyByHash(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetSendKeyByHash(missing) error = %v, want ErrNotFound", err)
	}

	items, err := st.ListSendKeys(ctx)
	if err != nil || len(items) != 1 || items[0].ID != key.ID {
		t.Fatalf("ListSendKeys() = %+v, %v", items, err)
	}
	if err := st.DeleteSendKey(ctx, key.ID); err != nil {
		t.Fatalf("DeleteSendKey() error = %v", err)
	}
	if err := st.DeleteSendKey(ctx, key.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("DeleteSendKey(deleted) error = %v, want ErrNotFound", err)
	}
}
