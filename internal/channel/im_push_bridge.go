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
	"unicode/utf16"
	"unicode/utf8"

	"golang.org/x/net/http/httpguts"
)

const (
	defaultIMPushBridgeTimeoutSeconds = 10
	maxIMPushBridgeTimeoutSeconds     = 120
	minIMPushBridgeSecretChars        = 16
	maxIMPushBridgeSecretBytes        = 4096
	maxIMPushBridgeTextChars          = 4000
	maxIMPushBridgeTargetChars        = 256
	maxIMPushBridgeErrorSnippetBytes  = 512
	maxIMPushBridgeResponseBytes      = 4096
)

type imPushBridgeConfig struct {
	URL            string `json:"url"`
	Secret         string `json:"secret"`
	TimeoutSeconds int    `json:"timeout_seconds"`
	Alias          string `json:"alias"`
	Target         string `json:"target"`
	Bot            string `json:"bot"`

	hostname string
}

func parseIMPushBridgeConfig(raw json.RawMessage) (imPushBridgeConfig, error) {
	var cfg imPushBridgeConfig
	if err := decodeConfig(raw, &cfg); err != nil {
		return imPushBridgeConfig{}, fmt.Errorf("invalid im_push_bridge config: %w", err)
	}

	cfg.URL = strings.TrimSpace(cfg.URL)
	if cfg.URL == "" {
		return imPushBridgeConfig{}, fmt.Errorf("im_push_bridge config: url is required")
	}
	parsed, err := url.Parse(cfg.URL)
	if err != nil {
		return imPushBridgeConfig{}, fmt.Errorf("im_push_bridge config: invalid url: %w", err)
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return imPushBridgeConfig{}, fmt.Errorf("im_push_bridge config: url scheme must be http or https")
	}
	if parsed.Host == "" {
		return imPushBridgeConfig{}, fmt.Errorf("im_push_bridge config: url host is required")
	}
	if parsed.User != nil {
		return imPushBridgeConfig{}, fmt.Errorf("im_push_bridge config: url must not contain credentials; configure secret instead")
	}
	hostname := parsed.Hostname()
	if hostname == "" {
		return imPushBridgeConfig{}, fmt.Errorf("im_push_bridge config: url host is required")
	}
	cfg.hostname = hostname

	if strings.TrimSpace(cfg.Secret) == "" {
		return imPushBridgeConfig{}, fmt.Errorf("im_push_bridge config: secret is required")
	}
	if cfg.Secret != strings.TrimSpace(cfg.Secret) {
		return imPushBridgeConfig{}, fmt.Errorf("im_push_bridge config: secret must not have leading or trailing whitespace")
	}
	if utf16Length(cfg.Secret) < minIMPushBridgeSecretChars {
		return imPushBridgeConfig{}, fmt.Errorf("im_push_bridge config: secret must be at least %d characters", minIMPushBridgeSecretChars)
	}
	if len(cfg.Secret) > maxIMPushBridgeSecretBytes {
		return imPushBridgeConfig{}, fmt.Errorf("im_push_bridge config: secret must be at most %d bytes", maxIMPushBridgeSecretBytes)
	}
	if !httpguts.ValidHeaderFieldValue(cfg.Secret) {
		return imPushBridgeConfig{}, fmt.Errorf("im_push_bridge config: secret contains invalid header characters")
	}

	if cfg.TimeoutSeconds == 0 {
		cfg.TimeoutSeconds = defaultIMPushBridgeTimeoutSeconds
	}
	if cfg.TimeoutSeconds < 1 || cfg.TimeoutSeconds > maxIMPushBridgeTimeoutSeconds {
		return imPushBridgeConfig{}, fmt.Errorf("im_push_bridge config: timeout_seconds must be between 1 and %d", maxIMPushBridgeTimeoutSeconds)
	}
	cfg.Alias = strings.TrimSpace(cfg.Alias)
	if err := validateIMPushBridgeRouteField("alias", cfg.Alias); err != nil {
		return imPushBridgeConfig{}, err
	}
	cfg.Target = strings.TrimSpace(cfg.Target)
	if err := validateIMPushBridgeRouteField("target", cfg.Target); err != nil {
		return imPushBridgeConfig{}, err
	}
	cfg.Bot = strings.TrimSpace(cfg.Bot)
	if err := validateIMPushBridgeRouteField("bot", cfg.Bot); err != nil {
		return imPushBridgeConfig{}, err
	}
	return cfg, nil
}

func validateIMPushBridgeRouteField(field, value string) error {
	if value == "" {
		return nil
	}
	if utf8.RuneCountInString(value) > maxIMPushBridgeTargetChars {
		return fmt.Errorf("im_push_bridge config: %s must be at most %d characters", field, maxIMPushBridgeTargetChars)
	}
	if strings.IndexFunc(value, unicode.IsControl) >= 0 {
		return fmt.Errorf("im_push_bridge config: %s must not contain control characters", field)
	}
	return nil
}

func utf16Length(value string) int {
	return len(utf16.Encode([]rune(value)))
}

func imPushBridgeText(msg Message) string {
	switch {
	case msg.Title == "":
		return msg.Content
	case msg.Content == "":
		return msg.Title
	default:
		return msg.Title + "\n" + msg.Content
	}
}

type imPushBridgePayload struct {
	Text   string `json:"text"`
	Alias  string `json:"alias,omitempty"`
	Target string `json:"target,omitempty"`
	Bot    string `json:"bot,omitempty"`
}

// IMPushBridgeSender posts a plain-text notification to the DSH IM push
// bridge endpoint (POST {path}/send, authenticated with x-push-secret).
type IMPushBridgeSender struct {
	policy    *webhookHostPolicy
	once      sync.Once
	transport *http.Transport
}

func (s *IMPushBridgeSender) client(timeout time.Duration) *http.Client {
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

// Send implements Sender.
func (s *IMPushBridgeSender) Send(ctx context.Context, raw json.RawMessage, msg Message) error {
	cfg, err := parseIMPushBridgeConfig(raw)
	if err != nil {
		return err
	}
	if err := s.policy.validateHost(cfg.hostname); err != nil {
		return fmt.Errorf("im_push_bridge config: %w", err)
	}

	text := imPushBridgeText(msg)
	if strings.TrimSpace(text) == "" {
		return fmt.Errorf("im_push_bridge: text is required")
	}
	if length := utf16Length(text); length > maxIMPushBridgeTextChars {
		return fmt.Errorf("im_push_bridge: text is %d characters, exceeds bridge limit %d", length, maxIMPushBridgeTextChars)
	}

	body, err := json.Marshal(imPushBridgePayload{Text: text, Alias: cfg.Alias, Target: cfg.Target, Bot: cfg.Bot})
	if err != nil {
		return fmt.Errorf("encode im_push_bridge payload: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, cfg.URL, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("build im_push_bridge request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "notify-hub")
	req.Header.Set("x-push-secret", cfg.Secret)

	client := s.client(time.Duration(cfg.TimeoutSeconds) * time.Second)
	client.CheckRedirect = func(_ *http.Request, _ []*http.Request) error {
		return fmt.Errorf("im_push_bridge redirects are disabled")
	}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("call im_push_bridge: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		detail, _ := io.ReadAll(io.LimitReader(resp.Body, maxIMPushBridgeErrorSnippetBytes))
		message := strings.TrimSpace(string(detail))
		if cfg.Secret != "" {
			message = strings.ReplaceAll(message, cfg.Secret, RedactedValue)
		}
		if message == "" {
			return fmt.Errorf("im_push_bridge returned HTTP %d", resp.StatusCode)
		}
		return fmt.Errorf("im_push_bridge returned HTTP %d: %s", resp.StatusCode, message)
	}

	responseBody, _ := io.ReadAll(io.LimitReader(resp.Body, maxIMPushBridgeResponseBytes))
	if len(bytes.TrimSpace(responseBody)) > 0 {
		var result struct {
			Status string `json:"status"`
			Sent   *bool  `json:"sent"`
		}
		// Only reject explicit failure/unconfirmed responses. A minimal 2xx
		// response with an empty or non-JSON body is still treated as success.
		if err := json.Unmarshal(responseBody, &result); err == nil {
			if result.Sent != nil && !*result.Sent {
				return fmt.Errorf("im_push_bridge reported sent=false")
			}
			if result.Status != "" && result.Status != "confirmed" {
				return fmt.Errorf("im_push_bridge returned status %q", result.Status)
			}
		}
	}
	return nil
}
