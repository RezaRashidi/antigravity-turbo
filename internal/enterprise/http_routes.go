package enterprise

import (
	"fmt"
	"net/http"
	"os"
	"strings"

	"github.com/RezaRashidi/antigravity-suite-manager/internal/redact"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/version"
)

type statusCapturingWriter struct {
	http.ResponseWriter
	wroteHeader bool
}

func (w *statusCapturingWriter) WriteHeader(code int) {
	w.wroteHeader = true
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusCapturingWriter) Write(p []byte) (int, error) {
	w.wroteHeader = true
	return w.ResponseWriter.Write(p)
}

func (w *statusCapturingWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (w *statusCapturingWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}

// Handler returns the isolated public HTTP handler for Enterprise Hub (never mounts daemon admin routes).
func (h *Hub) Handler() http.Handler {
	cfg := h.GetConfig()
	separateAdmin := strings.TrimSpace(cfg.AdminBindIP) != "" && cfg.AdminPort > 0
	return h.wrapMiddleware(h.buildMux(!separateAdmin))
}

// AdminHandler returns a dedicated admin-only handler when admin_bind_ip is configured separately.
func (h *Hub) AdminHandler() http.Handler {
	mux := http.NewServeMux()
	h.mountAdminRoutes(mux)
	mux.HandleFunc("/enterprise/api/auth/info", h.handleAuthInfo)
	mux.HandleFunc("/enterprise/api/auth/admin/login", h.handleAdminLogin)
	mux.HandleFunc("/enterprise/api/auth/logout", h.handleLogout)
	mux.HandleFunc("/enterprise/api/auth/me", h.handleAuthMe)
	mux.HandleFunc("/enterprise/admin", h.handleServeAdminHTML)
	mux.HandleFunc("/enterprise/assets/", h.handleServeAssets)
	return h.wrapMiddleware(mux)
}

func (h *Hub) buildMux(includeAdmin bool) *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("/enterprise/healthz", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":            true,
			"service":       "antigravity-enterprise-hub",
			"version":       version.Current(),
			"pid":           os.Getpid(),
			"draining":      h.IsDraining(),
			"zero_downtime": h.ZeroDowntimeCapable(),
		})
	})

	// Auth & User portal endpoints.
	mux.HandleFunc("/enterprise/api/auth/info", h.handleAuthInfo)
	mux.HandleFunc("/enterprise/api/auth/login", h.handleUserLogin)
	mux.HandleFunc("/enterprise/api/auth/invite/redeem", h.handleInviteRedeem)
	mux.HandleFunc("/enterprise/api/auth/logout", h.handleLogout)
	mux.HandleFunc("/enterprise/api/auth/me", h.handleAuthMe)
	mux.HandleFunc("/enterprise/api/me/quota", h.handleMeQuota)
	mux.HandleFunc("/enterprise/api/me/usage", h.handleMeUsage)
	mux.HandleFunc("/enterprise/api/me/tokens", h.handleMeTokens)
	mux.HandleFunc("/enterprise/api/me/tokens/", h.handleMeTokenItem)
	mux.HandleFunc("/enterprise/api/me/password", h.handleMePassword)
	mux.HandleFunc("/enterprise/api/me/totp/setup", h.handleMeTOTPSetup)
	mux.HandleFunc("/enterprise/api/me/totp/enable", h.handleMeTOTPEnable)

	// Authenticated Enterprise Client Update Mirror (intranet self-updates behind Bearer agy_ent_ token).
	mux.HandleFunc("/enterprise/api/client/update/turbo", h.handleClientMirrorTurbo)
	mux.HandleFunc("/enterprise/api/client/update/patch-versions", h.handleClientMirrorPatchVersions)
	mux.HandleFunc("/enterprise/api/client/update/download", h.handleClientMirrorDownload)

	// Embedded UI pages & static assets.
	mux.HandleFunc("/enterprise/me", h.handleServePortalHTML)
	mux.HandleFunc("/enterprise/assets/", h.handleServeAssets)

	if includeAdmin {
		mux.HandleFunc("/enterprise/api/auth/admin/login", h.handleAdminLogin)
		mux.HandleFunc("/enterprise/admin", h.handleServeAdminHTML)
		h.mountAdminRoutes(mux)
	}

	// CloudCode & LS RPC dispatcher (/enterprise/v1internal:*, /enterprise/v1main:*, /enterprise/v1alpha/*, /enterprise/v1beta/*).
	mux.HandleFunc("/enterprise/", func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		if strings.HasPrefix(p, "/enterprise/v1internal:") ||
			strings.HasPrefix(p, "/enterprise/v1internal/") ||
			strings.HasPrefix(p, "/enterprise/v1main:") ||
			strings.HasPrefix(p, "/enterprise/v1main/") ||
			strings.HasPrefix(p, "/enterprise/v1alpha") ||
			strings.HasPrefix(p, "/enterprise/v1beta") {
			h.handleCloudCodeProxy(w, r)
			return
		}
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "not_found"})
	})
	return mux
}

func (h *Hub) mountAdminRoutes(mux *http.ServeMux) {
	mux.HandleFunc("/enterprise/api/admin/overview", h.handleAdminOverview)
	mux.HandleFunc("/enterprise/api/admin/overview/live", h.handleAdminOverviewLive)
	mux.HandleFunc("/enterprise/api/admin/overview/events", h.handleAdminOverviewEvents)
	mux.HandleFunc("/enterprise/api/admin/config", h.handleAdminConfig)
	mux.HandleFunc("/enterprise/api/admin/baseline", h.handleAdminBaseline)
	mux.HandleFunc("/enterprise/api/admin/baseline/apply-all", h.handleAdminBaselineApplyAll)
	mux.HandleFunc("/enterprise/api/admin/boost/preview", h.handleAdminBoostPreview)
	mux.HandleFunc("/enterprise/api/admin/boost/apply", h.handleAdminBoostApply)
	mux.HandleFunc("/enterprise/api/admin/boost/revert", h.handleAdminBoostRevert)
	mux.HandleFunc("/enterprise/api/admin/reserve/grant", h.handleAdminReserveGrant)
	mux.HandleFunc("/enterprise/api/admin/users", h.handleAdminUsers)
	mux.HandleFunc("/enterprise/api/admin/users/reset-quota-all", h.handleAdminUsersResetQuotaAll)
	mux.HandleFunc("/enterprise/api/admin/users/", h.handleAdminUserItem)
	mux.HandleFunc("/enterprise/api/admin/invites/", h.handleAdminInviteItem)
	mux.HandleFunc("/enterprise/api/admin/tokens", h.handleAdminAllTokens)
	mux.HandleFunc("/enterprise/api/admin/tokens/", h.handleAdminTokenItem)
	mux.HandleFunc("/enterprise/api/admin/usage", h.handleAdminUsage)
	mux.HandleFunc("/enterprise/api/admin/usage/summary", h.handleAdminUsageSummary)
	mux.HandleFunc("/enterprise/api/admin/usage/turns", h.handleAdminUsageTurns)
	mux.HandleFunc("/enterprise/api/admin/usage/export", h.handleAdminUsageExport)
	mux.HandleFunc("/enterprise/api/admin/audit", h.handleAdminAudit)
	mux.HandleFunc("/enterprise/api/admin/audit/export", h.handleAdminAuditExport)
	mux.HandleFunc("/enterprise/api/admin/audit/verify", h.handleAdminAuditVerify)
	mux.HandleFunc("/enterprise/api/admin/user-activity", h.handleAdminUserActivity)
	mux.HandleFunc("/enterprise/api/admin/user-activity/export", h.handleAdminUserActivityExport)
	mux.HandleFunc("/enterprise/api/admin/templates", h.handleAdminTemplates)
	mux.HandleFunc("/enterprise/api/admin/security/2fa/disable", h.handleAdmin2FADisable)
	mux.HandleFunc("/enterprise/api/admin/security/2fa/setup", h.handleAdmin2FASetup)
	mux.HandleFunc("/enterprise/api/admin/security/2fa/enable", h.handleAdmin2FAEnable)
	mux.HandleFunc("/enterprise/api/admin/security/password", h.handleAdminPasswordChange)
	mux.HandleFunc("/enterprise/api/admin/security/sessions/revoke-all", h.handleAdminRevokeAllSessions)
	mux.HandleFunc("/enterprise/api/admin/upstream", h.handleAdminUpstream)
	mux.HandleFunc("/enterprise/api/admin/upstream/oauth-config", h.handleAdminUpstreamOAuthConfig)
	mux.HandleFunc("/enterprise/api/admin/upstream/oauth/start", h.handleAdminUpstreamOAuthStart)
	mux.HandleFunc("/enterprise/api/admin/upstream/oauth/complete", h.handleAdminUpstreamOAuthComplete)
	mux.HandleFunc("/enterprise/api/admin/upstream/import", h.handleAdminUpstreamImport)
	mux.HandleFunc("/enterprise/api/admin/upstream/", h.handleAdminUpstreamItem)
	h.mountNetworkAndLogRoutes(mux)
}

func (h *Hub) wrapMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cfg := h.GetConfig()
		isHTTPS := IsRequestHTTPS(r, cfg.TrustedProxyCIDRs)
		WriteSecurityHeaders(w, isHTTPS)

		reqID, _ := GenerateRandomHex(8)
		if reqID == "" {
			reqID = "req"
		}
		w.Header().Set("X-Request-Id", reqID)

		cw := &statusCapturingWriter{ResponseWriter: w}
		defer func() {
			if rec := recover(); rec != nil {
				safePanic := redact.Text(fmt.Sprint(rec))
				h.logger.Error("enterprise handler panic recovered",
					"request_id", reqID,
					"path", r.URL.Path,
					"panic", safePanic,
				)
				if h.hubLog != nil {
					h.hubLog.Error("system", "handler panic recovered", map[string]any{
						"request_id": reqID,
						"path":       r.URL.Path,
						"panic":      safePanic,
					})
				}
				if !cw.wroteHeader {
					writeJSON(cw, http.StatusInternalServerError, map[string]any{
						"error":      "internal_error",
						"request_id": reqID,
					})
				}
			}
		}()

		if HasSuspiciousPath(r.URL.EscapedPath()) || HasSuspiciousPath(r.URL.Path) {
			writeJSON(cw, http.StatusBadRequest, map[string]any{"error": "invalid_path"})
			return
		}
		if cfg.AllowInsecureHTTPLAN && !isHTTPS {
			clientIP := ExtractClientIP(r, cfg.TrustedProxyCIDRs)
			if !IsRFC1918OrLoopback(clientIP) {
				writeJSON(cw, http.StatusForbidden, map[string]any{"error": "tls_required_for_public_ip"})
				return
			}
		}
		next.ServeHTTP(cw, r)
	})
}
