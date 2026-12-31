package qqbot

import (
	"strings"
	"testing"
)

func TestSanitizeTextRedactsAuthorizationSchemesAndTokens(t *testing.T) {
	cases := []struct {
		input   string
		secrets []string
	}{
		{input: "request failed Authorization: QQBot tok123", secrets: []string{"tok123"}},
		{input: "authorization=Bearer tok456", secrets: []string{"tok456"}},
		{input: "token is tok789", secrets: []string{"tok789"}},
		{input: "refresh_token=ref123 client_secret=sec123", secrets: []string{"ref123", "sec123"}},
	}
	for _, tc := range cases {
		output := sanitizeText(tc.input)
		for _, secret := range tc.secrets {
			if strings.Contains(output, secret) {
				t.Fatalf("sanitizeText(%q) = %q, leaked %q", tc.input, output, secret)
			}
		}
		if len(output) > maxErrorBytes {
			t.Fatalf("sanitizeText(%q) length = %d, want <= %d", tc.input, len(output), maxErrorBytes)
		}
	}
}
