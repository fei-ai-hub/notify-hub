package httpapi

import (
	"crypto/sha256"
	"crypto/subtle"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

const (
	requestIDKey = "request_id"
	authScopeKey = "auth_scope"

	authScopeAdmin = "admin"
	authScopeSend  = "send"
)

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

func authMiddleware(adminKey, sendKey string, allowSend bool) gin.HandlerFunc {
	if adminKey == "" && sendKey == "" {
		return func(c *gin.Context) {
			c.Set(authScopeKey, authScopeAdmin)
			c.Next()
		}
	}

	var adminHash, sendHash [sha256.Size]byte
	if adminKey != "" {
		adminHash = sha256.Sum256([]byte(adminKey))
	}
	if sendKey != "" {
		sendHash = sha256.Sum256([]byte(sendKey))
	}

	return func(c *gin.Context) {
		provided := apiKeyFromRequest(c)
		providedHash := sha256.Sum256([]byte(provided))

		adminMatch := adminKey != "" && subtle.ConstantTimeCompare(providedHash[:], adminHash[:]) == 1
		sendMatch := sendKey != "" && subtle.ConstantTimeCompare(providedHash[:], sendHash[:]) == 1

		switch {
		case adminMatch:
			c.Set(authScopeKey, authScopeAdmin)
			c.Next()
		case allowSend && sendMatch:
			c.Set(authScopeKey, authScopeSend)
			c.Next()
		case sendMatch:
			respondError(c, http.StatusForbidden, "forbidden", "API key does not have permission for this endpoint")
		default:
			respondError(c, http.StatusUnauthorized, "unauthorized", "missing or invalid API key")
		}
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
