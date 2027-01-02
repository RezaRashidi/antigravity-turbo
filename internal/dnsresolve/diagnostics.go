package dnsresolve

import (
	"net"
	"strings"
)

// RouteKind classification values returned on HostProbeResult for DNS & Custom Host diagnostics.
const (
	RouteKindSNIProxy     = "sni_proxy"
	RouteKindCustomHost   = "custom_host"
	RouteKindGoogleDirect = "google_direct"
	RouteKindSinkhole     = "sinkhole"
	RouteKindError        = "error"
)

var googleDirectCIDRs = mustParseCIDRs([]string{
	"142.250.0.0/15",
	"172.217.0.0/16",
	"216.58.192.0/19",
	"74.125.0.0/16",
	"209.85.128.0/17",
	"108.177.0.0/17",
	"64.233.160.0/19",
	"173.194.0.0/16",
	"216.239.32.0/19",
	"34.0.0.0/8",
	"35.184.0.0/13",
	"2607:f8b0::/32",
	"2a00:1450::/32",
})

var knownSNIProviders = []struct {
	name string
	nets []*net.IPNet
}{
	{
		name: "Shecan",
		nets: mustParseCIDRs([]string{"178.22.122.0/24", "185.51.200.0/24"}),
	},
	{
		name: "Electro",
		nets: mustParseCIDRs([]string{"78.157.42.0/24"}),
	},
}

func mustParseCIDRs(raw []string) []*net.IPNet {
	out := make([]*net.IPNet, 0, len(raw))
	for _, s := range raw {
		if _, n, err := net.ParseCIDR(s); err == nil && n != nil {
			out = append(out, n)
		}
	}
	return out
}

// DefaultProbeDomains returns the core Antigravity/Google domains inspected during DNS & Host IP diagnostics.
func DefaultProbeDomains() []string {
	return []string{
		"daily-cloudcode-pa.googleapis.com",
		"oauth2.googleapis.com",
		"accounts.google.com",
		"www.googleapis.com",
	}
}

func isGoogleHostname(host string) bool {
	h := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
	return h == "googleapis.com" || strings.HasSuffix(h, ".googleapis.com") ||
		h == "google.com" || strings.HasSuffix(h, ".google.com") ||
		h == "gvt1.com" || strings.HasSuffix(h, ".gvt1.com") ||
		h == "googleusercontent.com" || strings.HasSuffix(h, ".googleusercontent.com")
}

func isGoogleDirectIP(ip net.IP) bool {
	if ip == nil {
		return false
	}
	for _, n := range googleDirectCIDRs {
		if n.Contains(ip) {
			return true
		}
	}
	return false
}

func matchKnownSNIProvider(ip net.IP) string {
	if ip == nil {
		return ""
	}
	for _, p := range knownSNIProviders {
		for _, n := range p.nets {
			if n.Contains(ip) {
				return p.name
			}
		}
	}
	return ""
}

// ClassifyResolvedIPs explains where a resolved domain is routed so users can immediately verify
// whether an anti-sanction DNS is rewriting Google domains to an SNI proxy IP or returning direct Google IPs.
func ClassifyResolvedIPs(host string, ips []net.IP, isCustomHost bool) (routeKind, routeHint string) {
	if len(ips) == 0 {
		return RouteKindError, "No IP resolved"
	}
	for _, ip := range ips {
		if isIranianSinkholeIP(ip) {
			return RouteKindSinkhole, "ISP filter sinkhole (10.10.34.x) — switch to DoH/DoT/DoQ + Bootstrap IP"
		}
	}
	if isCustomHost {
		return RouteKindCustomHost, "Custom Host SNI IP override active (TLS SNI preserved)"
	}
	if isGoogleHostname(host) {
		allGoogle := true
		for _, ip := range ips {
			if !isGoogleDirectIP(ip) {
				allGoogle = false
				break
			}
		}
		if allGoogle {
			return RouteKindGoogleDirect, "Direct Google IP — anti-sanction DNS is NOT rewriting this domain (may 403 without VPN)"
		}
		if prov := matchKnownSNIProvider(ips[0]); prov != "" {
			return RouteKindSNIProxy, prov + " anti-sanction SNI proxy active"
		}
		return RouteKindSNIProxy, "Anti-sanction SNI proxy IP active (rewritten from Google IP)"
	}
	return RouteKindSNIProxy, "Resolved via custom DNS"
}
