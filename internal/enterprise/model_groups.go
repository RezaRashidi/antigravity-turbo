package enterprise

import (
	"cmp"
	"slices"
	"strings"
)

// ProviderQuotaPool defines independent 5h and weekly token quotas (in base-model equivalents) for one provider family.
type ProviderQuotaPool struct {
	Enabled           bool   `json:"enabled"`
	BaseGroup         string `json:"base_group"`
	Limit5hTokens     int64  `json:"limit_5h_tokens"`
	LimitWeeklyTokens int64  `json:"limit_weekly_tokens"`
}

// ModelGroupRule stores admin enablement and relative burn multiplier for one thinking-level model group.
type ModelGroupRule struct {
	Enabled    bool    `json:"enabled"`
	Multiplier float64 `json:"multiplier"`
}

// ModelGroupDef groups multiple thinking-level variants of one model into a single UI row.
type ModelGroupDef struct {
	ID                string   `json:"id"`
	Family            string   `json:"family"`
	DisplayName       string   `json:"display_name"`
	DefaultMultiplier float64  `json:"default_multiplier"`
	DefaultBase       bool     `json:"default_base,omitempty"`
	DefaultEnabled    bool     `json:"default_enabled"`
	Models            []string `json:"models"`
	SortOrder         int      `json:"-"`
	Note              string   `json:"note,omitempty"`
}

// DefaultFamilyPools returns sensible independent starting quotas for Gemini and Claude pools.
func DefaultFamilyPools(fallback5h, fallbackWeekly int64) map[string]ProviderQuotaPool {
	g5 := fallback5h
	gw := fallbackWeekly
	if gw <= 0 {
		gw = 80_000_000
	}
	if g5 <= 0 {
		g5 = gw / 5
	}
	return map[string]ProviderQuotaPool{
		"gemini": {
			Enabled:           true,
			BaseGroup:         "gemini-helium",
			Limit5hTokens:     g5,
			LimitWeeklyTokens: gw,
		},
		"claude": {
			Enabled:           true,
			BaseGroup:         "claude-sonnet-5-5",
			Limit5hTokens:     300_000,
			LimitWeeklyTokens: 1_000_000,
		},
	}
}

// NormalizeFamilyPools guarantees both "gemini" and "claude" pools exist with valid base groups.
func NormalizeFamilyPools(in map[string]ProviderQuotaPool, fallback5h, fallbackWeekly int64) map[string]ProviderQuotaPool {
	defs := DefaultFamilyPools(fallback5h, fallbackWeekly)
	out := make(map[string]ProviderQuotaPool, 2)
	for fam, def := range defs {
		if in != nil {
			if p, ok := in[fam]; ok {
				if strings.TrimSpace(p.BaseGroup) == "" {
					p.BaseGroup = def.BaseGroup
				}
				if p.Limit5hTokens < 0 {
					p.Limit5hTokens = 0
				}
				if p.LimitWeeklyTokens < 0 {
					p.LimitWeeklyTokens = 0
				}
				out[fam] = p
				continue
			}
		}
		out[fam] = def
	}
	return out
}

// ClassifyModelGroup maps a raw CloudCode model ID to its thinking-level group and default burn multiplier.
func ClassifyModelGroup(modelID string) (groupID, displayName, family string, defaultMult float64, defaultBase, defaultEnabled bool, sortOrder int, note string) {
	id := strings.ToLower(strings.TrimSpace(modelID))
	switch {
	case strings.HasPrefix(id, "gemini-helium"):
		return "gemini-helium", "Gemini Helium", "gemini", 1.0, true, true, 10, "Recommended Gemini base model"
	case strings.HasPrefix(id, "gemini-4-hydrogen"):
		return "gemini-4-hydrogen", "Gemini 4 Hydrogen", "gemini", 1.0, false, true, 20, ""
	case strings.HasPrefix(id, "gemini-4-neon"):
		return "gemini-4-neon", "Gemini 4 Neon", "gemini", 1.7, false, true, 30, ""
	case strings.HasPrefix(id, "gemini-4-carbon"):
		return "gemini-4-carbon", "Gemini 4 Carbon", "gemini", 3.0, false, true, 40, ""
	case strings.HasPrefix(id, "gemini-pro-orchestrator"):
		return "gemini-pro-orchestrator", "Gemini Pro Orchestrator", "gemini", 2.0, false, true, 50, ""
	case strings.HasPrefix(id, "gemini-nano-banana") || strings.Contains(id, "image"):
		return "gemini-image", "Image Generation", "gemini", 1.0, false, true, 60, ""
	case id == "gemini-flash-worker-agy" || strings.HasPrefix(id, "tab_"):
		return "gemini-system-tab", "IDE Autocomplete & Worker", "gemini", 0.1, false, true, 80, "Chat titles & Tab autocomplete (keep ON)"
	case strings.Contains(id, "flash"):
		return "gemini-flash", "Gemini Flash & Lite", "gemini", 0.25, false, true, 70, "2.5 / 3.x fast & lite models"
	case strings.HasPrefix(id, "claude-sonnet"):
		return "claude-sonnet-5-5", "Claude Sonnet 5.5", "claude", 1.0, true, true, 110, "Recommended Claude base model"
	case strings.HasPrefix(id, "claude-opus"):
		return "claude-opus-5-5", "Claude Opus 5.5", "claude", 2.0, false, true, 120, ""
	default:
		fam := InferModelFamily(id)
		if fam != "claude" {
			fam = "gemini"
		}
		gid := stripThinkingSuffix(id)
		if gid == "" {
			gid = id
		}
		return gid, gid, fam, 1.0, false, true, 200, ""
	}
}

func stripThinkingSuffix(id string) string {
	s := strings.ToLower(strings.TrimSpace(id))
	for _, suf := range []string{"-tiered-xhigh", "-tiered-high", "-tiered-medium", "-tiered-low", "-tiered", "-thinking", "-xhigh", "-high", "-medium", "-low", "-sonar"} {
		if strings.HasSuffix(s, suf) {
			return strings.TrimSuffix(s, suf)
		}
	}
	return s
}

// GroupUpstreamModels collapses raw CloudCode model variants into sorted thinking-level groups.
func GroupUpstreamModels(models []UpstreamModelMeta) []ModelGroupDef {
	byID := map[string]*ModelGroupDef{}
	for _, m := range models {
		mid := strings.TrimSpace(m.ID)
		if mid == "" {
			continue
		}
		gid, disp, fam, mult, isBase, defOn, order, note := ClassifyModelGroup(mid)
		g, ok := byID[gid]
		if !ok {
			g = &ModelGroupDef{
				ID:                gid,
				Family:            fam,
				DisplayName:       disp,
				DefaultMultiplier: mult,
				DefaultBase:       isBase,
				DefaultEnabled:    defOn,
				SortOrder:         order,
				Note:              note,
				Models:            []string{},
			}
			byID[gid] = g
		}
		if !slices.Contains(g.Models, mid) {
			g.Models = append(g.Models, mid)
		}
	}
	out := make([]ModelGroupDef, 0, len(byID))
	for _, g := range byID {
		slices.Sort(g.Models)
		out = append(out, *g)
	}
	slices.SortFunc(out, func(a, b ModelGroupDef) int {
		if c := cmp.Compare(a.SortOrder, b.SortOrder); c != 0 {
			return c
		}
		return cmp.Compare(a.DisplayName, b.DisplayName)
	})
	return out
}

// ExpandGroupRulesToModels converts group-level toggles & multipliers into concrete model ACLs and per-model multipliers.
// The selected BaseGroup for each provider family is always forced to multiplier 1.0.
func ExpandGroupRulesToModels(groups []ModelGroupDef, pools map[string]ProviderQuotaPool, rules map[string]ModelGroupRule, explicitAllowed []string) ([]string, map[string]ModelQuotaRule) {
	explicitSet := map[string]bool{}
	hasExplicit := len(explicitAllowed) > 0
	for _, id := range explicitAllowed {
		explicitSet[strings.TrimSpace(id)] = true
	}

	allowed := make([]string, 0, 48)
	mq := make(map[string]ModelQuotaRule, 48)
	for _, g := range groups {
		pool := pools[g.Family]
		if !pool.Enabled {
			continue
		}
		rule, hasRule := rules[g.ID]
		enabled := g.DefaultEnabled
		mult := g.DefaultMultiplier
		if hasRule {
			enabled = rule.Enabled
			if rule.Multiplier > 0 {
				mult = rule.Multiplier
			}
		}
		if strings.EqualFold(pool.BaseGroup, g.ID) {
			mult = 1.0
		}
		if mult <= 0 {
			mult = 1.0
		}
		if !enabled {
			continue
		}
		for _, mid := range g.Models {
			if hasExplicit && !explicitSet[mid] {
				continue
			}
			allowed = append(allowed, mid)
			mq[mid] = ModelQuotaRule{Multiplier: mult}
		}
	}
	return allowed, mq
}

// DefaultGroupRules builds default group enablement and multiplier rules from discovered model groups.
func DefaultGroupRules(groups []ModelGroupDef) map[string]ModelGroupRule {
	out := make(map[string]ModelGroupRule, len(groups))
	for _, g := range groups {
		out[g.ID] = ModelGroupRule{
			Enabled:    g.DefaultEnabled,
			Multiplier: g.DefaultMultiplier,
		}
	}
	return out
}

// InferGroupMultiplierFromModel looks up the default multiplier for a raw model ID when no explicit rule exists.
func InferGroupMultiplierFromModel(modelID string) float64 {
	_, _, _, mult, _, _, _, _ := ClassifyModelGroup(modelID)
	if mult <= 0 {
		return 1.0
	}
	return mult
}

// ResolveFamilyPool returns the effective 5h and weekly limits for a provider family if configured.
func ResolveFamilyPool(baseline BaselinePolicy, family string) (ProviderQuotaPool, bool) {
	if len(baseline.FamilyPools) == 0 {
		return ProviderQuotaPool{}, false
	}
	p, ok := baseline.FamilyPools[strings.ToLower(strings.TrimSpace(family))]
	return p, ok
}
