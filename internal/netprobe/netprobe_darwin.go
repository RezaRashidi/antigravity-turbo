//go:build darwin

package netprobe

import (
	"context"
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
	if os.Getenv("ANTIGRAVITY_TEST") == "1" {
		return out
	}
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	if raw, err := exec.CommandContext(ctx, "scutil", "--proxy").Output(); err == nil && len(raw) > 0 {
		for _, c := range parseScutilProxyOutput(string(raw)) {
			verified, scheme, needsAuth, alive := verifySystemProxyCandidate(candidateDialURL(c), c.Scheme)
			if !alive {
				continue
			}
			dk := canonicalCandidateDedupKey(verified)
			if !seen[dk] {
				seen[dk] = true
				c.rawURL = verified
				c.URL = redact.ProxyURL(verified)
				c.Scheme = scheme
				if needsAuth && !strings.Contains(strings.ToLower(c.Label), "auth") {
					c.Label += " [auth]"
				}
				out = append(out, c)
			}
		}
	}
	return out
}
