package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"notify-hub/internal/channel"
	"notify-hub/internal/metrics"
	"notify-hub/internal/model"
	"notify-hub/internal/store"
)

// RouteSendInput is a notification submission authenticated with a send key.
// Targets are derived exclusively from the key's bound route.
type RouteSendInput struct {
	Title          string
	Content        string
	Severity       model.Severity
	Metadata       json.RawMessage
	IdempotencyKey string
	RouteID        string
	ApplicationID  string
}

// SendViaRoute persists and delivers a notification according to the key's
// task route. Channels below threshold, disabled, or unavailable are recorded
// as skipped deliveries without outbound attempts.
func (s *Service) SendViaRoute(ctx context.Context, in RouteSendInput) (*model.Notification, error) {
	route, err := s.ResolveSendRoute(ctx, in.ApplicationID, in.RouteID)
	if err != nil {
		return nil, err
	}

	title := strings.TrimSpace(in.Title)
	if title == "" {
		return nil, fmt.Errorf("%w: title is required", ErrInvalidInput)
	}
	if utf8.RuneCountInString(title) > maxTitleRunes {
		return nil, fmt.Errorf("%w: title must be at most %d characters", ErrInvalidInput, maxTitleRunes)
	}
	if strings.TrimSpace(in.Content) == "" {
		return nil, fmt.Errorf("%w: content is required", ErrInvalidInput)
	}
	if utf8.RuneCountInString(in.Content) > maxContentRunes {
		return nil, fmt.Errorf("%w: content must be at most %d characters", ErrInvalidInput, maxContentRunes)
	}
	severity := in.Severity
	if severity == "" {
		return nil, fmt.Errorf("%w: severity is required (info, warning or critical)", ErrInvalidInput)
	}
	if !severity.Valid() {
		return nil, fmt.Errorf("%w: severity must be info, warning or critical", ErrInvalidInput)
	}
	idempotencyKey := strings.TrimSpace(in.IdempotencyKey)
	if utf8.RuneCountInString(idempotencyKey) > maxIdempotencyKeyLen {
		return nil, fmt.Errorf("%w: idempotency key must be at most %d characters", ErrInvalidInput, maxIdempotencyKeyLen)
	}
	metadata, err := normalizeMetadata(in.Metadata)
	if err != nil {
		return nil, err
	}

	scope := model.IdempotencyScope{RouteID: route.ID}
	var fingerprint string
	if idempotencyKey != "" {
		fingerprint = routeIdempotencyFingerprint(title, in.Content, severity, metadata)
		existing, err := s.store.GetNotificationByIdempotencyKey(ctx, scope, idempotencyKey)
		if err == nil {
			return replayExisting(existing, fingerprint)
		}
		if !errors.Is(err, store.ErrNotFound) {
			return nil, fmt.Errorf("lookup idempotency key: %w", err)
		}
	}

	if !route.Enabled {
		return nil, ErrRouteDisabled
	}

	now := s.now().UTC()
	notification := &model.Notification{
		ID:                     newID(),
		Title:                  title,
		Content:                in.Content,
		Severity:               severity,
		Metadata:               metadata,
		Status:                 model.StatusProcessing,
		DeliveryMode:           route.DeliveryMode.Normalized(),
		ApplicationID:          route.ApplicationID,
		ApplicationName:        route.ApplicationName,
		RouteID:                route.ID,
		RouteName:              route.Name,
		IdempotencyKey:         idempotencyKey,
		IdempotencyFingerprint: fingerprint,
		CreatedAt:              now,
	}

	deliveries := make([]model.Delivery, 0, len(route.Channels))
	realChannels := make([]model.Channel, 0, len(route.Channels))
	realDeliveries := make([]model.Delivery, 0, len(route.Channels))
	realIndexes := make([]int, 0, len(route.Channels))

	for index, binding := range route.Channels {
		delivery := model.Delivery{
			ID:             newID(),
			NotificationID: notification.ID,
			ChannelID:      binding.ChannelID,
			ChannelName:    binding.ChannelName,
			ChannelType:    binding.ChannelType,
			ChannelConfig:  json.RawMessage(`{}`),
			Position:       index + 1,
			CreatedAt:      now,
		}
		if delivery.ChannelName == "" {
			delivery.ChannelName = binding.ChannelID
		}

		if binding.ChannelName == "" || binding.ChannelType == "" {
			skipped := finishSkippedDelivery(delivery, model.SkipReasonChannelUnavailable, now)
			deliveries = append(deliveries, skipped)
			continue
		}
		target, err := s.store.GetChannel(ctx, binding.ChannelID)
		if errors.Is(err, store.ErrNotFound) {
			skipped := finishSkippedDelivery(delivery, model.SkipReasonChannelUnavailable, now)
			deliveries = append(deliveries, skipped)
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("load route channel %q: %w", binding.ChannelID, err)
		}
		delivery.ChannelName = target.Name
		delivery.ChannelType = target.Type
		delivery.ChannelConfig = channel.RedactConfig(target.Type, target.Config)

		if !target.Enabled {
			skipped := finishSkippedDelivery(delivery, model.SkipReasonChannelDisabled, now)
			deliveries = append(deliveries, skipped)
			continue
		}
		if !severity.Meets(binding.MinSeverity) {
			skipped := finishSkippedDelivery(delivery, model.SkipReasonSeverityBelowMinimum, now)
			deliveries = append(deliveries, skipped)
			continue
		}

		resolved, err := s.resolveDeliveryConfigs(ctx, []model.Channel{*target})
		if err != nil {
			if errors.Is(err, ErrChannelUnavailable) {
				skipped := finishSkippedDelivery(delivery, model.SkipReasonChannelUnavailable, now)
				deliveries = append(deliveries, skipped)
				continue
			}
			return nil, fmt.Errorf("resolve route channel %q config: %w", target.Name, err)
		}
		realTarget := resolved[0]
		delivery.ChannelConfig = channel.RedactConfig(realTarget.Type, realTarget.Config)
		delivery.Status = model.DeliveryStatusPending

		responseIndex := len(deliveries)
		deliveries = append(deliveries, delivery)
		realChannels = append(realChannels, realTarget)
		realDeliveries = append(realDeliveries, delivery)
		realIndexes = append(realIndexes, responseIndex)
	}

	allSkipped := len(realChannels) == 0
	if allSkipped {
		finishedAt := now
		notification.Status = model.StatusSkipped
		notification.FinishedAt = &finishedAt
	}
	if err := s.store.CreateNotification(ctx, notification, deliveries); err != nil {
		if idempotencyKey != "" {
			if existing, lookupErr := s.store.GetNotificationByIdempotencyKey(context.WithoutCancel(ctx), scope, idempotencyKey); lookupErr == nil {
				return replayExisting(existing, fingerprint)
			}
		}
		return nil, fmt.Errorf("persist notification: %w", err)
	}

	for _, delivery := range deliveries {
		if delivery.Status == model.DeliveryStatusSkipped {
			metrics.DeliveriesSkippedTotal.WithLabelValues(string(delivery.ChannelType), delivery.SkipReason).Inc()
		}
	}

	if allSkipped {
		metrics.NotificationsTotal.WithLabelValues(string(model.StatusSkipped)).Inc()
		return s.reloadRouteNotification(context.WithoutCancel(ctx), notification, deliveries)
	}

	if notification.DeliveryMode == model.DeliveryModeFailover {
		s.dispatchFailover(ctx, notification, realChannels, realDeliveries)
	} else {
		s.dispatch(ctx, notification, realChannels, realDeliveries)
	}
	for i, responseIndex := range realIndexes {
		deliveries[responseIndex] = realDeliveries[i]
	}
	return s.reloadRouteNotification(context.WithoutCancel(ctx), notification, deliveries)
}

func (s *Service) persistFailoverSkipped(ctx context.Context, delivery *model.Delivery, reason string, finishedAt time.Time) {
	delivery.Status = model.DeliveryStatusSkipped
	delivery.SkipReason = reason
	delivery.Error = ""
	delivery.FinishedAt = &finishedAt
	metrics.DeliveriesSkippedTotal.WithLabelValues(string(delivery.ChannelType), reason).Inc()
	if err := s.store.MarkDeliverySkipped(ctx, delivery.ID, reason, finishedAt); err != nil {
		s.logger.Error("persist skipped delivery failed",
			"notification_id", delivery.NotificationID,
			"delivery_id", delivery.ID,
			"error", err)
	}
}

// dispatchFailover attempts eligible route channels in order and stops at the
// first successful delivery. The remaining deliveries are recorded as skipped
// without attempting outbound calls.
func (s *Service) dispatchFailover(ctx context.Context, notification *model.Notification, channels []model.Channel, deliveries []model.Delivery) {
	baseCtx := context.WithoutCancel(ctx)
	dispatchCtx, cancel := context.WithTimeout(baseCtx, s.dispatchTimeout)
	defer cancel()

	failedAny := false
	succeeded := false
	for i := range channels {
		if err := dispatchCtx.Err(); err != nil {
			now := s.now().UTC()
			if !failedAny {
				delivery := &deliveries[i]
				startedAt := now
				finishedAt := now
				errorMessage := truncate(fmt.Sprintf("delivery timed out: %v", err), maxDeliveryErr)
				delivery.Status = model.DeliveryStatusFailed
				delivery.Error = errorMessage
				delivery.FinishedAt = &finishedAt
				metrics.DeliveriesTotal.WithLabelValues(string(channels[i].Type), string(model.DeliveryStatusFailed)).Inc()
				if persistErr := s.persistDeliveryResult(baseCtx, delivery.ID, model.DeliveryStatusFailed, errorMessage, startedAt, finishedAt); persistErr != nil {
					s.logger.Error("persist delivery result failed",
						"notification_id", notification.ID,
						"delivery_id", delivery.ID,
						"error", persistErr)
				}
				failedAny = true
				for j := i + 1; j < len(deliveries); j++ {
					s.persistFailoverSkipped(baseCtx, &deliveries[j], model.SkipReasonDispatchTimeout, now)
				}
			} else {
				for j := i; j < len(deliveries); j++ {
					s.persistFailoverSkipped(baseCtx, &deliveries[j], model.SkipReasonDispatchTimeout, now)
				}
			}
			break
		}

		target := channels[i]
		delivery := &deliveries[i]
		startedAt := s.now().UTC()
		metrics.DeliveriesInFlight.Inc()
		var sendErr error
		select {
		case s.deliverySlots <- struct{}{}:
			if err := dispatchCtx.Err(); err != nil {
				sendErr = fmt.Errorf("delivery skipped: %w", err)
			} else {
				sendErr = s.channels.Send(dispatchCtx, &target, channel.Message{
					NotificationID: notification.ID,
					Title:          notification.Title,
					Content:        notification.Content,
					Severity:       notification.Severity,
					Metadata:       notification.Metadata,
					SentAt:         notification.CreatedAt,
				})
			}
			<-s.deliverySlots
		case <-dispatchCtx.Done():
			sendErr = fmt.Errorf("delivery skipped: %w", dispatchCtx.Err())
		}
		metrics.DeliveriesInFlight.Dec()

		finishedAt := s.now().UTC()
		if sendErr == nil {
			delivery.Status = model.DeliveryStatusSuccess
			delivery.Error = ""
			delivery.FinishedAt = &finishedAt
			metrics.DeliveriesTotal.WithLabelValues(string(target.Type), string(model.DeliveryStatusSuccess)).Inc()
			if err := s.persistDeliveryResult(baseCtx, delivery.ID, model.DeliveryStatusSuccess, "", startedAt, finishedAt); err != nil {
				s.logger.Error("persist delivery result failed",
					"notification_id", notification.ID,
					"delivery_id", delivery.ID,
					"error", err)
			}
			succeeded = true
			for j := i + 1; j < len(deliveries); j++ {
				s.persistFailoverSkipped(baseCtx, &deliveries[j], model.SkipReasonPreviousChannelSucceeded, finishedAt)
			}
			break
		}

		failedAny = true
		errorMessage := truncate(sendErr.Error(), maxDeliveryErr)
		delivery.Status = model.DeliveryStatusFailed
		delivery.Error = errorMessage
		delivery.FinishedAt = &finishedAt
		metrics.DeliveriesTotal.WithLabelValues(string(target.Type), string(model.DeliveryStatusFailed)).Inc()
		s.logger.Warn("channel delivery failed",
			"notification_id", notification.ID,
			"channel", target.Name,
			"error", sendErr)
		if err := s.persistDeliveryResult(baseCtx, delivery.ID, model.DeliveryStatusFailed, errorMessage, startedAt, finishedAt); err != nil {
			s.logger.Error("persist delivery result failed",
				"notification_id", notification.ID,
				"delivery_id", delivery.ID,
				"error", err)
		}
		if dispatchCtx.Err() != nil {
			for j := i + 1; j < len(deliveries); j++ {
				s.persistFailoverSkipped(baseCtx, &deliveries[j], model.SkipReasonDispatchTimeout, finishedAt)
			}
			break
		}
	}

	status := model.StatusFailed
	if succeeded {
		status = model.StatusSuccess
	} else if !failedAny {
		status = model.StatusSkipped
	}
	finishedAt := s.now().UTC()
	notification.Status = status
	notification.FinishedAt = &finishedAt
	metrics.NotificationsTotal.WithLabelValues(string(status)).Inc()
	if err := s.store.UpdateNotificationResult(baseCtx, notification.ID, status, finishedAt); err != nil {
		s.logger.Error("persist notification result failed",
			"notification_id", notification.ID,
			"error", err)
	}
}

func (s *Service) reloadRouteNotification(ctx context.Context, notification *model.Notification, deliveries []model.Delivery) (*model.Notification, error) {
	updated, err := s.store.GetNotification(ctx, notification.ID)
	if err != nil {
		s.logger.Error("reload notification failed",
			"notification_id", notification.ID, "error", err)
		notification.Deliveries = deliveries
		return notification, nil
	}
	return updated, nil
}

func finishSkippedDelivery(delivery model.Delivery, reason string, finishedAt time.Time) model.Delivery {
	delivery.Status = model.DeliveryStatusSkipped
	delivery.SkipReason = reason
	delivery.FinishedAt = &finishedAt
	return delivery
}

func routeIdempotencyFingerprint(title, content string, severity model.Severity, metadata json.RawMessage) string {
	encoded, err := json.Marshal(struct {
		Title    string          `json:"title"`
		Content  string          `json:"content"`
		Severity model.Severity  `json:"severity"`
		Metadata json.RawMessage `json:"metadata"`
	}{title, content, severity, metadata})
	if err != nil {
		return "unfingerprintable"
	}
	sum := sha256.Sum256(encoded)
	return hex.EncodeToString(sum[:])
}
