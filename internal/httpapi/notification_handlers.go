package httpapi

import (
	"encoding/csv"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"

	"notify-hub/internal/model"
	"notify-hub/internal/service"
)

const (
	defaultListLimit = 20
	maxListLimit     = 100
)

func (h *Handlers) sendNotification(c *gin.Context) {
	if c.GetString(authScopeKey) == authScopeSend {
		h.sendNotificationViaRoute(c)
		return
	}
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

func (h *Handlers) sendNotificationViaRoute(c *gin.Context) {
	applicationID := authApplicationIDFrom(c)
	routeID := authRouteIDFrom(c)
	if _, err := h.service.ResolveSendRoute(c.Request.Context(), applicationID, routeID); err != nil {
		h.serviceError(c, err)
		return
	}

	var req struct {
		Title    string          `json:"title"`
		Content  string          `json:"content"`
		Severity string          `json:"severity"`
		Metadata json.RawMessage `json:"metadata"`
		Channels json.RawMessage `json:"channels"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		writeBindError(c, err)
		return
	}
	if len(req.Channels) > 0 {
		badRequest(c, "channels must not be provided for route-bound send keys")
		return
	}

	notification, err := h.service.SendViaRoute(c.Request.Context(), service.RouteSendInput{
		Title:          req.Title,
		Content:        req.Content,
		Severity:       model.Severity(strings.TrimSpace(req.Severity)),
		Metadata:       req.Metadata,
		IdempotencyKey: c.GetHeader("Idempotency-Key"),
		RouteID:        routeID,
		ApplicationID:  applicationID,
	})
	if err != nil {
		h.serviceError(c, err)
		return
	}
	h.logger.Info("notification sent",
		"notification_id", notification.ID,
		"auth_scope", c.GetString(authScopeKey),
		"route_id", notification.RouteID,
		"status", notification.Status,
		"deliveries", len(notification.Deliveries),
		"client_ip", c.ClientIP(),
		"request_id", requestIDFrom(c))
	c.Header("Location", "/api/v1/notifications/"+notification.ID)
	c.JSON(http.StatusCreated, notificationForScope(c, notification))
}

func (h *Handlers) getSendContext(c *gin.Context) {
	if c.GetString(authScopeKey) != authScopeSend {
		respondError(c, http.StatusForbidden, "forbidden", "API key does not have permission for this endpoint")
		return
	}
	key := authSendKeyFrom(c)
	if key == nil {
		h.logger.Error("send key missing from auth context", "request_id", requestIDFrom(c))
		respondError(c, http.StatusInternalServerError, "internal_error", "internal server error")
		return
	}
	contextInfo, err := h.service.GetSendKeyContext(c.Request.Context(), key)
	if err != nil {
		h.serviceError(c, err)
		return
	}
	channels := make([]sendContextChannelView, 0, len(contextInfo.Channels))
	for _, binding := range contextInfo.Channels {
		channels = append(channels, sendContextChannelView{
			ID:          binding.ChannelID,
			Name:        binding.ChannelName,
			Type:        binding.ChannelType,
			MinSeverity: binding.MinSeverity,
		})
	}
	c.JSON(http.StatusOK, sendContextView{
		KeyID:           contextInfo.KeyID,
		KeyName:         contextInfo.KeyName,
		KeyHint:         contextInfo.KeyHint,
		ExpiresAt:       contextInfo.ExpiresAt,
		ApplicationID:   contextInfo.ApplicationID,
		ApplicationName: contextInfo.ApplicationName,
		RouteID:         contextInfo.RouteID,
		RouteName:       contextInfo.RouteName,
		RouteEnabled:    contextInfo.RouteEnabled,
		DeliveryMode:    contextInfo.DeliveryMode.Normalized(),
		Channels:        channels,
	})
}

type sendContextView struct {
	KeyID           string                   `json:"key_id"`
	KeyName         string                   `json:"key_name"`
	KeyHint         string                   `json:"key_hint"`
	ExpiresAt       *time.Time               `json:"expires_at"`
	ApplicationID   string                   `json:"application_id"`
	ApplicationName string                   `json:"application_name"`
	RouteID         string                   `json:"route_id"`
	RouteName       string                   `json:"route_name"`
	RouteEnabled    bool                     `json:"route_enabled"`
	DeliveryMode    model.DeliveryMode       `json:"delivery_mode"`
	Channels        []sendContextChannelView `json:"channels"`
}

type sendContextChannelView struct {
	ID          string            `json:"id"`
	Name        string            `json:"name"`
	Type        model.ChannelType `json:"type"`
	MinSeverity model.Severity    `json:"min_severity"`
}

func parseNotificationFilter(c *gin.Context) (model.NotificationFilter, error) {
	filter := model.NotificationFilter{}
	if raw := strings.TrimSpace(c.Query("application_id")); raw != "" {
		filter.ApplicationID = raw
	}
	if raw := strings.TrimSpace(c.Query("route_id")); raw != "" {
		filter.RouteID = raw
	}
	if raw := strings.TrimSpace(c.Query("status")); raw != "" {
		status := model.NotificationStatus(raw)
		if !status.Valid() {
			return filter, fmt.Errorf("status must be one of processing, success, partial, failed or skipped")
		}
		filter.Status = status
	}
	if raw := strings.TrimSpace(c.Query("severity")); raw != "" {
		severity := model.Severity(raw)
		if !severity.Valid() {
			return filter, fmt.Errorf("severity must be one of info, warning or critical")
		}
		filter.Severity = severity
	}
	if raw := strings.TrimSpace(c.Query("delivery_status")); raw != "" {
		status := model.DeliveryStatus(raw)
		if !status.Valid() {
			return filter, fmt.Errorf("delivery_status must be one of pending, success, failed or skipped")
		}
		filter.DeliveryStatus = status
	}
	if raw := strings.TrimSpace(c.Query("q")); raw != "" {
		if utf8.RuneCountInString(raw) > 100 {
			return filter, fmt.Errorf("q must be at most 100 characters")
		}
		filter.Keyword = raw
	}
	if raw := strings.TrimSpace(c.Query("channel")); raw != "" {
		filter.Channel = raw
	}
	parseTime := func(name string) (*time.Time, error) {
		raw := strings.TrimSpace(c.Query(name))
		if raw == "" {
			return nil, nil
		}
		value, err := time.Parse(time.RFC3339, raw)
		if err != nil {
			return nil, fmt.Errorf("%s must be a valid RFC 3339 timestamp", name)
		}
		value = value.UTC()
		return &value, nil
	}
	from, err := parseTime("from")
	if err != nil {
		return filter, err
	}
	to, err := parseTime("to")
	if err != nil {
		return filter, err
	}
	if from != nil && to != nil && from.After(*to) {
		return filter, fmt.Errorf("from must not be after to")
	}
	filter.From = from
	filter.To = to
	return filter, nil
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
	filter, err := parseNotificationFilter(c)
	if err != nil {
		badRequest(c, err.Error())
		return
	}
	filter.Limit = limit
	filter.Offset = offset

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

// neutralizeCSVFormula prefixes cells that spreadsheet applications could
// interpret as formulas with a single quote. Notification content and names can
// originate outside the administrator trust boundary, so exported CSV must not
// execute as formulas when opened in Excel or similar tools.
func neutralizeCSVFormula(value string) string {
	if value == "" {
		return value
	}
	switch value[0] {
	case '\t', '\r', '\n':
		return "'" + value
	}
	trimmed := strings.TrimLeft(value, " \t\r\n")
	if trimmed == "" {
		return value
	}
	switch trimmed[0] {
	case '=', '+', '-', '@':
		return "'" + value
	}
	return value
}

func (h *Handlers) exportNotifications(c *gin.Context) {
	filter, err := parseNotificationFilter(c)
	if err != nil {
		badRequest(c, err.Error())
		return
	}
	format := strings.ToLower(strings.TrimSpace(c.Query("format")))
	if format == "" {
		format = "csv"
	}
	if format != "csv" && format != "json" {
		badRequest(c, "format must be csv or json")
		return
	}
	filename := fmt.Sprintf("notifications-%s.%s", time.Now().UTC().Format("20060102-150405"), format)
	c.Header("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, filename))
	ctx := c.Request.Context()

	if format == "json" {
		c.Header("Content-Type", "application/json; charset=utf-8")
		c.Status(http.StatusOK)
		if _, err := c.Writer.Write([]byte(`{"items":[`)); err != nil {
			h.logger.Error("write export json prefix failed", "error", err)
			return
		}
		wroteItem := false
		err := h.service.StreamExportNotifications(ctx, filter, func(notification *model.Notification) error {
			for i := range notification.Deliveries {
				notification.Deliveries[i].ChannelConfig = nil
			}
			payload, err := json.Marshal(notification)
			if err != nil {
				return fmt.Errorf("marshal export notification %s: %w", notification.ID, err)
			}
			if wroteItem {
				if _, err := c.Writer.Write([]byte(`,`)); err != nil {
					return err
				}
			}
			if _, err := c.Writer.Write(payload); err != nil {
				return err
			}
			wroteItem = true
			return nil
		})
		if err != nil {
			h.logger.Error("stream export json failed", "error", err)
			return
		}
		if _, err := c.Writer.Write([]byte("]}\n")); err != nil {
			h.logger.Error("write export json suffix failed", "error", err)
		}
		return
	}

	c.Header("Content-Type", "text/csv; charset=utf-8")
	c.Status(http.StatusOK)
	writer := csv.NewWriter(c.Writer)
	if err := writer.Write([]string{
		"id", "application_id", "application_name", "route_id", "route_name", "title", "content", "severity", "status",
		"created_at", "finished_at", "delivery_count", "success_count", "failed_count", "pending_count", "skipped_count", "channels",
	}); err != nil {
		h.logger.Error("write export csv header failed", "error", err)
		return
	}
	err = h.service.StreamExportNotifications(ctx, filter, func(notification *model.Notification) error {
		successes, failed, pending, skipped := 0, 0, 0, 0
		channels := make([]string, 0, len(notification.Deliveries))
		for _, delivery := range notification.Deliveries {
			switch delivery.Status {
			case model.DeliveryStatusSuccess:
				successes++
			case model.DeliveryStatusFailed:
				failed++
			case model.DeliveryStatusPending:
				pending++
			case model.DeliveryStatusSkipped:
				skipped++
			}
			channels = append(channels, delivery.ChannelName+":"+string(delivery.Status))
		}
		finishedAt := ""
		if notification.FinishedAt != nil {
			finishedAt = notification.FinishedAt.UTC().Format(time.RFC3339)
		}
		row := []string{
			notification.ID,
			notification.ApplicationID,
			notification.ApplicationName,
			notification.RouteID,
			notification.RouteName,
			notification.Title,
			notification.Content,
			string(notification.Severity),
			string(notification.Status),
			notification.CreatedAt.UTC().Format(time.RFC3339),
			finishedAt,
			strconv.Itoa(len(notification.Deliveries)),
			strconv.Itoa(successes),
			strconv.Itoa(failed),
			strconv.Itoa(pending),
			strconv.Itoa(skipped),
			strings.Join(channels, ";"),
		}
		for i := range row {
			row[i] = neutralizeCSVFormula(row[i])
		}
		return writer.Write(row)
	})
	if err != nil {
		h.logger.Error("stream export csv failed", "error", err)
	}
	writer.Flush()
	if err := writer.Error(); err != nil {
		h.logger.Error("flush export csv failed", "error", err)
	}
}

func (h *Handlers) deleteNotification(c *gin.Context) {
	if err := h.service.DeleteNotification(c.Request.Context(), c.Param("id")); err != nil {
		h.serviceError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func (h *Handlers) retryNotification(c *gin.Context) {
	updated, err := h.service.RetryNotification(c.Request.Context(), c.Param("id"))
	if err != nil {
		h.serviceError(c, err)
		return
	}
	h.logger.Info("notification retried",
		"notification_id", updated.ID,
		"status", updated.Status,
		"deliveries", len(updated.Deliveries),
		"client_ip", c.ClientIP(),
		"request_id", requestIDFrom(c))
	c.JSON(http.StatusOK, notificationForScope(c, updated))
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
