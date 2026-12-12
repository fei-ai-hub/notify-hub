package channel

import (
	"encoding/json"
	"fmt"
	"mime"
	"net/mail"
	"strings"
	"testing"
	"time"

	"notify-hub/internal/model"
)

func TestBuildEmailMessageFoldsLongSubject(t *testing.T) {
	from, err := mail.ParseAddress("notify@example.com")
	if err != nil {
		t.Fatalf("parse from: %v", err)
	}
	to, err := mail.ParseAddress("ops@example.com")
	if err != nil {
		t.Fatalf("parse to: %v", err)
	}

	title := strings.Repeat("中", 200)
	body, err := buildEmailMessage(Message{
		NotificationID: "notification-1",
		Title:          title,
		Content:        strings.Repeat("内容", 500),
		Severity:       model.SeverityWarning,
		SentAt:         time.Now(),
	}, from, []*mail.Address{to})
	if err != nil {
		t.Fatalf("build message: %v", err)
	}

	for i, line := range strings.Split(string(body), "\r\n") {
		if len(line) > 998 {
			t.Fatalf("line %d is %d bytes, exceeds RFC 5322 limit", i, len(line))
		}
	}

	parsed, err := mail.ReadMessage(strings.NewReader(string(body)))
	if err != nil {
		t.Fatalf("read message: %v", err)
	}
	decoded, err := new(mime.WordDecoder).DecodeHeader(parsed.Header.Get("Subject"))
	if err != nil {
		t.Fatalf("decode subject: %v", err)
	}
	if decoded != title {
		t.Fatalf("decoded subject length = %d, want %d", len([]rune(decoded)), len([]rune(title)))
	}
}

func TestBuildEmailMessageFoldsLongRecipientList(t *testing.T) {
	from, err := mail.ParseAddress("notify@example.com")
	if err != nil {
		t.Fatalf("parse from: %v", err)
	}

	recipients := make([]*mail.Address, 0, 80)
	for i := 0; i < 80; i++ {
		address, err := mail.ParseAddress(fmt.Sprintf("user%02d@example.com", i))
		if err != nil {
			t.Fatalf("parse recipient: %v", err)
		}
		recipients = append(recipients, address)
	}

	body, err := buildEmailMessage(Message{
		NotificationID: "notification-1",
		Title:          "recipients",
		Content:        "body",
		Severity:       model.SeverityInfo,
		SentAt:         time.Now(),
	}, from, recipients)
	if err != nil {
		t.Fatalf("build message: %v", err)
	}

	for i, line := range strings.Split(string(body), "\r\n") {
		if len(line) > 998 {
			t.Fatalf("line %d is %d bytes, exceeds RFC 5322 limit", i, len(line))
		}
	}

	parsed, err := mail.ReadMessage(strings.NewReader(string(body)))
	if err != nil {
		t.Fatalf("read message: %v", err)
	}
	toHeader := parsed.Header.Get("To")
	for i := 0; i < 80; i++ {
		if !strings.Contains(toHeader, fmt.Sprintf("user%02d@example.com", i)) {
			t.Fatalf("To header missing user%02d", i)
		}
	}
}

func TestParseEmailConfigRejectsInsecureAuthentication(t *testing.T) {
	base := `{"host":%q,"port":587,"from":"a@example.com","to":["b@example.com"],"username":"notify","password":"secret","tls_mode":%q}`

	if _, err := parseEmailConfig(json.RawMessage(fmt.Sprintf(base, "smtp.example.com", "none"))); err == nil {
		t.Fatal("authentication with tls_mode none was accepted for a remote host")
	}
	if _, err := parseEmailConfig(json.RawMessage(fmt.Sprintf(base, "127.0.0.1", "none"))); err != nil {
		t.Fatalf("localhost authentication with tls_mode none rejected: %v", err)
	}

	noPassword := `{"host":"smtp.example.com","port":587,"from":"a@example.com","to":["b@example.com"],"username":"notify"}`
	if _, err := parseEmailConfig(json.RawMessage(noPassword)); err == nil {
		t.Fatal("username without password was accepted")
	}
}

func TestParseEmailConfigRejectsHostWithPort(t *testing.T) {
	base := `{"host":%q,"port":587,"from":"a@example.com","to":["b@example.com"]}`

	if _, err := parseEmailConfig(json.RawMessage(fmt.Sprintf(base, "smtp.example.com:587"))); err == nil {
		t.Fatal("expected host:port to be rejected")
	}
	for _, host := range []string{"smtp.example.com", "127.0.0.1", "::1"} {
		if _, err := parseEmailConfig(json.RawMessage(fmt.Sprintf(base, host))); err != nil {
			t.Fatalf("host %q rejected: %v", host, err)
		}
	}
}
