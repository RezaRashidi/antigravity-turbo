package enterprise

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/RezaRashidi/antigravity-suite-manager/internal/redact"
)

// handleAuthInfo exposes strictly non-sensitive login screen hints (never leaks admin_totp_enabled publicly).
func (h *Hub) handleAuthInfo(w http.ResponseWriter, _ *http.Request) {
	cfg := h.GetConfig()
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":       true,
		"org_name": cfg.OrgName,
	})
}

func (h *Hub) handleAdminRevokeAllSessions(w http.ResponseWriter, r *http.Request) {
	sess, clientIP, ok := h.requireAdminSession(w, r)
	if !ok {
		return
	}
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "POST required"})
		return
	}
	_, _ = h.store.writerDB.ExecContext(r.Context(), `
		DELETE FROM enterprise_sessions WHERE principal_type = 'admin' AND id_hash != ?
	`, sess.IDHash)
	_ = h.audit.Append(r.Context(), sess.Username, "admin_sessions_revoked", sess.Username, clientIP, nil)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// DisableAdmin2FA disables admin TOTP 2FA and clears recovery codes (callable from API or CLI).
func (h *Hub) DisableAdmin2FA(ctx context.Context, actor, ip string) error {
	h.authMu.Lock()
	cfg := h.GetConfig()
	cfg.AdminTOTPSecretEnc = ""
	cfg.AdminTOTPEnabled = false
	cfg.AdminLastTOTPStep = 0
	cfg.AdminRecoveryHashes = nil
	cfg.AdminMustSetup2FA = false
	err := h.SaveConfig(ctx, cfg)
	h.authMu.Unlock()
	if err != nil {
		return err
	}
	_ = h.audit.Append(ctx, actor, "admin_2fa_disabled", cfg.AdminUsername, ip, nil)
	if h.audit != nil && cfg.WebhookAlertURL != "" {
		h.audit.SendSecurityWebhook(cfg.WebhookAlertURL, "admin_2fa_disabled", fmt.Sprintf("actor=%s ip=%s", actor, ip))
	}
	return nil
}

func (h *Hub) handleAdmin2FADisable(w http.ResponseWriter, r *http.Request) {
	sess, clientIP, ok := h.requireAdminSession(w, r)
	if !ok {
		return
	}
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "POST required"})
		return
	}
	var in struct {
		Password string `json:"password"`
		TOTPCode string `json:"totp_code"`
	}
	if err := DecodeStrictJSON(w, r, 8<<10, &in); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	cfg := h.GetConfig()
	if !h.verifyStepUpReauth(r, clientIP, cfg, in.Password, in.TOTPCode) {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": ErrStepUpRequired.Error()})
		return
	}
	if err := h.DisableAdmin2FA(r.Context(), sess.Username, clientIP); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "disable_2fa_failed"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "admin_totp_enabled": false})
}

func (h *Hub) handleAdmin2FASetup(w http.ResponseWriter, r *http.Request) {
	sess, _, ok := h.requireAdminSession(w, r)
	if !ok {
		return
	}
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "POST required"})
		return
	}
	cfg := h.GetConfig()
	if cfg.AdminTOTPEnabled {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "disable_existing_2fa_first"})
		return
	}
	sec, err := GenerateTOTPSecret()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "totp_gen_failed"})
		return
	}
	enc, err := h.store.keys.Encrypt(DomainTOTPEnc, []byte(sec))
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "totp_enc_failed"})
		return
	}
	recCodes, err := GenerateRecoveryCodes(8)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "recovery_gen_failed"})
		return
	}
	recHashes := make([]string, 0, len(recCodes))
	for _, c := range recCodes {
		rh, hErr := h.store.keys.HashRecoveryCode(c)
		if hErr != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "hash_failed"})
			return
		}
		recHashes = append(recHashes, rh)
	}
	h.pending2FAMu.Lock()
	h.pendingAdmin2FA = &pendingTOTPSetup{
		secretEnc:   enc,
		recHashes:   recHashes,
		sessionHash: sess.IDHash,
		expiresAt:   time.Now().UTC().Add(pendingTOTPTL),
	}
	h.pending2FAMu.Unlock()

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":             true,
		"secret":         sec,
		"otpauth_uri":    BuildOTPAuthURI(cfg.OrgName, sess.Username, sec),
		"recovery_codes": recCodes,
	})
}

func (h *Hub) handleAdmin2FAEnable(w http.ResponseWriter, r *http.Request) {
	sess, clientIP, ok := h.requireAdminSession(w, r)
	if !ok {
		return
	}
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "POST required"})
		return
	}
	rlKey := "adm_2fa_enable:" + RateLimitIPKey(clientIP)
	if ok, retry := h.rateLimit.CheckAllowed(rlKey); !ok {
		w.Header().Set("Retry-After", fmt.Sprintf("%d", int(retry.Seconds())+1))
		writeJSON(w, http.StatusTooManyRequests, map[string]any{"error": "too_many_attempts"})
		return
	}
	var in struct {
		Code string `json:"code"`
	}
	if err := DecodeStrictJSON(w, r, 8<<10, &in); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	h.pending2FAMu.Lock()
	pending := h.pendingAdmin2FA
	h.pending2FAMu.Unlock()
	now := time.Now().UTC()
	if pending == nil || pending.secretEnc == "" || pending.sessionHash != sess.IDHash || now.After(pending.expiresAt) {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "run_2fa_setup_first"})
		return
	}
	pt, err := h.store.keys.Decrypt(DomainTOTPEnc, pending.secretEnc)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "decrypt_failed"})
		return
	}
	step, valid := VerifyTOTPBytes(pt, in.Code, now, 0)
	pt.Clear()
	if !valid {
		h.rateLimit.RecordFailure(rlKey)
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "invalid_totp_code"})
		return
	}
	h.rateLimit.Reset(rlKey)

	h.authMu.Lock()
	cfg := h.GetConfig()
	cfg.AdminTOTPSecretEnc = pending.secretEnc
	cfg.AdminTOTPEnabled = true
	cfg.AdminLastTOTPStep = step
	cfg.AdminRecoveryHashes = pending.recHashes
	cfg.AdminMustSetup2FA = false
	err = h.SaveConfig(r.Context(), cfg)
	h.authMu.Unlock()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "save_2fa_failed"})
		return
	}
	h.pending2FAMu.Lock()
	h.pendingAdmin2FA = nil
	h.pending2FAMu.Unlock()

	_ = h.audit.Append(r.Context(), sess.Username, "admin_2fa_enabled", cfg.AdminUsername, clientIP, nil)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "admin_totp_enabled": true})
}

func (h *Hub) handleAdminPasswordChange(w http.ResponseWriter, r *http.Request) {
	sess, clientIP, ok := h.requireAdminSession(w, r)
	if !ok {
		return
	}
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "POST required"})
		return
	}
	var in struct {
		CurrentPassword string `json:"current_password"`
		NewPassword     string `json:"new_password"`
		TOTPCode        string `json:"totp_code"`
	}
	if err := DecodeStrictJSON(w, r, 16<<10, &in); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	if len(in.NewPassword) < 16 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "admin password must be at least 16 characters"})
		return
	}
	cfg := h.GetConfig()
	if !h.verifyStepUpReauth(r, clientIP, cfg, in.CurrentPassword, in.TOTPCode) {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": ErrStepUpRequired.Error()})
		return
	}
	hash, err := h.store.keys.HashPassword(in.NewPassword)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "hash_failed"})
		return
	}
	h.authMu.Lock()
	cfg = h.GetConfig()
	cfg.AdminPassHash = hash
	err = h.SaveConfig(r.Context(), cfg)
	h.authMu.Unlock()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "save_password_failed"})
		return
	}
	_ = h.store.DeletePrincipalSessions(r.Context(), "admin", "admin")
	_ = h.audit.Append(r.Context(), sess.Username, "admin_password_change", cfg.AdminUsername, clientIP, nil)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// --- Isolated Server Upstream Accounts (Google Pool) APIs ---

func (h *Hub) handleAdminUpstream(w http.ResponseWriter, r *http.Request) {
	if _, _, ok := h.requireAdminSession(w, r); !ok {
		return
	}
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "GET required"})
		return
	}
	list, err := h.store.ListUpstreamAccounts(r.Context())
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "list_upstream_failed"})
		return
	}
	cfg := h.GetConfig()
	oauthSt := OAuthCredStatus{Source: "none"}
	if h.isoPool != nil {
		oauthSt = h.isoPool.OAuthCredStatus(r.Context())
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":            true,
		"accounts":      list,
		"upstream_mode": cfg.UpstreamMode,
		"oauth_status":  oauthSt,
	})
}

func (h *Hub) handleAdminUpstreamOAuthStart(w http.ResponseWriter, r *http.Request) {
	if _, _, ok := h.requireAdminSession(w, r); !ok {
		return
	}
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "POST required"})
		return
	}
	if h.isoPool == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "isolated pool unavailable"})
		return
	}
	sid, authURL, err := h.isoPool.StartGoogleOAuth()
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": redact.Text(err.Error())})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "session_id": sid, "auth_url": authURL})
}

func (h *Hub) handleAdminUpstreamOAuthComplete(w http.ResponseWriter, r *http.Request) {
	sess, clientIP, ok := h.requireAdminSession(w, r)
	if !ok {
		return
	}
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "POST required"})
		return
	}
	var in struct {
		SessionID   string `json:"session_id"`
		CallbackURL string `json:"callback_url"`
		Label       string `json:"label"`
	}
	if err := DecodeStrictJSON(w, r, 16<<10, &in); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	view, err := h.isoPool.CompleteGoogleOAuth(r.Context(), in.SessionID, in.CallbackURL, in.Label)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": redact.Text(err.Error())})
		return
	}
	h.modelCache.Invalidate()
	_ = h.audit.Append(r.Context(), sess.Username, "upstream_account_add_oauth", view.Email, clientIP, map[string]any{"id": view.ID})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "account": view})
}

func (h *Hub) handleAdminUpstreamImport(w http.ResponseWriter, r *http.Request) {
	sess, clientIP, ok := h.requireAdminSession(w, r)
	if !ok {
		return
	}
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "POST required"})
		return
	}
	var in struct {
		AccountJSON string `json:"account_json"`
		Label       string `json:"label"`
	}
	if err := DecodeStrictJSON(w, r, 256<<10, &in); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	view, err := h.isoPool.ImportAccountJSON(r.Context(), []byte(in.AccountJSON), in.Label)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": redact.Text(err.Error())})
		return
	}
	h.modelCache.Invalidate()
	_ = h.audit.Append(r.Context(), sess.Username, "upstream_account_import", view.Email, clientIP, map[string]any{"id": view.ID})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "account": view})
}

func (h *Hub) handleAdminUpstreamItem(w http.ResponseWriter, r *http.Request) {
	sess, clientIP, ok := h.requireAdminSession(w, r)
	if !ok {
		return
	}
	rest := strings.TrimPrefix(r.URL.Path, "/enterprise/api/admin/upstream/")
	parts := strings.Split(strings.Trim(rest, "/"), "/")
	if len(parts) == 0 || parts[0] == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "missing upstream id"})
		return
	}
	id := parts[0]
	if len(parts) == 2 && parts[1] == "refresh" && r.Method == http.MethodPost {
		if h.isoPool == nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "isolated pool unavailable"})
			return
		}
		if err := h.isoPool.RefreshAccount(r.Context(), id); err != nil {
			writeJSON(w, http.StatusBadGateway, map[string]any{"error": redact.Text(err.Error())})
			return
		}
		h.modelCache.Invalidate()
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
		return
	}
	switch r.Method {
	case http.MethodPut:
		var in struct {
			Label    *string `json:"label"`
			Enabled  *bool   `json:"enabled"`
			Priority *int    `json:"priority"`
		}
		if err := DecodeStrictJSON(w, r, 16<<10, &in); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		if err := h.store.UpdateUpstreamAccountMeta(r.Context(), id, in.Label, in.Enabled, in.Priority); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		if h.isoPool != nil {
			h.isoPool.InvalidateAccountCache(id)
			h.isoPool.InvalidateCatalogCache()
		}
		if list, lErr := h.store.ListUpstreamAccountsCached(r.Context()); lErr == nil && h.quota != nil {
			h.quota.SetUpstreamAccounts(list)
		}
		h.modelCache.Invalidate()
		_ = h.audit.Append(r.Context(), sess.Username, "upstream_account_update", id, clientIP, in)
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	case http.MethodDelete:
		if err := h.store.DeleteUpstreamAccount(r.Context(), id); err != nil {
			writeJSON(w, http.StatusNotFound, map[string]any{"error": "account_not_found"})
			return
		}
		if h.isoPool != nil {
			h.isoPool.InvalidateAccountCache(id)
			h.isoPool.InvalidateCatalogCache()
		}
		if list, lErr := h.store.ListUpstreamAccountsCached(r.Context()); lErr == nil && h.quota != nil {
			h.quota.SetUpstreamAccounts(list)
		}
		h.modelCache.Invalidate()
		_ = h.audit.Append(r.Context(), sess.Username, "upstream_account_delete", id, clientIP, nil)
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	default:
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "PUT, DELETE, or POST /refresh required"})
	}
}
