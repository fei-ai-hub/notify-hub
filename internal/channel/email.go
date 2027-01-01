package channel

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"mime/quotedprintable"
	"net"
	"net/mail"
	"net/smtp"
	"strconv"
	"strings"
	"time"
)

// emailSenderConfig is the reusable SMTP sender configuration shared by
// multiple email channels. Passwords are write-only in API responses.
type emailSenderConfig struct {
	Host     string `json:"host"`
	Port     int    `json:"port"`
	Username string `json:"username"`
	Password string `json:"password"`
	From     string `json:"from"`
	TLSMode  string `json:"tls_mode"`
}

// emailChannelConfig is the target-specific email channel configuration. It
// references a shared sender and owns only the recipient list.
type emailChannelConfig struct {
	SenderID string   `json:"sender_id"`
	To       []string `json:"to"`
}

// emailConfig is the resolved runtime configuration passed to EmailSender.
type emailConfig struct {
	Host     string   `json:"host"`
	Port     int      `json:"port"`
	Username string   `json:"username"`
	Password string   `json:"password"`
	From     string   `json:"from"`
	To       []string `json:"to"`
	TLSMode  string   `json:"tls_mode"`
}

func normalizeEmailSender(cfg *emailSenderConfig) error {
	cfg.Host = strings.TrimSpace(cfg.Host)
	if cfg.Host == "" {
		return fmt.Errorf("email config: host is required")
	}
	if strings.ContainsAny(cfg.Host, "/ \t\r\n") {
		return fmt.Errorf("email config: host must not contain spaces or paths")
	}
	if strings.Contains(cfg.Host, ":") && net.ParseIP(cfg.Host) == nil {
		return fmt.Errorf("email config: host must not include a port")
	}
	if cfg.Port == 0 {
		cfg.Port = 587
	}
	if cfg.Port < 1 || cfg.Port > 65535 {
		return fmt.Errorf("email config: port must be between 1 and 65535")
	}

	cfg.TLSMode = strings.ToLower(strings.TrimSpace(cfg.TLSMode))
	if cfg.TLSMode == "" {
		cfg.TLSMode = "starttls"
	}
	switch cfg.TLSMode {
	case "starttls", "implicit", "none":
	default:
		return fmt.Errorf("email config: tls_mode must be starttls, implicit or none")
	}

	from, err := mail.ParseAddress(strings.TrimSpace(cfg.From))
	if err != nil {
		return fmt.Errorf("email config: invalid from address: %w", err)
	}
	cfg.From = from.String()

	if (cfg.Username == "") != (cfg.Password == "") {
		return fmt.Errorf("email config: username and password must be set together")
	}
	if cfg.Username != "" && cfg.TLSMode == "none" && !isLocalSMTPHost(cfg.Host) {
		return fmt.Errorf("email config: authentication requires tls_mode starttls or implicit")
	}
	return nil
}

func normalizeEmailRecipients(to []string) ([]string, error) {
	if len(to) == 0 {
		return nil, fmt.Errorf("email config: at least one recipient is required")
	}
	normalized := make([]string, len(to))
	for i, recipient := range to {
		address, err := mail.ParseAddress(strings.TrimSpace(recipient))
		if err != nil {
			return nil, fmt.Errorf("email config: invalid recipient %q: %w", recipient, err)
		}
		normalized[i] = address.String()
	}
	return normalized, nil
}

func parseEmailSenderConfig(raw json.RawMessage) (emailSenderConfig, error) {
	var cfg emailSenderConfig
	if err := decodeConfig(raw, &cfg); err != nil {
		return emailSenderConfig{}, fmt.Errorf("invalid email sender config: %w", err)
	}
	if err := normalizeEmailSender(&cfg); err != nil {
		return emailSenderConfig{}, err
	}
	return cfg, nil
}

func parseEmailChannelConfig(raw json.RawMessage) (emailChannelConfig, error) {
	var cfg emailChannelConfig
	if err := decodeConfig(raw, &cfg); err != nil {
		return emailChannelConfig{}, fmt.Errorf("invalid email channel config: %w", err)
	}
	cfg.SenderID = strings.TrimSpace(cfg.SenderID)
	if cfg.SenderID == "" {
		return emailChannelConfig{}, fmt.Errorf("email config: sender_id is required")
	}
	if len(cfg.SenderID) > 128 {
		return emailChannelConfig{}, fmt.Errorf("email config: sender_id is too long")
	}
	recipients, err := normalizeEmailRecipients(cfg.To)
	if err != nil {
		return emailChannelConfig{}, err
	}
	cfg.To = recipients
	return cfg, nil
}

// ValidateSenderConfig validates a reusable email sender configuration.
func ValidateSenderConfig(raw json.RawMessage) error {
	_, err := parseEmailSenderConfig(raw)
	return err
}

// EmailSenderID returns the sender ID referenced by an email channel config.
func EmailSenderID(raw json.RawMessage) (string, error) {
	cfg, err := parseEmailChannelConfig(raw)
	if err != nil {
		return "", err
	}
	return cfg.SenderID, nil
}

// BuildEmailRuntimeConfig combines a channel target with its shared sender
// into the complete SMTP configuration consumed by EmailSender.
func BuildEmailRuntimeConfig(channelRaw, senderRaw json.RawMessage) (json.RawMessage, error) {
	target, err := parseEmailChannelConfig(channelRaw)
	if err != nil {
		return nil, err
	}
	sender, err := parseEmailSenderConfig(senderRaw)
	if err != nil {
		return nil, err
	}
	encoded, err := json.Marshal(emailConfig{
		Host:     sender.Host,
		Port:     sender.Port,
		Username: sender.Username,
		Password: sender.Password,
		From:     sender.From,
		To:       target.To,
		TLSMode:  sender.TLSMode,
	})
	if err != nil {
		return nil, fmt.Errorf("encode resolved email config: %w", err)
	}
	return json.RawMessage(encoded), nil
}

// parseEmailConfig validates the fully resolved runtime email configuration.
func parseEmailConfig(raw json.RawMessage) (emailConfig, error) {
	var cfg emailConfig
	if err := decodeConfig(raw, &cfg); err != nil {
		return emailConfig{}, fmt.Errorf("invalid email config: %w", err)
	}
	sender := emailSenderConfig{
		Host: cfg.Host, Port: cfg.Port, Username: cfg.Username,
		Password: cfg.Password, From: cfg.From, TLSMode: cfg.TLSMode,
	}
	if err := normalizeEmailSender(&sender); err != nil {
		return emailConfig{}, err
	}
	recipients, err := normalizeEmailRecipients(cfg.To)
	if err != nil {
		return emailConfig{}, err
	}
	cfg.Host = sender.Host
	cfg.Port = sender.Port
	cfg.Username = sender.Username
	cfg.Password = sender.Password
	cfg.From = sender.From
	cfg.TLSMode = sender.TLSMode
	cfg.To = recipients
	return cfg, nil
}

// isLocalSMTPHost mirrors net/smtp's rule for allowing PLAIN authentication
// over an unencrypted connection.
func isLocalSMTPHost(host string) bool {
	switch strings.ToLower(strings.TrimSpace(host)) {
	case "localhost", "127.0.0.1", "::1":
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// EmailSender delivers notifications over SMTP.
type EmailSender struct{}

// Send implements Sender.
func (s *EmailSender) Send(ctx context.Context, raw json.RawMessage, msg Message) error {
	cfg, err := parseEmailConfig(raw)
	if err != nil {
		return err
	}

	from, err := mail.ParseAddress(cfg.From)
	if err != nil {
		return fmt.Errorf("parse from address: %w", err)
	}
	recipients := make([]*mail.Address, 0, len(cfg.To))
	for _, recipient := range cfg.To {
		address, err := mail.ParseAddress(recipient)
		if err != nil {
			return fmt.Errorf("parse recipient: %w", err)
		}
		recipients = append(recipients, address)
	}

	body, err := buildEmailMessage(msg, from, recipients)
	if err != nil {
		return err
	}

	address := net.JoinHostPort(cfg.Host, strconv.Itoa(cfg.Port))
	timeout := 10 * time.Second
	if deadline, ok := ctx.Deadline(); ok {
		timeout = time.Until(deadline)
		if timeout <= 0 {
			return context.DeadlineExceeded
		}
	}

	dialer := &net.Dialer{Timeout: timeout}
	conn, err := dialer.DialContext(ctx, "tcp", address)
	if err != nil {
		return fmt.Errorf("connect to smtp server: %w", err)
	}
	defer conn.Close()
	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	}

	var client *smtp.Client
	if cfg.TLSMode == "implicit" {
		tlsConn := tls.Client(conn, &tls.Config{ServerName: cfg.Host, MinVersion: tls.VersionTLS12})
		if err := tlsConn.HandshakeContext(ctx); err != nil {
			return fmt.Errorf("smtp tls handshake: %w", err)
		}
		client, err = smtp.NewClient(tlsConn, cfg.Host)
	} else {
		client, err = smtp.NewClient(conn, cfg.Host)
	}
	if err != nil {
		return fmt.Errorf("create smtp client: %w", err)
	}
	defer client.Close()

	if cfg.TLSMode == "starttls" {
		if ok, _ := client.Extension("STARTTLS"); !ok {
			return fmt.Errorf("smtp server does not support STARTTLS")
		}
		if err := client.StartTLS(&tls.Config{ServerName: cfg.Host, MinVersion: tls.VersionTLS12}); err != nil {
			return fmt.Errorf("smtp starttls: %w", err)
		}
	}

	if cfg.Username != "" {
		auth := smtp.PlainAuth("", cfg.Username, cfg.Password, cfg.Host)
		if err := client.Auth(auth); err != nil {
			return fmt.Errorf("smtp auth: %w", err)
		}
	}

	if err := client.Mail(from.Address); err != nil {
		return fmt.Errorf("smtp MAIL FROM: %w", err)
	}
	for _, recipient := range recipients {
		if err := client.Rcpt(recipient.Address); err != nil {
			return fmt.Errorf("smtp RCPT TO %s: %w", recipient.Address, err)
		}
	}

	writer, err := client.Data()
	if err != nil {
		return fmt.Errorf("smtp DATA: %w", err)
	}
	if _, err := writer.Write(body); err != nil {
		writer.Close()
		return fmt.Errorf("write smtp body: %w", err)
	}
	if err := writer.Close(); err != nil {
		return fmt.Errorf("finish smtp body: %w", err)
	}
	if err := client.Quit(); err != nil {
		return fmt.Errorf("smtp QUIT: %w", err)
	}
	return nil
}

func buildEmailMessage(msg Message, from *mail.Address, to []*mail.Address) ([]byte, error) {
	var text strings.Builder
	text.WriteString(msg.Content)
	fmt.Fprintf(&text, "\n\n---\nseverity: %s\nnotification_id: %s\n", msg.Severity, msg.NotificationID)
	if metadata := strings.TrimSpace(string(metadataOrEmpty(msg.Metadata))); metadata != "" && metadata != "{}" {
		fmt.Fprintf(&text, "metadata: %s\n", metadata)
	}
	if !msg.AttemptAt.IsZero() {
		fmt.Fprintf(&text, "\n发送时间：%s\n", formatSendTime(msg.AttemptAt))
	}

	var quoted bytes.Buffer
	qp := quotedprintable.NewWriter(&quoted)
	if _, err := qp.Write([]byte(text.String())); err != nil {
		return nil, fmt.Errorf("encode email body: %w", err)
	}
	if err := qp.Close(); err != nil {
		return nil, fmt.Errorf("encode email body: %w", err)
	}

	var message bytes.Buffer
	fmt.Fprintf(&message, "From: %s\r\n", from.String())
	fmt.Fprintf(&message, "To: %s\r\n", formatAddressList(to))
	fmt.Fprintf(&message, "Subject: %s\r\n", encodeHeaderValue(msg.Title))
	fmt.Fprintf(&message, "Date: %s\r\n", msg.SentAt.UTC().Format(time.RFC1123Z))
	message.WriteString("MIME-Version: 1.0\r\n")
	message.WriteString("Content-Type: text/plain; charset=UTF-8\r\n")
	message.WriteString("Content-Transfer-Encoding: quoted-printable\r\n")
	message.WriteString("\r\n")
	message.Write(quoted.Bytes())
	message.WriteString("\r\n")
	return message.Bytes(), nil
}

// encodeHeaderValue encodes a header value as RFC 2047 encoded words and folds
// the result so that no physical line exceeds the RFC 5322 limit. Long plain
// ASCII values must be encoded as words too: folding a bare token inserts a
// space when the header is unfolded, altering the subject.
func encodeHeaderValue(value string) string {
	if value == "" {
		return ""
	}
	if len(value) <= 75 && isPlainHeaderValue(value) {
		return value
	}

	const maxRawChunkBytes = 45 // base64 expands 45 bytes to 60 bytes; word <= 75 chars
	words := make([]string, 0, (len(value)+maxRawChunkBytes-1)/maxRawChunkBytes)
	chunk := make([]byte, 0, maxRawChunkBytes)
	for _, r := range value {
		encoded := string(r)
		if len(chunk) > 0 && len(chunk)+len(encoded) > maxRawChunkBytes {
			words = append(words, encodeHeaderWord(chunk))
			chunk = chunk[:0]
		}
		chunk = append(chunk, encoded...)
	}
	if len(chunk) > 0 {
		words = append(words, encodeHeaderWord(chunk))
	}
	return strings.Join(words, "\r\n ")
}

func encodeHeaderWord(raw []byte) string {
	return "=?utf-8?b?" + base64.StdEncoding.EncodeToString(raw) + "?="
}

func isPlainHeaderValue(value string) bool {
	for i := 0; i < len(value); i++ {
		if value[i] < ' ' || value[i] > '~' {
			return false
		}
	}
	return true
}

// formatAddressList joins addresses and folds long recipient lists at address
// boundaries. It leaves enough room for the header name and CRLF.
func formatAddressList(addresses []*mail.Address) string {
	const maxLineBytes = 900

	lines := make([]string, 0, 2)
	var current strings.Builder
	for _, address := range addresses {
		value := address.String()
		separator := ""
		if current.Len() > 0 {
			separator = ", "
		}
		if current.Len() > 0 && current.Len()+len(separator)+len(value) > maxLineBytes {
			lines = append(lines, current.String())
			current.Reset()
			separator = ""
		}
		current.WriteString(separator)
		current.WriteString(value)
	}
	if current.Len() > 0 {
		lines = append(lines, current.String())
	}
	return strings.Join(lines, "\r\n ")
}
