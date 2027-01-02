package enterprise

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
)

func (h *Hub) handleUserLogin(w http.ResponseWriter, r *http.Request) {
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
	var in struct {
		Username   string `json:"username"`
		Password   string `json:"password"`
		TOTPCode   string `json:"totp_code"`
		IssueToken bool   `json:"issue_token"`
		TokenLabel string `json:"token_label"`
		DeviceInfo string `json:"device_info"`
	}
	if err := DecodeStrictJSON(w, r, 16<<10, &in); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_request"})
		return
	}
	uname := strings.ToLower(strings.TrimSpace(in.Username))
	ipBucket := RateLimitIPKey(clientIP)
	ipKey := "usr_ip:" + ipBucket
	ipUserKey := "usr_ipuser:" + ipBucket + ":" + uname
	if ok, retry := h.userRL.CheckAllowed(ipKey, ipUserKey); !ok {
		h.activity.RecordDebounced(r.Context(), "login_rl:"+clientIP+":"+uname, activityFailureDebounce, UserActivityInput{
			Username: uname, EventType: "user_login_failed", Status: "error", Reason: "too_many_attempts", IP: clientIP, DeviceInfo: in.DeviceInfo, UserAgent: r.UserAgent(),
		})
		w.Header().Set("Retry-After", fmt.Sprintf("%d", int(retry.Seconds())+1))
		writeJSON(w, http.StatusTooManyRequests, map[string]any{"error": "too_many_attempts"})
		return
	}
	u, err := h.store.GetUserByUsername(r.Context(), uname)
	if err != nil {
		// Constant-work dummy Argon2id verification prevents timing-based user enumeration.
		_, vErr := h.store.keys.VerifyPasswordCtx(r.Context(), in.Password, h.store.keys.dummyHashStr)
		if errors.Is(vErr, ErrTooManyStreams) {
			w.Header().Set("Retry-After", "2")
			writeJSON(w, http.StatusTooManyRequests, map[string]any{"error": "auth_overloaded"})
			return
		}
		if h.userRL.RecordFailure(ipKey) {
			_ = h.audit.Append(r.Context(), uname, "user_login_lockout", uname, clientIP, nil)
		}
		h.activity.RecordDebounced(r.Context(), "login_unk:"+clientIP+":"+uname, activityFailureDebounce, UserActivityInput{
			Username: uname, EventType: "user_login_failed", Status: "error", Reason: "unknown_user", IP: clientIP, DeviceInfo: in.DeviceInfo, UserAgent: r.UserAgent(),
		})
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "invalid_credentials"})
		return
	}
	// Enforce IP allowlist BEFORE password check to avoid password-validity oracle from disallowed IPs.
	if len(u.AllowedCIDRs) > 0 && !IPInCIDRs(clientIP, u.AllowedCIDRs) {
		h.userRL.RecordFailure(ipKey)
		h.activity.RecordDebounced(r.Context(), "login_cidr:"+u.ID+":"+clientIP, activityFailureDebounce, UserActivityInput{
			UserID: u.ID, Username: u.Username, EventType: "user_login_failed", Status: "error", Reason: "ip_not_allowed", IP: clientIP, DeviceInfo: in.DeviceInfo, UserAgent: r.UserAgent(),
		})
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "invalid_credentials"})
		return
	}
	pwOK, vErr := h.store.keys.VerifyPasswordCtx(r.Context(), in.Password, u.PasswordHash)
	if errors.Is(vErr, ErrTooManyStreams) {
		w.Header().Set("Retry-After", "2")
		writeJSON(w, http.StatusTooManyRequests, map[string]any{"error": "auth_overloaded"})
		return
	}
	if !pwOK || u.Status != "active" {
		if h.userRL.RecordFailure(ipKey, ipUserKey) {
			_ = h.audit.Append(r.Context(), uname, "user_login_lockout", uname, clientIP, nil)
		}
		rsn := "invalid_password"
		if u.Status != "active" {
			rsn = "account_suspended"
		}
		h.activity.RecordDebounced(r.Context(), "login_pw:"+u.ID+":"+clientIP+":"+rsn, activityFailureDebounce, UserActivityInput{
			UserID: u.ID, Username: u.Username, EventType: "user_login_failed", Status: "error", Reason: rsn, IP: clientIP, DeviceInfo: in.DeviceInfo, UserAgent: r.UserAgent(),
		})
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "invalid_credentials"})
		return
	}
	if u.TOTPEnabled {
		pt, dErr := h.store.keys.Decrypt(DomainTOTPEnc, u.TOTPSecretEnc)
		valid := false
		if dErr == nil {
			step, ok := VerifyTOTPBytes(pt, in.TOTPCode, time.Now().UTC(), u.LastTOTPStep)
			pt.Clear()
			if ok {
				if won, uErr := h.store.UpdateUserLastTOTPStep(r.Context(), u.ID, step); uErr == nil && won {
					valid = true
				}
			}
		}
		if !valid {
			h.userRL.RecordFailure(ipKey, ipUserKey)
			h.activity.RecordDebounced(r.Context(), "login_totp:"+u.ID+":"+clientIP, activityFailureDebounce, UserActivityInput{
				UserID: u.ID, Username: u.Username, EventType: "user_login_failed", Status: "error", Reason: "invalid_totp", IP: clientIP, DeviceInfo: in.DeviceInfo, UserAgent: r.UserAgent(),
			})
			writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "invalid_credentials"})
			return
		}
	}
	// Reset only per-(IP,user) counter; keep per-IP bucket intact against credential stuffing.
	h.userRL.Reset(ipUserKey)

	if in.IssueToken {
		if u.MustChangePassword {
			h.activity.Record(r.Context(), UserActivityInput{
				UserID: u.ID, Username: u.Username, EventType: "user_login_failed", Status: "warn", Reason: "password_change_required", IP: clientIP, DeviceInfo: in.DeviceInfo, UserAgent: r.UserAgent(),
			})
			writeJSON(w, http.StatusForbidden, map[string]any{"error": "password_change_required"})
			return
		}
		if cfg.Baseline.RequireUser2FA && !u.TOTPEnabled {
			h.activity.Record(r.Context(), UserActivityInput{
				UserID: u.ID, Username: u.Username, EventType: "user_login_failed", Status: "warn", Reason: "totp_setup_required", IP: clientIP, DeviceInfo: in.DeviceInfo, UserAgent: r.UserAgent(),
			})
			writeJSON(w, http.StatusForbidden, map[string]any{"error": "totp_setup_required"})
			return
		}
	}

	upModels, _ := h.modelCache.Get(r.Context(), h.upstream, cfg.UpstreamAccounts)
	snap := h.quota.SnapshotUserQuota(h.EffectiveConfigForUser(r.Context(), cfg, u), u, upModels)

	resp := map[string]any{
		"ok":                   true,
		"org_name":             cfg.OrgName,
		"username":             u.Username,
		"display_name":         u.DisplayName,
		"must_change_password": u.MustChangePassword,
		"quota":                snap,
	}
	if in.IssueToken {
		lbl := strings.TrimSpace(in.TokenLabel)
		if lbl == "" {
			lbl = "antigravity-client"
		}
		rawTok, tok, tErr := h.tokens.IssueToken(r.Context(), u.ID, lbl, in.DeviceInfo, cfg.Baseline.DefaultTokenTTLDays)
		if tErr != nil {
			h.activity.Record(r.Context(), UserActivityInput{
				UserID: u.ID, Username: u.Username, EventType: "user_login_failed", Status: "error", Reason: "max_tokens_reached", IP: clientIP, DeviceInfo: in.DeviceInfo, UserAgent: r.UserAgent(), Detail: map[string]any{"error": tErr.Error()},
			})
			writeJSON(w, http.StatusTooManyRequests, map[string]any{"error": tErr.Error()})
			return
		}
		resp["token"] = rawTok
		resp["token_meta"] = tok
		_ = h.audit.Append(r.Context(), u.Username, "client_token_login", u.Username, clientIP, map[string]any{"token_prefix": tok.TokenPrefix})
		h.activity.Record(r.Context(), UserActivityInput{
			UserID: u.ID, Username: u.Username, EventType: "client_token_login", Status: "ok", IP: clientIP, DeviceInfo: in.DeviceInfo, TokenPrefix: tok.TokenPrefix, UserAgent: r.UserAgent(), Detail: map[string]any{"label": lbl},
		})
	} else {
		csrf, sErr := h.issueBrowserSession(w, r, "user", u.ID, u.Username, clientIP, userSessionMaxTTL)
		if sErr != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "session_error"})
			return
		}
		resp["csrf_token"] = csrf
		h.activity.Record(r.Context(), UserActivityInput{
			UserID: u.ID, Username: u.Username, EventType: "user_login", Status: "ok", IP: clientIP, UserAgent: r.UserAgent(),
		})
	}
	writeJSON(w, http.StatusOK, resp)
}

// handleMeQuota accepts EITHER a user browser session OR a Bearer agy_ent_ client token.
func (h *Hub) handleMeQuota(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "GET required"})
		return
	}
	cfg := h.GetConfig()
	var u *User
	if strings.HasPrefix(strings.TrimSpace(r.Header.Get("Authorization")), "Bearer ") {
		user, _, _, ok := h.authenticateBearer(w, r)
		if !ok {
			return
		}
		u = user
	} else {
		_, user, _, ok := h.requireUserSession(w, r)
		if !ok {
			return
		}
		u = user
	}
	upModels, _ := h.modelCache.Get(r.Context(), h.upstream, cfg.UpstreamAccounts)
	snap := h.quota.SnapshotUserQuota(h.EffectiveConfigForUser(r.Context(), cfg, u), u, upModels)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "quota": snap, "public_url": cfg.PublicURL})
}

func (h *Hub) handleMeUsage(w http.ResponseWriter, r *http.Request) {
	_, u, _, ok := h.requireUserSession(w, r)
	if !ok {
		return
	}
	rows, err := h.store.readerDB.QueryContext(r.Context(), `
		SELECT model_id, family, input_tokens, cache_read_tokens, output_tokens, thoughts_tokens, effective_tokens, cost_usd_display, status_code, created_at
		FROM enterprise_usage_ledger WHERE user_id = ? ORDER BY created_at DESC, id DESC LIMIT 100
	`, u.ID)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "internal_error"})
		return
	}
	defer rows.Close()
	list := make([]map[string]any, 0, 32)
	for rows.Next() {
		var m, f, ts string
		var inT, cT, outT, thT, effT int64
		var usd float64
		var sc int
		if rows.Scan(&m, &f, &inT, &cT, &outT, &thT, &effT, &usd, &sc, &ts) == nil {
			list = append(list, map[string]any{
				"model_id": m, "family": f, "input_tokens": inT, "cache_read_tokens": cT,
				"output_tokens": outT, "thoughts_tokens": thT, "effective_tokens": effT,
				"cost_usd_display": usd, "status_code": sc, "created_at": ts,
			})
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "rows": list})
}

func (h *Hub) handleMeTokens(w http.ResponseWriter, r *http.Request) {
	_, u, _, ok := h.requireUserSession(w, r)
	if !ok {
		return
	}
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "GET required"})
		return
	}
	toks, err := h.tokens.ListTokens(r.Context(), u.ID)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "internal_error"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "tokens": toks})
}

func (h *Hub) handleMeTokenItem(w http.ResponseWriter, r *http.Request) {
	_, u, clientIP, ok := h.requireUserSession(w, r)
	if !ok {
		return
	}
	if r.Method != http.MethodDelete {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "DELETE required"})
		return
	}
	tokenID := strings.Trim(strings.TrimPrefix(r.URL.Path, "/enterprise/api/me/tokens/"), "/")
	var ownerID string
	if err := h.store.readerDB.QueryRowContext(r.Context(), `SELECT user_id FROM enterprise_tokens WHERE id = ?`, tokenID).Scan(&ownerID); err != nil || ownerID != u.ID {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "token_not_found"})
		return
	}
	_ = h.tokens.RevokeToken(r.Context(), tokenID)
	_ = h.audit.Append(r.Context(), u.Username, "self_token_revoke", u.Username, clientIP, map[string]any{"token_id": tokenID})
	h.activity.Record(r.Context(), UserActivityInput{UserID: u.ID, Username: u.Username, EventType: "token_revoked", Status: "warn", Reason: "self_revoke", IP: clientIP, UserAgent: r.UserAgent()})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (h *Hub) handleMePassword(w http.ResponseWriter, r *http.Request) {
	_, u, clientIP, ok := h.requireUserSession(w, r)
	if !ok {
		return
	}
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "POST required"})
		return
	}
	rlKey := "usr_pw:" + u.ID
	if ok, retry := h.userRL.CheckAllowed(rlKey); !ok {
		w.Header().Set("Retry-After", fmt.Sprintf("%d", int(retry.Seconds())+1))
		writeJSON(w, http.StatusTooManyRequests, map[string]any{"error": "too_many_attempts"})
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
	pwOK, vErr := h.store.keys.VerifyPasswordCtx(r.Context(), in.CurrentPassword, u.PasswordHash)
	if errors.Is(vErr, ErrTooManyStreams) {
		writeJSON(w, http.StatusTooManyRequests, map[string]any{"error": "auth_overloaded"})
		return
	}
	if !pwOK {
		h.userRL.RecordFailure(rlKey)
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "invalid_current_password"})
		return
	}
	if u.TOTPEnabled {
		totpOK := false
		if pt, dErr := h.store.keys.Decrypt(DomainTOTPEnc, u.TOTPSecretEnc); dErr == nil {
			step, valid := VerifyTOTPBytes(pt, in.TOTPCode, time.Now().UTC(), u.LastTOTPStep)
			pt.Clear()
			if valid {
				if won, uErr := h.store.UpdateUserLastTOTPStep(r.Context(), u.ID, step); uErr == nil && won {
					totpOK = true
				}
			}
		}
		if !totpOK {
			h.userRL.RecordFailure(rlKey)
			writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "invalid_totp_code"})
			return
		}
	}
	h.userRL.Reset(rlKey)
	if err := h.store.SetUserPassword(r.Context(), u.ID, in.NewPassword, false); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	_ = h.tokens.RevokeAllUserTokens(r.Context(), u.ID)
	_ = h.audit.Append(r.Context(), u.Username, "self_password_change", u.Username, clientIP, nil)
	h.activity.Record(r.Context(), UserActivityInput{UserID: u.ID, Username: u.Username, EventType: "password_changed", Status: "ok", IP: clientIP, UserAgent: r.UserAgent()})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (h *Hub) handleMeTOTPSetup(w http.ResponseWriter, r *http.Request) {
	sess, u, _, ok := h.requireUserSession(w, r)
	if !ok {
		return
	}
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "POST required"})
		return
	}
	if u.TOTPEnabled {
		var in struct {
			Password string `json:"password"`
			TOTPCode string `json:"totp_code"`
		}
		_ = DecodeStrictJSON(w, r, 8<<10, &in)
		rlKey := "usr_2fa_reset:" + u.ID
		if ok, retry := h.userRL.CheckAllowed(rlKey); !ok {
			w.Header().Set("Retry-After", fmt.Sprintf("%d", int(retry.Seconds())+1))
			writeJSON(w, http.StatusTooManyRequests, map[string]any{"error": "too_many_attempts"})
			return
		}
		pwOK, _ := h.store.keys.VerifyPasswordCtx(r.Context(), in.Password, u.PasswordHash)
		totpOK := false
		if pwOK {
			if pt, dErr := h.store.keys.Decrypt(DomainTOTPEnc, u.TOTPSecretEnc); dErr == nil {
				step, valid := VerifyTOTPBytes(pt, in.TOTPCode, time.Now().UTC(), u.LastTOTPStep)
				pt.Clear()
				if valid {
					if won, uErr := h.store.UpdateUserLastTOTPStep(r.Context(), u.ID, step); uErr == nil && won {
						totpOK = true
					}
				}
			}
		}
		if !pwOK || !totpOK {
			h.userRL.RecordFailure(rlKey)
			writeJSON(w, http.StatusForbidden, map[string]any{"error": ErrStepUpRequired.Error()})
			return
		}
		h.userRL.Reset(rlKey)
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
	// Hold pending secret in memory bound to this session without touching active DB 2FA state.
	h.pendingUser2FAMu.Lock()
	h.pendingUser2FA[u.ID] = &pendingTOTPSetup{
		secretEnc:   enc,
		sessionHash: sess.IDHash,
		expiresAt:   time.Now().UTC().Add(pendingTOTPTL),
	}
	h.pendingUser2FAMu.Unlock()

	cfg := h.GetConfig()
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":          true,
		"secret":      sec,
		"otpauth_uri": BuildOTPAuthURI(cfg.OrgName, u.Username, sec),
	})
}

func (h *Hub) handleMeTOTPEnable(w http.ResponseWriter, r *http.Request) {
	sess, u, clientIP, ok := h.requireUserSession(w, r)
	if !ok {
		return
	}
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "POST required"})
		return
	}
	rlKey := "usr_2fa_enable:" + u.ID
	if ok, retry := h.userRL.CheckAllowed(rlKey); !ok {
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
	h.pendingUser2FAMu.Lock()
	pending := h.pendingUser2FA[u.ID]
	h.pendingUser2FAMu.Unlock()
	now := time.Now().UTC()
	if pending == nil || pending.secretEnc == "" || pending.sessionHash != sess.IDHash || now.After(pending.expiresAt) {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "totp_not_prepared"})
		return
	}
	pt, err := h.store.keys.Decrypt(DomainTOTPEnc, pending.secretEnc)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "totp_not_prepared"})
		return
	}
	step, valid := VerifyTOTPBytes(pt, in.Code, now, 0)
	pt.Clear()
	if !valid {
		h.userRL.RecordFailure(rlKey)
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "invalid_totp_code"})
		return
	}
	h.userRL.Reset(rlKey)
	if err := h.store.SetUserTOTP(r.Context(), u.ID, pending.secretEnc, true, sess.IDHash); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "internal_error"})
		return
	}
	_, _ = h.store.UpdateUserLastTOTPStep(r.Context(), u.ID, step)
	h.pendingUser2FAMu.Lock()
	delete(h.pendingUser2FA, u.ID)
	h.pendingUser2FAMu.Unlock()

	_ = h.audit.Append(r.Context(), u.Username, "self_totp_enabled", u.Username, clientIP, nil)
	h.activity.Record(r.Context(), UserActivityInput{UserID: u.ID, Username: u.Username, EventType: "totp_enabled", Status: "ok", IP: clientIP, UserAgent: r.UserAgent()})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}
