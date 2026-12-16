package httpapi

import (
	"fmt"
	"strings"
	"time"
)

func parseOptionalExpiresAt(raw *string) (*time.Time, error) {
	if raw == nil {
		return nil, nil
	}
	value := strings.TrimSpace(*raw)
	if value == "" {
		return nil, fmt.Errorf("expires_at must be a valid RFC 3339 timestamp")
	}
	parsed, err := time.Parse(time.RFC3339, value)
	if err != nil {
		return nil, fmt.Errorf("expires_at must be a valid RFC 3339 timestamp")
	}
	parsed = parsed.UTC()
	return &parsed, nil
}
