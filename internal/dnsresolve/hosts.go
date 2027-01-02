package dnsresolve

import (
	"context"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"
)

// MaxHostRules caps per-domain static host override rules.
const MaxHostRules = 64

// HostRule maps one exact hostname or wildcard pattern (e.g. "*.googleapis.com") to a target IP.
type HostRule struct {
	Pattern string `json:"pattern"`
	IP      string `json:"ip"`
}

// HostsConfig configures static SNI-proxy / custom host IP overrides for Antigravity endpoints.
type HostsConfig struct {
	DefaultIP         string        `json:"host_ip,omitempty"`
	Rules             []HostRule    `json:"host_rules,omitempty"`
	ExcludeHosts      []string      `json:"-"`
	DialTimeout       time.Duration `json:"-"`
	AllowTestLoopback bool          `json:"-"`
}

var defaultAntigravityHostPatterns = []string{
	"*.googleapis.com",
	"accounts.google.com",
	"*.gvt1.com",
	"dl.google.com",
	"*.googleusercontent.com",
	"github.com",
	"api.github.com",
	"*.githubusercontent.com",
}

// DefaultAntigravityHostPatterns returns the default domain patterns mapped when a single Host SNI IP is configured.
func DefaultAntigravityHostPatterns() []string {
	out := make([]string, len(defaultAntigravityHostPatterns))
	copy(out, defaultAntigravityHostPatterns)
	return out
}

// NormalizeHostIP validates an optional single SNI-proxy target IP (blocking loopback, private, link-local, sinkhole).
func NormalizeHostIP(raw string, allowTestLoopback bool) (string, error) {
	s := strings.Trim(strings.TrimSpace(raw), "[]")
	if s == "" {
		return "", nil
	}
	ip := net.ParseIP(s)
	if ip == nil {
		return "", fmt.Errorf("invalid host IP %q (must be a valid IPv4 or IPv6 address)", raw)
	}
	if IsDisallowedTargetIP(ip, allowTestLoopback) {
		return "", fmt.Errorf("disallowed host target IP %s (loopback, private, link-local, and sinkhole IPs are blocked)", ip.String())
	}
	if ip4 := ip.To4(); ip4 != nil {
		return ip4.String(), nil
	}
	return ip.String(), nil
}

func normalizeHostPattern(raw string) (string, error) {
	p := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(raw)), ".")
	if p == "" {
		return "", fmt.Errorf("empty host pattern")
	}
	if strings.ContainsAny(p, " \t\r\n/:@?#") {
		return "", fmt.Errorf("invalid host pattern %q", raw)
	}
	if p == "*" {
		return "", fmt.Errorf("wildcard '*' alone is not allowed; specify a domain or '*.googleapis.com'")
	}
	check := strings.TrimPrefix(p, "*.")
	if check == "" || !strings.Contains(check, ".") || strings.Contains(check, "*") {
		return "", fmt.Errorf("invalid host pattern %q (use domain or *.domain.tld)", raw)
	}
	if check == "localhost" || strings.HasSuffix(check, ".localhost") || strings.HasSuffix(check, ".local") || strings.HasSuffix(check, ".internal") {
		return "", fmt.Errorf("refusing local/internal host pattern %q", raw)
	}
	return p, nil
}

// ParseHostRuleLines parses /etc/hosts lines ("IP domain [domain2]") or "domain=IP" / "domain -> IP" rules.
func ParseHostRuleLines(lines []string, allowTestLoopback bool) ([]HostRule, error) {
	var out []HostRule
	seen := map[string]bool{}
	addRule := func(pat, ipRaw string) error {
		normPat, err := normalizeHostPattern(pat)
		if err != nil {
			return err
		}
		normIP, err := NormalizeHostIP(ipRaw, allowTestLoopback)
		if err != nil {
			return err
		}
		if normIP == "" {
			return fmt.Errorf("missing IP for host pattern %q", pat)
		}
		if !seen[normPat] {
			if len(out) >= MaxHostRules {
				return fmt.Errorf("too many custom host rules (max %d)", MaxHostRules)
			}
			seen[normPat] = true
			out = append(out, HostRule{Pattern: normPat, IP: normIP})
		}
		return nil
	}

	for _, rawBlock := range lines {
		for _, rawLine := range strings.Split(rawBlock, "\n") {
			line := strings.TrimSpace(rawLine)
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			if idx := strings.IndexByte(line, '#'); idx >= 0 {
				line = strings.TrimSpace(line[:idx])
				if line == "" {
					continue
				}
			}
			if strings.Contains(line, "->") {
				left, right, _ := strings.Cut(line, "->")
				if err := addRule(left, right); err != nil {
					return nil, err
				}
				continue
			}
			if strings.Contains(line, "=") {
				left, right, _ := strings.Cut(line, "=")
				if err := addRule(left, right); err != nil {
					return nil, err
				}
				continue
			}
			fields := strings.Fields(line)
			if len(fields) < 2 {
				return nil, fmt.Errorf("invalid host rule %q (use 'IP domain' or 'domain=IP')", rawLine)
			}
			// Accept both "IP domain..." (/etc/hosts order) and "domain IP".
			if net.ParseIP(strings.Trim(fields[0], "[]")) != nil {
				for _, dom := range fields[1:] {
					if err := addRule(dom, fields[0]); err != nil {
						return nil, err
					}
				}
			} else if len(fields) == 2 && net.ParseIP(strings.Trim(fields[1], "[]")) != nil {
				if err := addRule(fields[0], fields[1]); err != nil {
					return nil, err
				}
			} else {
				return nil, fmt.Errorf("invalid host rule %q (expected valid IP and domain)", rawLine)
			}
		}
	}
	return out, nil
}

// FormatHostRuleLines formats HostRules as canonical "IP pattern" lines for UI textareas.
func FormatHostRuleLines(rules []HostRule) []string {
	out := make([]string, 0, len(rules))
	for _, r := range rules {
		if r.IP != "" && r.Pattern != "" {
			out = append(out, r.IP+" "+r.Pattern)
		}
	}
	return out
}

// HostsSummary returns a concise display label for custom SNI host IP routing.
func HostsSummary(defaultIP string, rules []HostRule) string {
	ip := strings.TrimSpace(defaultIP)
	switch {
	case ip != "" && len(rules) > 0:
		return fmt.Sprintf("hosts://%s (+%d rules)", ip, len(rules))
	case ip != "":
		return fmt.Sprintf("hosts://%s (SNI)", ip)
	case len(rules) == 1:
		return fmt.Sprintf("hosts://%s -> %s", rules[0].Pattern, rules[0].IP)
	case len(rules) > 1:
		return fmt.Sprintf("hosts://%s (%d rules)", rules[0].IP, len(rules))
	default:
		return "hosts://unconfigured"
	}
}

func matchHostPattern(pattern, host string) bool {
	if pattern == host {
		return true
	}
	if strings.HasPrefix(pattern, "*.") {
		base := pattern[2:]
		return host == base || strings.HasSuffix(host, "."+base)
	}
	return false
}

// HostsResolver maps Antigravity/Google hostnames to configured SNI-proxy target IPs while preserving TLS SNI.
// Enterprise Hub hosts and local/LAN hostnames are strictly excluded.
type HostsResolver struct {
	defaultIP         net.IP
	defaultIPStr      string
	rules             []HostRule
	ruleIPs           []net.IP
	excluded          map[string]bool
	dialTimeout       time.Duration
	allowTestLoopback bool
}

// NewHostsResolver validates and constructs a HostsResolver.
func NewHostsResolver(cfg HostsConfig) (*HostsResolver, error) {
	normDef, err := NormalizeHostIP(cfg.DefaultIP, cfg.AllowTestLoopback)
	if err != nil {
		return nil, err
	}
	var normRules []HostRule
	var ruleIPs []net.IP
	for _, r := range cfg.Rules {
		pat, pErr := normalizeHostPattern(r.Pattern)
		if pErr != nil {
			return nil, pErr
		}
		ipStr, iErr := NormalizeHostIP(r.IP, cfg.AllowTestLoopback)
		if iErr != nil {
			return nil, iErr
		}
		if ipStr == "" {
			return nil, fmt.Errorf("missing IP for host pattern %q", r.Pattern)
		}
		normRules = append(normRules, HostRule{Pattern: pat, IP: ipStr})
		ruleIPs = append(ruleIPs, net.ParseIP(ipStr))
	}
	if normDef == "" && len(normRules) == 0 {
		return nil, fmt.Errorf("host target IP or at least one host rule is required")
	}
	dt := cfg.DialTimeout
	if dt <= 0 {
		dt = defaultDialSec
	}
	excl := make(map[string]bool, len(cfg.ExcludeHosts))
	for _, eh := range cfg.ExcludeHosts {
		h := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(eh)), ".")
		if h != "" {
			excl[h] = true
		}
	}
	var defIP net.IP
	if normDef != "" {
		defIP = net.ParseIP(normDef)
	}
	return &HostsResolver{
		defaultIP:         defIP,
		defaultIPStr:      normDef,
		rules:             normRules,
		ruleIPs:           ruleIPs,
		excluded:          excl,
		dialTimeout:       dt,
		allowTestLoopback: cfg.AllowTestLoopback,
	}, nil
}

// Summary returns a human-readable summary of the active HostsResolver.
func (h *HostsResolver) Summary() string {
	if h == nil {
		return "hosts://unconfigured"
	}
	return HostsSummary(h.defaultIPStr, h.rules)
}

// Match returns the mapped IP for host if matched by custom rules or DefaultIP patterns, otherwise (nil, false).
func (h *HostsResolver) Match(host string) (net.IP, bool) {
	if h == nil {
		return nil, false
	}
	clean := strings.TrimSuffix(strings.Trim(strings.ToLower(strings.TrimSpace(host)), "[]"), ".")
	if clean == "" || net.ParseIP(clean) != nil {
		return nil, false
	}
	if clean == "localhost" || strings.HasSuffix(clean, ".localhost") || strings.HasSuffix(clean, ".local") || strings.HasSuffix(clean, ".internal") {
		return nil, false
	}
	if h.excluded[clean] {
		return nil, false
	}
	for i, r := range h.rules {
		if matchHostPattern(r.Pattern, clean) {
			return cloneIPs([]net.IP{h.ruleIPs[i]})[0], true
		}
	}
	if h.defaultIP != nil {
		for _, pat := range defaultAntigravityHostPatterns {
			if matchHostPattern(pat, clean) {
				return cloneIPs([]net.IP{h.defaultIP})[0], true
			}
		}
	}
	return nil, false
}

// LookupIP resolves host using static SNI host overrides if matched, or OS DNS otherwise (with SSRF check).
func (h *HostsResolver) LookupIP(ctx context.Context, host string) ([]net.IP, LookupMeta, error) {
	if ip, ok := h.Match(host); ok {
		return []net.IP{ip}, LookupMeta{Server: ip.String(), Protocol: "Hosts/SNI"}, nil
	}
	clean := strings.TrimSuffix(strings.Trim(strings.ToLower(strings.TrimSpace(host)), "[]"), ".")
	if clean == "" {
		return nil, LookupMeta{}, fmt.Errorf("empty hostname")
	}
	if ip := net.ParseIP(clean); ip != nil {
		if IsDisallowedTargetIP(ip, h.allowTestLoopback) {
			return nil, LookupMeta{}, fmt.Errorf("refusing disallowed IP %s", ip.String())
		}
		return []net.IP{ip}, LookupMeta{Server: "literal", Protocol: "IP"}, nil
	}
	addrs, err := net.DefaultResolver.LookupIPAddr(ctx, clean)
	if err != nil {
		return nil, LookupMeta{}, err
	}
	var out []net.IP
	for _, a := range addrs {
		if !IsDisallowedTargetIP(a.IP, h.allowTestLoopback) {
			out = append(out, a.IP)
		}
	}
	if len(out) == 0 {
		return nil, LookupMeta{}, fmt.Errorf("no valid public IP for %q", host)
	}
	return out, LookupMeta{Server: "system", Protocol: "OS-DNS"}, nil
}

// DialContext dials the mapped SNI target IP while leaving TLS ServerName untouched.
func (h *HostsResolver) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, fmt.Errorf("invalid dial address %q: %w", addr, err)
	}
	if _, pErr := strconv.Atoi(port); pErr != nil {
		return nil, fmt.Errorf("invalid port in %q", addr)
	}
	ips, _, err := h.LookupIP(ctx, host)
	if err != nil {
		return nil, err
	}
	dialer := &net.Dialer{Timeout: h.dialTimeout, KeepAlive: 30 * time.Second}
	var lastErr error
	for _, ip := range ips {
		conn, dErr := dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
		if dErr == nil {
			return conn, nil
		}
		lastErr = dErr
	}
	return nil, lastErr
}

// Probe returns diagnostic mappings for each requested hostname.
func (h *HostsResolver) Probe(ctx context.Context, hosts []string) []HostProbeResult {
	out := make([]HostProbeResult, 0, len(hosts))
	for _, dom := range hosts {
		t0 := time.Now()
		if ip, matched := h.Match(dom); matched {
			rk, rh := ClassifyResolvedIPs(dom, []net.IP{ip}, true)
			out = append(out, HostProbeResult{
				Host:      dom,
				IPs:       []string{ip.String()},
				Server:    ip.String(),
				Protocol:  "Hosts/SNI",
				LatencyMs: time.Since(t0).Milliseconds(),
				RouteKind: rk,
				RouteHint: rh,
			})
			continue
		}
		ips, meta, err := h.LookupIP(ctx, dom)
		item := HostProbeResult{
			Host:      dom,
			Server:    meta.Server,
			Protocol:  meta.Protocol,
			LatencyMs: time.Since(t0).Milliseconds(),
		}
		if err != nil {
			item.Error = err.Error()
			item.RouteKind = RouteKindError
			item.RouteHint = err.Error()
		} else {
			for _, ip := range ips {
				item.IPs = append(item.IPs, ip.String())
			}
			item.RouteKind, item.RouteHint = ClassifyResolvedIPs(dom, ips, false)
		}
		out = append(out, item)
	}
	return out
}
