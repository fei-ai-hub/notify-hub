package httpapi

import (
	"testing"
	"time"
)

func TestAuthFailureLimiterBlocksAfterLimit(t *testing.T) {
	limiter := newAuthFailureLimiter(2)
	now := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)

	if limiter.blocked("192.0.2.1", now) {
		t.Fatal("new key is blocked before any failure")
	}
	limiter.recordFailure("192.0.2.1", now)
	limiter.recordFailure("192.0.2.1", now)
	if !limiter.blocked("192.0.2.1", now) {
		t.Fatal("key is not blocked after reaching the limit")
	}
	if limiter.blocked("192.0.2.2", now) {
		t.Fatal("other keys must not be affected")
	}

	// A success clears earlier failures.
	limiter.reset("192.0.2.1")
	if limiter.blocked("192.0.2.1", now) {
		t.Fatal("key is still blocked after reset")
	}
}

func TestAuthFailureLimiterExpiresWindow(t *testing.T) {
	limiter := newAuthFailureLimiter(1)
	now := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)

	limiter.recordFailure("192.0.2.1", now)
	if !limiter.blocked("192.0.2.1", now.Add(30*time.Second)) {
		t.Fatal("key should stay blocked inside the window")
	}
	if limiter.blocked("192.0.2.1", now.Add(2*time.Minute)) {
		t.Fatal("key should be released after the window")
	}
}

func TestAuthFailureLimiterDisabled(t *testing.T) {
	limiter := newAuthFailureLimiter(0)
	if limiter != nil {
		t.Fatal("limit 0 should disable the limiter")
	}
	if limiter.blocked("192.0.2.1", time.Now()) {
		t.Fatal("nil limiter must never block")
	}
	limiter.recordFailure("192.0.2.1", time.Now())
}
