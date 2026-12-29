package channel

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	defaultBarkTimeoutSeconds = 10
	defaultBarkGroup          = "notify-hub"
	defaultBarkLevel          = "active"
	maxBarkTimeoutSeconds     = 120
	maxBarkDeviceKeyChars     = 256
	maxBarkGroupChars         = 256
	maxBarkErrorSnippetBytes  = 512
	maxBarkResponseBytes      = 4096
)

type barkConfig struct {
	URL            string `json:"url"`
	DeviceKey      string `json:"device_key"`
	Group          string `json:"group"`
	Level          string `json:"level"`
	TimeoutSeconds int    `json:"timeout_seconds"`

	endpoint string
	hostname string
}

func isValidBarkLevel(level string) bool {
	switch level {
	case "active", "passive", "timeSensitive", "critical":
		return true
	default:
		return false
	}
}

func parseBarkConfig(raw json.RawMessage) (barkConfig, error) {
	var cfg barkConfig
	if err := decodeConfig(raw, &cfg); err != nil {
		return barkConfig{}, fmt.Errorf("invalid bark config: %w", err)
	}

	rawURL := strings.TrimSpace(cfg.URL)
	if rawURL == "" {
		return barkConfig{}, fmt.Errorf("bark config: url is required")
	}
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return barkConfig{}, fmt.Errorf("bark config: invalid url: %w", err)
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "http" && scheme != "https" {
		return barkConfig{}, fmt.Errorf("bark config: url scheme must be http or https")
	}
	if parsed.Host == "" || parsed.Hostname() == "" {
		return barkConfig{}, fmt.Errorf("bark config: url host is required")
	}
	if parsed.User != nil {
		return barkConfig{}, fmt.Errorf("bark config: url must not contain credentials; configure device_key instead")
	}
	if parsed.RawQuery != "" || parsed.ForceQuery || parsed.Fragment != "" {
		return barkConfig{}, fmt.Errorf("bark config: url must not contain query or fragment")
	}
	if parsed.Path != "" && parsed.Path != "/" && parsed.Path != "/push" {
		return barkConfig{}, fmt.Errorf("bark config: url path must be empty, / or /push")
	}
	cfg.endpoint = (&url.URL{Scheme: scheme, Host: parsed.Host, Path: "/push"}).String()
	cfg.hostname = parsed.Hostname()

	cfg.DeviceKey = strings.TrimSpace(cfg.DeviceKey)
	if cfg.DeviceKey == "" {
		return barkConfig{}, fmt.Errorf("bark config: device_key is required")
	}
	if utf8.RuneCountInString(cfg.DeviceKey) > maxBarkDeviceKeyChars {
		return barkConfig{}, fmt.Errorf("bark config: device_key must be at most %d characters", maxBarkDeviceKeyChars)
	}
	if strings.IndexFunc(cfg.DeviceKey, unicode.IsControl) >= 0 {
		return barkConfig{}, fmt.Errorf("bark config: device_key must not contain control characters")
	}

	cfg.Group = strings.TrimSpace(cfg.Group)
	if cfg.Group == "" {
		cfg.Group = defaultBarkGroup
	}
	if utf8.RuneCountInString(cfg.Group) > maxBarkGroupChars {
		return barkConfig{}, fmt.Errorf("bark config: group must be at most %d characters", maxBarkGroupChars)
	}
	if strings.IndexFunc(cfg.Group, unicode.IsControl) >= 0 {
		return barkConfig{}, fmt.Errorf("bark config: group must not contain control characters")
	}

	cfg.Level = strings.TrimSpace(cfg.Level)
	if cfg.Level == "" {
		cfg.Level = defaultBarkLevel
	}
	if !isValidBarkLevel(cfg.Level) {
		return barkConfig{}, fmt.Errorf("bark config: level must be one of active, passive, timeSensitive, critical")
	}

	if cfg.TimeoutSeconds == 0 {
		cfg.TimeoutSeconds = defaultBarkTimeoutSeconds
	}
	if cfg.TimeoutSeconds < 1 || cfg.TimeoutSeconds > maxBarkTimeoutSeconds {
		return barkConfig{}, fmt.Errorf("bark config: timeout_seconds must be between 1 and %d", maxBarkTimeoutSeconds)
	}
	return cfg, nil
}

type barkPayload struct {
	DeviceKey string `json:"device_key"`
	Title     string `json:"title"`
	Body      string `json:"body"`
	Group     string `json:"group"`
	Level     string `json:"level"`
}

// BarkSender posts notifications to a self-hosted Bark server's /push API.
type BarkSender struct {
	policy    *webhookHostPolicy
	once      sync.Once
	transport *http.Transport
}

func (s *BarkSender) client(timeout time.Duration) *http.Client {
	s.once.Do(func() {
		s.transport = &http.Transport{
			// The SSRF policy must see the real target, so outbound traffic
			// does not inherit process-wide HTTP proxy settings.
			Proxy:                 nil,
			DialContext:           s.policy.dialContext,
			ForceAttemptHTTP2:     true,
			MaxIdleConns:          32,
			MaxIdleConnsPerHost:   4,
			IdleConnTimeout:       90 * time.Second,
			TLSHandshakeTimeout:   10 * time.Second,
			ExpectContinueTimeout: time.Second,
		}
	})
	return &http.Client{Timeout: timeout, Transport: s.transport}
}

func redactBarkError(value, deviceKey string) string {
	message := strings.TrimSpace(value)
	if deviceKey != "" {
		message = strings.ReplaceAll(message, deviceKey, RedactedValue)
	}
	return message
}

// Send implements Sender.
func (s *BarkSender) Send(ctx context.Context, raw json.RawMessage, msg Message) error {
	cfg, err := parseBarkConfig(raw)
	if err != nil {
		return err
	}
	if err := s.policy.validateHost(cfg.hostname); err != nil {
		return fmt.Errorf("bark config: %w", err)
	}

	body, err := json.Marshal(barkPayload{
		DeviceKey: cfg.DeviceKey,
		Title:     msg.Title,
		Body:      msg.Content,
		Group:     cfg.Group,
		Level:     cfg.Level,
	})
	if err != nil {
		return fmt.Errorf("encode bark payload: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, cfg.endpoint, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("build bark request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "notify-hub")

	client := s.client(time.Duration(cfg.TimeoutSeconds) * time.Second)
	client.CheckRedirect = func(_ *http.Request, _ []*http.Request) error {
		return fmt.Errorf("bark redirects are disabled")
	}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("call bark: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		detail, _ := io.ReadAll(io.LimitReader(resp.Body, maxBarkErrorSnippetBytes))
		message := redactBarkError(string(detail), cfg.DeviceKey)
		if message == "" {
			return fmt.Errorf("bark returned HTTP %d", resp.StatusCode)
		}
		return fmt.Errorf("bark returned HTTP %d: %s", resp.StatusCode, message)
	}

	responseBody, _ := io.ReadAll(io.LimitReader(resp.Body, maxBarkResponseBytes))
	if len(bytes.TrimSpace(responseBody)) > 0 {
		var result struct {
			Code    *int   `json:"code"`
			Message string `json:"message"`
		}
		if err := json.Unmarshal(responseBody, &result); err == nil && result.Code != nil && *result.Code != http.StatusOK {
			message := redactBarkError(result.Message, cfg.DeviceKey)
			if message == "" {
				return fmt.Errorf("bark returned code %d", *result.Code)
			}
			return fmt.Errorf("bark returned code %d: %s", *result.Code, message)
		}
	}
	return nil
}
