package enterprise

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
)

func (h *Hub) handleAdminLogin(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "POST required"})
		return
	}
	if err := VerifySameOrigin(r); err != nil {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "origin_mismatch"})
		return
	}
	cfg := h.GetConfig()
	clientIP := ExtractClientIP(r, cfg.TrustedProxyCIDRs)
	if len(cfg.AdminAllowedCIDRs) > 0 && !IPInCIDRs(clientIP, cfg.AdminAllowedCIDRs) {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "admin_ip_denied"})
		return
	}
	var in struct {
		Username string `json:"username"`
		Password string `json:"password"`
		TOTPCode string `json:"totp_code"`
	}
	if err := DecodeStrictJSON(w, r, 16<<10, &in); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_request"})
		return
	}
	uname := strings.ToLower(strings.TrimSpace(in.Username))
	ipKey := "adm_ip:" + RateLimitIPKey(clientIP)
	ipUserKey := "adm_ipuser:" + RateLimitIPKey(clientIP) + ":" + uname
	if ok, retry := h.rateLimit.CheckAllowed(ipKey, ipUserKey); !ok {
		w.Header().Set("Retry-After", fmt.Sprintf("%d", int(retry.Seconds())+1))
		writeJSON(w, http.StatusTooManyRequests, map[string]any{"error": "too_many_attempts"})
		return
	}
	if cfg.AdminPassHash == "" {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "admin_not_initialized"})
		return
	}
	userMatch := uname == strings.ToLower(strings.TrimSpace(cfg.AdminUsername))
	var pwOK bool
	var vErr error
	if userMatch {
		pwOK, vErr = h.store.keys.VerifyPasswordCtx(r.Context(), in.Password, cfg.AdminPassHash)
	} else {
		_, vErr = h.store.keys.VerifyPasswordCtx(r.Context(), in.Password, h.store.keys.dummyHashStr)
	}
	if errors.Is(vErr, ErrTooManyStreams) {
		w.Header().Set("Retry-After", "2")
		writeJSON(w, http.StatusTooManyRequests, map[string]any{"error": "auth_overloaded"})
		return
	}
	if !userMatch || !pwOK {
		failKeys := []string{ipKey}
		if userMatch {
			failKeys = append(failKeys, ipUserKey)
		}
		if h.rateLimit.RecordFailure(failKeys...) {
			_ = h.audit.Append(r.Context(), uname, "admin_lockout", cfg.AdminUsername, clientIP, nil)
			h.audit.SendSecurityWebhook(cfg.WebhookAlertURL, "admin_lockout", fmt.Sprintf("ip=%s user=%s", clientIP, uname))
		}
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "invalid_credentials"})
		return
	}
	if cfg.AdminTOTPEnabled {
		if !h.verifyAdminTOTPOrRecovery(r, in.TOTPCode) {
			if h.rateLimit.RecordFailure(ipKey, ipUserKey) {
				_ = h.audit.Append(r.Context(), uname, "admin_totp_lockout", cfg.AdminUsername, clientIP, nil)
			}
			writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "invalid_credentials"})
			return
		}
	}
	// Reset only the per-(IP,user) counter; never clear the global per-IP bucket.
	h.rateLimit.Reset(ipUserKey)
	csrf, err := h.issueBrowserSession(w, r, "admin", "admin", cfg.AdminUsername, clientIP, h.adminMaxTTL(cfg))
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "session_error"})
		return
	}
	_ = h.audit.Append(r.Context(), cfg.AdminUsername, "admin_login", cfg.AdminUsername, clientIP, nil)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":         true,
		"username":   cfg.AdminUsername,
		"csrf_token": csrf,
		"org_name":   cfg.OrgName,
	})
}

func (h *Hub) verifyAdminTOTPOrRecovery(r *http.Request, code string) bool {
	clean := strings.TrimSpace(code)
	if clean == "" {
		return false
	}
	h.authMu.Lock()
	defer h.authMu.Unlock()

	cfg := h.GetConfig()
	if cfg.AdminTOTPSecretEnc != "" {
		pt, err := h.store.keys.Decrypt(DomainTOTPEnc, cfg.AdminTOTPSecretEnc)
		if err == nil {
			step, ok := VerifyTOTPBytes(pt, clean, time.Now().UTC(), cfg.AdminLastTOTPStep)
			pt.Clear()
			if ok {
				won, uErr := h.store.UpdateAdminLastTOTPStep(r.Context(), step)
				if uErr != nil || !won {
					return false
				}
				cfg.AdminLastTOTPStep = step
				h.cfgPtr.Store(&cfg)
				return true
			}
		}
	}
	// Check one-time recovery codes (copy slice before mutation so cfgPtr remains race-free).
	for idx, hash := range cfg.AdminRecoveryHashes {
		if h.store.keys.VerifyRecoveryCode(clean, hash) {
			next := make([]string, 0, len(cfg.AdminRecoveryHashes)-1)
			next = append(next, cfg.AdminRecoveryHashes[:idx]...)
			next = append(next, cfg.AdminRecoveryHashes[idx+1:]...)
			cfg.AdminRecoveryHashes = next
			_ = h.SaveConfig(r.Context(), cfg)
			return true
		}
	}
	return false
}

// verifyStepUpReauth enforces password AND (when enabled) TOTP/recovery code with rate limiting.
func (h *Hub) verifyStepUpReauth(r *http.Request, clientIP string, cfg Config, password, totpCode string) bool {
	rlKey := "adm_stepup:" + RateLimitIPKey(clientIP)
	if ok, _ := h.rateLimit.CheckAllowed(rlKey); !ok {
		return false
	}
	if password == "" {
		h.rateLimit.RecordFailure(rlKey)
		return false
	}
	pwOK, err := h.store.keys.VerifyPasswordCtx(r.Context(), password, cfg.AdminPassHash)
	if err != nil || !pwOK {
		h.rateLimit.RecordFailure(rlKey)
		return false
	}
	if cfg.AdminTOTPEnabled {
		if !h.verifyAdminTOTPOrRecovery(r, totpCode) {
			h.rateLimit.RecordFailure(rlKey)
			return false
		}
	}
	h.rateLimit.Reset(rlKey)
	return true
}

func (h *Hub) handleAdminUserTokens(w http.ResponseWriter, r *http.Request, sess *Session, clientIP, userID string) {
	cfg := h.GetConfig()
	switch r.Method {
	case http.MethodGet:
		toks, err := h.tokens.ListTokens(r.Context(), userID)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "list_tokens_failed"})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "tokens": toks})
	case http.MethodPost:
		var in struct {
			Label      string `json:"label"`
			DeviceInfo string `json:"device_info"`
			TTLDays    int    `json:"ttl_days"`
		}
		if err := DecodeStrictJSON(w, r, 16<<10, &in); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		ttl := in.TTLDays
		if ttl <= 0 {
			ttl = cfg.Baseline.DefaultTokenTTLDays
		}
		raw, tok, err := h.tokens.IssueToken(r.Context(), userID, in.Label, in.DeviceInfo, ttl)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		_ = h.audit.Append(r.Context(), sess.Username, "token_issue", userID, clientIP, map[string]any{"token_id": tok.ID, "prefix": tok.TokenPrefix})
		writeJSON(w, http.StatusCreated, map[string]any{"ok": true, "raw_token": raw, "token": tok})
	default:
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "GET or POST required"})
	}
}

func (h *Hub) handleAdminTokenItem(w http.ResponseWriter, r *http.Request) {
	sess, clientIP, ok := h.requireAdminSession(w, r)
	if !ok {
		return
	}
	rest := strings.TrimPrefix(r.URL.Path, "/enterprise/api/admin/tokens/")
	parts := strings.Split(strings.Trim(rest, "/"), "/")
	if len(parts) == 0 || parts[0] == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "missing token id"})
		return
	}
	tokenID := parts[0]
	if len(parts) == 2 && parts[1] == "rotate" && r.Method == http.MethodPost {
		cfg := h.GetConfig()
		raw, tok, err := h.tokens.RotateToken(r.Context(), tokenID, cfg.Baseline.DefaultTokenTTLDays)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		_ = h.audit.Append(r.Context(), sess.Username, "token_rotate", tok.UserID, clientIP, map[string]any{"old_id": tokenID, "new_id": tok.ID})
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "raw_token": raw, "token": tok})
		return
	}
	if r.Method == http.MethodDelete {
		if err := h.tokens.RevokeToken(r.Context(), tokenID); err != nil {
			writeJSON(w, http.StatusNotFound, map[string]any{"error": "token_not_found"})
			return
		}
		_ = h.audit.Append(r.Context(), sess.Username, "token_revoke", tokenID, clientIP, nil)
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
		return
	}
	writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "DELETE or POST /rotate required"})
}

func (h *Hub) handleLogout(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "POST required"})
		return
	}
	if err := VerifySameOrigin(r); err != nil {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "origin_mismatch"})
		return
	}
	cfg := h.GetConfig()
	isHTTPS := IsRequestHTTPS(r, cfg.TrustedProxyCIDRs)
	roleParam := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("role")))
	roles := []string{"admin", "user"}
	if roleParam == "admin" || roleParam == "user" {
		roles = []string{roleParam}
	}
	cleared := false
	csrfFailed := false
	for _, role := range roles {
		name := SessionCookieNameForRole(role, isHTTPS)
		c, err := r.Cookie(name)
		if err != nil || strings.TrimSpace(c.Value) == "" {
			continue
		}
		idHash := HashSessionID(c.Value)
		if sess, gErr := h.store.GetSession(r.Context(), idHash); gErr == nil {
			if VerifyCSRF(r, sess.CSRFToken) != nil {
				csrfFailed = true
				continue
			}
			_ = h.store.DeleteSession(r.Context(), idHash)
			if role == "user" {
				clientIP := ExtractClientIP(r, cfg.TrustedProxyCIDRs)
				h.activity.Record(r.Context(), UserActivityInput{
					UserID: sess.PrincipalID, Username: sess.Username, EventType: "user_logout", Status: "ok", IP: clientIP, UserAgent: r.UserAgent(),
				})
			}
		}
		http.SetCookie(w, &http.Cookie{
			Name:     name,
			Value:    "",
			Path:     "/",
			HttpOnly: true,
			Secure:   isHTTPS,
			SameSite: http.SameSiteStrictMode,
			MaxAge:   -1,
		})
		cleared = true
	}
	if csrfFailed && !cleared {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "csrf_failed"})
		return
	}
	if !cleared {
		for _, role := range roles {
			http.SetCookie(w, &http.Cookie{
				Name:     SessionCookieNameForRole(role, isHTTPS),
				Value:    "",
				Path:     "/",
				HttpOnly: true,
				Secure:   isHTTPS,
				SameSite: http.SameSiteStrictMode,
				MaxAge:   -1,
			})
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (h *Hub) handleAuthMe(w http.ResponseWriter, r *http.Request) {
	cfg := h.GetConfig()
	roleParam := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("role")))
	if roleParam == "" || roleParam == "admin" {
		if sess, ok := h.readSession(r, "admin", h.adminIdleTTL(cfg)); ok {
			writeJSON(w, http.StatusOK, map[string]any{
				"ok": true, "role": "admin", "username": sess.Username, "csrf_token": sess.CSRFToken, "org_name": cfg.OrgName,
			})
			return
		}
		if roleParam == "admin" {
			writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "not_authenticated"})
			return
		}
	}
	if roleParam == "" || roleParam == "user" {
		if sess, ok := h.readSession(r, "user", userSessionIdleTTL); ok {
			writeJSON(w, http.StatusOK, map[string]any{
				"ok": true, "role": "user", "username": sess.Username, "csrf_token": sess.CSRFToken, "org_name": cfg.OrgName,
			})
			return
		}
	}
	writeJSON(w, http.StatusUnauthorized, map[string]any{"ok": false, "error": "not_authenticated"})
}
