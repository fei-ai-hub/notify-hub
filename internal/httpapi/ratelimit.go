package httpapi

import (
	"math"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
)

const (
	rateLimitSweepInterval = time.Minute
	rateLimitIdleTTL       = 10 * time.Minute
)

// rateLimiter is an in-process token bucket. Keys are authentication scopes,
// so memory use stays bounded even when clients send arbitrary API keys.
// It bounds accidental floods without adding an external dependency.
// Deployments running multiple replicas would need a shared limiter instead.
type rateLimiter struct {
	mu      sync.Mutex
	buckets map[string]*rateBucket
	rps     float64
	burst   float64
	sweptAt time.Time
}

type rateBucket struct {
	tokens float64
	last   time.Time
}

func newRateLimiter(rps float64, burst int) *rateLimiter {
	return &rateLimiter{
		buckets: make(map[string]*rateBucket),
		rps:     rps,
		burst:   float64(burst),
	}
}

func (l *rateLimiter) allow(key string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()

	if l.sweptAt.IsZero() || now.Sub(l.sweptAt) >= rateLimitSweepInterval {
		for bucketKey, bucket := range l.buckets {
			if now.Sub(bucket.last) >= rateLimitIdleTTL {
				delete(l.buckets, bucketKey)
			}
		}
		l.sweptAt = now
	}

	bucket, ok := l.buckets[key]
	if !ok {
		bucket = &rateBucket{tokens: l.burst, last: now}
		l.buckets[key] = bucket
	} else {
		elapsed := now.Sub(bucket.last).Seconds()
		if elapsed > 0 {
			bucket.tokens = math.Min(l.burst, bucket.tokens+elapsed*l.rps)
			bucket.last = now
		}
	}

	if bucket.tokens < 1 {
		return false
	}
	bucket.tokens--
	return true
}

func (l *rateLimiter) retryAfterSeconds() int {
	seconds := int(math.Ceil(1 / l.rps))
	if seconds < 1 {
		return 1
	}
	return seconds
}

// rateLimitMiddleware must run after authentication so that it can key the
// bucket by auth scope instead of by arbitrary client-supplied headers.
func rateLimitMiddleware(rps float64, burst int) gin.HandlerFunc {
	if rps <= 0 || burst <= 0 {
		return func(c *gin.Context) {
			c.Next()
		}
	}

	limiter := newRateLimiter(rps, burst)
	return func(c *gin.Context) {
		if !limiter.allow(rateLimitKeyFrom(c), time.Now()) {
			c.Header("Retry-After", strconv.Itoa(limiter.retryAfterSeconds()))
			respondError(c, http.StatusTooManyRequests, "rate_limited", "too many requests")
			c.Abort()
			return
		}
		c.Next()
	}
}

func rateLimitKeyFrom(c *gin.Context) string {
	value, ok := c.Get(authRateLimitKey)
	if !ok {
		return authScopeFrom(c)
	}
	key, _ := value.(string)
	if key == "" {
		return authScopeFrom(c)
	}
	return key
}

func authScopeFrom(c *gin.Context) string {
	value, ok := c.Get(authScopeKey)
	if !ok {
		return "anonymous"
	}
	scope, _ := value.(string)
	return scope
}
