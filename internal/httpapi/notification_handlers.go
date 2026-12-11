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

	notification, err := h.service.Send(c.Request.Context(), service.SendInput{
		Title:    req.Title,
		Content:  req.Content,
		Severity: model.Severity(strings.TrimSpace(req.Severity)),
		Metadata: req.Metadata,
		Channels: req.Channels,
	})
	if err != nil {
		h.serviceError(c, err)
		return
	}
	c.Header("Location", "/api/v1/notifications/"+notification.ID)
	c.JSON(http.StatusCreated, notification)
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
	c.JSON(http.StatusOK, notification)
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
