package service_test

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"notify-hub/internal/model"
	"notify-hub/internal/service"
	"notify-hub/internal/store"
)

func TestAdminKeyLifecycleAndHashing(t *testing.T) {
	svc, _ := newTestService(t, 2*time.Second)
	ctx := t.Context()

	created, secret, err := svc.CreateAdminKey(ctx, service.AdminKeyInput{Name: " ops-admin "})
	if err != nil {
		t.Fatalf("CreateAdminKey() error = %v", err)
	}
	if created.ID == "" || created.Name != "ops-admin" {
		t.Fatalf("created admin key = %+v", created)
	}
	if !strings.HasPrefix(secret, "nh_admin_") || len(secret) < 32 {
		t.Fatalf("generated admin secret format unexpected: %q", secret)
	}
	sum := sha256.Sum256([]byte(secret))
	wantHash := hex.EncodeToString(sum[:])
	if created.KeyHash != wantHash {
		t.Fatalf("KeyHash = %q, want %q", created.KeyHash, wantHash)
	}
	if created.KeyHint == secret || strings.Contains(created.KeyHint, secret) || !strings.HasSuffix(secret, strings.TrimPrefix(created.KeyHint, "nh_admin_…")) {
		t.Fatalf("KeyHint = %q does not identify suffix of secret", created.KeyHint)
	}
	encoded, err := json.Marshal(created)
	if err != nil {
		t.Fatalf("marshal admin key: %v", err)
	}
	if strings.Contains(string(encoded), secret) || strings.Contains(string(encoded), wantHash) {
		t.Fatalf("marshaled admin key leaked secret or hash: %s", encoded)
	}

	items, err := svc.ListAdminKeys(ctx)
	if err != nil {
		t.Fatalf("ListAdminKeys() error = %v", err)
	}
	if len(items) != 1 || items[0].ID != created.ID {
		t.Fatalf("ListAdminKeys() = %+v", items)
	}
	found, err := svc.FindAdminKeyByHash(ctx, wantHash)
	if err != nil {
		t.Fatalf("FindAdminKeyByHash() error = %v", err)
	}
	if found.ID != created.ID {
		t.Fatalf("FindAdminKeyByHash() = %+v", found)
	}

	if _, _, err := svc.CreateAdminKey(ctx, service.AdminKeyInput{Name: "ops-admin"}); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("duplicate admin key name error = %v, want store.ErrConflict", err)
	}
	if _, _, err := svc.CreateAdminKey(ctx, service.AdminKeyInput{Name: " "}); !errors.Is(err, service.ErrInvalidInput) {
		t.Fatalf("empty admin key name error = %v, want ErrInvalidInput", err)
	}

	if err := svc.DeleteAdminKey(ctx, created.ID); err != nil {
		t.Fatalf("DeleteAdminKey() error = %v", err)
	}
	if _, err := svc.FindAdminKeyByHash(ctx, wantHash); !errors.Is(err, service.ErrAdminKeyNotFound) {
		t.Fatalf("FindAdminKeyByHash(deleted) error = %v, want ErrAdminKeyNotFound", err)
	}
	if err := svc.DeleteAdminKey(ctx, created.ID); !errors.Is(err, service.ErrAdminKeyNotFound) {
		t.Fatalf("DeleteAdminKey(deleted) error = %v, want ErrAdminKeyNotFound", err)
	}
}

func TestAdminKeyExpiration(t *testing.T) {
	svc, st := newTestService(t, 2*time.Second)
	ctx := t.Context()
	now := time.Now().UTC()
	future := now.Add(time.Hour).Truncate(time.Microsecond)

	created, _, err := svc.CreateAdminKey(ctx, service.AdminKeyInput{Name: "expiring", ExpiresAt: &future})
	if err != nil {
		t.Fatalf("CreateAdminKey(expiring) error = %v", err)
	}
	if created.ExpiresAt == nil || !created.ExpiresAt.Equal(future) {
		t.Fatalf("ExpiresAt = %v, want %v", created.ExpiresAt, future)
	}
	items, err := svc.ListAdminKeys(ctx)
	if err != nil || len(items) != 1 || items[0].ExpiresAt == nil || !items[0].ExpiresAt.Equal(future) {
		t.Fatalf("ListAdminKeys() = %+v, err = %v", items, err)
	}

	past := now.Add(-time.Minute)
	if _, _, err := svc.CreateAdminKey(ctx, service.AdminKeyInput{Name: "expired", ExpiresAt: &past}); !errors.Is(err, service.ErrInvalidInput) {
		t.Fatalf("CreateAdminKey(past expiry) error = %v, want ErrInvalidInput", err)
	}

	secret := "expired-admin-secret"
	sum := sha256.Sum256([]byte(secret))
	if err := st.CreateAdminKey(ctx, &model.AdminKey{
		ID:        "adm_expired",
		Name:      "expired-seeded",
		KeyHash:   hex.EncodeToString(sum[:]),
		KeyHint:   "nh_admin_…test",
		ExpiresAt: &past,
		CreatedAt: now,
	}); err != nil {
		t.Fatalf("seed expired admin key: %v", err)
	}
	if _, err := svc.FindAdminKeyByHash(ctx, hex.EncodeToString(sum[:])); !errors.Is(err, service.ErrAdminKeyNotFound) {
		t.Fatalf("FindAdminKeyByHash(expired) error = %v, want ErrAdminKeyNotFound", err)
	}
}
