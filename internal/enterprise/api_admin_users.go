package enterprise

import (
	"net/http"
	"strings"
	"time"
)

func (h *Hub) handleAdminUsers(w http.ResponseWriter, r *http.Request) {
	sess, clientIP, ok := h.requireAdminSession(w, r)
	if !ok {
		return
	}
	cfg := h.GetConfig()
	switch r.Method {
	case http.MethodGet:
		users, err := h.store.ListUsers(r.Context())
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "list_users_failed"})
			return
		}
		upModels, _ := h.modelCache.Get(r.Context(), h.upstream, cfg.UpstreamAccounts)
		_, activeByUser := h.quota.ActiveStreamCounts()
		rows := make([]map[string]any, 0, len(users))
		for _, u := range users {
			effCfg := h.EffectiveConfigForUser(r.Context(), cfg, u)
			snap := h.quota.SnapshotUserQuota(effCfg, u, upModels)
			rows = append(rows, map[string]any{
				"user":           u,
				"quota":          snap,
				"active_streams": activeByUser[u.ID],
			})
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "users": rows})
	case http.MethodPost:
		var in struct {
			Username           string                    `json:"username"`
			DisplayName        string                    `json:"display_name"`
			Password           string                    `json:"password"`
			UseBaseline        *bool                     `json:"use_baseline"`
			QuotaProfileID     string                    `json:"quota_profile_id"`
			AnchorUpstreamID   string                    `json:"anchor_upstream_id"`
			Priority           float64                   `json:"priority"`
			CanUseReserve      bool                      `json:"can_use_reserve"`
			AllowedCIDRs       []string                  `json:"allowed_cidrs"`
			QuotaOverride      UserQuotaOverride         `json:"quota_override"`
			AllowedModels      []string                  `json:"allowed_models"`
			ModelQuotas        map[string]ModelQuotaRule `json:"model_quotas"`
			MaxConcurrent      int                       `json:"max_concurrent_streams"`
			MaxActiveTokens    int                       `json:"max_active_tokens"`
			MustChangePassword bool                      `json:"must_change_password"`
			Notes              string                    `json:"notes"`
			IssueInitialToken  bool                      `json:"issue_initial_token"`
			IssueInitialInvite bool                      `json:"issue_initial_invite"`
		}
		if err := DecodeStrictJSON(w, r, 64<<10, &in); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		useBase := true
		if in.UseBaseline != nil {
			useBase = *in.UseBaseline
		}
		u, err := h.store.CreateUser(r.Context(), CreateUserInput{
			Username:           in.Username,
			DisplayName:        in.DisplayName,
			Password:           in.Password,
			UseBaseline:        useBase,
			QuotaProfileID:     strings.TrimSpace(in.QuotaProfileID),
			AnchorUpstreamID:   strings.TrimSpace(in.AnchorUpstreamID),
			Priority:           in.Priority,
			CanUseReserve:      in.CanUseReserve,
			AllowedCIDRs:       in.AllowedCIDRs,
			QuotaOverride:      in.QuotaOverride,
			AllowedModels:      in.AllowedModels,
			ModelQuotas:        in.ModelQuotas,
			MaxConcurrent:      in.MaxConcurrent,
			MaxActiveTokens:    in.MaxActiveTokens,
			MustChangePassword: in.MustChangePassword,
			Notes:              in.Notes,
		})
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		var initialRaw string
		var initialTok *Token
		var initialInvite string
		var inviteMeta *Invite
		var connectLink string
		if in.IssueInitialInvite || in.IssueInitialToken {
			if rawInv, inv, iErr := h.store.CreateInvite(r.Context(), u.ID, "initial-invite", sess.Username, cfg.Baseline.DefaultTokenTTLDays, true); iErr == nil {
				initialInvite = rawInv
				inviteMeta = inv
				connectLink = buildConnectInviteLink(cfg, r, rawInv)
			}
		}
		if in.IssueInitialToken && !in.IssueInitialInvite {
			initialRaw, initialTok, _ = h.tokens.IssueToken(r.Context(), u.ID, "initial", "admin-provisioned", cfg.Baseline.DefaultTokenTTLDays)
		}
		_ = h.audit.Append(r.Context(), sess.Username, "user_create", u.Username, clientIP, map[string]any{"user_id": u.ID, "use_baseline": u.UseBaseline})
		writeJSON(w, http.StatusCreated, map[string]any{
			"ok":             true,
			"user":           u,
			"initial_token":  initialRaw,
			"token_meta":     initialTok,
			"initial_invite": initialInvite,
			"invite":         inviteMeta,
			"invite_meta":    inviteMeta,
			"connect_link":   connectLink,
		})
	default:
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "GET or POST required"})
	}
}

func (h *Hub) handleAdminUserItem(w http.ResponseWriter, r *http.Request) {
	sess, clientIP, ok := h.requireAdminSession(w, r)
	if !ok {
		return
	}
	rest := strings.TrimPrefix(r.URL.Path, "/enterprise/api/admin/users/")
	parts := strings.Split(strings.Trim(rest, "/"), "/")
	if len(parts) == 0 || parts[0] == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "missing user id"})
		return
	}
	userID := parts[0]
	sub := ""
	if len(parts) > 1 {
		sub = parts[1]
	}

	switch sub {
	case "":
		h.handleAdminUserCRUD(w, r, sess, clientIP, userID)
	case "password":
		h.handleAdminUserPassword(w, r, sess, clientIP, userID)
	case "quota-adjust":
		h.handleAdminUserQuotaAdjust(w, r, sess, clientIP, userID)
	case "tokens":
		h.handleAdminUserTokens(w, r, sess, clientIP, userID)
	case "invites":
		h.handleAdminUserInvites(w, r, sess, clientIP, userID)
	default:
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "unknown user action"})
	}
}

func (h *Hub) handleAdminUserCRUD(w http.ResponseWriter, r *http.Request, sess *Session, clientIP, userID string) {
	switch r.Method {
	case http.MethodPut:
		cur, err := h.store.GetUserByID(r.Context(), userID)
		if err != nil {
			writeJSON(w, http.StatusNotFound, map[string]any{"error": "user_not_found"})
			return
		}
		var in struct {
			DisplayName      *string                   `json:"display_name"`
			Status           *string                   `json:"status"`
			UseBaseline      *bool                     `json:"use_baseline"`
			QuotaProfileID   *string                   `json:"quota_profile_id"`
			AnchorUpstreamID *string                   `json:"anchor_upstream_id"`
			Priority         *float64                  `json:"priority"`
			CanUseReserve    *bool                     `json:"can_use_reserve"`
			AllowedCIDRs     []string                  `json:"allowed_cidrs"`
			QuotaOverride    *UserQuotaOverride        `json:"quota_override"`
			AllowedModels    []string                  `json:"allowed_models"`
			ModelQuotas      map[string]ModelQuotaRule `json:"model_quotas"`
			MaxConcurrent    *int                      `json:"max_concurrent_streams"`
			MaxActiveTokens  *int                      `json:"max_active_tokens"`
			Notes            *string                   `json:"notes"`
			RevokeOnSuspend  *bool                     `json:"revoke_tokens_on_suspend"`
		}
		if err := DecodeStrictJSON(w, r, 64<<10, &in); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		prevStatus := cur.Status
		if in.DisplayName != nil {
			cur.DisplayName = *in.DisplayName
		}
		if in.Status != nil && (*in.Status == "active" || *in.Status == "suspended") {
			cur.Status = *in.Status
		}
		if in.UseBaseline != nil {
			cur.UseBaseline = *in.UseBaseline
		}
		if in.QuotaProfileID != nil {
			cur.QuotaProfileID = strings.TrimSpace(*in.QuotaProfileID)
		}
		if in.AnchorUpstreamID != nil {
			cur.AnchorUpstreamID = strings.TrimSpace(*in.AnchorUpstreamID)
		}
		if in.Priority != nil && *in.Priority > 0 {
			cur.Priority = *in.Priority
		}
		if in.CanUseReserve != nil {
			cur.CanUseReserve = *in.CanUseReserve
		}
		if in.AllowedCIDRs != nil {
			cur.AllowedCIDRs = in.AllowedCIDRs
		}
		if in.QuotaOverride != nil {
			cur.QuotaOverride = *in.QuotaOverride
		}
		if in.AllowedModels != nil {
			cur.AllowedModels = in.AllowedModels
		}
		if in.ModelQuotas != nil {
			cur.ModelQuotas = in.ModelQuotas
		}
		if in.MaxConcurrent != nil && *in.MaxConcurrent >= 0 {
			cur.MaxConcurrent = *in.MaxConcurrent
		}
		if in.MaxActiveTokens != nil && *in.MaxActiveTokens > 0 {
			cur.MaxActiveTokens = *in.MaxActiveTokens
		}
		if in.Notes != nil {
			cur.Notes = *in.Notes
		}
		if err := h.store.UpdateUser(r.Context(), cur); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		h.tokens.InvalidateUser(cur.ID)
		killed := 0
		if cur.Status == "suspended" && prevStatus != "suspended" {
			killed = h.quota.CancelUserStreams(cur.ID)
			_ = h.store.DeletePrincipalSessions(r.Context(), "user", cur.ID)
			if in.RevokeOnSuspend == nil || *in.RevokeOnSuspend {
				_ = h.tokens.RevokeAllUserTokens(r.Context(), cur.ID)
			}
			h.activity.Record(r.Context(), UserActivityInput{
				UserID: cur.ID, Username: cur.Username, EventType: "user_suspended", Status: "warn", Reason: "admin_suspended", IP: clientIP, Detail: map[string]any{"by": sess.Username, "killed_streams": killed},
			})
		}
		_ = h.audit.Append(r.Context(), sess.Username, "user_update", cur.Username, clientIP, map[string]any{"status": cur.Status, "killed_streams": killed})
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "user": cur, "killed_streams": killed})
	case http.MethodDelete:
		u, err := h.store.GetUserByID(r.Context(), userID)
		if err != nil {
			writeJSON(w, http.StatusNotFound, map[string]any{"error": "user_not_found"})
			return
		}
		h.quota.DeleteUser(userID)
		h.tokens.InvalidateUser(userID)
		if err := h.store.DeleteUser(r.Context(), userID); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "delete_user_failed"})
			return
		}
		_ = h.audit.Append(r.Context(), sess.Username, "user_delete", u.Username, clientIP, nil)
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	default:
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "PUT or DELETE required"})
	}
}

func (h *Hub) handleAdminUserPassword(w http.ResponseWriter, r *http.Request, sess *Session, clientIP, userID string) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "POST required"})
		return
	}
	var in struct {
		Password   string `json:"password"`
		MustChange bool   `json:"must_change_password"`
	}
	if err := DecodeStrictJSON(w, r, 16<<10, &in); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	if err := h.store.SetUserPassword(r.Context(), userID, in.Password, in.MustChange); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	_ = h.audit.Append(r.Context(), sess.Username, "user_password_reset", userID, clientIP, nil)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (h *Hub) handleAdminUserQuotaAdjust(w http.ResponseWriter, r *http.Request, sess *Session, clientIP, userID string) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "POST required"})
		return
	}
	var in struct {
		Kind        string `json:"kind"` // "bonus" or "reset_marker"
		Family      string `json:"family"`
		Window      string `json:"window"`
		ModelID     string `json:"model_id"`
		DeltaTokens int64  `json:"delta_tokens"`
		ExpiresHrs  int    `json:"expires_hours"`
		Reason      string `json:"reason"`
	}
	if err := DecodeStrictJSON(w, r, 16<<10, &in); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	if in.Window != Window5h && in.Window != WindowWeekly {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "window must be 5h or weekly"})
		return
	}
	fam, famErr := NormalizeResetFamily(in.Family)
	if famErr != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": famErr.Error()})
		return
	}
	in.Family = fam
	if in.Kind != "reset_marker" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "only reset_marker is supported (bonus adjustments are disabled)"})
		return
	}
	in.DeltaTokens = 0
	var exp *time.Time
	if in.ExpiresHrs > 0 {
		t := time.Now().UTC().Add(time.Duration(in.ExpiresHrs) * time.Hour)
		exp = &t
	}
	adj := &QuotaAdjustment{
		UserID:      userID,
		Family:      in.Family,
		Window:      in.Window,
		ModelID:     in.ModelID,
		DeltaTokens: in.DeltaTokens,
		Kind:        in.Kind,
		Reason:      in.Reason,
		ExpiresAt:   exp,
		CreatedBy:   sess.Username,
	}
	if err := h.store.AddQuotaAdjustment(r.Context(), adj); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	_ = h.quota.ReloadUserAdjustments(r.Context(), userID)
	_ = h.audit.Append(r.Context(), sess.Username, "quota_adjust_"+in.Kind, userID, clientIP, adj)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "adjustment": adj})
}
