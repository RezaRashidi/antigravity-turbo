//go:build !windows && !darwin

package netprobe

import (
	"os"
	"strings"

	"github.com/RezaRashidi/antigravity-suite-manager/internal/redact"
)

func osSystemProxies() []Candidate {
	var out []Candidate
	seen := map[string]bool{}
	for _, k := range []string{"HTTPS_PROXY", "https_proxy", "HTTP_PROXY", "http_proxy", "ALL_PROXY", "all_proxy"} {
		val := strings.TrimSpace(os.Getenv(k))
		if val == "" {
			continue
		}
		verified, scheme, needsAuth, alive := verifySystemProxyCandidate(val, "http")
		if !alive {
			continue
		}
		dk := canonicalCandidateDedupKey(verified)
		if seen[dk] {
			continue
		}
		seen[dk] = true
		lbl := "Env Proxy (" + k + ")"
		if needsAuth {
			lbl += " [auth]"
		}
		out = append(out, Candidate{
			Label:   lbl,
			URL:     redact.ProxyURL(verified),
			rawURL:  verified,
			Scheme:  scheme,
			Source:  "env",
			Running: true,
		})
	}
	return out
}
