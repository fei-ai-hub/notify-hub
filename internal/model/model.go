package model

import (
	"encoding/json"
	"time"
)

// ChannelType identifies a delivery channel implementation.
type ChannelType string

const (
	ChannelTypeWebhook      ChannelType = "webhook"
	ChannelTypeEmail        ChannelType = "email"
	ChannelTypeLog          ChannelType = "log"
	ChannelTypeIMPushBridge ChannelType = "im_push_bridge"
)

// Valid reports whether the channel type is supported.
func (t ChannelType) Valid() bool {
	switch t {
	case ChannelTypeWebhook, ChannelTypeEmail, ChannelTypeLog, ChannelTypeIMPushBridge:
		return true
	default:
		return false
	}
}

// Channel is a configured delivery target.
type Channel struct {
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Type      ChannelType     `json:"type"`
	Enabled   bool            `json:"enabled"`
	Config    json.RawMessage `json:"config"`
	CreatedAt time.Time       `json:"created_at"`
	UpdatedAt time.Time       `json:"updated_at"`
}

// Severity describes how important a notification is.
type Severity string

const (
	SeverityInfo     Severity = "info"
	SeverityWarning  Severity = "warning"
	SeverityCritical Severity = "critical"
)

// Valid reports whether the severity is supported.
func (s Severity) Valid() bool {
	switch s {
	case SeverityInfo, SeverityWarning, SeverityCritical:
		return true
	default:
		return false
	}
}

// NotificationStatus is the overall status of a notification.
type NotificationStatus string

const (
	StatusProcessing NotificationStatus = "processing"
	StatusSuccess    NotificationStatus = "success"
	StatusPartial    NotificationStatus = "partial"
	StatusFailed     NotificationStatus = "failed"
)

// Valid reports whether the notification status is known.
func (s NotificationStatus) Valid() bool {
	switch s {
	case StatusProcessing, StatusSuccess, StatusPartial, StatusFailed:
		return true
	default:
		return false
	}
}

// DeliveryStatus is the status of a single channel delivery attempt.
type DeliveryStatus string

const (
	DeliveryStatusPending DeliveryStatus = "pending"
	DeliveryStatusSuccess DeliveryStatus = "success"
	DeliveryStatusFailed  DeliveryStatus = "failed"
)

// Valid reports whether the delivery status is known.
func (s DeliveryStatus) Valid() bool {
	switch s {
	case DeliveryStatusPending, DeliveryStatusSuccess, DeliveryStatusFailed:
		return true
	default:
		return false
	}
}

// Application is a stable caller identity that owns one or more send keys.
type Application struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Enabled   bool      `json:"enabled"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// Notification is one notification submission and its delivery results.
type Notification struct {
	ID                     string             `json:"id"`
	Title                  string             `json:"title"`
	Content                string             `json:"content"`
	Severity               Severity           `json:"severity"`
	Metadata               json.RawMessage    `json:"metadata"`
	Status                 NotificationStatus `json:"status"`
	ApplicationID          string             `json:"application_id,omitempty"`
	ApplicationName        string             `json:"application_name,omitempty"`
	IdempotencyKey         string             `json:"-"`
	IdempotencyFingerprint string             `json:"-"`
	CreatedAt              time.Time          `json:"created_at"`
	FinishedAt             *time.Time         `json:"finished_at,omitempty"`
	Deliveries             []Delivery         `json:"deliveries,omitempty"`
}

// DeliveryAttempt records one outbound attempt for a delivery.
type DeliveryAttempt struct {
	Attempt    int            `json:"attempt"`
	Status     DeliveryStatus `json:"status"`
	Error      string         `json:"error,omitempty"`
	StartedAt  time.Time      `json:"started_at"`
	FinishedAt *time.Time     `json:"finished_at,omitempty"`
}

// Delivery records an attempt to deliver a notification to one channel.
type Delivery struct {
	ID             string            `json:"id"`
	NotificationID string            `json:"notification_id"`
	ChannelID      string            `json:"channel_id"`
	ChannelName    string            `json:"channel_name"`
	ChannelType    ChannelType       `json:"channel_type"`
	ChannelConfig  json.RawMessage   `json:"channel_config,omitempty"`
	Status         DeliveryStatus    `json:"status"`
	Error          string            `json:"error,omitempty"`
	CreatedAt      time.Time         `json:"created_at"`
	FinishedAt     *time.Time        `json:"finished_at,omitempty"`
	Attempts       []DeliveryAttempt `json:"attempts,omitempty"`
}

// Sender is a reusable outbound email sender configuration shared by multiple
// email channels. Its SMTP password is encrypted at rest.
type Sender struct {
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Config    json.RawMessage `json:"config"`
	CreatedAt time.Time       `json:"created_at"`
	UpdatedAt time.Time       `json:"updated_at"`
}

// SendKey is an API key managed through the admin UI/API that may only send
// notifications and query its available channels. Only the SHA-256 hash of the
// secret is persisted; KeyHint is a non-sensitive display fragment.
type SendKey struct {
	ID              string     `json:"id"`
	ApplicationID   string     `json:"application_id"`
	ApplicationName string     `json:"application_name,omitempty"`
	Name            string     `json:"name"`
	KeyHash         string     `json:"-"`
	KeyHint         string     `json:"key_hint"`
	AllowedChannels []string   `json:"allowed_channels"`
	ExpiresAt       *time.Time `json:"expires_at,omitempty"`
	LastUsedAt      *time.Time `json:"last_used_at"`
	UseCount        int64      `json:"use_count"`
	CreatedAt       time.Time  `json:"created_at"`
}

// AdminKey is an API key managed through the admin UI/API that grants full
// administrator API access. Only the SHA-256 hash of the secret is persisted.
type AdminKey struct {
	ID        string     `json:"id"`
	Name      string     `json:"name"`
	KeyHash   string     `json:"-"`
	KeyHint   string     `json:"key_hint"`
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
	CreatedAt time.Time  `json:"created_at"`
}

// User is the persisted Web UI administrator credential. The password hash is
// stored as bcrypt; the environment-provided password is only a bootstrap or
// reset secret.
type User struct {
	Username           string
	PasswordHash       []byte
	MustChangePassword bool
	BootstrapHash      string
	PasswordUpdatedAt  time.Time
	CreatedAt          time.Time
	UpdatedAt          time.Time
}

// NotificationFilter narrows notification list queries.
type NotificationFilter struct {
	Status         NotificationStatus
	Severity       Severity
	ApplicationID  string
	Keyword        string
	Channel        string
	DeliveryStatus DeliveryStatus
	From           *time.Time
	To             *time.Time
	Limit          int
	Offset         int
}
