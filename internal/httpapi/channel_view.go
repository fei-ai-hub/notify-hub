package httpapi

import (
	"encoding/json"
	"time"

	"notify-hub/internal/channel"
	"notify-hub/internal/model"
)

type channelView struct {
	ID        string            `json:"id"`
	Name      string            `json:"name"`
	Type      model.ChannelType `json:"type"`
	Enabled   bool              `json:"enabled"`
	Config    json.RawMessage   `json:"config"`
	CreatedAt time.Time         `json:"created_at"`
	UpdatedAt time.Time         `json:"updated_at"`
}

func newChannelView(value *model.Channel) channelView {
	return channelView{
		ID:        value.ID,
		Name:      value.Name,
		Type:      value.Type,
		Enabled:   value.Enabled,
		Config:    channel.RedactConfig(value.Type, value.Config),
		CreatedAt: value.CreatedAt,
		UpdatedAt: value.UpdatedAt,
	}
}

func newChannelViews(values []model.Channel) []channelView {
	views := make([]channelView, 0, len(values))
	for i := range values {
		views = append(views, newChannelView(&values[i]))
	}
	return views
}
