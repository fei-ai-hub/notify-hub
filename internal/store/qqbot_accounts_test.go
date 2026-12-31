package store

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"notify-hub/internal/model"
	"notify-hub/internal/secure"
)

func TestQQBotAccountEncryptedAtRestCRUD(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Microsecond)

	account := &model.QQBotAccount{
		ID:           "qqa_1",
		Name:         "ops",
		AppID:        "1000000001",
		ClientSecret: "qqbot-secret-value",
		CreatedAt:    now,
		UpdatedAt:    now,
	}
	if err := st.CreateQQBotAccount(ctx, account); err != nil {
		t.Fatalf("CreateQQBotAccount() error = %v", err)
	}

	var rawSecret string
	if err := st.db.QueryRowContext(ctx,
		`SELECT client_secret FROM qq_bot_accounts WHERE id = ?`, account.ID).Scan(&rawSecret); err != nil {
		t.Fatalf("read raw client_secret: %v", err)
	}
	if !secure.IsEncrypted(rawSecret) || strings.Contains(rawSecret, account.ClientSecret) {
		t.Fatalf("raw client_secret is not encrypted: %q", rawSecret)
	}
	firstRaw := rawSecret

	got, err := st.GetQQBotAccount(ctx, account.ID)
	if err != nil {
		t.Fatalf("GetQQBotAccount() error = %v", err)
	}
	if got.ID != account.ID || got.Name != account.Name || got.AppID != account.AppID ||
		got.ClientSecret != account.ClientSecret || !got.CreatedAt.Equal(now) || !got.UpdatedAt.Equal(now) {
		t.Fatalf("GetQQBotAccount() = %+v, want %+v", got, account)
	}

	accounts, err := st.ListQQBotAccounts(ctx)
	if err != nil {
		t.Fatalf("ListQQBotAccounts() error = %v", err)
	}
	if len(accounts) != 1 || accounts[0].ID != account.ID || accounts[0].ClientSecret != account.ClientSecret {
		t.Fatalf("ListQQBotAccounts() = %+v", accounts)
	}

	updatedAt := now.Add(time.Minute)
	got.Name = "ops-renamed"
	got.ClientSecret = "qqbot-secret-rotated"
	got.UpdatedAt = updatedAt
	if err := st.UpdateQQBotAccount(ctx, got); err != nil {
		t.Fatalf("UpdateQQBotAccount() error = %v", err)
	}
	if err := st.db.QueryRowContext(ctx,
		`SELECT client_secret FROM qq_bot_accounts WHERE id = ?`, account.ID).Scan(&rawSecret); err != nil {
		t.Fatalf("read updated raw client_secret: %v", err)
	}
	if !secure.IsEncrypted(rawSecret) || rawSecret == firstRaw || strings.Contains(rawSecret, "qqbot-secret-rotated") ||
		strings.Contains(rawSecret, "qqbot-secret-value") {
		t.Fatalf("updated raw client_secret leaked or did not change: %q", rawSecret)
	}
	got, err = st.GetQQBotAccount(ctx, account.ID)
	if err != nil {
		t.Fatalf("GetQQBotAccount() after update error = %v", err)
	}
	if got.Name != "ops-renamed" || got.ClientSecret != "qqbot-secret-rotated" || !got.UpdatedAt.Equal(updatedAt) {
		t.Fatalf("GetQQBotAccount() after update = %+v", got)
	}

	duplicateName := &model.QQBotAccount{
		ID: "qqa_2", Name: "ops-renamed", AppID: "1000000002",
		ClientSecret: "secret-2", CreatedAt: now, UpdatedAt: now,
	}
	if err := st.CreateQQBotAccount(ctx, duplicateName); !errors.Is(err, ErrConflict) {
		t.Fatalf("duplicate name error = %v, want ErrConflict", err)
	}
	duplicateAppID := &model.QQBotAccount{
		ID: "qqa_3", Name: "other", AppID: account.AppID,
		ClientSecret: "secret-3", CreatedAt: now, UpdatedAt: now,
	}
	if err := st.CreateQQBotAccount(ctx, duplicateAppID); !errors.Is(err, ErrConflict) {
		t.Fatalf("duplicate app_id error = %v, want ErrConflict", err)
	}

	if err := st.DeleteQQBotAccount(ctx, account.ID); err != nil {
		t.Fatalf("DeleteQQBotAccount() error = %v", err)
	}
	if _, err := st.GetQQBotAccount(ctx, account.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetQQBotAccount() after delete error = %v, want ErrNotFound", err)
	}
	if err := st.DeleteQQBotAccount(ctx, account.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second DeleteQQBotAccount() error = %v, want ErrNotFound", err)
	}
	missing := &model.QQBotAccount{
		ID: "missing", Name: "missing", AppID: "1000000009",
		ClientSecret: "secret", CreatedAt: now, UpdatedAt: now,
	}
	if err := st.UpdateQQBotAccount(ctx, missing); !errors.Is(err, ErrNotFound) {
		t.Fatalf("UpdateQQBotAccount(missing) error = %v, want ErrNotFound", err)
	}
}

func TestQQBotAccountRequiresMatchingEncryptionKey(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "qqbot-key-check.db")
	keyA := []byte("0123456789abcdef0123456789abcdef")
	keyB := []byte("fedcba9876543210fedcba9876543210")

	st, err := Open(ctx, path, keyA)
	if err != nil {
		t.Fatalf("Open(keyA) error = %v", err)
	}
	now := time.Now().UTC()
	if err := st.CreateQQBotAccount(ctx, &model.QQBotAccount{
		ID: "qqa_key", Name: "key", AppID: "1000000001",
		ClientSecret: "qqbot-plain-secret", CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("CreateQQBotAccount() error = %v", err)
	}
	if err := st.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}

	if other, err := Open(ctx, path, keyB); err == nil {
		other.Close()
		t.Fatal("Open() with wrong key succeeded when only qq bot accounts exist")
	} else if !strings.Contains(err.Error(), "NOTIFY_SECRET_KEY") {
		t.Fatalf("Open() wrong key error = %v, want NOTIFY_SECRET_KEY hint", err)
	} else if strings.Contains(err.Error(), "qqbot-plain-secret") {
		t.Fatalf("Open() wrong key error leaked plaintext: %v", err)
	}
}
