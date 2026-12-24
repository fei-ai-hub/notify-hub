package httpapi

import (
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	"notify-hub/internal/model"
	"notify-hub/internal/service"
)

type sendKeyView struct {
	ID              string     `json:"id"`
	ApplicationID   string     `json:"application_id"`
	ApplicationName string     `json:"application_name"`
	RouteID         string     `json:"route_id"`
	RouteName       string     `json:"route_name"`
	Name            string     `json:"name"`
	KeyHint         string     `json:"key_hint"`
	ExpiresAt       *time.Time `json:"expires_at"`
	LastUsedAt      *time.Time `json:"last_used_at"`
	UseCount        int64      `json:"use_count"`
	CreatedAt       time.Time  `json:"created_at"`
}

type createdSendKeyView struct {
	ID              string     `json:"id"`
	ApplicationID   string     `json:"application_id"`
	ApplicationName string     `json:"application_name"`
	RouteID         string     `json:"route_id"`
	RouteName       string     `json:"route_name"`
	Name            string     `json:"name"`
	KeyHint         string     `json:"key_hint"`
	ExpiresAt       *time.Time `json:"expires_at"`
	LastUsedAt      *time.Time `json:"last_used_at"`
	UseCount        int64      `json:"use_count"`
	CreatedAt       time.Time  `json:"created_at"`
	APIKey          string     `json:"api_key"`
}

func newSendKeyView(value *model.SendKey) sendKeyView {
	return sendKeyView{
		ID:              value.ID,
		ApplicationID:   value.ApplicationID,
		ApplicationName: value.ApplicationName,
		RouteID:         value.RouteID,
		RouteName:       value.RouteName,
		Name:            value.Name,
		KeyHint:         value.KeyHint,
		ExpiresAt:       value.ExpiresAt,
		LastUsedAt:      value.LastUsedAt,
		UseCount:        value.UseCount,
		CreatedAt:       value.CreatedAt,
	}
}

func newCreatedSendKeyView(value *model.SendKey, apiKey string) createdSendKeyView {
	view := newSendKeyView(value)
	return createdSendKeyView{
		ID:              view.ID,
		ApplicationID:   view.ApplicationID,
		ApplicationName: view.ApplicationName,
		RouteID:         view.RouteID,
		RouteName:       view.RouteName,
		Name:            view.Name,
		KeyHint:         view.KeyHint,
		ExpiresAt:       view.ExpiresAt,
		LastUsedAt:      view.LastUsedAt,
		UseCount:        view.UseCount,
		CreatedAt:       view.CreatedAt,
		APIKey:          apiKey,
	}
}

func (h *Handlers) listSendKeys(c *gin.Context) {
	keys, err := h.service.ListSendKeys(c.Request.Context())
	if err != nil {
		h.serviceError(c, err)
		return
	}
	items := make([]sendKeyView, 0, len(keys))
	for i := range keys {
		items = append(items, newSendKeyView(&keys[i]))
	}
	c.JSON(http.StatusOK, gin.H{"items": items})
}

func (h *Handlers) createSendKey(c *gin.Context) {
	var req struct {
		ApplicationID string  `json:"application_id"`
		RouteID       string  `json:"route_id"`
		Name          string  `json:"name"`
		ExpiresAt     *string `json:"expires_at"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		writeBindError(c, err)
		return
	}
	expiresAt, err := parseOptionalExpiresAt(req.ExpiresAt)
	if err != nil {
		badRequest(c, err.Error())
		return
	}
	created, apiKey, err := h.service.CreateSendKey(c.Request.Context(), service.SendKeyInput{
		ApplicationID: req.ApplicationID,
		RouteID:       req.RouteID,
		Name:          req.Name,
		ExpiresAt:     expiresAt,
	})
	if err != nil {
		h.serviceError(c, err)
		return
	}
	h.auditSendKey(c, "create", created.ID, created.Name, created.ApplicationID, created.RouteID)
	c.JSON(http.StatusCreated, newCreatedSendKeyView(created, apiKey))
}

func (h *Handlers) updateSendKey(c *gin.Context) {
	var req struct {
		RouteID string `json:"route_id"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		writeBindError(c, err)
		return
	}
	updated, err := h.service.PatchSendKey(c.Request.Context(), c.Param("id"), req.RouteID)
	if err != nil {
		h.serviceError(c, err)
		return
	}
	h.auditSendKey(c, "update", updated.ID, updated.Name, updated.ApplicationID, updated.RouteID)
	c.JSON(http.StatusOK, newSendKeyView(updated))
}

func (h *Handlers) deleteSendKey(c *gin.Context) {
	id := c.Param("id")
	key, err := h.service.GetSendKeyByID(c.Request.Context(), id)
	if err != nil {
		h.serviceError(c, err)
		return
	}
	if err := h.service.DeleteSendKey(c.Request.Context(), id); err != nil {
		h.serviceError(c, err)
		return
	}
	h.auditSendKey(c, "delete", key.ID, key.Name, key.ApplicationID, key.RouteID)
	c.Status(http.StatusNoContent)
}

func (h *Handlers) auditSendKey(c *gin.Context, action, id, name, applicationID, routeID string) {
	h.logger.Info("send key audit",
		"action", action,
		"send_key_id", id,
		"send_key_name", name,
		"application_id", applicationID,
		"route_id", routeID,
		"client_ip", c.ClientIP(),
		"request_id", requestIDFrom(c))
}
