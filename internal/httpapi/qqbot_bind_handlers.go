package httpapi

import (
	"errors"
	"net/http"
	"net/url"
	"time"

	"github.com/gin-gonic/gin"

	"notify-hub/internal/service"
)

type qqBotBindSessionCreateView struct {
	ID        string    `json:"id"`
	QRSVGURL  string    `json:"qr_svg_url"`
	ExpiresAt time.Time `json:"expires_at"`
}

func (h *Handlers) createQQBotBindSession(c *gin.Context) {
	created, err := h.service.CreateQQBotBindSession(c.Request.Context(), adminPrincipalFrom(c))
	if err != nil {
		h.serviceError(c, err)
		return
	}
	h.auditQQBotBindSession(c, "create", created.ID)
	c.Header("Location", "/api/v1/qqbot/bind-sessions/"+url.PathEscape(created.ID))
	c.JSON(http.StatusCreated, qqBotBindSessionCreateView{
		ID:        created.ID,
		QRSVGURL:  "/api/v1/qqbot/bind-sessions/" + url.PathEscape(created.ID) + "/qr",
		ExpiresAt: created.ExpiresAt,
	})
}

func (h *Handlers) getQQBotBindSession(c *gin.Context) {
	result, err := h.service.PollQQBotBindSession(
		c.Request.Context(), adminPrincipalFrom(c), c.Param("id"),
	)
	if err != nil {
		h.qqBotBindSessionError(c, err)
		return
	}
	response := struct {
		Status   string `json:"status"`
		AppID    string `json:"app_id,omitempty"`
		Error    string `json:"error,omitempty"`
		QRSVGURL string `json:"qr_svg_url,omitempty"`
	}{
		Status: result.Status,
		AppID:  result.AppID,
		Error:  result.Error,
	}
	if result.Status == "pending" && result.QRRevision != "" {
		response.QRSVGURL = "/api/v1/qqbot/bind-sessions/" + url.PathEscape(c.Param("id")) +
			"/qr?v=" + url.QueryEscape(result.QRRevision)
	}
	c.JSON(http.StatusOK, response)
}

func (h *Handlers) getQQBotBindSessionQR(c *gin.Context) {
	svg, err := h.service.QQBotBindSessionQRCode(adminPrincipalFrom(c), c.Param("id"))
	if err != nil {
		h.qqBotBindSessionError(c, err)
		return
	}
	c.Header("Cache-Control", "no-store")
	c.Data(http.StatusOK, "image/svg+xml; charset=utf-8", svg)
}

func (h *Handlers) deleteQQBotBindSession(c *gin.Context) {
	id := c.Param("id")
	if err := h.service.CancelQQBotBindSession(
		c.Request.Context(), adminPrincipalFrom(c), id,
	); err != nil {
		h.qqBotBindSessionError(c, err)
		return
	}
	h.auditQQBotBindSession(c, "cancel", id)
	c.Status(http.StatusNoContent)
}

func (h *Handlers) qqBotBindSessionError(c *gin.Context, err error) {
	if errors.Is(err, service.ErrQQBotBindSessionExpired) {
		respondError(c, http.StatusNotFound, "bind_session_expired", "qq bot bind session expired")
		return
	}
	h.serviceError(c, err)
}

func (h *Handlers) auditQQBotBindSession(c *gin.Context, action, id string) {
	h.logger.Info("qq bot bind session audit",
		"action", action,
		"bind_session_id", id,
		"client_ip", c.ClientIP(),
		"request_id", requestIDFrom(c))
}
