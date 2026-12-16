package httpapi

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	"notify-hub/internal/model"
	"notify-hub/internal/service"
)

const (
	defaultListLimit = 20
	maxListLimit     = 100
)

func (h *Handlers) sendNotification(c *gin.Context) {
	var req struct {
		Title    string          `json:"title"`
		Content  string          `json:"content"`
		Severity string          `json:"severity"`
		Metadata json.RawMessage `json:"metadata"`
		Channels []string        `json:"channels"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		writeBindError(c, err)
		return
	}

	input := service.SendInput{
		Title:          req.Title,
		Content:        req.Content,
		Severity:       model.Severity(strings.TrimSpace(req.Severity)),
		Metadata:       req.Metadata,
		Channels:       req.Channels,
		IdempotencyKey: c.GetHeader("Idempotency-Key"),
	}
	if c.GetString(authScopeKey) == authScopeSend {
		input.AllowedChannels = authAllowedChannelsFrom(c)
		input.ApplicationID = authApplicationIDFrom(c)
	}
	notification, err := h.service.Send(c.Request.Context(), input)
	if err != nil {
		h.serviceError(c, err)
		return
	}
	h.logger.Info("notification sent",
		"notification_id", notification.ID,
		"auth_scope", c.GetString(authScopeKey),
		"status", notification.Status,
		"deliveries", len(notification.Deliveries),
		"client_ip", c.ClientIP(),
		"request_id", requestIDFrom(c))
	c.Header("Location", "/api/v1/notifications/"+notification.ID)
	c.JSON(http.StatusCreated, notificationForScope(c, notification))
}

func (h *Handlers) listSupportedChannels(c *gin.Context) {
	var allowed []string
	if c.GetString(authScopeKey) == authScopeSend {
		allowed = authAllowedChannelsFrom(c)
	}
	channels, err := h.service.ListSupportedChannels(c.Request.Context(), allowed)
	if err != nil {
		h.serviceError(c, err)
		return
	}
	items := make([]supportedChannelView, 0, len(channels))
	for i := range channels {
		items = append(items, supportedChannelView{
			ID:   channels[i].ID,
			Name: channels[i].Name,
			Type: channels[i].Type,
		})
	}
	c.JSON(http.StatusOK, gin.H{"items": items})
}

type supportedChannelView struct {
	ID   string            `json:"id"`
	Name string            `json:"name"`
	Type model.ChannelType `json:"type"`
}

func (h *Handlers) listNotifications(c *gin.Context) {
	limit, err := parseLimit(c.Query("limit"))
	if err != nil {
		badRequest(c, err.Error())
		return
	}
	offset, err := parseOffset(c.Query("offset"))
	if err != nil {
		badRequest(c, err.Error())
		return
	}

	filter := model.NotificationFilter{Limit: limit, Offset: offset}
	if raw := strings.TrimSpace(c.Query("application_id")); raw != "" {
		filter.ApplicationID = raw
	}
	if raw := strings.TrimSpace(c.Query("status")); raw != "" {
		status := model.NotificationStatus(raw)
		if !status.Valid() {
			badRequest(c, "status must be one of processing, success, partial or failed")
			return
		}
		filter.Status = status
	}
	if raw := strings.TrimSpace(c.Query("severity")); raw != "" {
		severity := model.Severity(raw)
		if !severity.Valid() {
			badRequest(c, "severity must be one of info, warning or critical")
			return
		}
		filter.Severity = severity
	}

	items, total, err := h.service.ListNotifications(c.Request.Context(), filter)
	if err != nil {
		h.serviceError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"items":  items,
		"total":  total,
		"limit":  limit,
		"offset": offset,
	})
}

func (h *Handlers) getNotification(c *gin.Context) {
	notification, err := h.service.GetNotification(c.Request.Context(), c.Param("id"))
	if err != nil {
		h.serviceError(c, err)
		return
	}
	c.JSON(http.StatusOK, notificationForScope(c, notification))
}

// notificationForScope hides delivery target snapshots from send-only keys.
// Those snapshots can include SMTP recipients and webhook URLs, which are
// administration data rather than something a sender needs to see.
func notificationForScope(c *gin.Context, notification *model.Notification) *model.Notification {
	if c.GetString(authScopeKey) != authScopeSend {
		return notification
	}
	for i := range notification.Deliveries {
		notification.Deliveries[i].ChannelConfig = nil
	}
	return notification
}

func parseLimit(raw string) (int, error) {
	if strings.TrimSpace(raw) == "" {
		return defaultListLimit, nil
	}
	value, err := strconv.Atoi(raw)
	if err != nil || value < 1 {
		return 0, fmt.Errorf("limit must be a positive integer")
	}
	if value > maxListLimit {
		value = maxListLimit
	}
	return value, nil
}

func parseOffset(raw string) (int, error) {
	if strings.TrimSpace(raw) == "" {
		return 0, nil
	}
	value, err := strconv.Atoi(raw)
	if err != nil || value < 0 {
		return 0, fmt.Errorf("offset must be a non-negative integer")
	}
	return value, nil
}
