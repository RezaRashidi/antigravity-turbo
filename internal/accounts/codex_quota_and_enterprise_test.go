package accounts

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestCodexDualWindowExhaustionAndEnterpriseTypedErrors(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("ANTIGRAVITY_CONFIG_DIR", filepath.Join(tmp, "cfg"))
	t.Setenv("ANTIGRAVITY_ACCOUNTS_DIR", filepath.Join(tmp, "cfg", "accounts"))
	t.Setenv("REAL_HOME", filepath.Join(tmp, "home"))
	t.Setenv("HOME", filepath.Join(tmp, "home"))
	InvalidateCache()

	// 1. Codex 5h=0% + weekly=80% MUST be treated as exhausted.
	codexAcc := Account{
		Email:    "codex-user1@example.com",
		Provider: "codex_oauth",
		Quotas: []QuotaBucket{
			{Family: "codex_5h", Window: "5h", Percent: 0, Fraction: 0},
			{Family: "codex_7d", Window: "weekly", Percent: 80, Fraction: 0.8},
		},
	}
	if HasRemainingQuota(codexAcc) {
		t.Fatalf("expected HasRemainingQuota=false when codex_5h is 0%%")
	}
	if !IsModelFamilyExhausted(codexAcc, "gpt-5.4") {
		t.Fatalf("expected IsModelFamilyExhausted=true when codex_5h is 0%%")
	}

	// UpdateCodexQuotasFromHeaders must mark license_status="exhausted" when primary=100% used and secondary=20% used.
	accDir := AccountsDir()
	if err := os.MkdirAll(accDir, 0o700); err != nil {
		t.Fatal(err)
	}
	fp := filepath.Join(accDir, sanitizeAccountFilename(codexAcc.Email)+".json")
	if err := writeJSONFileAtomic(fp, map[string]any{
		"email":          codexAcc.Email,
		"provider":       "codex_oauth",
		"license_status": "ok",
	}); err != nil {
		t.Fatal(err)
	}
	hdr := http.Header{}
	hdr.Set("x-codex-primary-used-percent", "100")
	hdr.Set("x-codex-secondary-used-percent", "20")
	UpdateCodexQuotasFromHeaders(codexAcc.Email, hdr)
	InvalidateCache()
	snap := ReadDiskSnapshot()
	if len(snap.Accounts) != 1 || snap.Accounts[0].LicenseStatus != "exhausted" {
		t.Fatalf("expected codex account license_status=exhausted after 5h=100%% used, got len=%d status=%q quotas=%+v", len(snap.Accounts), snap.Accounts[0].LicenseStatus, snap.Accounts[0].Quotas)
	}

	// 2. RefreshEnterpriseQuota must NOT mark auth_failed on transient TCP errors containing "401" in port number.
	entID := "enterprise-user1-deadbeef"
	entFP := filepath.Join(accDir, entID+".json")
	if err := writeJSONFileAtomic(entFP, map[string]any{
		"email":          entID,
		"provider":       "enterprise_hub",
		"is_primary":     true,
		"base_url":       "http://127.0.0.1:14011", // unreachable port containing "401"
		"allow_lan_http": true,
		"license_status": "ok",
		"token":          map[string]any{"access_token": "agy_ent_test_token"},
	}); err != nil {
		t.Fatal(err)
	}
	InvalidateCache()
	store := GetCachedStore()
	var entRec *RawAccountRecord
	for _, r := range store.Ordered {
		if r.Email == entID {
			entRec = r
		}
	}
	if entRec == nil {
		t.Fatalf("enterprise account not loaded")
	}
	_ = RefreshEnterpriseQuota(context.Background(), entRec)
	InvalidateCache()
	for _, a := range ReadDiskSnapshot().Accounts {
		if a.Email == entID && a.LicenseStatus != "ok" {
			t.Fatalf("transient TCP error containing '401' falsely corrupted license_status=%q", a.LicenseStatus)
		}
	}

	// 3. Real HTTP 401 from Enterprise Hub MUST mark auth_failed.
	srv401 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": "token revoked"})
	}))
	defer srv401.Close()
	entRec.BaseURL = srv401.URL
	_ = RefreshEnterpriseQuota(context.Background(), entRec)
	InvalidateCache()
	for _, a := range ReadDiskSnapshot().Accounts {
		if a.Email == entID && a.LicenseStatus != "auth_failed" {
			t.Fatalf("expected real HTTP 401 to set license_status=auth_failed, got %q", a.LicenseStatus)
		}
	}

	// 4. Removing the primary account must promote the fallback account to is_primary=true on disk.
	if err := Remove(entID); err != nil {
		t.Fatalf("Remove failed: %v", err)
	}
	InvalidateCache()
	afterRemove := ReadDiskSnapshot()
	if len(afterRemove.Accounts) != 1 || !afterRemove.Accounts[0].IsPrimary {
		t.Fatalf("expected remaining fallback account promoted to is_primary=true, got %+v", afterRemove.Accounts)
	}
}
