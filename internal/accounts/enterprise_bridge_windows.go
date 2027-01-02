//go:build windows

package accounts

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/RezaRashidi/antigravity-suite-manager/internal/safefs"
)

func isEnterpriseHubActiveInSnap(snap Snapshot) bool {
	activeTargets := map[string]bool{}
	for _, em := range []string{snap.ActiveDefault, snap.ActiveApp, snap.ActiveIde} {
		if low := strings.ToLower(strings.TrimSpace(em)); low != "" {
			activeTargets[low] = true
		}
	}
	for _, acc := range snap.Accounts {
		if !strings.EqualFold(strings.TrimSpace(acc.Provider), "enterprise_hub") {
			continue
		}
		if len(activeTargets) == 0 || activeTargets[strings.ToLower(strings.TrimSpace(acc.Email))] {
			return true
		}
	}
	return false
}

// ensurePlatformBridgeTrust on Windows either mirrors a healthy consumer Google OAuth account
// natively (avoiding MITM CA trust completely) or idempotently trusts local_ca.pem in CurrentUser\Root
// so Go language_server.exe (which ignores SSL_CERT_FILE on Windows) trusts the local CONNECT bridge.
// When Enterprise Hub is active, personal Google consumer tokens are never mirrored.
func ensurePlatformBridgeTrust(gemDir string, snap Snapshot) bool {
	if os.Getenv("ANTIGRAVITY_TEST") == "1" {
		return false
	}
	if !isEnterpriseHubActiveInSnap(snap) {
		if mirrored := tryMirrorHealthyGoogleConsumerToken(gemDir, snap); mirrored {
			return true
		}
	}
	trustLocalCAInWindowsUserStore()
	return false
}

func tryMirrorHealthyGoogleConsumerToken(gemDir string, snap Snapshot) bool {
	for _, acc := range snap.Accounts {
		prov := strings.ToLower(strings.TrimSpace(acc.Provider))
		if prov != "" && prov != "google_oauth" {
			continue
		}
		ls := strings.ToLower(strings.TrimSpace(acc.LicenseStatus))
		if ls == "auth_failed" || ls == "reauth_required" || ls == "tos_violation" {
			continue
		}
		store := GetCachedStore()
		if store == nil {
			continue
		}
		var rec *RawAccountRecord
		for _, r := range store.Ordered {
			if r != nil && strings.EqualFold(r.Email, acc.Email) {
				rec = r
				break
			}
		}
		if rec == nil || rec.RefreshToken.Raw() == "" || !strings.HasPrefix(rec.ClientID, "884354919052-") {
			continue
		}
		tokObj := map[string]any{
			"access_token":  rec.AccessToken.Raw(),
			"refresh_token": rec.RefreshToken.Raw(),
			"token_type":    "Bearer",
		}
		if !rec.Expiry.IsZero() {
			tokObj["expiry"] = rec.Expiry.UTC().Format(time.RFC3339)
		}
		doc := map[string]any{
			"token":                              tokObj,
			"auth_method":                        "consumer",
			"unified":                            true,
			"id_token_email":                     rec.Email,
			"client_id":                          rec.ClientID,
			"aicode_scope_sign_out_attempted_at": time.Now().Unix(),
		}
		raw, err := json.MarshalIndent(doc, "", "  ")
		if err != nil {
			return false
		}
		raw = append(raw, '\n')
		home := filepath.Dir(gemDir)
		wrote := false
		for _, fp := range bridgeTokenFilePaths(home) {
			if existing, rErr := os.ReadFile(fp); rErr == nil && !IsEnterpriseBridgeTokenDoc(existing) {
				if isTomb, _ := isNullTokenTombstone(existing); !isTomb {
					continue
				}
			}
			if safefs.WriteFileAtomic(fp, raw, 0o600) == nil {
				wrote = true
			}
		}
		return wrote
	}
	return false
}

// trustLocalCAInWindowsUserStore is intentionally a no-op:
// language_server natively appends AGY_CA_CERT (local_ca.pem) to its x509.SystemCertPool on Windows
// without triggering interactive CurrentUser\Root Security Warning dialogs via certutil.
func trustLocalCAInWindowsUserStore() {}
