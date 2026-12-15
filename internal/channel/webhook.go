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

	"golang.org/x/net/http/httpguts"
)

const (
	defaultWebhookTimeout = 10 * time.Second
	maxWebhookTimeout     = 120 * time.Second
)

type webhookConfig struct {
	URL             string            `json:"url"`
	Method          string            `json:"method"`
	Headers         map[string]string `json:"headers"`
	TimeoutSeconds  int               `json:"timeout_seconds"`
	FollowRedirects bool              `json:"follow_redirects"`

	scheme   string
	host     string
	hostname string
}

func parseWebhookConfig(raw json.RawMessage) (webhookConfig, error) {
	var cfg webhookConfig
	if err := decodeConfig(raw, &cfg); err != nil {
		return webhookConfig{}, fmt.Errorf("invalid webhook config: %w", err)
	}

	cfg.URL = strings.TrimSpace(cfg.URL)
	if cfg.URL == "" {
		return webhookConfig{}, fmt.Errorf("webhook config: url is required")
	}
	parsed, err := url.Parse(cfg.URL)
	if err != nil {
		return webhookConfig{}, fmt.Errorf("webhook config: invalid url: %w", err)
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return webhookConfig{}, fmt.Errorf("webhook config: url scheme must be http or https")
	}
	if parsed.Host == "" {
		return webhookConfig{}, fmt.Errorf("webhook config: url host is required")
	}
	if parsed.User != nil {
		return webhookConfig{}, fmt.Errorf("webhook config: url must not contain credentials; use headers instead")
	}
	hostname := parsed.Hostname()
	if hostname == "" {
		return webhookConfig{}, fmt.Errorf("webhook config: url host is required")
	}
	cfg.scheme = parsed.Scheme
	cfg.host = parsed.Host
	cfg.hostname = hostname

	for name, value := range cfg.Headers {
		if !httpguts.ValidHeaderFieldName(name) {
			return webhookConfig{}, fmt.Errorf("webhook config: invalid header name %q", name)
		}
		if !httpguts.ValidHeaderFieldValue(value) {
			return webhookConfig{}, fmt.Errorf("webhook config: invalid value for header %q", name)
		}
		switch http.CanonicalHeaderKey(name) {
		case "Host", "Content-Length", "Transfer-Encoding", "Connection",
			"Proxy-Connection", "Keep-Alive", "Te", "Trailer", "Upgrade":
			return webhookConfig{}, fmt.Errorf("webhook config: header %q is managed by the HTTP client and cannot be overridden", name)
		}
	}

	cfg.Method = strings.ToUpper(strings.TrimSpace(cfg.Method))
	if cfg.Method == "" {
		cfg.Method = http.MethodPost
	}
	switch cfg.Method {
	case http.MethodPost, http.MethodPut, http.MethodPatch:
	default:
		return webhookConfig{}, fmt.Errorf("webhook config: unsupported method %q", cfg.Method)
	}

	if cfg.TimeoutSeconds == 0 {
		cfg.TimeoutSeconds = int(defaultWebhookTimeout / time.Second)
	}
	timeout := time.Duration(cfg.TimeoutSeconds) * time.Second
	if timeout < time.Second || timeout > maxWebhookTimeout {
		return webhookConfig{}, fmt.Errorf("webhook config: timeout_seconds must be between 1 and %d", int(maxWebhookTimeout/time.Second))
	}
	return cfg, nil
}

func (cfg webhookConfig) checkRedirect(req *http.Request, _ []*http.Request) error {
	if !strings.EqualFold(req.URL.Host, cfg.host) {
		return fmt.Errorf("webhook redirect to a different host is not allowed")
	}
	if !strings.EqualFold(req.URL.Scheme, cfg.scheme) {
		return fmt.Errorf("webhook redirect must keep the original scheme")
	}
	return nil
}

// WebhookSender posts the notification as JSON to an HTTP endpoint.
type WebhookSender struct {
	policy    *webhookHostPolicy
	once      sync.Once
	transport *http.Transport
}

func (s *WebhookSender) client(timeout time.Duration) *http.Client {
	s.once.Do(func() {
		s.transport = &http.Transport{
			// The SSRF policy must see the real target, so webhook traffic does
			// not inherit process-wide HTTP proxy settings.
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

type webhookPayload struct {
	NotificationID string          `json:"notification_id"`
	Title          string          `json:"title"`
	Content        string          `json:"content"`
	Severity       string          `json:"severity"`
	Metadata       json.RawMessage `json:"metadata"`
	SentAt         time.Time       `json:"sent_at"`
}

// Send implements Sender.
func (s *WebhookSender) Send(ctx context.Context, raw json.RawMessage, msg Message) error {
	cfg, err := parseWebhookConfig(raw)
	if err != nil {
		return err
	}
	if err := s.policy.validate(cfg); err != nil {
		return err
	}

	payload := webhookPayload{
		NotificationID: msg.NotificationID,
		Title:          msg.Title,
		Content:        msg.Content,
		Severity:       string(msg.Severity),
		Metadata:       metadataOrEmpty(msg.Metadata),
		SentAt:         msg.SentAt.UTC(),
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("encode webhook payload: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, cfg.Method, cfg.URL, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("build webhook request: %w", err)
	}
	for key, value := range cfg.Headers {
		req.Header.Set(key, value)
	}
	if req.Header.Get("Content-Type") == "" {
		req.Header.Set("Content-Type", "application/json; charset=utf-8")
	}
	if req.Header.Get("User-Agent") == "" {
		req.Header.Set("User-Agent", "notify-hub")
	}

	client := s.client(time.Duration(cfg.TimeoutSeconds) * time.Second)
	if !cfg.FollowRedirects {
		client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
			return fmt.Errorf("webhook redirects are disabled; set follow_redirects to true to allow them")
		}
	} else {
		// Custom headers may carry credentials, and net/http would forward them
		// on same-host redirects. Keep redirects on the configured origin so an
		// https target cannot silently downgrade to plaintext http.
		client.CheckRedirect = cfg.checkRedirect
	}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("call webhook: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		detail, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		message := strings.TrimSpace(string(detail))
		if message == "" {
			return fmt.Errorf("webhook returned HTTP %d", resp.StatusCode)
		}
		return fmt.Errorf("webhook returned HTTP %d: %s", resp.StatusCode, message)
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	return nil
}
