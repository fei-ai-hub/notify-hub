package httpapi

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"notify-hub/internal/model"
	"notify-hub/internal/service"
)

type routeChannelRequest struct {
	ChannelID   string `json:"channel_id"`
	MinSeverity string `json:"min_severity"`
}

func (r routeChannelRequest) input() service.RouteChannelInput {
	return service.RouteChannelInput{
		ChannelID:   r.ChannelID,
		MinSeverity: model.Severity(strings.TrimSpace(r.MinSeverity)),
	}
}

func routeChannelInputs(items []routeChannelRequest) []service.RouteChannelInput {
	inputs := make([]service.RouteChannelInput, 0, len(items))
	for _, item := range items {
		inputs = append(inputs, item.input())
	}
	return inputs
}

func (h *Handlers) listRoutes(c *gin.Context) {
	routes, err := h.service.ListRoutes(c.Request.Context(), c.Query("application_id"))
	if err != nil {
		h.serviceError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": routes})
}

func (h *Handlers) getRoute(c *gin.Context) {
	route, err := h.service.GetRoute(c.Request.Context(), c.Param("id"))
	if err != nil {
		h.serviceError(c, err)
		return
	}
	c.JSON(http.StatusOK, route)
}

func (h *Handlers) createRoute(c *gin.Context) {
	var req struct {
		ApplicationID string                `json:"application_id"`
		Name          string                `json:"name"`
		Enabled       *bool                 `json:"enabled"`
		DeliveryMode  json.RawMessage       `json:"delivery_mode"`
		Channels      []routeChannelRequest `json:"channels"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		writeBindError(c, err)
		return
	}
	deliveryMode, err := parseOptionalDeliveryMode(req.DeliveryMode)
	if err != nil {
		badRequest(c, err.Error())
		return
	}
	input := service.RouteInput{
		ApplicationID: req.ApplicationID,
		Name:          req.Name,
		Enabled:       req.Enabled,
		Channels:      routeChannelInputs(req.Channels),
	}
	if deliveryMode != nil {
		input.DeliveryMode = *deliveryMode
	}
	created, err := h.service.CreateRoute(c.Request.Context(), input)
	if err != nil {
		h.serviceError(c, err)
		return
	}
	h.auditRoute(c, "create", created)
	c.Header("Location", "/api/v1/routes/"+created.ID)
	c.JSON(http.StatusCreated, created)
}

func (h *Handlers) updateRoute(c *gin.Context) {
	var req struct {
		Name         *string         `json:"name"`
		Enabled      *bool           `json:"enabled"`
		DeliveryMode json.RawMessage `json:"delivery_mode"`
		Channels     json.RawMessage `json:"channels"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		writeBindError(c, err)
		return
	}
	deliveryMode, err := parseOptionalDeliveryMode(req.DeliveryMode)
	if err != nil {
		badRequest(c, err.Error())
		return
	}
	patch := service.RoutePatch{Name: req.Name, Enabled: req.Enabled, DeliveryMode: deliveryMode}
	if len(req.Channels) > 0 {
		channels, err := decodeRouteChannels(req.Channels)
		if err != nil {
			badRequest(c, err.Error())
			return
		}
		inputs := routeChannelInputs(channels)
		patch.Channels = &inputs
	}
	updated, err := h.service.UpdateRoute(c.Request.Context(), c.Param("id"), patch)
	if err != nil {
		h.serviceError(c, err)
		return
	}
	h.auditRoute(c, "update", updated)
	c.JSON(http.StatusOK, updated)
}

func parseOptionalDeliveryMode(raw json.RawMessage) (*model.DeliveryMode, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil, nil
	}
	if bytes.Equal(trimmed, []byte("null")) {
		return nil, errors.New("delivery_mode must be broadcast or failover")
	}
	var value string
	if err := json.Unmarshal(trimmed, &value); err != nil {
		return nil, errors.New("delivery_mode must be broadcast or failover")
	}
	mode := model.DeliveryMode(strings.TrimSpace(value))
	if !mode.Valid() {
		return nil, errors.New("delivery_mode must be broadcast or failover")
	}
	return &mode, nil
}

func decodeRouteChannels(raw json.RawMessage) ([]routeChannelRequest, error) {
	trimmed := bytes.TrimSpace(raw)
	if bytes.Equal(trimmed, []byte("null")) {
		return nil, errors.New("channels must be an array")
	}
	decoder := json.NewDecoder(bytes.NewReader(trimmed))
	decoder.DisallowUnknownFields()
	var channels []routeChannelRequest
	if err := decoder.Decode(&channels); err != nil {
		return nil, errors.New("invalid channels: " + err.Error())
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return nil, errors.New("invalid channels: unexpected trailing JSON")
	}
	return channels, nil
}

func (h *Handlers) auditRoute(c *gin.Context, action string, route *model.SendRoute) {
	bindings := make([]string, 0, len(route.Channels))
	for _, binding := range route.Channels {
		bindings = append(bindings, binding.ChannelID+":"+string(binding.MinSeverity))
	}
	h.logger.Info("route audit",
		"action", action,
		"route_id", route.ID,
		"route_name", route.Name,
		"application_id", route.ApplicationID,
		"enabled", route.Enabled,
		"delivery_mode", route.DeliveryMode.Normalized(),
		"channel_count", len(route.Channels),
		"bindings", strings.Join(bindings, ","),
		"client_ip", c.ClientIP(),
		"request_id", requestIDFrom(c))
}
