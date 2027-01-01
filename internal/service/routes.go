package service

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"notify-hub/internal/model"
	"notify-hub/internal/store"
)

const (
	maxRouteNameRunes = 100
	maxRouteChannels  = 100
)

// RouteChannelInput describes one channel binding in an application route.
type RouteChannelInput struct {
	ChannelID   string
	MinSeverity model.Severity
}

// RouteInput describes a route creation request.
type RouteInput struct {
	ApplicationID string
	Name          string
	Enabled       *bool
	DeliveryMode  model.DeliveryMode
	Channels      []RouteChannelInput
}

// RoutePatch describes a partial route update. When Channels is non-nil it
// replaces all channel bindings.
type RoutePatch struct {
	Name         *string
	Enabled      *bool
	DeliveryMode *model.DeliveryMode
	Channels     *[]RouteChannelInput
}

// ListRoutes returns routes ordered by application and route name. An empty
// applicationID lists every application's routes.
func (s *Service) ListRoutes(ctx context.Context, applicationID string) ([]model.SendRoute, error) {
	items, err := s.store.ListRoutes(ctx, strings.TrimSpace(applicationID))
	if err != nil {
		return nil, fmt.Errorf("list routes: %w", err)
	}
	return items, nil
}

// GetRoute fetches one route.
func (s *Service) GetRoute(ctx context.Context, id string) (*model.SendRoute, error) {
	route, err := s.store.GetRoute(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return nil, ErrRouteNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get route: %w", err)
	}
	return route, nil
}

// CreateRoute creates an application-owned task route.
func (s *Service) CreateRoute(ctx context.Context, in RouteInput) (*model.SendRoute, error) {
	applicationID := strings.TrimSpace(in.ApplicationID)
	if applicationID == "" {
		return nil, fmt.Errorf("%w: application_id is required", ErrInvalidInput)
	}
	app, err := s.store.GetApplication(ctx, applicationID)
	if errors.Is(err, store.ErrNotFound) {
		return nil, fmt.Errorf("%w: application not found", ErrInvalidInput)
	}
	if err != nil {
		return nil, fmt.Errorf("find application: %w", err)
	}
	name, err := normalizeRouteName(in.Name)
	if err != nil {
		return nil, err
	}
	deliveryMode, err := normalizeRouteDeliveryMode(in.DeliveryMode, true)
	if err != nil {
		return nil, err
	}
	channels, err := s.normalizeRouteChannels(ctx, in.Channels, true)
	if err != nil {
		return nil, err
	}
	enabled := true
	if in.Enabled != nil {
		enabled = *in.Enabled
	}
	now := s.now().UTC()
	route := &model.SendRoute{
		ID:              newID(),
		ApplicationID:   app.ID,
		ApplicationName: app.Name,
		Name:            name,
		Enabled:         enabled,
		DeliveryMode:    deliveryMode,
		Channels:        channels,
		CreatedAt:       now,
		UpdatedAt:       now,
	}
	if err := s.store.CreateRoute(ctx, route); err != nil {
		return nil, err
	}
	reloaded, err := s.store.GetRoute(ctx, route.ID)
	if err != nil {
		return nil, fmt.Errorf("reload created route: %w", err)
	}
	return reloaded, nil
}

// UpdateRoute partially updates a route. Routes cannot be deleted.
func (s *Service) UpdateRoute(ctx context.Context, id string, patch RoutePatch) (*model.SendRoute, error) {
	if patch.Name == nil && patch.Enabled == nil && patch.DeliveryMode == nil && patch.Channels == nil {
		return nil, fmt.Errorf("%w: name, enabled, delivery_mode or channels is required", ErrInvalidInput)
	}
	if _, err := s.store.GetRoute(ctx, id); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, ErrRouteNotFound
		}
		return nil, fmt.Errorf("find route: %w", err)
	}
	var name *string
	if patch.Name != nil {
		normalized, err := normalizeRouteName(*patch.Name)
		if err != nil {
			return nil, err
		}
		name = &normalized
	}
	var deliveryMode *model.DeliveryMode
	if patch.DeliveryMode != nil {
		normalized, err := normalizeRouteDeliveryMode(*patch.DeliveryMode, false)
		if err != nil {
			return nil, err
		}
		deliveryMode = &normalized
	}
	var channels []model.RouteChannel
	replaceChannels := false
	if patch.Channels != nil {
		normalized, err := s.normalizeRouteChannels(ctx, *patch.Channels, false)
		if err != nil {
			return nil, err
		}
		channels = normalized
		replaceChannels = true
	}
	if err := s.store.UpdateRoutePartial(ctx, id, name, patch.Enabled, deliveryMode, channels, replaceChannels, s.now().UTC()); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, ErrRouteNotFound
		}
		return nil, err
	}
	reloaded, err := s.store.GetRoute(ctx, id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, ErrRouteNotFound
		}
		return nil, fmt.Errorf("reload updated route: %w", err)
	}
	return reloaded, nil
}

// ResolveSendRoute validates that a route ID is configured and belongs to the
// key's application. Disabled state is checked later so idempotent replays
// continue to work after a route is disabled.
func (s *Service) ResolveSendRoute(ctx context.Context, applicationID, routeID string) (*model.SendRoute, error) {
	routeID = strings.TrimSpace(routeID)
	if routeID == "" {
		return nil, fmt.Errorf("%w: send key is not bound to a route", ErrRouteNotConfigured)
	}
	route, err := s.store.GetRoute(ctx, routeID)
	if errors.Is(err, store.ErrNotFound) {
		return nil, fmt.Errorf("%w: route %q does not exist", ErrRouteUnavailable, routeID)
	}
	if err != nil {
		return nil, fmt.Errorf("find send route: %w", err)
	}
	if route.ApplicationID != strings.TrimSpace(applicationID) {
		return nil, fmt.Errorf("%w: route %q does not belong to application", ErrRouteUnavailable, routeID)
	}
	return route, nil
}

func normalizeRouteDeliveryMode(raw model.DeliveryMode, defaultBroadcast bool) (model.DeliveryMode, error) {
	mode := model.DeliveryMode(strings.TrimSpace(string(raw)))
	if mode == "" && defaultBroadcast {
		return model.DeliveryModeBroadcast, nil
	}
	if !mode.Valid() {
		return "", fmt.Errorf("%w: delivery_mode must be broadcast or failover", ErrInvalidInput)
	}
	return mode, nil
}

func normalizeRouteName(raw string) (string, error) {
	name := strings.TrimSpace(raw)
	if name == "" {
		return "", fmt.Errorf("%w: route name is required", ErrInvalidInput)
	}
	if utf8.RuneCountInString(name) > maxRouteNameRunes {
		return "", fmt.Errorf("%w: route name must be at most %d characters", ErrInvalidInput, maxRouteNameRunes)
	}
	return name, nil
}

func (s *Service) normalizeRouteChannels(ctx context.Context, raw []RouteChannelInput, defaultInfo bool) ([]model.RouteChannel, error) {
	if len(raw) == 0 {
		return nil, fmt.Errorf("%w: channels must contain at least one binding", ErrInvalidInput)
	}
	if len(raw) > maxRouteChannels {
		return nil, fmt.Errorf("%w: channels must contain at most %d bindings", ErrInvalidInput, maxRouteChannels)
	}
	seen := make(map[string]struct{}, len(raw))
	channels := make([]model.RouteChannel, 0, len(raw))
	for index, item := range raw {
		channelID := strings.TrimSpace(item.ChannelID)
		if channelID == "" {
			return nil, fmt.Errorf("%w: channel_id is required", ErrInvalidInput)
		}
		if _, ok := seen[channelID]; ok {
			return nil, fmt.Errorf("%w: duplicate channel_id %q", ErrInvalidInput, channelID)
		}
		seen[channelID] = struct{}{}
		minSeverity := model.Severity(strings.TrimSpace(string(item.MinSeverity)))
		if minSeverity == "" {
			if !defaultInfo {
				return nil, fmt.Errorf("%w: min_severity must be info, warning or critical", ErrInvalidInput)
			}
			minSeverity = model.SeverityInfo
		}
		if !minSeverity.Valid() {
			return nil, fmt.Errorf("%w: min_severity must be info, warning or critical", ErrInvalidInput)
		}
		target, err := s.store.GetChannel(ctx, channelID)
		if errors.Is(err, store.ErrNotFound) {
			return nil, fmt.Errorf("%w: channel %q not found", ErrChannelNotFound, channelID)
		}
		if err != nil {
			return nil, fmt.Errorf("find channel %q: %w", channelID, err)
		}
		channels = append(channels, model.RouteChannel{
			ChannelID:      target.ID,
			ChannelName:    target.Name,
			ChannelType:    target.Type,
			ChannelEnabled: target.Enabled,
			MinSeverity:    minSeverity,
			Position:       index + 1,
		})
	}
	return channels, nil
}
