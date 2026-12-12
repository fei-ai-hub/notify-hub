package channel

import (
	"encoding/json"
	"testing"

	"notify-hub/internal/model"
)

func TestWebhookHostPolicyAllowsConfiguredTargets(t *testing.T) {
	policy, err := newWebhookHostPolicy([]string{
		"hooks.example.com",
		"*.internal.example",
		"192.0.2.10",
		"10.0.0.0/8",
	})
	if err != nil {
		t.Fatalf("newWebhookHostPolicy() error = %v", err)
	}

	allowed := []string{
		"hooks.example.com",
		"HOOKS.EXAMPLE.COM",
		"hooks.example.com.",
		"api.internal.example",
		"a.b.internal.example",
		"192.0.2.10",
		"10.1.2.3",
	}
	for _, host := range allowed {
		if !policy.allows(host) {
			t.Errorf("allows(%q) = false, want true", host)
		}
	}

	denied := []string{
		"example.com",
		"internal.example",
		"hooks.example.com.evil.test",
		"192.0.2.11",
		"11.0.0.1",
		"",
	}
	for _, host := range denied {
		if policy.allows(host) {
			t.Errorf("allows(%q) = true, want false", host)
		}
	}
}

func TestWebhookHostPolicyRejectsInvalidEntries(t *testing.T) {
	for _, entry := range []string{"bad host", "-example.com", "https://example.com", "example..com", "*.", "*."} {
		if _, err := newWebhookHostPolicy([]string{entry}); err == nil {
			t.Errorf("newWebhookHostPolicy(%q) error = nil, want error", entry)
		}
	}
}

func TestWebhookSenderEnforcesHostPolicy(t *testing.T) {
	policy, err := newWebhookHostPolicy([]string{"hooks.example.com"})
	if err != nil {
		t.Fatalf("newWebhookHostPolicy() error = %v", err)
	}
	sender := &WebhookSender{policy: policy}

	raw := json.RawMessage(`{"url":"https://evil.example/hook"}`)
	err = sender.Send(t.Context(), raw, Message{})
	if err == nil {
		t.Fatal("send to a host outside the allowlist succeeded")
	}
}

func TestRegistryValidatesWebhookHostPolicyAtCreation(t *testing.T) {
	registry, err := NewRegistryWithPolicy(nil, []string{"hooks.example.com"})
	if err != nil {
		t.Fatalf("NewRegistryWithPolicy() error = %v", err)
	}

	if err := registry.ValidateConfig(model.ChannelTypeWebhook, json.RawMessage(`{"url":"https://hooks.example.com/x"}`)); err != nil {
		t.Fatalf("allowed config rejected: %v", err)
	}
	if err := registry.ValidateConfig(model.ChannelTypeWebhook, json.RawMessage(`{"url":"https://other.example.com/x"}`)); err == nil {
		t.Fatal("config outside the allowlist was accepted")
	}
}
