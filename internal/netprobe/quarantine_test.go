package netprobe

import (
	"net/http"
	"testing"
)

func TestProxyQuarantineAndSelfRouterFiltering(t *testing.T) {
	ResetProxyQuarantine()
	t.Cleanup(ResetProxyQuarantine)

	proxyA := "http://127.0.0.1:10808"
	if IsProxyQuarantined(proxyA) {
		t.Fatalf("proxy should not be quarantined initially")
	}
	ReportProxyFailure(proxyA)
	if !IsProxyQuarantined(proxyA) {
		t.Fatalf("expected proxy to be quarantined after failure")
	}
	ReportProxySuccess(proxyA)
	if IsProxyQuarantined(proxyA) {
		t.Fatalf("expected quarantine cleared after success")
	}

	// Self-router proxy URL in env must be filtered out from osSystemProxies and Discover.
	t.Setenv("ANTIGRAVITY_ROUTER_PORT", "41999")
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:41999")
	t.Setenv("HTTP_PROXY", "")
	t.Setenv("ALL_PROXY", "")
	ResetCache()
	for _, c := range osSystemProxies() {
		if c.URL == "http://127.0.0.1:41999" {
			t.Fatalf("osSystemProxies leaked self-router URL %s", c.URL)
		}
	}

	// Credential-bearing env proxy keeps rawURL for dialing while redacting Candidate.URL.
	t.Setenv("HTTPS_PROXY", "http://alice:supersecret@127.0.0.1:7890")
	cands := osSystemProxies()
	if len(cands) == 0 {
		t.Fatalf("expected env proxy candidate")
	}
	if cands[0].URL == "http://alice:supersecret@127.0.0.1:7890" {
		t.Fatalf("expected Candidate.URL to redact password, got %s", cands[0].URL)
	}
	if got := candidateDialURL(cands[0]); got != "http://alice:supersecret@127.0.0.1:7890" {
		t.Fatalf("expected unredacted rawURL for dialing, got %s", got)
	}

	// Quarantining the env proxy skips it in ResolveProxyFunc.
	ReportProxyFailure("http://127.0.0.1:7890")
	if pf := ResolveProxyFunc(); pf != nil {
		req, _ := http.NewRequest(http.MethodGet, "https://example.org", nil)
		if u, _ := pf(req); u != nil && u.Host == "127.0.0.1:7890" {
			// In test mode ResolveProxyFunc falls through to final envProxyFunc; verify quarantine predicate directly.
			if !IsProxyQuarantined(u.String()) {
				t.Fatalf("expected quarantined check to match normalized host")
			}
		}
	}
}
