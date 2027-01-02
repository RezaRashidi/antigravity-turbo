//go:build windows

package netprobe

import (
	"os"
	"strings"

	"github.com/RezaRashidi/antigravity-suite-manager/internal/redact"
	"golang.org/x/sys/windows/registry"
)

func osSystemProxies() []Candidate {
	var out []Candidate
	seen := map[string]bool{}
	add := func(label, rawURL, defScheme, source string) {
		verified, scheme, needsAuth, alive := verifySystemProxyCandidate(rawURL, defScheme)
		if !alive {
			return
		}
		dk := canonicalCandidateDedupKey(verified)
		if seen[dk] {
			return
		}
		seen[dk] = true
		if needsAuth && !strings.Contains(strings.ToLower(label), "auth") {
			label += " [auth]"
		}
		out = append(out, Candidate{
			Label:   label,
			URL:     redact.ProxyURL(verified),
			rawURL:  verified,
			Scheme:  scheme,
			Source:  source,
			Running: true,
		})
	}

	// Check environment variables first (consistent with Linux & macOS).
	for _, k := range []string{"HTTPS_PROXY", "https_proxy", "HTTP_PROXY", "http_proxy", "ALL_PROXY", "all_proxy"} {
		if val := strings.TrimSpace(os.Getenv(k)); val != "" {
			add("Env Proxy ("+k+")", val, "http", "env")
		}
	}

	k, err := registry.OpenKey(registry.CURRENT_USER, `Software\Microsoft\Windows\CurrentVersion\Internet Settings`, registry.QUERY_VALUE)
	if err != nil {
		return out
	}
	defer k.Close()

	enabled, _, err := k.GetIntegerValue("ProxyEnable")
	if err != nil || enabled == 0 {
		return out
	}
	srv, _, err := k.GetStringValue("ProxyServer")
	if err != nil || strings.TrimSpace(srv) == "" {
		return out
	}

	for _, part := range strings.Split(srv, ";") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		scheme := "http"
		hostPort := part
		if idx := strings.Index(part, "="); idx != -1 {
			proto := strings.ToLower(strings.TrimSpace(part[:idx]))
			hostPort = strings.TrimSpace(part[idx+1:])
			switch {
			case proto == "ftp":
				continue
			case strings.HasPrefix(proto, "socks"):
				scheme = "socks5"
			case proto == "http" || proto == "https":
				scheme = "http"
			default:
				continue
			}
		}
		safeLabel := redact.ProxyURL(hostPort)
		add("Windows System Proxy ("+safeLabel+")", hostPort, scheme, "wininet-registry")
	}
	return out
}
