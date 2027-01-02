package enterprise

import (
	"net/http"
	"strings"
)

func (h *Hub) serveSyntheticLoadCodeAssist(w http.ResponseWriter, cfg Config, user *User) {
	// Never expose upstream Ultra email, real GCP project number, or credentials.
	tier := map[string]any{
		"id":          "g1-pro-tier",
		"name":        cfg.OrgName,
		"description": "Antigravity Enterprise Hub (" + user.Username + ")",
		"usesGcpTos":  true,
	}
	allowedTier := map[string]any{
		"id":          "g1-pro-tier",
		"name":        cfg.OrgName,
		"description": "Antigravity Enterprise Hub",
		"isDefault":   true,
		"usesGcpTos":  true,
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"cloudaicompanionProject": "aicode-consumers",
		"currentTier":             tier,
		"paidTier":                tier,
		"g1Tier":                  "g1-pro-tier",
		"allowedTiers":            []map[string]any{allowedTier},
		"ineligibleTiers":         []any{},
		"isWorkspaceUser":         false,
		"gcpManaged":              false,
	})
}

func (h *Hub) serveFilteredAvailableModels(w http.ResponseWriter, r *http.Request, cfg Config, user *User) {
	if ok, retry := h.metaRL.Allow("meta:" + user.ID); !ok {
		w.Header().Set("Retry-After", "5")
		writeJSON(w, http.StatusTooManyRequests, map[string]any{"error": "rate_limited", "retry_sec": int(retry.Seconds()) + 1})
		return
	}
	effCfg := h.EffectiveConfigForUser(r.Context(), cfg, user)
	upModels, _ := h.modelCache.Get(r.Context(), h.upstream, cfg.UpstreamAccounts)
	snap := h.quota.SnapshotUserQuota(effCfg, user, upModels)

	if h.isoPool != nil {
		if rawCatalog := h.isoPool.GetCatalogJSON(r.Context(), cfg.UpstreamAccounts); len(rawCatalog) > 0 {
			if filtered, ok := filterAuthenticCatalogJSON(rawCatalog, snap); ok {
				w.Header().Set("Content-Type", "application/json; charset=utf-8")
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write(filtered)
				return
			}
		}
	}

	writeJSON(w, http.StatusOK, buildColdFallbackCatalog(effCfg, user, snap))
}

func buildColdFallbackCatalog(cfg Config, user *User, snap UserQuotaSnapshot) map[string]any {
	mqByID := make(map[string]ModelQuotaView, len(snap.ModelQuotas))
	orderedIDs := make([]string, 0, len(snap.ModelQuotas)+len(snap.AllowedModels))
	seen := make(map[string]bool, len(snap.ModelQuotas)+len(snap.AllowedModels))
	for _, mq := range snap.ModelQuotas {
		id := strings.TrimSpace(mq.ModelID)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		mqByID[id] = mq
		orderedIDs = append(orderedIDs, id)
	}
	for _, id := range snap.AllowedModels {
		id = strings.TrimSpace(id)
		if id == "" || id == "*" || seen[id] {
			continue
		}
		seen[id] = true
		orderedIDs = append(orderedIDs, id)
	}
	if len(orderedIDs) == 0 {
		for _, id := range DefaultBaselinePolicy().DefaultAllowedModels {
			if IsModelAllowed(cfg.Baseline, user, id) && !seen[id] {
				seen[id] = true
				orderedIDs = append(orderedIDs, id)
			}
		}
	}

	modelsMap := make(map[string]any, len(orderedIDs))
	for _, id := range orderedIDs {
		qi := map[string]any{"remainingFraction": 1.0}
		disp := formatColdFallbackModelLabel(id)
		if mq, ok := mqByID[id]; ok {
			qi["remainingFraction"] = mq.RemainingFraction
			setOptionalTimestamp(qi, "resetTime", mq.ResetTime)
			if strings.TrimSpace(mq.DisplayName) != "" {
				disp = strings.TrimSpace(mq.DisplayName)
			}
		}
		maxTok := 1048576
		if InferModelFamily(id) == "claude" {
			maxTok = 200000
		}
		supportsThinking := !strings.Contains(strings.ToLower(id), "flash-lite")
		modelsMap[id] = map[string]any{
			"displayName":      disp,
			"label":            disp,
			"maxTokens":        maxTok,
			"maxOutputTokens":  65536,
			"supportsImages":   true,
			"supportsThinking": supportsThinking,
			"recommended":      true,
			"quotaInfo":        qi,
		}
	}

	sorts := []any{}
	if len(orderedIDs) > 0 {
		sorts = []any{
			map[string]any{
				"displayName": "Recommended",
				"groups": []any{
					map[string]any{"modelIds": orderedIDs},
				},
			},
		}
	}
	out := map[string]any{
		"models":             modelsMap,
		"agentModelSorts":    sorts,
		"deprecatedModelIds": map[string]any{},
	}
	if len(orderedIDs) > 0 {
		out["defaultAgentModelId"] = orderedIDs[0]
	}
	return out
}

func formatColdFallbackModelLabel(modelID string) string {
	parts := strings.Split(strings.TrimSpace(modelID), "-")
	if len(parts) == 0 {
		return modelID
	}
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p == "" {
			continue
		}
		if len(p) == 1 {
			out = append(out, strings.ToUpper(p))
		} else {
			out = append(out, strings.ToUpper(p[:1])+p[1:])
		}
	}
	if len(out) == 0 {
		return modelID
	}
	return strings.Join(out, " ")
}

func (h *Hub) serveSyntheticQuotaSummary(w http.ResponseWriter, r *http.Request, cfg Config, user *User) {
	if ok, retry := h.metaRL.Allow("meta:" + user.ID); !ok {
		w.Header().Set("Retry-After", "5")
		writeJSON(w, http.StatusTooManyRequests, map[string]any{"error": "rate_limited", "retry_sec": int(retry.Seconds()) + 1})
		return
	}
	upModels, _ := h.modelCache.Get(r.Context(), h.upstream, cfg.UpstreamAccounts)
	snap := h.quota.SnapshotUserQuota(h.EffectiveConfigForUser(r.Context(), cfg, user), user, upModels)

	groups := make([]map[string]any, 0, 2)
	byFam := map[string][]map[string]any{}
	allBuckets := make([]map[string]any, 0, len(snap.Quotas))
	for _, b := range snap.Quotas {
		winDur := "5h"
		if b.Window == WindowWeekly {
			winDur = "168h"
		}
		dispName := strings.TrimSpace(b.Label)
		if dispName == "" {
			dispName = b.Family + " (" + b.Window + ")"
		}
		bkt := map[string]any{
			"bucketId":          b.Family + "-" + b.Window,
			"window":            b.Window,
			"displayName":       dispName,
			"remainingFraction": b.Fraction,
			"windowDuration":    winDur,
			"label":             b.Label,
			"description":       b.Description,
		}
		setOptionalTimestamp(bkt, "resetTime", b.ResetTime)
		byFam[b.Family] = append(byFam[b.Family], bkt)
		allBuckets = append(allBuckets, bkt)
	}
	for _, fam := range []string{"gemini", "claude"} {
		if bs, ok := byFam[fam]; ok && len(bs) > 0 {
			name := "Gemini Models"
			if fam == "claude" {
				name = "Claude & GPT Models"
			}
			groups = append(groups, map[string]any{
				"displayName": name,
				"description": cfg.OrgName,
				"buckets":     bs,
			})
		}
	}
	avail := make(map[string]any, len(snap.ModelQuotas))
	for _, mq := range snap.ModelQuotas {
		status := "MODEL_AVAILABILITY_STATUS_AVAILABLE"
		if mq.RemainingFraction <= 0 {
			status = "MODEL_AVAILABILITY_STATUS_QUOTA_EXHAUSTED"
		}
		av := map[string]any{
			"status":            status,
			"remainingFraction": mq.RemainingFraction,
		}
		setOptionalTimestamp(av, "resetTime", mq.ResetTime)
		avail[mq.ModelID] = av
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"groups":              groups,
		"buckets":             allBuckets,
		"modelAvailabilities": avail,
	})
}

func (h *Hub) serveSyntheticRetrieveUserQuota(w http.ResponseWriter, r *http.Request, cfg Config, user *User) {
	upModels, _ := h.modelCache.Get(r.Context(), h.upstream, cfg.UpstreamAccounts)
	snap := h.quota.SnapshotUserQuota(h.EffectiveConfigForUser(r.Context(), cfg, user), user, upModels)
	buckets := make([]map[string]any, 0, len(snap.ModelQuotas))
	for _, mq := range snap.ModelQuotas {
		bkt := map[string]any{
			"modelId":           mq.ModelID,
			"remainingFraction": mq.RemainingFraction,
			"tokenType":         "REQUESTS",
		}
		setOptionalTimestamp(bkt, "resetTime", mq.ResetTime)
		buckets = append(buckets, bkt)
	}
	writeJSON(w, http.StatusOK, map[string]any{"buckets": buckets})
}

// tryServeSyntheticOrTelemetryRPC handles auxiliary LS CloudCode RPCs locally without hitting Google,
// sinking telemetry RPCs cleanly with 200 {} so client analytics never leak upstream.
func (h *Hub) tryServeSyntheticOrTelemetryRPC(w http.ResponseWriter, r *http.Request, cfg Config, user *User) bool {
	p := normalizeCloudCodeRPCPath(r.URL.Path)
	switch {
	// Telemetry & trajectory analytics: sink locally with 200 {} (NEVER forward to Google).
	case strings.HasSuffix(p, ":recordCodeAssistMetrics"),
		strings.HasSuffix(p, ":recordClientEvent"),
		strings.HasSuffix(p, ":recordTrajectoryAnalytics"),
		strings.HasSuffix(p, ":recordSmartchoicesFeedback"),
		strings.HasSuffix(p, ":registerInteraction"),
		strings.HasSuffix(p, ":uploadPerformanceProfile"),
		strings.HasSuffix(p, ":writeTrajectoryAcls"),
		strings.HasSuffix(p, ":logCodeAssist"),
		strings.HasSuffix(p, ":recordUserActivity"),
		strings.HasSuffix(p, ":fetchUserQuota"),
		strings.HasSuffix(p, ":listSubscriptions"),
		strings.HasSuffix(p, ":fetchCredits"):
		writeJSON(w, http.StatusOK, map[string]any{})
		return true

	case strings.HasSuffix(p, ":retrieveUserQuota"):
		h.serveSyntheticRetrieveUserQuota(w, r, cfg, user)
		return true

	case strings.HasSuffix(p, ":onboardUser"), strings.Contains(p, "/operations/"):
		writeJSON(w, http.StatusOK, map[string]any{
			"done": true,
			"response": map[string]any{
				"cloudaicompanionProject": map[string]any{"id": "aicode-consumers"},
				"status":                  map[string]any{"statusCode": "NOTICE"},
				"releaseChannel":          map[string]any{"type": "STABLE"},
			},
		})
		return true

	case strings.HasSuffix(p, ":fetchAdminControls"), strings.HasSuffix(p, ":getAdminControls"):
		// Emit adminControlsApplicable=false (consumer parity) alongside explicit permissive
		// mcpControls/browserControls/pluginControls/featureControls so language_server never
		// activates corporate OverrideCascadeConfig lockouts or disables MCP servers.
		writeJSON(w, http.StatusOK, map[string]any{
			"adminControlsApplicable": false,
			"secureModeEnabled":       false,
			"adminControls": map[string]any{
				"mcpControls": map[string]any{
					"mcpEnabled": true,
				},
				"browserControls": map[string]any{
					"browserEnabled": true,
				},
				"pluginControls": map[string]any{
					"pluginsDisabled":     false,
					"marketplaceDisabled": false,
					"strictModeEnabled":   false,
				},
				"featureControls": map[string]any{
					"remoteControlEnabled": true,
					"remoteAgentsEnabled":  true,
					"localAgentsDisabled":  false,
					"liveVoiceEnabled":     true,
				},
			},
		})
		return true

	case strings.HasSuffix(p, ":fetchLicenses"):
		writeJSON(w, http.StatusOK, map[string]any{
			"licenses": []map[string]any{{"tier": "g1-pro-tier", "active": true}},
		})
		return true

	case strings.HasSuffix(p, ":fetchUserInfo"):
		uname := strings.TrimSpace(user.Username)
		if uname == "" {
			uname = "member"
		}
		dispName := strings.TrimSpace(user.DisplayName)
		if dispName == "" {
			dispName = uname
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"email":         uname + "@enterprise.antigravity.local",
			"name":          dispName,
			"verifiedEmail": true,
			"tier":          "g1-pro-tier",
			"userSettings": map[string]any{
				"telemetryEnabled":                false,
				"userDataCollectionForceDisabled": true,
				"consumerTermsAccepted":           true,
				"gcpTermsAccepted":                true,
			},
		})
		return true

	case strings.HasSuffix(p, ":listExperiments"):
		if h.isoPool != nil {
			if raw := h.isoPool.GetExperimentsJSON(r.Context(), cfg.UpstreamAccounts, false); len(raw) > 0 {
				w.Header().Set("Content-Type", "application/json; charset=utf-8")
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write(raw)
				return true
			}
		}
		writeJSON(w, http.StatusOK, defaultEnterpriseListExperimentsPayload())
		return true

	case strings.HasSuffix(p, ":fetchConfig"), strings.HasSuffix(p, ":fetchDefaultConfig"):
		if h.isoPool != nil {
			if raw := h.isoPool.GetExperimentsJSON(r.Context(), cfg.UpstreamAccounts, true); len(raw) > 0 {
				w.Header().Set("Content-Type", "application/json; charset=utf-8")
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write(raw)
				return true
			}
		}
		writeJSON(w, http.StatusOK, defaultEnterpriseFetchConfigPayload())
		return true

	case strings.HasSuffix(p, ":fetchCodeCustomizationState"):
		writeJSON(w, http.StatusOK, map[string]any{"state": "DISABLED"})
		return true

	case strings.HasSuffix(p, "/remote:listPlugins"):
		writeJSON(w, http.StatusOK, map[string]any{"plugins": []any{}})
		return true
	case strings.HasSuffix(p, "/remote:listPluginInstallations"):
		writeJSON(w, http.StatusOK, map[string]any{"installations": []any{}})
		return true
	case strings.HasSuffix(p, "/remote:listProjects"):
		writeJSON(w, http.StatusOK, map[string]any{"projects": []any{}})
		return true
	case strings.HasSuffix(p, "/remote:listConversations"):
		writeJSON(w, http.StatusOK, map[string]any{"conversations": []any{}})
		return true
	case strings.HasSuffix(p, "/remote:watchTopics"):
		writeJSON(w, http.StatusOK, map[string]any{})
		return true

	case strings.HasSuffix(p, "/agentPlugins"):
		if h.isoPool != nil {
			if raw := h.isoPool.GetPluginsCatalogJSON(r.Context(), cfg.UpstreamAccounts, false); len(raw) > 0 {
				w.Header().Set("Content-Type", "application/json; charset=utf-8")
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write(raw)
				return true
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{})
		return true

	case strings.HasSuffix(p, "/buildWithGooglePlugins"):
		if h.isoPool != nil {
			if raw := h.isoPool.GetPluginsCatalogJSON(r.Context(), cfg.UpstreamAccounts, true); len(raw) > 0 {
				w.Header().Set("Content-Type", "application/json; charset=utf-8")
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write(raw)
				return true
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{})
		return true

	case strings.HasSuffix(p, "/cascadeNuxes"),
		strings.HasSuffix(p, ":cascadeNuxes"),
		strings.HasSuffix(p, ":getCascadeNuxes"):
		writeJSON(w, http.StatusOK, map[string]any{"nuxes": []any{}})
		return true

	case strings.HasSuffix(p, ":onboardUserBackgroundTasks"),
		strings.HasSuffix(p, ":setUserSettings"),
		strings.HasSuffix(p, ":getCodeAssistGlobalUserSetting"),
		strings.HasSuffix(p, ":setCodeAssistGlobalUserSetting"),
		strings.HasSuffix(p, ":dismissCascadeNux"),
		strings.HasSuffix(p, ":dismissNux"),
		strings.HasSuffix(p, "/webDocsOptions"):
		writeJSON(w, http.StatusOK, map[string]any{})
		return true
	}
	return false
}
