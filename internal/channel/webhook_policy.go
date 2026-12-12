package channel

import (
	"fmt"
	"net"
	"strings"
)

// webhookHostPolicy restricts webhook targets to an operator-provided host
// allowlist. Entries can be exact hostnames, *.example.com wildcards, IP
// addresses or CIDR ranges. Ports are ignored; the URL hostname is compared.
type webhookHostPolicy struct {
	rules []webhookHostRule
}

type webhookHostRule struct {
	host     string
	wildcard bool
	ip       net.IP
	network  *net.IPNet
}

func newWebhookHostPolicy(entries []string) (*webhookHostPolicy, error) {
	if len(entries) == 0 {
		return nil, nil
	}

	policy := &webhookHostPolicy{}
	for _, raw := range entries {
		entry := strings.ToLower(strings.TrimSpace(raw))
		if entry == "" {
			continue
		}
		if strings.HasPrefix(entry, "[") && strings.HasSuffix(entry, "]") {
			entry = strings.TrimSuffix(strings.TrimPrefix(entry, "["), "]")
		}

		if _, network, err := net.ParseCIDR(entry); err == nil {
			policy.rules = append(policy.rules, webhookHostRule{network: network})
			continue
		}
		if ip := net.ParseIP(entry); ip != nil {
			policy.rules = append(policy.rules, webhookHostRule{ip: ip})
			continue
		}

		wildcard := false
		host := entry
		if strings.HasPrefix(host, "*.") {
			wildcard = true
			host = host[2:]
		}
		if !validWebhookHostname(host) {
			return nil, fmt.Errorf("invalid webhook allowed host %q: must be a hostname, *.hostname, IP address or CIDR", raw)
		}
		policy.rules = append(policy.rules, webhookHostRule{host: host, wildcard: wildcard})
	}

	if len(policy.rules) == 0 {
		return nil, nil
	}
	return policy, nil
}

func (p *webhookHostPolicy) allows(host string) bool {
	if p == nil {
		return true
	}

	host = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
	if host == "" {
		return false
	}
	ip := net.ParseIP(host)

	for _, rule := range p.rules {
		switch {
		case rule.network != nil:
			if ip != nil && rule.network.Contains(ip) {
				return true
			}
		case rule.ip != nil:
			if ip != nil && rule.ip.Equal(ip) {
				return true
			}
		case rule.wildcard:
			if strings.HasSuffix(host, "."+rule.host) {
				return true
			}
		default:
			if host == rule.host {
				return true
			}
		}
	}
	return false
}

func (p *webhookHostPolicy) validate(cfg webhookConfig) error {
	if p == nil || p.allows(cfg.hostname) {
		return nil
	}
	return fmt.Errorf("webhook config: host %q is not allowed by NOTIFY_WEBHOOK_ALLOWED_HOSTS", cfg.hostname)
}

func validWebhookHostname(host string) bool {
	if host == "" || len(host) > 253 {
		return false
	}
	if strings.HasPrefix(host, ".") || strings.HasSuffix(host, ".") {
		return false
	}

	for _, label := range strings.Split(host, ".") {
		if label == "" || len(label) > 63 {
			return false
		}
		for i := 0; i < len(label); i++ {
			c := label[i]
			if (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-' {
				continue
			}
			return false
		}
		if label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
	}
	return true
}
