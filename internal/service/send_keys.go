package service

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"notify-hub/internal/model"
	"notify-hub/internal/store"
)

const (
	sendKeyPrefix       = "nh_send_"
	apiKeyRandomBytes   = 32
	maxSendKeyNameRunes = 100
)

// SendKeyInput describes a new managed send API key.
type SendKeyInput struct {
	ApplicationID string
	RouteID       string
	Name          string
	ExpiresAt     *time.Time
}

// ListSendKeys returns all managed send API keys without their secrets.
func (s *Service) ListSendKeys(ctx context.Context) ([]model.SendKey, error) {
	return s.store.ListSendKeys(ctx)
}

// CreateSendKey generates a new send-only API key bound to an application
// task route. The plaintext key is returned once and only its SHA-256 hash is
// persisted.
func (s *Service) CreateSendKey(ctx context.Context, in SendKeyInput) (*model.SendKey, string, error) {
	applicationID := strings.TrimSpace(in.ApplicationID)
	if applicationID == "" {
		return nil, "", fmt.Errorf("%w: application_id is required", ErrInvalidInput)
	}
	app, err := s.store.GetApplication(ctx, applicationID)
	if errors.Is(err, store.ErrNotFound) {
		return nil, "", fmt.Errorf("%w: application not found", ErrInvalidInput)
	}
	if err != nil {
		return nil, "", fmt.Errorf("find application: %w", err)
	}
	if !app.Enabled {
		return nil, "", fmt.Errorf("%w: application is disabled", ErrInvalidInput)
	}
	route, err := s.routeForApplication(ctx, app.ID, in.RouteID)
	if err != nil {
		return nil, "", err
	}
	name := strings.TrimSpace(in.Name)
	if name == "" {
		return nil, "", fmt.Errorf("%w: send key name is required", ErrInvalidInput)
	}
	if utf8.RuneCountInString(name) > maxSendKeyNameRunes {
		return nil, "", fmt.Errorf("%w: send key name must be at most %d characters", ErrInvalidInput, maxSendKeyNameRunes)
	}
	now := s.now().UTC()
	expiresAt, err := normalizeKeyExpiry(in.ExpiresAt, now)
	if err != nil {
		return nil, "", err
	}
	plaintext, err := generateAPIKey(sendKeyPrefix)
	if err != nil {
		return nil, "", fmt.Errorf("generate send key: %w", err)
	}
	sum := sha256.Sum256([]byte(plaintext))
	key := &model.SendKey{
		ID:              newID(),
		ApplicationID:   app.ID,
		ApplicationName: app.Name,
		RouteID:         route.ID,
		RouteName:       route.Name,
		Name:            name,
		KeyHash:         hex.EncodeToString(sum[:]),
		KeyHint:         sendKeyPrefix + "…" + plaintext[len(plaintext)-4:],
		ExpiresAt:       expiresAt,
		CreatedAt:       now,
	}
	if err := s.store.CreateSendKey(ctx, key); err != nil {
		return nil, "", err
	}
	return key, plaintext, nil
}

// PatchSendKey binds or changes the task route of an existing send key.
func (s *Service) PatchSendKey(ctx context.Context, id, routeID string) (*model.SendKey, error) {
	key, err := s.store.GetSendKeyByID(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return nil, ErrSendKeyNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("find send key: %w", err)
	}
	route, err := s.routeForApplication(ctx, key.ApplicationID, routeID)
	if err != nil {
		return nil, err
	}
	if err := s.store.UpdateSendKeyRoute(ctx, key.ID, route.ID); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, ErrSendKeyNotFound
		}
		return nil, fmt.Errorf("update send key route: %w", err)
	}
	key.RouteID = route.ID
	key.RouteName = route.Name
	return key, nil
}

func (s *Service) routeForApplication(ctx context.Context, applicationID, routeID string) (*model.SendRoute, error) {
	routeID = strings.TrimSpace(routeID)
	if routeID == "" {
		return nil, fmt.Errorf("%w: route_id is required", ErrInvalidInput)
	}
	route, err := s.store.GetRoute(ctx, routeID)
	if errors.Is(err, store.ErrNotFound) {
		return nil, fmt.Errorf("%w: route not found", ErrInvalidInput)
	}
	if err != nil {
		return nil, fmt.Errorf("find route: %w", err)
	}
	if route.ApplicationID != applicationID {
		return nil, fmt.Errorf("%w: route does not belong to application", ErrInvalidInput)
	}
	return route, nil
}

// GetSendKeyByID returns a managed send key by ID without exposing its hash.
func (s *Service) GetSendKeyByID(ctx context.Context, id string) (*model.SendKey, error) {
	key, err := s.store.GetSendKeyByID(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return nil, ErrSendKeyNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("find send key: %w", err)
	}
	return key, nil
}

// DeleteSendKey revokes a managed send API key immediately.
func (s *Service) DeleteSendKey(ctx context.Context, id string) error {
	if err := s.store.DeleteSendKey(ctx, id); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return ErrSendKeyNotFound
		}
		return fmt.Errorf("delete send key %q: %w", id, err)
	}
	return nil
}

// FindSendKeyByHash looks up a managed send key by the SHA-256 hash of a
// presented credential.
func (s *Service) FindSendKeyByHash(ctx context.Context, hash string) (*model.SendKey, error) {
	key, err := s.store.GetSendKeyByHash(ctx, hash)
	if errors.Is(err, store.ErrNotFound) {
		return nil, ErrSendKeyNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("find send key: %w", err)
	}
	if keyExpired(key.ExpiresAt, s.now()) {
		return nil, ErrSendKeyNotFound
	}
	if err := s.store.TouchSendKeyUsage(ctx, key.ID, s.now().UTC()); err != nil {
		s.logger.Warn("record send key usage failed", "send_key_id", key.ID, "error", err)
	}
	return key, nil
}

// SendKeyContext is the self-service view of a send key, its application,
// bound route, and enabled route channels.
type SendKeyContext struct {
	KeyID           string
	KeyName         string
	KeyHint         string
	ExpiresAt       *time.Time
	ApplicationID   string
	ApplicationName string
	RouteID         string
	RouteName       string
	RouteEnabled    bool
	DeliveryMode    model.DeliveryMode
	Channels        []model.RouteChannel
}

// GetSendKeyContext resolves the key's application and route metadata for the
// send-key self-query endpoint. A valid key always resolves successfully; an
// unbound, unavailable, or disabled route is reported with RouteEnabled=false
// and an empty channel list.
func (s *Service) GetSendKeyContext(ctx context.Context, key *model.SendKey) (*SendKeyContext, error) {
	if key == nil {
		return nil, fmt.Errorf("%w: send key is required", ErrInvalidInput)
	}
	result := &SendKeyContext{
		KeyID:           key.ID,
		KeyName:         key.Name,
		KeyHint:         key.KeyHint,
		ExpiresAt:       key.ExpiresAt,
		ApplicationID:   key.ApplicationID,
		ApplicationName: key.ApplicationName,
		RouteID:         key.RouteID,
		Channels:        []model.RouteChannel{},
	}
	route, err := s.ResolveSendRoute(ctx, key.ApplicationID, key.RouteID)
	if errors.Is(err, ErrRouteNotConfigured) || errors.Is(err, ErrRouteUnavailable) {
		return result, nil
	}
	if err != nil {
		return nil, err
	}
	result.RouteID = route.ID
	result.RouteName = route.Name
	result.RouteEnabled = route.Enabled
	result.DeliveryMode = route.DeliveryMode.Normalized()
	if !route.Enabled {
		return result, nil
	}
	for _, binding := range route.Channels {
		if binding.ChannelName == "" || binding.ChannelType == "" || !binding.ChannelEnabled {
			continue
		}
		result.Channels = append(result.Channels, binding)
	}
	return result, nil
}

func generateAPIKey(prefix string) (string, error) {
	buf := make([]byte, apiKeyRandomBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return prefix + base64.RawURLEncoding.EncodeToString(buf), nil
}
