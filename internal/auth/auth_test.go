package auth

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/crypto/bcrypt"

	"notify-hub/internal/store"
)

func newAuthTestManager(t *testing.T) (*Manager, *store.SQLiteStore) {
	t.Helper()
	st, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "auth.db"), []byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() {
		if err := st.Close(); err != nil {
			t.Errorf("close store: %v", err)
		}
	})
	return newManager(st, bcrypt.MinCost), st
}

func TestSyncSeedsDefaultPasswordRequiringChange(t *testing.T) {
	ctx := context.Background()
	manager, st := newAuthTestManager(t)

	result, err := manager.Sync(ctx, "admin", "notify-hub")
	if err != nil {
		t.Fatalf("Sync() error = %v", err)
	}
	if !result.Seeded {
		t.Fatal("first Sync() did not report seeding")
	}
	user, err := st.GetUser(ctx)
	if err != nil {
		t.Fatalf("GetUser() error = %v", err)
	}
	if !user.MustChangePassword {
		t.Fatal("seeded credential must require a password change")
	}
	if string(user.PasswordHash) == "notify-hub" || len(user.PasswordHash) == 0 {
		t.Fatal("password was not hashed")
	}

	authenticated, err := manager.Authenticate(ctx, "admin", "notify-hub")
	if err != nil {
		t.Fatalf("Authenticate() error = %v", err)
	}
	if authenticated.Username != "admin" || !authenticated.MustChangePassword {
		t.Fatalf("authenticated user = %+v", authenticated)
	}
	if _, err := manager.Authenticate(ctx, "other", "notify-hub"); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("unknown username error = %v, want ErrInvalidCredentials", err)
	}
	if _, err := manager.Authenticate(ctx, "admin", "wrong"); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("wrong password error = %v, want ErrInvalidCredentials", err)
	}
}

func TestSyncPreservesUserChangedPassword(t *testing.T) {
	ctx := context.Background()
	manager, _ := newAuthTestManager(t)

	if _, err := manager.Sync(ctx, "admin", "notify-hub"); err != nil {
		t.Fatalf("Sync() error = %v", err)
	}
	if _, err := manager.ChangePassword(ctx, "admin", "notify-hub", "user-chosen-password-123"); err != nil {
		t.Fatalf("ChangePassword() error = %v", err)
	}

	result, err := manager.Sync(ctx, "admin", "notify-hub")
	if err != nil {
		t.Fatalf("second Sync() error = %v", err)
	}
	if result.Seeded || result.Reset {
		t.Fatalf("second Sync() result = %+v, want no seed/reset", result)
	}
	user, err := manager.Authenticate(ctx, "admin", "user-chosen-password-123")
	if err != nil {
		t.Fatalf("Authenticate(new password) error = %v", err)
	}
	if user.MustChangePassword {
		t.Fatal("user-chosen password must not require another change")
	}
	if _, err := manager.Authenticate(ctx, "admin", "notify-hub"); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("default password after change error = %v, want ErrInvalidCredentials", err)
	}
}

func TestSyncResetsWhenBootstrapPasswordChanges(t *testing.T) {
	ctx := context.Background()
	manager, _ := newAuthTestManager(t)

	if _, err := manager.Sync(ctx, "admin", "notify-hub"); err != nil {
		t.Fatalf("Sync() error = %v", err)
	}
	if _, err := manager.ChangePassword(ctx, "admin", "notify-hub", "user-chosen-password-123"); err != nil {
		t.Fatalf("ChangePassword() error = %v", err)
	}

	result, err := manager.Sync(ctx, "admin", "reset-password-from-env")
	if err != nil {
		t.Fatalf("reset Sync() error = %v", err)
	}
	if !result.Reset {
		t.Fatalf("reset Sync() result = %+v, want Reset", result)
	}
	user, err := manager.Authenticate(ctx, "admin", "reset-password-from-env")
	if err != nil {
		t.Fatalf("Authenticate(reset password) error = %v", err)
	}
	if !user.MustChangePassword {
		t.Fatal("reset password must require a password change")
	}
	if _, err := manager.Authenticate(ctx, "admin", "user-chosen-password-123"); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("old user password after reset error = %v, want ErrInvalidCredentials", err)
	}
}

func TestChangePasswordValidation(t *testing.T) {
	ctx := context.Background()
	manager, _ := newAuthTestManager(t)
	const bootstrap = "bootstrap-password-123"
	if _, err := manager.Sync(ctx, "admin", bootstrap); err != nil {
		t.Fatalf("Sync() error = %v", err)
	}

	if _, err := manager.ChangePassword(ctx, "admin", "wrong", "another-password-123"); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("wrong current error = %v, want ErrInvalidCredentials", err)
	}
	var validation *ValidationError
	if _, err := manager.ChangePassword(ctx, "admin", bootstrap, "short"); !errors.As(err, &validation) || validation.Code != "invalid_password" {
		t.Fatalf("short new password error = %v, want ValidationError", err)
	}
	if _, err := manager.ChangePassword(ctx, "admin", bootstrap, bootstrap); !errors.As(err, &validation) || !strings.Contains(validation.Message, "differ") {
		t.Fatalf("same new password error = %v, want ValidationError", err)
	}
	if _, err := manager.ChangePassword(ctx, "admin", bootstrap, "another-password-123"); err != nil {
		t.Fatalf("valid ChangePassword() error = %v", err)
	}
}

func TestSyncUpdatesUsername(t *testing.T) {
	ctx := context.Background()
	manager, _ := newAuthTestManager(t)
	if _, err := manager.Sync(ctx, "admin", "notify-hub"); err != nil {
		t.Fatalf("Sync() error = %v", err)
	}
	result, err := manager.Sync(ctx, "root", "notify-hub")
	if err != nil {
		t.Fatalf("username Sync() error = %v", err)
	}
	if !result.UsernameUpdated {
		t.Fatalf("result = %+v, want UsernameUpdated", result)
	}
	if _, err := manager.Authenticate(ctx, "root", "notify-hub"); err != nil {
		t.Fatalf("Authenticate(root) error = %v", err)
	}
	if _, err := manager.Authenticate(ctx, "admin", "notify-hub"); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("old username error = %v, want ErrInvalidCredentials", err)
	}
}
