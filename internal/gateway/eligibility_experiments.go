package gateway

import (
	"encoding/json"
	"strings"
)

func isExperimentConfigRPC(reqPath string) bool {
	p := strings.SplitN(reqPath, "?", 2)[0]
	return strings.Contains(p, ":listExperiments") || strings.Contains(p, ":fetchConfig") || strings.Contains(p, "/FetchConfig") || strings.Contains(p, ":fetchDefaultConfig")
}

const defaultOrchestratorRolesJSON = `{"orchestrators":["gemini-4-neon","gemini-4-carbon","gemini-4-argon","claude-opus-5-5"],"executors":["gemini-4-hydrogen","claude-sonnet-5-5"]}`

var serverLayerExperimentIDs = []string{
	"enable-conversation-forking",
	"enable-fork-in-new-worktree",
	"enable-fork-at-historical-step",
	"conversationForking",
	"enable-context-usage-indicator",
	"enable-cost-accumulator",
	"enable-pricing-fallback",
	"enable-resource-manager",
	"enable-speed-telemetry",
	"enable-orchestrator-model-selection",
	"enable-thinking-stall-watchdog",
	"enable-notifications-settings",
	"enable-conversation-search-v2",
	"enable-plugin-sidebar-section",
	"enable-plugin-auth",
	"enable-plugin-context-providers",
	"enable-plugin-themes",
	"enable-plugin-home-suggestions",
	"enable-mcp-plugin-auth",
}

var forcedFalseServerExperimentIDs = []string{
	"enable-remote-plugin-sync",
}

func resolveServerExperimentBool(flags map[string]any, id string) bool {
	if flags != nil {
		if b, ok := flags[id].(bool); ok {
			return b
		}
	}
	for _, f := range forcedFalseServerExperimentIDs {
		if id == f {
			return false
		}
	}
	return true
}

func upsertProtoFlagArray(arr []any, flags map[string]any) ([]any, bool) {
	changed := false
	byName := make(map[string]map[string]any, len(arr))
	for _, item := range arr {
		if m, ok := item.(map[string]any); ok {
			if name, okN := m["name"].(string); okN && name != "" {
				byName[name] = m
			}
		}
	}

	applyBool := func(id string, enabled bool) {
		if existing, ok := byName[id]; ok {
			_, hasInt := existing["intValue"]
			_, hasStr := existing["stringValue"]
			_, hasFloat := existing["floatValue"]
			if _, hasBool := existing["boolValue"]; hasBool || (!hasInt && !hasStr && !hasFloat) {
				if cur, okB := existing["boolValue"].(bool); !okB || cur != enabled {
					existing["boolValue"] = enabled
					changed = true
				}
			}
			if curEn, hasEn := existing["enabled"]; hasEn {
				if b, okB := curEn.(bool); !okB || b != enabled {
					existing["enabled"] = enabled
					changed = true
				}
			}
			return
		}
		entry := map[string]any{"name": id, "boolValue": enabled}
		arr = append(arr, entry)
		byName[id] = entry
		changed = true
	}

	for _, id := range serverLayerExperimentIDs {
		applyBool(id, resolveServerExperimentBool(flags, id))
	}
	for _, id := range forcedFalseServerExperimentIDs {
		applyBool(id, resolveServerExperimentBool(flags, id))
	}
	if resolveServerExperimentBool(flags, "enable-conversation-forking") {
		applyBool("enable-fork-provenance", true)
		applyBool("enable-fork-with-subagents", true)
	}
	if resolveServerExperimentBool(flags, "enable-orchestrator-model-selection") {
		if existing, ok := byName["orchestrator-model-roles"]; !ok {
			entry := map[string]any{"name": "orchestrator-model-roles", "stringValue": defaultOrchestratorRolesJSON}
			arr = append(arr, entry)
			byName["orchestrator-model-roles"] = entry
			changed = true
		} else if sv, okS := existing["stringValue"].(string); !okS || strings.TrimSpace(sv) == "" {
			existing["stringValue"] = defaultOrchestratorRolesJSON
			changed = true
		}
	}
	return arr, changed
}

func applyServerFlagMap(obj map[string]any, flags map[string]any) bool {
	changed := false
	for _, id := range serverLayerExperimentIDs {
		enabled := resolveServerExperimentBool(flags, id)
		if cur, ok := obj[id].(bool); !ok || cur != enabled {
			obj[id] = enabled
			changed = true
		}
	}
	for _, id := range forcedFalseServerExperimentIDs {
		enabled := resolveServerExperimentBool(flags, id)
		if cur, ok := obj[id].(bool); !ok || cur != enabled {
			obj[id] = enabled
			changed = true
		}
	}
	return changed
}

// injectExperimentsOverrides merges local experiments.json server-layer flags into :listExperiments / :fetchConfig responses
// while strictly preserving protobuf JSON field types (flags/experimentFlags as repeated arrays, never unknown top-level fields).
func injectExperimentsOverrides(raw []byte, reqPath string) []byte {
	var doc map[string]any
	if len(strings.TrimSpace(string(raw))) == 0 {
		doc = map[string]any{}
	} else if json.Unmarshal(raw, &doc) != nil || doc == nil {
		return raw
	}
	prefs := readExperimentsConfigMap()
	flags, _ := prefs["flags"].(map[string]any)
	p := strings.SplitN(reqPath, "?", 2)[0]
	isFetchConfig := strings.Contains(p, ":fetchConfig") || strings.Contains(p, "/FetchConfig") || strings.Contains(p, ":fetchDefaultConfig")
	isListExp := p == "" || strings.Contains(p, "listExperiments")
	changed := false

	// Standard ListExperimentsResponse shape: { experimentIds: [...], flags: [{ name, boolValue }, ...], filteredFlags: [...] }
	_, hasExpCfg := doc["experimentConfig"]
	_, hasFlags := doc["flags"]
	if isListExp && !hasFlags && !hasExpCfg {
		doc["flags"] = []any{}
	}
	if flagArr, ok := doc["flags"].([]any); ok {
		if nextArr, touched := upsertProtoFlagArray(flagArr, flags); touched {
			doc["flags"] = nextArr
			changed = true
		}
	} else if flagMap, ok := doc["flags"].(map[string]any); ok {
		if applyServerFlagMap(flagMap, flags) {
			doc["flags"] = flagMap
			changed = true
		}
	}
	if ffArr, ok := doc["filteredFlags"].([]any); ok {
		if nextArr, touched := upsertProtoFlagArray(ffArr, flags); touched {
			doc["filteredFlags"] = nextArr
			changed = true
		}
	} else if ffMap, ok := doc["filteredFlags"].(map[string]any); ok {
		if applyServerFlagMap(ffMap, flags) {
			doc["filteredFlags"] = ffMap
			changed = true
		}
	}

	// Standard FetchConfigResponse shape: { experimentConfig: { experimentFlags: [{ name, boolValue }, ...] } }
	if isFetchConfig {
		if _, ok := doc["experimentConfig"].(map[string]any); !ok {
			doc["experimentConfig"] = map[string]any{"experimentFlags": []any{}}
		}
	}
	if expCfg, ok := doc["experimentConfig"].(map[string]any); ok {
		expFlags, okArr := expCfg["experimentFlags"].([]any)
		if !okArr {
			expFlags = []any{}
		}
		if nextArr, touched := upsertProtoFlagArray(expFlags, flags); touched {
			expCfg["experimentFlags"] = nextArr
			doc["experimentConfig"] = expCfg
			changed = true
		}
	}

	if expArr, ok := doc["experiments"].([]any); ok {
		if nextArr, touched := upsertProtoFlagArray(expArr, flags); touched {
			doc["experiments"] = nextArr
			changed = true
		}
	} else if expMap, ok := doc["experiments"].(map[string]any); ok {
		if applyServerFlagMap(expMap, flags) {
			doc["experiments"] = expMap
			changed = true
		}
	}

	if fvMap, ok := doc["flagValues"].(map[string]any); ok {
		if applyServerFlagMap(fvMap, flags) {
			doc["flagValues"] = fvMap
			changed = true
		}
	}

	if _, hasCtx := doc["contextUsageIndicatorEnabled"]; hasCtx {
		doc["contextUsageIndicatorEnabled"] = resolveServerExperimentBool(flags, "enable-context-usage-indicator")
		changed = true
	}
	if cfVal, hasCF := doc["conversationForking"]; hasCF {
		enabled := resolveServerExperimentBool(flags, "conversationForking")
		if cfObj, ok := cfVal.(map[string]any); ok {
			cfObj["enabled"] = enabled
		} else {
			doc["conversationForking"] = map[string]any{"enabled": enabled}
		}
		changed = true
	}

	if !changed {
		return raw
	}
	if out, err := json.Marshal(doc); err == nil {
		return out
	}
	return raw
}
