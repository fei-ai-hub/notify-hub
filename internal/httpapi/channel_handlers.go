package httpapi

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"notify-hub/internal/model"
	"notify-hub/internal/service"
)

func (h *Handlers) listChannels(c *gin.Context) {
	channels, err := h.service.ListChannels(c.Request.Context())
	if err != nil {
		h.serviceError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": newChannelViews(channels)})
}

func (h *Handlers) createChannel(c *gin.Context) {
	var req struct {
		Name    string          `json:"name"`
		Type    string          `json:"type"`
		Enabled *bool           `json:"enabled"`
		Config  json.RawMessage `json:"config"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		writeBindError(c, err)
		return
	}

	created, err := h.service.CreateChannel(c.Request.Context(), service.ChannelInput{
		Name:    req.Name,
		Type:    model.ChannelType(strings.TrimSpace(req.Type)),
		Enabled: req.Enabled,
		Config:  req.Config,
	})
	if err != nil {
		h.serviceError(c, err)
		return
	}
	h.auditChannel(c, "create", created.ID, created.Name, created.Type, created.Enabled)
	c.Header("Location", "/api/v1/channels/"+created.ID)
	c.JSON(http.StatusCreated, newChannelView(created))
}

func (h *Handlers) getChannel(c *gin.Context) {
	channel, err := h.service.GetChannel(c.Request.Context(), c.Param("id"))
	if err != nil {
		h.serviceError(c, err)
		return
	}
	c.JSON(http.StatusOK, newChannelView(channel))
}

func (h *Handlers) updateChannel(c *gin.Context) {
	var req struct {
		Name    *string         `json:"name"`
		Type    *string         `json:"type"`
		Enabled *bool           `json:"enabled"`
		Config  json.RawMessage `json:"config"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		writeBindError(c, err)
		return
	}

	patch := service.ChannelPatch{
		Name:    req.Name,
		Enabled: req.Enabled,
		Config:  req.Config,
	}
	if req.Type != nil {
		channelType := model.ChannelType(strings.TrimSpace(*req.Type))
		patch.Type = &channelType
	}

	updated, err := h.service.UpdateChannel(c.Request.Context(), c.Param("id"), patch)
	if err != nil {
		h.serviceError(c, err)
		return
	}
	h.auditChannel(c, "update", updated.ID, updated.Name, updated.Type, updated.Enabled)
	c.JSON(http.StatusOK, newChannelView(updated))
}

func (h *Handlers) deleteChannel(c *gin.Context) {
	id := c.Param("id")
	if err := h.service.DeleteChannel(c.Request.Context(), id); err != nil {
		h.serviceError(c, err)
		return
	}
	h.auditChannel(c, "delete", id, "", "", false)
	c.Status(http.StatusNoContent)
}

// auditChannel records administrative channel changes without including any
// channel configuration, which may contain credentials.
func (h *Handlers) auditChannel(c *gin.Context, action, id, name string, channelType model.ChannelType, enabled bool) {
	h.logger.Info("channel audit",
		"action", action,
		"channel_id", id,
		"channel_name", name,
		"channel_type", channelType,
		"enabled", enabled,
		"client_ip", c.ClientIP(),
		"request_id", requestIDFrom(c))
}
