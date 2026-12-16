package channel

import (
	"encoding/json"
	"net"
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

func TestWebhookPolicyBlocksPrivateTargetsByDefault(t *testing.T) {
	registry, err := NewRegistryWithPolicy(nil, nil)
	if err != nil {
		t.Fatalf("NewRegistryWithPolicy() error = %v", err)
	}
	for _, raw := range []string{
		`{"url":"http://127.0.0.1/hook"}`,
		`{"url":"http://[::1]/hook"}`,
		`{"url":"http://169.254.169.254/latest/meta-data"}`,
		`{"url":"http://10.0.0.5/hook"}`,
		`{"url":"http://192.168.1.10/hook"}`,
		`{"url":"http://100.100.100.200/latest/meta-data"}`,
		`{"url":"http://198.18.0.1/hook"}`,
		`{"url":"http://240.0.0.1/hook"}`,
	} {
		if err := registry.ValidateConfig(model.ChannelTypeWebhook, json.RawMessage(raw)); err == nil {
			t.Errorf("private target %s was accepted without an allowlist", raw)
		}
	}
	if err := registry.ValidateConfig(model.ChannelTypeWebhook, json.RawMessage(`{"url":"https://example.com/hook"}`)); err != nil {
		t.Fatalf("public hostname rejected: %v", err)
	}
}

func TestWebhookPolicyAllowsExplicitPrivateTargets(t *testing.T) {
	registry, err := NewRegistryWithPolicy(nil, []string{"127.0.0.1", "10.0.0.0/8"})
	if err != nil {
		t.Fatalf("NewRegistryWithPolicy() error = %v", err)
	}
	for _, raw := range []string{
		`{"url":"http://127.0.0.1/hook"}`,
		`{"url":"http://10.1.2.3/hook"}`,
	} {
		if err := registry.ValidateConfig(model.ChannelTypeWebhook, json.RawMessage(raw)); err != nil {
			t.Errorf("allowlisted target %s rejected: %v", raw, err)
		}
	}
}

func TestWebhookPolicyResolvesPrivateNamesAtDialTime(t *testing.T) {
	policy, err := newWebhookHostPolicy(nil)
	if err != nil {
		t.Fatalf("newWebhookHostPolicy() error = %v", err)
	}
	for _, address := range []string{"127.0.0.1:8080", "localhost:8080", "[::1]:8080"} {
		if _, err := policy.dialContext(t.Context(), "tcp", address); err == nil {
			t.Errorf("dialContext(%q) error = nil, want private-address rejection", address)
		}
	}
}

func TestIsPublicIP(t *testing.T) {
	public := []string{"8.8.8.8", "1.1.1.1", "2606:4700:4700::1111"}
	private := []string{
		"127.0.0.1", "10.0.0.1", "172.16.0.1", "192.168.0.1", "169.254.1.1",
		"100.64.0.1", "100.100.100.200", "192.0.2.1", "198.18.0.1", "240.0.0.1",
		"::1", "fc00::1", "fe80::1", "0.0.0.0", "2001:db8::1", "64:ff9b::1",
	}
	for _, raw := range public {
		if !isPublicIP(net.ParseIP(raw)) {
			t.Errorf("isPublicIP(%s) = false, want true", raw)
		}
	}
	for _, raw := range private {
		if isPublicIP(net.ParseIP(raw)) {
			t.Errorf("isPublicIP(%s) = true, want false", raw)
		}
	}
}
