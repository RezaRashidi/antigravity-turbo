package netprobe

import (
	"fmt"
	"net/url"
	"strings"

	"github.com/RezaRashidi/antigravity-suite-manager/internal/redact"
)

// parseScutilProxyOutput parses macOS `scutil --proxy` key/value output into proxy candidates.
func parseScutilProxyOutput(raw string) []Candidate {
	vals := map[string]string{}
	for _, line := range strings.Split(raw, "\n") {
		k, v, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		vals[strings.TrimSpace(k)] = strings.TrimSpace(v)
	}
	var out []Candidate
	seen := map[string]bool{}
	add := func(label, scheme, host, port string) {
		host = strings.TrimSpace(host)
		port = strings.TrimSpace(port)
		if host == "" || port == "" || port == "0" {
			return
		}
		rawURL := fmt.Sprintf("%s://%s:%s", scheme, host, port)
		if seen[rawURL] {
			return
		}
		if u, err := url.Parse(rawURL); err == nil && isSelfRouterProxyURL(u) {
			return
		}
		seen[rawURL] = true
		out = append(out, Candidate{
			Label:   label,
			URL:     redact.ProxyURL(rawURL),
			rawURL:  rawURL,
			Scheme:  scheme,
			Source:  "macos_system",
			Running: true,
		})
	}
	if vals["SOCKSEnable"] == "1" {
		add("macOS System SOCKS Proxy", "socks5", vals["SOCKSProxy"], vals["SOCKSPort"])
	}
	if vals["HTTPSEnable"] == "1" {
		add("macOS System HTTPS Proxy", "http", vals["HTTPSProxy"], vals["HTTPSPort"])
	}
	if vals["HTTPEnable"] == "1" {
		add("macOS System HTTP Proxy", "http", vals["HTTPProxy"], vals["HTTPPort"])
	}
	return out
}
