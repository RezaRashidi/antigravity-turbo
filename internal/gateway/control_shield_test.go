package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/RezaRashidi/antigravity-suite-manager/internal/accounts"
)

type failingHTTPDoer struct{ err error }

func (f failingHTTPDoer) Do(*http.Request) (*http.Response, error) { return nil, f.err }

func TestControlShieldPreventsOnboardingSignOutOnCodexAndOfflineGoogle(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("ANTIGRAVITY_CONFIG_DIR", filepath.Join(tmp, "cfg"))
	t.Setenv("ANTIGRAVITY_ACCOUNTS_DIR", filepath.Join(tmp, "cfg", "accounts"))
	t.Setenv("REAL_HOME", filepath.Join(tmp, "home"))
	t.Setenv("HOME", filepath.Join(tmp, "home"))
	accounts.InvalidateCache()

	accDir := accounts.AccountsDir()
	if err := os.MkdirAll(accDir, 0o700); err != nil {
		t.Fatal(err)
	}
	codexDoc := map[string]any{
		"email":          "codex-user1@example.com",
		"provider":       "codex_oauth",
		"is_primary":     true,
		"license_status": "ok",
		"token": map[string]any{
			"access_token":  "codex-access-token",
			"refresh_token": "codex-secret-refresh-token",
		},
	}
	rawCodex, _ := json.Marshal(codexDoc)
	if err := os.WriteFile(filepath.Join(accDir, "codex-user1_example_com.json"), rawCodex, 0o600); err != nil {
		t.Fatal(err)
	}
	accounts.InvalidateCache()

	// Verify RefreshGoogleTokenSingleflight refuses non-Google accounts cleanly without touching network.
	store := accounts.GetCachedStore()
	if len(store.Ordered) == 0 {
		t.Fatalf("expected codex account loaded")
	}
	if _, err := accounts.RefreshGoogleTokenSingleflight(context.Background(), nil, store.Ordered[0], true); err == nil || !strings.Contains(err.Error(), "refused") {
		t.Fatalf("expected RefreshGoogleTokenSingleflight to refuse codex_oauth, got %v", err)
	}

	d := NewDaemonServer(DaemonOptions{
		HTTPClient: failingHTTPDoer{err: errors.New("upstream network offline")},
	})

	controlPaths := []string{
		"/v1internal:loadCodeAssist",
		"/v1internal:fetchUserInfo",
		"/v1internal:fetchLicenses",
		"/v1internal:listExperiments",
		"/v1internal:fetchConfig",
		"/v1internal:fetchAdminControls",
		"/v1internal:recordCodeAssistMetrics",
		"/v1internal:fetchAvailableModels",
	}
	for _, p := range controlPaths {
		req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:41999"+p, strings.NewReader(`{}`))
		req.Header.Set("Authorization", "Bearer "+accounts.EnterpriseBridgeAccessToken)
		rec := httptest.NewRecorder()
		d.Handler().ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("path %s returned HTTP %d (body=%s); expected 200 synthetic shield", p, rec.Code, rec.Body.String())
		}
	}

	// Verify the healthy Codex account was NOT marked auth_failed on disk.
	accounts.InvalidateCache()
	snap := accounts.ReadDiskSnapshot()
	if len(snap.Accounts) != 1 || snap.Accounts[0].LicenseStatus != "ok" {
		t.Fatalf("expected codex account to remain license_status=ok, got %+v", snap.Accounts)
	}
}

func TestControlShieldOfflineFallbackForGoogleAccount(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("ANTIGRAVITY_CONFIG_DIR", filepath.Join(tmp, "cfg"))
	t.Setenv("ANTIGRAVITY_ACCOUNTS_DIR", filepath.Join(tmp, "cfg", "accounts"))
	t.Setenv("REAL_HOME", filepath.Join(tmp, "home"))
	t.Setenv("HOME", filepath.Join(tmp, "home"))
	accounts.InvalidateCache()

	accDir := accounts.AccountsDir()
	if err := os.MkdirAll(accDir, 0o700); err != nil {
		t.Fatal(err)
	}
	gDoc := map[string]any{
		"email":          "user1@example.com",
		"provider":       "google_oauth",
		"is_primary":     true,
		"license_status": "ok",
		"token": map[string]any{
			"access_token": "mock-google-token",
		},
	}
	rawG, _ := json.Marshal(gDoc)
	if err := os.WriteFile(filepath.Join(accDir, "user1_example_com.json"), rawG, 0o600); err != nil {
		t.Fatal(err)
	}
	accounts.InvalidateCache()

	d := NewDaemonServer(DaemonOptions{
		HTTPClient: failingHTTPDoer{err: errors.New("dial tcp: i/o timeout")},
	})

	for _, p := range []string{"/v1internal:loadCodeAssist", "/v1internal:fetchUserInfo", "/v1internal:fetchAvailableModels"} {
		req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:41999"+p, strings.NewReader(`{}`))
		rec := httptest.NewRecorder()
		d.Handler().ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("offline Google fallback for %s returned %d (body=%s); expected 200", p, rec.Code, rec.Body.String())
		}
	}

	// Verify aicode gRPC returns UNIMPLEMENTED (12) on offline fallback rather than UNAVAILABLE (14).
	gReq := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:41999/google.gca.aicode.AiCodeService/GetUser", strings.NewReader(""))
	gRec := httptest.NewRecorder()
	d.Handler().ServeHTTP(gRec, gReq)
	if got := gRec.Header().Get("Grpc-Status"); got != "12" {
		t.Fatalf("expected Grpc-Status 12 (UNIMPLEMENTED) fallback on offline Google aicode gRPC, got %q", got)
	}
}
