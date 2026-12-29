package enterprise

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"time"
)

// SnapshotUserQuota computes the user's current 5h/weekly quotas, badges, and per-model fractions
// in a single pass under the user's own sharded lock (never blocking other users' Reserve/Commit).
func (qe *QuotaEngine) SnapshotUserQuota(cfg Config, user *User, upstreamModels []UpstreamModelMeta) UserQuotaSnapshot {
	now := qe.nowFn().UTC()
	snap := UserQuotaSnapshot{
		UserID:        user.ID,
		Username:      user.Username,
		DisplayName:   user.DisplayName,
		OrgName:       cfg.OrgName,
		Status:        user.Status,
		Quotas:        make([]QuotaBucketView, 0, 4),
		ModelQuotas:   make([]ModelQuotaView, 0, len(upstreamModels)),
		AllowedModels: make([]string, 0, len(upstreamModels)),
		UpdatedAt:     now.Format(time.RFC3339),
	}

	seen := map[string]bool{}
	allowedIDs := make([]string, 0, len(upstreamModels))
	for _, m := range upstreamModels {
		if IsModelAllowed(cfg.Baseline, user, m.ID) && !seen[m.ID] {
			seen[m.ID] = true
			allowedIDs = append(allowedIDs, m.ID)
		}
	}
	if len(allowedIDs) == 0 {
		cands := user.AllowedModels
		if user.UseBaseline && len(cands) == 0 {
			cands = cfg.Baseline.DefaultAllowedModels
		}
		for _, id := range cands {
			id = strings.TrimSpace(id)
			if id != "" && id != "*" && !seen[id] {
				seen[id] = true
				allowedIDs = append(allowedIDs, id)
			}
		}
	}
	snap.AllowedModels = allowedIDs

	familiesPresent := map[string]bool{}
	for _, mid := range allowedIDs {
		familiesPresent[InferModelFamily(mid)] = true
	}
	if len(cfg.Baseline.FamilyPools) > 0 {
		for fam, fp := range cfg.Baseline.FamilyPools {
			if fp.Enabled {
				familiesPresent[fam] = true
			}
		}
	}
	if len(familiesPresent) == 0 {
		familiesPresent["gemini"] = true
	}
	fams := make([]string, 0, len(familiesPresent))
	for f := range familiesPresent {
		fams = append(fams, f)
	}
	sortQuotaFamilies(fams)

	type famState struct {
		used5h, usedW   int64
		bonus5h, bonusW int64
		lim5h, limW     int64
		frac5h, fracW   float64
		reset5h, resetW time.Time
		badge           string
	}
	fStates := make(map[string]famState, len(fams))

	st := qe.getUserState(user.ID)
	if st != nil {
		st.mu.Lock()
	}

	accts := qe.getUpstreamAccounts()
	hasModelLimits := len(user.ModelQuotas) > 0 || (user.UseBaseline && len(cfg.Baseline.DefaultModelQuotas) > 0)
	for _, fam := range fams {
		anc5h := ResolveResetAnchor(cfg, user, fam, Window5h, accts, now)
		ancWeek := ResolveResetAnchor(cfg, user, fam, WindowWeekly, accts, now)
		fs := famState{}
		if anc5h.Synced {
			fs.reset5h = anc5h.End
		} else if !anc5h.UpstreamIdle {
			fs.reset5h = now.Add(window5hDuration)
		}
		if ancWeek.Synced {
			fs.resetW = ancWeek.End
		} else if !ancWeek.UpstreamIdle {
			fs.resetW = now.Add(windowWeeklyDuration)
		}
		var b5, r5, bW, rW bool
		var bExp5, bExpW string
		if st != nil {
			fs.used5h, fs.reset5h, fs.bonus5h, b5, bExp5, r5 = qe.windowUsageLocked(st, now, fam, "", Window5h, anc5h)
			fs.usedW, fs.resetW, fs.bonusW, bW, bExpW, rW = qe.windowUsageLocked(st, now, fam, "", WindowWeekly, ancWeek)
		}
		if b5 || bW {
			snap.BoostActive = true
			if bExp5 != "" {
				snap.BoostExpiresAt = bExp5
			} else if bExpW != "" {
				snap.BoostExpiresAt = bExpW
			}
		}
		if r5 || rW {
			snap.ReserveActive = true
			fs.badge = "RESERVE"
		} else if b5 || bW {
			fs.badge = "BOOST"
		}
		g5, gW := cfg.Baseline.Global5hTokens, cfg.Baseline.GlobalWeeklyTokens
		if fp, ok := ResolveFamilyPool(cfg.Baseline, fam); ok {
			g5, gW = fp.Limit5hTokens, fp.LimitWeeklyTokens
		}
		if user.QuotaOverride.Limit5hTokens != nil {
			g5 = *user.QuotaOverride.Limit5hTokens
		}
		if user.QuotaOverride.LimitWeeklyTokens != nil {
			gW = *user.QuotaOverride.LimitWeeklyTokens
		}
		fs.lim5h = maxInt64(0, g5+fs.bonus5h)
		fs.limW = maxInt64(0, gW+fs.bonusW)
		fs.frac5h = remainingFraction(fs.used5h, fs.lim5h)
		fs.fracW = remainingFraction(fs.usedW, fs.limW)
		fStates[fam] = fs
	}

	// Single-pass per-model aggregation when model-specific limits exist (avoids O(Models*Events) scans).
	var modUsed5h, modUsedW map[string]int64
	var modOldest5h, modOldestW map[string]time.Time
	if st != nil && hasModelLimits && len(st.events) > 0 {
		modUsed5h = make(map[string]int64, len(allowedIDs))
		modUsedW = make(map[string]int64, len(allowedIDs))
		modOldest5h = make(map[string]time.Time, len(allowedIDs))
		modOldestW = make(map[string]time.Time, len(allowedIDs))
		cutW := now.Add(-windowWeeklyDuration)
		cut5 := now.Add(-window5hDuration)
		startW := sort.Search(len(st.events), func(i int) bool { return !st.events[i].at.Before(cutW) })
		for _, ev := range st.events[startW:] {
			lowM := strings.ToLower(ev.modelID)
			modUsedW[lowM] += ev.effectiveTokens
			if modOldestW[lowM].IsZero() {
				modOldestW[lowM] = ev.at
			}
			if !ev.at.Before(cut5) {
				modUsed5h[lowM] += ev.effectiveTokens
				if modOldest5h[lowM].IsZero() {
					modOldest5h[lowM] = ev.at
				}
			}
		}
	}

	for _, mid := range allowedIDs {
		fam := InferModelFamily(mid)
		fs := fStates[fam]
		_, _, mLim5h, mLimW := ResolveEffectiveLimits(cfg.Baseline, user, mid)
		var mUsed5h, mUsedW, mBonus5h, mBonusW int64
		mReset5h, mResetW := fs.reset5h, fs.resetW
		if st != nil && (mLim5h > 0 || mLimW > 0) {
			lowM := strings.ToLower(mid)
			mUsed5h = modUsed5h[lowM]
			mUsedW = modUsedW[lowM]
			if !modOldest5h[lowM].IsZero() {
				mReset5h = modOldest5h[lowM].Add(window5hDuration)
			}
			if !modOldestW[lowM].IsZero() {
				mResetW = modOldestW[lowM].Add(windowWeeklyDuration)
			}
			for _, a := range st.adjustments {
				if a.RevokedAt != nil || (a.ExpiresAt != nil && now.After(*a.ExpiresAt)) || a.ModelID != mid || a.Kind == "reset_marker" {
					continue
				}
				if a.Window == Window5h {
					mBonus5h += a.DeltaTokens
				} else if a.Window == WindowWeekly {
					mBonusW += a.DeltaTokens
				}
			}
		}
		effM5h := maxInt64(0, mLim5h+mBonus5h)
		effMW := maxInt64(0, mLimW+mBonusW)
		effFrac := math.Min(fs.frac5h, fs.fracW)
		effReset := fs.reset5h
		if fs.fracW < fs.frac5h {
			effReset = fs.resetW
		}
		if effM5h > 0 {
			f := remainingFraction(mUsed5h, effM5h)
			if f < effFrac {
				effFrac = f
				effReset = mReset5h
			}
		}
		if effMW > 0 {
			f := remainingFraction(mUsedW, effMW)
			if f < effFrac {
				effFrac = f
				effReset = mResetW
			}
		}
		resetISO := ""
		if !effReset.IsZero() {
			resetISO = effReset.UTC().Format(time.RFC3339)
		}
		snap.ModelQuotas = append(snap.ModelQuotas, ModelQuotaView{
			ModelID:           mid,
			Family:            fam,
			RemainingFraction: effFrac,
			RemainingPct:      int(math.Round(effFrac * 100)),
			Used5hTokens:      mUsed5h,
			Limit5hTokens:     effM5h,
			UsedWeeklyTokens:  mUsedW,
			LimitWeeklyTokens: effMW,
			ResetTime:         resetISO,
		})
	}
	if st != nil {
		st.mu.Unlock()
	}

	// Emit canonical Google order: gemini -> claude, Weekly limit first -> 5h limit second.
	for _, fam := range fams {
		fs := fStates[fam]
		rem5h := maxInt64(0, fs.lim5h-fs.used5h)
		remW := maxInt64(0, fs.limW-fs.usedW)
		r5ISO, rWISO := "", ""
		if !fs.reset5h.IsZero() {
			r5ISO = fs.reset5h.UTC().Format(time.RFC3339)
		}
		if !fs.resetW.IsZero() {
			rWISO = fs.resetW.UTC().Format(time.RFC3339)
		}
		snap.Quotas = append(snap.Quotas,
			QuotaBucketView{
				Family:          fam,
				Window:          WindowWeekly,
				Fraction:        fs.fracW,
				Percent:         int(math.Round(fs.fracW * 100)),
				UsedTokens:      fs.usedW,
				LimitTokens:     fs.limW,
				BonusTokens:     fs.bonusW,
				RemainingTokens: remW,
				Label:           "Weekly Limit",
				ResetTime:       rWISO,
				Description:     formatQuotaDesc(fs.badge, fs.bonusW, remW, fs.limW),
				Badge:           fs.badge,
			},
			QuotaBucketView{
				Family:          fam,
				Window:          Window5h,
				Fraction:        fs.frac5h,
				Percent:         int(math.Round(fs.frac5h * 100)),
				UsedTokens:      fs.used5h,
				LimitTokens:     fs.lim5h,
				BonusTokens:     fs.bonus5h,
				RemainingTokens: rem5h,
				Label:           "5-Hour Limit",
				ResetTime:       r5ISO,
				Description:     formatQuotaDesc(fs.badge, fs.bonus5h, rem5h, fs.lim5h),
				Badge:           fs.badge,
			},
		)
	}
	return snap
}

func (qe *QuotaEngine) checkGateLocked(st *userQuotaState, now time.Time, family, scopeModel, window string, baseLimit int64, explicitZero bool, inFlight, estReserved int64, reqModel string, anchor WindowAnchor) (int64, error) {
	if baseLimit < 0 || (baseLimit == 0 && !explicitZero) {
		return -1, nil
	}
	used, resetAt, bonus, _, _, _ := qe.windowUsageLocked(st, now, family, scopeModel, window, anchor)
	effLimit := maxInt64(0, baseLimit+bonus)
	if explicitZero && effLimit == 0 {
		if resetAt.IsZero() {
			resetAt = now.Add(window5hDuration)
			if window == WindowWeekly {
				resetAt = now.Add(windowWeeklyDuration)
			}
		}
		return 0, &QuotaDeniedError{
			Reason:    "QUOTA_EXHAUSTED",
			ModelID:   reqModel,
			Window:    window,
			ResetAt:   resetAt,
			Used:      used + inFlight,
			Limit:     0,
			Message:   fmt.Sprintf("Enterprise %s quota is set to 0 for %s.", window, reqModel),
			StatusNum: 429,
		}
	}
	if used+inFlight+estReserved > effLimit {
		if resetAt.IsZero() {
			resetAt = now.Add(window5hDuration)
			if window == WindowWeekly {
				resetAt = now.Add(windowWeeklyDuration)
			}
		}
		label := "global"
		if scopeModel != "" {
			label = scopeModel
		}
		return 0, &QuotaDeniedError{
			Reason:    "QUOTA_EXHAUSTED",
			ModelID:   reqModel,
			Window:    window,
			ResetAt:   resetAt,
			Used:      used + inFlight,
			Limit:     effLimit,
			Message:   fmt.Sprintf("Enterprise %s quota exhausted for %s (%s / %s tokens). Resets at %s.", window, label, formatTokShort(used+inFlight), formatTokShort(effLimit), resetAt.UTC().Format(time.RFC3339)),
			StatusNum: 429,
		}
	}
	return maxInt64(0, effLimit-(used+inFlight+estReserved)), nil
}

func (qe *QuotaEngine) windowUsageLocked(st *userQuotaState, now time.Time, family, modelID, window string, anchor WindowAnchor) (used int64, resetAt time.Time, bonus int64, boostActive bool, boostExp string, reserveActive bool) {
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
		if a.RevokedAt != nil || (a.ExpiresAt != nil && now.After(*a.ExpiresAt)) || a.Window != window {
			continue
		}
		if a.Family != "all" && family != "all" && a.Family != family {
			continue
		}
		if a.ModelID != "" && a.ModelID != modelID {
			continue
		}
		if a.Kind == "reset_marker" {
			if a.CreatedAt.After(latestReset) || (a.CreatedAt.Equal(latestReset) && st.resetEventSeq[a.ID] >= st.resetEventSeq[latestResetID]) {
				latestReset = a.CreatedAt
				latestResetID = a.ID
			}
			continue
		}
		bonus += a.DeltaTokens
		if a.Kind == "surplus_boost" && a.DeltaTokens > 0 {
			boostActive = true
			if a.ExpiresAt != nil {
				boostExp = a.ExpiresAt.UTC().Format(time.RFC3339)
			}
		}
		if a.Kind == "reserve_grant" && a.DeltaTokens > 0 {
			reserveActive = true
		}
	}
	var resetSeq uint64
	hasResetSeq := false
	if latestResetID != "" && st.resetEventSeq != nil {
		resetSeq, hasResetSeq = st.resetEventSeq[latestResetID]
	}
	if !latestReset.IsZero() && !hasResetSeq {
		// Fallback for reset markers hydrated across restarts (timestamp-based cutoff).
		if resetCutoff := latestReset.Add(time.Nanosecond); resetCutoff.After(winStart) {
			winStart = resetCutoff
		}
	}

	var oldestInWin time.Time
	startIdx := sort.Search(len(st.events), func(i int) bool { return !st.events[i].at.Before(winStart) })
	for _, ev := range st.events[startIdx:] {
		if hasResetSeq && ev.seq <= resetSeq {
			continue
		}
		if family != "" && family != "all" && ev.family != "" && !strings.EqualFold(ev.family, family) {
			continue
		}
		if modelID != "" && !strings.EqualFold(ev.modelID, modelID) {
			continue
		}
		used += ev.effectiveTokens
		if oldestInWin.IsZero() {
			oldestInWin = ev.at
		}
	}
	if anchor.Synced {
		resetAt = anchor.End
	} else if !oldestInWin.IsZero() {
		resetAt = oldestInWin.Add(dur)
	} else if anchor.UpstreamIdle {
		resetAt = time.Time{}
	} else {
		resetAt = now.Add(dur)
	}
	return used, resetAt, bonus, boostActive, boostExp, reserveActive
}

func remainingFraction(used, limit int64) float64 {
	if limit <= 0 {
		return 1.0
	}
	rem := float64(limit-used) / float64(limit)
	if rem < 0 {
		return 0
	}
	if rem > 1 {
		return 1
	}
	return rem
}

func formatTokShort(n int64) string {
	switch {
	case n >= 1_000_000:
		return fmt.Sprintf("%.1fM", float64(n)/1_000_000)
	case n >= 1_000:
		return fmt.Sprintf("%.1fk", float64(n)/1_000)
	default:
		return fmt.Sprintf("%d", n)
	}
}

func formatQuotaDesc(badge string, bonus, rem, lim int64) string {
	base := fmt.Sprintf("%s / %s tok remaining", formatTokShort(rem), formatTokShort(lim))
	if badge == "BOOST" && bonus > 0 {
		return fmt.Sprintf("Boosted (+%s) · %s", formatTokShort(bonus), base)
	}
	if badge == "RESERVE" && bonus > 0 {
		return fmt.Sprintf("Reserve (+%s) · %s", formatTokShort(bonus), base)
	}
	return base
}

func maxInt64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}

func (qe *QuotaEngine) pruneExpiredLocked(st *userQuotaState, now time.Time) {
	cutoff := now.Add(-windowWeeklyDuration)
	start := sort.Search(len(st.events), func(i int) bool { return !st.events[i].at.Before(cutoff) })
	if start > 0 {
		n := copy(st.events, st.events[start:])
		st.events = st.events[:n]
	}
}

func appendUsageEventLocked(st *userQuotaState, ev usageEvent) {
	st.nextEventSeq++
	ev.seq = st.nextEventSeq
	st.events = append(st.events, ev)
}

// recordNewResetEventSeqLocked stamps newly observed reset_marker adjustments with the current
// monotonic event sequence so events committed within the same OS clock tick (Windows 15.6ms)
// before a reset are excluded while events committed after the reset are always counted.
func recordNewResetEventSeqLocked(st *userQuotaState, incoming []QuotaAdjustment) {
	existing := make(map[string]struct{}, len(st.adjustments))
	for _, old := range st.adjustments {
		if old.Kind == "reset_marker" {
			existing[old.ID] = struct{}{}
		}
	}
	for _, adj := range incoming {
		if adj.Kind != "reset_marker" {
			continue
		}
		if _, seen := existing[adj.ID]; seen {
			continue
		}
		if st.resetEventSeq == nil {
			st.resetEventSeq = make(map[string]uint64, 4)
		}
		if _, recorded := st.resetEventSeq[adj.ID]; !recorded {
			st.resetEventSeq[adj.ID] = st.nextEventSeq
		}
	}
}
