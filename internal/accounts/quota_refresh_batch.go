package accounts

import (
	"context"
	"encoding/json"
	"math/rand/v2"
	"os"
	"runtime"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/errgroup"
)

var (
	onQuotaUpdatedMu sync.RWMutex
	onQuotaUpdated   func(email string)
)

// SetQuotaUpdatedHook registers an optional callback notified when an account's quotas change.
func SetQuotaUpdatedHook(fn func(email string)) {
	onQuotaUpdatedMu.Lock()
	onQuotaUpdated = fn
	onQuotaUpdatedMu.Unlock()
}

func notifyQuotaUpdated(email string) {
	onQuotaUpdatedMu.RLock()
	hook := onQuotaUpdated
	onQuotaUpdatedMu.RUnlock()
	if hook != nil {
		hook(email)
	}
}

func isBulkRefreshRestrictedStatus(status string) bool {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "tos_violation", "verify_required", "auth_failed":
		return true
	default:
		return false
	}
}

// RefreshLiveAccounts refreshes Google OAuth and Codex/provider accounts with bounded concurrency
// and pacing jitter (respecting TTL unless force=true). Bulk sweeps skip restricted Google accounts
// so flagged accounts are only probed when explicitly refreshed by email.
func RefreshLiveAccounts(ctx context.Context, targetEmail string, force bool) error {
	if isTestProcess() && os.Getenv("ANTIGRAVITY_LIVE_QUOTA_TEST") != "1" {
		return nil
	}
	store := GetCachedStore()
	if store == nil {
		return nil
	}
	targetLow := strings.ToLower(strings.TrimSpace(targetEmail))
	enterpriseOnly := targetLow == "" && IsEnterpriseHubActive(store.Snapshot)
	g, gCtx := errgroup.WithContext(ctx)
	g.SetLimit(2)
	googleIdx := 0
	for _, rec := range store.Ordered {
		r := rec
		if targetLow != "" && strings.ToLower(r.Email) != targetLow {
			continue
		}
		if enterpriseOnly && !strings.EqualFold(strings.TrimSpace(r.Provider), "enterprise_hub") {
			continue
		}
		if r.Provider == "google_oauth" || r.Provider == "" {
			if targetLow == "" && isBulkRefreshRestrictedStatus(r.LicenseStatus) {
				continue
			}
			idx := googleIdx
			googleIdx++
			g.Go(func() error {
				if targetLow == "" && idx > 0 && !isTestProcess() {
					jitter := time.Duration(400+rand.IntN(801)) * time.Millisecond
					t := time.NewTimer(jitter)
					select {
					case <-gCtx.Done():
						t.Stop()
						return nil
					case <-t.C:
					}
				}
				_ = RefreshGoogleQuota(gCtx, nil, r, force)
				return nil
			})
		} else if r.Provider == "codex_oauth" || r.Provider == "codex" {
			g.Go(func() error {
				_ = FetchCodexQuotasAndModels(gCtx, nil, r)
				return nil
			})
		} else if r.Provider == "enterprise_hub" {
			g.Go(func() error {
				_ = RefreshEnterpriseQuota(gCtx, r)
				return nil
			})
		}
	}
	return g.Wait()
}

func cloudCodeClientMetadataPlatform() string {
	switch runtime.GOOS {
	case "linux":
		if runtime.GOARCH == "arm64" {
			return "LINUX_ARM64"
		}
		return "LINUX_AMD64"
	case "windows":
		if runtime.GOARCH == "arm64" {
			return "WINDOWS_ARM64"
		}
		return "WINDOWS_AMD64"
	case "darwin":
		if runtime.GOARCH == "arm64" {
			return "DARWIN_ARM64"
		}
		return "DARWIN_AMD64"
	default:
		return "PLATFORM_UNSPECIFIED"
	}
}

func loadCodeAssistRequestBody() []byte {
	raw, _ := json.Marshal(map[string]any{
		"metadata": map[string]string{
			"ideType":  "ANTIGRAVITY",
			"platform": cloudCodeClientMetadataPlatform(),
		},
	})
	return raw
}

func classifyIneligibleTiers(lcaInfo loadCodeAssistInfo) (lcaRestriction HealthDecision, geoBlocked, requiresVerify bool) {
	var verifyMsg, verifyURL, verifyLabel, tosMsg, tosURL, tosLabel, noLicMsg string
	var hasTOS, noLicense bool
	for _, item := range lcaInfo.IneligibleTiers {
		rMsg := nonEmptyOr(item.ReasonMessage, item.ValidationErrorMessage)
		rURL := nonEmptyOr(item.ValidationURL, nonEmptyOr(item.AppealURL, item.ValidationLearnMoreURL))
		switch {
		case item.ReasonCode == "VALIDATION_REQUIRED":
			requiresVerify = true
			verifyMsg = rMsg
			verifyURL = rURL
			verifyLabel = item.ValidationURLLinkText
		case strings.Contains(item.ReasonCode, "TOS_VIOLATION") || strings.Contains(item.ReasonCode, "TERMS_OF_SERVICE") || strings.Contains(item.ReasonCode, "ACCOUNT_DISABLED") || strings.Contains(item.ReasonCode, "SUSPENDED"):
			hasTOS = true
			tosMsg = rMsg
			tosURL = rURL
			tosLabel = item.ValidationURLLinkText
		case isGeoIneligibleReasonCode(item.ReasonCode):
			geoBlocked = true
		case strings.Contains(item.ReasonCode, "SUBSCRIPTION_REQUIRED") || strings.Contains(item.ReasonCode, "NO_LICENSE"):
			noLicense = true
			noLicMsg = rMsg
		}
	}
	switch {
	case hasTOS:
		appeal := nonEmptyOr(tosURL, "https://antigravity.google.com/appeal")
		lcaRestriction = HealthDecision{
			Reason:      "tos_violation",
			ReasonCode:  "TOS_VIOLATION",
			ErrorBadge:  "TOS DISABLED",
			Message:     nonEmptyOr(tosMsg, "This service has been disabled in this account for violation of Terms of Service."),
			AppealURL:   appeal,
			ActionURL:   appeal,
			ActionLabel: nonEmptyOr(tosLabel, "Submit Appeal"),
			Cooldown:    6 * time.Hour,
			Retryable:   true,
		}
	case requiresVerify && !lcaInfo.HasTier:
		vURL := nonEmptyOr(verifyURL, "https://accounts.google.com/ServiceLogin")
		lcaRestriction = HealthDecision{
			Reason:      "verify_required",
			ReasonCode:  "VALIDATION_REQUIRED",
			ErrorBadge:  "VERIFY",
			Message:     nonEmptyOr(verifyMsg, "Verify your account to continue."),
			VerifyURL:   vURL,
			ActionURL:   vURL,
			ActionLabel: nonEmptyOr(verifyLabel, "Verify Account"),
			Cooldown:    30 * time.Minute,
			Retryable:   true,
		}
	case noLicense && !lcaInfo.HasTier:
		lcaRestriction = HealthDecision{
			Reason:     "no_license",
			ReasonCode: "NO_LICENSE",
			ErrorBadge: "NO_PLAN",
			Message:    nonEmptyOr(noLicMsg, "No active plan/license"),
			Cooldown:   30 * time.Minute,
			Retryable:  true,
		}
	}
	return lcaRestriction, geoBlocked, requiresVerify
}
