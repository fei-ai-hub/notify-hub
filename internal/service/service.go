package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"notify-hub/internal/channel"
	"notify-hub/internal/metrics"
	"notify-hub/internal/model"
	"notify-hub/internal/store"
)

var (
	// ErrInvalidInput marks request validation failures.
	ErrInvalidInput = errors.New("invalid input")
	// ErrChannelNotFound marks an unknown channel target.
	ErrChannelNotFound = errors.New("channel not found")
	// ErrChannelUnavailable marks a channel that is disabled.
	ErrChannelUnavailable = errors.New("channel unavailable")
	// ErrIdempotencyConflict marks a key that was reused with a different payload.
	ErrIdempotencyConflict = errors.New("idempotency key was already used for a different request")
	// ErrChannelForbidden marks a channel that the caller's scope may not use.
	ErrChannelForbidden = errors.New("channel is not allowed for this API key")
	// ErrSenderNotFound marks an unknown reusable email sender.
	ErrSenderNotFound = errors.New("sender not found")
	// ErrSenderInUse marks a sender still referenced by one or more channels.
	ErrSenderInUse = errors.New("sender is in use")
	// ErrSendKeyNotFound marks an unknown managed send API key.
	ErrSendKeyNotFound = errors.New("send key not found")
	// ErrAdminKeyNotFound marks an unknown managed administrator API key.
	ErrAdminKeyNotFound = errors.New("admin key not found")
	// ErrApplicationNotFound marks an unknown application.
	ErrApplicationNotFound = errors.New("application not found")
	// ErrNotificationProcessing marks a notification that cannot be retried yet.
	ErrNotificationProcessing = errors.New("notification is still processing")
	// ErrNoFailedDeliveries marks a notification without failed deliveries.
	ErrNoFailedDeliveries = errors.New("no failed deliveries")
)

const (
	maxTitleRunes        = 200
	maxContentRunes      = 100_000
	maxTargets           = 100
	maxDeliveryErr       = 1000
	maxIdempotencyKeyLen = 200

	defaultMaxConcurrentDeliveries = 64
)

// Service implements notification and channel use cases.
type Service struct {
	store           store.Store
	channels        *channel.Registry
	logger          *slog.Logger
	dispatchTimeout time.Duration
	deliverySlots   chan struct{}
	retryMu         sync.Mutex
	now             func() time.Time
}

// New creates a Service. maxConcurrentDeliveries bounds outbound channel calls
// across all in-flight notifications; zero selects the default.
func New(st store.Store, channels *channel.Registry, logger *slog.Logger, dispatchTimeout time.Duration, maxConcurrentDeliveries int) *Service {
	if logger == nil {
		logger = slog.Default()
	}
	if dispatchTimeout <= 0 {
		dispatchTimeout = 15 * time.Second
	}
	if maxConcurrentDeliveries <= 0 {
		maxConcurrentDeliveries = defaultMaxConcurrentDeliveries
	}
	return &Service{
		store:           st,
		channels:        channels,
		logger:          logger,
		dispatchTimeout: dispatchTimeout,
		deliverySlots:   make(chan struct{}, maxConcurrentDeliveries),
		now:             time.Now,
	}
}

// SendInput is a validated notification submission.
type SendInput struct {
	Title          string
	Content        string
	Severity       model.Severity
	Metadata       json.RawMessage
	Channels       []string
	IdempotencyKey string
	// AllowedChannels optionally restricts which channel IDs or names the
	// caller may target. It is used to scope send-only API keys.
	AllowedChannels []string
	// ApplicationID attributes the notification to a caller application. It is
	// set for send-key requests and empty for admin or session requests.
	ApplicationID string
}

// Send persists a notification, delivers it to the selected channels and returns the final record.
func (s *Service) Send(ctx context.Context, in SendInput) (*model.Notification, error) {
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
	if len(in.Channels) == 0 {
		return nil, fmt.Errorf("%w: channels is required and must contain at least one channel", ErrInvalidInput)
	}
	if len(in.Channels) > maxTargets {
		return nil, fmt.Errorf("%w: at most %d channels can be targeted", ErrInvalidInput, maxTargets)
	}

	idempotencyKey := strings.TrimSpace(in.IdempotencyKey)
	if utf8.RuneCountInString(idempotencyKey) > maxIdempotencyKeyLen {
		return nil, fmt.Errorf("%w: idempotency key must be at most %d characters", ErrInvalidInput, maxIdempotencyKeyLen)
	}

	severity := in.Severity
	if severity == "" {
		severity = model.SeverityInfo
	}
	if !severity.Valid() {
		return nil, fmt.Errorf("%w: severity must be info, warning or critical", ErrInvalidInput)
	}

	metadata, err := normalizeMetadata(in.Metadata)
	if err != nil {
		return nil, err
	}

	var fingerprint string
	if idempotencyKey != "" {
		fingerprint = idempotencyFingerprint(title, in.Content, severity, metadata, in.Channels)
		existing, err := s.store.GetNotificationByIdempotencyKey(ctx, in.ApplicationID, idempotencyKey)
		if err == nil {
			return replayExisting(existing, fingerprint, in.AllowedChannels)
		}
		if !errors.Is(err, store.ErrNotFound) {
			return nil, fmt.Errorf("lookup idempotency key: %w", err)
		}
	}

	channels, err := s.resolveChannels(ctx, in.Channels, in.AllowedChannels)
	if err != nil {
		return nil, err
	}
	channels, err = s.resolveDeliveryConfigs(ctx, channels)
	if err != nil {
		return nil, err
	}

	now := s.now().UTC()
	notification := &model.Notification{
		ID:                     newID(),
		Title:                  title,
		Content:                in.Content,
		Severity:               severity,
		Metadata:               metadata,
		Status:                 model.StatusProcessing,
		ApplicationID:          in.ApplicationID,
		IdempotencyKey:         idempotencyKey,
		IdempotencyFingerprint: fingerprint,
		CreatedAt:              now,
	}
	deliveries := make([]model.Delivery, len(channels))
	for i, target := range channels {
		deliveries[i] = model.Delivery{
			ID:             newID(),
			NotificationID: notification.ID,
			ChannelID:      target.ID,
			ChannelName:    target.Name,
			ChannelType:    target.Type,
			ChannelConfig:  channel.RedactConfig(target.Type, target.Config),
			Status:         model.DeliveryStatusPending,
			CreatedAt:      now,
		}
	}

	if err := s.store.CreateNotification(ctx, notification, deliveries); err != nil {
		if idempotencyKey != "" {
			if existing, lookupErr := s.store.GetNotificationByIdempotencyKey(context.WithoutCancel(ctx), in.ApplicationID, idempotencyKey); lookupErr == nil {
				return replayExisting(existing, fingerprint, in.AllowedChannels)
			}
		}
		return nil, fmt.Errorf("persist notification: %w", err)
	}

	s.dispatch(ctx, notification, channels, deliveries)

	persistCtx := context.WithoutCancel(ctx)
	updated, err := s.store.GetNotification(persistCtx, notification.ID)
	if err != nil {
		s.logger.Error("reload notification failed",
			"notification_id", notification.ID, "error", err)
		notification.Deliveries = deliveries
		return notification, nil
	}
	return updated, nil
}

func (s *Service) dispatch(ctx context.Context, notification *model.Notification, channels []model.Channel, deliveries []model.Delivery) {
	baseCtx := context.WithoutCancel(ctx)
	dispatchCtx, cancel := context.WithTimeout(baseCtx, s.dispatchTimeout)
	defer cancel()

	var successes atomic.Int32
	var wg sync.WaitGroup

	for i := range channels {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			metrics.DeliveriesInFlight.Inc()
			defer metrics.DeliveriesInFlight.Dec()

			target := channels[index]
			delivery := &deliveries[index]
			startedAt := s.now().UTC()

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

			status := model.DeliveryStatusSuccess
			errorMessage := ""
			if sendErr != nil {
				status = model.DeliveryStatusFailed
				errorMessage = truncate(sendErr.Error(), maxDeliveryErr)
				s.logger.Warn("channel delivery failed",
					"notification_id", notification.ID,
					"channel", target.Name,
					"error", sendErr)
			}

			finishedAt := s.now().UTC()
			delivery.Status = status
			delivery.Error = errorMessage
			delivery.FinishedAt = &finishedAt
			metrics.DeliveriesTotal.WithLabelValues(string(target.Type), string(status)).Inc()

			if err := s.persistDeliveryResult(baseCtx, delivery.ID, status, errorMessage, startedAt, finishedAt); err != nil {
				s.logger.Error("persist delivery result failed",
					"notification_id", notification.ID,
					"delivery_id", delivery.ID,
					"error", err)
			}
			if sendErr == nil {
				successes.Add(1)
			}
		}(i)
	}
	wg.Wait()

	status := model.StatusPartial
	switch int(successes.Load()) {
	case len(channels):
		status = model.StatusSuccess
	case 0:
		status = model.StatusFailed
	}
	finishedAt := s.now().UTC()
	notification.Status = status
	notification.FinishedAt = &finishedAt
	metrics.NotificationsTotal.WithLabelValues(string(status)).Inc()

	if err := s.store.UpdateNotificationResult(baseCtx, notification.ID, status, finishedAt); err != nil {
		s.logger.Error("persist notification result failed",
			"notification_id", notification.ID, "error", err)
	}
}

func (s *Service) persistDeliveryResult(ctx context.Context, deliveryID string, status model.DeliveryStatus, errorMessage string, startedAt, finishedAt time.Time) error {
	const attempts = 3
	const backoff = 25 * time.Millisecond

	var err error
	for attempt := 1; attempt <= attempts; attempt++ {
		err = s.store.RecordDeliveryAttempt(ctx, deliveryID, status, errorMessage, startedAt, finishedAt)
		if err == nil {
			return nil
		}
		if attempt == attempts {
			break
		}
		timer := time.NewTimer(time.Duration(attempt) * backoff)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
	return err
}

// RecoverInterrupted finalizes notifications left in processing state and
// repairs notifications that still have pending deliveries after a previous
// process exited. It returns the number of notifications reconciled.
func (s *Service) RecoverInterrupted(ctx context.Context) (int, error) {
	return s.store.RecoverInterrupted(ctx, s.now().UTC())
}

// PurgeExpired deletes notifications older than retention and returns how many
// records were removed. A non-positive retention disables cleanup.
func (s *Service) PurgeExpired(ctx context.Context, retention time.Duration) (int64, error) {
	if retention <= 0 {
		return 0, nil
	}
	return s.store.PurgeNotificationsBefore(ctx, s.now().UTC().Add(-retention))
}

// ListNotifications returns notifications and the total count.
func (s *Service) ListNotifications(ctx context.Context, filter model.NotificationFilter) ([]model.Notification, int, error) {
	return s.store.ListNotifications(ctx, filter)
}

// ExportNotifications returns all matching notifications with deliveries and attempts.
func (s *Service) ExportNotifications(ctx context.Context, filter model.NotificationFilter) ([]model.Notification, error) {
	return s.store.ExportNotifications(ctx, filter)
}

// StreamExportNotifications yields matching notifications one at a time.
func (s *Service) StreamExportNotifications(ctx context.Context, filter model.NotificationFilter, yield func(*model.Notification) error) error {
	return s.store.StreamExportNotifications(ctx, filter, yield)
}

// DeleteNotification removes a notification and its deliveries/attempts.
// Deleting while the initial send or a manual retry is still in flight is
// rejected so outbound deliveries cannot continue against a deleted record or
// race with a newly released idempotency key.
func (s *Service) DeleteNotification(ctx context.Context, id string) error {
	s.retryMu.Lock()
	defer s.retryMu.Unlock()

	notification, err := s.store.GetNotification(ctx, id)
	if err != nil {
		return err
	}
	if notification.Status == model.StatusProcessing {
		return ErrNotificationProcessing
	}
	for i := range notification.Deliveries {
		if notification.Deliveries[i].Status == model.DeliveryStatusPending {
			return ErrNotificationProcessing
		}
	}
	return s.store.DeleteNotification(ctx, id)
}

// Ready reports whether the backing store is reachable.
func (s *Service) Ready(ctx context.Context) error {
	return s.store.Ping(ctx)
}

// GetNotification returns one notification with deliveries.
func (s *Service) GetNotification(ctx context.Context, id string) (*model.Notification, error) {
	return s.store.GetNotification(ctx, id)
}

// resolveDeliveryConfigs combines email channel targets with their shared
// sender configuration before delivery. Redacted snapshots are built from the
// resolved config after this step, so recipients and sender details remain
// traceable while the SMTP password is masked.
func (s *Service) resolveDeliveryConfigs(ctx context.Context, channels []model.Channel) ([]model.Channel, error) {
	resolved := make([]model.Channel, len(channels))
	copy(resolved, channels)
	senderCache := make(map[string]*model.Sender)
	for i := range resolved {
		if resolved[i].Type != model.ChannelTypeEmail {
			continue
		}
		senderID, err := channel.EmailSenderID(resolved[i].Config)
		if err != nil {
			return nil, fmt.Errorf("%w: channel %q: %v", ErrChannelUnavailable, resolved[i].Name, err)
		}
		sender, ok := senderCache[senderID]
		if !ok {
			sender, err = s.store.GetSender(ctx, senderID)
			if err != nil {
				if errors.Is(err, store.ErrNotFound) {
					return nil, fmt.Errorf("%w: email sender %q for channel %q not found", ErrChannelUnavailable, senderID, resolved[i].Name)
				}
				return nil, fmt.Errorf("load email sender %q: %w", senderID, err)
			}
			senderCache[senderID] = sender
		}
		runtimeConfig, err := channel.BuildEmailRuntimeConfig(resolved[i].Config, sender.Config)
		if err != nil {
			return nil, fmt.Errorf("%w: channel %q: %v", ErrChannelUnavailable, resolved[i].Name, err)
		}
		resolved[i].Config = runtimeConfig
	}
	return resolved, nil
}

func (s *Service) resolveChannels(ctx context.Context, targets, allowed []string) ([]model.Channel, error) {
	allowedSet := buildAllowedChannelSet(allowed)
	checkAllowed := func(target *model.Channel) error {
		if channelAllowed(target, allowedSet) {
			return nil
		}
		return fmt.Errorf("%w: %q", ErrChannelForbidden, target.Name)
	}

	seen := make(map[string]struct{}, len(targets))
	channels := make([]model.Channel, 0, len(targets))
	for _, rawTarget := range targets {
		target := strings.TrimSpace(rawTarget)
		if target == "" {
			return nil, fmt.Errorf("%w: channel target must not be empty", ErrInvalidInput)
		}

		found, err := s.store.GetChannel(ctx, target)
		if errors.Is(err, store.ErrNotFound) {
			found, err = s.store.GetChannelByName(ctx, target)
		}
		if err != nil {
			if errors.Is(err, store.ErrNotFound) {
				return nil, fmt.Errorf("%w: %q", ErrChannelNotFound, target)
			}
			return nil, fmt.Errorf("get channel %q: %w", target, err)
		}
		if !found.Enabled {
			return nil, fmt.Errorf("%w: %q is disabled", ErrChannelUnavailable, found.Name)
		}
		if err := checkAllowed(found); err != nil {
			return nil, err
		}
		if _, ok := seen[found.ID]; ok {
			continue
		}
		seen[found.ID] = struct{}{}
		channels = append(channels, *found)
	}
	if len(channels) == 0 {
		return nil, fmt.Errorf("%w: no channels selected", ErrInvalidInput)
	}
	return channels, nil
}

func buildAllowedChannelSet(allowed []string) map[string]struct{} {
	allowedSet := make(map[string]struct{}, len(allowed))
	for _, raw := range allowed {
		value := strings.TrimSpace(raw)
		if value != "" {
			allowedSet[value] = struct{}{}
		}
	}
	return allowedSet
}

func channelAllowed(target *model.Channel, allowedSet map[string]struct{}) bool {
	if len(allowedSet) == 0 {
		return true
	}
	if _, ok := allowedSet[target.ID]; ok {
		return true
	}
	_, ok := allowedSet[target.Name]
	return ok
}

func normalizeMetadata(raw json.RawMessage) (json.RawMessage, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return json.RawMessage(`{}`), nil
	}

	var object map[string]any
	if err := json.Unmarshal(trimmed, &object); err != nil {
		return nil, fmt.Errorf("%w: metadata must be a JSON object", ErrInvalidInput)
	}

	var compact bytes.Buffer
	if err := json.Compact(&compact, trimmed); err != nil {
		return nil, fmt.Errorf("%w: metadata must be valid JSON", ErrInvalidInput)
	}
	if compact.Len() > 64*1024 {
		return nil, fmt.Errorf("%w: metadata must be at most 64KB", ErrInvalidInput)
	}
	return json.RawMessage(compact.Bytes()), nil
}

// idempotencyFingerprint identifies the request payload behind an
// Idempotency-Key. Channel targets are normalized so that retries with the
// same targets in a different order still replay, while a genuinely different
// payload returns a conflict instead of silently returning the first result.
func idempotencyFingerprint(title, content string, severity model.Severity, metadata json.RawMessage, targets []string) string {
	normalized := make([]string, 0, len(targets))
	seen := make(map[string]struct{}, len(targets))
	for _, raw := range targets {
		target := strings.TrimSpace(raw)
		if _, ok := seen[target]; ok {
			continue
		}
		seen[target] = struct{}{}
		normalized = append(normalized, target)
	}
	sort.Strings(normalized)

	encoded, err := json.Marshal(struct {
		Title    string          `json:"title"`
		Content  string          `json:"content"`
		Severity model.Severity  `json:"severity"`
		Metadata json.RawMessage `json:"metadata"`
		Targets  []string        `json:"targets"`
	}{title, content, severity, metadata, normalized})
	if err != nil {
		// The inputs are already valid JSON values, so this should never fail.
		// Fall back to a value that can never match a stored fingerprint.
		return "unfingerprintable"
	}
	sum := sha256.Sum256(encoded)
	return hex.EncodeToString(sum[:])
}

func replayExisting(existing *model.Notification, fingerprint string, allowedChannels []string) (*model.Notification, error) {
	// Rows created before payload fingerprints were introduced have no value;
	// they keep the historical "return the first notification" behavior.
	if existing.IdempotencyFingerprint != "" && existing.IdempotencyFingerprint != fingerprint {
		return nil, ErrIdempotencyConflict
	}
	if err := authorizeReplayChannels(existing, allowedChannels); err != nil {
		return nil, err
	}
	return existing, nil
}

// authorizeReplayChannels prevents a restricted send key from replaying an
// existing notification that was created for channels outside its allowlist.
// Without this check the idempotency lookup (which intentionally happens
// before resolving targets) would bypass per-key channel authorization.
func authorizeReplayChannels(existing *model.Notification, allowedChannels []string) error {
	allowedSet := buildAllowedChannelSet(allowedChannels)
	if len(allowedSet) == 0 {
		return nil
	}
	for _, delivery := range existing.Deliveries {
		if _, ok := allowedSet[delivery.ChannelID]; ok {
			continue
		}
		if _, ok := allowedSet[delivery.ChannelName]; ok {
			continue
		}
		return fmt.Errorf("%w: %q", ErrChannelForbidden, delivery.ChannelName)
	}
	return nil
}

func newID() string {
	id, err := uuid.NewV7()
	if err != nil {
		return uuid.NewString()
	}
	return id.String()
}

func truncate(value string, max int) string {
	if utf8.RuneCountInString(value) <= max {
		return value
	}
	runes := []rune(value)
	return string(runes[:max]) + "..."
}
