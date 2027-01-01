package enterprise

import (
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/RezaRashidi/antigravity-suite-manager/internal/netprobe"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/redact"
)

func (h *Hub) handleAdminOverview(w http.ResponseWriter, r *http.Request) {
	if _, _, ok := h.requireAdminSession(w, r); !ok {
		return
	}
	cfg := h.GetConfig()
	users, _ := h.store.ListUsers(r.Context())
	activeUsers, suspendedUsers := 0, 0
	for _, u := range users {
		if u.Status == "active" {
			activeUsers++
		} else {
			suspendedUsers++
		}
	}
	totalStreams, byUser, byUpstream, liveStreams := h.quota.ActiveStreamsSnapshot()
	activeStreamUsers := len(byUser)
	var upStates map[string]UpstreamQuotaState
	var upModels []UpstreamModelMeta
	if h.upstream != nil {
		upStates, _ = h.upstream.UpstreamQuotaStates(r.Context(), cfg.UpstreamAccounts)
		upModels, _ = h.modelCache.Get(r.Context(), h.upstream, cfg.UpstreamAccounts)
	}
	var sum5hTok, sumWeekTok, sumIn, sumCache int64
	var sumWeekUSD float64
	cutoff5h := time.Now().UTC().Add(-window5hDuration).Format(time.RFC3339)
	cutoffW := time.Now().UTC().Add(-windowWeeklyDuration).Format(time.RFC3339)
	_ = h.store.readerDB.QueryRowContext(r.Context(), `
		SELECT COALESCE(SUM(effective_tokens),0) FROM enterprise_usage_ledger WHERE created_at >= ?
	`, cutoff5h).Scan(&sum5hTok)
	_ = h.store.readerDB.QueryRowContext(r.Context(), `
		SELECT COALESCE(SUM(effective_tokens),0), COALESCE(SUM(input_tokens),0), COALESCE(SUM(cache_read_tokens),0), COALESCE(SUM(cost_usd_display),0)
		FROM enterprise_usage_ledger WHERE created_at >= ?
	`, cutoffW).Scan(&sumWeekTok, &sumIn, &sumCache, &sumWeekUSD)
	cacheHitPct := 0.0
	if sumIn > 0 {
		cacheHitPct = float64(sumCache) * 100.0 / float64(sumIn)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":                  true,
		"org_name":            cfg.OrgName,
		"public_url":          cfg.PublicURL,
		"upstream_mode":       cfg.UpstreamMode,
		"upstream_accounts":   cfg.UpstreamAccounts,
		"upstream_states":     upStates,
		"upstream_models":     upModels,
		"users_total":         len(users),
		"users_active":        activeUsers,
		"users_suspended":     suspendedUsers,
		"active_streams":      totalStreams,
		"active_stream_users": activeStreamUsers,
		"active_by_upstream":  byUpstream,
		"live_streams":        liveStreams,
		"tokens_5h":           sum5hTok,
		"tokens_weekly":       sumWeekTok,
		"cost_usd_display":    sumWeekUSD,
		"cache_hit_pct":       cacheHitPct,
		"boost_policy":        cfg.Boost,
		"server_update":       h.cachedUpdateMetaNonBlocking(),
	})
}

func (h *Hub) handleAdminConfig(w http.ResponseWriter, r *http.Request) {
	sess, clientIP, ok := h.requireAdminSession(w, r)
	if !ok {
		return
	}
	cfg := h.GetConfig()
	if r.Method == http.MethodGet {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "config": cfg})
		return
	}
	if r.Method != http.MethodPut {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "GET or PUT required"})
		return
	}
	var in struct {
		OrgName               *string      `json:"org_name"`
		PublicURL             *string      `json:"public_url"`
		UpstreamMode          *string      `json:"upstream_mode"`
		UpstreamAccounts      []string     `json:"upstream_accounts"`
		TrustedProxyCIDRs     []string     `json:"trusted_proxy_cidrs"`
		AdminAllowedCIDRs     []string     `json:"admin_allowed_cidrs"`
		GlobalMaxStreams      *int         `json:"global_max_concurrent_streams"`
		MaxStreamsPerUpstream *int         `json:"max_streams_per_upstream"`
		UpstreamUserAgent     *string      `json:"upstream_user_agent"`
		MaxRequestBodyMB      *int         `json:"max_request_body_mb"`
		MaxStreamDurationSec  *int         `json:"max_stream_duration_sec"`
		LedgerRetentionDays   *int         `json:"ledger_retention_days"`
		AdminSessionIdleHours *int         `json:"admin_session_idle_hours"`
		AdminSessionMaxDays   *int         `json:"admin_session_max_days"`
		WeeklyResetMode       *string      `json:"weekly_reset_mode"`
		Sync5hWithUpstream    *bool        `json:"sync_5h_with_upstream"`
		MaxTokenSubnets       *int         `json:"max_token_subnets"`
		WebhookAlertURL       *string      `json:"webhook_alert_url"`
		Boost                 *BoostPolicy `json:"boost_policy"`
		StepUpPassword        string       `json:"step_up_password"`
		StepUpTOTP            string       `json:"step_up_totp"`
	}
	if err := DecodeStrictJSON(w, r, 64<<10, &in); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	// Changing admin_allowed_cidrs, trusted_proxy_cidrs, or webhook_alert_url requires step-up re-authentication.
	webhookChanged := in.WebhookAlertURL != nil && strings.TrimSpace(*in.WebhookAlertURL) != cfg.WebhookAlertURL
	if in.AdminAllowedCIDRs != nil || in.TrustedProxyCIDRs != nil || webhookChanged {
		if !h.verifyStepUpReauth(r, clientIP, cfg, in.StepUpPassword, in.StepUpTOTP) {
			writeJSON(w, http.StatusForbidden, map[string]any{"error": ErrStepUpRequired.Error()})
			return
		}
	}
	if in.WebhookAlertURL != nil {
		wh := strings.TrimSpace(*in.WebhookAlertURL)
		if wh != "" {
			if err := netprobe.ValidatePublicHTTPSURL(r.Context(), wh); err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_webhook_url"})
				return
			}
		}
	}
	if in.OrgName != nil {
		cfg.OrgName = strings.TrimSpace(*in.OrgName)
	}
	if in.PublicURL != nil {
		cfg.PublicURL = strings.TrimSpace(*in.PublicURL)
	}
	if in.UpstreamMode != nil {
		cfg.UpstreamMode = strings.TrimSpace(*in.UpstreamMode)
	}
	if in.UpstreamAccounts != nil {
		cfg.UpstreamAccounts = in.UpstreamAccounts
		h.modelCache.Invalidate()
	}
	if in.TrustedProxyCIDRs != nil {
		cfg.TrustedProxyCIDRs = in.TrustedProxyCIDRs
	}
	if in.AdminAllowedCIDRs != nil {
		cfg.AdminAllowedCIDRs = in.AdminAllowedCIDRs
	}
	if in.GlobalMaxStreams != nil {
		if *in.GlobalMaxStreams < 1 || *in.GlobalMaxStreams > 512 {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "global_max_concurrent_streams must be 1..512"})
			return
		}
		cfg.GlobalMaxStreams = *in.GlobalMaxStreams
	}
	if in.MaxStreamsPerUpstream != nil {
		if *in.MaxStreamsPerUpstream < 1 || *in.MaxStreamsPerUpstream > 128 {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "max_streams_per_upstream must be 1..128"})
			return
		}
		cfg.MaxStreamsPerUpstream = *in.MaxStreamsPerUpstream
	}
	if in.UpstreamUserAgent != nil {
		ua := strings.TrimSpace(*in.UpstreamUserAgent)
		if !isValidAdminUserAgentOverride(ua) {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid upstream_user_agent"})
			return
		}
		cfg.UpstreamUserAgent = ua
	}
	if in.MaxRequestBodyMB != nil {
		if *in.MaxRequestBodyMB < 1 || *in.MaxRequestBodyMB > 64 {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "max_request_body_mb must be 1..64"})
			return
		}
		cfg.MaxRequestBodyMB = *in.MaxRequestBodyMB
	}
	if in.MaxStreamDurationSec != nil {
		if *in.MaxStreamDurationSec < 30 || *in.MaxStreamDurationSec > 3600 {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "max_stream_duration_sec must be 30..3600"})
			return
		}
		cfg.MaxStreamDurationSec = *in.MaxStreamDurationSec
	}
	if in.LedgerRetentionDays != nil {
		if *in.LedgerRetentionDays < 7 || *in.LedgerRetentionDays > 3650 {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "ledger_retention_days must be 7..3650"})
			return
		}
		cfg.LedgerRetentionDays = *in.LedgerRetentionDays
	}
	if in.AdminSessionIdleHours != nil {
		if *in.AdminSessionIdleHours < 1 || *in.AdminSessionIdleHours > 720 {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "admin_session_idle_hours must be 1..720"})
			return
		}
		cfg.AdminSessionIdleHours = *in.AdminSessionIdleHours
	}
	if in.AdminSessionMaxDays != nil {
		if *in.AdminSessionMaxDays < 1 || *in.AdminSessionMaxDays > 90 {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "admin_session_max_days must be 1..90"})
			return
		}
		cfg.AdminSessionMaxDays = *in.AdminSessionMaxDays
	}
	if in.WeeklyResetMode != nil {
		m := strings.ToLower(strings.TrimSpace(*in.WeeklyResetMode))
		switch m {
		case "auto", "sync_upstream", "primary_anchor", "account_affinity", "rolling_7d":
			cfg.WeeklyResetMode = m
		default:
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid weekly_reset_mode"})
			return
		}
	}
	if in.Sync5hWithUpstream != nil {
		cfg.Sync5hWithUpstream = *in.Sync5hWithUpstream
	}
	if in.MaxTokenSubnets != nil {
		if *in.MaxTokenSubnets < 0 || *in.MaxTokenSubnets > 16 {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "max_token_subnets must be 0..16"})
			return
		}
		cfg.MaxTokenSubnets = *in.MaxTokenSubnets
	}
	if in.WebhookAlertURL != nil {
		cfg.WebhookAlertURL = strings.TrimSpace(*in.WebhookAlertURL)
	}
	if in.Boost != nil {
		cfg.Boost = *in.Boost
	}
	if err := h.SaveConfig(r.Context(), cfg); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": redact.Text(err.Error())})
		return
	}
	_ = h.audit.Append(r.Context(), sess.Username, "config_update", "", clientIP, map[string]any{"org": cfg.OrgName, "upstream_mode": cfg.UpstreamMode})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "config": cfg})
}

func (h *Hub) handleAdminBaseline(w http.ResponseWriter, r *http.Request) {
	sess, clientIP, ok := h.requireAdminSession(w, r)
	if !ok {
		return
	}
	cfg := h.GetConfig()
	if r.Method == http.MethodGet {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "baseline": cfg.Baseline})
		return
	}
	if r.Method != http.MethodPut {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "GET or PUT required"})
		return
	}
	var bp BaselinePolicy
	if err := DecodeStrictJSON(w, r, 64<<10, &bp); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	cfg.Baseline = bp
	if err := h.SaveConfig(r.Context(), cfg); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": redact.Text(err.Error())})
		return
	}
	_ = h.audit.Append(r.Context(), sess.Username, "baseline_update", "", clientIP, map[string]any{
		"global_5h_tokens": bp.Global5hTokens, "global_weekly_tokens": bp.GlobalWeeklyTokens,
	})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "baseline": bp})
}

func (h *Hub) handleAdminBaselineApplyAll(w http.ResponseWriter, r *http.Request) {
	sess, clientIP, ok := h.requireAdminSession(w, r)
	if !ok {
		return
	}
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "POST required"})
		return
	}
	users, err := h.store.ListUsers(r.Context())
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	updated := 0
	for _, u := range users {
		u.UseBaseline = true
		u.QuotaOverride = UserQuotaOverride{}
		u.AllowedModels = []string{}
		u.ModelQuotas = map[string]ModelQuotaRule{}
		u.MaxConcurrent = 0
		if h.store.UpdateUser(r.Context(), u) == nil {
			h.tokens.InvalidateUser(u.ID)
			updated++
		}
	}
	_ = h.audit.Append(r.Context(), sess.Username, "baseline_apply_all", "", clientIP, map[string]any{"updated": updated})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "updated": updated})
}

func (h *Hub) handleAdminBoostPreview(w http.ResponseWriter, r *http.Request) {
	if _, _, ok := h.requireAdminSession(w, r); !ok {
		return
	}
	cfg := h.GetConfig()
	fam := strings.TrimSpace(r.URL.Query().Get("family"))
	if fam == "" {
		fam = "gemini"
	}
	users, _ := h.store.ListUsers(r.Context())
	var upState UpstreamQuotaState
	if h.upstream != nil {
		if m, err := h.upstream.UpstreamQuotaStates(r.Context(), cfg.UpstreamAccounts); err == nil {
			upState = m[fam]
		}
	}
	prev := h.boost.PreviewBoost(cfg, fam, users, upState, defaultProWeekly100Pct, time.Now().UTC())
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "preview": prev})
}

func (h *Hub) handleAdminBoostApply(w http.ResponseWriter, r *http.Request) {
	sess, clientIP, ok := h.requireAdminSession(w, r)
	if !ok {
		return
	}
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "POST required"})
		return
	}
	var in struct {
		Family      string            `json:"family"`
		ExpiresAt   string            `json:"expires_at"`
		Reason      string            `json:"reason"`
		Allocations []BoostAllocation `json:"allocations"`
	}
	if err := DecodeStrictJSON(w, r, 64<<10, &in); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	exp, _ := time.Parse(time.RFC3339, in.ExpiresAt)
	if err := h.boost.ApplyBoost(r.Context(), sess.Username, clientIP, in.Family, in.Allocations, exp, in.Reason); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (h *Hub) handleAdminBoostRevert(w http.ResponseWriter, r *http.Request) {
	sess, clientIP, ok := h.requireAdminSession(w, r)
	if !ok {
		return
	}
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "POST required"})
		return
	}
	var in struct {
		Family string `json:"family"`
	}
	_ = DecodeStrictJSON(w, r, 8<<10, &in)
	n, err := h.boost.RevertActiveBoosts(r.Context(), sess.Username, clientIP, in.Family)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "revoked": n})
}

func (h *Hub) handleAdminReserveGrant(w http.ResponseWriter, r *http.Request) {
	sess, clientIP, ok := h.requireAdminSession(w, r)
	if !ok {
		return
	}
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "POST required"})
		return
	}
	var in struct {
		UserID      string `json:"user_id"`
		Family      string `json:"family"`
		Window      string `json:"window"`
		DeltaTokens int64  `json:"delta_tokens"`
		ExpiresHrs  int    `json:"expires_hours"`
		Reason      string `json:"reason"`
	}
	if err := DecodeStrictJSON(w, r, 16<<10, &in); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	var exp *time.Time
	if in.ExpiresHrs > 0 {
		t := time.Now().UTC().Add(time.Duration(in.ExpiresHrs) * time.Hour)
		exp = &t
	}
	if err := h.boost.GrantFromReserve(r.Context(), sess.Username, clientIP, in.UserID, in.Family, in.Window, in.DeltaTokens, exp, in.Reason); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	cfg := h.GetConfig()
	h.audit.SendSecurityWebhook(cfg.WebhookAlertURL, "reserve_grant", fmt.Sprintf("actor=%s user=%s tokens=%d", sess.Username, in.UserID, in.DeltaTokens))
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (h *Hub) handleAdminAllTokens(w http.ResponseWriter, r *http.Request) {
	if _, _, ok := h.requireAdminSession(w, r); !ok {
		return
	}
	toks, err := h.tokens.ListTokens(r.Context(), "")
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "list_tokens_failed"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "tokens": toks})
}

func (h *Hub) handleAdminAuditVerify(w http.ResponseWriter, r *http.Request) {
	if _, _, ok := h.requireAdminSession(w, r); !ok {
		return
	}
	cnt, brokenID, err := h.audit.VerifyAuditChain(r.Context())
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "verified": cnt, "broken_id": brokenID, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "verified": cnt})
}

func (h *Hub) handleAdminTemplates(w http.ResponseWriter, r *http.Request) {
	if _, _, ok := h.requireAdminSession(w, r); !ok {
		return
	}
	cfg := h.GetConfig()
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"nginx":   RenderNginxConfig(cfg),
		"systemd": RenderSystemdUnit(cfg),
	})
}
