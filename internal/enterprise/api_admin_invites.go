package enterprise

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

func buildConnectInviteLink(cfg Config, r *http.Request, rawInvite string) string {
	srv := strings.TrimSpace(cfg.PublicURL)
	if srv == "" && r != nil && strings.TrimSpace(r.Host) != "" {
		scheme := "http"
		if IsRequestHTTPS(r, cfg.TrustedProxyCIDRs) {
			scheme = "https"
		}
		srv = scheme + "://" + strings.TrimSpace(r.Host)
	}
	if srv == "" {
		srv = fmt.Sprintf("http://127.0.0.1:%d", cfg.Port)
	}
	u, err := url.Parse(srv)
	if err != nil || u.Host == "" {
		return "agy-ent://127.0.0.1:42000?invite=" + url.QueryEscape(rawInvite) + "&scheme=http"
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		scheme = "https"
	}
	q := url.Values{}
	q.Set("invite", rawInvite)
	q.Set("scheme", scheme)
	if strings.TrimSpace(cfg.OrgName) != "" {
		q.Set("org", strings.TrimSpace(cfg.OrgName))
	}
	return "agy-ent://" + u.Host + "?" + q.Encode()
}

func (h *Hub) handleAdminUserInvites(w http.ResponseWriter, r *http.Request, sess *Session, clientIP, userID string) {
	cfg := h.GetConfig()
	switch r.Method {
	case http.MethodGet:
		invs, err := h.store.ListUserInvites(r.Context(), userID)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "list_invites_failed"})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "invites": invs})
	case http.MethodPost:
		var in struct {
			Label         string `json:"label"`
			TokenTTLDays  int    `json:"token_ttl_days"`
			RevokePending *bool  `json:"revoke_previous_pending"`
		}
		_ = DecodeStrictJSON(w, r, 8<<10, &in)
		ttl := in.TokenTTLDays
		if ttl <= 0 {
			ttl = cfg.Baseline.DefaultTokenTTLDays
		}
		revokePrev := true
		if in.RevokePending != nil {
			revokePrev = *in.RevokePending
		}
		raw, inv, err := h.store.CreateInvite(r.Context(), userID, in.Label, sess.Username, ttl, revokePrev)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		link := buildConnectInviteLink(cfg, r, raw)
		_ = h.audit.Append(r.Context(), sess.Username, "invite_create", inv.Username, clientIP, map[string]any{
			"invite_id": inv.ID, "prefix": inv.CodePrefix, "expires_at": inv.ExpiresAt.Format("2006-01-02T15:04:05Z"),
		})
		writeJSON(w, http.StatusCreated, map[string]any{
			"ok":           true,
			"invite":       inv,
			"raw_invite":   raw,
			"connect_link": link,
		})
	default:
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "GET or POST required"})
	}
}

func (h *Hub) handleAdminInviteItem(w http.ResponseWriter, r *http.Request) {
	sess, clientIP, ok := h.requireAdminSession(w, r)
	if !ok {
		return
	}
	if r.Method != http.MethodDelete {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "DELETE required"})
		return
	}
	inviteID := strings.Trim(strings.TrimPrefix(r.URL.Path, "/enterprise/api/admin/invites/"), "/")
	if inviteID == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "missing invite id"})
		return
	}
	if err := h.store.RevokeInvite(r.Context(), inviteID); err != nil {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "invite_not_found"})
		return
	}
	_ = h.audit.Append(r.Context(), sess.Username, "invite_revoke", inviteID, clientIP, nil)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// handleInviteRedeem atomically exchanges a single-use 24h agy_inv_ code for a device-bound agy_ent_ bearer token.
func (h *Hub) handleInviteRedeem(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "POST required"})
		return
	}
	cfg := h.GetConfig()
	clientIP := ExtractClientIP(r, cfg.TrustedProxyCIDRs)
	rlKey := "inv_ip:" + RateLimitIPKey(clientIP)
	if ok, retry := h.inviteRL.CheckAllowed(rlKey); !ok {
		h.activity.RecordDebounced(r.Context(), "inv_rl:"+clientIP, activityFailureDebounce, UserActivityInput{
			EventType: "invite_redeem_failed", Status: "error", Reason: "too_many_attempts", IP: clientIP, UserAgent: r.UserAgent(),
		})
		w.Header().Set("Retry-After", fmt.Sprintf("%d", int(retry.Seconds())+1))
		writeJSON(w, http.StatusTooManyRequests, map[string]any{"error": "too_many_attempts"})
		return
	}
	var in struct {
		InviteCode string `json:"invite_code"`
		DeviceInfo string `json:"device_info"`
		TokenLabel string `json:"token_label"`
	}
	if err := DecodeStrictJSON(w, r, 8<<10, &in); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_request"})
		return
	}
	inv, err := h.store.RedeemInviteAtomic(r.Context(), in.InviteCode, clientIP, in.DeviceInfo)
	if err != nil {
		var failUID, failUname, failPfx string
		if inv != nil {
			failUID = inv.UserID
			failPfx = inv.CodePrefix
			if uInfo, uErr := h.store.GetUserByID(r.Context(), inv.UserID); uErr == nil && uInfo != nil {
				failUname = uInfo.Username
			}
		} else {
			failPfx = safeTokenPrefix(in.InviteCode)
		}
		switch {
		case errors.Is(err, ErrInviteExpired):
			h.activity.Record(r.Context(), UserActivityInput{
				UserID: failUID, Username: failUname, EventType: "invite_redeem_failed", Status: "error", Reason: "invite_expired", IP: clientIP, DeviceInfo: in.DeviceInfo, TokenPrefix: failPfx, UserAgent: r.UserAgent(),
			})
			writeJSON(w, http.StatusGone, map[string]any{
				"error":   ErrInviteExpired.Error(),
				"message": "Invite link expired (24-hour validity). Ask your administrator for a new invite link.",
			})
			return
		case errors.Is(err, ErrInviteUsed):
			h.activity.Record(r.Context(), UserActivityInput{
				UserID: failUID, Username: failUname, EventType: "invite_redeem_failed", Status: "error", Reason: "invite_used", IP: clientIP, DeviceInfo: in.DeviceInfo, TokenPrefix: failPfx, UserAgent: r.UserAgent(),
			})
			writeJSON(w, http.StatusGone, map[string]any{
				"error":   ErrInviteUsed.Error(),
				"message": "Invite link was already used. Ask your administrator for a new invite link.",
			})
			return
		case errors.Is(err, ErrInviteRevoked):
			h.activity.Record(r.Context(), UserActivityInput{
				UserID: failUID, Username: failUname, EventType: "invite_redeem_failed", Status: "error", Reason: "invite_revoked", IP: clientIP, DeviceInfo: in.DeviceInfo, TokenPrefix: failPfx, UserAgent: r.UserAgent(),
			})
			writeJSON(w, http.StatusGone, map[string]any{
				"error":   ErrInviteRevoked.Error(),
				"message": "Invite link was revoked by your administrator.",
			})
			return
		default:
			h.inviteRL.RecordFailure(rlKey)
			h.activity.RecordDebounced(r.Context(), "inv_bad:"+clientIP+":"+failPfx, activityFailureDebounce, UserActivityInput{
				UserID: failUID, Username: failUname, EventType: "invite_redeem_failed", Status: "error", Reason: "invalid_invite_code", IP: clientIP, DeviceInfo: in.DeviceInfo, TokenPrefix: failPfx, UserAgent: r.UserAgent(),
			})
			writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "invalid_invite_code"})
			return
		}
	}

	u, err := h.store.GetUserByID(r.Context(), inv.UserID)
	if err != nil || u.Status != "active" {
		uname := ""
		if u != nil {
			uname = u.Username
		}
		h.activity.Record(r.Context(), UserActivityInput{
			UserID: inv.UserID, Username: uname, EventType: "invite_redeem_failed", Status: "error", Reason: "account_suspended", IP: clientIP, DeviceInfo: in.DeviceInfo, TokenPrefix: inv.CodePrefix, UserAgent: r.UserAgent(),
		})
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "account_suspended"})
		return
	}
	if len(u.AllowedCIDRs) > 0 && !IPInCIDRs(clientIP, u.AllowedCIDRs) {
		h.activity.Record(r.Context(), UserActivityInput{
			UserID: u.ID, Username: u.Username, EventType: "invite_redeem_failed", Status: "error", Reason: "ip_not_allowed", IP: clientIP, DeviceInfo: in.DeviceInfo, TokenPrefix: inv.CodePrefix, UserAgent: r.UserAgent(),
		})
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "ip_not_allowed"})
		return
	}
	lbl := strings.TrimSpace(in.TokenLabel)
	if lbl == "" {
		lbl = "invite-device"
	}
	ttl := inv.TokenTTLDays
	if ttl <= 0 {
		ttl = cfg.Baseline.DefaultTokenTTLDays
	}
	rawTok, tok, err := h.tokens.IssueToken(r.Context(), u.ID, lbl, in.DeviceInfo, ttl)
	if err != nil {
		h.activity.Record(r.Context(), UserActivityInput{
			UserID: u.ID, Username: u.Username, EventType: "invite_redeem_failed", Status: "error", Reason: "max_tokens_reached", IP: clientIP, DeviceInfo: in.DeviceInfo, TokenPrefix: inv.CodePrefix, UserAgent: r.UserAgent(), Detail: map[string]any{"error": err.Error()},
		})
		writeJSON(w, http.StatusTooManyRequests, map[string]any{"error": err.Error()})
		return
	}
	h.store.SetInviteIssuedToken(r.Context(), inv.ID, tok.ID)
	_ = h.audit.Append(r.Context(), u.Username, "invite_redeem", u.Username, clientIP, map[string]any{
		"invite_id": inv.ID, "token_prefix": tok.TokenPrefix, "device": in.DeviceInfo,
	})
	h.activity.Record(r.Context(), UserActivityInput{
		UserID: u.ID, Username: u.Username, EventType: "invite_redeem", Status: "ok", IP: clientIP, DeviceInfo: in.DeviceInfo, TokenPrefix: tok.TokenPrefix, UserAgent: r.UserAgent(), Detail: map[string]any{"label": lbl, "invite_id": inv.ID},
	})

	upModels, _ := h.modelCache.Get(r.Context(), h.upstream, cfg.UpstreamAccounts)
	snap := h.quota.SnapshotUserQuota(h.EffectiveConfigForUser(r.Context(), cfg, u), u, upModels)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":           true,
		"org_name":     cfg.OrgName,
		"username":     u.Username,
		"display_name": u.DisplayName,
		"token":        rawTok,
		"token_meta":   tok,
		"quota":        snap,
	})
}
