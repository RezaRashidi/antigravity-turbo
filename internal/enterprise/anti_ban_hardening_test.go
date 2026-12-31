package enterprise

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestDynamicGlobalUserAgentMonotonicAndSingleIdentity(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	h, err := NewHub(ctx, HubOptions{DataDir: tmp})
	if err != nil {
		t.Fatalf("NewHub: %v", err)
	}
	defer h.Shutdown(ctx)

	if h.GetConfig().MaxStreamsPerUpstream != 16 {
		t.Fatalf("expected default MaxStreamsPerUpstream=16, got %d", h.GetConfig().MaxStreamsPerUpstream)
	}

	p := h.isoPool
	// Client with newer semver from macOS/arm64 advances server's single global UA while preserving server OS/Arch.
	if !p.ObserveClientUserAgent("antigravity/2.99.1 (aidev_client; os_type=darwin; arch=arm64; cl=1099999999)") {
		t.Fatalf("expected newer client UA to advance server global UA")
	}
	ua1 := p.EffectiveUserAgent()
	if !strings.Contains(ua1, "antigravity/2.99.1") || !strings.Contains(ua1, "cl=1099999999") {
		t.Fatalf("unexpected learned UA: %q", ua1)
	}
	if !strings.Contains(ua1, "os_type="+runtime.GOOS) || !strings.Contains(ua1, "arch="+runtime.GOARCH) {
		t.Fatalf("expected server's own fixed OS/arch in global UA, got %q", ua1)
	}

	// Older client must NEVER downgrade or alter the single global UA.
	if p.ObserveClientUserAgent("antigravity/2.41.0 (aidev_client; os_type=windows; arch=amd64; cl=1040000000)") {
		t.Fatalf("older client UA must not downgrade global UA")
	}
	if p.EffectiveUserAgent() != ua1 {
		t.Fatalf("global UA mutated on older client: got %q want %q", p.EffectiveUserAgent(), ua1)
	}

	// Manual admin override takes strict precedence.
	cfg := h.GetConfig()
	cfg.UpstreamUserAgent = "antigravity/3.1.0 (aidev_client; os_type=linux; arch=amd64; cl=1100000000)"
	if err := h.SaveConfig(ctx, cfg); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}
	if got := p.EffectiveUserAgent(); got != cfg.UpstreamUserAgent {
		t.Fatalf("expected admin override UA %q, got %q", cfg.UpstreamUserAgent, got)
	}
	if p.ObserveClientUserAgent("antigravity/9.9.9 (aidev_client; os_type=darwin; arch=arm64; cl=1999999999)") {
		t.Fatalf("client observation must not override manual admin UA")
	}
}

func TestPerUpstreamConcurrencyCapAndPersistentQuarantine(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	h, err := NewHub(ctx, HubOptions{DataDir: tmp})
	if err != nil {
		t.Fatalf("NewHub: %v", err)
	}
	defer h.Shutdown(ctx)

	acc, err := h.store.UpsertUpstreamAccount(ctx, UpsertUpstreamInput{
		Email:        "ultra1@example.com",
		Label:        "Ultra 1",
		ProjectID:    "proj-u1",
		ClientID:     "1071006060591-test.apps.googleusercontent.com",
		AuthMethod:   "consumer",
		AccessToken:  "ya29.ultra1",
		RefreshToken: "1//ref-ultra1",
		TokenExpiry:  time.Now().Add(time.Hour),
		Enabled:      true,
		Priority:     10,
	})
	if err != nil {
		t.Fatalf("UpsertUpstreamAccount: %v", err)
	}

	// 1. Concurrency cap enforcement (configured to 2): 3rd simultaneous stream returns 429 UPSTREAM_CONCURRENCY_LIMIT until one closes.
	cfg := h.GetConfig()
	cfg.MaxStreamsPerUpstream = 2
	if err := h.SaveConfig(ctx, cfg); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}
	h.isoPool.slotWaitOverride = 40 * time.Millisecond

	var statusMode atomic.Int32
	statusMode.Store(200)
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch statusMode.Load() {
		case 403:
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"error":{"code":403,"message":"This service has been disabled in this account for violation of Terms of Service."}}`))
			return
		default:
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"ok":true}`))
		}
	}))
	defer up.Close()
	h.isoPool.cloudCodeOriginOverride = up.URL

	req := UpstreamForwardRequest{
		Path:         "/v1internal:generateContent",
		ModelID:      "gemini-3-flash",
		UserID:       "u-1",
		Body:         []byte(`{"model":"gemini-3-flash","request":{"contents":[]}}`),
		IsGeneration: true,
	}
	r1, err := h.isoPool.ForwardCloudCode(ctx, req)
	if err != nil {
		t.Fatalf("stream 1 failed: %v", err)
	}
	r2, err := h.isoPool.ForwardCloudCode(ctx, req)
	if err != nil {
		t.Fatalf("stream 2 failed: %v", err)
	}
	if _, err := h.isoPool.ForwardCloudCode(ctx, req); err == nil || !strings.Contains(err.Error(), "concurrency") {
		t.Fatalf("expected 3rd simultaneous stream rejected with concurrency error, got %v", err)
	}
	_ = r1.Body.Close()
	r3, err := h.isoPool.ForwardCloudCode(ctx, req)
	if err != nil {
		t.Fatalf("stream 3 should succeed after stream 1 closed, got %v", err)
	}
	_ = r2.Body.Close()
	_ = r3.Body.Close()

	// 2. TOS violation auto-disables account and persists cooldown_until in SQLite (survives pool reload).
	statusMode.Store(403)
	res403, err := h.isoPool.ForwardCloudCode(ctx, req)
	if err != nil || res403.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 result returned on last candidate, got res=%+v err=%v", res403, err)
	}
	_ = res403.Body.Close()

	view, err := h.store.GetUpstreamAccountByEmail(ctx, acc.Email)
	if err != nil {
		t.Fatalf("GetUpstreamAccountByEmail: %v", err)
	}
	if view.Enabled || view.LicenseStatus != "tos_violation" || view.CooldownUntil == nil || !view.CooldownUntil.After(time.Now().Add(23*time.Hour)) {
		t.Fatalf("expected auto-disabled tos_violation with persisted 24h cooldown, got %+v", view)
	}
	cands, err := h.isoPool.activeOrderedAccounts(ctx, nil, "")
	if err != nil || len(cands) != 0 {
		t.Fatalf("expected quarantined account excluded from activeOrderedAccounts, got %d", len(cands))
	}

	// 3. Re-enabling account via admin clears persisted cooldown_until and restores routing cleanly.
	enTrue := true
	if err := h.store.UpdateUpstreamAccountMeta(ctx, acc.ID, nil, &enTrue, nil); err != nil {
		t.Fatalf("UpdateUpstreamAccountMeta re-enable: %v", err)
	}
	h.isoPool.InvalidateAccountCache(acc.ID)
	viewRe, _ := h.store.GetUpstreamAccountByEmail(ctx, acc.Email)
	if !viewRe.Enabled || viewRe.LicenseStatus != "ok" || viewRe.CooldownUntil != nil {
		t.Fatalf("expected re-enabled account cleared cleanly, got %+v", viewRe)
	}

	// 4. Re-authenticating / re-upserting a quarantined account must clear license_status and persisted cooldown_until.
	_ = h.store.DisableUpstreamAccountWithStatus(ctx, acc.ID, "auth_failed", "OAuth refresh token revoked (invalid_grant)", time.Now().Add(24*time.Hour))
	reAuth, err := h.store.UpsertUpstreamAccount(ctx, UpsertUpstreamInput{
		Email:        acc.Email,
		AccessToken:  "ya29.ultra1.fresh",
		RefreshToken: "1//ref-ultra1.fresh",
		TokenExpiry:  time.Now().Add(time.Hour),
		Enabled:      true,
		Priority:     10,
	})
	if err != nil {
		t.Fatalf("UpsertUpstreamAccount re-auth: %v", err)
	}
	if !reAuth.Enabled || reAuth.LicenseStatus != "ok" || reAuth.LicenseMessage != "" || reAuth.CooldownUntil != nil {
		t.Fatalf("expected re-authenticated upstream account cleared of quarantine, got %+v", reAuth)
	}

	// 5. Model-scoped 429 cooldown: cooling down gemini-4-hydrogen-high must NOT block gemini-3-flash on 1-account pool.
	statusMode.Store(200)
	h.isoPool.setCooldown(acc.ID, modelCooldownScope("gemini", "gemini-4-hydrogen-high"), 10*time.Minute)
	rFlash, err := h.isoPool.ForwardCloudCode(ctx, req)
	if err != nil || rFlash.StatusCode != http.StatusOK {
		t.Fatalf("expected gemini-3-flash to succeed while gemini-4-hydrogen-high is in 429 cooldown, got res=%+v err=%v", rFlash, err)
	}
	_ = rFlash.Body.Close()
}

func TestRefreshAccountParsesIneligibleTiersAndPreservesPriorErrorOnNetworkFail(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	h, err := NewHub(ctx, HubOptions{DataDir: tmp})
	if err != nil {
		t.Fatalf("NewHub: %v", err)
	}
	defer h.Shutdown(ctx)

	acc, err := h.store.UpsertUpstreamAccount(ctx, UpsertUpstreamInput{
		Email:        "verify1@example.com",
		ProjectID:    "proj-v1",
		AccessToken:  "ya29.v1",
		RefreshToken: "1//ref-v1",
		TokenExpiry:  time.Now().Add(time.Hour),
		Enabled:      true,
	})
	if err != nil {
		t.Fatalf("UpsertUpstreamAccount: %v", err)
	}

	var mu sync.Mutex
	var pathsHit []string
	scenario := "lca_tos"
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		pathsHit = append(pathsHit, r.URL.Path)
		sc := scenario
		mu.Unlock()
		switch r.URL.Path {
		case "/v1internal:loadCodeAssist":
			if sc == "lca_tos" {
				_, _ = w.Write([]byte(`{"ineligibleTiers":[{"reasonCode":"TOS_VIOLATION","reasonMessage":"Banned"}]}`))
				return
			}
			_, _ = w.Write([]byte(`{"cloudaicompanionProject":"proj-v1","paidTier":{"id":"g1-ultra-tier"}}`))
		case "/v1internal:retrieveUserQuotaSummary":
			if sc == "edge_403" {
				w.Header().Set("Content-Type", "text/html")
				w.WriteHeader(http.StatusForbidden)
				_, _ = w.Write([]byte(`<html><body>403 Forbidden</body></html>`))
				return
			}
			_, _ = w.Write([]byte(`{"groups":[]}`))
		default:
			_, _ = w.Write([]byte(`{"models":{}}`))
		}
	}))
	defer up.Close()
	h.isoPool.cloudCodeOriginOverride = up.URL

	// 1. loadCodeAssist ineligibleTiers TOS_VIOLATION must stop immediately (no fetchAvailableModels/retrieveUserQuotaSummary).
	if err := h.isoPool.RefreshAccount(ctx, acc.ID); err != nil {
		t.Fatalf("RefreshAccount TOS: %v", err)
	}
	mu.Lock()
	gotPaths := append([]string(nil), pathsHit...)
	pathsHit = nil
	mu.Unlock()
	if len(gotPaths) != 1 || gotPaths[0] != "/v1internal:loadCodeAssist" {
		t.Fatalf("expected RefreshAccount to stop immediately after loadCodeAssist TOS_VIOLATION, hit paths=%v", gotPaths)
	}

	// 2. HTML edge 403 on retrieveUserQuotaSummary must NOT reset prior verify_required or wipe stored quotas/models.
	priorQuotas := []QuotaBucketView{{Family: "gemini", Window: Window5h, Fraction: 0.75, Percent: 75}}
	priorModels := []string{"gemini-3-flash"}
	_ = h.store.UpdateUpstreamTelemetry(ctx, acc.ID, "Ultra", "Ultra", "proj-v1", "verify_required", "Verify needed", priorQuotas, priorModels)
	mu.Lock()
	scenario = "edge_403"
	mu.Unlock()
	if err := h.isoPool.RefreshAccount(ctx, acc.ID); err != nil {
		t.Fatalf("RefreshAccount edge_403: %v", err)
	}
	view, _ := h.store.GetUpstreamAccountByEmail(ctx, acc.Email)
	if view.LicenseStatus != "verify_required" || len(view.Quotas) != 1 {
		t.Fatalf("expected prior verify_required and quotas preserved on HTML edge 403, got %+v", view)
	}

	// 3. GetCatalogJSON on cold catalog must skip cooled-down upstream accounts instead of hammering RefreshAccount.
	coldAcc, err := h.store.UpsertUpstreamAccount(ctx, UpsertUpstreamInput{
		Email:        "cold1@example.com",
		ProjectID:    "proj-c1",
		AccessToken:  "ya29.c1",
		RefreshToken: "1//ref-c1",
		TokenExpiry:  time.Now().Add(time.Hour),
		Enabled:      true,
	})
	if err != nil {
		t.Fatalf("UpsertUpstreamAccount cold: %v", err)
	}
	h.isoPool.InvalidateCatalogCache()
	h.isoPool.setCooldown(coldAcc.ID, "", 5*time.Minute)
	mu.Lock()
	pathsHit = nil
	mu.Unlock()
	if got := h.isoPool.GetCatalogJSON(ctx, []string{coldAcc.Email}); len(got) != 0 {
		t.Fatalf("expected empty catalog while cold account cooled down, got %s", string(got))
	}
	mu.Lock()
	cooledHits := len(pathsHit)
	mu.Unlock()
	if cooledHits != 0 {
		t.Fatalf("GetCatalogJSON must not hammer cooled-down upstream account, got %d hits", cooledHits)
	}
}

func TestEnterpriseMetadataHeaderSanitizationAndRetryCooldownParsing(t *testing.T) {
	kr, err := NewKeyRing(filepath.Join(t.TempDir(), "k.key"))
	if err != nil {
		t.Fatal(err)
	}
	defer kr.Close()

	raw := []byte(`{"model":"gemini-3-flash","project":"virt","cascadeId":"c1","conversationId":"conv1","requestId":"req1","clientMetadata":{"os":"win"},"metadata":{"ideType":"VSCODE","platform":"WINDOWS_AMD64","ideVersion":"9.9.9","pluginVersion":"1.2.3","cascadeId":"c1","os":"Windows 11"},"request":{"sessionId":"s1","cascadeId":"c1","metadata":{"leaked":true},"requestId":"r1","contents":[{"role":"model","parts":[{"functionCall":{"name":"read"},"thoughtSignature":"sig-a1"}]}]}}`)
	out := rewriteCloudCodeBodyForAccountWithUA(raw, "proj-real", 8192, true, kr, "acc-2", "u-1", "antigravity/2.55.0 (aidev_client; os_type=linux; arch=amd64; cl=1055000000)")
	var doc map[string]any
	if err := json.Unmarshal(out, &doc); err != nil {
		t.Fatal(err)
	}
	for _, banned := range []string{"cascadeId", "conversationId", "requestId", "clientMetadata"} {
		if _, ok := doc[banned]; ok {
			t.Fatalf("top-level field %q leaked", banned)
		}
	}
	meta := doc["metadata"].(map[string]any)
	if len(meta) != 2 || meta["ideType"] != "ANTIGRAVITY" || meta["platform"] != canonicalClientPlatform() {
		t.Fatalf("metadata should contain ONLY canonical ideType+platform, got %+v", meta)
	}
	if !strings.Contains(string(out), `"thoughtSignature":"sig-a1"`) {
		t.Fatalf("thoughtSignature must be preserved to prevent Gemini 3/4 & Claude HTTP 400: %s", string(out))
	}
	if strings.Contains(string(out), "ideVersion") || strings.Contains(string(out), `"leaked"`) {
		t.Fatalf("stripped metadata fields still present: %s", string(out))
	}

	// All 5 LS trace/session headers must be HMAC-namespaced (not raw).
	dst := http.Header{}
	copySafeEnterpriseLSHeaders(dst, http.Header{
		"X-Aicode-Request-Id":         {"raw-req-1"},
		"X-Aicode-Prompt-Id":          {"raw-prompt-1"},
		"X-Aicode-Trajectory-Id":      {"raw-traj-1"},
		"X-Aicode-Conversation-Id":    {"raw-conv-1"},
		"X-Cloudaicompanion-Trace-Id": {"raw-trace-1"},
	}, kr, "acc-2", "u-1")
	for _, h := range []string{"X-Aicode-Request-Id", "X-Aicode-Prompt-Id", "X-Aicode-Trajectory-Id", "X-Aicode-Conversation-Id", "X-Cloudaicompanion-Trace-Id"} {
		if v := dst.Get(h); len(v) != 36 || strings.HasPrefix(v, "raw-") {
			t.Fatalf("expected header %s HMAC-namespaced UUIDv4, got %q", h, v)
		}
	}

	// parseRetryCooldownFromResponse bounds burst 429s when quota remains (2m) and honors reset timestamps up to 30m when exhausted.
	hdr := http.Header{"Retry-After": {"1800"}}
	if d := parseRetryCooldownFromResponse(hdr, nil, false, 60*time.Second); d != 30*time.Minute {
		t.Fatalf("expected exhausted Retry-After 30m, got %v", d)
	}
	if d := parseRetryCooldownFromResponse(hdr, nil, true, 60*time.Second); d != 2*time.Minute {
		t.Fatalf("expected healthy-quota burst 429 capped at 2m, got %v", d)
	}
	if isRestrictedUpstreamLicenseStatus("google_blocked") {
		t.Fatalf("transient google_blocked must not permanently exclude upstream account")
	}
}
