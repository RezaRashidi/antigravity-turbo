package enterprise

import (
	"math"
	"strings"
)

const (
	// cache90CacheWeight reflects cached input cost relative to uncached input (0.10x).
	cache90CacheWeight = 0.10
	// cache90OutputWeight reflects output + thinking token cost relative to uncached input (5.0x).
	cache90OutputWeight = 5.0
	// cache90CompositeNorm normalizes a standard Antigravity turn (1M input @ 90% cache + 10k output = 240k raw units)
	// to exactly 1.00M effective tokens on a 1.0x base model.
	cache90CompositeNorm = 0.24
)

// ComputeEffectiveTokens computes normalized effective tokens using the single canonical 90%-cache + output baseline:
// raw_cost = uncached*1.0 + cache_read*0.10 + (output + thoughts)*5.0
// effective = round((raw_cost / 0.24) * model_multiplier)
func ComputeEffectiveTokens(inTok, cacheReadTok, outTok, thoughtsTok int64, baseline BaselinePolicy, user *User, modelID string) int64 {
	inTok = maxInt64(0, inTok)
	cacheReadTok = maxInt64(0, cacheReadTok)
	outTok = maxInt64(0, outTok)
	thoughtsTok = maxInt64(0, thoughtsTok)
	if cacheReadTok > inTok {
		cacheReadTok = inTok
	}
	uncached := inTok - cacheReadTok
	rawCost := float64(uncached) + float64(cacheReadTok)*cache90CacheWeight + float64(outTok+thoughtsTok)*cache90OutputWeight
	if rawCost <= 0 {
		return 0
	}
	mult := ResolveModelMultiplier(baseline, user, modelID)
	return maxInt64(0, int64(math.Round((rawCost/cache90CompositeNorm)*mult)))
}

// DynamicMaxOutputCap clamps upstream maxOutputTokens to the user's remaining effective quota so tiny-input
// requests cannot overrun remaining budget via massive output/thinking generations.
func DynamicMaxOutputCap(policyCap int, remainingEff int64, mult float64) int {
	if remainingEff <= 0 {
		return policyCap
	}
	if mult <= 0 {
		mult = 1.0
	}
	// Each output token consumes (cache90OutputWeight / cache90CompositeNorm) * mult effective tokens.
	perOutTok := (cache90OutputWeight / cache90CompositeNorm) * mult
	if perOutTok <= 0 {
		return policyCap
	}
	maxAffordable := int(math.Floor(float64(remainingEff) / perOutTok))
	if maxAffordable < 256 {
		maxAffordable = 256
	}
	if policyCap > 0 && maxAffordable > policyCap {
		return policyCap
	}
	return maxAffordable
}

// isBackgroundUtilityModel reports lightweight IDE autocomplete / worker models that should still
// accrue token quota without consuming a user's interactive chat concurrency slot.
func isBackgroundUtilityModel(modelID string) bool {
	low := strings.ToLower(strings.TrimSpace(modelID))
	return strings.HasPrefix(low, "tab_") || low == "gemini-flash-worker-agy"
}

// IsFamilyDisabled returns true when a profile explicitly configures and disables the target model family pool.
func IsFamilyDisabled(baseline BaselinePolicy, family string) bool {
	if len(baseline.FamilyPools) == 0 {
		return false
	}
	fp, ok := baseline.FamilyPools[strings.ToLower(strings.TrimSpace(family))]
	return ok && !fp.Enabled
}

// ResolveModelMultiplier returns the configured multiplier for modelID (default 1.0).
func ResolveModelMultiplier(baseline BaselinePolicy, user *User, modelID string) float64 {
	if user != nil {
		if r, ok := user.ModelQuotas[modelID]; ok && r.Multiplier > 0 {
			return r.Multiplier
		}
	}
	if r, ok := baseline.DefaultModelQuotas[modelID]; ok && r.Multiplier > 0 {
		return r.Multiplier
	}
	return 1.0
}

// IsModelAllowed checks whether user is permitted to call modelID under user overrides or baseline policy.
func IsModelAllowed(baseline BaselinePolicy, user *User, modelID string) bool {
	if user == nil || strings.TrimSpace(modelID) == "" {
		return false
	}
	if IsFamilyDisabled(baseline, InferModelFamily(modelID)) {
		return false
	}
	list := user.AllowedModels
	if user.UseBaseline && len(list) == 0 {
		list = baseline.DefaultAllowedModels
	}
	mode := strings.ToLower(strings.TrimSpace(baseline.ModelPolicyMode))
	if mode == "" {
		mode = "allowlist"
	}
	contains := false
	for _, m := range list {
		if strings.TrimSpace(m) == "*" || strings.EqualFold(strings.TrimSpace(m), modelID) {
			contains = true
			break
		}
	}
	if mode == "denylist" {
		return !contains
	}
	return contains
}

// ResolveEffectiveLimits resolves global/family and per-model 5h/weekly token ceilings for a user.
func ResolveEffectiveLimits(baseline BaselinePolicy, user *User, modelID string) (g5h, gWeek, m5h, mWeek int64) {
	g5h = baseline.Global5hTokens
	gWeek = baseline.GlobalWeeklyTokens
	if modelID != "" {
		fam := InferModelFamily(modelID)
		if IsFamilyDisabled(baseline, fam) {
			return 0, 0, 0, 0
		}
		if fp, ok := ResolveFamilyPool(baseline, fam); ok {
			g5h = fp.Limit5hTokens
			gWeek = fp.LimitWeeklyTokens
		}
	}
	if user != nil {
		if user.QuotaOverride.Limit5hTokens != nil {
			g5h = *user.QuotaOverride.Limit5hTokens
		}
		if user.QuotaOverride.LimitWeeklyTokens != nil {
			gWeek = *user.QuotaOverride.LimitWeeklyTokens
		}
		if r, ok := user.ModelQuotas[modelID]; ok {
			m5h = r.Limit5hTokens
			mWeek = r.LimitWeeklyTokens
		} else if user.UseBaseline {
			if r, ok := baseline.DefaultModelQuotas[modelID]; ok {
				m5h = r.Limit5hTokens
				mWeek = r.LimitWeeklyTokens
			}
		}
	}
	return g5h, gWeek, m5h, mWeek
}

// ClassifyCacheStatus labels prompt-cache effectiveness matching the Usage patch semantics.
func ClassifyCacheStatus(inputTokens, cacheReadTokens int64) (hitPct float64, status string) {
	if inputTokens <= 0 {
		return 0, "BELOW_MIN"
	}
	if cacheReadTokens > inputTokens {
		cacheReadTokens = inputTokens
	}
	hitPct = math.Round((float64(cacheReadTokens)*100.0/float64(inputTokens))*10) / 10
	if inputTokens < 2048 {
		return hitPct, "BELOW_MIN"
	}
	if cacheReadTokens > 0 && hitPct >= 10.0 {
		return hitPct, "HIT"
	}
	return hitPct, "MISS"
}
