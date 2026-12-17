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
	Name            string     `json:"name"`
	KeyHint         string     `json:"key_hint"`
	AllowedChannels []string   `json:"allowed_channels"`
	ExpiresAt       *time.Time `json:"expires_at"`
	LastUsedAt      *time.Time `json:"last_used_at"`
	UseCount        int64      `json:"use_count"`
	CreatedAt       time.Time  `json:"created_at"`
}

type createdSendKeyView struct {
	ID              string     `json:"id"`
	ApplicationID   string     `json:"application_id"`
	ApplicationName string     `json:"application_name"`
	Name            string     `json:"name"`
	KeyHint         string     `json:"key_hint"`
	AllowedChannels []string   `json:"allowed_channels"`
	ExpiresAt       *time.Time `json:"expires_at"`
	LastUsedAt      *time.Time `json:"last_used_at"`
	UseCount        int64      `json:"use_count"`
	CreatedAt       time.Time  `json:"created_at"`
	APIKey          string     `json:"api_key"`
}

func newSendKeyView(value *model.SendKey) sendKeyView {
	allowed := value.AllowedChannels
	if allowed == nil {
		allowed = []string{}
	}
	return sendKeyView{
		ID:              value.ID,
		ApplicationID:   value.ApplicationID,
		ApplicationName: value.ApplicationName,
		Name:            value.Name,
		KeyHint:         value.KeyHint,
		AllowedChannels: allowed,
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
		Name:            view.Name,
		KeyHint:         view.KeyHint,
		AllowedChannels: view.AllowedChannels,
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
		ApplicationID   string   `json:"application_id"`
		Name            string   `json:"name"`
		AllowedChannels []string `json:"allowed_channels"`
		ExpiresAt       *string  `json:"expires_at"`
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
		ApplicationID:   req.ApplicationID,
		Name:            req.Name,
		AllowedChannels: req.AllowedChannels,
		ExpiresAt:       expiresAt,
	})
	if err != nil {
		h.serviceError(c, err)
		return
	}
	h.auditSendKey(c, "create", created.ID, created.Name, created.ApplicationID)
	c.JSON(http.StatusCreated, newCreatedSendKeyView(created, apiKey))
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
	h.auditSendKey(c, "delete", key.ID, key.Name, key.ApplicationID)
	c.Status(http.StatusNoContent)
}

func (h *Handlers) auditSendKey(c *gin.Context, action, id, name, applicationID string) {
	h.logger.Info("send key audit",
		"action", action,
		"send_key_id", id,
		"send_key_name", name,
		"application_id", applicationID,
		"client_ip", c.ClientIP(),
		"request_id", requestIDFrom(c))
}
