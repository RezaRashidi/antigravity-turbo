//go:build windows

package accounts

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/RezaRashidi/antigravity-suite-manager/internal/paths"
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

func trustLocalCAInWindowsUserStore() {
	cfgDir := paths.ConfigDir()
	caPath := filepath.Join(cfgDir, "local_ca.pem")
	raw, err := os.ReadFile(caPath)
	if err != nil || len(raw) == 0 {
		return
	}
	sum := sha256.Sum256(raw)
	fp := hex.EncodeToString(sum[:])
	stampPath := filepath.Join(cfgDir, "local_ca_win_trusted.sha256")
	if prev, err := os.ReadFile(stampPath); err == nil && strings.TrimSpace(string(prev)) == fp {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "certutil", "-user", "-addstore", "-f", "Root", caPath)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	if cmd.Run() == nil {
		_ = safefs.WriteFileAtomic(stampPath, []byte(fp+"\n"), 0o600)
	}
}
