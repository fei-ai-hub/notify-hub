package qqbot

import (
	"regexp"
	"strings"
	"unicode/utf8"
)

const (
	maxErrorBytes    = 512
	maxResponseBytes = 64 * 1024
)

var (
	credentialPattern    = regexp.MustCompile(`(?i)(access[_-]?token|refresh[_-]?token|token|client[_-]?secret|app[_-]?secret)(\s+is\s+|["'\s:=]+)[^\s",}]+`)
	authorizationPattern = regexp.MustCompile(`(?i)(authorization["'\s:=]+)(?:[a-z]+\s+)?[^\s",}]+`)
)

// sanitizeText removes known secret values, masks credential-looking tokens,
// and enforces the 512-byte error summary bound.
func sanitizeText(value string, secrets ...string) string {
	message := strings.TrimSpace(value)
	for _, secret := range secrets {
		if secret == "" {
			continue
		}
		message = strings.ReplaceAll(message, secret, "***")
	}
	message = credentialPattern.ReplaceAllString(message, "$1$2***")
	message = authorizationPattern.ReplaceAllString(message, "$1***")
	if len(message) <= maxErrorBytes {
		return message
	}
	truncated := message[:maxErrorBytes]
	for len(truncated) > 0 && !utf8.ValidString(truncated) {
		truncated = truncated[:len(truncated)-1]
	}
	return truncated
}
