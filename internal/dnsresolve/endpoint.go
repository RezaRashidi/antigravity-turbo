// Package dnsresolve provides a multi-protocol custom DNS resolver (UDP, TCP, DoH, DoH3, DoT, DoQ, DNSCrypt)
// built on AdguardTeam/dnsproxy/upstream and miekg/dns with failover, TTL caching, and anti-poisoning guards.
package dnsresolve

import (
	"fmt"
	"net"
	"net/url"
	"strings"
	"time"
)

const (
	// MaxConfiguredServers limits configured DNS upstreams to prevent latency amplification.
	MaxConfiguredServers = 4
	defaultQueryTimeout  = 4 * time.Second
)

// Config configures a custom multi-protocol DNS resolver.
type Config struct {
	Servers           []string      `json:"dns_servers,omitempty"`
	Bootstrap         string        `json:"dns_bootstrap,omitempty"`
	PreferIPv4        bool          `json:"dns_prefer_ipv4"`
	Timeout           time.Duration `json:"-"`
	DialTimeout       time.Duration `json:"-"`
	AllowTestLoopback bool          `json:"-"`
	InsecureSkipTLS   bool          `json:"-"` // strictly for local httptest/TLS unit tests
}

// Preset describes a ready-to-use anti-sanction or encrypted public DNS preset.
type Preset struct {
	ID         string   `json:"id"`
	Label      string   `json:"label"`
	Protocol   string   `json:"protocol"`
	Servers    []string `json:"dns_servers"`
	Bootstrap  string   `json:"dns_bootstrap,omitempty"`
	PreferIPv4 bool     `json:"dns_prefer_ipv4"`
}

// Presets returns curated anti-sanction and encrypted DNS presets.
func Presets() []Preset {
	return []Preset{
		{ID: "shecan_udp", Label: "Shecan (UDP)", Protocol: "UDP", Servers: []string{"178.22.122.100", "185.51.200.2"}, PreferIPv4: true},
		{ID: "shecan_doh", Label: "Shecan (DoH)", Protocol: "DoH", Servers: []string{"https://free.shecan.ir/dns-query"}, Bootstrap: "178.22.122.100", PreferIPv4: true},
		{ID: "electro_udp", Label: "Electro (UDP)", Protocol: "UDP", Servers: []string{"78.157.42.100", "78.157.42.101"}, PreferIPv4: true},
		{ID: "cloudflare_doh", Label: "Cloudflare (DoH)", Protocol: "DoH", Servers: []string{"https://cloudflare-dns.com/dns-query"}, Bootstrap: "1.1.1.1", PreferIPv4: true},
		{ID: "cloudflare_dot", Label: "Cloudflare (DoT)", Protocol: "DoT", Servers: []string{"tls://1.1.1.1:853", "tls://1.0.0.1:853"}, PreferIPv4: true},
		{ID: "adguard_doq", Label: "AdGuard (DoQ)", Protocol: "DoQ", Servers: []string{"quic://dns.adguard-dns.com:853"}, Bootstrap: "94.140.14.14", PreferIPv4: true},
	}
}

func isDisallowedDNSServerIP(ip net.IP) bool {
	if ip == nil {
		return true
	}
	if ip4 := ip.To4(); ip4 != nil {
		ip = ip4
	}
	if ip.IsUnspecified() || ip.IsMulticast() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() {
		return true
	}
	if strings.EqualFold(ip.String(), "fd00:ec2::254") {
		return true
	}
	return false
}

func isMetadataHostname(host string) bool {
	h := strings.Trim(strings.ToLower(strings.TrimSpace(host)), "[]")
	return h == "metadata.google.internal" || h == "metadata.goog" || h == "instance-data" || h == "metadata"
}

// NormalizeEndpoint validates a DNS server endpoint and returns its canonical upstream string and protocol label.
// Supports bare IPs, udp://, tcp://, https:// (DoH), h3:// (DoH3), tls:// (DoT), quic:// (DoQ), and sdns:// (DNSCrypt).
func NormalizeEndpoint(raw string) (canonical string, proto string, err error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", "", fmt.Errorf("DNS server address is required")
	}
	if strings.ContainsAny(s, " \t\r\n") {
		return "", "", fmt.Errorf("invalid DNS server %q: whitespace not allowed", raw)
	}
	low := strings.ToLower(s)

	if strings.HasPrefix(low, "sdns://") {
		if len(s) < 12 {
			return "", "", fmt.Errorf("invalid DNSCrypt stamp %q", raw)
		}
		return s, "DNSCrypt", nil
	}

	// Bare IP (IPv4 or IPv6) or IP:port without scheme -> plain UDP DNS.
	if !strings.Contains(s, "://") {
		if ip := net.ParseIP(strings.Trim(s, "[]")); ip != nil {
			if isDisallowedDNSServerIP(ip) {
				return "", "", fmt.Errorf("disallowed DNS server IP %s", ip.String())
			}
			return net.JoinHostPort(ip.String(), "53"), "UDP", nil
		}
		if h, p, spErr := net.SplitHostPort(s); spErr == nil {
			cleanH := strings.Trim(strings.TrimSpace(h), "[]")
			if cleanH == "" || p == "" {
				return "", "", fmt.Errorf("invalid DNS address %q", raw)
			}
			if isMetadataHostname(cleanH) {
				return "", "", fmt.Errorf("refusing metadata DNS host %q", cleanH)
			}
			if ip := net.ParseIP(cleanH); ip != nil && isDisallowedDNSServerIP(ip) {
				return "", "", fmt.Errorf("disallowed DNS server IP %s", ip.String())
			}
			return net.JoinHostPort(cleanH, p), "UDP", nil
		}
		return "", "", fmt.Errorf("invalid DNS server %q (use IP, udp://, tcp://, https://, h3://, tls://, quic://, or sdns://)", raw)
	}

	u, uErr := url.Parse(s)
	if uErr != nil || u == nil || strings.TrimSpace(u.Host) == "" {
		return "", "", fmt.Errorf("invalid DNS server URL %q", raw)
	}
	host := strings.Trim(strings.TrimSpace(u.Hostname()), "[]")
	if host == "" || isMetadataHostname(host) {
		return "", "", fmt.Errorf("refusing invalid or metadata DNS host %q", raw)
	}
	if ip := net.ParseIP(host); ip != nil && isDisallowedDNSServerIP(ip) {
		return "", "", fmt.Errorf("disallowed DNS server IP %s", ip.String())
	}

	scheme := strings.ToLower(strings.TrimSpace(u.Scheme))
	switch scheme {
	case "udp":
		port := u.Port()
		if port == "" {
			port = "53"
		}
		return net.JoinHostPort(host, port), "UDP", nil
	case "tcp":
		port := u.Port()
		if port == "" {
			port = "53"
		}
		return "tcp://" + net.JoinHostPort(host, port), "TCP", nil
	case "https":
		if u.Path == "" || u.Path == "/" {
			u.Path = "/dns-query"
		}
		return u.String(), "DoH", nil
	case "h3":
		if u.Path == "" || u.Path == "/" {
			u.Path = "/dns-query"
		}
		return u.String(), "DoH3", nil
	case "tls":
		port := u.Port()
		if port == "" {
			port = "853"
		}
		return "tls://" + net.JoinHostPort(host, port), "DoT", nil
	case "quic":
		port := u.Port()
		if port == "" {
			port = "853"
		}
		return "quic://" + net.JoinHostPort(host, port), "DoQ", nil
	default:
		return "", "", fmt.Errorf("unsupported DNS protocol %q (supported: udp, tcp, https, h3, tls, quic, sdns)", scheme)
	}
}

// NormalizeServers cleans, deduplicates, and validates a list of DNS server endpoints.
func NormalizeServers(servers []string) ([]string, error) {
	seen := make(map[string]bool, len(servers))
	out := make([]string, 0, len(servers))
	for _, raw := range servers {
		for _, part := range strings.Split(raw, ",") {
			p := strings.TrimSpace(part)
			if p == "" {
				continue
			}
			canon, _, err := NormalizeEndpoint(p)
			if err != nil {
				return nil, err
			}
			if !seen[canon] {
				seen[canon] = true
				out = append(out, canon)
				if len(out) >= MaxConfiguredServers {
					return out, nil
				}
			}
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("at least one DNS server is required")
	}
	return out, nil
}

// ValidateBootstrap validates an optional bootstrap DNS IP/address used to resolve DoH/DoT/DoQ server hostnames.
func ValidateBootstrap(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", nil
	}
	clean := strings.TrimPrefix(strings.TrimPrefix(strings.ToLower(s), "udp://"), "tcp://")
	host := clean
	port := "53"
	if h, p, err := net.SplitHostPort(clean); err == nil {
		host = h
		port = p
	}
	ip := net.ParseIP(strings.Trim(host, "[]"))
	if ip == nil {
		return "", fmt.Errorf("bootstrap DNS must be a valid IP address (got %q)", raw)
	}
	if isDisallowedDNSServerIP(ip) {
		return "", fmt.Errorf("disallowed bootstrap DNS IP %s", ip.String())
	}
	if strings.HasPrefix(strings.ToLower(s), "tcp://") {
		return "tcp://" + net.JoinHostPort(ip.String(), port), nil
	}
	return net.JoinHostPort(ip.String(), port), nil
}

// Summary formats a concise, redacted display summary for configured DNS servers (e.g. "dns://178.22.122.100 (UDP) +1").
func Summary(servers []string) string {
	norm, err := NormalizeServers(servers)
	if err != nil || len(norm) == 0 {
		return "dns://unconfigured"
	}
	first, proto, err := NormalizeEndpoint(norm[0])
	if err != nil {
		return "dns://invalid"
	}
	disp := first
	if strings.Contains(first, "://") {
		if u, uErr := url.Parse(first); uErr == nil && u.Hostname() != "" {
			disp = u.Hostname()
		}
	} else if h, p, spErr := net.SplitHostPort(first); spErr == nil && p == "53" {
		disp = h
	}
	if len(norm) > 1 {
		return fmt.Sprintf("dns://%s (%s) +%d", disp, proto, len(norm)-1)
	}
	return fmt.Sprintf("dns://%s (%s)", disp, proto)
}

func isIranianSinkholeIP(ip net.IP) bool {
	ip4 := ip.To4()
	if ip4 == nil {
		return false
	}
	return ip4[0] == 10 && ip4[1] == 10 && ip4[2] == 34 && (ip4[3] >= 34 && ip4[3] <= 36)
}

// IsDisallowedTargetIP returns true if a DNS-resolved target IP must never be dialed (SSRF or ISP sinkhole).
func IsDisallowedTargetIP(ip net.IP, allowLoopback bool) bool {
	if ip == nil {
		return true
	}
	if ip4 := ip.To4(); ip4 != nil {
		ip = ip4
	}
	if allowLoopback && ip.IsLoopback() {
		return false
	}
	if isIranianSinkholeIP(ip) {
		return true
	}
	return ip.IsLoopback() ||
		ip.IsPrivate() ||
		ip.IsUnspecified() ||
		ip.IsLinkLocalUnicast() ||
		ip.IsLinkLocalMulticast() ||
		ip.IsMulticast() ||
		strings.EqualFold(ip.String(), "fd00:ec2::254")
}
