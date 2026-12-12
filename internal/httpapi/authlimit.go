package httpapi

import (
	"sync"
	"time"
)

const (
	authFailureWindow      = time.Minute
	authFailureSweepPeriod = time.Minute
)

// authFailureLimiter throttles repeated authentication failures per client IP.
// It is an in-process fixed-window counter; multi-replica deployments would
// need a shared limiter.
type authFailureLimiter struct {
	mu      sync.Mutex
	entries map[string]*authFailureEntry
	limit   int
	window  time.Duration
	sweptAt time.Time
}

type authFailureEntry struct {
	count       int
	windowStart time.Time
}

func newAuthFailureLimiter(limit int) *authFailureLimiter {
	if limit <= 0 {
		return nil
	}
	return &authFailureLimiter{
		entries: make(map[string]*authFailureEntry),
		limit:   limit,
		window:  authFailureWindow,
	}
}

func (l *authFailureLimiter) blocked(key string, now time.Time) bool {
	if l == nil {
		return false
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	l.sweep(now)
	entry, ok := l.entries[key]
	if !ok {
		return false
	}
	if now.Sub(entry.windowStart) >= l.window {
		delete(l.entries, key)
		return false
	}
	return entry.count >= l.limit
}

func (l *authFailureLimiter) recordFailure(key string, now time.Time) {
	if l == nil {
		return
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	l.sweep(now)
	entry, ok := l.entries[key]
	if !ok || now.Sub(entry.windowStart) >= l.window {
		l.entries[key] = &authFailureEntry{count: 1, windowStart: now}
		return
	}
	entry.count++
}

// reset clears failures after a successful authentication so a legitimate
// client is not locked out by earlier typos.
func (l *authFailureLimiter) reset(key string) {
	if l == nil {
		return
	}

	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.entries, key)
}

func (l *authFailureLimiter) retryAfterSeconds() int {
	if l == nil {
		return 0
	}
	return int(l.window / time.Second)
}

func (l *authFailureLimiter) sweep(now time.Time) {
	if !l.sweptAt.IsZero() && now.Sub(l.sweptAt) < authFailureSweepPeriod {
		return
	}
	for key, entry := range l.entries {
		if now.Sub(entry.windowStart) >= l.window {
			delete(l.entries, key)
		}
	}
	l.sweptAt = now
}
