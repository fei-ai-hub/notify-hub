package qqbot

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	// ErrorCodeInvalidRequest marks malformed internal requests.
	ErrorCodeInvalidRequest = "invalid_request"
	// ErrorCodeAccountUnavailable marks a missing or disconnected bridge account.
	ErrorCodeAccountUnavailable = "account_unavailable"
	// ErrorCodeBridgeBusy marks a send that could not acquire a concurrency slot.
	ErrorCodeBridgeBusy = "bridge_busy"
	// ErrorCodeBridgeTimeout marks a send exceeding its wait/send budget.
	ErrorCodeBridgeTimeout = "bridge_timeout"
	// ErrorCodePlatformError marks a QQ platform rejection or error.
	ErrorCodePlatformError = "platform_error"
	// ErrorCodeBindSessionExpired marks an expired or already consumed bind session.
	ErrorCodeBindSessionExpired = "bind_session_expired"
)

// BridgeError is a structured error returned by bot-bridge.
type BridgeError struct {
	StatusCode int
	Code       string
	Message    string
}

func (e *BridgeError) Error() string {
	if e == nil {
		return ""
	}
	if e.Code != "" {
		return truncateUTF8Bytes(fmt.Sprintf("qq bot bridge %s: %s", e.Code, e.Message), maxErrorBytes)
	}
	return truncateUTF8Bytes(fmt.Sprintf("qq bot bridge HTTP %d: %s", e.StatusCode, e.Message), maxErrorBytes)
}

// AccountCredentials is the internal account synchronization payload.
type AccountCredentials struct {
	AppID        string `json:"app_id"`
	ClientSecret string `json:"client_secret"`
	Sandbox      bool   `json:"sandbox"`
}

// SendRequest is the internal one-way send payload.
type SendRequest struct {
	AccountKey     string `json:"account_key"`
	TargetType     string `json:"target_type"`
	TargetID       string `json:"target_id"`
	Text           string `json:"text"`
	TimeoutSeconds int    `json:"timeout_seconds"`
}

// BindSessionCreate is the bot-bridge response for creating a QR binding session.
type BindSessionCreate struct {
	ID        string    `json:"id"`
	QRURL     string    `json:"qr_url"`
	ExpiresAt time.Time `json:"expires_at"`
}

// BindSessionBridgeState is the bot-bridge response for querying a binding session.
type BindSessionBridgeState struct {
	Status       string    `json:"status"`
	QRURL        string    `json:"qr_url"`
	ExpiresAt    time.Time `json:"expires_at"`
	AppID        string    `json:"app_id"`
	ClientSecret string    `json:"client_secret"`
	Error        string    `json:"error"`
}

// ObservedTarget is a recently captured group or c2c target openid.
type ObservedTarget struct {
	ID         string    `json:"id"`
	LastSeenAt time.Time `json:"last_seen_at"`
}

// ObservedTargets groups recent candidate targets for a channel editor.
type ObservedTargets struct {
	Groups []ObservedTarget `json:"groups"`
	C2C    []ObservedTarget `json:"c2c"`
}

// AccountStatus is the credential-free runtime connection status.
type AccountStatus struct {
	AccountKey string `json:"account_key"`
	State      string `json:"state"`
	LastError  string `json:"last_error,omitempty"`
}

// Client is the dedicated internal HTTP client for bot-bridge. It does not use
// the configurable webhook allowlist or process proxy settings.
type Client struct {
	baseURL string
	http    *http.Client
}

// NewClient validates the fixed internal bridge base URL.
func NewClient(rawURL string) (*Client, error) {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return nil, fmt.Errorf("bot bridge URL is required")
	}
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return nil, fmt.Errorf("invalid bot bridge URL: %w", err)
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "http" && scheme != "https" {
		return nil, fmt.Errorf("bot bridge URL scheme must be http or https")
	}
	if parsed.Host == "" || parsed.Hostname() == "" {
		return nil, fmt.Errorf("bot bridge URL host is required")
	}
	if parsed.User != nil {
		return nil, fmt.Errorf("bot bridge URL must not contain userinfo")
	}
	if parsed.RawQuery != "" || parsed.ForceQuery || parsed.Fragment != "" {
		return nil, fmt.Errorf("bot bridge URL must not contain query or fragment")
	}
	if parsed.Path != "" && parsed.Path != "/" {
		return nil, fmt.Errorf("bot bridge URL must not contain a path")
	}
	parsed.Scheme = scheme
	parsed.Path = ""
	parsed.RawPath = ""

	transport := &http.Transport{
		Proxy:                 nil,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          32,
		MaxIdleConnsPerHost:   4,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: time.Second,
	}
	return &Client{
		baseURL: strings.TrimRight(parsed.String(), "/"),
		http: &http.Client{
			Transport: transport,
			CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}, nil
}

// PutAccount synchronizes credentials and connection state for an account key.
func (c *Client) PutAccount(ctx context.Context, key string, credentials AccountCredentials) error {
	_, err := c.doJSON(ctx, http.MethodPut, "/internal/qqbot/accounts/"+url.PathEscape(key), credentials, credentials.ClientSecret)
	return err
}

// DeleteAccount asks bot-bridge to disconnect and forget an account key.
func (c *Client) DeleteAccount(ctx context.Context, key string) error {
	_, err := c.doJSON(ctx, http.MethodDelete, "/internal/qqbot/accounts/"+url.PathEscape(key), nil)
	return err
}

// Send performs a one-way text send through bot-bridge.
func (c *Client) Send(ctx context.Context, request SendRequest) error {
	_, err := c.doJSON(ctx, http.MethodPost, "/internal/qqbot/send", request, request.Text)
	return err
}

// CreateBindSession asks bot-bridge to start a QR binding session.
func (c *Client) CreateBindSession(ctx context.Context) (*BindSessionCreate, error) {
	body, err := c.doJSON(ctx, http.MethodPost, "/internal/qqbot/bind-sessions", nil)
	if err != nil {
		return nil, err
	}
	var result BindSessionCreate
	if err := json.Unmarshal(body, &result); err != nil {
		return nil, fmt.Errorf("decode qq bot bind session response: %w", err)
	}
	return &result, nil
}

// GetBindSession queries one binding session. A succeeded response contains
// one-time credentials and is never logged.
func (c *Client) GetBindSession(ctx context.Context, id string) (*BindSessionBridgeState, error) {
	body, err := c.doJSON(ctx, http.MethodGet, "/internal/qqbot/bind-sessions/"+url.PathEscape(id), nil)
	if err != nil {
		return nil, err
	}
	var result BindSessionBridgeState
	if err := json.Unmarshal(body, &result); err != nil {
		return nil, fmt.Errorf("decode qq bot bind session state: %w", err)
	}
	return &result, nil
}

// DeleteBindSession cancels and forgets a binding session in bot-bridge.
func (c *Client) DeleteBindSession(ctx context.Context, id string) error {
	_, err := c.doJSON(ctx, http.MethodDelete, "/internal/qqbot/bind-sessions/"+url.PathEscape(id), nil)
	return err
}

// GetObservedTargets fetches recently observed group/c2c targets for an account key.
func (c *Client) GetObservedTargets(ctx context.Context, accountKey string) (*ObservedTargets, error) {
	body, err := c.doJSON(ctx, http.MethodGet, "/internal/qqbot/accounts/"+url.PathEscape(accountKey)+"/observed-targets", nil)
	if err != nil {
		return nil, err
	}
	var result ObservedTargets
	if err := json.Unmarshal(body, &result); err != nil {
		return nil, fmt.Errorf("decode qq bot observed targets: %w", err)
	}
	if result.Groups == nil {
		result.Groups = []ObservedTarget{}
	}
	if result.C2C == nil {
		result.C2C = []ObservedTarget{}
	}
	return &result, nil
}

// GetAccountStatus fetches the credential-free runtime status for an account key.
func (c *Client) GetAccountStatus(ctx context.Context, accountKey string) (*AccountStatus, error) {
	body, err := c.doJSON(ctx, http.MethodGet, "/internal/qqbot/accounts/"+url.PathEscape(accountKey)+"/status", nil)
	if err != nil {
		return nil, err
	}
	var result AccountStatus
	if err := json.Unmarshal(body, &result); err != nil {
		return nil, fmt.Errorf("decode qq bot account status: %w", err)
	}
	if result.AccountKey == "" {
		result.AccountKey = accountKey
	}
	result.LastError = sanitizeText(result.LastError)
	return &result, nil
}

func (c *Client) doJSON(ctx context.Context, method, path string, payload any, redactValues ...string) ([]byte, error) {
	var reader io.Reader
	if payload != nil {
		encoded, err := json.Marshal(payload)
		if err != nil {
			return nil, fmt.Errorf("encode qq bot bridge request: %w", err)
		}
		reader = bytes.NewReader(encoded)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, reader)
	if err != nil {
		return nil, fmt.Errorf("build qq bot bridge request: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("call qq bot bridge: %s", sanitizeText(err.Error(), redactValues...))
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read qq bot bridge response: %w", err)
	}
	if len(body) > maxResponseBytes {
		return nil, fmt.Errorf("qq bot bridge response is too large (limit %d bytes)", maxResponseBytes)
	}
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return nil, parseBridgeError(resp.StatusCode, body, redactValues...)
	}
	return body, nil
}

func parseBridgeError(statusCode int, body []byte, redactValues ...string) *BridgeError {
	var envelope struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	code := ""
	message := ""
	if err := json.Unmarshal(body, &envelope); err == nil && (envelope.Error.Code != "" || envelope.Error.Message != "") {
		code = envelope.Error.Code
		message = envelope.Error.Message
	}
	code = sanitizeText(code, redactValues...)
	if code == "" {
		code = "bridge_error"
	}
	if message == "" {
		message = strings.TrimSpace(string(body))
	}
	if message == "" {
		message = fmt.Sprintf("HTTP %d", statusCode)
	}
	message = sanitizeText(message, redactValues...)
	if message == "" {
		message = fmt.Sprintf("HTTP %d", statusCode)
	}
	return &BridgeError{StatusCode: statusCode, Code: code, Message: message}
}
