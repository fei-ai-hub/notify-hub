package httpapi

import (
	"errors"
	"log/slog"
	"net/http"

	"github.com/gin-gonic/gin"

	"notify-hub/internal/auth"
	"notify-hub/internal/service"
	"notify-hub/internal/session"
	"notify-hub/internal/store"
)

// Handlers holds HTTP dependencies.
type Handlers struct {
	service *service.Service
	logger  *slog.Logger

	credentials    *auth.Manager
	sessions       *session.Manager
	authFailures   *authFailureLimiter
	trustProxy     bool
	trustedProxies []string
}

func (h *Handlers) serviceError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, service.ErrInvalidInput),
		errors.Is(err, service.ErrChannelNotFound),
		errors.Is(err, service.ErrChannelUnavailable):
		respondError(c, http.StatusBadRequest, "invalid_request", err.Error())
	case errors.Is(err, service.ErrRouteNotFound):
		respondError(c, http.StatusNotFound, "route_not_found", err.Error())
	case errors.Is(err, service.ErrRouteNotConfigured):
		respondError(c, http.StatusForbidden, "route_not_configured", err.Error())
	case errors.Is(err, service.ErrRouteUnavailable):
		respondError(c, http.StatusForbidden, "route_unavailable", err.Error())
	case errors.Is(err, service.ErrRouteDisabled):
		respondError(c, http.StatusForbidden, "route_disabled", err.Error())
	case errors.Is(err, service.ErrRouteChannelInUse):
		respondError(c, http.StatusConflict, "channel_in_use", err.Error())
	case errors.Is(err, service.ErrSenderNotFound):
		respondError(c, http.StatusNotFound, "sender_not_found", "email sender not found")
	case errors.Is(err, service.ErrSenderInUse):
		respondError(c, http.StatusConflict, "sender_in_use", err.Error())
	case errors.Is(err, service.ErrQQBotAccountNotFound):
		respondError(c, http.StatusNotFound, "qq_bot_account_not_found", err.Error())
	case errors.Is(err, service.ErrQQBotAccountInUse):
		respondError(c, http.StatusConflict, "qq_bot_account_in_use", err.Error())
	case errors.Is(err, service.ErrQQBotAccountAppIDMismatch):
		respondError(c, http.StatusConflict, "qq_bot_account_app_id_mismatch", err.Error())
	case errors.Is(err, service.ErrQQBotBindSessionExpired):
		respondError(c, http.StatusBadRequest, "bind_session_expired", err.Error())
	case errors.Is(err, service.ErrQQBotBridgeUnavailable):
		respondError(c, http.StatusServiceUnavailable, "qq_bot_bridge_unavailable", "qq bot bridge is unavailable")
	case errors.Is(err, service.ErrApplicationNotFound):
		respondError(c, http.StatusNotFound, "application_not_found", "application not found")
	case errors.Is(err, service.ErrNotificationProcessing):
		respondError(c, http.StatusConflict, "notification_processing", err.Error())
	case errors.Is(err, service.ErrNoFailedDeliveries):
		respondError(c, http.StatusConflict, "no_failed_deliveries", err.Error())
	case errors.Is(err, service.ErrSendKeyNotFound):
		respondError(c, http.StatusNotFound, "send_key_not_found", "send key not found")
	case errors.Is(err, service.ErrAdminKeyNotFound):
		respondError(c, http.StatusNotFound, "admin_key_not_found", "admin key not found")
	case errors.Is(err, store.ErrNotFound):
		respondError(c, http.StatusNotFound, "not_found", "resource not found")
	case errors.Is(err, service.ErrIdempotencyConflict):
		respondError(c, http.StatusConflict, "idempotency_conflict", err.Error())
	case errors.Is(err, store.ErrConflict):
		respondError(c, http.StatusConflict, "conflict", "resource already exists")
	default:
		h.logger.Error("request failed",
			"method", c.Request.Method,
			"path", c.Request.URL.Path,
			"request_id", requestIDFrom(c),
			"error", err)
		respondError(c, http.StatusInternalServerError, "internal_error", "internal server error")
	}
}
