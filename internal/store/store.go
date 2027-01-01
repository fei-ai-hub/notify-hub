package store

import (
	"context"
	"errors"
	"time"

	"notify-hub/internal/model"
)

var (
	// ErrNotFound is returned when a record does not exist.
	ErrNotFound = errors.New("store: not found")
	// ErrConflict is returned when a unique constraint is violated.
	ErrConflict = errors.New("store: conflict")
)

// Store persists channels, notifications and delivery results.
type Store interface {
	Close() error
	Ping(ctx context.Context) error

	CreateChannel(ctx context.Context, channel *model.Channel) error
	GetChannel(ctx context.Context, id string) (*model.Channel, error)
	GetChannelByName(ctx context.Context, name string) (*model.Channel, error)
	ListChannels(ctx context.Context) ([]model.Channel, error)
	UpdateChannel(ctx context.Context, channel *model.Channel) error
	ChannelHasActiveNotifications(ctx context.Context, channelID string) (bool, error)
	DeleteChannel(ctx context.Context, id string) error

	CreateSender(ctx context.Context, sender *model.Sender) error
	GetSender(ctx context.Context, id string) (*model.Sender, error)
	ListSenders(ctx context.Context) ([]model.Sender, error)
	UpdateSender(ctx context.Context, sender *model.Sender) error
	DeleteSender(ctx context.Context, id string) error

	CreateQQBotAccount(ctx context.Context, account *model.QQBotAccount) error
	GetQQBotAccount(ctx context.Context, id string) (*model.QQBotAccount, error)
	ListQQBotAccounts(ctx context.Context) ([]model.QQBotAccount, error)
	UpdateQQBotAccount(ctx context.Context, account *model.QQBotAccount) error
	DeleteQQBotAccount(ctx context.Context, id string) error
	ListQQBotPendingDeleteKeys(ctx context.Context) ([]string, error)
	ReplaceQQBotPendingDeleteKeys(ctx context.Context, keys []string) error

	CreateApplication(ctx context.Context, app *model.Application) error
	GetApplication(ctx context.Context, id string) (*model.Application, error)
	ListApplications(ctx context.Context) ([]model.Application, error)
	UpdateApplication(ctx context.Context, app *model.Application) error

	CreateSendKey(ctx context.Context, key *model.SendKey) error
	GetSendKeyByHash(ctx context.Context, hash string) (*model.SendKey, error)
	GetSendKeyByID(ctx context.Context, id string) (*model.SendKey, error)
	ListSendKeys(ctx context.Context) ([]model.SendKey, error)
	UpdateSendKeyRoute(ctx context.Context, id, routeID string) error
	TouchSendKeyUsage(ctx context.Context, id string, usedAt time.Time) error
	DeleteSendKey(ctx context.Context, id string) error

	CreateRoute(ctx context.Context, route *model.SendRoute) error
	GetRoute(ctx context.Context, id string) (*model.SendRoute, error)
	ListRoutes(ctx context.Context, applicationID string) ([]model.SendRoute, error)
	UpdateRoute(ctx context.Context, route *model.SendRoute, replaceChannels bool) error
	UpdateRoutePartial(ctx context.Context, id string, name *string, enabled *bool, deliveryMode *model.DeliveryMode, channels []model.RouteChannel, replaceChannels bool, updatedAt time.Time) error
	RouteChannelInUse(ctx context.Context, channelID string) (bool, error)

	CreateAdminKey(ctx context.Context, key *model.AdminKey) error
	GetAdminKeyByHash(ctx context.Context, hash string) (*model.AdminKey, error)
	ListAdminKeys(ctx context.Context) ([]model.AdminKey, error)
	DeleteAdminKey(ctx context.Context, id string) error

	CreateNotification(ctx context.Context, notification *model.Notification, deliveries []model.Delivery) error
	GetNotification(ctx context.Context, id string) (*model.Notification, error)
	GetNotificationByIdempotencyKey(ctx context.Context, scope model.IdempotencyScope, key string) (*model.Notification, error)
	ListNotifications(ctx context.Context, filter model.NotificationFilter) ([]model.Notification, int, error)
	ExportNotifications(ctx context.Context, filter model.NotificationFilter) ([]model.Notification, error)
	StreamExportNotifications(ctx context.Context, filter model.NotificationFilter, yield func(*model.Notification) error) error
	DeleteNotification(ctx context.Context, id string) error
	RecordDeliveryAttempt(ctx context.Context, deliveryID string, status model.DeliveryStatus, errMessage string, startedAt, finishedAt time.Time) error
	MarkDeliverySkipped(ctx context.Context, deliveryID, reason string, finishedAt time.Time) error
	UpdateNotificationResult(ctx context.Context, id string, status model.NotificationStatus, finishedAt time.Time) error
	RecoverInterrupted(ctx context.Context, finishedAt time.Time) (int, error)
	PurgeNotificationsBefore(ctx context.Context, cutoff time.Time) (int64, error)

	GetUser(ctx context.Context) (*model.User, error)
	SaveUser(ctx context.Context, user *model.User) error
}
