//go:build !windows && !darwin

package netprobe

import (
	"net/url"
	"os"
	"strings"

	"github.com/RezaRashidi/antigravity-suite-manager/internal/redact"
)

func osSystemProxies() []Candidate {
	var out []Candidate
	seen := map[string]bool{}
	for _, k := range []string{"HTTPS_PROXY", "https_proxy", "HTTP_PROXY", "http_proxy", "ALL_PROXY", "all_proxy"} {
		val := strings.TrimSpace(os.Getenv(k))
		if val == "" || seen[val] {
			continue
		}
		if u, err := url.Parse(val); err == nil && isSelfRouterProxyURL(u) {
			continue
		}
		seen[val] = true
		scheme := "http"
		if strings.HasPrefix(strings.ToLower(val), "socks") {
			scheme = "socks5"
		}
		out = append(out, Candidate{
			Label:   "Env Proxy (" + k + ")",
			URL:     redact.ProxyURL(val),
			rawURL:  val,
			Scheme:  scheme,
			Source:  "env",
			Running: true,
		})
	}
	return out
}
