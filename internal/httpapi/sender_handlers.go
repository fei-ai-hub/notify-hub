package httpapi

import (
	"encoding/json"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	"notify-hub/internal/channel"
	"notify-hub/internal/model"
	"notify-hub/internal/service"
)

type senderView struct {
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Config    json.RawMessage `json:"config"`
	CreatedAt time.Time       `json:"created_at"`
	UpdatedAt time.Time       `json:"updated_at"`
}

func newSenderView(value *model.Sender) senderView {
	return senderView{
		ID:        value.ID,
		Name:      value.Name,
		Config:    channel.RedactConfig(model.ChannelTypeEmail, value.Config),
		CreatedAt: value.CreatedAt,
		UpdatedAt: value.UpdatedAt,
	}
}

func newSenderViews(values []model.Sender) []senderView {
	views := make([]senderView, 0, len(values))
	for i := range values {
		views = append(views, newSenderView(&values[i]))
	}
	return views
}

func (h *Handlers) listSenders(c *gin.Context) {
	senders, err := h.service.ListSenders(c.Request.Context())
	if err != nil {
		h.serviceError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": newSenderViews(senders)})
}

func (h *Handlers) createSender(c *gin.Context) {
	var req struct {
		Name   string          `json:"name"`
		Config json.RawMessage `json:"config"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		writeBindError(c, err)
		return
	}
	created, err := h.service.CreateSender(c.Request.Context(), service.SenderInput{
		Name:   req.Name,
		Config: req.Config,
	})
	if err != nil {
		h.serviceError(c, err)
		return
	}
	h.auditSender(c, "create", created.ID, created.Name)
	c.Header("Location", "/api/v1/senders/"+created.ID)
	c.JSON(http.StatusCreated, newSenderView(created))
}

func (h *Handlers) getSender(c *gin.Context) {
	sender, err := h.service.GetSender(c.Request.Context(), c.Param("id"))
	if err != nil {
		h.serviceError(c, err)
		return
	}
	c.JSON(http.StatusOK, newSenderView(sender))
}

func (h *Handlers) updateSender(c *gin.Context) {
	var req struct {
		Name   *string         `json:"name"`
		Config json.RawMessage `json:"config"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		writeBindError(c, err)
		return
	}
	updated, err := h.service.UpdateSender(c.Request.Context(), c.Param("id"), service.SenderPatch{
		Name:   req.Name,
		Config: req.Config,
	})
	if err != nil {
		h.serviceError(c, err)
		return
	}
	h.auditSender(c, "update", updated.ID, updated.Name)
	c.JSON(http.StatusOK, newSenderView(updated))
}

func (h *Handlers) deleteSender(c *gin.Context) {
	id := c.Param("id")
	if err := h.service.DeleteSender(c.Request.Context(), id); err != nil {
		h.serviceError(c, err)
		return
	}
	h.auditSender(c, "delete", id, "")
	c.Status(http.StatusNoContent)
}

func (h *Handlers) auditSender(c *gin.Context, action, id, name string) {
	h.logger.Info("sender audit",
		"action", action,
		"sender_id", id,
		"sender_name", name,
		"client_ip", c.ClientIP(),
		"request_id", requestIDFrom(c))
}
