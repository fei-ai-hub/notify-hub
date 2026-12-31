package channel

import (
	"encoding/json"
	"fmt"
	"strings"

	"notify-hub/internal/model"
)

// RedactedValue replaces write-only secrets in API responses.
const RedactedValue = "***"

// RedactConfig returns a copy of a channel config with write-only fields masked.
// It is intentionally conservative: if a config cannot be decoded, it returns
// an empty object rather than risking a secret leak.
func RedactConfig(channelType model.ChannelType, raw json.RawMessage) json.RawMessage {
	if len(raw) == 0 {
		return json.RawMessage(`{}`)
	}

	switch channelType {
	case model.ChannelTypeEmail:
		obj, err := decodeConfigObject(raw)
		if err != nil {
			return json.RawMessage(`{}`)
		}
		if _, ok := obj["password"]; ok {
			obj["password"] = json.RawMessage(`"` + RedactedValue + `"`)
		}
		return marshalConfigObject(obj)

	case model.ChannelTypeWebhook:
		obj, err := decodeConfigObject(raw)
		if err != nil {
			return json.RawMessage(`{}`)
		}
		if rawHeaders, ok := obj["headers"]; ok {
			var headers map[string]string
			if err := json.Unmarshal(rawHeaders, &headers); err != nil {
				return json.RawMessage(`{}`)
			}
			for name := range headers {
				headers[name] = RedactedValue
			}
			encoded, err := json.Marshal(headers)
			if err != nil {
				return json.RawMessage(`{}`)
			}
			obj["headers"] = encoded
		}
		return marshalConfigObject(obj)

	case model.ChannelTypeLog:
		return append(json.RawMessage(nil), raw...)

	case model.ChannelTypeIMPushBridge:
		obj, err := decodeConfigObject(raw)
		if err != nil {
			return json.RawMessage(`{}`)
		}
		if _, ok := obj["secret"]; ok {
			obj["secret"] = json.RawMessage(`"` + RedactedValue + `"`)
		}
		return marshalConfigObject(obj)

	case model.ChannelTypeBark:
		obj, err := decodeConfigObject(raw)
		if err != nil {
			return json.RawMessage(`{}`)
		}
		if _, ok := obj["device_key"]; ok {
			obj["device_key"] = json.RawMessage(`"` + RedactedValue + `"`)
		}
		return marshalConfigObject(obj)

	case model.ChannelTypeQQBot:
		obj, err := decodeConfigObject(raw)
		if err != nil {
			return json.RawMessage(`{}`)
		}
		// Whitelist only the documented non-sensitive fields. This also keeps
		// snapshots safe if a legacy or manually edited config contains
		// unexpected credential-like keys.
		sanitized := make(map[string]json.RawMessage)
		for _, key := range []string{"account_id", "target_type", "target_id", "sandbox", "timeout_seconds"} {
			if value, ok := obj[key]; ok {
				sanitized[key] = value
			}
		}
		candidate := marshalConfigObject(sanitized)
		if normalized, err := NormalizeQQBotConfig(candidate); err == nil {
			return normalized
		}
		return candidate

	default:
		return json.RawMessage(`{}`)
	}
}

// MergeRedactedConfig applies a patch to an existing config while preserving
// write-only values that are omitted or sent back as RedactedValue.
func MergeRedactedConfig(channelType model.ChannelType, existing, patch json.RawMessage) (json.RawMessage, error) {
	switch channelType {
	case model.ChannelTypeEmail:
		oldObj, err := decodeConfigObject(existing)
		if err != nil {
			return nil, fmt.Errorf("invalid existing email config: %w", err)
		}
		newObj, err := decodeConfigObject(patch)
		if err != nil {
			return nil, fmt.Errorf("invalid email config: %w", err)
		}

		rawPassword, hasPassword := newObj["password"]
		if !hasPassword {
			if oldPassword, ok := oldObj["password"]; ok {
				newObj["password"] = oldPassword
			}
		} else if isRedacted(rawPassword) {
			oldPassword, ok := oldObj["password"]
			if !ok {
				return nil, fmt.Errorf("password is write-only and has no existing value")
			}
			newObj["password"] = oldPassword
		}
		return marshalConfigObject(newObj), nil

	case model.ChannelTypeWebhook:
		oldObj, err := decodeConfigObject(existing)
		if err != nil {
			return nil, fmt.Errorf("invalid existing webhook config: %w", err)
		}
		newObj, err := decodeConfigObject(patch)
		if err != nil {
			return nil, fmt.Errorf("invalid webhook config: %w", err)
		}

		var oldHeaders map[string]string
		if rawHeaders, ok := oldObj["headers"]; ok {
			if err := json.Unmarshal(rawHeaders, &oldHeaders); err != nil {
				return nil, fmt.Errorf("invalid existing webhook headers: %w", err)
			}
		}

		rawHeaders, hasHeaders := newObj["headers"]
		if !hasHeaders {
			if oldRawHeaders, ok := oldObj["headers"]; ok {
				newObj["headers"] = oldRawHeaders
			}
			return marshalConfigObject(newObj), nil
		}

		var newHeaders map[string]string
		if err := json.Unmarshal(rawHeaders, &newHeaders); err != nil {
			return nil, fmt.Errorf("invalid webhook headers: %w", err)
		}
		for name, value := range newHeaders {
			if value != RedactedValue {
				continue
			}
			oldValue, ok := oldHeaders[name]
			if !ok {
				return nil, fmt.Errorf("header %q is write-only and has no existing value", name)
			}
			newHeaders[name] = oldValue
		}
		encoded, err := json.Marshal(newHeaders)
		if err != nil {
			return nil, fmt.Errorf("encode webhook headers: %w", err)
		}
		newObj["headers"] = encoded
		return marshalConfigObject(newObj), nil

	case model.ChannelTypeLog:
		return append(json.RawMessage(nil), patch...), nil

	case model.ChannelTypeIMPushBridge:
		return mergeRedactedWriteOnly(existing, patch, "secret", "im_push_bridge")

	case model.ChannelTypeBark:
		return mergeRedactedWriteOnly(existing, patch, "device_key", "bark")

	case model.ChannelTypeQQBot:
		obj, err := decodeConfigObject(patch)
		if err != nil {
			return nil, fmt.Errorf("invalid qq_bot config: %w", err)
		}
		return marshalConfigObject(obj), nil

	default:
		return nil, fmt.Errorf("unsupported channel type %q", channelType)
	}
}

func mergeRedactedWriteOnly(existing, patch json.RawMessage, field, channelType string) (json.RawMessage, error) {
	oldObj, err := decodeConfigObject(existing)
	if err != nil {
		return nil, fmt.Errorf("invalid existing %s config: %w", channelType, err)
	}
	newObj, err := decodeConfigObject(patch)
	if err != nil {
		return nil, fmt.Errorf("invalid %s config: %w", channelType, err)
	}
	rawValue, hasValue := newObj[field]
	if !hasValue {
		if oldValue, ok := oldObj[field]; ok {
			newObj[field] = oldValue
		}
		return marshalConfigObject(newObj), nil
	}
	if isRedacted(rawValue) {
		oldValue, ok := oldObj[field]
		if !ok {
			return nil, fmt.Errorf("%s is write-only and has no existing value", field)
		}
		newObj[field] = oldValue
	}
	return marshalConfigObject(newObj), nil
}

func decodeConfigObject(raw json.RawMessage) (map[string]json.RawMessage, error) {
	if len(raw) == 0 {
		return nil, fmt.Errorf("config is empty")
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil {
		return nil, err
	}
	if obj == nil {
		return nil, fmt.Errorf("config must be a JSON object")
	}
	return obj, nil
}

func marshalConfigObject(obj map[string]json.RawMessage) json.RawMessage {
	encoded, err := json.Marshal(obj)
	if err != nil {
		return json.RawMessage(`{}`)
	}
	return encoded
}

func isRedacted(raw json.RawMessage) bool {
	return strings.TrimSpace(string(raw)) == `"`+RedactedValue+`"`
}
