package httpapi

import (
	"testing"
	"time"
)

func TestRateLimiterAllowsBurstAndRefills(t *testing.T) {
	limiter := newRateLimiter(10, 2)
	now := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)

	if !limiter.allow("key", now) || !limiter.allow("key", now) {
		t.Fatal("initial burst should be allowed")
	}
	if limiter.allow("key", now) {
		t.Fatal("third immediate request should be limited")
	}

	if !limiter.allow("key", now.Add(100*time.Millisecond)) {
		t.Fatal("one token should refill after 100ms at 10 rps")
	}
	if limiter.allow("key", now.Add(100*time.Millisecond)) {
		t.Fatal("only one token should have refilled")
	}
}

func TestRateLimiterIsolatesKeysAndSweepsIdleBuckets(t *testing.T) {
	limiter := newRateLimiter(1, 1)
	now := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)

	if !limiter.allow("first", now) || !limiter.allow("second", now) {
		t.Fatal("each key should get its own burst")
	}
	if limiter.allow("first", now) {
		t.Fatal("first key should be exhausted")
	}

	// Advancing past the idle TTL triggers a sweep; the second key was last
	// seen at now, so it is removed when the first key is used much later.
	limiter.allow("first", now.Add(rateLimitIdleTTL+time.Second))
	if len(limiter.buckets) != 1 {
		t.Fatalf("buckets = %d, want 1 after sweep", len(limiter.buckets))
	}
	if _, ok := limiter.buckets["second"]; ok {
		t.Fatal("idle bucket was not swept")
	}
}

func TestRateLimiterRetryAfter(t *testing.T) {
	if got := newRateLimiter(20, 40).retryAfterSeconds(); got != 1 {
		t.Fatalf("retryAfterSeconds(20) = %d, want 1", got)
	}
	if got := newRateLimiter(0.5, 1).retryAfterSeconds(); got != 2 {
		t.Fatalf("retryAfterSeconds(0.5) = %d, want 2", got)
	}
}
