//go:build darwin

package netprobe

import (
	"context"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"time"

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
	if os.Getenv("ANTIGRAVITY_TEST") == "1" {
		return out
	}
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	if raw, err := exec.CommandContext(ctx, "scutil", "--proxy").Output(); err == nil && len(raw) > 0 {
		for _, c := range parseScutilProxyOutput(string(raw)) {
			if !seen[c.rawURL] {
				seen[c.rawURL] = true
				out = append(out, c)
			}
		}
	}
	return out
}
