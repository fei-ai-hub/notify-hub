package service

import (
	"errors"
	"testing"
	"time"
)

func TestNormalizeKeyExpiry(t *testing.T) {
	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)

	t.Run("nil means no expiry", func(t *testing.T) {
		got, err := normalizeKeyExpiry(nil, now)
		if err != nil || got != nil {
			t.Fatalf("normalizeKeyExpiry(nil) = %v, %v; want nil, nil", got, err)
		}
	})

	t.Run("equal to now is rejected", func(t *testing.T) {
		equal := now
		if _, err := normalizeKeyExpiry(&equal, now); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("normalizeKeyExpiry(equal) error = %v, want ErrInvalidInput", err)
		}
	})

	t.Run("past is rejected", func(t *testing.T) {
		past := now.Add(-time.Nanosecond)
		if _, err := normalizeKeyExpiry(&past, now); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("normalizeKeyExpiry(past) error = %v, want ErrInvalidInput", err)
		}
	})

	t.Run("future offset is normalized to UTC", func(t *testing.T) {
		loc := time.FixedZone("UTC+8", 8*60*60)
		input := time.Date(2026, 12, 16, 20, 0, 0, 123, loc)
		got, err := normalizeKeyExpiry(&input, now)
		if err != nil {
			t.Fatalf("normalizeKeyExpiry(future) error = %v", err)
		}
		want := time.Date(2026, 12, 16, 12, 0, 0, 123, time.UTC)
		if got == nil || !got.Equal(want) || got.Location() != time.UTC {
			t.Fatalf("normalizeKeyExpiry(future) = %v (%v), want %v UTC", got, got.Location(), want)
		}
	})
}

func TestKeyExpiredBoundary(t *testing.T) {
	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	expiresAt := now.Add(time.Second)

	if keyExpired(nil, now) {
		t.Fatal("keyExpired(nil, now) = true, want false")
	}
	if keyExpired(&expiresAt, expiresAt.Add(-time.Nanosecond)) {
		t.Fatal("keyExpired before expiry = true, want false")
	}
	if !keyExpired(&expiresAt, expiresAt) {
		t.Fatal("keyExpired at exact expiry = false, want true")
	}
	if !keyExpired(&expiresAt, expiresAt.Add(time.Nanosecond)) {
		t.Fatal("keyExpired after expiry = false, want true")
	}

	offset := expiresAt.In(time.FixedZone("UTC+8", 8*60*60))
	if keyExpired(&offset, expiresAt.Add(-time.Nanosecond)) {
		t.Fatal("keyExpired offset before expiry = true, want false")
	}
	if !keyExpired(&offset, expiresAt.Add(-time.Nanosecond+time.Nanosecond)) {
		t.Fatal("keyExpired offset at expiry = false, want true")
	}
}
