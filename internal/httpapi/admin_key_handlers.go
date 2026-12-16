package httpapi

import (
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	"notify-hub/internal/model"
	"notify-hub/internal/service"
)

type adminKeyView struct {
	ID        string     `json:"id"`
	Name      string     `json:"name"`
	KeyHint   string     `json:"key_hint"`
	ExpiresAt *time.Time `json:"expires_at"`
	CreatedAt time.Time  `json:"created_at"`
}

type createdAdminKeyView struct {
	ID        string     `json:"id"`
	Name      string     `json:"name"`
	KeyHint   string     `json:"key_hint"`
	ExpiresAt *time.Time `json:"expires_at"`
	CreatedAt time.Time  `json:"created_at"`
	APIKey    string     `json:"api_key"`
}

func newAdminKeyView(value *model.AdminKey) adminKeyView {
	return adminKeyView{
		ID:        value.ID,
		Name:      value.Name,
		KeyHint:   value.KeyHint,
		ExpiresAt: value.ExpiresAt,
		CreatedAt: value.CreatedAt,
	}
}

func newCreatedAdminKeyView(value *model.AdminKey, apiKey string) createdAdminKeyView {
	view := newAdminKeyView(value)
	return createdAdminKeyView{
		ID:        view.ID,
		Name:      view.Name,
		KeyHint:   view.KeyHint,
		ExpiresAt: view.ExpiresAt,
		CreatedAt: view.CreatedAt,
		APIKey:    apiKey,
	}
}

func (h *Handlers) listAdminKeys(c *gin.Context) {
	keys, err := h.service.ListAdminKeys(c.Request.Context())
	if err != nil {
		h.serviceError(c, err)
		return
	}
	items := make([]adminKeyView, 0, len(keys))
	for i := range keys {
		items = append(items, newAdminKeyView(&keys[i]))
	}
	c.JSON(http.StatusOK, gin.H{"items": items})
}

func (h *Handlers) createAdminKey(c *gin.Context) {
	var req struct {
		Name      string  `json:"name"`
		ExpiresAt *string `json:"expires_at"`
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
	created, apiKey, err := h.service.CreateAdminKey(c.Request.Context(), service.AdminKeyInput{
		Name:      req.Name,
		ExpiresAt: expiresAt,
	})
	if err != nil {
		h.serviceError(c, err)
		return
	}
	h.auditAdminKey(c, "create", created.ID, created.Name)
	c.JSON(http.StatusCreated, newCreatedAdminKeyView(created, apiKey))
}

func (h *Handlers) deleteAdminKey(c *gin.Context) {
	id := c.Param("id")
	if err := h.service.DeleteAdminKey(c.Request.Context(), id); err != nil {
		h.serviceError(c, err)
		return
	}
	h.auditAdminKey(c, "delete", id, "")
	c.Status(http.StatusNoContent)
}

func (h *Handlers) auditAdminKey(c *gin.Context, action, id, name string) {
	h.logger.Info("admin key audit",
		"action", action,
		"admin_key_id", id,
		"admin_key_name", name,
		"client_ip", c.ClientIP(),
		"request_id", requestIDFrom(c))
}
