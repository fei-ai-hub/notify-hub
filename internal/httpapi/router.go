package httpapi

import (
	"log/slog"
	"net/http"

	"github.com/gin-gonic/gin"

	"notify-hub/internal/config"
	"notify-hub/internal/service"
)

const maxBodyBytes = 1 << 20 // 1 MiB

// NewRouter builds the HTTP API.
func NewRouter(cfg config.Config, svc *service.Service, logger *slog.Logger) *gin.Engine {
	if logger == nil {
		logger = slog.Default()
	}
	handlers := &Handlers{service: svc, logger: logger}

	router := gin.New()
	router.Use(requestIDMiddleware(), accessLogMiddleware(logger), gin.Recovery())

	router.GET("/healthz", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"status": "ok"})
	})

	api := router.Group("/api/v1")
	api.Use(apiKeyMiddleware(cfg.APIKey), bodyLimitMiddleware(maxBodyBytes))
	{
		api.GET("/channels", handlers.listChannels)
		api.POST("/channels", handlers.createChannel)
		api.GET("/channels/:id", handlers.getChannel)
		api.PATCH("/channels/:id", handlers.updateChannel)
		api.DELETE("/channels/:id", handlers.deleteChannel)

		api.POST("/notifications", handlers.sendNotification)
		api.GET("/notifications", handlers.listNotifications)
		api.GET("/notifications/:id", handlers.getNotification)
	}

	return router
}
