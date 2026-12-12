package httpapi

import (
	"context"
	"log/slog"
	"net/http"
	"runtime/debug"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gin-gonic/gin/binding"

	"notify-hub/internal/config"
	"notify-hub/internal/service"
)

const maxBodyBytes = 1 << 20 // 1 MiB

// NewRouter builds the HTTP API.
func NewRouter(cfg config.Config, svc *service.Service, logger *slog.Logger) *gin.Engine {
	if logger == nil {
		logger = slog.Default()
	}
	// Reject unknown JSON fields. In particular, this prevents a misspelled
	// "channels" field from silently becoming a broadcast to every channel.
	binding.EnableDecoderDisallowUnknownFields = true

	handlers := &Handlers{service: svc, logger: logger}

	router := gin.New()
	router.HandleMethodNotAllowed = true
	router.Use(
		requestIDMiddleware(),
		accessLogMiddleware(logger),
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

	api := router.Group("/api/v1")
	api.Use(bodyLimitMiddleware(maxBodyBytes))

	adminOnly := authMiddleware(cfg.AdminAPIKey, cfg.SendAPIKey, false)
	adminOrSend := authMiddleware(cfg.AdminAPIKey, cfg.SendAPIKey, true)

	api.GET("/channels", adminOnly, handlers.listChannels)
	api.POST("/channels", adminOnly, handlers.createChannel)
	api.GET("/channels/:id", adminOnly, handlers.getChannel)
	api.PATCH("/channels/:id", adminOnly, handlers.updateChannel)
	api.DELETE("/channels/:id", adminOnly, handlers.deleteChannel)

	api.POST("/notifications", adminOrSend, handlers.sendNotification)
	api.GET("/notifications", adminOnly, handlers.listNotifications)
	api.GET("/notifications/:id", adminOrSend, handlers.getNotification)

	router.NoRoute(func(c *gin.Context) {
		respondError(c, http.StatusNotFound, "not_found", "route not found")
	})
	router.NoMethod(func(c *gin.Context) {
		respondError(c, http.StatusMethodNotAllowed, "method_not_allowed", "method not allowed")
	})

	return router
}
