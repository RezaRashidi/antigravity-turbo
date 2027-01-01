package enterprise

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"net"
	"net/http"
	"path"
	"strings"
	"sync"
)

//go:embed web/*
var enterpriseWebFS embed.FS

var (
	assetHashOnce sync.Once
	assetHashes   map[string]string
)

var allowedWebAssets = map[string]string{
	"enterprise.css":             "text/css; charset=utf-8",
	"admin_core.js":              "application/javascript; charset=utf-8",
	"admin_overview_upstream.js": "application/javascript; charset=utf-8",
	"admin_users_profiles.js":    "application/javascript; charset=utf-8",
	"admin_ops_security.js":      "application/javascript; charset=utf-8",
	"admin_updates.js":           "application/javascript; charset=utf-8",
	"admin_netlab.js":            "application/javascript; charset=utf-8",
	"portal.js":                  "application/javascript; charset=utf-8",
}

func getAssetHashes() map[string]string {
	assetHashOnce.Do(func() {
		assetHashes = map[string]string{}
		for name := range allowedWebAssets {
			if b, err := enterpriseWebFS.ReadFile("web/" + name); err == nil {
				sum := sha256.Sum256(b)
				assetHashes[name] = hex.EncodeToString(sum[:6])
			}
		}
	})
	return assetHashes
}

func injectAssetVersions(html []byte) []byte {
	s := string(html)
	for name, h := range getAssetHashes() {
		s = strings.ReplaceAll(s, "/enterprise/assets/"+name+`"`, "/enterprise/assets/"+name+"?v="+h+`"`)
	}
	return []byte(s)
}

func (h *Hub) handleServeAdminHTML(w http.ResponseWriter, r *http.Request) {
	cfg := h.GetConfig()
	clientIP := ExtractClientIP(r, cfg.TrustedProxyCIDRs)
	if len(cfg.AdminAllowedCIDRs) > 0 && !IPInCIDRs(clientIP, cfg.AdminAllowedCIDRs) {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "admin_ip_denied"})
		return
	}
	b, err := enterpriseWebFS.ReadFile("web/admin.html")
	if err != nil {
		http.Error(w, "admin ui unavailable", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(injectAssetVersions(b))
}

func (h *Hub) handleServePortalHTML(w http.ResponseWriter, _ *http.Request) {
	b, err := enterpriseWebFS.ReadFile("web/portal.html")
	if err != nil {
		http.Error(w, "portal ui unavailable", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(injectAssetVersions(b))
}

func (h *Hub) handleServeAssets(w http.ResponseWriter, r *http.Request) {
	name := path.Clean("/" + strings.TrimPrefix(r.URL.Path, "/enterprise/assets/"))
	name = strings.TrimPrefix(name, "/")
	ct, ok := allowedWebAssets[name]
	if !ok {
		http.NotFound(w, r)
		return
	}
	if strings.HasPrefix(name, "admin_") {
		cfg := h.GetConfig()
		// When a separate admin listener is configured, omit admin_*.js on the public listener.
		if strings.TrimSpace(cfg.AdminBindIP) != "" && cfg.AdminPort > 0 && cfg.AdminPort != cfg.Port {
			if localAddr, ok := r.Context().Value(http.LocalAddrContextKey).(*net.TCPAddr); ok && localAddr.Port != cfg.AdminPort {
				http.NotFound(w, r)
				return
			}
		}
		clientIP := ExtractClientIP(r, cfg.TrustedProxyCIDRs)
		if len(cfg.AdminAllowedCIDRs) > 0 && !IPInCIDRs(clientIP, cfg.AdminAllowedCIDRs) {
			writeJSON(w, http.StatusForbidden, map[string]any{"error": "admin_ip_denied"})
			return
		}
	}
	b, err := enterpriseWebFS.ReadFile("web/" + name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	etag := `"` + getAssetHashes()[name] + `"`
	w.Header().Set("Content-Type", ct)
	w.Header().Set("ETag", etag)
	if r.URL.Query().Get("v") != "" {
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	} else {
		w.Header().Set("Cache-Control", "no-cache")
	}
	if strings.TrimSpace(r.Header.Get("If-None-Match")) == etag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(b)
}
