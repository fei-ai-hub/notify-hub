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

	for _, app := range []*model.Application{
		{ID: "app_a", Name: "A 应用", Enabled: true, CreatedAt: now, UpdatedAt: now},
		{ID: "app_b", Name: "B 应用", Enabled: true, CreatedAt: now, UpdatedAt: now},
	} {
		if err := st.CreateApplication(ctx, app); err != nil {
			t.Fatalf("CreateApplication(%s) error = %v", app.ID, err)
		}
	}

	key := &model.SendKey{
		ID:              "send-key-1",
		ApplicationID:   "app_a",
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
		t.Fatalf("CreateSendKey(duplicate name same app) error = %v, want ErrConflict", err)
	}
	duplicateHash := *key
	duplicateHash.ID = "send-key-3"
	duplicateHash.Name = "other"
	if err := st.CreateSendKey(ctx, &duplicateHash); !errors.Is(err, ErrConflict) {
		t.Fatalf("CreateSendKey(duplicate hash) error = %v, want ErrConflict", err)
	}
	sameNameOtherApp := *key
	sameNameOtherApp.ID = "send-key-4"
	sameNameOtherApp.ApplicationID = "app_b"
	sameNameOtherApp.KeyHash = "hash-4"
	if err := st.CreateSendKey(ctx, &sameNameOtherApp); err != nil {
		t.Fatalf("CreateSendKey(same name other app) error = %v", err)
	}

	found, err := st.GetSendKeyByHash(ctx, "hash-1")
	if err != nil {
		t.Fatalf("GetSendKeyByHash() error = %v", err)
	}
	if found.ID != key.ID || found.ApplicationID != "app_a" || found.ApplicationName != "A 应用" ||
		found.Name != "billing" || len(found.AllowedChannels) != 2 ||
		found.ExpiresAt == nil || !found.ExpiresAt.Equal(expiresAt) ||
		found.LastUsedAt != nil || found.UseCount != 0 {
		t.Fatalf("GetSendKeyByHash() = %+v", found)
	}
	if _, err := st.GetSendKeyByHash(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetSendKeyByHash(missing) error = %v, want ErrNotFound", err)
	}
	usedAt := now.Add(time.Minute)
	if err := st.TouchSendKeyUsage(ctx, key.ID, usedAt); err != nil {
		t.Fatalf("TouchSendKeyUsage() error = %v", err)
	}
	if err := st.TouchSendKeyUsage(ctx, key.ID, usedAt.Add(time.Minute)); err != nil {
		t.Fatalf("TouchSendKeyUsage(second) error = %v", err)
	}
	if err := st.TouchSendKeyUsage(ctx, "missing", usedAt); !errors.Is(err, ErrNotFound) {
		t.Fatalf("TouchSendKeyUsage(missing) error = %v, want ErrNotFound", err)
	}
	usedKey, err := st.GetSendKeyByID(ctx, key.ID)
	if err != nil {
		t.Fatalf("GetSendKeyByID() error = %v", err)
	}
	if usedKey.UseCount != 2 || usedKey.LastUsedAt == nil || !usedKey.LastUsedAt.Equal(usedAt.Add(time.Minute)) {
		t.Fatalf("used send key = %+v", usedKey)
	}
	disabledAt := now.Add(2 * time.Minute)
	if err := st.UpdateApplication(ctx, &model.Application{
		ID: "app_a", Name: "A 应用", Enabled: false, CreatedAt: now, UpdatedAt: disabledAt,
	}); err != nil {
		t.Fatalf("UpdateApplication(disable) error = %v", err)
	}
	if _, err := st.GetSendKeyByHash(ctx, "hash-1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetSendKeyByHash(disabled app) error = %v, want ErrNotFound", err)
	}
	if got, err := st.GetSendKeyByID(ctx, key.ID); err != nil || got.ID != key.ID {
		t.Fatalf("GetSendKeyByID(disabled app) = %+v, %v", got, err)
	}
	if err := st.UpdateApplication(ctx, &model.Application{
		ID: "app_a", Name: "A 应用", Enabled: true, CreatedAt: now, UpdatedAt: disabledAt.Add(time.Minute),
	}); err != nil {
		t.Fatalf("UpdateApplication(enable) error = %v", err)
	}
	if _, err := st.GetSendKeyByHash(ctx, "hash-1"); err != nil {
		t.Fatalf("GetSendKeyByHash(re-enabled app) error = %v", err)
	}

	items, err := st.ListSendKeys(ctx)
	if err != nil || len(items) != 2 {
		t.Fatalf("ListSendKeys() = %+v, %v, want 2 keys", items, err)
	}
	if items[0].ID != "send-key-1" || items[0].ApplicationName != "A 应用" ||
		items[1].ID != "send-key-4" || items[1].ApplicationName != "B 应用" {
		t.Fatalf("ListSendKeys() order/application = %+v", items)
	}
	if err := st.DeleteSendKey(ctx, key.ID); err != nil {
		t.Fatalf("DeleteSendKey() error = %v", err)
	}
	if err := st.DeleteSendKey(ctx, key.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("DeleteSendKey(deleted) error = %v, want ErrNotFound", err)
	}
}
