// Package auth owns Web UI administrator credential persistence, bootstrap
// password synchronization and password policy.
package auth

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"time"

	"golang.org/x/crypto/bcrypt"

	"notify-hub/internal/config"
	"notify-hub/internal/model"
	"notify-hub/internal/store"
)

// ErrInvalidCredentials indicates an unknown username, wrong password or a
// missing account. Callers must not distinguish these cases to clients.
var ErrInvalidCredentials = errors.New("invalid credentials")

// ValidationError is a user-facing password validation failure.
type ValidationError struct {
	Field   string
	Message string
	Code    string
}

func (e *ValidationError) Error() string { return e.Message }

// SyncResult reports how the Web UI credential was initialized or reset from
// the bootstrap configuration at startup.
type SyncResult struct {
	Seeded          bool
	Reset           bool
	UsernameUpdated bool
}

// Manager reads and updates the Web UI credential.
type Manager struct {
	store     store.Store
	dummyHash []byte
	cost      int
}

// NewManager creates a credential manager.
func NewManager(st store.Store) *Manager {
	return newManager(st, bcrypt.DefaultCost)
}

// NewManagerWithCost creates a credential manager with an explicit bcrypt
// cost. Tests can use bcrypt.MinCost to keep suites fast.
func NewManagerWithCost(st store.Store, cost int) *Manager {
	if cost <= 0 {
		cost = bcrypt.DefaultCost
	}
	return newManager(st, cost)
}

func newManager(st store.Store, cost int) *Manager {
	// Unknown usernames still run bcrypt so response time does not reveal
	// whether the account name matches.
	dummy, _ := bcrypt.GenerateFromPassword([]byte("notify-hub-invalid-credential-placeholder"), cost)
	return &Manager{store: st, dummyHash: dummy, cost: cost}
}

// Sync seeds the initial administrator credential from the bootstrap password.
// On later starts, an unchanged bootstrap password preserves the user-chosen
// password; changing the environment/bootstrap password resets the stored hash
// and forces another password change.
func (m *Manager) Sync(ctx context.Context, username, password string) (SyncResult, error) {
	var result SyncResult
	if username == "" {
		return result, fmt.Errorf("admin username is required")
	}
	if password == "" || len(password) > config.MaxPasswordLength {
		return result, fmt.Errorf("admin bootstrap password is invalid")
	}

	existing, err := m.store.GetUser(ctx)
	now := time.Now().UTC()
	if errors.Is(err, store.ErrNotFound) {
		hash, hashErr := bcrypt.GenerateFromPassword([]byte(password), m.cost)
		if hashErr != nil {
			return result, fmt.Errorf("hash initial admin password: %w", hashErr)
		}
		if saveErr := m.store.SaveUser(ctx, &model.User{
			Username:           username,
			PasswordHash:       hash,
			MustChangePassword: true,
			BootstrapHash:      string(hash),
			PasswordUpdatedAt:  now,
			CreatedAt:          now,
			UpdatedAt:          now,
		}); saveErr != nil {
			return result, fmt.Errorf("seed admin credential: %w", saveErr)
		}
		result.Seeded = true
		return result, nil
	}
	if err != nil {
		return result, fmt.Errorf("load admin credential: %w", err)
	}

	matches := existing.BootstrapHash != "" &&
		bcrypt.CompareHashAndPassword([]byte(existing.BootstrapHash), []byte(password)) == nil
	if matches {
		if existing.Username != username {
			existing.Username = username
			existing.UpdatedAt = now
			if saveErr := m.store.SaveUser(ctx, existing); saveErr != nil {
				return result, fmt.Errorf("update admin username: %w", saveErr)
			}
			result.UsernameUpdated = true
		}
		return result, nil
	}

	hash, err := bcrypt.GenerateFromPassword([]byte(password), m.cost)
	if err != nil {
		return result, fmt.Errorf("hash reset admin password: %w", err)
	}
	existing.Username = username
	existing.PasswordHash = hash
	existing.MustChangePassword = true
	existing.BootstrapHash = string(hash)
	existing.PasswordUpdatedAt = now
	existing.UpdatedAt = now
	if err := m.store.SaveUser(ctx, existing); err != nil {
		return result, fmt.Errorf("reset admin credential: %w", err)
	}
	result.Reset = true
	return result, nil
}

// Authenticate verifies a username/password pair and returns the stored user.
func (m *Manager) Authenticate(ctx context.Context, username, password string) (*model.User, error) {
	if len(password) > config.MaxPasswordLength {
		return nil, ErrInvalidCredentials
	}

	user, err := m.store.GetUser(ctx)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return nil, err
	}
	if errors.Is(err, store.ErrNotFound) {
		user = nil
	}

	hash := m.dummyHash
	if user != nil && user.Username == username {
		hash = user.PasswordHash
	}
	compareErr := bcrypt.CompareHashAndPassword(hash, []byte(password))
	if user == nil || user.Username != username || compareErr != nil {
		return nil, ErrInvalidCredentials
	}
	return user, nil
}

// ChangePassword verifies the current password and stores a new one. The
// returned user no longer requires a password change.
func (m *Manager) ChangePassword(ctx context.Context, username, currentPassword, newPassword string) (*model.User, error) {
	if currentPassword == "" {
		return nil, &ValidationError{
			Field: "current_password", Message: "current password is required", Code: "invalid_password",
		}
	}
	if len(currentPassword) > config.MaxPasswordLength {
		return nil, ErrInvalidCredentials
	}
	if err := ValidatePassword("new_password", newPassword); err != nil {
		return nil, err
	}
	if subtle.ConstantTimeCompare([]byte(currentPassword), []byte(newPassword)) == 1 {
		return nil, &ValidationError{
			Field: "new_password", Message: "new password must differ from the current password", Code: "invalid_password",
		}
	}

	user, err := m.store.GetUser(ctx)
	if errors.Is(err, store.ErrNotFound) {
		return nil, ErrInvalidCredentials
	}
	if err != nil {
		return nil, err
	}
	if user.Username != username || bcrypt.CompareHashAndPassword(user.PasswordHash, []byte(currentPassword)) != nil {
		return nil, ErrInvalidCredentials
	}

	hash, err := bcrypt.GenerateFromPassword([]byte(newPassword), m.cost)
	if err != nil {
		return nil, fmt.Errorf("hash new password: %w", err)
	}
	now := time.Now().UTC()
	user.PasswordHash = hash
	user.MustChangePassword = false
	user.PasswordUpdatedAt = now
	user.UpdatedAt = now
	if err := m.store.SaveUser(ctx, user); err != nil {
		return nil, fmt.Errorf("save new password: %w", err)
	}
	return user, nil
}

// ValidatePassword enforces the Web UI password policy.
func ValidatePassword(field, password string) error {
	if password == "" {
		return &ValidationError{Field: field, Message: "password is required", Code: "invalid_password"}
	}
	if len(password) < config.MinPasswordLength {
		return &ValidationError{
			Field:   field,
			Message: fmt.Sprintf("password must be at least %d characters", config.MinPasswordLength),
			Code:    "invalid_password",
		}
	}
	if len(password) > config.MaxPasswordLength {
		return &ValidationError{
			Field:   field,
			Message: fmt.Sprintf("password must not exceed %d bytes", config.MaxPasswordLength),
			Code:    "invalid_password",
		}
	}
	return nil
}
