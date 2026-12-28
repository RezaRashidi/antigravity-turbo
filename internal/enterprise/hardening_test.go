package enterprise

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestZeroTreeJSONValidatorAndDepthGuards(t *testing.T) {
	if err := ValidateStrictJSONZeroTree([]byte(`{"model":"a","request":{"x":[1,2,{"k":"v"}]}}`)); err != nil {
		t.Fatalf("valid JSON rejected: %v", err)
	}
	if err := ValidateStrictJSONZeroTree([]byte(`{"a":1,"request":{"b":1,"b":2}}`)); !errors.Is(err, ErrDuplicateJSONKey) {
		t.Fatalf("expected ErrDuplicateJSONKey for nested duplicate, got %v", err)
	}
	if err := ValidateStrictJSONZeroTree([]byte(`{"a":1} {"b":2}`)); err == nil {
		t.Fatal("expected trailing JSON document to be rejected")
	}
	deep := strings.Repeat(`{"a":`, 70) + `1` + strings.Repeat(`}`, 70)
	if err := ValidateStrictJSONZeroTree([]byte(deep)); err == nil {
		t.Fatal("expected overly nested JSON (>64 depth) to be rejected")
	}
}

func TestFailClosedMasterKeyAndOfflineReencrypt(t *testing.T) {
	dir := t.TempDir()
	keyPath := filepath.Join(dir, "enterprise.key")
	if err := os.WriteFile(keyPath, []byte("corrupted-not-hex\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := NewKeyRing(keyPath); err == nil {
		t.Fatal("expected fail-closed error on corrupted enterprise.key, got nil")
	}

	// Fresh Hub + RotateMasterKey re-encrypts DB secrets cleanly across restarts.
	cleanDir := t.TempDir()
	ctx := context.Background()
	hub, err := NewHub(ctx, HubOptions{DataDir: cleanDir})
	if err != nil {
		t.Fatalf("NewHub: %v", err)
	}
	if _, _, _, err := hub.SetupAdmin(ctx, "admin", "SuperStrongAdminPass!2026", "Rotate Org"); err != nil {
		t.Fatalf("SetupAdmin: %v", err)
	}
	if err := hub.Store().SetSecret(ctx, secretKeyUpstreamProxyPass, "proxy-secret-v1"); err != nil {
		t.Fatalf("SetSecret: %v", err)
	}
	newKey := make([]byte, 32)
	for i := range newKey {
		newKey[i] = byte(0xA0 + i)
	}
	ver, count, err := hub.RotateMasterKey(ctx, newKey)
	if err != nil || ver != 2 || count < 2 {
		t.Fatalf("RotateMasterKey got ver=%d count=%d err=%v", ver, count, err)
	}
	_ = hub.Shutdown(ctx)

	// Re-open from disk and confirm v2 decryption succeeds.
	hub2, err := NewHub(ctx, HubOptions{DataDir: cleanDir, ReadOnlyCLI: true})
	if err != nil {
		t.Fatalf("reopen NewHub: %v", err)
	}
	defer func() { _ = hub2.Shutdown(ctx) }()
	sec, err := hub2.Store().GetSecret(ctx, secretKeyUpstreamProxyPass)
	if err != nil || string(sec) != "proxy-secret-v1" {
		t.Fatalf("secret mismatch after rotation + reopen: err=%v", err)
	}
	sec.Clear()
}

func TestMultiRateLimiterFailClosedAtCapacity(t *testing.T) {
	rl := NewMultiRateLimiter()
	// Fill beyond cap (8192) with unlocked entries.
	for i := 0; i < 8200; i++ {
		rl.RecordFailure(fmt.Sprintf("k_%d", i))
	}
	// A fresh brute-forcing key MUST still lock out after 5 failures (fail-closed eviction of unlocked entries).
	locked := false
	for i := 0; i < 6; i++ {
		if rl.RecordFailure("attacker_ip:198.51.100.99") {
			locked = true
		}
	}
	if !locked {
		t.Fatal("expected attacker key to lock out even after 8200 prior buckets")
	}
	if ok, _ := rl.CheckAllowed("attacker_ip:198.51.100.99"); ok {
		t.Fatal("expected locked attacker key to be denied by CheckAllowed")
	}
}

func TestConcurrentTOTPReplayRejectedAtomically(t *testing.T) {
	store, _, _, _, _ := setupTestEnv(t)
	ctx := context.Background()
	u, err := store.CreateUser(ctx, CreateUserInput{
		Username: "totpuser", DisplayName: "TOTP", Password: "StrongUserPass!2026", UseBaseline: true,
	})
	if err != nil {
		t.Fatal(err)
	}

	const step int64 = 58_000_000
	var wins atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if won, err := store.UpdateUserLastTOTPStep(ctx, u.ID, step); err == nil && won {
				wins.Add(1)
			}
		}()
	}
	wg.Wait()
	if wins.Load() != 1 {
		t.Fatalf("expected strictly 1 atomic TOTP step winner out of 10 concurrent replays, got %d", wins.Load())
	}
}

func TestCountTokensACLNoProjectAndSyntheticLSRPCs(t *testing.T) {
	up := &mockUpstream{}
	hub, _ := setupTestHub(t, up)
	ctx := context.Background()

	// Create a restricted QuotaProfile that ONLY allows gemini-4-hydrogen-high.
	prof, err := hub.Store().CreateQuotaProfile(ctx, QuotaProfileInput{
		Name:              "Hydrogen-Only",
		Limit5hTokens:     5_000_000,
		LimitWeeklyTokens: 20_000_000,
		AllowedModels:     []string{"gemini-4-hydrogen-high"},
	})
	if err != nil {
		t.Fatalf("CreateQuotaProfile: %v", err)
	}
	u, err := hub.Store().CreateUser(ctx, CreateUserInput{
		Username: "restricted", DisplayName: "Restricted", Password: "RestrictedPass!2026",
		UseBaseline: true, QuotaProfileID: prof.ID,
	})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	tok, _, err := hub.Tokens().IssueToken(ctx, u.ID, "dev", "linux", 30)
	if err != nil {
		t.Fatal(err)
	}
	h := hub.Handler()

	// 1. Non-default QuotaProfile MUST block disallowed model on streamGenerateContent (effCfg resolved BEFORE IsModelAllowed).
	rBlocked := httptest.NewRequest(http.MethodPost, "/enterprise/v1internal:streamGenerateContent?alt=sse", strings.NewReader(`{"model":"claude-opus-5-5-high","request":{}}`))
	rBlocked.Header.Set("Authorization", "Bearer "+tok)
	wBlocked := httptest.NewRecorder()
	h.ServeHTTP(wBlocked, rBlocked)
	if wBlocked.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for model disallowed by QuotaProfile, got %d: %s", wBlocked.Code, wBlocked.Body.String())
	}

	// 2. countTokens MUST enforce ACL (403 on disallowed model).
	rCTDeny := httptest.NewRequest(http.MethodPost, "/enterprise/v1internal:countTokens", strings.NewReader(`{"request":{"model":"models/claude-opus-5-5-high","contents":[]}}`))
	rCTDeny.Header.Set("Authorization", "Bearer "+tok)
	wCTDeny := httptest.NewRecorder()
	h.ServeHTTP(wCTDeny, rCTDeny)
	if wCTDeny.Code != http.StatusForbidden {
		t.Fatalf("expected 403 on countTokens for disallowed model, got %d: %s", wCTDeny.Code, wCTDeny.Body.String())
	}

	// 3. countTokens on allowed model MUST NOT inject top-level "project" field into upstream body.
	rCTOK := httptest.NewRequest(http.MethodPost, "/enterprise/v1internal:countTokens", strings.NewReader(`{"request":{"model":"models/gemini-4-hydrogen-high","contents":[]}}`))
	rCTOK.Header.Set("Authorization", "Bearer "+tok)
	wCTOK := httptest.NewRecorder()
	h.ServeHTTP(wCTOK, rCTOK)
	if wCTOK.Code != http.StatusOK {
		t.Fatalf("expected 200 on allowed countTokens, got %d: %s", wCTOK.Code, wCTOK.Body.String())
	}
	var ctSent map[string]any
	_ = json.Unmarshal(up.lastReq.Body, &ctSent)
	if _, hasProj := ctSent["project"]; hasProj {
		t.Fatalf("countTokens must NOT inject top-level project key: %s", string(up.lastReq.Body))
	}

	// 4. Telemetry sink & synthetic LS RPCs MUST return 200 locally without hitting upstream.
	for _, rpc := range []string{
		"/enterprise/v1internal:recordCodeAssistMetrics",
		"/enterprise/v1internal:onboardUser",
		"/enterprise/v1internal:fetchAdminControls",
		"/enterprise/v1internal:retrieveUserQuota",
		"/enterprise/v1internal:listExperiments",
	} {
		rSyn := httptest.NewRequest(http.MethodPost, rpc, strings.NewReader(`{}`))
		rSyn.Header.Set("Authorization", "Bearer "+tok)
		wSyn := httptest.NewRecorder()
		h.ServeHTTP(wSyn, rSyn)
		if wSyn.Code != http.StatusOK {
			t.Fatalf("expected 200 for synthetic/sink RPC %s, got %d: %s", rpc, wSyn.Code, wSyn.Body.String())
		}
		if strings.Contains(wSyn.Body.String(), "ultra-secret") || strings.Contains(wSyn.Body.String(), "real-ultra-project-999") {
			t.Fatalf("synthetic RPC %s leaked upstream info: %s", rpc, wSyn.Body.String())
		}
	}
}

func TestSingleAccountCooldownEnforcedOn429(t *testing.T) {
	store, _, _, _, _ := setupTestEnv(t)
	ctx := context.Background()
	view, err := store.UpsertUpstreamAccount(ctx, UpsertUpstreamInput{
		Email:        "pool1@example.com",
		Label:        "Pool 1",
		ProjectID:    "proj-1",
		AccessToken:  "ya29.fake-access",
		RefreshToken: "1//fake-refresh",
		TokenExpiry:  time.Now().UTC().Add(time.Hour),
		Enabled:      true,
		Priority:     100,
	})
	if err != nil {
		t.Fatal(err)
	}
	hubLog := NewHubLogger(t.TempDir(), "error")
	defer hubLog.Close()
	pool := NewIsolatedUpstreamPool(store, hubLog)
	defer pool.Close()

	// Put the single account into Gemini cooldown -> ForwardCloudCode MUST return local 429 QuotaDeniedError without dialing Google.
	pool.setCooldown(view.ID, "gemini", 60*time.Second)
	res, err := pool.ForwardCloudCode(ctx, UpstreamForwardRequest{
		Path:         "/v1internal:streamGenerateContent",
		RawQuery:     "alt=sse",
		ModelID:      "gemini-4-hydrogen-high",
		Body:         []byte(`{"model":"gemini-4-hydrogen-high","request":{}}`),
		IsGeneration: true,
	})
	if res != nil && res.Body != nil {
		_ = res.Body.Close()
	}
	var qde *QuotaDeniedError
	if !errors.As(err, &qde) || qde.StatusNum != http.StatusTooManyRequests || qde.Reason != "UPSTREAM_COOLDOWN" {
		t.Fatalf("expected QuotaDeniedError(429 UPSTREAM_COOLDOWN) while single account is on cooldown, got res=%+v err=%v", res, err)
	}
}
