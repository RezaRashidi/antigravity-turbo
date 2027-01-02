package enterprise

import (
	"context"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"
)

const (
	// Thresholds tuned against observed Google CloudCode +/-0.4% inter-poll jitter while catching
	// genuine mid-cycle holiday/early refills (e.g. New Year Gemini refill 80.2% -> 98.8% with unchanged reset_at).
	earlyResetMinDeltaFrac        = 0.08
	earlyResetRefillFromMaxFrac   = 0.95
	earlyResetRefillToMinFrac     = 0.99
	earlyResetAdvanceMinShift     = 30 * time.Minute
	earlyResetAdvanceMinDeltaFrac = 0.05
	earlyResetDebounceWindow      = 15 * time.Minute
)

// DetectedQuotaReset describes an observed per-(family, window) upstream Google quota reset or refill.
type DetectedQuotaReset struct {
	Family       string
	Window       string
	Reason       string
	OldFraction  float64
	NewFraction  float64
	OldResetTime string
	NewResetTime string
}

// NormalizeResetFamily strictly allowlists quota reset family scopes ("all", "gemini", "claude").
func NormalizeResetFamily(raw string) (string, error) {
	f := strings.ToLower(strings.TrimSpace(raw))
	switch f {
	case "", "all":
		return "all", nil
	case "gemini", "claude":
		return f, nil
	default:
		return "", fmt.Errorf("%w: family must be all, gemini, or claude", ErrInvalidInput)
	}
}

// DetectUpstreamQuotaResets compares previous persisted upstream quota buckets against newly fetched buckets
// strictly per (family, window) so a Gemini-only early refill never resets Claude (or vice versa).
func DetectUpstreamQuotaResets(prev, next []QuotaBucketView) []DetectedQuotaReset {
	if len(prev) == 0 || len(next) == 0 {
		return nil
	}
	type bKey struct {
		fam string
		win string
	}
	prevMap := make(map[bKey]QuotaBucketView, len(prev))
	for _, b := range prev {
		if b.Window != Window5h && b.Window != WindowWeekly {
			continue
		}
		fam := strings.ToLower(strings.TrimSpace(b.Family))
		if fam == "" || fam == "all" {
			continue
		}
		prevMap[bKey{fam: fam, win: b.Window}] = b
	}
	var out []DetectedQuotaReset
	seen := map[bKey]bool{}
	for _, nb := range next {
		if nb.Window != Window5h && nb.Window != WindowWeekly {
			continue
		}
		fam := strings.ToLower(strings.TrimSpace(nb.Family))
		if fam == "" || fam == "all" {
			continue
		}
		k := bKey{fam: fam, win: nb.Window}
		if seen[k] {
			continue
		}
		ob, ok := prevMap[k]
		if !ok {
			continue
		}
		oldRT := strings.TrimSpace(ob.ResetTime)
		newRT := strings.TrimSpace(nb.ResetTime)
		delta := nb.Fraction - ob.Fraction

		reason := ""
		switch {
		case delta >= earlyResetMinDeltaFrac || (ob.Fraction <= earlyResetRefillFromMaxFrac && nb.Fraction >= earlyResetRefillToMinFrac):
			reason = "upstream_early_refill"
		case oldRT != "" && newRT == "" && nb.Fraction >= earlyResetRefillToMinFrac:
			reason = "upstream_reset_idle"
		case oldRT != "" && newRT != "" && delta >= earlyResetAdvanceMinDeltaFrac:
			oldT, err1 := time.Parse(time.RFC3339, oldRT)
			newT, err2 := time.Parse(time.RFC3339, newRT)
			if err1 == nil && err2 == nil && newT.Sub(oldT) > earlyResetAdvanceMinShift {
				reason = "upstream_cycle_advance"
			}
		}
		if reason != "" {
			seen[k] = true
			out = append(out, DetectedQuotaReset{
				Family:       fam,
				Window:       nb.Window,
				Reason:       reason,
				OldFraction:  ob.Fraction,
				NewFraction:  nb.Fraction,
				OldResetTime: oldRT,
				NewResetTime: newRT,
			})
		}
	}
	return out
}

// AddBulkResetMarkers inserts reset_marker adjustments for all target users across windows in one atomic SQLite transaction.
func (s *Store) AddBulkResetMarkers(ctx context.Context, userIDs []string, family string, windows []string, reason, createdBy string) (int, error) {
	if len(userIDs) == 0 || len(windows) == 0 {
		return 0, nil
	}
	fam, err := NormalizeResetFamily(family)
	if err != nil {
		return 0, err
	}
	now := time.Now().UTC()
	nowS := now.Format(time.RFC3339Nano)
	tx, err := s.writerDB.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("enterprise.store bulk reset begin tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	stmt, err := tx.PrepareContext(ctx, `
		INSERT INTO enterprise_quota_adjustments (
			id, user_id, family, window, model_id, delta_tokens, kind, reason, expires_at, created_by, created_at
		) VALUES (?, ?, ?, ?, '', 0, 'reset_marker', ?, NULL, ?, ?)
	`)
	if err != nil {
		return 0, fmt.Errorf("enterprise.store bulk reset prepare: %w", err)
	}
	defer stmt.Close()

	inserted := 0
	for _, uid := range userIDs {
		uid = strings.TrimSpace(uid)
		if uid == "" {
			continue
		}
		for _, win := range windows {
			if win != Window5h && win != WindowWeekly {
				continue
			}
			hexID, gErr := GenerateRandomHex(10)
			if gErr != nil {
				return 0, gErr
			}
			if _, eErr := stmt.ExecContext(ctx, "adj_"+hexID, uid, fam, win, reason, createdBy, nowS); eErr != nil {
				return 0, fmt.Errorf("enterprise.store bulk reset exec: %w", eErr)
			}
			inserted++
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("enterprise.store bulk reset commit: %w", err)
	}
	return inserted, nil
}

// ReloadAllUserAdjustments refreshes active reset markers and monotonic sequence cutoffs for all specified users.
func (qe *QuotaEngine) ReloadAllUserAdjustments(ctx context.Context, userIDs []string) error {
	if qe == nil || qe.store == nil || len(userIDs) == 0 {
		return nil
	}
	allAdjs, err := qe.store.ListActiveAdjustments(ctx, "", time.Now().UTC())
	if err != nil {
		return err
	}
	byUser := make(map[string][]QuotaAdjustment, len(userIDs))
	for _, a := range allAdjs {
		byUser[a.UserID] = append(byUser[a.UserID], a)
	}
	for _, uid := range userIDs {
		st := qe.getOrCreateUserState(uid)
		st.mu.Lock()
		adjs := byUser[uid]
		recordNewResetEventSeqLocked(st, adjs)
		st.adjustments = adjs
		st.mu.Unlock()
	}
	return nil
}

type modelWindowCutoff struct {
	winStart    time.Time
	resetSeq    uint64
	hasResetSeq bool
}

// resolveFamilyWindowCutoffLocked computes the effective event cutoff (anchor + family reset_marker)
// used by SnapshotUserQuota's per-model aggregation so Gemini resets clear gemini-* models without touching claude-*.
func resolveFamilyWindowCutoffLocked(st *userQuotaState, now time.Time, family, window string, anchor WindowAnchor) modelWindowCutoff {
	dur := window5hDuration
	if window == WindowWeekly {
		dur = windowWeeklyDuration
	}
	winStart := now.Add(-dur)
	if anchor.Synced {
		winStart = anchor.Start
	}
	var latestReset time.Time
	var latestResetID string
	for _, a := range st.adjustments {
		if a.RevokedAt != nil || (a.ExpiresAt != nil && now.After(*a.ExpiresAt)) || a.Window != window || a.Kind != "reset_marker" {
			continue
		}
		if a.ModelID != "" {
			continue
		}
		if a.Family != "all" && family != "all" && !strings.EqualFold(a.Family, family) {
			continue
		}
		if a.CreatedAt.After(latestReset) || (a.CreatedAt.Equal(latestReset) && st.resetEventSeq[a.ID] >= st.resetEventSeq[latestResetID]) {
			latestReset = a.CreatedAt
			latestResetID = a.ID
		}
	}
	var resetSeq uint64
	hasResetSeq := false
	if latestResetID != "" && st.resetEventSeq != nil {
		resetSeq, hasResetSeq = st.resetEventSeq[latestResetID]
	}
	if !latestReset.IsZero() && !hasResetSeq {
		if rc := latestReset.Add(time.Nanosecond); rc.After(winStart) {
			winStart = rc
		}
	}
	return modelWindowCutoff{winStart: winStart, resetSeq: resetSeq, hasResetSeq: hasResetSeq}
}

func (h *Hub) handleUpstreamQuotaReset(ctx context.Context, accountID, email string, resets []DetectedQuotaReset) {
	if h == nil || h.store == nil || h.quota == nil || len(resets) == 0 {
		return
	}
	cfg := h.GetConfig()
	mode := strings.ToLower(strings.TrimSpace(cfg.WeeklyResetMode))
	if mode == "rolling_7d" {
		return
	}
	accts, err := h.store.ListUpstreamAccountsCached(ctx)
	if err != nil {
		return
	}
	enabled := make([]UpstreamAccountView, 0, len(accts))
	for _, a := range accts {
		if a.Enabled {
			enabled = append(enabled, a)
		}
	}
	if len(enabled) == 0 {
		return
	}
	sort.SliceStable(enabled, func(i, j int) bool {
		if enabled[i].Priority != enabled[j].Priority {
			return enabled[i].Priority > enabled[j].Priority
		}
		return enabled[i].ID < enabled[j].ID
	})
	effMode := mode
	if effMode == "" || effMode == "auto" {
		if len(enabled) == 1 {
			effMode = "sync_upstream"
		} else {
			effMode = "primary_anchor"
		}
	}
	isPrimary := enabled[0].ID == accountID
	if (effMode == "sync_upstream" || effMode == "primary_anchor") && !isPrimary {
		return
	}

	users, err := h.store.ListUsers(ctx)
	if err != nil || len(users) == 0 {
		return
	}
	targetUsers := make([]string, 0, len(users))
	for _, u := range users {
		if effMode == "account_affinity" {
			aid := strings.TrimSpace(u.AnchorUpstreamID)
			if aid != "" && aid != accountID {
				continue
			}
			if aid == "" && !isPrimary {
				continue
			}
		}
		targetUsers = append(targetUsers, u.ID)
	}
	if len(targetUsers) == 0 {
		return
	}

	now := time.Now().UTC()
	activeAdjs, _ := h.store.ListActiveAdjustments(ctx, "", now)
	recentKey := func(uid, fam, win string) string { return uid + "|" + fam + "|" + win }
	recentlyReset := make(map[string]bool, len(activeAdjs))
	for _, a := range activeAdjs {
		if a.Kind == "reset_marker" && a.CreatedBy == "system:upstream-sync" && now.Sub(a.CreatedAt) < earlyResetDebounceWindow {
			recentlyReset[recentKey(a.UserID, strings.ToLower(a.Family), a.Window)] = true
		}
	}

	for _, r := range resets {
		if r.Window == Window5h && !cfg.Sync5hWithUpstream {
			if !((mode == "" || mode == "auto" || mode == "sync_upstream") && len(enabled) == 1) {
				continue
			}
		}
		var dueUsers []string
		for _, uid := range targetUsers {
			if !recentlyReset[recentKey(uid, r.Family, r.Window)] {
				dueUsers = append(dueUsers, uid)
			}
		}
		if len(dueUsers) == 0 {
			continue
		}
		if _, err := h.store.AddBulkResetMarkers(ctx, dueUsers, r.Family, []string{r.Window}, r.Reason, "system:upstream-sync"); err != nil {
			if h.hubLog != nil {
				h.hubLog.Warn("quota", "failed to apply automatic upstream quota reset markers", map[string]any{
					"account": email, "family": r.Family, "window": r.Window, "error": err.Error(),
				})
			}
			continue
		}
		_ = h.quota.ReloadAllUserAdjustments(ctx, dueUsers)
		if h.hubLog != nil {
			h.hubLog.Info("quota", "upstream early quota reset detected — synced user family window", map[string]any{
				"account": email, "family": r.Family, "window": r.Window, "reason": r.Reason,
				"old_pct": int(r.OldFraction * 100), "new_pct": int(r.NewFraction * 100),
				"old_reset": r.OldResetTime, "new_reset": r.NewResetTime, "users_reset": len(dueUsers),
			})
		}
		if h.audit != nil {
			_ = h.audit.Append(ctx, "system:upstream-sync", "quota_auto_reset_family", r.Family+"/"+r.Window, "127.0.0.1", map[string]any{
				"account": email, "family": r.Family, "window": r.Window, "reason": r.Reason,
				"old_frac": r.OldFraction, "new_frac": r.NewFraction, "users_reset": len(dueUsers),
			})
		}
	}
}

func (h *Hub) handleAdminUsersResetQuotaAll(w http.ResponseWriter, r *http.Request) {
	sess, clientIP, ok := h.requireAdminSession(w, r)
	if !ok {
		return
	}
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "POST required"})
		return
	}
	var in struct {
		Window string `json:"window"` // "5h", "weekly", or "both"
		Family string `json:"family"` // "all", "gemini", or "claude"
		Reason string `json:"reason"`
	}
	if err := DecodeStrictJSON(w, r, 16<<10, &in); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	fam, err := NormalizeResetFamily(in.Family)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	var windows []string
	switch strings.ToLower(strings.TrimSpace(in.Window)) {
	case Window5h:
		windows = []string{Window5h}
	case WindowWeekly:
		windows = []string{WindowWeekly}
	case "both", "all":
		windows = []string{Window5h, WindowWeekly}
	default:
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "window must be 5h, weekly, or both"})
		return
	}
	reason := strings.TrimSpace(in.Reason)
	if reason == "" {
		reason = "admin_bulk_reset"
	}
	users, err := h.store.ListUsers(r.Context())
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "list_users_failed"})
		return
	}
	userIDs := make([]string, 0, len(users))
	for _, u := range users {
		userIDs = append(userIDs, u.ID)
	}
	if _, err := h.store.AddBulkResetMarkers(r.Context(), userIDs, fam, windows, reason, sess.Username); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "bulk_reset_failed"})
		return
	}
	_ = h.quota.ReloadAllUserAdjustments(r.Context(), userIDs)
	_ = h.audit.Append(r.Context(), sess.Username, "quota_reset_all_users", fam+"/"+strings.Join(windows, "+"), clientIP, map[string]any{
		"users_reset": len(userIDs),
		"family":      fam,
		"windows":     windows,
		"reason":      reason,
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":          true,
		"users_reset": len(userIDs),
		"family":      fam,
		"windows":     windows,
	})
}
