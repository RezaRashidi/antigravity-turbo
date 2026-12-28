package enterprise

import (
	"context"
	"fmt"
	"math"
	"time"
)

const defaultProWeekly100Pct int64 = 100_000_000

// BoostAllocation describes the computed temporary token boost for one user.
type BoostAllocation struct {
	UserID            string `json:"user_id"`
	Username          string `json:"username"`
	DisplayName       string `json:"display_name"`
	BaseWeeklyTokens  int64  `json:"base_weekly_tokens"`
	Used24hTokens     int64  `json:"used_24h_tokens"`
	BoostWeeklyTokens int64  `json:"boost_weekly_tokens"`
	Boost5hTokens     int64  `json:"boost_5h_tokens"`
}

// BoostPreview summarizes pace-aware surplus projection and per-user boost allocations before applying.
type BoostPreview struct {
	Family               string            `json:"family"`
	Eligible             bool              `json:"eligible"`
	Reason               string            `json:"reason,omitempty"`
	UpstreamRemFrac      float64           `json:"upstream_rem_frac"`
	ReservePct           float64           `json:"reserve_pct"`
	TimeToResetHours     float64           `json:"time_to_reset_hours"`
	BurnRatePerHourFrac  float64           `json:"burn_rate_per_hour_frac"`
	ProjectedLeftoverPct float64           `json:"projected_leftover_pct"`
	DistributablePct     float64           `json:"distributable_pct"`
	ReleaseStageFactor   float64           `json:"release_stage_factor"`
	DistributableTokens  int64             `json:"distributable_tokens"`
	ExpiresAt            time.Time         `json:"expires_at"`
	Allocations          []BoostAllocation `json:"allocations"`
}

// BoostEngine implements the 3-concept Surplus Boost & Reserve pool:
// 1) Locked emergency reserve_pct, 2) 24h pace-aware leftover projection, 3) capped distribution + instant revert.
type BoostEngine struct {
	store *Store
	quota *QuotaEngine
	audit *AuditLogger
}

// NewBoostEngine creates a BoostEngine.
func NewBoostEngine(store *Store, quota *QuotaEngine, audit *AuditLogger) *BoostEngine {
	return &BoostEngine{store: store, quota: quota, audit: audit}
}

// CheckReserveGate enforces the locked emergency reserve_pct threshold for normal users.
func CheckReserveGate(user *User, family string, up UpstreamQuotaState, policy BoostPolicy) error {
	fp := familyPolicyFor(policy, family)
	if fp.ReservePct <= 0 || up.TotalAccounts == 0 {
		return nil
	}
	resFrac := fp.ReservePct / 100.0
	if up.RemainingWeekFrac <= resFrac || (up.Remaining5hFrac > 0 && up.Remaining5hFrac <= resFrac) {
		if user != nil && user.CanUseReserve {
			return nil
		}
		return fmt.Errorf("%w: upstream %s quota reached emergency reserve threshold (%.1f%%)", ErrReserveBlocked, family, fp.ReservePct)
	}
	return nil
}

// PreviewBoost calculates distributable pre-reset surplus tokens and per-user allocations without persisting.
func (b *BoostEngine) PreviewBoost(
	cfg Config,
	family string,
	users []*User,
	up UpstreamQuotaState,
	calibratedWeek100 int64,
	now time.Time,
) BoostPreview {
	fp := familyPolicyFor(cfg.Boost, family)
	prev := BoostPreview{
		Family:          family,
		UpstreamRemFrac: up.RemainingWeekFrac,
		ReservePct:      fp.ReservePct,
		ExpiresAt:       up.ResetWeekAt,
		Allocations:     []BoostAllocation{},
	}
	if calibratedWeek100 <= 0 {
		calibratedWeek100 = defaultProWeekly100Pct
	}
	if up.ResetWeekAt.IsZero() {
		prev.Reason = "upstream weekly reset timestamp unavailable"
		return prev
	}
	hoursLeft := up.ResetWeekAt.Sub(now).Hours()
	if hoursLeft <= 0 {
		prev.Reason = "weekly window already resetting"
		return prev
	}
	prev.TimeToResetHours = math.Round(hoursLeft*100) / 100
	if fp.TriggerHours > 0 && hoursLeft > fp.TriggerHours {
		prev.Reason = fmt.Sprintf("outside trigger window (%.1fh left > %.1fh trigger)", hoursLeft, fp.TriggerHours)
		return prev
	}

	usage24h := b.quota.Recent24hUsageByUser(family)
	var total24h int64
	for _, v := range usage24h {
		total24h += v
	}
	burnPerHourTok := float64(total24h) / 24.0
	burnPerHourFrac := burnPerHourTok / float64(calibratedWeek100)
	prev.BurnRatePerHourFrac = burnPerHourFrac

	projectedLeftover := up.RemainingWeekFrac - (burnPerHourFrac * hoursLeft)
	if projectedLeftover < 0 {
		projectedLeftover = 0
	}
	prev.ProjectedLeftoverPct = math.Round(projectedLeftover*1000) / 10

	resFrac := fp.ReservePct / 100.0
	distFrac := projectedLeftover - resFrac
	if distFrac < 0 {
		distFrac = 0
	}
	prev.DistributablePct = math.Round(distFrac*1000) / 10

	if distFrac*100 < fp.MinSurplusPct {
		prev.Reason = fmt.Sprintf("projected surplus %.1f%% below min_surplus_pct %.1f%%", distFrac*100, fp.MinSurplusPct)
		return prev
	}

	// Two-step release in auto mode: 50% in first half of trigger_hours, 100% in final 6h.
	stage := 1.0
	if fp.Mode == "auto" && hoursLeft > 6.0 {
		stage = 0.5
	}
	prev.ReleaseStageFactor = stage
	distTok := int64(math.Floor(float64(calibratedWeek100) * distFrac * stage))
	prev.DistributableTokens = distTok
	if distTok <= 0 {
		prev.Reason = "no distributable tokens"
		return prev
	}

	allocs := distributeSurplus(cfg.Baseline, users, usage24h, distTok, fp, up)
	if len(allocs) == 0 {
		prev.Reason = "no active eligible users"
		return prev
	}
	prev.Eligible = true
	prev.Allocations = allocs
	return prev
}

func distributeSurplus(baseline BaselinePolicy, users []*User, usage24h map[string]int64, poolTokens int64, fp FamilyBoostPolicy, up UpstreamQuotaState) []BoostAllocation {
	type cand struct {
		u         *User
		baseWeek  int64
		base5h    int64
		used24h   int64
		weight    float64
		capTokens int64
		allocated int64
	}
	cands := make([]*cand, 0, len(users))
	for _, u := range users {
		if u == nil || u.Status != "active" {
			continue
		}
		g5h, gW, _, _ := ResolveEffectiveLimits(baseline, u, "")
		if gW <= 0 {
			continue
		}
		u24 := usage24h[u.ID]
		prio := u.Priority
		if prio <= 0 {
			prio = 1.0
		}
		var w float64
		switch fp.Strategy {
		case "proportional":
			w = float64(gW) * prio
		case "equal":
			w = 1.0
		default: // "demand_first"
			if u24 <= 0 {
				continue
			}
			ratio := float64(u24) / float64(gW)
			w = (0.5 + ratio) * prio
		}
		if w <= 0 {
			continue
		}
		maxByMult := int64(math.Floor(float64(gW) * math.Max(0, fp.MaxBoostMultiplier-1.0)))
		maxByShare := int64(math.Floor(float64(poolTokens) * (fp.MaxSharePct / 100.0)))
		if fp.MaxSharePct <= 0 || fp.MaxSharePct >= 100 {
			maxByShare = poolTokens
		}
		capTok := maxByShare
		if maxByMult > 0 && maxByMult < capTok {
			capTok = maxByMult
		}
		if capTok <= 0 {
			continue
		}
		cands = append(cands, &cand{u: u, baseWeek: gW, base5h: g5h, used24h: u24, weight: w, capTokens: capTok})
	}
	if len(cands) == 0 {
		return nil
	}

	// Iterative water-filling distribution so capped excess flows to remaining users.
	rem := poolTokens
	for iter := 0; iter < 5 && rem > 0; iter++ {
		var sumW float64
		for _, c := range cands {
			if c.allocated < c.capTokens {
				sumW += c.weight
			}
		}
		if sumW <= 0 {
			break
		}
		var given int64
		for _, c := range cands {
			if c.allocated >= c.capTokens {
				continue
			}
			share := int64(math.Floor(float64(rem) * (c.weight / sumW)))
			room := c.capTokens - c.allocated
			if share > room {
				share = room
			}
			if share > 0 {
				c.allocated += share
				given += share
			}
		}
		if given == 0 {
			break
		}
		rem -= given
	}

	out := make([]BoostAllocation, 0, len(cands))
	for _, c := range cands {
		if c.allocated <= 0 {
			continue
		}
		var boost5h int64
		if fp.Lift5hCap && c.base5h > 0 && up.Remaining5hFrac > (fp.ReservePct/100.0) {
			boost5h = int64(math.Min(float64(c.allocated), float64(c.base5h)))
		}
		out = append(out, BoostAllocation{
			UserID:            c.u.ID,
			Username:          c.u.Username,
			DisplayName:       c.u.DisplayName,
			BaseWeeklyTokens:  c.baseWeek,
			Used24hTokens:     c.used24h,
			BoostWeeklyTokens: c.allocated,
			Boost5hTokens:     boost5h,
		})
	}
	return out
}

// ApplyBoost persists surplus_boost quota adjustments expiring automatically at expiresAt.
func (b *BoostEngine) ApplyBoost(ctx context.Context, actor, ip, family string, allocs []BoostAllocation, expiresAt time.Time, reason string) error {
	if expiresAt.IsZero() {
		expiresAt = time.Now().UTC().Add(24 * time.Hour)
	}
	// Replace any previous active surplus_boost for this family cleanly.
	_, _ = b.store.RevokeAdjustmentsByKind(ctx, "surplus_boost", family)
	for _, a := range allocs {
		if a.BoostWeeklyTokens > 0 {
			exp := expiresAt
			if err := b.store.AddQuotaAdjustment(ctx, &QuotaAdjustment{
				UserID:      a.UserID,
				Family:      family,
				Window:      WindowWeekly,
				DeltaTokens: a.BoostWeeklyTokens,
				Kind:        "surplus_boost",
				Reason:      reason,
				ExpiresAt:   &exp,
				CreatedBy:   actor,
			}); err != nil {
				return err
			}
		}
		if a.Boost5hTokens > 0 {
			exp := expiresAt
			if err := b.store.AddQuotaAdjustment(ctx, &QuotaAdjustment{
				UserID:      a.UserID,
				Family:      family,
				Window:      Window5h,
				DeltaTokens: a.Boost5hTokens,
				Kind:        "surplus_boost",
				Reason:      reason,
				ExpiresAt:   &exp,
				CreatedBy:   actor,
			}); err != nil {
				return err
			}
		}
		_ = b.quota.ReloadUserAdjustments(ctx, a.UserID)
	}
	if b.audit != nil {
		_ = b.audit.Append(ctx, actor, "surplus_boost_apply", family, ip, map[string]any{
			"count":      len(allocs),
			"expires_at": expiresAt.UTC().Format(time.RFC3339),
			"reason":     reason,
		})
	}
	return nil
}

// GrantFromReserve allocates emergency reserve tokens to one user and logs an audit entry.
func (b *BoostEngine) GrantFromReserve(ctx context.Context, actor, ip, userID, family, window string, deltaTokens int64, expiresAt *time.Time, reason string) error {
	if deltaTokens <= 0 {
		return fmt.Errorf("%w: delta_tokens must be positive", ErrInvalidInput)
	}
	if window != Window5h && window != WindowWeekly {
		window = WindowWeekly
	}
	if family == "" {
		family = "all"
	}
	if err := b.store.AddQuotaAdjustment(ctx, &QuotaAdjustment{
		UserID:      userID,
		Family:      family,
		Window:      window,
		DeltaTokens: deltaTokens,
		Kind:        "reserve_grant",
		Reason:      reason,
		ExpiresAt:   expiresAt,
		CreatedBy:   actor,
	}); err != nil {
		return err
	}
	_ = b.quota.ReloadUserAdjustments(ctx, userID)
	if b.audit != nil {
		_ = b.audit.Append(ctx, actor, "reserve_grant", userID, ip, map[string]any{
			"family": family, "window": window, "delta_tokens": deltaTokens, "reason": reason,
		})
	}
	return nil
}

// RevertActiveBoosts revokes all active surplus_boost adjustments and refreshes memory immediately.
func (b *BoostEngine) RevertActiveBoosts(ctx context.Context, actor, ip, family string) (int64, error) {
	n, err := b.store.RevokeAdjustmentsByKind(ctx, "surplus_boost", family)
	if err != nil {
		return 0, err
	}
	_ = b.quota.Hydrate(ctx)
	if b.audit != nil {
		_ = b.audit.Append(ctx, actor, "surplus_boost_revert", family, ip, map[string]any{"revoked": n})
	}
	return n, nil
}

func familyPolicyFor(p BoostPolicy, family string) FamilyBoostPolicy {
	if family == "claude" {
		return p.Claude
	}
	return p.Gemini
}
