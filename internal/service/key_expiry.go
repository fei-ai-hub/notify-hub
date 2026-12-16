package service

import (
	"fmt"
	"time"
)

func normalizeKeyExpiry(expiresAt *time.Time, now time.Time) (*time.Time, error) {
	if expiresAt == nil {
		return nil, nil
	}
	value := expiresAt.UTC()
	if !value.After(now.UTC()) {
		return nil, fmt.Errorf("%w: expires_at must be in the future", ErrInvalidInput)
	}
	return &value, nil
}

func keyExpired(expiresAt *time.Time, now time.Time) bool {
	return expiresAt != nil && !now.UTC().Before(expiresAt.UTC())
}
