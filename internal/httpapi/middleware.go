package httpapi

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"notify-hub/internal/metrics"
	"notify-hub/internal/model"
	"notify-hub/internal/session"
)

const (
	requestIDKey = "request_id"
	authScopeKey = "auth_scope"

	authRateLimitKey     = "auth_rate_limit_key"
	authRouteIDKey       = "auth_route_id"
	authApplicationIDKey = "auth_application_id"
	authSendKeyKey       = "auth_send_key"
	authPrincipalKey     = "auth_principal"

	authScopeAdmin = "admin"
	authScopeSend  = "send"
)

type sendKeyLookupFunc func(ctx context.Context, hash string) (*model.SendKey, error)
type adminKeyLookupFunc func(ctx context.Context, hash string) (*model.AdminKey, error)

func requestIDMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		id := uuid.NewString()
		c.Set(requestIDKey, id)
		c.Header("X-Request-ID", id)
		c.Next()
	}
}

func securityHeadersMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		// Responses may contain notification content or channel metadata and
		// must not be stored by shared caches keyed only on the URL.
		c.Header("Cache-Control", "no-store")
		c.Header("X-Content-Type-Options", "nosniff")
		c.Next()
	}
}

func metricsMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		start := time.Now()
		c.Next()

		route := c.FullPath()
		if route == "" {
			route = "unmatched"
		}
		method := c.Request.Method
		status := strconv.Itoa(c.Writer.Status())
		metrics.HTTPRequestsTotal.WithLabelValues(method, route, status).Inc()
		metrics.HTTPRequestDuration.WithLabelValues(method, route).Observe(time.Since(start).Seconds())
	}
}

func accessLogMiddleware(logger *slog.Logger) gin.HandlerFunc {
	if logger == nil {
		logger = slog.Default()
	}
	return func(c *gin.Context) {
		start := time.Now()
		c.Next()

		logger.Info("http request",
			"method", c.Request.Method,
			"path", c.Request.URL.Path,
			"status", c.Writer.Status(),
			"latency_ms", time.Since(start).Milliseconds(),
			"client_ip", c.ClientIP(),
			"request_id", requestIDFrom(c),
		)
	}
}

func authMiddleware(allowSend bool, sessions *session.Manager, authFailures *authFailureLimiter, lookupAdminKey adminKeyLookupFunc, lookupSendKey sendKeyLookupFunc, logger *slog.Logger) gin.HandlerFunc {
	if logger == nil {
		logger = slog.Default()
	}

	return func(c *gin.Context) {
		clientIP := c.ClientIP()
		now := time.Now()

		provided := apiKeyFromRequest(c)
		if provided != "" {
			providedHash := sha256.Sum256([]byte(provided))
			hash := hex.EncodeToString(providedHash[:])

			if lookupAdminKey != nil {
				key, err := lookupAdminKey(c.Request.Context(), hash)
				if err != nil {
					logger.Error("admin key lookup failed",
						"client_ip", clientIP,
						"path", c.Request.URL.Path,
						"request_id", requestIDFrom(c),
						"error", err)
					respondError(c, http.StatusInternalServerError, "internal_error", "could not verify credentials")
					return
				}
				if key != nil && subtle.ConstantTimeCompare([]byte(key.KeyHash), []byte(hash)) == 1 {
					authFailures.reset(clientIP)
					c.Set(authScopeKey, authScopeAdmin)
					c.Set(authRateLimitKey, authScopeAdmin)
					c.Set(authPrincipalKey, "admin-key:"+key.ID)
					c.Next()
					return
				}
			}

			if lookupSendKey != nil {
				key, err := lookupSendKey(c.Request.Context(), hash)
				if err != nil {
					logger.Error("send key lookup failed",
						"client_ip", clientIP,
						"path", c.Request.URL.Path,
						"request_id", requestIDFrom(c),
						"error", err)
					respondError(c, http.StatusInternalServerError, "internal_error", "could not verify credentials")
					return
				}
				if key != nil && subtle.ConstantTimeCompare([]byte(key.KeyHash), []byte(hash)) == 1 {
					authFailures.reset(clientIP)
					if !allowSend {
						logger.Warn("authorization denied",
							"client_ip", clientIP,
							"path", c.Request.URL.Path,
							"request_id", requestIDFrom(c),
							"reason", "send key is not allowed on this endpoint")
						respondError(c, http.StatusForbidden, "forbidden", "API key does not have permission for this endpoint")
						return
					}
					setSendKeyScope(c, key.RouteID, "send:"+key.ID)
					c.Set(authApplicationIDKey, key.ApplicationID)
					c.Set(authSendKeyKey, key)
					c.Next()
					return
				}
			}
			// An explicitly supplied API key must be valid; do not silently
			// fall back to a browser cookie session.
		} else if sessions != nil {
			if cookie, err := c.Cookie(sessionCookieName); err == nil && cookie != "" {
				if sess, ok := sessions.Get(cookie); ok {
					if sess.MustChangePassword {
						respondError(c, http.StatusForbidden, "password_change_required",
							"password change is required before using this endpoint")
						return
					}
					if !safeMethod(c.Request.Method) {
						token := c.GetHeader("X-CSRF-Token")
						if subtle.ConstantTimeCompare([]byte(token), []byte(sess.CSRF)) != 1 {
							respondError(c, http.StatusForbidden, "csrf_invalid", "invalid CSRF token")
							return
						}
					}
					authFailures.reset(clientIP)
					c.Set(authScopeKey, authScopeAdmin)
					c.Set(authRateLimitKey, authScopeAdmin)
					c.Set(authPrincipalKey, "session:"+sess.ID)
					c.Next()
					return
				}
			}
		}

		// Valid credentials are never throttled here: a client sharing a NAT
		// or reverse-proxy address must not be able to lock out its peers.
		if authFailures.blocked(clientIP, now) {
			c.Header("Retry-After", strconv.Itoa(authFailures.retryAfterSeconds()))
			respondError(c, http.StatusTooManyRequests, "too_many_auth_failures", "too many failed authentication attempts")
			return
		}
		authFailures.recordFailure(clientIP, now)
		logger.Warn("authentication failed",
			"client_ip", clientIP,
			"path", c.Request.URL.Path,
			"request_id", requestIDFrom(c))
		respondError(c, http.StatusUnauthorized, "unauthorized", "missing or invalid API key")
	}
}

func setSendKeyScope(c *gin.Context, routeID, rateLimitKey string) {
	c.Set(authScopeKey, authScopeSend)
	c.Set(authRouteIDKey, routeID)
	c.Set(authRateLimitKey, rateLimitKey)
}

func authRouteIDFrom(c *gin.Context) string {
	value, ok := c.Get(authRouteIDKey)
	if !ok {
		return ""
	}
	routeID, _ := value.(string)
	return routeID
}

func authApplicationIDFrom(c *gin.Context) string {
	value, ok := c.Get(authApplicationIDKey)
	if !ok {
		return ""
	}
	id, _ := value.(string)
	return id
}

func adminPrincipalFrom(c *gin.Context) string {
	value, ok := c.Get(authPrincipalKey)
	if !ok {
		return ""
	}
	principal, _ := value.(string)
	return principal
}

func authSendKeyFrom(c *gin.Context) *model.SendKey {
	value, ok := c.Get(authSendKeyKey)
	if !ok {
		return nil
	}
	key, _ := value.(*model.SendKey)
	return key
}

func safeMethod(method string) bool {
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return true
	default:
		return false
	}
}

func apiKeyFromRequest(c *gin.Context) string {
	provided := strings.TrimSpace(c.GetHeader("X-API-Key"))
	if provided == "" {
		header := strings.TrimSpace(c.GetHeader("Authorization"))
		if len(header) >= len("Bearer ") && strings.EqualFold(header[:len("Bearer ")], "Bearer ") {
			provided = strings.TrimSpace(header[len("Bearer "):])
		}
	}
	return provided
}

func bodyLimitMiddleware(maxBytes int64) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, maxBytes)
		c.Next()
	}
}

func requestIDFrom(c *gin.Context) string {
	value, ok := c.Get(requestIDKey)
	if !ok {
		return ""
	}
	id, _ := value.(string)
	return id
}
