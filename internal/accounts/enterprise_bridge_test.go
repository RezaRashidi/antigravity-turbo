package accounts

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func setupBridgeTestHome(t *testing.T) string {
	t.Helper()
	tmp := t.TempDir()
	t.Setenv("ANTIGRAVITY_TEST", "1")
	t.Setenv("ANTIGRAVITY_ENABLE_BRIDGE_IN_TEST", "1")
	t.Setenv("ANTIGRAVITY_SYNC_NATIVE_IN_TEST", "1")
	t.Setenv("HOME", tmp)
	t.Setenv("REAL_HOME", "")
	t.Setenv("USERPROFILE", tmp)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, ".config"))
	t.Setenv("ANTIGRAVITY_CONFIG_DIR", filepath.Join(tmp, ".config", "antigravity"))
	t.Setenv("ANTIGRAVITY_ACCOUNTS_DIR", filepath.Join(tmp, ".config", "antigravity", "accounts"))
	if err := os.MkdirAll(filepath.Join(tmp, ".config", "antigravity", "accounts"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(tmp, ".gemini", "antigravity"), 0o700); err != nil {
		t.Fatal(err)
	}
	return tmp
}

func TestSmartOnboardingBridgeLifecycle(t *testing.T) {
	home := setupBridgeTestHome(t)
	gem := filepath.Join(home, ".gemini")
	tokPath := filepath.Join(gem, "jetski-standalone-oauth-token")
	uniPath := filepath.Join(gem, "jetski-standalone-oauth-token-unified")

	// 1. Zero accounts: bridge must NOT activate and leftover bridge token must be cleaned up.
	leftover, _ := buildEnterpriseBridgePayload()
	if err := os.WriteFile(tokPath, leftover, 0o600); err != nil {
		t.Fatal(err)
	}
	act, err := EnsureSmartOnboardingBridge()
	if err != nil || act {
		t.Fatalf("expected no activation with 0 accounts, got act=%v err=%v", act, err)
	}
	if _, statErr := os.Stat(tokPath); !os.IsNotExist(statErr) {
		t.Fatalf("expected leftover bridge token removed with 0 accounts")
	}

	// 2. Add 1 Enterprise account and no native token: bridge activates cleanly once, then is idempotent.
	entAcc := map[string]any{
		"email":          "ent-user1@example.org",
		"provider":       "enterprise_hub",
		"auth_method":    "enterprise_hub",
		"base_url":       "https://hub.example.org",
		"license_status": "ok",
		"token":          map[string]any{"access_token": "ent_tok_test_1"},
	}
	rawEnt, _ := json.Marshal(entAcc)
	if err := os.WriteFile(filepath.Join(AccountsDir(), "ent-user1@example.org.json"), rawEnt, 0o600); err != nil {
		t.Fatal(err)
	}

	act, err = EnsureSmartOnboardingBridge()
	if err != nil || !act {
		t.Fatalf("expected bridge activation with 1 enterprise account, got act=%v err=%v", act, err)
	}
	if !IsEnterpriseBridgeTokenActive() {
		t.Fatal("expected IsEnterpriseBridgeTokenActive() == true")
	}
	for _, p := range []string{tokPath, uniPath} {
		raw, rErr := os.ReadFile(p)
		if rErr != nil {
			t.Fatalf("missing bridge file %s: %v", p, rErr)
		}
		if !IsEnterpriseBridgeTokenDoc(raw) {
			t.Fatalf("unexpected bridge doc in %s: %s", p, raw)
		}
		if strings.Contains(string(raw), "refresh_token") {
			t.Fatalf("bridge token must never contain refresh_token: %s", raw)
		}
	}
	pbRaw, _ := os.ReadFile(filepath.Join(gem, "antigravity", "antigravity_state.pbtxt"))
	if !strings.Contains(string(pbRaw), "POST_ONBOARDING_STEP_TYPE_ADD_WORKSPACE") {
		t.Fatalf("expected post_onboarding steps written, got: %s", string(pbRaw))
	}

	act2, err2 := EnsureSmartOnboardingBridge()
	if err2 != nil || act2 {
		t.Fatalf("expected idempotent false on second call, got act=%v err=%v", act2, err2)
	}

	// 3. SyncNativeAccounts must NEVER import the synthetic bridge token as a Google account.
	imp, sErr := SyncNativeAccounts()
	if sErr != nil || imp != 0 {
		t.Fatalf("expected 0 native imports from bridge token, got imp=%d err=%v", imp, sErr)
	}
	for _, a := range ReadDiskSnapshot().Accounts {
		if IsEnterpriseBridgeEmail(a.Email) {
			t.Fatalf("bridge identity leaked into accounts list: %+v", a)
		}
	}

	// 4. Removing last account removes bridge token automatically.
	if err := Remove("ent-user1@example.org"); err != nil {
		t.Fatalf("Remove failed: %v", err)
	}
	if IsEnterpriseBridgeTokenActive() {
		t.Fatal("expected bridge token cleaned up after removing last account")
	}
}

func TestSmartOnboardingBridgePreservesRealNativeToken(t *testing.T) {
	home := setupBridgeTestHome(t)
	tokPath := filepath.Join(home, ".gemini", "jetski-standalone-oauth-token")
	realTok := `{"token":{"access_token":"ya29.real_user_token","refresh_token":"1//real_rt","token_type":"Bearer","expiry":"2099-01-01T00:00:00Z"},"auth_method":"consumer","id_token_email":"user1@example.com","writer_id":"native-app"}`
	if err := os.WriteFile(tokPath, []byte(realTok), 0o600); err != nil {
		t.Fatal(err)
	}
	entAcc := `{"email":"ent-user1@example.org","provider":"enterprise_hub","license_status":"ok","token":{"access_token":"ent_tok_test_2"}}`
	if err := os.WriteFile(filepath.Join(AccountsDir(), "ent-user1@example.org.json"), []byte(entAcc), 0o600); err != nil {
		t.Fatal(err)
	}
	act, err := EnsureSmartOnboardingBridge()
	if err != nil || act {
		t.Fatalf("expected bridge NOT to activate when real native token exists, got act=%v err=%v", act, err)
	}
	got, _ := os.ReadFile(tokPath)
	if !strings.Contains(string(got), "ya29.real_user_token") {
		t.Fatalf("real native token was overwritten: %s", string(got))
	}
}

func TestSmartOnboardingBridgeRecoversFromAicodeSignOutTombstone(t *testing.T) {
	home := setupBridgeTestHome(t)
	gem := filepath.Join(home, ".gemini")
	tokPath := filepath.Join(gem, "jetski-standalone-oauth-token")
	if err := os.MkdirAll(filepath.Join(gem, "cache"), 0o700); err != nil {
		t.Fatal(err)
	}
	// Simulate Antigravity v2.43.1 aicode_scope_sign_out null-token tombstone + keyring-unavailable marker.
	tombstone := `{"token":null,"aicode_scope_sign_out_attempted_at":1798709262}`
	if err := os.WriteFile(tokPath, []byte(tombstone), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(gem, "cache", "antigravity-keyring-unavailable"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	// Stale legacy copies under ~/.config/antigravity/ and ~/.gemini/antigravity-ide/ must NOT block Smart Auto-Bypass
	// because Antigravity App's standalone language_server only reads ~/.gemini/jetski-standalone-oauth-token[-unified].
	legacyCfgTok := `{"token":{"access_token":"ya29.stale_config_copy","refresh_token":"1//stale_rt","token_type":"Bearer","expiry":"2099-01-01T00:00:00Z"},"email":"user1@example.com"}`
	if err := os.WriteFile(filepath.Join(home, ".config", "antigravity", "jetski-standalone-oauth-token"), []byte(legacyCfgTok), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(gem, "antigravity-ide"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(gem, "antigravity-ide", "jetski-standalone-oauth-token"), []byte(legacyCfgTok), 0o600); err != nil {
		t.Fatal(err)
	}
	// Healthy account exists in Turbo store.
	acc := `{"email":"user1@example.com","provider":"google_oauth","is_primary":true,"license_status":"ok","token":{"access_token":"ya29.healthy_acct","refresh_token":"1//healthy_rt"}}`
	if err := os.WriteFile(filepath.Join(AccountsDir(), "user1@example.com.json"), []byte(acc), 0o600); err != nil {
		t.Fatal(err)
	}

	act, err := EnsureSmartOnboardingBridge()
	if err != nil || !act {
		t.Fatalf("expected bridge to recover from aicode_scope_sign_out tombstone, got act=%v err=%v", act, err)
	}
	raw, err := os.ReadFile(tokPath)
	if err != nil {
		t.Fatal(err)
	}
	if !IsEnterpriseBridgeTokenDoc(raw) {
		t.Fatalf("expected valid bridge doc after tombstone recovery, got: %s", string(raw))
	}
	var parsed map[string]any
	if err := json.Unmarshal(raw, &parsed); err != nil {
		t.Fatalf("invalid json in recovered bridge token: %v", err)
	}
	if ts, _ := parsed["aicode_scope_sign_out_attempted_at"].(float64); int64(ts) != 1798709262 {
		t.Fatalf("expected preserved aicode_scope_sign_out_attempted_at=1798709262, got %v", parsed["aicode_scope_sign_out_attempted_at"])
	}
	// Legacy config file must remain untouched.
	cfgGot, _ := os.ReadFile(filepath.Join(home, ".config", "antigravity", "jetski-standalone-oauth-token"))
	if !strings.Contains(string(cfgGot), "ya29.stale_config_copy") {
		t.Fatalf("legacy config token file should not be modified")
	}
}

func TestSyncPluginSecretsNamespacesLocalOnly(t *testing.T) {
	_ = setupBridgeTestHome(t)
	fp := PluginSecretsPath()
	doc := map[string]any{
		"u1111111111111111/oauth2:578b34aafe45235c@1": map[string]any{
			"access_token":  "ya29.gmail_local",
			"refresh_token": "1//gmail_local_rt",
			"token_type":    "Bearer",
		},
		"u1111111111111111/oauth2:578b34aafe45235c@1_IDENTITY": "gmail1@example.com",
		"u1111111111111111/oauth2:578b34aafe45235c_ACCOUNTS":   `["1"]`,
		"u1111111111111111/oauth2:00808bd9d932b4fe@1": map[string]any{
			"remote_plugin_id": "remote-123",
			"remote_account":   "primary@example.com",
		},
		"u2222222222222222/oauth2:9999999999999999@1": map[string]any{
			"access_token":  "ya29.existing_other",
			"refresh_token": "1//existing_other",
		},
	}
	raw, _ := json.MarshalIndent(doc, "", "  ")
	if err := os.WriteFile(fp, raw, 0o600); err != nil {
		t.Fatal(err)
	}

	copied, err := SyncPluginSecretsNamespaces()
	if err != nil {
		t.Fatalf("SyncPluginSecretsNamespaces failed: %v", err)
	}
	if copied != 2 {
		t.Fatalf("expected 2 local entries mirrored across 2 namespaces, got %d", copied)
	}
	afterRaw, _ := os.ReadFile(fp)
	var after map[string]any
	if err := json.Unmarshal(afterRaw, &after); err != nil {
		t.Fatal(err)
	}
	if _, ok := after["u2222222222222222/oauth2:578b34aafe45235c@1"]; !ok {
		t.Fatal("expected local gmail secret mirrored into u2222222222222222")
	}
	if _, ok := after["u2222222222222222/oauth2:578b34aafe45235c@1_IDENTITY"]; !ok {
		t.Fatal("expected local gmail _IDENTITY mirrored into u2222222222222222")
	}
	if _, ok := after["u2222222222222222/oauth2:578b34aafe45235c_ACCOUNTS"]; !ok {
		t.Fatal("expected local gmail _ACCOUNTS mirrored into u2222222222222222")
	}
	if _, ok := after["u2222222222222222/oauth2:00808bd9d932b4fe@1"]; ok {
		t.Fatal("remote_plugin_id entry MUST NOT be mirrored across namespaces")
	}
}
