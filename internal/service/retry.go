package service

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"sync"

	"notify-hub/internal/channel"
	"notify-hub/internal/metrics"
	"notify-hub/internal/model"
	"notify-hub/internal/store"
)

type retryItem struct {
	deliveryID   string
	channelType  model.ChannelType
	channel      *model.Channel
	resolveError error
}

// RetryNotification synchronously retries every failed delivery of a
// notification using current channel configuration.
func (s *Service) RetryNotification(ctx context.Context, id string) (*model.Notification, error) {
	s.retryMu.Lock()
	defer s.retryMu.Unlock()

	notification, err := s.store.GetNotification(ctx, id)
	if err != nil {
		return nil, err
	}
	if notification.Status == model.StatusProcessing {
		return nil, ErrNotificationProcessing
	}
	failover := notification.DeliveryMode.Normalized() == model.DeliveryModeFailover
	hasSuccess := false
	failedIndexes := make([]int, 0)
	for i := range notification.Deliveries {
		status := notification.Deliveries[i].Status
		if status == model.DeliveryStatusPending {
			return nil, ErrNotificationProcessing
		}
		if status == model.DeliveryStatusFailed {
			failedIndexes = append(failedIndexes, i)
		}
		if status == model.DeliveryStatusSuccess {
			hasSuccess = true
		}
	}
	if failover && hasSuccess {
		return nil, ErrNoFailedDeliveries
	}
	if len(failedIndexes) == 0 {
		return nil, ErrNoFailedDeliveries
	}
	if failover {
		sort.SliceStable(failedIndexes, func(i, j int) bool {
			left := notification.Deliveries[failedIndexes[i]]
			right := notification.Deliveries[failedIndexes[j]]
			if left.Position != right.Position {
				return left.Position < right.Position
			}
			return false
		})
	}

	baseCtx := context.WithoutCancel(ctx)
	dispatchCtx, cancel := context.WithTimeout(baseCtx, s.dispatchTimeout)
	defer cancel()

	items := make([]retryItem, 0, len(failedIndexes))
	for _, index := range failedIndexes {
		delivery := notification.Deliveries[index]
		item := retryItem{deliveryID: delivery.ID, channelType: delivery.ChannelType}
		targetChannel, err := s.store.GetChannel(baseCtx, delivery.ChannelID)
		switch {
		case errors.Is(err, store.ErrNotFound):
			item.resolveError = fmt.Errorf("%w: channel %q no longer exists", ErrChannelUnavailable, delivery.ChannelName)
		case err != nil:
			item.resolveError = fmt.Errorf("load channel %q: %w", delivery.ChannelName, err)
		case !targetChannel.Enabled:
			item.resolveError = fmt.Errorf("%w: channel %q is disabled", ErrChannelUnavailable, targetChannel.Name)
		default:
			resolved, resolveErr := s.resolveDeliveryConfigs(baseCtx, []model.Channel{*targetChannel})
			if resolveErr != nil {
				item.resolveError = resolveErr
			} else {
				item.channel = &resolved[0]
				item.channelType = resolved[0].Type
			}
		}
		items = append(items, item)
	}

	if failover {
		s.retryFailoverDeliveries(baseCtx, dispatchCtx, notification, items)
	} else {
		var wg sync.WaitGroup
		for i := range items {
			item := &items[i]
			if item.resolveError != nil {
				startedAt := s.now().UTC()
				finishedAt := s.now().UTC()
				errorMessage := truncate(item.resolveError.Error(), maxDeliveryErr)
				metrics.DeliveriesTotal.WithLabelValues(string(item.channelType), string(model.DeliveryStatusFailed)).Inc()
				if err := s.persistDeliveryResult(baseCtx, item.deliveryID, model.DeliveryStatusFailed, errorMessage, startedAt, finishedAt); err != nil {
					s.logger.Error("persist delivery result failed",
						"notification_id", notification.ID,
						"delivery_id", item.deliveryID,
						"error", err)
				}
				continue
			}

			wg.Add(1)
			go func(target *retryItem) {
				defer wg.Done()
				metrics.DeliveriesInFlight.Inc()
				defer metrics.DeliveriesInFlight.Dec()

				startedAt := s.now().UTC()
				var sendErr error
				select {
				case s.deliverySlots <- struct{}{}:
					if err := dispatchCtx.Err(); err != nil {
						sendErr = fmt.Errorf("delivery skipped: %w", err)
					} else {
						sendErr = s.channels.Send(dispatchCtx, target.channel, channel.Message{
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

				status := model.DeliveryStatusSuccess
				errorMessage := ""
				if sendErr != nil {
					status = model.DeliveryStatusFailed
					errorMessage = truncate(sendErr.Error(), maxDeliveryErr)
					s.logger.Warn("channel delivery failed",
						"notification_id", notification.ID,
						"channel", target.channel.Name,
						"error", sendErr)
				}
				finishedAt := s.now().UTC()
				metrics.DeliveriesTotal.WithLabelValues(string(target.channelType), string(status)).Inc()
				if err := s.persistDeliveryResult(baseCtx, target.deliveryID, status, errorMessage, startedAt, finishedAt); err != nil {
					s.logger.Error("persist delivery result failed",
						"notification_id", notification.ID,
						"delivery_id", target.deliveryID,
						"error", err)
				}
			}(item)
		}
		wg.Wait()
	}

	updated, err := s.store.GetNotification(baseCtx, id)
	if err != nil {
		return nil, fmt.Errorf("reload retried notification: %w", err)
	}
	finishedAt := s.now().UTC()
	status := deriveNotificationStatus(updated.Deliveries, notification.DeliveryMode)
	if err := s.store.UpdateNotificationResult(baseCtx, id, status, finishedAt); err != nil {
		return nil, fmt.Errorf("update notification after retry: %w", err)
	}
	metrics.NotificationRetriesTotal.WithLabelValues(string(status)).Inc()

	result, err := s.store.GetNotification(baseCtx, id)
	if err != nil {
		return nil, fmt.Errorf("reload retried notification: %w", err)
	}
	return result, nil
}

func (s *Service) retryFailoverDeliveries(baseCtx, dispatchCtx context.Context, notification *model.Notification, items []retryItem) {
	for i := range items {
		item := &items[i]
		if item.resolveError != nil {
			startedAt := s.now().UTC()
			finishedAt := s.now().UTC()
			errorMessage := truncate(item.resolveError.Error(), maxDeliveryErr)
			metrics.DeliveriesTotal.WithLabelValues(string(item.channelType), string(model.DeliveryStatusFailed)).Inc()
			if err := s.persistDeliveryResult(baseCtx, item.deliveryID, model.DeliveryStatusFailed, errorMessage, startedAt, finishedAt); err != nil {
				s.logger.Error("persist delivery result failed",
					"notification_id", notification.ID,
					"delivery_id", item.deliveryID,
					"error", err)
			}
			continue
		}
		if err := dispatchCtx.Err(); err != nil {
			startedAt := s.now().UTC()
			finishedAt := s.now().UTC()
			errorMessage := truncate(fmt.Sprintf("delivery timed out: %v", err), maxDeliveryErr)
			metrics.DeliveriesTotal.WithLabelValues(string(item.channelType), string(model.DeliveryStatusFailed)).Inc()
			if persistErr := s.persistDeliveryResult(baseCtx, item.deliveryID, model.DeliveryStatusFailed, errorMessage, startedAt, finishedAt); persistErr != nil {
				s.logger.Error("persist delivery result failed",
					"notification_id", notification.ID,
					"delivery_id", item.deliveryID,
					"error", persistErr)
			}
			return
		}

		startedAt := s.now().UTC()
		metrics.DeliveriesInFlight.Inc()
		var sendErr error
		select {
		case s.deliverySlots <- struct{}{}:
			if err := dispatchCtx.Err(); err != nil {
				sendErr = fmt.Errorf("delivery skipped: %w", err)
			} else {
				sendErr = s.channels.Send(dispatchCtx, item.channel, channel.Message{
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

		status := model.DeliveryStatusSuccess
		errorMessage := ""
		if sendErr != nil {
			status = model.DeliveryStatusFailed
			errorMessage = truncate(sendErr.Error(), maxDeliveryErr)
			s.logger.Warn("channel delivery failed",
				"notification_id", notification.ID,
				"channel", item.channel.Name,
				"error", sendErr)
		}
		finishedAt := s.now().UTC()
		metrics.DeliveriesTotal.WithLabelValues(string(item.channelType), string(status)).Inc()
		if err := s.persistDeliveryResult(baseCtx, item.deliveryID, status, errorMessage, startedAt, finishedAt); err != nil {
			s.logger.Error("persist delivery result failed",
				"notification_id", notification.ID,
				"delivery_id", item.deliveryID,
				"error", err)
		}
		if status == model.DeliveryStatusSuccess {
			return
		}
	}
}

func deriveNotificationStatus(deliveries []model.Delivery, mode model.DeliveryMode) model.NotificationStatus {
	successes, failures, pending, skipped := 0, 0, false, 0
	for _, delivery := range deliveries {
		switch delivery.Status {
		case model.DeliveryStatusSuccess:
			successes++
		case model.DeliveryStatusFailed:
			failures++
		case model.DeliveryStatusPending:
			pending = true
		case model.DeliveryStatusSkipped:
			skipped++
		}
	}
	if pending {
		return model.StatusProcessing
	}
	if mode.Normalized() == model.DeliveryModeFailover {
		if successes > 0 {
			return model.StatusSuccess
		}
		if failures > 0 {
			return model.StatusFailed
		}
		if skipped > 0 {
			return model.StatusSkipped
		}
		return model.StatusFailed
	}
	real := successes + failures
	if real == 0 {
		if skipped > 0 {
			return model.StatusSkipped
		}
		return model.StatusFailed
	}
	if failures == 0 {
		return model.StatusSuccess
	}
	if successes > 0 {
		return model.StatusPartial
	}
	return model.StatusFailed
}
