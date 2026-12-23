package channel

import (
	"context"
	"fmt"
	"net"
	"strings"
	"time"
)

// webhookHostPolicy restricts webhook targets. When the operator provides an
// allowlist, only matching hosts are permitted (including private addresses
// explicitly listed by the operator). Without an allowlist, all public hosts
// are allowed and private, loopback, link-local and other non-global addresses
// are rejected at config time or dial time.
type webhookHostPolicy struct {
	rules      []webhookHostRule
	restricted bool
}

type webhookHostRule struct {
	host     string
	wildcard bool
	ip       net.IP
	network  *net.IPNet
}

func newWebhookHostPolicy(entries []string) (*webhookHostPolicy, error) {
	policy := &webhookHostPolicy{restricted: len(entries) > 0}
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

	policy.restricted = len(policy.rules) > 0
	return policy, nil
}

func (p *webhookHostPolicy) allows(host string) bool {
	if p == nil || !p.restricted {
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
	if err := p.validateHost(cfg.hostname); err != nil {
		return fmt.Errorf("webhook config: %w", err)
	}
	return nil
}

// validateHost applies the shared outbound host policy used by webhooks and the
// IM push bridge.
func (p *webhookHostPolicy) validateHost(hostname string) error {
	if p != nil && p.restricted {
		if !p.allows(hostname) {
			return fmt.Errorf("host %q is not allowed by NOTIFY_WEBHOOK_ALLOWED_HOSTS", hostname)
		}
		return nil
	}

	// Without an explicit allowlist only public addresses are permitted.
	// Hostnames are checked again after DNS resolution in dialContext.
	if ip := net.ParseIP(hostname); ip != nil && !isPublicIP(ip) {
		return fmt.Errorf("host %q is private or reserved; add it to NOTIFY_WEBHOOK_ALLOWED_HOSTS to permit it", hostname)
	}
	return nil
}

// dialContext enforces the SSRF policy at connection time. For unrestricted
// policies it resolves the host itself and dials only a validated public IP,
// which prevents a DNS name from rebinding to a private address between
// validation and connection.
func (p *webhookHostPolicy) dialContext(ctx context.Context, network, address string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, fmt.Errorf("parse webhook address %q: %w", address, err)
	}

	dialer := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
	if p != nil && p.restricted {
		if !p.allows(host) {
			return nil, fmt.Errorf("host %q is not allowed by NOTIFY_WEBHOOK_ALLOWED_HOSTS", host)
		}
		return dialer.DialContext(ctx, network, address)
	}

	if ip := net.ParseIP(host); ip != nil {
		if !isPublicIP(ip) {
			return nil, fmt.Errorf("host %q is private or reserved; add it to NOTIFY_WEBHOOK_ALLOWED_HOSTS to permit it", host)
		}
		return dialer.DialContext(ctx, network, address)
	}

	ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return nil, fmt.Errorf("resolve host %q: %w", host, err)
	}

	var dialErr error
	for _, resolved := range ips {
		if !isPublicIP(resolved.IP) {
			continue
		}
		conn, err := dialer.DialContext(ctx, network, net.JoinHostPort(resolved.IP.String(), port))
		if err == nil {
			return conn, nil
		}
		dialErr = err
	}
	if dialErr != nil {
		return nil, fmt.Errorf("dial host %q: %w", host, dialErr)
	}
	return nil, fmt.Errorf("host %q resolves only to private or reserved addresses; add it to NOTIFY_WEBHOOK_ALLOWED_HOSTS to permit it", host)
}

var nonPublicIPBlocks = mustParseIPBlocks(
	// IPv4 special-purpose ranges not fully covered by net.IP.IsPrivate.
	"0.0.0.0/8",
	"100.64.0.0/10", // carrier-grade NAT, includes some cloud metadata endpoints
	"192.0.0.0/24",
	"192.0.2.0/24",
	"192.88.99.0/24",
	"198.18.0.0/15",
	"198.51.100.0/24",
	"203.0.113.0/24",
	"240.0.0.0/4",
	// IPv6 special-purpose ranges not fully covered by net.IP.IsPrivate.
	"64:ff9b::/96",
	"64:ff9b:1::/48",
	"100::/64",
	"2001:2::/48",
	"2001:10::/28",
	"2001:db8::/32",
)

func mustParseIPBlocks(raw ...string) []*net.IPNet {
	blocks := make([]*net.IPNet, 0, len(raw))
	for _, entry := range raw {
		_, block, err := net.ParseCIDR(entry)
		if err != nil {
			panic(fmt.Sprintf("invalid built-in IP block %q: %v", entry, err))
		}
		blocks = append(blocks, block)
	}
	return blocks
}

func isPublicIP(ip net.IP) bool {
	if ip == nil {
		return false
	}
	if ip4 := ip.To4(); ip4 != nil {
		ip = ip4
	}
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsUnspecified() ||
		ip.IsMulticast() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() {
		return false
	}
	if !ip.IsGlobalUnicast() {
		return false
	}
	for _, block := range nonPublicIPBlocks {
		if block.Contains(ip) {
			return false
		}
	}
	return true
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
