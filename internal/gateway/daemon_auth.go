package gateway

import (
	"crypto/subtle"
	"net"
	"net/http"
	"net/url"
	"path"
	"strings"
)

func isCloudCodeLSPath(p string) bool {
	return strings.HasPrefix(p, "/v1internal:") || strings.HasPrefix(p, "/v1internal/") ||
		strings.HasPrefix(p, "/v1alpha:") || strings.HasPrefix(p, "/v1alpha/") ||
		strings.HasPrefix(p, "/v1beta:") || strings.HasPrefix(p, "/v1beta/") ||
		strings.HasPrefix(p, "/v1main:") || strings.HasPrefix(p, "/v1main/") ||
		strings.HasPrefix(p, "/gemini-native") || isAiCodeGRPCPath(p) || p == "/GetAvailableModels"
}

func hasDevUIStaticExt(p string) bool {
	if strings.HasPrefix(p, "/api/") || strings.HasPrefix(p, "/s/") || strings.HasPrefix(p, "/_auth/") {
		return false
	}
	for _, ext := range []string{".html", ".js", ".mjs", ".css", ".png", ".jpg", ".svg", ".ico", ".woff", ".woff2", ".ttf", ".wasm", ".mp3", ".json"} {
		if strings.HasSuffix(p, ext) {
			return true
		}
	}
	return false
}

func isDevUIPath(p string) bool {
	return p == "/" || strings.HasPrefix(p, "/assets/") || p == "/devui" || strings.HasPrefix(p, "/devui/") || hasDevUIStaticExt(p)
}

func cleanDaemonPath(raw string) string {
	norm := strings.ReplaceAll(strings.TrimSpace(raw), "\\", "/")
	if norm == "" {
		return "/"
	}
	if !strings.HasPrefix(norm, "/") {
		norm = "/" + norm
	}
	cleaned := path.Clean(norm)
	if cleaned == "." || cleaned == "" {
		return "/"
	}
	return cleaned
}

func hasTraversalOrUnsafePath(r *http.Request) bool {
	for _, raw := range []string{r.URL.Path, r.URL.RawPath} {
		if raw == "" {
			continue
		}
		if strings.Contains(raw, "\\") || strings.Contains(raw, "//") {
			return true
		}
		low := strings.ToLower(raw)
		if strings.Contains(low, "%2e%2e") || strings.Contains(low, "%5c") {
			return true
		}
		for _, seg := range strings.Split(raw, "/") {
			if seg == ".." {
				return true
			}
		}
	}
	return false
}

// RouteScope classifies the access level required for a normalized path using prefix/segment boundaries.
func RouteScope(rawPath string) AccessScope {
	p := strings.TrimRight(cleanDaemonPath(rawPath), "/")
	if p == "" {
		p = "/"
	}
	if p == "/ui_bundle.js" {
		return ScopeLocalAdmin
	}
	switch {
	case p == "/health" || p == "/healthz":
		return ScopePublicHealth
	case p == "/s" || strings.HasPrefix(p, "/s/") || p == "/_auth" || strings.HasPrefix(p, "/_auth/") || p == "/_suite" || strings.HasPrefix(p, "/_suite/") || p == "/connect-websocket":
		return ScopeChatGuest
	case isCloudCodeLSPath(p) || isDevUIPath(p):
		return ScopeLocalLS
	default:
		return ScopeLocalAdmin
	}
}

func isLoopbackHost(raw string) bool {
	h := strings.TrimSpace(raw)
	if h == "" {
		return false
	}
	if host, _, err := net.SplitHostPort(h); err == nil {
		h = host
	}
	h = strings.Trim(strings.ToLower(h), "[]")
	return h == "127.0.0.1" || h == "localhost" || h == "::1"
}

func isAllowedLSHost(raw, orig string) bool {
	if raw == "" || isLoopbackHost(raw) {
		return true
	}
	if orig != "" {
		return false
	}
	h := strings.TrimSpace(raw)
	if host, _, err := net.SplitHostPort(h); err == nil {
		h = host
	}
	h = strings.ToLower(strings.TrimSpace(h))
	switch h {
	case "daily-cloudcode-pa.googleapis.com", "cloudcode-pa.googleapis.com", "generativelanguage.googleapis.com", "aicode.googleapis.com", "businessaicode.googleapis.com", "oauth2.googleapis.com":
		return true
	default:
		return false
	}
}

// isTrustedDesktopSchemeOrigin returns true ONLY for browser-forbidden desktop app schemes
// (Electron VS Code IDE workbench / webview / local app shells) that external web pages cannot spoof.
func isTrustedDesktopSchemeOrigin(orig string) bool {
	if orig == "" || strings.EqualFold(orig, "null") {
		return false
	}
	u, err := url.Parse(orig)
	if err != nil {
		return false
	}
	switch strings.ToLower(u.Scheme) {
	case "vscode-file", "vscode-webview", "file", "app":
		return true
	default:
		return false
	}
}

// isBlockedCrossSite rejects Sec-Fetch-Site: cross-site for non-local web origins,
// while permitting trusted Electron desktop schemes (vscode-file://, vscode-webview://, file://, app://)
// and verified loopback origins (http://localhost:*, http://127.0.0.1:*, http://[::1]:*) where
// Chromium marks localhost <-> 127.0.0.1 or vscode-file <-> 127.0.0.1 as cross-site.
// Non-local origins, "null", and missing Origin with Sec-Fetch-Site: cross-site remain fail-closed.
func isBlockedCrossSite(r *http.Request) bool {
	if !strings.EqualFold(strings.TrimSpace(r.Header.Get("Sec-Fetch-Site")), "cross-site") {
		return false
	}
	orig := strings.TrimSpace(r.Header.Get("Origin"))
	if orig == "" {
		return true
	}
	return !isAllowedLocalOrigin(orig)
}

func isAllowedLocalOrigin(orig string) bool {
	if orig == "" {
		return true
	}
	if strings.EqualFold(orig, "null") {
		return false
	}
	if isTrustedDesktopSchemeOrigin(orig) {
		return true
	}
	u, err := url.Parse(orig)
	if err != nil {
		return false
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https":
		return isLoopbackHost(u.Hostname())
	default:
		return false
	}
}

func (d *DaemonServer) isAuthorizedLocal(r *http.Request) bool {
	if r.Host != "" && !isLoopbackHost(r.Host) {
		return false
	}
	if isBlockedCrossSite(r) {
		return false
	}
	if orig := strings.TrimSpace(r.Header.Get("Origin")); orig != "" && !isAllowedLocalOrigin(orig) {
		return false
	}
	if strings.TrimSpace(r.Header.Get("X-Agy-Remote-Gateway")) == "1" {
		return d.isValidInternalGateway(r)
	}
	got := strings.TrimSpace(r.Header.Get("X-Agy-Session-Token"))
	if got == "" {
		got = strings.TrimSpace(r.Header.Get("X-Turbo-Token"))
	}
	return len(got) == len(d.token) && subtle.ConstantTimeCompare([]byte(got), []byte(d.token)) == 1
}
