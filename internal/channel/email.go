package channel

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"mime"
	"mime/quotedprintable"
	"net"
	"net/mail"
	"net/smtp"
	"strconv"
	"strings"
	"time"
)

type emailConfig struct {
	Host     string   `json:"host"`
	Port     int      `json:"port"`
	Username string   `json:"username"`
	Password string   `json:"password"`
	From     string   `json:"from"`
	To       []string `json:"to"`
	TLSMode  string   `json:"tls_mode"`
}

func parseEmailConfig(raw json.RawMessage) (emailConfig, error) {
	var cfg emailConfig
	if err := decodeConfig(raw, &cfg); err != nil {
		return emailConfig{}, fmt.Errorf("invalid email config: %w", err)
	}

	cfg.Host = strings.TrimSpace(cfg.Host)
	if cfg.Host == "" {
		return emailConfig{}, fmt.Errorf("email config: host is required")
	}
	if strings.ContainsAny(cfg.Host, "/ \t\r\n") {
		return emailConfig{}, fmt.Errorf("email config: host must not contain spaces or paths")
	}
	if strings.Contains(cfg.Host, ":") && net.ParseIP(cfg.Host) == nil {
		return emailConfig{}, fmt.Errorf("email config: host must not include a port")
	}
	if cfg.Port == 0 {
		cfg.Port = 587
	}
	if cfg.Port < 1 || cfg.Port > 65535 {
		return emailConfig{}, fmt.Errorf("email config: port must be between 1 and 65535")
	}

	cfg.TLSMode = strings.ToLower(strings.TrimSpace(cfg.TLSMode))
	if cfg.TLSMode == "" {
		cfg.TLSMode = "starttls"
	}
	switch cfg.TLSMode {
	case "starttls", "implicit", "none":
	default:
		return emailConfig{}, fmt.Errorf("email config: tls_mode must be starttls, implicit or none")
	}

	from, err := mail.ParseAddress(strings.TrimSpace(cfg.From))
	if err != nil {
		return emailConfig{}, fmt.Errorf("email config: invalid from address: %w", err)
	}
	cfg.From = from.String()

	if (cfg.Username == "") != (cfg.Password == "") {
		return emailConfig{}, fmt.Errorf("email config: username and password must be set together")
	}
	if cfg.Username != "" && cfg.TLSMode == "none" && !isLocalSMTPHost(cfg.Host) {
		return emailConfig{}, fmt.Errorf("email config: authentication requires tls_mode starttls or implicit")
	}

	if len(cfg.To) == 0 {
		return emailConfig{}, fmt.Errorf("email config: at least one recipient is required")
	}
	for i, recipient := range cfg.To {
		address, err := mail.ParseAddress(strings.TrimSpace(recipient))
		if err != nil {
			return emailConfig{}, fmt.Errorf("email config: invalid recipient %q: %w", recipient, err)
		}
		cfg.To[i] = address.String()
	}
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
// the result so that no physical line exceeds the RFC 5322 limit.
func encodeHeaderValue(value string) string {
	if value == "" {
		return ""
	}

	const maxEncodedWordBytes = 75

	words := make([]string, 0, 4)
	var chunk strings.Builder
	for _, r := range value {
		candidate := chunk.String() + string(r)
		if chunk.Len() > 0 && len(mime.QEncoding.Encode("utf-8", candidate)) > maxEncodedWordBytes {
			words = append(words, mime.QEncoding.Encode("utf-8", chunk.String()))
			chunk.Reset()
		}
		chunk.WriteRune(r)
	}
	if chunk.Len() > 0 {
		words = append(words, mime.QEncoding.Encode("utf-8", chunk.String()))
	}
	if len(words) == 0 {
		return ""
	}
	return strings.Join(words, "\r\n ")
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
