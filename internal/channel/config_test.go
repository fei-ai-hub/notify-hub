package channel

import (
	"encoding/json"
	"testing"

	"notify-hub/internal/model"
)

func TestValidateConfigRejectsUnknownAndTrailingFields(t *testing.T) {
	tests := []struct {
		name        string
		channelType model.ChannelType
		raw         string
	}{
		{
			name:        "webhook unknown field",
			channelType: model.ChannelTypeWebhook,
			raw:         `{"url":"https://example.com","timeout":5}`,
		},
		{
			name:        "email misspelled password",
			channelType: model.ChannelTypeEmail,
			raw:         `{"host":"smtp.example.com","from":"a@example.com","to":["b@example.com"],"passowrd":"secret"}`,
		},
		{
			name:        "log unknown field",
			channelType: model.ChannelTypeLog,
			raw:         `{"level":"info","unknown":true}`,
		},
		{
			name:        "im_push_bridge unknown field",
			channelType: model.ChannelTypeIMPushBridge,
			raw:         `{"url":"https://example.com/send","secret":"0123456789abcdef","unknown":true}`,
		},
		{
			name:        "bark unknown field",
			channelType: model.ChannelTypeBark,
			raw:         `{"url":"https://bark.example.com","device_key":"example-key","unknown":true}`,
		},
		{
			name:        "trailing JSON value",
			channelType: model.ChannelTypeLog,
			raw:         `{"level":"info"} {}`,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if err := ValidateConfig(test.channelType, json.RawMessage(test.raw)); err == nil {
				t.Fatal("ValidateConfig() error = nil, want error")
			}
		})
	}
}
