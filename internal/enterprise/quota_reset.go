package enterprise

import (
	"context"
	"sort"
	"strings"
	"time"
)

// WindowAnchor defines a fixed upstream-aligned quota window [Start, End).
// UpstreamIdle is true when the matched upstream Google bucket exists with an empty ResetTime
// (meaning the upstream window is 100% ready/unstarted, so no synthetic countdown should be fabricated).
type WindowAnchor struct {
	Start        time.Time
	End          time.Time
	Synced       bool
	UpstreamIdle bool
}

func quotaFamilyRank(fam string) int {
	switch strings.ToLower(strings.TrimSpace(fam)) {
	case "gemini":
		return 0
	case "claude":
		return 1
	default:
		return 2
	}
}

func quotaWindowRank(win string) int {
	switch strings.ToLower(strings.TrimSpace(win)) {
	case WindowWeekly:
		return 0
	case Window5h:
		return 1
	default:
		return 2
	}
}

// sortQuotaFamilies orders families in canonical Google UI order: gemini first, claude second, then alphabetically.
func sortQuotaFamilies(fams []string) {
	sort.Slice(fams, func(i, j int) bool {
		ri, rj := quotaFamilyRank(fams[i]), quotaFamilyRank(fams[j])
		if ri != rj {
			return ri < rj
		}
		return fams[i] < fams[j]
	})
}

// sortQuotaBuckets orders quota buckets in canonical Google UI order: gemini -> claude, weekly -> 5h.
func sortQuotaBuckets(buckets []QuotaBucketView) {
	sort.SliceStable(buckets, func(i, j int) bool {
		ri, rj := quotaFamilyRank(buckets[i].Family), quotaFamilyRank(buckets[j].Family)
		if ri != rj {
			return ri < rj
		}
		if buckets[i].Family != buckets[j].Family {
			return buckets[i].Family < buckets[j].Family
		}
		wi, wj := quotaWindowRank(buckets[i].Window), quotaWindowRank(buckets[j].Window)
		if wi != wj {
			return wi < wj
		}
		return buckets[i].Window < buckets[j].Window
	})
}

// ResolveResetAnchor aligns user weekly and 5h quota resets to the upstream Google account(s):
// - 1 active upstream account (auto/sync_upstream): synced directly to that account's ResetTime per family.
// - 2+ active upstream accounts: primary_anchor (default), account_affinity (user.AnchorUpstreamID), or rolling_7d.
// - Fail-safe: stale past reset timestamps advance cleanly by +windowDuration until next upstream refresh.
func ResolveResetAnchor(cfg Config, user *User, family, window string, accounts []UpstreamAccountView, now time.Time) WindowAnchor {
	if window != WindowWeekly && window != Window5h {
		return WindowAnchor{}
	}
	mode := strings.ToLower(strings.TrimSpace(cfg.WeeklyResetMode))
	if mode == "rolling_7d" {
		return WindowAnchor{}
	}
	enabled := make([]UpstreamAccountView, 0, len(accounts))
	for _, a := range accounts {
		if a.Enabled {
			enabled = append(enabled, a)
		}
	}
	if len(enabled) == 0 {
		return WindowAnchor{}
	}
	// For 5h window, sync whenever explicitly enabled OR in single-account auto/sync_upstream mode.
	if window == Window5h && !cfg.Sync5hWithUpstream {
		if !((mode == "" || mode == "auto" || mode == "sync_upstream") && len(enabled) == 1) {
			return WindowAnchor{}
		}
	}
	sort.SliceStable(enabled, func(i, j int) bool {
		if enabled[i].Priority != enabled[j].Priority {
			return enabled[i].Priority > enabled[j].Priority
		}
		return enabled[i].ID < enabled[j].ID
	})

	if mode == "" || mode == "auto" {
		if len(enabled) == 1 {
			mode = "sync_upstream"
		} else {
			mode = "primary_anchor"
		}
	}

	var chosen *UpstreamAccountView
	switch mode {
	case "account_affinity":
		if user != nil && strings.TrimSpace(user.AnchorUpstreamID) != "" {
			aid := strings.TrimSpace(user.AnchorUpstreamID)
			for i := range enabled {
				if enabled[i].ID == aid {
					chosen = &enabled[i]
					break
				}
			}
		}
		if chosen == nil {
			chosen = &enabled[0]
		}
	case "sync_upstream", "primary_anchor":
		chosen = &enabled[0]
	default:
		return WindowAnchor{}
	}

	dur := windowWeeklyDuration
	if window == Window5h {
		dur = window5hDuration
	}
	fam := strings.ToLower(strings.TrimSpace(family))
	var resetAt time.Time
	matchedBucket := false
	for _, q := range chosen.Quotas {
		if q.Window != window {
			continue
		}
		if fam != "" && fam != "all" && !strings.EqualFold(q.Family, fam) {
			continue
		}
		matchedBucket = true
		if rt, err := time.Parse(time.RFC3339, strings.TrimSpace(q.ResetTime)); err == nil && !rt.IsZero() {
			resetAt = rt.UTC()
			break
		}
	}
	if resetAt.IsZero() {
		if matchedBucket {
			return WindowAnchor{UpstreamIdle: true}
		}
		return WindowAnchor{}
	}
	// Fail-safe roll-forward if upstream refresh lagged behind reset boundary.
	for !resetAt.After(now) {
		resetAt = resetAt.Add(dur)
	}
	return WindowAnchor{
		Start:  resetAt.Add(-dur),
		End:    resetAt,
		Synced: true,
	}
}

// ReloadUserAdjustments refreshes one user's active reset markers and adjustments from SQLite.
func (qe *QuotaEngine) ReloadUserAdjustments(ctx context.Context, userID string) error {
	adjs, err := qe.store.ListActiveAdjustments(ctx, userID, time.Now().UTC())
	if err != nil {
		return err
	}
	st := qe.getOrCreateUserState(userID)
	st.mu.Lock()
	recordNewResetEventSeqLocked(st, adjs)
	st.adjustments = adjs
	st.mu.Unlock()
	return nil
}

// DeleteUser cancels active streams and removes all in-memory quota state for a deleted user.
func (qe *QuotaEngine) DeleteUser(userID string) {
	qe.CancelUserStreams(userID)
	qe.mu.Lock()
	delete(qe.users, userID)
	qe.mu.Unlock()
}

// PruneIdle evicts stale usage events and removes completely idle user state entries.
func (qe *QuotaEngine) PruneIdle(now time.Time) {
	qe.mu.Lock()
	defer qe.mu.Unlock()
	for uid, st := range qe.users {
		st.mu.Lock()
		qe.pruneExpiredLocked(st, now)
		idle := st.activeStreams == 0 && len(st.events) == 0 && len(st.adjustments) == 0 && len(st.streamCancels) == 0
		st.mu.Unlock()
		if idle {
			delete(qe.users, uid)
		}
	}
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
