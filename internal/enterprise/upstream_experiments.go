package enterprise

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"
)

const upstreamExperimentsTTL = 30 * time.Minute

var coreEnterpriseCustomizationFlags = []string{
	"enable-customization-kind-rule",
	"enable-customization-kind-mcp",
	"enable-customization-kind-plugin",
	"enable-customization-kind-skill",
	"enable-customization-skills",
	"enable-customization-kind-hooks",
	"json-hooks-enabled",
	"enable-customization-kind-workflow",
	"enable-customization-kind-agent",
	"enable-markdown-agents",
	"mcp-lazy-load-tools",
	"enable-mcp-non-blocking-turn-load",
	"enable-mcp-apps",
	"enable-mcp-plugin-auth",
	"enable-permissions-selector",
	"consolidate-permission-presets",
	"enable-hook-status",
	"enable-ask-question-tool",
	"ambient_injection_enabled",
	"cascade-enable-messaging",
	"enable-ripgrep-path-search",
	"enable-command-assessor",
	"enable-conversation-search-v2",
	"enable-plugin-sidebar-section",
	"enable-plugin-auth",
	"enable-plugin-context-providers",
	"enable-plugin-themes",
	"enable-plugin-home-suggestions",
}

var forcedFalseEnterpriseFlags = []string{
	"enable-remote-plugin-sync",
}

func injectCoreEnterpriseFlags(arr []any) []any {
	byName := make(map[string]map[string]any, len(arr))
	for _, item := range arr {
		if m, ok := item.(map[string]any); ok {
			if name, okN := m["name"].(string); okN && name != "" {
				byName[name] = m
			}
		}
	}
	setBool := func(name string, val bool) {
		if existing, ok := byName[name]; ok {
			existing["boolValue"] = val
			delete(existing, "intValue")
			delete(existing, "stringValue")
			delete(existing, "floatValue")
			return
		}
		entry := map[string]any{"name": name, "boolValue": val}
		arr = append(arr, entry)
		byName[name] = entry
	}
	for _, name := range coreEnterpriseCustomizationFlags {
		setBool(name, true)
	}
	for _, name := range forcedFalseEnterpriseFlags {
		setBool(name, false)
	}
	return arr
}

func defaultEnterpriseFlagsSlice() []map[string]any {
	flags := make([]map[string]any, 0, len(coreEnterpriseCustomizationFlags)+len(forcedFalseEnterpriseFlags))
	for _, name := range coreEnterpriseCustomizationFlags {
		flags = append(flags, map[string]any{"name": name, "boolValue": true})
	}
	for _, name := range forcedFalseEnterpriseFlags {
		flags = append(flags, map[string]any{"name": name, "boolValue": false})
	}
	return flags
}

// defaultEnterpriseFetchConfigPayload returns a safe consumer-parity fallback when upstream
// GET /v1alpha:fetchConfig is temporarily unavailable (cold cache or network blip) so
// GEMINI.md/Rules, MCP servers, Plugins, Skills, Hooks, and Workflows stay enabled.
func defaultEnterpriseFetchConfigPayload() map[string]any {
	return map[string]any{
		"experimentConfig": map[string]any{
			"experimentFlags": defaultEnterpriseFlagsSlice(),
		},
	}
}

// defaultEnterpriseListExperimentsPayload returns a consumer-parity fallback for POST /v1internal:listExperiments.
func defaultEnterpriseListExperimentsPayload() map[string]any {
	return map[string]any{
		"experimentIds": []string{},
		"flags":         defaultEnterpriseFlagsSlice(),
	}
}

// sanitizeExperimentsJSON keeps strictly non-PII experiment flag arrays and surface configs so
// Enterprise users receive authentic Antigravity feature flags (GEMINI.md/rules discovery, MCP,
// plugins, skills, hooks, workflows) without ever leaking upstream account email, project ID, or user metadata.
func sanitizeExperimentsJSON(raw []byte, isFetchConfig bool) ([]byte, bool) {
	if len(raw) == 0 {
		return nil, false
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil || doc == nil {
		return nil, false
	}
	if isFetchConfig {
		clean := map[string]any{}
		if ec, ok := doc["experimentConfig"].(map[string]any); ok && ec != nil {
			ecClean := map[string]any{}
			if ids, okI := ec["enabledExperimentIds"].([]any); okI {
				ecClean["enabledExperimentIds"] = ids
			}
			if arr, okA := ec["experimentFlags"].([]any); okA {
				ecClean["experimentFlags"] = injectCoreEnterpriseFlags(arr)
			} else {
				ecClean["experimentFlags"] = injectCoreEnterpriseFlags([]any{})
			}
			clean["experimentConfig"] = ecClean
		} else if arr, okA := doc["experimentFlags"].([]any); okA {
			clean["experimentConfig"] = map[string]any{"experimentFlags": injectCoreEnterpriseFlags(arr)}
		} else {
			return nil, false
		}
		if surf, ok := doc["agySurfaceConfig"].(map[string]any); ok && surf != nil {
			clean["agySurfaceConfig"] = surf
		}
		if exps, ok := doc["availableExperiences"].([]any); ok && len(exps) > 0 {
			clean["availableExperiences"] = exps
		}
		out, err := marshalNoEscapeHTML(clean)
		return out, err == nil && len(out) > 0
	}

	clean := map[string]any{}
	if ids, ok := doc["experimentIds"].([]any); ok {
		clean["experimentIds"] = ids
	} else {
		clean["experimentIds"] = []any{}
	}
	if flags, ok := doc["flags"].([]any); ok {
		clean["flags"] = injectCoreEnterpriseFlags(flags)
	} else {
		clean["flags"] = injectCoreEnterpriseFlags([]any{})
	}
	if ff, ok := doc["filteredFlags"].([]any); ok {
		clean["filteredFlags"] = ff
	}
	out, err := marshalNoEscapeHTML(clean)
	return out, err == nil && len(out) > 0
}

// GetExperimentsJSON returns a cached, PII-stripped upstream /v1internal:listExperiments snapshot
// (or GET https://aicode.googleapis.com/v1alpha:fetchConfig when isFetchConfig is true) refreshed via singleflight every 30m.
func (p *IsolatedUpstreamPool) GetExperimentsJSON(ctx context.Context, preferred []string, isFetchConfig bool) []byte {
	if p == nil || p.store == nil {
		return nil
	}
	p.expMu.RLock()
	var cached []byte
	var cachedAt time.Time
	if isFetchConfig {
		cached, cachedAt = p.expCfgRaw, p.expCfgAt
	} else {
		cached, cachedAt = p.expListRaw, p.expListAt
	}
	if len(cached) > 0 && time.Since(cachedAt) < upstreamExperimentsTTL {
		cp := make([]byte, len(cached))
		copy(cp, cached)
		p.expMu.RUnlock()
		return cp
	}
	staleCopy := make([]byte, len(cached))
	copy(staleCopy, cached)
	p.expMu.RUnlock()

	sfKey := "exp:list"
	if isFetchConfig {
		sfKey = "exp:config"
	}

	ccOrigin := strings.TrimRight(p.cloudCodeOriginOverride, "/")
	if ccOrigin == "" {
		ccOrigin = cloudCodeDailyOrigin
	}
	acOrigin := strings.TrimRight(p.aiCodeOriginOverride, "/")
	if acOrigin == "" {
		acOrigin = aiCodeDefaultOrigin
	}

	v, _, _ := p.sf.Do(sfKey, func() (any, error) {
		opCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()

		cands, err := p.activeOrderedAccounts(opCtx, preferred, "")
		if err != nil || len(cands) == 0 {
			return staleCopy, nil
		}
		now := time.Now()
		effUA := p.EffectiveUserAgent()
		for _, cand := range cands {
			if _, cooled := p.activeCooldown(cand.ID, "", now); cooled || (cand.CooldownUntil != nil && now.Before(*cand.CooldownUntil)) {
				continue
			}
			tok, tErr := p.getCachedAccessToken(opCtx, cand.ID, false)
			if tErr != nil || tok == "" {
				continue
			}
			var req *http.Request
			var rErr error
			if isFetchConfig {
				// Antigravity language_server fetches live customization/MCP/rules flags via
				// GET https://aicode.googleapis.com/v1alpha:fetchConfig (POST returns 404).
				req, rErr = http.NewRequestWithContext(opCtx, http.MethodGet, acOrigin+"/v1alpha:fetchConfig", nil)
			} else {
				proj := strings.TrimSpace(cand.ProjectID)
				if proj == "" {
					proj = "aicode-consumers"
				}
				reqBody, _ := json.Marshal(map[string]any{
					"project": proj,
					"metadata": map[string]string{
						"ideType":  "ANTIGRAVITY",
						"platform": canonicalClientPlatform(),
					},
				})
				req, rErr = http.NewRequestWithContext(opCtx, http.MethodPost, ccOrigin+"/v1internal:listExperiments", bytes.NewReader(reqBody))
			}
			if rErr != nil {
				continue
			}
			req.Header.Set("Authorization", "Bearer "+tok)
			if !isFetchConfig {
				req.Header.Set("Content-Type", "application/json")
			}
			req.Header.Set("User-Agent", effUA)
			req.Header.Set("Accept-Encoding", "gzip")
			if strings.EqualFold(cand.AuthMethod, "consumer") || strings.HasPrefix(cand.ClientID, "884354919052-") || strings.HasPrefix(cand.ClientID, "1071006060591-") {
				req.Header.Set("X-Aicode-Account-Track", "consumer")
			}
			resp, dErr := p.client().Do(req)
			if dErr != nil {
				continue
			}
			raw, _ := readDecodedBodyBounded(resp, 4<<20)
			_ = resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				continue
			}
			if clean, ok := sanitizeExperimentsJSON(raw, isFetchConfig); ok {
				p.expMu.Lock()
				if isFetchConfig {
					p.expCfgRaw = clean
					p.expCfgAt = time.Now()
				} else {
					p.expListRaw = clean
					p.expListAt = time.Now()
				}
				p.expMu.Unlock()
				return clean, nil
			}
		}
		return staleCopy, nil
	})
	out, _ := v.([]byte)
	return out
}

// GetPluginsCatalogJSON returns a cached, PII-free plugin catalog snapshot from upstream
// /v1internal/agentPlugins or /v1internal/buildWithGooglePlugins (TTL 30m).
func (p *IsolatedUpstreamPool) GetPluginsCatalogJSON(ctx context.Context, preferred []string, isBWG bool) []byte {
	if p == nil || p.store == nil {
		return nil
	}
	p.expMu.RLock()
	var cached []byte
	var cachedAt time.Time
	if isBWG {
		cached, cachedAt = p.bwgRaw, p.bwgAt
	} else {
		cached, cachedAt = p.pluginsRaw, p.pluginsAt
	}
	if len(cached) > 0 && time.Since(cachedAt) < upstreamExperimentsTTL {
		cp := make([]byte, len(cached))
		copy(cp, cached)
		p.expMu.RUnlock()
		return cp
	}
	staleCopy := make([]byte, len(cached))
	copy(staleCopy, cached)
	p.expMu.RUnlock()

	sfKey := "plugins:agent"
	reqPath := "/v1internal/agentPlugins"
	if isBWG {
		sfKey = "plugins:bwg"
		reqPath = "/v1internal/buildWithGooglePlugins?page_size=1000"
	}
	ccOrigin := strings.TrimRight(p.cloudCodeOriginOverride, "/")
	if ccOrigin == "" {
		ccOrigin = cloudCodeDailyOrigin
	}
	v, _, _ := p.sf.Do(sfKey, func() (any, error) {
		opCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		cands, err := p.activeOrderedAccounts(opCtx, preferred, "")
		if err != nil || len(cands) == 0 {
			return staleCopy, nil
		}
		now := time.Now()
		effUA := p.EffectiveUserAgent()
		for _, cand := range cands {
			if _, cooled := p.activeCooldown(cand.ID, "", now); cooled || (cand.CooldownUntil != nil && now.Before(*cand.CooldownUntil)) {
				continue
			}
			tok, tErr := p.getCachedAccessToken(opCtx, cand.ID, false)
			if tErr != nil || tok == "" {
				continue
			}
			req, rErr := http.NewRequestWithContext(opCtx, http.MethodGet, ccOrigin+reqPath, nil)
			if rErr != nil {
				continue
			}
			req.Header.Set("Authorization", "Bearer "+tok)
			req.Header.Set("User-Agent", effUA)
			req.Header.Set("Accept-Encoding", "gzip")
			if strings.EqualFold(cand.AuthMethod, "consumer") || strings.HasPrefix(cand.ClientID, "884354919052-") || strings.HasPrefix(cand.ClientID, "1071006060591-") {
				req.Header.Set("X-Aicode-Account-Track", "consumer")
			}
			resp, dErr := p.client().Do(req)
			if dErr != nil {
				continue
			}
			raw, _ := readDecodedBodyBounded(resp, 4<<20)
			_ = resp.Body.Close()
			if resp.StatusCode != http.StatusOK || len(bytes.TrimSpace(raw)) == 0 {
				continue
			}
			if !json.Valid(raw) {
				continue
			}
			p.expMu.Lock()
			if isBWG {
				p.bwgRaw = raw
				p.bwgAt = time.Now()
			} else {
				p.pluginsRaw = raw
				p.pluginsAt = time.Now()
			}
			p.expMu.Unlock()
			return raw, nil
		}
		return staleCopy, nil
	})
	out, _ := v.([]byte)
	return out
}
