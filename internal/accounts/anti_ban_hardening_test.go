package accounts

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestGoogleAccountHTTPClientIsolatesTransportPerAccount(t *testing.T) {
	t.Setenv("https_proxy", "")
	t.Setenv("HTTPS_PROXY", "")
	t.Setenv("http_proxy", "")
	t.Setenv("HTTP_PROXY", "")
	t.Setenv("ALL_PROXY", "")
	t.Setenv("all_proxy", "")
	setupTempAccountsDir(t)
	ResetProxyTransportPools()
	defer ResetProxyTransportPools()

	c1 := googleAccountHTTPClientFromConfig("user1@example.com", 5*time.Second)
	c2 := googleAccountHTTPClientFromConfig("user2@example.com", 5*time.Second)
	c1Again := googleAccountHTTPClientFromConfig("USER1@EXAMPLE.COM", 5*time.Second)

	if c1.Transport == c2.Transport {
		t.Fatalf("expected distinct http.Transport per Google account, got identical pointer")
	}
	if c1.Transport != c1Again.Transport {
		t.Fatalf("expected same account (case-insensitive) to reuse its own transport")
	}
}

func TestOAuthRefreshSetsAuthenticUserAgent(t *testing.T) {
	var gotUA string
	cli := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			gotUA = r.Header.Get("User-Agent")
			return &http.Response{
				StatusCode: 200,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(`{"access_token":"tok-fresh","expires_in":3600}`)),
			}, nil
		}),
	}
	tok, _, err, _ := tryRefreshGoogleCreds(context.Background(), cli, "rt-1", []GoogleOAuthCred{{ClientID: "cid-1", ClientSecret: "sec-1"}}, map[string]bool{}, map[string]bool{})
	if err != nil || tok != "tok-fresh" {
		t.Fatalf("expected refresh success, got tok=%q err=%v", tok, err)
	}
	if !strings.HasPrefix(strings.ToLower(gotUA), "antigravity/") || strings.Contains(strings.ToLower(gotUA), "go-http-client") {
		t.Fatalf("expected authentic Antigravity User-Agent on OAuth token refresh, got %q", gotUA)
	}
}

func TestRefreshGoogleQuotaShortCircuitsOnLoadCodeAssistRestrictionAndBackgroundNeverProbes(t *testing.T) {
	dir := setupTempAccountsDir(t)
	em := "toslca@example.com"
	doc := map[string]any{
		"email":          em,
		"provider":       "google_oauth",
		"license_status": "ok",
		"token": map[string]any{
			"access_token":  "live-access-tok",
			"refresh_token": "live-refresh-tok",
			"expires_at":    time.Now().Add(time.Hour).UnixMilli(),
		},
	}
	raw, _ := json.Marshal(doc)
	if err := os.WriteFile(filepath.Join(dir, sanitizeAccountFilename(em)+".json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	InvalidateCache()

	var lcaHits, modelHits, quotaHits, genHits atomic.Int32
	cli := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			switch r.URL.Path {
			case "/v1internal:loadCodeAssist":
				lcaHits.Add(1)
				return &http.Response{
					StatusCode: 200,
					Body:       io.NopCloser(strings.NewReader(`{"ineligibleTiers":[{"reasonCode":"TOS_VIOLATION","reasonMessage":"Disabled for Terms of Service"}]}`)),
				}, nil
			case "/v1internal:fetchAvailableModels":
				modelHits.Add(1)
			case "/v1internal:retrieveUserQuotaSummary":
				quotaHits.Add(1)
			case "/v1internal:generateContent":
				genHits.Add(1)
			}
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{}`))}, nil
		}),
	}
	rec := GetCachedStore().ByID[em]
	if err := RefreshGoogleQuota(context.Background(), cli, rec, true); err != nil {
		t.Fatalf("RefreshGoogleQuota failed: %v", err)
	}
	if lcaHits.Load() != 1 || modelHits.Load() != 0 || quotaHits.Load() != 0 || genHits.Load() != 0 {
		t.Fatalf("expected immediate short-circuit after loadCodeAssist TOS_VIOLATION, got lca=%d models=%d quota=%d gen=%d",
			lcaHits.Load(), modelHits.Load(), quotaHits.Load(), genHits.Load())
	}

	// Even with an expired unhealthy_until, background (!force) resolvePersistentRestrictionOnRefresh must NEVER probe generateContent.
	expiredUntil := time.Now().Add(-2 * time.Hour).UTC().Format(time.RFC3339)
	mutateAccountDoc(em, func(m map[string]any) bool {
		m["license_status"] = "tos_violation"
		m["unhealthy_until"] = expiredUntil
		return true
	})
	var probeCalls int
	_, preserve := resolvePersistentRestrictionOnRefresh(em, "aicode-consumers", []string{"gemini-2.5-flash"}, false, func(path string, body []byte) (int, []byte, error) {
		probeCalls++
		return 200, []byte(`{}`), nil
	})
	if probeCalls != 0 || preserve != "tos_violation" {
		t.Fatalf("expected 0 probes and preserved tos_violation on expired background refresh, got probes=%d preserve=%q", probeCalls, preserve)
	}
}
