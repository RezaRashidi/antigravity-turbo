package gateway

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/RezaRashidi/antigravity-suite-manager/internal/accounts"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/paths"
)

func hasCustomModelsOnDisk() bool {
	home := strings.TrimSpace(paths.HomeDir())
	if home == "" {
		return false
	}
	raw, err := os.ReadFile(filepath.Join(home, ".gemini", "antigravity", "custom_models.json"))
	if err != nil || len(raw) == 0 {
		return false
	}
	var doc struct {
		Models []any `json:"models"`
	}
	if json.Unmarshal(raw, &doc) == nil && len(doc.Models) > 0 {
		return true
	}
	var arr []any
	return json.Unmarshal(raw, &arr) == nil && len(arr) > 0
}

// hasAnyConfiguredProvider reports whether Turbo has at least one configured account or custom model.
func hasAnyConfiguredProvider(store *accounts.CachedStore) bool {
	if store != nil && len(store.Ordered) > 0 {
		return true
	}
	return hasCustomModelsOnDisk()
}

func isTelemetrySinkRPCPath(reqPath string) bool {
	p := strings.SplitN(reqPath, "?", 2)[0]
	return strings.Contains(p, "recordCodeAssistMetrics") ||
		strings.Contains(p, "recordClientEvent") ||
		strings.Contains(p, "recordTrajectoryAnalytics") ||
		strings.Contains(p, "uploadPerformanceProfile") ||
		strings.Contains(p, "writeTrajectoryAcls") ||
		strings.Contains(p, "logCodeAssist")
}

func isControlShieldRPCPath(reqPath string) bool {
	p := strings.SplitN(reqPath, "?", 2)[0]
	return isEligibilityRPCPath(p) ||
		isExperimentConfigRPC(p) ||
		isTelemetrySinkRPCPath(p) ||
		strings.Contains(p, "fetchUserInfo") ||
		strings.Contains(p, "fetchLicenses")
}

// writeSyntheticControlPayload writes a safe HTTP 200 synthetic payload for auth/bootstrap/control/telemetry RPCs
// so non-Google providers and offline/degraded sessions never fall through to Google 401/502 SIGN_OUT loops.
func writeSyntheticControlPayload(w http.ResponseWriter, reqPath string, rec *accounts.RawAccountRecord, googleBypass bool) bool {
	p := strings.SplitN(reqPath, "?", 2)[0]
	proj := "custom-provider-local"
	if googleBypass {
		proj = bypassedProjectFor(rec)
	}
	if writeSyntheticEligibilityPayload(w, p, proj, googleBypass) {
		return true
	}
	switch {
	case strings.Contains(p, "fetchLicenses"):
		writeJSONDaemon(w, http.StatusOK, map[string]any{
			"licenses": []map[string]any{{"tier": "g1-pro-tier", "active": true}},
		})
		return true
	case strings.Contains(p, "fetchUserInfo"):
		email := accounts.EnterpriseBridgeIdentityEmail
		name := "Antigravity User"
		if rec != nil {
			if em := strings.TrimSpace(rec.Email); em != "" && strings.Contains(em, "@") {
				email = em
			}
			if rec.RawDoc != nil {
				if n, _ := rec.RawDoc["name"].(string); strings.TrimSpace(n) != "" {
					name = strings.TrimSpace(n)
				}
			}
		}
		writeJSONDaemon(w, http.StatusOK, map[string]any{
			"email":         email,
			"name":          name,
			"verifiedEmail": true,
			"tier":          "g1-pro-tier",
		})
		return true
	case isExperimentConfigRPC(p):
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(injectExperimentsOverrides([]byte("{}"), reqPath))
		return true
	case isTelemetrySinkRPCPath(p):
		writeJSONDaemon(w, http.StatusOK, map[string]any{})
		return true
	}
	return false
}

// writeOfflineControlFallback prevents language_server / Electron from firing SIGN_OUT -> Onboarding
// when upstream control or catalog RPCs fail due to transient network, proxy, or Enterprise Hub outages.
func writeOfflineControlFallback(w http.ResponseWriter, reqPath string, store *accounts.CachedStore, rec *accounts.RawAccountRecord, isModelList bool) bool {
	if !hasAnyConfiguredProvider(store) {
		return false
	}
	if isModelList {
		cachedGoogle := loadCachedGoogleCatalog()
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Agy-Catalog-Fallback", "cache")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(MergeCloudCodeCatalogJSONForAccount(cachedGoogle, store, rec))
		return true
	}
	if isControlShieldRPCPath(reqPath) {
		w.Header().Set("X-Agy-Control-Fallback", "synthetic")
		return writeSyntheticControlPayload(w, reqPath, rec, true)
	}
	return false
}

func upstreamErrorHTTPStatus(err error, fallback int) int {
	var upErr *UpstreamHTTPError
	if errors.As(err, &upErr) && upErr != nil {
		switch upErr.Decision.StatusCode {
		case http.StatusBadRequest, http.StatusNotFound, http.StatusRequestEntityTooLarge, http.StatusUnprocessableEntity, http.StatusTooManyRequests:
			return upErr.Decision.StatusCode
		}
	}
	return fallback
}

func extractBearerToken(hdr string) string {
	s := strings.TrimSpace(hdr)
	if len(s) >= 7 && strings.EqualFold(s[:7], "Bearer ") {
		return strings.TrimSpace(s[7:])
	}
	return ""
}
