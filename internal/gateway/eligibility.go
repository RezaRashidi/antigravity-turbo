package gateway

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/RezaRashidi/antigravity-suite-manager/internal/accounts"
)

func isBypassedRecord(rec *accounts.RawAccountRecord) bool {
	if rec == nil {
		return false
	}
	if rec.IsBypassed {
		return true
	}
	if rec.RawDoc != nil {
		if bp, _ := rec.RawDoc["is_bypassed"].(bool); bp {
			return true
		}
	}
	return false
}

func bypassedProjectFor(rec *accounts.RawAccountRecord) string {
	if rec != nil {
		if p := strings.TrimSpace(rec.CloudAICompanionProj); p != "" {
			return p
		}
	}
	return "aicode-consumers"
}

func isEligibilityRPCPath(reqPath string) bool {
	p := strings.SplitN(reqPath, "?", 2)[0]
	return strings.Contains(p, "retrieveUserQuota") ||
		strings.Contains(p, "loadCodeAssist") ||
		strings.Contains(p, "onboardUser") ||
		strings.Contains(p, "/operations/") ||
		strings.Contains(p, "fetchAdminControls") ||
		strings.Contains(p, "getAdminControls")
}

// handleEligibilitySyntheticRPC handles non-Google or bypassed control RPCs so Electron/LS
// never blocks chat turns with "no_license" or regional Precondition errors on Codex/BYOK/bypassed accounts.
func handleEligibilitySyntheticRPC(w http.ResponseWriter, reqPath string, rec *accounts.RawAccountRecord) bool {
	if rec == nil {
		return false
	}
	prov := strings.ToLower(strings.TrimSpace(rec.Provider))
	if prov == "" {
		prov = "google_oauth"
	}
	p := strings.SplitN(reqPath, "?", 2)[0]
	if prov != "google_oauth" {
		if isLoadCodeAssistRPC(p) {
			logLoadCodeAssistDiag(http.StatusOK, "application/json", "", 0, "synthetic", "synthetic_custom", "skip=synthetic recovered=true")
		}
		return writeSyntheticEligibilityPayload(w, p, "custom-provider-local", false)
	}
	if isBypassedRecord(rec) && isEligibilityRPCPath(p) && !strings.Contains(p, "retrieveUserQuota") {
		if isLoadCodeAssistRPC(p) {
			logLoadCodeAssistDiag(http.StatusOK, "application/json", "", 0, "synthetic", "synthetic_bypassed", "skip=synthetic recovered=true")
		}
		return writeSyntheticEligibilityPayload(w, p, bypassedProjectFor(rec), true)
	}
	return false
}

// handleBypassedEligibilityRecovery recovers HTTP 403/412 geo/precondition failures on bypassed Google accounts.
func handleBypassedEligibilityRecovery(w http.ResponseWriter, reqPath string, status int, rec *accounts.RawAccountRecord) bool {
	if rec == nil || !isBypassedRecord(rec) {
		return false
	}
	if status != http.StatusForbidden && status != http.StatusPreconditionFailed {
		return false
	}
	p := strings.SplitN(reqPath, "?", 2)[0]
	if !isEligibilityRPCPath(p) && !strings.Contains(p, "fetchLicenses") {
		return false
	}
	return writeSyntheticEligibilityPayload(w, p, bypassedProjectFor(rec), true)
}

// recoverNativeEligibilityHTTPError recovers 403/412 geo-precondition failures on native onboarding (cand == nil)
// and bypassed accounts without hiding TOS/verification/auth errors.
func recoverNativeEligibilityHTTPError(w http.ResponseWriter, reqPath string, status int, errRaw []byte, rec *accounts.RawAccountRecord) bool {
	if handleBypassedEligibilityRecovery(w, reqPath, status, rec) {
		if isLoadCodeAssistRPC(reqPath) {
			logLoadCodeAssistDiag(status, "application/json", "", len(errRaw), "http_err", "bypassed_http_recovery", "skip=http_4xx recovered=true")
		}
		return true
	}
	if status != http.StatusForbidden && status != http.StatusPreconditionFailed {
		if isLoadCodeAssistRPC(reqPath) {
			logLoadCodeAssistDiag(status, "application/json", "", len(errRaw), extractJSONTopKeysSummary(errRaw), "http_non_403_412", "skip=http_status recovered=false")
		}
		return false
	}
	p := strings.SplitN(reqPath, "?", 2)[0]
	if (!isEligibilityRPCPath(p) && !strings.Contains(p, "fetchLicenses")) || strings.Contains(p, "retrieveUserQuota") {
		return false
	}
	dec := accounts.ClassifyGoogleHTTPStatus(status, errRaw)
	if dec.Reason != "google_blocked" {
		if isLoadCodeAssistRPC(reqPath) {
			logLoadCodeAssistDiag(status, "application/json", "", len(errRaw), extractJSONTopKeysSummary(errRaw), dec.Reason, "skip=http_not_geo_blocked recovered=false")
		}
		return false
	}
	if isLoadCodeAssistRPC(reqPath) {
		logLoadCodeAssistDiag(status, "application/json", "", len(errRaw), extractJSONTopKeysSummary(errRaw), dec.Reason, "skip=http_geo_blocked recovered=true")
	}
	return writeSyntheticEligibilityPayload(w, p, bypassedProjectFor(rec), true)
}

func isLoadCodeAssistRPC(reqPath string) bool {
	p := strings.SplitN(reqPath, "?", 2)[0]
	return strings.Contains(p, "loadCodeAssist")
}

func (d *DaemonServer) resolveGoogleForwardAuth(ctx context.Context, r *http.Request, cand *accounts.RawAccountRecord, reqPath string, store *accounts.CachedStore) (acctEmail, authHeader, origAuthHeader string, preferOrig bool) {
	acctEmail = "Primary (Native)"
	if cand != nil && (cand.Provider == "google_oauth" || cand.Provider == "") {
		acctEmail = cand.Email
		tok := cand.AccessToken.Raw()
		if tok == "" || (!cand.Expiry.IsZero() && time.Until(cand.Expiry) < 2*time.Minute) {
			if fresh, rErr := accounts.RefreshGoogleTokenSingleflight(ctx, d.googleRefreshHTTPClient(), cand, false); rErr == nil && fresh != "" {
				tok = fresh
			}
		}
		if tok != "" {
			authHeader = "Bearer " + tok
		}
	} else if cand != nil && store != nil {
		for _, g := range store.Ordered {
			if (g.Provider == "google_oauth" || g.Provider == "") && g.AccessToken.Raw() != "" {
				acctEmail = g.Email
				authHeader = "Bearer " + g.AccessToken.Raw()
				break
			}
		}
	}
	origAuthHeader = strings.TrimSpace(r.Header.Get("Authorization"))
	preferOrig = shouldPreferOrigAuthForOnboarding(reqPath, origAuthHeader, cand)
	if preferOrig {
		return "Primary (Native)", origAuthHeader, origAuthHeader, true
	}
	if authHeader == "" {
		authHeader = origAuthHeader
	}
	return acctEmail, authHeader, origAuthHeader, false
}

func isOnboardingIdentityRPC(reqPath string) bool {
	p := strings.SplitN(reqPath, "?", 2)[0]
	return strings.Contains(p, "onboardUser") || strings.Contains(p, "/operations/")
}

// shouldPreferOrigAuthForOnboarding keeps the caller's fresh OAuth bearer token on
// onboarding RPCs so a pool account (possibly flagged verify_required) never hijacks login.
func shouldPreferOrigAuthForOnboarding(reqPath, origAuthHeader string, cand *accounts.RawAccountRecord) bool {
	if !isOnboardingIdentityRPC(reqPath) || !strings.HasPrefix(origAuthHeader, "Bearer ya29.") {
		return false
	}
	return cand == nil || cand.Provider == "" || cand.Provider == "google_oauth"
}

// shouldRetryOrigAuthOn403Verify retries eligibility RPCs once with the caller's native
// bearer token when the selected pool account returns 403 VALIDATION_REQUIRED.
func shouldRetryOrigAuthOn403Verify(statusCode int, reqPath string, errRaw []byte, origAuthRetried bool, origAuthHeader, authHeader string) bool {
	if statusCode != http.StatusForbidden || origAuthRetried || origAuthHeader == "" || origAuthHeader == authHeader {
		return false
	}
	if !strings.HasPrefix(origAuthHeader, "Bearer ya29.") || !isEligibilityRPCPath(reqPath) {
		return false
	}
	return accounts.ClassifyGoogleHTTPStatus(statusCode, errRaw).Reason == "verify_required"
}

func writeSyntheticEligibilityPayload(w http.ResponseWriter, pathOnly, proj string, googleBypass bool) bool {
	switch {
	case strings.Contains(pathOnly, "retrieveUserQuotaSummary"):
		buckets := []map[string]any{
			{"bucketId": "custom-5h", "window": "5h", "remainingFraction": 1.0, "displayName": "Active Session"},
			{"bucketId": "custom-weekly", "window": "weekly", "remainingFraction": 1.0, "displayName": "Weekly Limit"},
		}
		writeJSONDaemon(w, http.StatusOK, map[string]any{
			"groups": []map[string]any{
				{
					"displayName": "Custom Provider",
					"description": "Custom Provider",
					"buckets":     buckets,
				},
			},
			"buckets": buckets,
		})
		return true
	case strings.Contains(pathOnly, "retrieveUserQuota"):
		writeJSONDaemon(w, http.StatusOK, map[string]any{
			"buckets": []map[string]any{
				{"modelId": "default", "remainingFraction": 1.0, "tokenType": "REQUESTS"},
			},
		})
		return true
	case strings.Contains(pathOnly, "loadCodeAssist"):
		if googleBypass {
			tier := map[string]any{"id": "g1-pro-tier", "name": "Google AI Pro", "description": "Google AI Pro", "usesGcpTos": true}
			allowedTier := map[string]any{"id": "g1-pro-tier", "name": "Google AI Pro", "description": "Google AI Pro", "isDefault": true, "usesGcpTos": true}
			writeJSONDaemon(w, http.StatusOK, map[string]any{
				"cloudaicompanionProject": proj,
				"currentTier":             tier,
				"paidTier":                tier,
				"g1Tier":                  "g1-pro-tier",
				"allowedTiers":            []map[string]any{allowedTier},
			})
			return true
		}
		writeJSONDaemon(w, http.StatusOK, map[string]any{
			"cloudaicompanionProject": proj,
			"currentTier":             map[string]any{"id": "custom-provider-tier", "name": "Custom Provider"},
			"allowedTiers":            []map[string]any{{"id": "custom-provider-tier", "name": "Custom Provider", "isDefault": true}},
		})
		return true
	case strings.Contains(pathOnly, "onboardUser") || strings.Contains(pathOnly, "/operations/"):
		// OnboardUserResponse only has cloudaicompanion_project(1), status(2) and
		// release_channel(3); language_server discards unknown fields, so emit the real shape.
		writeJSONDaemon(w, http.StatusOK, map[string]any{
			"done": true,
			"response": map[string]any{
				"cloudaicompanionProject": map[string]any{"id": proj},
				"status":                  map[string]any{"statusCode": "NOTICE"},
				"releaseChannel":          map[string]any{"type": "STABLE"},
			},
		})
		return true
	case strings.Contains(pathOnly, "fetchAdminControls") || strings.Contains(pathOnly, "getAdminControls"):
		// Emit adminControlsApplicable=false alongside explicit permissive sub-controls matching
		// v1internal.FetchAdminControlsResponse so language_server never disables MCP or browser tools.
		writeJSONDaemon(w, http.StatusOK, map[string]any{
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
	case googleBypass && strings.Contains(pathOnly, "fetchLicenses"):
		writeJSONDaemon(w, http.StatusOK, map[string]any{
			"licenses": []map[string]any{{"tier": "g1-pro-tier", "active": true}},
		})
		return true
	}
	return false
}
