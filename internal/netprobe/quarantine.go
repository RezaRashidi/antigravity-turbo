package netprobe

import (
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

const proxyQuarantineTTL = 45 * time.Second

var (
	quarantineMu    sync.Mutex
	quarantinedURLs = map[string]time.Time{}
)

func normalizeProxyKey(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	u, err := url.Parse(s)
	if err != nil || u.Host == "" {
		return strings.ToLower(s)
	}
	return strings.ToLower(u.Scheme + "://" + u.Host)
}

// ReportProxyFailure temporarily quarantines an auto-discovered proxy URL after a transport/connect failure
// so ResolveProxyFunc rotates to the next candidate or falls back to direct connectivity.
func ReportProxyFailure(proxyRaw string) {
	key := normalizeProxyKey(proxyRaw)
	if key == "" {
		return
	}
	quarantineMu.Lock()
	quarantinedURLs[key] = time.Now().Add(proxyQuarantineTTL)
	quarantineMu.Unlock()
	resetSafeTransportPool()
}

// ReportProxySuccess clears any active quarantine entry for proxyRaw.
func ReportProxySuccess(proxyRaw string) {
	key := normalizeProxyKey(proxyRaw)
	if key == "" {
		return
	}
	quarantineMu.Lock()
	delete(quarantinedURLs, key)
	quarantineMu.Unlock()
}

// IsProxyQuarantined reports whether proxyRaw is currently quarantined due to recent transport failures.
func IsProxyQuarantined(proxyRaw string) bool {
	key := normalizeProxyKey(proxyRaw)
	if key == "" {
		return false
	}
	now := time.Now()
	quarantineMu.Lock()
	defer quarantineMu.Unlock()
	exp, ok := quarantinedURLs[key]
	if !ok {
		return false
	}
	if !now.Before(exp) {
		delete(quarantinedURLs, key)
		return false
	}
	return true
}

// ResetProxyQuarantine clears all temporary proxy quarantine entries.
func ResetProxyQuarantine() {
	quarantineMu.Lock()
	clear(quarantinedURLs)
	quarantineMu.Unlock()
}

// CurrentAutoProxyURL returns the currently active auto-discovered proxy URL (if any) for failure reporting.
func CurrentAutoProxyURL() string {
	mode, rawURL := readProxyConfig()
	if mode != "" && mode != "auto" {
		return ""
	}
	if rawURL != "" {
		return ""
	}
	pFn := ResolveProxyFunc()
	if pFn == nil {
		return ""
	}
	req, err := http.NewRequest(http.MethodGet, "https://daily-cloudcode-pa.googleapis.com", nil)
	if err != nil {
		return ""
	}
	u, err := pFn(req)
	if err != nil || u == nil || u.Host == "" {
		return ""
	}
	return u.String()
}

func candidateDialURL(c Candidate) string {
	if strings.TrimSpace(c.rawURL) != "" {
		return strings.TrimSpace(c.rawURL)
	}
	return strings.TrimSpace(c.URL)
}
