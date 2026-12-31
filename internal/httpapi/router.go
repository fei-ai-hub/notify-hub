package httpapi

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"runtime/debug"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gin-gonic/gin/binding"
	"github.com/prometheus/client_golang/prometheus/promhttp"

	"notify-hub/internal/auth"
	"notify-hub/internal/config"
	"notify-hub/internal/model"
	"notify-hub/internal/service"
	"notify-hub/internal/session"
	"notify-hub/web"
)

const maxBodyBytes = 1 << 20 // 1 MiB

// NewRouter builds the HTTP API.
func NewRouter(cfg config.Config, svc *service.Service, creds *auth.Manager, logger *slog.Logger) *gin.Engine {
	if logger == nil {
		logger = slog.Default()
	}
	// Reject unknown JSON fields so misspelled request fields are reported
	// instead of being silently ignored and causing unintended deliveries.
	binding.EnableDecoderDisallowUnknownFields = true

	authFailures := newAuthFailureLimiter(cfg.AuthFailureLimit)
	sessions := session.NewManager()
	handlers := &Handlers{
		service:      svc,
		logger:       logger,
		credentials:  creds,
		sessions:     sessions,
		authFailures: authFailures,
	}
	var lookupAdminKey adminKeyLookupFunc
	var lookupSendKey sendKeyLookupFunc
	if svc != nil {
		lookupAdminKey = func(ctx context.Context, hash string) (*model.AdminKey, error) {
			key, err := svc.FindAdminKeyByHash(ctx, hash)
			if errors.Is(err, service.ErrAdminKeyNotFound) {
				return nil, nil
			}
			return key, err
		}
		lookupSendKey = func(ctx context.Context, hash string) (*model.SendKey, error) {
			key, err := svc.FindSendKeyByHash(ctx, hash)
			if errors.Is(err, service.ErrSendKeyNotFound) {
				return nil, nil
			}
			return key, err
		}
	}

	router := gin.New()
	router.HandleMethodNotAllowed = true
	// Only trust X-Forwarded-For when the operator explicitly configures
	// proxies. Otherwise c.ClientIP() would happily log a spoofed address.
	if err := router.SetTrustedProxies(cfg.TrustedProxies); err != nil {
		logger.Warn("invalid trusted proxy configuration; proxy headers are ignored", "error", err)
		_ = router.SetTrustedProxies(nil)
	} else if len(cfg.TrustedProxies) > 0 {
		handlers.trustProxy = true
		handlers.trustedProxies = append([]string(nil), cfg.TrustedProxies...)
	}
	router.Use(
		securityHeadersMiddleware(),
		requestIDMiddleware(),
		accessLogMiddleware(logger),
		metricsMiddleware(),
		gin.CustomRecovery(func(c *gin.Context, recovered any) {
			logger.Error("panic recovered",
				"request_id", requestIDFrom(c),
				"panic", recovered,
				"stack", string(debug.Stack()))
			respondError(c, http.StatusInternalServerError, "internal_error", "internal server error")
		}),
	)

	router.GET("/healthz", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"status": "ok"})
	})
	router.GET("/readyz", func(c *gin.Context) {
		ctx, cancel := context.WithTimeout(c.Request.Context(), 2*time.Second)
		defer cancel()
		if err := svc.Ready(ctx); err != nil {
			logger.Warn("readiness check failed", "error", err)
			c.JSON(http.StatusServiceUnavailable, gin.H{"status": "unavailable"})
			return
		}
		c.JSON(http.StatusOK, gin.H{"status": "ready"})
	})

	webHandler := gin.WrapH(web.Handler())
	for _, assetPath := range []string{"/", "/index.html", "/app.js", "/styles.css", "/favicon.svg"} {
		router.GET(assetPath, webHandler)
		router.HEAD(assetPath, webHandler)
	}

	api := router.Group("/api/v1")
	api.Use(bodyLimitMiddleware(maxBodyBytes))

	adminOnly := authMiddleware(false, sessions, authFailures, lookupAdminKey, lookupSendKey, logger)
	adminOrSend := authMiddleware(true, sessions, authFailures, lookupAdminKey, lookupSendKey, logger)
	rateLimit := rateLimitMiddleware(cfg.RateLimitRPS, cfg.RateLimitBurst)

	// Session endpoints manage their own cookie/CSRF checks. They are outside
	// the API-key/session middleware so a stale session cookie does not count
	// as a failed credential and lock the client IP out of the login form.
	api.GET("/session", handlers.sessionInfo)
	api.POST("/session", handlers.login)
	api.POST("/session/password", handlers.changePassword)
	api.DELETE("/session", handlers.logout)

	// Prometheus metrics are admin-only and deliberately not rate limited.
	router.GET("/metrics", adminOnly, gin.WrapH(promhttp.Handler()))

	// Rate limiting runs after authentication so the bucket is keyed by auth
	// scope, not by an arbitrary API key supplied by the client.
	adminAPI := api.Group("", adminOnly, rateLimit)
	adminAPI.GET("/channels", handlers.listChannels)
	adminAPI.POST("/channels", handlers.createChannel)
	adminAPI.GET("/channels/:id", handlers.getChannel)
	adminAPI.PATCH("/channels/:id", handlers.updateChannel)
	adminAPI.DELETE("/channels/:id", handlers.deleteChannel)
	adminAPI.GET("/channels/:id/qqbot-targets", handlers.getQQBotChannelTargets)
	adminAPI.GET("/channels/:id/qqbot-status", handlers.getQQBotChannelStatus)
	adminAPI.GET("/senders", handlers.listSenders)
	adminAPI.POST("/senders", handlers.createSender)
	adminAPI.GET("/senders/:id", handlers.getSender)
	adminAPI.PATCH("/senders/:id", handlers.updateSender)
	adminAPI.DELETE("/senders/:id", handlers.deleteSender)
	adminAPI.GET("/qqbot-accounts", handlers.listQQBotAccounts)
	adminAPI.POST("/qqbot-accounts", handlers.createQQBotAccount)
	adminAPI.GET("/qqbot-accounts/:id", handlers.getQQBotAccount)
	adminAPI.PATCH("/qqbot-accounts/:id", handlers.updateQQBotAccount)
	adminAPI.DELETE("/qqbot-accounts/:id", handlers.deleteQQBotAccount)
	adminAPI.POST("/qqbot/bind-sessions", handlers.createQQBotBindSession)
	adminAPI.GET("/qqbot/bind-sessions/:id", handlers.getQQBotBindSession)
	adminAPI.GET("/qqbot/bind-sessions/:id/qr", handlers.getQQBotBindSessionQR)
	adminAPI.DELETE("/qqbot/bind-sessions/:id", handlers.deleteQQBotBindSession)
	adminAPI.GET("/applications", handlers.listApplications)
	adminAPI.POST("/applications", handlers.createApplication)
	adminAPI.GET("/applications/:id", handlers.getApplication)
	adminAPI.PATCH("/applications/:id", handlers.updateApplication)
	adminAPI.GET("/send-keys", handlers.listSendKeys)
	adminAPI.POST("/send-keys", handlers.createSendKey)
	adminAPI.PATCH("/send-keys/:id", handlers.updateSendKey)
	adminAPI.DELETE("/send-keys/:id", handlers.deleteSendKey)
	adminAPI.GET("/routes", handlers.listRoutes)
	adminAPI.POST("/routes", handlers.createRoute)
	adminAPI.GET("/routes/:id", handlers.getRoute)
	adminAPI.PATCH("/routes/:id", handlers.updateRoute)
	adminAPI.GET("/admin-keys", handlers.listAdminKeys)
	adminAPI.POST("/admin-keys", handlers.createAdminKey)
	adminAPI.DELETE("/admin-keys/:id", handlers.deleteAdminKey)
	adminAPI.GET("/notifications", handlers.listNotifications)
	adminAPI.GET("/notifications/export", handlers.exportNotifications)
	adminAPI.DELETE("/notifications/:id", handlers.deleteNotification)
	adminAPI.POST("/notifications/:id/retry", handlers.retryNotification)
	// Send-only keys get the final result from POST /notifications, including
	// idempotent replays. Reading arbitrary notifications stays admin-only.
	adminAPI.GET("/notifications/:id", handlers.getNotification)

	api.POST("/notifications", adminOrSend, rateLimit, handlers.sendNotification)
	// Send-only keys can inspect their own key, application, route and enabled
	// route channels without gaining access to admin configs or notification history.
	api.GET("/send/context", adminOrSend, rateLimit, handlers.getSendContext)

	router.NoRoute(func(c *gin.Context) {
		respondError(c, http.StatusNotFound, "not_found", "route not found")
	})
	router.NoMethod(func(c *gin.Context) {
		respondError(c, http.StatusMethodNotAllowed, "method_not_allowed", "method not allowed")
	})

	return router
}
