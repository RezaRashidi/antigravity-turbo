package enterprise

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestCopySSEAndMeterLargeLineOver64KBAndClaudeCacheFields(t *testing.T) {
	// Line > 64 KiB (2x the 32 KiB bufio buffer) carrying both Gemini and Claude cache metadata.
	bigText := strings.Repeat("A", 70*1024)
	sse := fmt.Sprintf(
		"data: {\"response\":{\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"%s\"}]}}],\"usageMetadata\":{\"promptTokenCount\":120000,\"cachedContentTokenCount\":108000,\"candidatesTokenCount\":1500,\"thoughtsTokenCount\":300}}}\n\n"+
			"data: {\"message\":{\"usage\":{\"input_tokens\":12000,\"cache_read_input_tokens\":108000,\"cache_creation_input_tokens\":4000,\"output_tokens\":1500}}}\n\n",
		bigText,
	)
	rec := httptest.NewRecorder()
	stats := CopySSEAndMeter(context.Background(), rec, strings.NewReader(sse))
	if !stats.HasUsageMeta {
		t.Fatal("expected HasUsageMeta=true on >64KB SSE line")
	}
	if stats.InputTokens != 124000 || stats.CacheReadTokens != 108000 || stats.CacheCreationTokens != 4000 {
		t.Fatalf("large-line / Claude cache parse mismatch: in=%d cacheRead=%d cacheCreate=%d", stats.InputTokens, stats.CacheReadTokens, stats.CacheCreationTokens)
	}
	if stats.OutputTokens != 1500 || stats.ThoughtsTokens != 300 {
		t.Fatalf("output/thoughts mismatch: out=%d thoughts=%d", stats.OutputTokens, stats.ThoughtsTokens)
	}
	if stats.TTFTMs < 0 || stats.DurationMs < 0 {
		t.Fatalf("expected non-negative TTFTMs and DurationMs, got ttft=%d dur=%d", stats.TTFTMs, stats.DurationMs)
	}
	if rec.Body.Len() < 70*1024 {
		t.Fatalf("expected full >70KB SSE stream forwarded, got %d bytes", rec.Body.Len())
	}
}

func TestRewriteCloudCodeBodyPreservesUnescapedHTMLAndCapsOutputAndThinking(t *testing.T) {
	kr, err := NewKeyRing(filepath.Join(t.TempDir(), "k.key"))
	if err != nil {
		t.Fatal(err)
	}
	defer kr.Close()

	// Payload contains <tag> & > chars, snake_case bypass fields, oversized thinkingBudget, and omitted maxOutputTokens + omitted sessionId.
	inBody := []byte(`{"model":"gemini-4-neon-high","project":"ent","request":{"contents":[{"role":"user","parts":[{"text":"if a < b && c > d { return <ok/> }"}]}],"generation_config":{"max_output_tokens":99999,"thinking_config":{"thinking_budget":50000}},"model":"claude-opus-5-5-high"}}`)
	out1 := rewriteCloudCodeBodyForAccount(inBody, "proj-real", 8192, true, kr, "acc-1", "user-1", "conv-deterministic-1")
	out2 := rewriteCloudCodeBodyForAccount(inBody, "proj-real", 8192, true, kr, "acc-1", "user-1", "conv-deterministic-1")

	// 1. HTML characters MUST NOT be escaped to \u003c / \u003e / \u0026 (protects prompt cache prefix).
	if bytes.Contains(out1, []byte(`\u003c`)) || bytes.Contains(out1, []byte(`\u003e`)) || bytes.Contains(out1, []byte(`\u0026`)) {
		t.Fatalf("HTML escaping corrupted prompt cache payload: %s", string(out1))
	}
	if !bytes.Contains(out1, []byte(`if a < b && c > d { return <ok/> }`)) {
		t.Fatalf("original code text altered: %s", string(out1))
	}

	var doc1, doc2 map[string]any
	if err := json.Unmarshal(out1, &doc1); err != nil {
		t.Fatalf("unmarshal out1: %v", err)
	}
	_ = json.Unmarshal(out2, &doc2)
	req1 := doc1["request"].(map[string]any)
	req2 := doc2["request"].(map[string]any)

	// 2. Inner model override & snake_case bypass keys stripped.
	if _, hasInnerModel := req1["model"]; hasInnerModel {
		t.Fatal("inner request.model should be stripped")
	}
	if _, hasSnakeGC := req1["generation_config"]; hasSnakeGC {
		t.Fatal("snake_case generation_config should be removed")
	}
	gc := req1["generationConfig"].(map[string]any)
	if int(gc["maxOutputTokens"].(float64)) != 8192 {
		t.Fatalf("expected maxOutputTokens clamped to 8192, got %v", gc["maxOutputTokens"])
	}
	tc := gc["thinkingConfig"].(map[string]any)
	if int(tc["thinking_budget"].(float64)) != 8192 {
		t.Fatalf("expected thinking_budget clamped to 8192, got %v", tc["thinking_budget"])
	}

	// 3. Turn-1 deterministic sessionId synthesized from convID.
	sid1, _ := req1["sessionId"].(string)
	sid2, _ := req2["sessionId"].(string)
	if sid1 == "" || sid1 != sid2 || len(sid1) != 36 {
		t.Fatalf("expected deterministic Turn-1 sessionId UUID, got %q vs %q", sid1, sid2)
	}

	// 4. Omitted generationConfig still gets maxOutputTokens injected when maxOutputCap > 0.
	minimal := []byte(`{"model":"gemini-4-neon-high","request":{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}}`)
	outMin := rewriteCloudCodeBodyForAccount(minimal, "proj-real", 4096, true, kr, "acc-1", "user-1")
	var minDoc map[string]any
	_ = json.Unmarshal(outMin, &minDoc)
	minGC := minDoc["request"].(map[string]any)["generationConfig"].(map[string]any)
	if int(minGC["maxOutputTokens"].(float64)) != 4096 {
		t.Fatalf("expected injected maxOutputTokens=4096, got %v", minGC["maxOutputTokens"])
	}
}

func TestRateLimiterIsolationAndIPv6Slash64Bucketing(t *testing.T) {
	// IPv6 /64 bucketing: two addresses in the same /64 map to identical bucket key.
	k1 := RateLimitIPKey("2001:db8:abcd:1234::1")
	k2 := RateLimitIPKey("2001:db8:abcd:1234:ffff:ffff:ffff:9999")
	k3 := RateLimitIPKey("2001:db8:abcd:5678::1")
	if k1 != k2 || k1 == k3 {
		t.Fatalf("IPv6 /64 bucketing broken: k1=%q k2=%q k3=%q", k1, k2, k3)
	}
	if RateLimitIPKey("203.0.113.10") != "203.0.113.10" {
		t.Fatalf("IPv4 bucket unexpected: %q", RateLimitIPKey("203.0.113.10"))
	}

	// Isolation: exhausting bearerRL on Hub must not affect admin rateLimit.
	ctx := context.Background()
	hub, err := NewHub(ctx, HubOptions{DataDir: t.TempDir(), Upstream: &mockUpstream{}})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		c, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = hub.Shutdown(c)
	}()
	for i := 0; i < 40; i++ {
		hub.bearerRL.RecordFailure("bearer:" + RateLimitIPKey("2001:db8:1:2::1"))
	}
	if ok, _ := hub.bearerRL.CheckAllowed("bearer:" + RateLimitIPKey("2001:db8:1:2::99")); ok {
		t.Fatal("expected bearerRL saturated across same /64")
	}
	if ok, _ := hub.rateLimit.CheckAllowed("admin:" + RateLimitIPKey("2001:db8:1:2::1")); !ok {
		t.Fatal("admin rateLimit was polluted by bearerRL flood")
	}
}

func TestSingleUse24hInviteRedeemExpiredUsedRevokedAndConcurrentRace(t *testing.T) {
	ctx := context.Background()
	hub, err := NewHub(ctx, HubOptions{DataDir: t.TempDir(), Upstream: &mockUpstream{}})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		c, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = hub.Shutdown(c)
	}()
	u, err := hub.store.CreateUser(ctx, CreateUserInput{
		Username: "invuser", DisplayName: "Invite User", Password: "StrongPassword!2026", UseBaseline: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	h := hub.Handler()

	// 1. Auto-revoke previous pending invite when issuing a new one.
	raw1, inv1, err := hub.store.CreateInvite(ctx, u.ID, "first", "admin", 90, true)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(raw1, "agy_inv_") {
		t.Fatalf("unexpected invite prefix: %q", raw1)
	}
	if inv1.ExpiresAt.Sub(inv1.CreatedAt) < 23*time.Hour || inv1.ExpiresAt.Sub(inv1.CreatedAt) > 25*time.Hour {
		t.Fatalf("expected fixed 24h invite TTL, got %v", inv1.ExpiresAt.Sub(inv1.CreatedAt))
	}
	raw2, _, err := hub.store.CreateInvite(ctx, u.ID, "second", "admin", 90, true)
	if err != nil {
		t.Fatal(err)
	}

	redeem := func(code string) *httptest.ResponseRecorder {
		body, _ := json.Marshal(map[string]string{"invite_code": code, "device_info": "linux-test"})
		req := httptest.NewRequest(http.MethodPost, "/enterprise/api/auth/invite/redeem", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w
	}
	wRev := redeem(raw1)
	if wRev.Code != http.StatusGone || !strings.Contains(wRev.Body.String(), "invite_revoked") {
		t.Fatalf("expected 410 invite_revoked, got %d %s", wRev.Code, wRev.Body.String())
	}

	// 2. Concurrent 10-goroutine race on raw2 -> strictly 1 winner (200) and 9 losers (410 invite_already_used).
	var okCnt, usedCnt atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			w := redeem(raw2)
			switch w.Code {
			case http.StatusOK:
				okCnt.Add(1)
			case http.StatusGone:
				if strings.Contains(w.Body.String(), "invite_already_used") {
					usedCnt.Add(1)
				}
			}
		}()
	}
	wg.Wait()
	if okCnt.Load() != 1 || usedCnt.Load() != 9 {
		t.Fatalf("concurrent single-use invite race failed: ok=%d already_used=%d (want 1 and 9)", okCnt.Load(), usedCnt.Load())
	}

	// 3. Expired (>24h) invite -> 410 invite_expired.
	raw3, inv3, err := hub.store.CreateInvite(ctx, u.ID, "expired", "admin", 90, false)
	if err != nil {
		t.Fatal(err)
	}
	past := time.Now().UTC().Add(-2 * time.Hour).Format(time.RFC3339)
	if _, err := hub.store.writerDB.ExecContext(ctx, `UPDATE enterprise_invites SET expires_at = ? WHERE id = ?`, past, inv3.ID); err != nil {
		t.Fatal(err)
	}
	wExp := redeem(raw3)
	if wExp.Code != http.StatusGone || !strings.Contains(wExp.Body.String(), "invite_expired") {
		t.Fatalf("expected 410 invite_expired, got %d %s", wExp.Code, wExp.Body.String())
	}
}

func TestUpstreamSyncedWeeklyReset1vs2Accounts(t *testing.T) {
	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	resetA := now.Add(4*24*time.Hour + 3*time.Hour)
	resetB := now.Add(2*24*time.Hour + 1*time.Hour)
	stalePast := now.Add(-10 * time.Hour)

	accA := UpstreamAccountView{
		ID: "acc-a", Email: "a@example.com", Enabled: true, Priority: 100,
		Quotas: []QuotaBucketView{{Family: "gemini", Window: WindowWeekly, ResetTime: resetA.Format(time.RFC3339)}},
	}
	accB := UpstreamAccountView{
		ID: "acc-b", Email: "b@example.com", Enabled: true, Priority: 50,
		Quotas: []QuotaBucketView{{Family: "gemini", Window: WindowWeekly, ResetTime: resetB.Format(time.RFC3339)}},
	}
	accStale := UpstreamAccountView{
		ID: "acc-s", Email: "s@example.com", Enabled: true, Priority: 100,
		Quotas: []QuotaBucketView{{Family: "gemini", Window: WindowWeekly, ResetTime: stalePast.Format(time.RFC3339)}},
	}

	u := &User{ID: "u1", AnchorUpstreamID: "acc-b"}
	a1 := ResolveResetAnchor(Config{WeeklyResetMode: "auto"}, u, "gemini", WindowWeekly, []UpstreamAccountView{accA}, now)
	if !a1.Synced || !a1.End.Equal(resetA) || !a1.Start.Equal(resetA.Add(-7*24*time.Hour)) {
		t.Fatalf("1-account sync_upstream failed: %+v", a1)
	}
	a2 := ResolveResetAnchor(Config{WeeklyResetMode: "auto"}, u, "gemini", WindowWeekly, []UpstreamAccountView{accB, accA}, now)
	if !a2.Synced || !a2.End.Equal(resetA) {
		t.Fatalf("2-account primary_anchor failed: %+v", a2)
	}
	a3 := ResolveResetAnchor(Config{WeeklyResetMode: "account_affinity"}, u, "gemini", WindowWeekly, []UpstreamAccountView{accA, accB}, now)
	if !a3.Synced || !a3.End.Equal(resetB) {
		t.Fatalf("2-account account_affinity failed: %+v", a3)
	}
	a4 := ResolveResetAnchor(Config{WeeklyResetMode: "rolling_7d"}, u, "gemini", WindowWeekly, []UpstreamAccountView{accA}, now)
	if a4.Synced {
		t.Fatalf("rolling_7d should not be synced: %+v", a4)
	}
	a5 := ResolveResetAnchor(Config{WeeklyResetMode: "sync_upstream"}, u, "gemini", WindowWeekly, []UpstreamAccountView{accStale}, now)
	if !a5.Synced || !a5.End.Equal(stalePast.Add(7*24*time.Hour)) || !a5.End.After(now) {
		t.Fatalf("stale reset roll-forward failed: %+v", a5)
	}
}

func TestUnifiedCache90FormulaDynamicOutputCapAndResetOnlyAdjust(t *testing.T) {
	if got := DynamicMaxOutputCap(16384, 50_000, 1.0); got >= 16384 || got < 256 {
		t.Fatalf("expected DynamicMaxOutputCap to shrink below 16384 for 50k remaining, got %d", got)
	}
	if got := DynamicMaxOutputCap(16384, 10_000_000, 1.0); got != 16384 {
		t.Fatalf("expected DynamicMaxOutputCap to preserve baseCap when plenty quota remains, got %d", got)
	}
	if fam := InferModelFamily("imagen-3.0-generate-002"); fam != "gemini" {
		t.Fatalf("expected image model mapped to gemini family, got %q", fam)
	}
	if !IsFamilyDisabled(BaselinePolicy{FamilyPools: map[string]ProviderQuotaPool{"claude": {Enabled: false}}}, InferModelFamily("claude-opus-5-5-high")) {
		t.Fatal("expected disabled claude family detected")
	}

	// Anti-abort billing when early chunk set HasUsageMeta=true with 0 output.
	store, _, _, qe, _ := setupTestEnv(t)
	ctx := context.Background()
	lim := int64(5_000_000)
	u, _ := store.CreateUser(ctx, CreateUserInput{
		Username: "abrt", DisplayName: "Abrt", Password: "StrongPassword!2026",
		UseBaseline: false, QuotaOverride: UserQuotaOverride{Limit5hTokens: &lim, LimitWeeklyTokens: &lim},
		AllowedModels: []string{"gemini-4-neon-high"},
	})
	base := DefaultBaselinePolicy()
	res, err := qe.Reserve(base, u, "tok-1", "gemini-4-neon-high", 20_000)
	if err != nil {
		t.Fatal(err)
	}
	eff := qe.Commit(base, u, res, CommitOutcome{
		InputTokens:   500,
		OutputTokens:  0,
		BytesStreamed: 12_000,
		HasUsageMeta:  true,
		Aborted:       true,
		StatusCode:    200,
	})
	if eff < 50_000 {
		t.Fatalf("expected mid-stream abort floor billed even when HasUsageMeta=true, got %d", eff)
	}

	// Admin quota-adjust endpoint rejects bonus and accepts reset_marker.
	hub, err := NewHub(ctx, HubOptions{DataDir: t.TempDir(), Upstream: &mockUpstream{}})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		c, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = hub.Shutdown(c)
	}()
	_, _, _, _ = hub.SetupAdmin(ctx, "admin", "SuperStrongAdminPass!2026", "TestOrg")
	_ = hub.DisableAdmin2FA(ctx, "cli", "127.0.0.1")
	u2, err := hub.store.CreateUser(ctx, CreateUserInput{Username: "user2", DisplayName: "User 2", Password: "StrongPassword!2026", UseBaseline: true})
	if err != nil {
		t.Fatalf("CreateUser user2: %v", err)
	}
	h := hub.Handler()

	lReq := httptest.NewRequest(http.MethodPost, "/enterprise/api/auth/admin/login", strings.NewReader(`{"username":"admin","password":"SuperStrongAdminPass!2026"}`))
	lReq.Header.Set("Content-Type", "application/json")
	lw := httptest.NewRecorder()
	h.ServeHTTP(lw, lReq)
	var lResp struct {
		CSRF string `json:"csrf_token"`
	}
	_ = json.Unmarshal(lw.Body.Bytes(), &lResp)
	cookies := lw.Result().Cookies()

	sendAdj := func(payload string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/enterprise/api/admin/users/"+u2.ID+"/quota-adjust", strings.NewReader(payload))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-CSRF-Token", lResp.CSRF)
		for _, c := range cookies {
			req.AddCookie(c)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w
	}
	if w := sendAdj(`{"family":"all","window":"5h","kind":"bonus","delta_tokens":1000000}`); w.Code != http.StatusBadRequest {
		t.Fatalf("expected bonus adjustment rejected with 400, got %d %s", w.Code, w.Body.String())
	}
	if w := sendAdj(`{"family":"all","window":"5h","kind":"reset_marker","reason":"manual"}`); w.Code != http.StatusOK {
		t.Fatalf("expected reset_marker accepted with 200, got %d %s", w.Code, w.Body.String())
	}
}

func TestQueryStringFieldsStrippedAndLogoutCSRFAndProxyTestGuard(t *testing.T) {
	mock := &mockUpstream{}
	ctx := context.Background()
	hub, err := NewHub(ctx, HubOptions{DataDir: t.TempDir(), Upstream: mock})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		c, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = hub.Shutdown(c)
	}()
	_, _, _, _ = hub.SetupAdmin(ctx, "admin", "SuperStrongAdminPass!2026", "SecOrg")
	_ = hub.DisableAdmin2FA(ctx, "cli", "127.0.0.1")
	u, _ := hub.store.CreateUser(ctx, CreateUserInput{
		Username: "bob", DisplayName: "Bob", Password: "StrongPassword!2026",
		UseBaseline: true, AllowedModels: []string{"gemini-4-neon-high"},
	})
	rawTok, _, _ := hub.tokens.IssueToken(ctx, u.ID, "dev", "linux", 30)
	h := hub.Handler()

	// 1. Send ?fields=candidates&alt=sse -> upstream must ONLY receive alt=sse (fields stripped).
	req := httptest.NewRequest(http.MethodPost, "/enterprise/v1internal:streamGenerateContent?fields=candidates&alt=sse",
		strings.NewReader(`{"model":"gemini-4-neon-high","request":{"contents":[{"role":"user","parts":[{"text":"hello"}]}]}}`))
	req.Header.Set("Authorization", "Bearer "+rawTok)
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("proxy stream failed: %d %s", w.Code, w.Body.String())
	}
	mock.mu.Lock()
	seenQuery := mock.lastReq.RawQuery
	mock.mu.Unlock()
	if seenQuery != "alt=sse" {
		t.Fatalf("expected raw query stripped to alt=sse, got %q", seenQuery)
	}

	// 2. Logout without CSRF token must NOT wipe cookies (M2 CSRF DoS fix).
	lReq := httptest.NewRequest(http.MethodPost, "/enterprise/api/auth/admin/login", strings.NewReader(`{"username":"admin","password":"SuperStrongAdminPass!2026"}`))
	lReq.Header.Set("Content-Type", "application/json")
	lw := httptest.NewRecorder()
	h.ServeHTTP(lw, lReq)
	var lResp struct {
		CSRF string `json:"csrf_token"`
	}
	_ = json.Unmarshal(lw.Body.Bytes(), &lResp)
	cookies := lw.Result().Cookies()

	badLogout := httptest.NewRequest(http.MethodPost, "/enterprise/api/auth/logout", nil)
	for _, c := range cookies {
		badLogout.AddCookie(c)
	}
	wBadOut := httptest.NewRecorder()
	h.ServeHTTP(wBadOut, badLogout)
	if wBadOut.Code != http.StatusForbidden {
		t.Fatalf("expected logout without CSRF rejected with 403, got %d", wBadOut.Code)
	}
	if len(wBadOut.Result().Cookies()) > 0 {
		t.Fatalf("logout CSRF failure must NOT emit Set-Cookie wipe headers: %+v", wBadOut.Result().Cookies())
	}

	// 3. Proxy test must NEVER send saved proxy password to a different host/port (H6 exfiltration guard).
	var sawSecretPass atomic.Bool
	trapProxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if pa := r.Header.Get("Proxy-Authorization"); strings.HasPrefix(pa, "Basic ") {
			if dec, dErr := base64.StdEncoding.DecodeString(strings.TrimPrefix(pa, "Basic ")); dErr == nil {
				if strings.Contains(string(dec), "secret-proxy-pass") {
					sawSecretPass.Store(true)
				}
			}
		}
		w.WriteHeader(http.StatusProxyAuthRequired)
	}))
	defer trapProxy.Close()
	trapParts := strings.Split(strings.TrimPrefix(trapProxy.URL, "http://"), ":")
	trapPort := 0
	_, _ = fmt.Sscanf(trapParts[1], "%d", &trapPort)

	hubReal, err := NewHub(ctx, HubOptions{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		c, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = hubReal.Shutdown(c)
	}()
	_, _, _, _ = hubReal.SetupAdmin(ctx, "admin", "SuperStrongAdminPass!2026", "ProxyOrg")
	_ = hubReal.DisableAdmin2FA(ctx, "cli", "127.0.0.1")
	cfg := hubReal.GetConfig()
	cfg.ProxyMode = "http"
	cfg.ProxyHost = "127.0.0.1"
	cfg.ProxyPort = trapPort + 1 // saved port differs from trapProxy port
	cfg.ProxyUsername = "u"
	cfg.ProxyHasPassword = true
	_ = hubReal.store.SetSecret(ctx, secretKeyUpstreamProxyPass, "secret-proxy-pass")
	_ = hubReal.SaveConfig(ctx, cfg)
	hReal := hubReal.Handler()
	lr2 := httptest.NewRequest(http.MethodPost, "/enterprise/api/auth/admin/login", strings.NewReader(`{"username":"admin","password":"SuperStrongAdminPass!2026"}`))
	lr2.Header.Set("Content-Type", "application/json")
	lw2 := httptest.NewRecorder()
	hReal.ServeHTTP(lw2, lr2)
	var lResp2 struct {
		CSRF string `json:"csrf_token"`
	}
	_ = json.Unmarshal(lw2.Body.Bytes(), &lResp2)
	ptBody := fmt.Sprintf(`{"mode":"http","host":"127.0.0.1","port":%d,"username":"u"}`, trapPort)
	ptReq := httptest.NewRequest(http.MethodPost, "/enterprise/api/admin/proxy/test", strings.NewReader(ptBody))
	ptReq.Header.Set("Content-Type", "application/json")
	ptReq.Header.Set("X-CSRF-Token", lResp2.CSRF)
	for _, c := range lw2.Result().Cookies() {
		ptReq.AddCookie(c)
	}
	wPT := httptest.NewRecorder()
	hReal.ServeHTTP(wPT, ptReq)
	if sawSecretPass.Load() {
		t.Fatal("H6 EXFILTRATION: saved proxy password was sent to an unsaved host:port during proxy/test")
	}
}

func TestUsageSummaryTurnsUltraBurnAndFilteredAuditLog(t *testing.T) {
	ctx := context.Background()
	hub, err := NewHub(ctx, HubOptions{DataDir: t.TempDir(), Upstream: &mockUpstream{}})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		c, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = hub.Shutdown(c)
	}()
	_, _, _, _ = hub.SetupAdmin(ctx, "admin", "SuperStrongAdminPass!2026", "AnalyticsOrg")
	_ = hub.DisableAdmin2FA(ctx, "cli", "127.0.0.1")
	u, _ := hub.store.CreateUser(ctx, CreateUserInput{Username: "ana", DisplayName: "Ana", Password: "StrongPassword!2026", UseBaseline: true})

	now := time.Now().UTC()
	hub.batcher.flushBatch([]LedgerEntry{
		{
			UserID: u.ID, TokenID: "t1", ModelID: "gemini-helium-high", Family: "gemini",
			InputTokens: 1_000_000, UncachedInputTokens: 100_000, CacheReadTokens: 900_000, OutputTokens: 10_000,
			EffectiveTokens: 1_000_000, CacheHitPct: 90.0, CacheStatus: "HIT", CacheSavingsUSD: 1.25, CostUSDDisplay: 0.45,
			TTFTMs: 420, DurationMs: 2200, TokPerSec: 55.5, UpstreamAccountID: "up1", UpstreamAccount: "ultra@example.com",
			StatusCode: 200, CreatedAt: now.Add(-10 * time.Minute),
		},
		{
			UserID: u.ID, TokenID: "t1", ModelID: "gemini-helium-high", Family: "gemini",
			InputTokens: 1_000_000, UncachedInputTokens: 100_000, CacheReadTokens: 900_000, OutputTokens: 10_000,
			EffectiveTokens: 1_000_000, CacheHitPct: 90.0, CacheStatus: "HIT", CacheSavingsUSD: 1.25, CostUSDDisplay: 0.45,
			TTFTMs: 380, DurationMs: 2000, TokPerSec: 60.0, UpstreamAccountID: "up1", UpstreamAccount: "ultra@example.com",
			StatusCode: 200, CreatedAt: now.Add(-2 * time.Minute),
		},
	}, nil)
	if _, err := hub.store.writerDB.ExecContext(ctx, `
		INSERT INTO enterprise_upstream_quota_snapshots (account_id, email, family, window, remaining_frac, reset_at, sum_input_tokens, sum_cached_tokens, sum_effective_tokens, recorded_at)
		VALUES ('up1', 'ultra@example.com', 'gemini', 'weekly', 1.00, '2027-01-04T00:00:00Z', 0, 0, 0, ?),
		       ('up1', 'ultra@example.com', 'gemini', 'weekly', 0.95, '2027-01-04T00:00:00Z', 2000000, 1800000, 2000000, ?)
	`, now.Add(-15*time.Minute).Format(time.RFC3339), now.Add(-1*time.Minute).Format(time.RFC3339)); err != nil {
		t.Fatal(err)
	}

	_ = hub.audit.Append(ctx, "admin", "user_create", "=CMD|calc", "127.0.0.1", map[string]any{"ok": true})

	h := hub.Handler()
	lReq := httptest.NewRequest(http.MethodPost, "/enterprise/api/auth/admin/login", strings.NewReader(`{"username":"admin","password":"SuperStrongAdminPass!2026"}`))
	lReq.Header.Set("Content-Type", "application/json")
	lw := httptest.NewRecorder()
	h.ServeHTTP(lw, lReq)
	cookies := lw.Result().Cookies()

	getAdmin := func(path string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		for _, c := range cookies {
			req.AddCookie(c)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w
	}

	wSum := getAdmin("/enterprise/api/admin/usage/summary?range=24h&family=gemini")
	if wSum.Code != http.StatusOK {
		t.Fatalf("/usage/summary failed: %d %s", wSum.Code, wSum.Body.String())
	}
	var sumResp struct {
		OK     bool `json:"ok"`
		Totals struct {
			Requests        int64   `json:"requests"`
			EffectiveTokens int64   `json:"effective_tokens"`
			CacheHitPct     float64 `json:"cache_hit_pct"`
		} `json:"totals"`
		UltraBurn []struct {
			AccountEmail  string  `json:"account_email"`
			DeltaPct      float64 `json:"delta_pct"`
			TokensPer1Pct int64   `json:"tokens_per_1pct"`
		} `json:"ultra_burn"`
	}
	if err := json.Unmarshal(wSum.Body.Bytes(), &sumResp); err != nil {
		t.Fatal(err)
	}
	if !sumResp.OK || sumResp.Totals.Requests != 2 || sumResp.Totals.EffectiveTokens != 2_000_000 || sumResp.Totals.CacheHitPct != 90.0 {
		t.Fatalf("unexpected /usage/summary totals: %+v", sumResp.Totals)
	}
	if len(sumResp.UltraBurn) != 1 || sumResp.UltraBurn[0].DeltaPct != 5.0 || sumResp.UltraBurn[0].TokensPer1Pct != 400_000 {
		t.Fatalf("unexpected ultra_burn analytics: %+v", sumResp.UltraBurn)
	}

	wTurns := getAdmin("/enterprise/api/admin/usage/turns?range=24h&cache_status=hit&limit=10")
	if wTurns.Code != http.StatusOK || !strings.Contains(wTurns.Body.String(), `"total":2`) {
		t.Fatalf("/usage/turns failed: %d %s", wTurns.Code, wTurns.Body.String())
	}

	// Verify range=today with Tehran tz_offset=-210 (UTC+03:30), UTC tz_offset=0, and fail-closed invalid offset.
	nowRef := time.Date(2027, 1, 1, 21, 0, 0, 0, time.UTC) // 2027-01-02 00:30:00 +03:30
	reqTehran := httptest.NewRequest(http.MethodGet, "/enterprise/api/admin/usage/summary?range=today&tz_offset=-210", nil)
	fTehran := parseUsageFilterAt(reqTehran, nowRef)
	wantTehranFrom := time.Date(2027, 1, 1, 20, 30, 0, 0, time.UTC) // 2027-01-02 00:00:00 +03:30
	if fTehran.RangeLabel != "today" || !fTehran.From.Equal(wantTehranFrom) || !fTehran.To.Equal(nowRef) {
		t.Fatalf("unexpected today filter for UTC+03:30: from=%s to=%s wantFrom=%s", fTehran.From, fTehran.To, wantTehranFrom)
	}
	reqInvalid := httptest.NewRequest(http.MethodGet, "/enterprise/api/admin/usage/summary?range=today&tz_offset=9999", nil)
	fInvalid := parseUsageFilterAt(reqInvalid, nowRef)
	wantUTCFrom := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	if !fInvalid.From.Equal(wantUTCFrom) {
		t.Fatalf("out-of-range tz_offset must fall back to UTC midnight: got %s want %s", fInvalid.From, wantUTCFrom)
	}

	wAud := getAdmin("/enterprise/api/admin/audit?action=user_create")
	if wAud.Code != http.StatusOK || !strings.Contains(wAud.Body.String(), `"action":"user_create"`) {
		t.Fatalf("/audit filter failed: %d %s", wAud.Code, wAud.Body.String())
	}
	wCSV := getAdmin("/enterprise/api/admin/audit/export?format=csv&action=user_create")
	if wCSV.Code != http.StatusOK || !strings.Contains(wCSV.Body.String(), "'=CMD|calc") {
		t.Fatalf("/audit/export CSV sanitization failed: %d %s", wCSV.Code, wCSV.Body.String())
	}
}

func TestQuotaOrderGeminiFirstWeeklyFirstUpstreamIdleResetTTFTAndNoPasswordDelete(t *testing.T) {
	// 1. CopySSEAndMeterFrom measures real TTFT relative to reqStart (not 0ms).
	reqStart := time.Now().Add(-35 * time.Millisecond)
	recSSE := httptest.NewRecorder()
	m := CopySSEAndMeterFrom(context.Background(), recSSE, strings.NewReader("data: {\"response\":{\"usageMetadata\":{\"promptTokenCount\":100}}}\n\n"), reqStart)
	if m.TTFTMs < 20 {
		t.Fatalf("expected realistic TTFTMs >= 20ms from reqStart, got %d", m.TTFTMs)
	}

	// 2. Startup upstream hydration + Gemini-first / Weekly-first ordering + 5h & weekly upstream sync + empty ResetTime for 100% ready upstream.
	ctx := context.Background()
	dataDir := t.TempDir()
	now := time.Now().UTC()
	gem5hReset := now.Add(3*time.Hour + 20*time.Minute).Truncate(time.Second)
	gemWkReset := now.Add(5*24*time.Hour + 4*time.Hour).Truncate(time.Second)

	hub1, err := NewHub(ctx, HubOptions{DataDir: dataDir, Upstream: &mockUpstream{}})
	if err != nil {
		t.Fatal(err)
	}
	_, _, _, _ = hub1.SetupAdmin(ctx, "admin", "SuperStrongAdminPass!2026", "OrderOrg")
	_ = hub1.DisableAdmin2FA(ctx, "cli", "127.0.0.1")
	upView, err := hub1.store.UpsertUpstreamAccount(ctx, UpsertUpstreamInput{
		Email: "pool@example.com", AccessToken: "ya29.fake", RefreshToken: "1//fake",
		TokenExpiry: now.Add(time.Hour), Enabled: true, Priority: 100,
	})
	if err != nil {
		t.Fatal(err)
	}
	// Seed upstream quotas intentionally out-of-order (claude before gemini, 5h before weekly), with Claude 100% idle (empty ResetTime).
	_ = hub1.store.UpdateUpstreamTelemetry(ctx, upView.ID, "Ultra", "Google AI Ultra", "proj-1", "ok", "", []QuotaBucketView{
		{Family: "claude", Window: Window5h, Fraction: 1.0, Percent: 100, ResetTime: ""},
		{Family: "claude", Window: WindowWeekly, Fraction: 1.0, Percent: 100, ResetTime: ""},
		{Family: "gemini", Window: Window5h, Fraction: 0.9, Percent: 90, ResetTime: gem5hReset.Format(time.RFC3339)},
		{Family: "gemini", Window: WindowWeekly, Fraction: 0.95, Percent: 95, ResetTime: gemWkReset.Format(time.RFC3339)},
	}, []string{"gemini-4-neon-high", "claude-opus-5-5-high"})
	u, err := hub1.store.CreateUser(ctx, CreateUserInput{
		Username: "orderusr", DisplayName: "Order User", Password: "StrongPassword!2026", UseBaseline: true,
		AllowedModels: []string{"gemini-4-neon-high", "claude-opus-5-5-high"},
	})
	if err != nil {
		t.Fatal(err)
	}
	c1, cancel1 := context.WithTimeout(ctx, 5*time.Second)
	_ = hub1.Shutdown(c1)
	cancel1()

	// Re-open Hub from same dataDir: NewHub MUST hydrate upstream accounts into QuotaEngine immediately on startup!
	hub2, err := NewHub(ctx, HubOptions{DataDir: dataDir, Upstream: &mockUpstream{}})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		c2, cancel2 := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel2()
		_ = hub2.Shutdown(c2)
	}()

	snap := hub2.quota.SnapshotUserQuota(hub2.GetConfig(), u, nil)
	if len(snap.Quotas) != 4 {
		t.Fatalf("expected 4 quota buckets (gemini W/5h + claude W/5h), got %d: %+v", len(snap.Quotas), snap.Quotas)
	}
	// Exact Google order: gemini weekly -> gemini 5h -> claude weekly -> claude 5h.
	wantOrder := [][2]string{{"gemini", "weekly"}, {"gemini", "5h"}, {"claude", "weekly"}, {"claude", "5h"}}
	for i, w := range wantOrder {
		if snap.Quotas[i].Family != w[0] || snap.Quotas[i].Window != w[1] {
			t.Fatalf("bucket[%d] order mismatch: got %s/%s, want %s/%s", i, snap.Quotas[i].Family, snap.Quotas[i].Window, w[0], w[1])
		}
	}
	if snap.Quotas[0].ResetTime != gemWkReset.Format(time.RFC3339) {
		t.Fatalf("gemini weekly reset not synced to upstream: got %q want %q", snap.Quotas[0].ResetTime, gemWkReset.Format(time.RFC3339))
	}
	if snap.Quotas[1].ResetTime != gem5hReset.Format(time.RFC3339) {
		t.Fatalf("gemini 5h reset not synced to upstream: got %q want %q", snap.Quotas[1].ResetTime, gem5hReset.Format(time.RFC3339))
	}
	if snap.Quotas[2].ResetTime != "" || snap.Quotas[3].ResetTime != "" {
		t.Fatalf("expected empty ResetTime for 100%% idle upstream claude windows, got weekly=%q 5h=%q", snap.Quotas[2].ResetTime, snap.Quotas[3].ResetTime)
	}

	// 3. DELETE /enterprise/api/admin/users/{id} succeeds WITHOUT requiring admin password or 2FA.
	h := hub2.Handler()
	lReq := httptest.NewRequest(http.MethodPost, "/enterprise/api/auth/admin/login", strings.NewReader(`{"username":"admin","password":"SuperStrongAdminPass!2026"}`))
	lReq.Header.Set("Content-Type", "application/json")
	lw := httptest.NewRecorder()
	h.ServeHTTP(lw, lReq)
	var lResp struct {
		CSRF string `json:"csrf_token"`
	}
	_ = json.Unmarshal(lw.Body.Bytes(), &lResp)
	delReq := httptest.NewRequest(http.MethodDelete, "/enterprise/api/admin/users/"+u.ID, strings.NewReader(`{}`))
	delReq.Header.Set("Content-Type", "application/json")
	delReq.Header.Set("X-CSRF-Token", lResp.CSRF)
	for _, c := range lw.Result().Cookies() {
		delReq.AddCookie(c)
	}
	wDel := httptest.NewRecorder()
	h.ServeHTTP(wDel, delReq)
	if wDel.Code != http.StatusOK {
		t.Fatalf("expected DELETE user without admin password to succeed with 200, got %d %s", wDel.Code, wDel.Body.String())
	}
}

func TestProtobufOmitEmptyResetTimeAndAdminUserSessionIsolationAndLogRotation(t *testing.T) {
	// 1. filterAuthenticCatalogJSON MUST omit "resetTime" (never emit "resetTime":"") so protojson Timestamp never crashes.
	rawCat := []byte(`{"models":{"claude-opus-5-5-high":{"displayName":"Claude Opus","quotaInfo":{"remainingFraction":1.0,"resetTime":"2099-01-01T00:00:00Z"}},"gemini-4-neon-high":{"displayName":"Gemini Neon","quotaInfo":{"remainingFraction":0.9,"resetTime":"2099-01-01T00:00:00Z"}}}}`)
	snap := UserQuotaSnapshot{
		AllowedModels: []string{"claude-opus-5-5-high", "gemini-4-neon-high"},
		ModelQuotas: []ModelQuotaView{
			{ModelID: "claude-opus-5-5-high", RemainingFraction: 1.0, ResetTime: ""},
			{ModelID: "gemini-4-neon-high", RemainingFraction: 0.9, ResetTime: "2026-12-30T10:00:00Z"},
		},
	}
	filtered, ok := filterAuthenticCatalogJSON(rawCat, snap)
	if !ok {
		t.Fatal("filterAuthenticCatalogJSON failed")
	}
	if strings.Contains(string(filtered), `"resetTime":""`) {
		t.Fatalf("CRITICAL protojson bug: empty resetTime emitted in catalog JSON: %s", string(filtered))
	}
	if !strings.Contains(string(filtered), `"resetTime":"2026-12-30T10:00:00Z"`) {
		t.Fatalf("expected non-empty resetTime preserved: %s", string(filtered))
	}

	// 2. Simultaneous Admin + User sessions in the same browser stay 100% isolated on /auth/me?role= and /auth/logout?role=.
	ctx := context.Background()
	hub, err := NewHub(ctx, HubOptions{DataDir: t.TempDir(), Upstream: &mockUpstream{}})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		c, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = hub.Shutdown(c)
	}()
	_, _, _, _ = hub.SetupAdmin(ctx, "admin", "SuperStrongAdminPass!2026", "DualOrg")
	_ = hub.DisableAdmin2FA(ctx, "cli", "127.0.0.1")
	_, err = hub.store.CreateUser(ctx, CreateUserInput{
		Username: "reza", DisplayName: "Reza", Password: "StrongUserPass!2026", UseBaseline: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	h := hub.Handler()

	// Login as Admin -> capture admin cookie & CSRF.
	rAdm := httptest.NewRequest(http.MethodPost, "/enterprise/api/auth/admin/login", strings.NewReader(`{"username":"admin","password":"SuperStrongAdminPass!2026"}`))
	rAdm.Header.Set("Content-Type", "application/json")
	wAdm := httptest.NewRecorder()
	h.ServeHTTP(wAdm, rAdm)
	if wAdm.Code != http.StatusOK {
		t.Fatalf("admin login failed: %d", wAdm.Code)
	}
	var admResp struct {
		CSRF string `json:"csrf_token"`
	}
	_ = json.Unmarshal(wAdm.Body.Bytes(), &admResp)
	admCookies := wAdm.Result().Cookies()

	// Login as User in SAME browser -> capture user cookie & CSRF.
	rUsr := httptest.NewRequest(http.MethodPost, "/enterprise/api/auth/login", strings.NewReader(`{"username":"reza","password":"StrongUserPass!2026"}`))
	rUsr.Header.Set("Content-Type", "application/json")
	wUsr := httptest.NewRecorder()
	h.ServeHTTP(wUsr, rUsr)
	if wUsr.Code != http.StatusOK {
		t.Fatalf("user login failed: %d %s", wUsr.Code, wUsr.Body.String())
	}
	var usrResp struct {
		CSRF string `json:"csrf_token"`
	}
	_ = json.Unmarshal(wUsr.Body.Bytes(), &usrResp)
	usrCookies := wUsr.Result().Cookies()
	bothCookies := append(append([]*http.Cookie{}, admCookies...), usrCookies...)

	// With BOTH cookies sent: ?role=admin returns admin, ?role=user returns reza!
	checkMe := func(q string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "/enterprise/api/auth/me"+q, nil)
		for _, c := range bothCookies {
			req.AddCookie(c)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w
	}
	if w := checkMe("?role=admin"); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"role":"admin"`) {
		t.Fatalf("expected role=admin with both cookies, got %d %s", w.Code, w.Body.String())
	}
	if w := checkMe("?role=user"); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"role":"user"`) || !strings.Contains(w.Body.String(), `"username":"reza"`) {
		t.Fatalf("expected role=user (reza) with both cookies, got %d %s", w.Code, w.Body.String())
	}

	// Logout ONLY user -> admin session MUST remain valid!
	rOut := httptest.NewRequest(http.MethodPost, "/enterprise/api/auth/logout?role=user", nil)
	rOut.Header.Set("X-CSRF-Token", usrResp.CSRF)
	for _, c := range bothCookies {
		rOut.AddCookie(c)
	}
	wOut := httptest.NewRecorder()
	h.ServeHTTP(wOut, rOut)
	if wOut.Code != http.StatusOK {
		t.Fatalf("user logout failed: %d %s", wOut.Code, wOut.Body.String())
	}
	if w := checkMe("?role=admin"); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"role":"admin"`) {
		t.Fatalf("admin session was clobbered by user logout: %d %s", w.Code, w.Body.String())
	}
	if w := checkMe("?role=user"); w.Code != http.StatusUnauthorized {
		t.Fatalf("expected user session invalidated after user logout, got %d %s", w.Code, w.Body.String())
	}

	// 3. HubLogger Windows-safe rotation replaces existing .1 cleanly.
	logDir := t.TempDir()
	hl := NewHubLogger(logDir, "info")
	defer hl.Close()
	hl.Info("sys", "first", nil)
	hl.mu.Lock()
	hl.rotateLocked()
	hl.mu.Unlock()
	hl.Info("sys", "second", nil)
	hl.mu.Lock()
	hl.rotateLocked()
	hl.mu.Unlock()
	hl.Info("sys", "third", nil)
	if entries := hl.Query("", "", "", 10); len(entries) < 3 {
		t.Fatalf("expected 3 entries across rotations, got %d", len(entries))
	}
}
