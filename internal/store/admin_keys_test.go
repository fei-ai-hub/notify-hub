package store

import (
	"context"
	"errors"
	"testing"
	"time"

	"notify-hub/internal/model"
)

func TestAdminKeyStoreLifecycle(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Microsecond)
	expiresAt := now.Add(24 * time.Hour)

	key := &model.AdminKey{
		ID:        "admin-key-1",
		Name:      "ops-admin",
		KeyHash:   "admin-hash-1",
		KeyHint:   "nh_admin_…abcd",
		ExpiresAt: &expiresAt,
		CreatedAt: now,
	}
	if err := st.CreateAdminKey(ctx, key); err != nil {
		t.Fatalf("CreateAdminKey() error = %v", err)
	}
	duplicateName := *key
	duplicateName.ID = "admin-key-2"
	duplicateName.KeyHash = "admin-hash-2"
	if err := st.CreateAdminKey(ctx, &duplicateName); !errors.Is(err, ErrConflict) {
		t.Fatalf("CreateAdminKey(duplicate name) error = %v, want ErrConflict", err)
	}
	duplicateHash := *key
	duplicateHash.ID = "admin-key-3"
	duplicateHash.Name = "other-admin"
	if err := st.CreateAdminKey(ctx, &duplicateHash); !errors.Is(err, ErrConflict) {
		t.Fatalf("CreateAdminKey(duplicate hash) error = %v, want ErrConflict", err)
	}

	found, err := st.GetAdminKeyByHash(ctx, "admin-hash-1")
	if err != nil {
		t.Fatalf("GetAdminKeyByHash() error = %v", err)
	}
	if found.ID != key.ID || found.Name != "ops-admin" || found.ExpiresAt == nil || !found.ExpiresAt.Equal(expiresAt) {
		t.Fatalf("GetAdminKeyByHash() = %+v", found)
	}
	if _, err := st.GetAdminKeyByHash(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetAdminKeyByHash(missing) error = %v, want ErrNotFound", err)
	}

	items, err := st.ListAdminKeys(ctx)
	if err != nil || len(items) != 1 || items[0].ID != key.ID {
		t.Fatalf("ListAdminKeys() = %+v, %v", items, err)
	}
	if err := st.DeleteAdminKey(ctx, key.ID); err != nil {
		t.Fatalf("DeleteAdminKey() error = %v", err)
	}
	if err := st.DeleteAdminKey(ctx, key.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("DeleteAdminKey(deleted) error = %v, want ErrNotFound", err)
	}
}
