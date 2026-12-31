package accounts

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/RezaRashidi/antigravity-suite-manager/internal/paths"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/safefs"
)

const (
	// EnterpriseBridgeWriterID identifies synthetic local bridge credentials written for Smart Auto-Bypass.
	EnterpriseBridgeWriterID = "antigravity-enterprise-bridge"
	// EnterpriseBridgeAccessToken is the bearer token matched exclusively by the local scoped userinfo/tokeninfo bridge.
	EnterpriseBridgeAccessToken = "agy-enterprise-bridge-token"
	// EnterpriseBridgeIdentityEmail is the fixed non-routable identity used so plugin-secrets namespaces stay stable.
	EnterpriseBridgeIdentityEmail = "bridge@enterprise.antigravity.local"
)

var postOnboardingSteps = []string{
	"POST_ONBOARDING_STEP_TYPE_MANAGER_WELCOME",
	"POST_ONBOARDING_STEP_TYPE_USAGE_MODE",
	"POST_ONBOARDING_STEP_TYPE_AGENT_CONFIGURATION",
	"POST_ONBOARDING_STEP_TYPE_ADD_WORKSPACE",
}

// IsEnterpriseBridgeEmail reports whether email belongs to the synthetic local bridge identity.
func IsEnterpriseBridgeEmail(email string) bool {
	low := strings.ToLower(strings.TrimSpace(email))
	return low == EnterpriseBridgeIdentityEmail || strings.HasSuffix(low, "@enterprise.antigravity.local")
}

// IsEnterpriseBridgeToken reports whether tok is a synthetic local bridge access token.
func IsEnterpriseBridgeToken(tok string) bool {
	return strings.HasPrefix(strings.TrimSpace(tok), EnterpriseBridgeAccessToken)
}

// IsEnterpriseBridgeTokenDoc reports whether raw JSON bytes represent a bridge token written by Turbo.
func IsEnterpriseBridgeTokenDoc(raw []byte) bool {
	raw = bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF})
	if len(bytes.TrimSpace(raw)) == 0 {
		return false
	}
	var doc struct {
		WriterID     string `json:"writer_id"`
		Email        string `json:"email"`
		IDTokenEmail string `json:"id_token_email"`
		AccessToken  string `json:"access_token"`
		Token        *struct {
			AccessToken string `json:"access_token"`
		} `json:"token"`
	}
	if json.Unmarshal(raw, &doc) != nil {
		return false
	}
	if doc.WriterID == EnterpriseBridgeWriterID {
		return true
	}
	if IsEnterpriseBridgeEmail(doc.Email) || IsEnterpriseBridgeEmail(doc.IDTokenEmail) {
		return true
	}
	if IsEnterpriseBridgeToken(doc.AccessToken) {
		return true
	}
	if doc.Token != nil && IsEnterpriseBridgeToken(doc.Token.AccessToken) {
		return true
	}
	return false
}

func isEnterpriseBridgeFile(fp string) bool {
	raw, err := os.ReadFile(fp)
	if err != nil {
		return false
	}
	return IsEnterpriseBridgeTokenDoc(raw)
}

func bridgeTokenFilePaths(homeDir string) []string {
	gemDir := filepath.Join(homeDir, ".gemini")
	return []string{
		filepath.Join(gemDir, "jetski-standalone-oauth-token"),
		filepath.Join(gemDir, "jetski-standalone-oauth-token-unified"),
	}
}

// IsEnterpriseBridgeTokenActive reports whether the synthetic Smart Auto-Bypass bridge token is active on disk.
func IsEnterpriseBridgeTokenActive() bool {
	for _, h := range nativeHomes() {
		for _, fp := range bridgeTokenFilePaths(h) {
			if isEnterpriseBridgeFile(fp) {
				return true
			}
		}
	}
	return false
}

// CleanupEnterpriseBridgeToken removes ONLY synthetic bridge token files written by Turbo.
// Real Google native tokens are never touched or modified.
func CleanupEnterpriseBridgeToken() bool {
	removed := false
	for _, h := range nativeHomes() {
		for _, fp := range bridgeTokenFilePaths(h) {
			if isEnterpriseBridgeFile(fp) {
				if err := os.Remove(fp); err == nil {
					removed = true
				}
			}
		}
	}
	return removed
}

func isNullTokenTombstone(raw []byte) (bool, int64) {
	raw = bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF})
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return true, 0
	}
	var doc map[string]any
	if json.Unmarshal(trimmed, &doc) != nil || doc == nil {
		return false, 0
	}
	if s, _ := doc["access_token"].(string); strings.TrimSpace(s) != "" {
		return false, 0
	}
	if s, _ := doc["refresh_token"].(string); strings.TrimSpace(s) != "" {
		return false, 0
	}
	if tokRaw, exists := doc["token"]; exists && tokRaw != nil {
		switch v := tokRaw.(type) {
		case string:
			if strings.TrimSpace(v) != "" {
				return false, 0
			}
		case map[string]any:
			if s, _ := v["access_token"].(string); strings.TrimSpace(s) != "" {
				return false, 0
			}
			if s, _ := v["refresh_token"].(string); strings.TrimSpace(s) != "" {
				return false, 0
			}
		default:
			return false, 0
		}
	}
	var signOutAt int64
	if f, ok := doc["aicode_scope_sign_out_attempted_at"].(float64); ok && f > 0 {
		signOutAt = int64(f)
	}
	return true, signOutAt
}

func isLanguageServerKeyringDisabled() bool {
	for _, h := range nativeHomes() {
		if _, err := os.Stat(filepath.Join(h, ".gemini", "cache", "antigravity-keyring-unavailable")); err == nil {
			return true
		}
	}
	if raw, err := os.ReadFile(filepath.Join(paths.ConfigDir(), "keyring.conf")); err == nil {
		txt := string(raw)
		if strings.Contains(txt, `KEYRING_MODE_APP1="normal"`) || strings.Contains(txt, "KEYRING_MODE_APP1='normal'") {
			return true
		}
	}
	return false
}

func hasRealNativeGoogleToken() bool {
	names := []string{
		"antigravity-oauth-token-unified",
		"jetski-standalone-oauth-token-unified",
		"antigravity-oauth-token",
		"jetski-standalone-oauth-token",
	}
	for _, name := range names {
		for _, fp := range collectGeminiNamedFiles(name, true) {
			if isEnterpriseBridgeFile(fp) {
				continue
			}
			if _, ok := parseJetskiTokenFile(fp); ok {
				return true
			}
		}
	}
	for _, db := range discoverNativeVscdbFiles() {
		if _, ok := parseStateVscdbAccount(db); ok {
			return true
		}
	}
	if !isLanguageServerKeyringDisabled() {
		for _, c := range discoverOSKeyringCandidates() {
			if !IsEnterpriseBridgeEmail(c.Email) && !IsEnterpriseBridgeToken(c.AccessToken) {
				return true
			}
		}
	}
	return false
}

func ensurePostOnboardingCompleted(gemDir string) {
	for _, appSub := range []string{"antigravity", "antigravity-ide"} {
		appDir := filepath.Join(gemDir, appSub)
		if st, err := os.Stat(appDir); err != nil || !st.IsDir() {
			continue
		}
		pbPath := filepath.Join(appDir, "antigravity_state.pbtxt")
		raw, _ := os.ReadFile(pbPath)
		txt := string(raw)
		if strings.Contains(txt, "post_onboarding:") {
			hasAll := true
			for _, step := range postOnboardingSteps {
				if !strings.Contains(txt, step) {
					hasAll = false
					break
				}
			}
			if hasAll {
				continue
			}
			// Preserve existing keys untouched; only append missing block if completely absent.
			continue
		}
		var b strings.Builder
		if len(strings.TrimSpace(txt)) > 0 {
			b.WriteString(strings.TrimRight(txt, "\n"))
			b.WriteString("\n")
		}
		b.WriteString("post_onboarding: {\n")
		for _, step := range postOnboardingSteps {
			b.WriteString("  completed_steps: ")
			b.WriteString(step)
			b.WriteString("\n")
		}
		b.WriteString("}\n")
		_ = safefs.WriteFileAtomic(pbPath, []byte(b.String()), 0o600)
	}
}

func buildEnterpriseBridgePayload() ([]byte, error) {
	return buildEnterpriseBridgePayloadWithSignOutAt(0)
}

func buildEnterpriseBridgePayloadWithSignOutAt(signOutAt int64) ([]byte, error) {
	if signOutAt <= 0 {
		signOutAt = time.Now().Unix()
	}
	doc := map[string]any{
		"token": map[string]any{
			"access_token": EnterpriseBridgeAccessToken,
			"token_type":   "Bearer",
			"expiry":       "2099-01-01T00:00:00Z",
		},
		"auth_method":                        "consumer",
		"unified":                            true,
		"id_token_email":                     EnterpriseBridgeIdentityEmail,
		"writer_id":                          EnterpriseBridgeWriterID,
		"aicode_scope_sign_out_attempted_at": signOutAt,
	}
	raw, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(raw, '\n'), nil
}

// EnsureSmartOnboardingBridge maintains Smart Auto-Bypass cleanly:
//   - If a real native Google token exists (file, state.vscdb, or OS keyring/wincred), do nothing.
//   - If 0 accounts exist in Turbo, remove any leftover synthetic bridge token so fresh installs show Onboarding.
//   - If >= 1 account exists in Turbo and no real native Google token exists, write the atomic 0600 bridge token
//     (no refresh_token, expiry=2099) so language_server passes HasAuthToken/GetAuthStatus and enters the workspace.
//
// Returns activated=true only when the bridge token was newly created or repaired on this call.
func EnsureSmartOnboardingBridge() (bool, error) {
	if shouldSkipNativeSyncForIsolatedTest() && os.Getenv("ANTIGRAVITY_ENABLE_BRIDGE_IN_TEST") != "1" {
		return false, nil
	}
	if hasRealNativeGoogleToken() {
		return false, nil
	}
	snap := ReadDiskSnapshot()
	if len(snap.Accounts) == 0 {
		CleanupEnterpriseBridgeToken()
		return false, nil
	}
	home := strings.TrimSpace(paths.HomeDir())
	if home == "" {
		return false, nil
	}
	gemDir := filepath.Join(home, ".gemini")
	if err := os.MkdirAll(gemDir, 0o700); err != nil {
		return false, err
	}
	activated := false
	for _, fp := range bridgeTokenFilePaths(home) {
		var signOutAt int64
		if existing, rErr := os.ReadFile(fp); rErr == nil {
			if IsEnterpriseBridgeTokenDoc(existing) {
				if bytes.Contains(existing, []byte("aicode_scope_sign_out_attempted_at")) {
					continue
				}
			} else if isTombstone, ts := isNullTokenTombstone(existing); isTombstone {
				signOutAt = ts
			} else {
				// Never overwrite an unrecognized non-empty file that might hold user credentials.
				return false, nil
			}
		}
		payload, err := buildEnterpriseBridgePayloadWithSignOutAt(signOutAt)
		if err != nil {
			return false, err
		}
		if err := safefs.WriteFileAtomic(fp, payload, 0o600); err != nil {
			return false, err
		}
		activated = true
	}
	sessMarker := filepath.Join(gemDir, "antigravity-unified-session")
	if _, err := os.Stat(sessMarker); os.IsNotExist(err) {
		_ = safefs.WriteFileAtomic(sessMarker, []byte{}, 0o600)
	}
	ensurePostOnboardingCompleted(gemDir)
	_, _ = SyncPluginSecretsNamespaces()
	return activated, nil
}
