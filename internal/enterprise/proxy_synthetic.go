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
	upModels, _ := h.modelCache.Get(r.Context(), h.upstream, cfg.UpstreamAccounts)
	snap := h.quota.SnapshotUserQuota(h.EffectiveConfigForUser(r.Context(), cfg, user), user, upModels)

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

	modelsMap := make(map[string]any, len(snap.ModelQuotas))
	for _, mq := range snap.ModelQuotas {
		qi := map[string]any{
			"remainingFraction": mq.RemainingFraction,
		}
		setOptionalTimestamp(qi, "resetTime", mq.ResetTime)
		modelsMap[mq.ModelID] = map[string]any{
			"displayName":      mq.ModelID,
			"supportsThinking": true,
			"recommended":      true,
			"quotaInfo":        qi,
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"models": modelsMap})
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
	for _, b := range snap.Quotas {
		winDur := "5h"
		if b.Window == WindowWeekly {
			winDur = "168h"
		}
		bkt := map[string]any{
			"remainingFraction": b.Fraction,
			"windowDuration":    winDur,
			"label":             b.Label,
			"description":       b.Description,
		}
		setOptionalTimestamp(bkt, "resetTime", b.ResetTime)
		byFam[b.Family] = append(byFam[b.Family], bkt)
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
	p := r.URL.Path
	switch {
	// Telemetry & trajectory analytics: sink locally with 200 {} (NEVER forward to Google).
	case strings.HasSuffix(p, ":recordCodeAssistMetrics"),
		strings.HasSuffix(p, ":recordClientEvent"),
		strings.HasSuffix(p, ":recordTrajectoryAnalytics"),
		strings.HasSuffix(p, ":recordSmartchoicesFeedback"),
		strings.HasSuffix(p, ":registerInteraction"),
		strings.HasSuffix(p, ":uploadPerformanceProfile"),
		strings.HasSuffix(p, ":writeTrajectoryAcls"):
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
		writeJSON(w, http.StatusOK, map[string]any{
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

	case strings.HasSuffix(p, ":onboardUserBackgroundTasks"),
		strings.HasSuffix(p, ":setUserSettings"),
		strings.HasSuffix(p, ":getCodeAssistGlobalUserSetting"),
		strings.HasSuffix(p, ":setCodeAssistGlobalUserSetting"),
		strings.HasSuffix(p, "/cascadeNuxes"),
		strings.HasSuffix(p, "/webDocsOptions"):
		writeJSON(w, http.StatusOK, map[string]any{})
		return true
	}
	return false
}
