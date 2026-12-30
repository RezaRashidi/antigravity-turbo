package enterprise

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/RezaRashidi/antigravity-suite-manager/internal/redact"
)

type mockUpstream struct {
	mu           sync.Mutex
	lastReq      UpstreamForwardRequest
	affinityKeys map[string]string
	fail403Raw   string
	blockStream  chan struct{}
	streamCtxErr chan error
}

func (m *mockUpstream) ForwardCloudCode(ctx context.Context, req UpstreamForwardRequest) (*UpstreamForwardResult, error) {
	m.mu.Lock()
	m.lastReq = req
	if m.affinityKeys == nil {
		m.affinityKeys = map[string]string{}
	}
	m.affinityKeys[req.CacheAffinityKey] = req.ModelID
	failRaw := m.fail403Raw
	blockCh := m.blockStream
	ctxErrCh := m.streamCtxErr
	m.mu.Unlock()

	if failRaw != "" {
		return &UpstreamForwardResult{
			StatusCode:      http.StatusForbidden,
			ContentType:     "application/json",
			UpstreamAccount: "ultra-secret@example.com",
			Body:            io.NopCloser(strings.NewReader(failRaw)),
		}, nil
	}
	if blockCh != nil {
		pr, pw := io.Pipe()
		go func() {
			defer pw.Close()
			_, _ = pw.Write([]byte("data: {\"response\":{\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"hello\"}]}}]}}\n\n"))
			select {
			case <-ctx.Done():
				if ctxErrCh != nil {
					ctxErrCh <- ctx.Err()
				}
			case <-blockCh:
			}
		}()
		return &UpstreamForwardResult{
			StatusCode:      http.StatusOK,
			ContentType:     "text/event-stream",
			UpstreamAccount: "ultra-secret@example.com",
			Body:            pr,
		}, nil
	}
	sse := "data: {\"response\":{\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"ok\"}]}}],\"usageMetadata\":{\"promptTokenCount\":50000,\"cachedContentTokenCount\":10000,\"candidatesTokenCount\":2000,\"thoughtsTokenCount\":500}}}\n\n"
	return &UpstreamForwardResult{
		StatusCode:      http.StatusOK,
		ContentType:     "text/event-stream",
		UpstreamAccount: "ultra-secret@example.com",
		Body:            io.NopCloser(strings.NewReader(sse)),
	}, nil
}

func (m *mockUpstream) ListUpstreamModels(_ context.Context, _ []string) ([]UpstreamModelMeta, error) {
	return []UpstreamModelMeta{
		{ID: "gemini-4-hydrogen-high", DisplayName: "Gemini 4 Hydrogen High", Family: "gemini"},
		{ID: "claude-opus-5-5-high", DisplayName: "Claude Opus 5.5 High", Family: "claude"},
	}, nil
}

func (m *mockUpstream) UpstreamQuotaStates(_ context.Context, _ []string) (map[string]UpstreamQuotaState, error) {
	return map[string]UpstreamQuotaState{
		"gemini": {Family: "gemini", Remaining5hFrac: 0.9, RemainingWeekFrac: 0.85, ResetWeekAt: time.Now().UTC().Add(48 * time.Hour), HealthyAccounts: 1, TotalAccounts: 1},
		"claude": {Family: "claude", Remaining5hFrac: 0.9, RemainingWeekFrac: 0.85, ResetWeekAt: time.Now().UTC().Add(48 * time.Hour), HealthyAccounts: 1, TotalAccounts: 1},
	}, nil
}

func (m *mockUpstream) SelectProjectForUpstream(_ context.Context, _ []string) string {
	return "real-ultra-project-999"
}

func (m *mockUpstream) EstimateDisplayCostUSD(_ string, inTok, _, outTok, _ int64) float64 {
	return float64(inTok)/1e6*1.0 + float64(outTok)/1e6*5.0
}

func setupTestHub(t *testing.T, up UpstreamProvider) (*Hub, string) {
	t.Helper()
	dir := t.TempDir()
	hub, err := NewHub(context.Background(), HubOptions{
		DataDir:  dir,
		DBPath:   filepath.Join(dir, "enterprise.db"),
		KeyPath:  filepath.Join(dir, "enterprise.key"),
		Upstream: up,
	})
	if err != nil {
		t.Fatalf("NewHub: %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = hub.Shutdown(ctx)
	})
	sec, _, _, err := hub.SetupAdmin(context.Background(), "admin", "SuperStrongAdminPass!2026", "Acme Corp")
	if err != nil {
		t.Fatalf("SetupAdmin: %v", err)
	}
	return hub, sec
}

func TestEndToEndMultiUserCloudCodeAndQuotaSync(t *testing.T) {
	up := &mockUpstream{}
	hub, _ := setupTestHub(t, up)
	ctx := context.Background()

	limAlice5h := int64(300_000)
	limAliceW := int64(1_000_000)
	alice, err := hub.Store().CreateUser(ctx, CreateUserInput{
		Username: "alice", DisplayName: "Alice", Password: "AlicePassword!2026",
		UseBaseline:   false,
		QuotaOverride: UserQuotaOverride{Limit5hTokens: &limAlice5h, LimitWeeklyTokens: &limAliceW},
		AllowedModels: []string{"gemini-4-hydrogen-high", "claude-opus-5-5-high"},
		ModelQuotas: map[string]ModelQuotaRule{
			"claude-opus-5-5-high": {Limit5hTokens: 60_000, LimitWeeklyTokens: 120_000, Multiplier: 1.0},
		},
	})
	if err != nil {
		t.Fatalf("create alice: %v", err)
	}
	limBob5h := int64(500_000)
	limBobW := int64(2_000_000)
	bob, err := hub.Store().CreateUser(ctx, CreateUserInput{
		Username: "bob", DisplayName: "Bob", Password: "BobPassword!2026",
		UseBaseline:   false,
		QuotaOverride: UserQuotaOverride{Limit5hTokens: &limBob5h, LimitWeeklyTokens: &limBobW},
		AllowedModels: []string{"gemini-4-hydrogen-high"},
	})
	if err != nil {
		t.Fatalf("create bob: %v", err)
	}

	tokAlice, _, err := hub.Tokens().IssueToken(ctx, alice.ID, "a", "linux", 90)
	if err != nil {
		t.Fatal(err)
	}
	tokBob, _, err := hub.Tokens().IssueToken(ctx, bob.ID, "b", "linux", 90)
	if err != nil {
		t.Fatal(err)
	}

	h := hub.Handler()

	// 1. Bob's fetchAvailableModels MUST omit claude-opus-5-5-high completely.
	req := httptest.NewRequest(http.MethodPost, "/enterprise/v1internal:fetchAvailableModels", strings.NewReader(`{}`))
	req.Header.Set("Authorization", "Bearer "+tokBob)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("bob models HTTP %d: %s", w.Code, w.Body.String())
	}
	if strings.Contains(w.Body.String(), "claude-opus-5-5-high") || !strings.Contains(w.Body.String(), "gemini-4-hydrogen-high") {
		t.Fatalf("bob model ACL leaked or missing: %s", w.Body.String())
	}

	// 2. Bob attempting claude-opus-5-5-high MUST get HTTP 403 MODEL_NOT_ALLOWED.
	req2 := httptest.NewRequest(http.MethodPost, "/enterprise/v1internal:streamGenerateContent?alt=sse", strings.NewReader(`{"model":"claude-opus-5-5-high","project":"attacker-proj","request":{"contents":[]}}`))
	req2.Header.Set("Authorization", "Bearer "+tokBob)
	w2 := httptest.NewRecorder()
	h.ServeHTTP(w2, req2)
	if w2.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for bob Opus call, got %d: %s", w2.Code, w2.Body.String())
	}

	// 3. Alice calls claude-opus-5-5-high -> succeeds (eff = 40k + 1k + 12.5k = 53.5k), project overwritten to real-ultra-project-999!
	req3 := httptest.NewRequest(http.MethodPost, "/enterprise/v1internal:streamGenerateContent?alt=sse", strings.NewReader(`{"model":"claude-opus-5-5-high","project":"attacker-proj","cascadeId":"same-chat","request":{"contents":[]}}`))
	req3.Header.Set("Authorization", "Bearer "+tokAlice)
	w3 := httptest.NewRecorder()
	h.ServeHTTP(w3, req3)
	if w3.Code != http.StatusOK {
		t.Fatalf("alice Opus turn 1 HTTP %d: %s", w3.Code, w3.Body.String())
	}
	if !strings.Contains(string(up.lastReq.Body), `"real-ultra-project-999"`) || strings.Contains(string(up.lastReq.Body), "attacker-proj") {
		t.Fatalf("server did not overwrite project field: %s", string(up.lastReq.Body))
	}

	// 4. Alice's 2nd Opus call exceeds per-model 60k 5h cap -> HTTP 429 RESOURCE_EXHAUSTED with quotaResetTimeStamp!
	req4 := httptest.NewRequest(http.MethodPost, "/enterprise/v1internal:streamGenerateContent?alt=sse", strings.NewReader(`{"model":"claude-opus-5-5-high","request":{"contents":[{"role":"user","parts":[{"text":"`+strings.Repeat("x", 30000)+`"}]}]}}`))
	req4.Header.Set("Authorization", "Bearer "+tokAlice)
	w4 := httptest.NewRecorder()
	h.ServeHTTP(w4, req4)
	if w4.Code != http.StatusTooManyRequests || !strings.Contains(w4.Body.String(), "quotaResetTimeStamp") {
		t.Fatalf("expected 429 with quotaResetTimeStamp for alice Opus turn 2, got %d: %s", w4.Code, w4.Body.String())
	}

	// 5. Same cascadeId from Bob produces a DIFFERENT HMAC cache affinity key (cross-user cache isolation).
	req5 := httptest.NewRequest(http.MethodPost, "/enterprise/v1internal:streamGenerateContent?alt=sse", strings.NewReader(`{"model":"gemini-4-hydrogen-high","cascadeId":"same-chat","request":{"contents":[]}}`))
	req5.Header.Set("Authorization", "Bearer "+tokBob)
	w5 := httptest.NewRecorder()
	h.ServeHTTP(w5, req5)
	if w5.Code != http.StatusOK {
		t.Fatalf("bob gemini turn HTTP %d: %s", w5.Code, w5.Body.String())
	}
	if len(up.affinityKeys) != 2 {
		t.Fatalf("expected 2 distinct HMAC cache affinity keys for alice & bob with identical cascadeId, got %d", len(up.affinityKeys))
	}

	// 6. loadCodeAssist NEVER leaks Ultra email or real project.
	reqLCA := httptest.NewRequest(http.MethodPost, "/enterprise/v1internal:loadCodeAssist", strings.NewReader(`{}`))
	reqLCA.Header.Set("Authorization", "Bearer "+tokAlice)
	wLCA := httptest.NewRecorder()
	h.ServeHTTP(wLCA, reqLCA)
	if wLCA.Code != http.StatusOK || strings.Contains(wLCA.Body.String(), "ultra-secret") || strings.Contains(wLCA.Body.String(), "real-ultra-project-999") {
		t.Fatalf("loadCodeAssist leaked upstream info: %s", wLCA.Body.String())
	}
}

func TestSecurityRedTeamSuite(t *testing.T) {
	up := &mockUpstream{}
	hub, adminTOTPSecret := setupTestHub(t, up)
	ctx := context.Background()
	h := hub.Handler()

	alice, _ := hub.Store().CreateUser(ctx, CreateUserInput{
		Username: "alice", DisplayName: "Alice", Password: "AlicePassword!2026",
		UseBaseline: true,
	})
	tokAlice, _, _ := hub.Tokens().IssueToken(ctx, alice.ID, "dev", "linux", 90)

	// 1. Duplicate JSON key smuggling MUST be rejected.
	smuggleBody := `{"model":"gemini-4-hydrogen-high","model":"claude-opus-5-5-high","request":{}}`
	req := httptest.NewRequest(http.MethodPost, "/enterprise/v1internal:streamGenerateContent", strings.NewReader(smuggleBody))
	req.Header.Set("Authorization", "Bearer "+tokAlice)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "DUPLICATE_JSON_KEY") {
		t.Fatalf("expected 400 DUPLICATE_JSON_KEY for smuggling, got %d: %s", w.Code, w.Body.String())
	}

	// 2. Path traversal and unallowlisted CloudCode RPC MUST fail closed.
	for _, badPath := range []string{"/enterprise/v1internal:deleteAccount", "/enterprise/v1internal:..%2f..%2fapi/accounts"} {
		rBad := httptest.NewRequest(http.MethodPost, badPath, strings.NewReader(`{}`))
		rBad.Header.Set("Authorization", "Bearer "+tokAlice)
		wBad := httptest.NewRecorder()
		h.ServeHTTP(wBad, rBad)
		if wBad.Code < 400 {
			t.Fatalf("expected 4xx on %s, got %d", badPath, wBad.Code)
		}
	}

	// 3. Untrusted X-Forwarded-For spoofing MUST be ignored (rate limit lockout still triggers on real remote IP).
	for i := 0; i < 6; i++ {
		rBrute := httptest.NewRequest(http.MethodPost, "/enterprise/api/auth/login", strings.NewReader(`{"username":"nonexistent","password":"wrongpassword123"}`))
		rBrute.RemoteAddr = "198.51.100.77:54321" // NOT in trusted_proxy_cidrs!
		rBrute.Header.Set("Content-Type", "application/json")
		rBrute.Header.Set("X-Forwarded-For", "203.0.113."+string(rune('1'+i)))
		wBrute := httptest.NewRecorder()
		h.ServeHTTP(wBrute, rBrute)
		if i == 5 && wBrute.Code != http.StatusTooManyRequests {
			t.Fatalf("XFF spoofing bypassed rate limiter: attempt 6 got HTTP %d", wBrute.Code)
		}
	}

	// 4. Upstream error scrubbing: raw Ultra email / OAuth token / project MUST NOT leak to client.
	up.fail403Raw = `{"error":{"code":403,"message":"ultra-secret@example.com proj-999999 ya29.supersecrettoken"}}`
	rScrub := httptest.NewRequest(http.MethodPost, "/enterprise/v1internal:generateContent", strings.NewReader(`{"model":"gemini-4-hydrogen-high","request":{}}`))
	rScrub.Header.Set("Authorization", "Bearer "+tokAlice)
	wScrub := httptest.NewRecorder()
	h.ServeHTTP(wScrub, rScrub)
	if wScrub.Code != http.StatusBadGateway || strings.Contains(wScrub.Body.String(), "ultra-secret") || strings.Contains(wScrub.Body.String(), "ya29.") || strings.Contains(wScrub.Body.String(), "proj-999999") {
		t.Fatalf("upstream error leaked sensitive info: %d %s", wScrub.Code, wScrub.Body.String())
	}
	up.fail403Raw = ""

	// 5. Admin login over trusted HTTPS proxy sets isolated __Host-agy_ent_admin_sid + Zero-Unsafe CSP + enforces CSRF & Step-up.
	code := computeTOTPCodeFromBase32(t, adminTOTPSecret, time.Now().UTC().Unix()/30)
	loginBody, _ := json.Marshal(map[string]string{
		"username":  "admin",
		"password":  "SuperStrongAdminPass!2026",
		"totp_code": code,
	})
	rAdm := httptest.NewRequest(http.MethodPost, "/enterprise/api/auth/admin/login", bytes.NewReader(loginBody))
	rAdm.RemoteAddr = "127.0.0.1:44321"
	rAdm.Header.Set("Content-Type", "application/json")
	rAdm.Header.Set("X-Forwarded-Proto", "https")
	wAdm := httptest.NewRecorder()
	h.ServeHTTP(wAdm, rAdm)
	if wAdm.Code != http.StatusOK {
		t.Fatalf("admin login failed: %d %s", wAdm.Code, wAdm.Body.String())
	}
	if csp := wAdm.Header().Get("Content-Security-Policy"); strings.Contains(csp, "unsafe-inline") || strings.Contains(csp, "unsafe-eval") || !strings.Contains(csp, "frame-ancestors 'none'") {
		t.Fatalf("weak CSP header: %q", csp)
	}
	var hostCookie *http.Cookie
	for _, c := range wAdm.Result().Cookies() {
		if c.Name == "__Host-agy_ent_admin_sid" {
			hostCookie = c
		}
	}
	if hostCookie == nil || !hostCookie.HttpOnly || !hostCookie.Secure || hostCookie.SameSite != http.SameSiteStrictMode {
		t.Fatalf("expected hardened __Host-agy_ent_admin_sid cookie, got %+v", hostCookie)
	}
	var loginResp struct {
		CSRFToken string `json:"csrf_token"`
	}
	_ = json.Unmarshal(wAdm.Body.Bytes(), &loginResp)

	// Missing CSRF token on admin mutation MUST return 403.
	rNoCSRF := httptest.NewRequest(http.MethodDelete, "/enterprise/api/admin/users/"+alice.ID, strings.NewReader(`{}`))
	rNoCSRF.RemoteAddr = "127.0.0.1:44321"
	rNoCSRF.Header.Set("X-Forwarded-Proto", "https")
	rNoCSRF.AddCookie(hostCookie)
	wNoCSRF := httptest.NewRecorder()
	h.ServeHTTP(wNoCSRF, rNoCSRF)
	if wNoCSRF.Code != http.StatusForbidden {
		t.Fatalf("expected 403 without CSRF token, got %d", wNoCSRF.Code)
	}

	// Valid CSRF but missing Step-up Re-auth on sensitive CIDR config mutation MUST return 403 step_up_reauth_required.
	rNoStepUp := httptest.NewRequest(http.MethodPut, "/enterprise/api/admin/config", strings.NewReader(`{"admin_allowed_cidrs":["127.0.0.1/32"]}`))
	rNoStepUp.RemoteAddr = "127.0.0.1:44321"
	rNoStepUp.Header.Set("X-Forwarded-Proto", "https")
	rNoStepUp.Header.Set("Content-Type", "application/json")
	rNoStepUp.Header.Set("X-CSRF-Token", loginResp.CSRFToken)
	rNoStepUp.AddCookie(hostCookie)
	wNoStepUp := httptest.NewRecorder()
	h.ServeHTTP(wNoStepUp, rNoStepUp)
	if wNoStepUp.Code != http.StatusForbidden || !strings.Contains(wNoStepUp.Body.String(), "step_up_reauth_required") {
		t.Fatalf("expected 403 step_up_reauth_required, got %d %s", wNoStepUp.Code, wNoStepUp.Body.String())
	}

	// 6. Instant stream cancellation when admin suspends user mid-stream.
	up.blockStream = make(chan struct{})
	up.streamCtxErr = make(chan error, 1)
	streamDone := make(chan struct{})
	go func() {
		defer close(streamDone)
		rs := httptest.NewRequest(http.MethodPost, "/enterprise/v1internal:streamGenerateContent?alt=sse", strings.NewReader(`{"model":"gemini-4-hydrogen-high","request":{}}`))
		rs.Header.Set("Authorization", "Bearer "+tokAlice)
		ws := httptest.NewRecorder()
		h.ServeHTTP(ws, rs)
	}()
	time.Sleep(60 * time.Millisecond)
	killed := hub.Quota().CancelUserStreams(alice.ID)
	if killed != 1 {
		t.Fatalf("expected 1 active stream killed on suspend, got %d", killed)
	}
	select {
	case err := <-up.streamCtxErr:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for active stream cancellation")
	}
	close(up.blockStream)
	<-streamDone

	// 7. Fail-closed non-loopback bind without TLS MUST be refused.
	badCfg := DefaultConfig()
	badCfg.BindIP = "0.0.0.0"
	if err := ValidateBindSafety(badCfg); !errors.Is(err, ErrForbidden) {
		t.Fatalf("expected ErrForbidden for 0.0.0.0 without TLS, got %v", err)
	}

	// 8. Redaction of agy_ent_ tokens in logs.
	redacted := redact.Text("failed request token=" + tokAlice + " done")
	if strings.Contains(redacted, tokAlice) || !strings.Contains(redacted, "[REDACTED]") {
		t.Fatalf("redact.Text failed to scrub agy_ent_ token: %q", redacted)
	}
}

func TestIsolatedUpstreamAndAdmin2FAToggle(t *testing.T) {
	dir := t.TempDir()
	hub, err := NewHub(context.Background(), HubOptions{
		DataDir: dir,
		DBPath:  filepath.Join(dir, "enterprise.db"),
		KeyPath: filepath.Join(dir, "enterprise.key"),
	})
	if err != nil {
		t.Fatalf("NewHub: %v", err)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = hub.Shutdown(ctx)
	}()

	totpSec, _, _, err := hub.SetupAdmin(context.Background(), "admin", "SuperStrongAdminPass!2026", "Isolated Org")
	if err != nil {
		t.Fatalf("SetupAdmin: %v", err)
	}
	h := hub.Handler()

	// 1. /enterprise/api/auth/info must NOT leak admin_totp_enabled publicly (red-team privacy hardening),
	//    and login without TOTP must fail with 401 while 2FA is active.
	wInfo := httptest.NewRecorder()
	h.ServeHTTP(wInfo, httptest.NewRequest(http.MethodGet, "/enterprise/api/auth/info", nil))
	if wInfo.Code != http.StatusOK || strings.Contains(wInfo.Body.String(), `"admin_totp_enabled"`) {
		t.Fatalf("expected /auth/info 200 without leaking admin_totp_enabled, got %d %s", wInfo.Code, wInfo.Body.String())
	}
	loginPre := httptest.NewRequest(http.MethodPost, "/enterprise/api/auth/admin/login", strings.NewReader(`{"username":"admin","password":"SuperStrongAdminPass!2026"}`))
	loginPre.Header.Set("Content-Type", "application/json")
	wLoginPre := httptest.NewRecorder()
	h.ServeHTTP(wLoginPre, loginPre)
	if wLoginPre.Code != http.StatusUnauthorized {
		t.Fatalf("admin login without TOTP while 2FA enabled must fail with 401, got %d %s", wLoginPre.Code, wLoginPre.Body.String())
	}

	// 2. Disable 2FA, verify login succeeds WITHOUT TOTP code.
	if err := hub.DisableAdmin2FA(context.Background(), "cli", "127.0.0.1"); err != nil {
		t.Fatalf("DisableAdmin2FA: %v", err)
	}
	_ = totpSec
	loginReq := httptest.NewRequest(http.MethodPost, "/enterprise/api/auth/admin/login", strings.NewReader(`{"username":"admin","password":"SuperStrongAdminPass!2026"}`))
	loginReq.Header.Set("Content-Type", "application/json")
	wLogin := httptest.NewRecorder()
	h.ServeHTTP(wLogin, loginReq)
	if wLogin.Code != http.StatusOK {
		t.Fatalf("admin login without TOTP after disable failed: %d %s", wLogin.Code, wLogin.Body.String())
	}

	// 3. IsolatedUpstreamPool stores accounts encrypted at rest and never exposes tokens via API view.
	view, err := hub.Store().UpsertUpstreamAccount(context.Background(), UpsertUpstreamInput{
		Email:        "ultra1@example.com",
		Label:        "Ultra Primary",
		ProjectID:    "proj-ultra-1",
		AccessToken:  "ya29.fake-secret-access",
		RefreshToken: "1//fake-secret-refresh",
		TokenExpiry:  time.Now().UTC().Add(time.Hour),
		Enabled:      true,
		Priority:     100,
	})
	if err != nil {
		t.Fatalf("UpsertUpstreamAccount: %v", err)
	}
	list, err := hub.Store().ListUpstreamAccounts(context.Background())
	if err != nil || len(list) != 1 || list[0].Email != "ultra1@example.com" || list[0].ProjectID != "proj-ultra-1" || !list[0].Enabled {
		t.Fatalf("unexpected upstream list: %+v err=%v", list, err)
	}
	rawBytes, _ := json.Marshal(list)
	if strings.Contains(string(rawBytes), "ya29.fake-secret") || strings.Contains(string(rawBytes), "1//fake-secret") {
		t.Fatalf("upstream view leaked raw OAuth tokens: %s", string(rawBytes))
	}
	secRec, err := hub.Store().GetUpstreamSecretByID(context.Background(), view.ID)
	if err != nil || string(secRec.RefreshToken) != "1//fake-secret-refresh" {
		t.Fatalf("decrypted secret mismatch: err=%v", err)
	}
	secRec.Clear()
	if err := hub.Store().DeleteUpstreamAccount(context.Background(), view.ID); err != nil {
		t.Fatalf("DeleteUpstreamAccount: %v", err)
	}

	// 4. Outbound SOCKS5 proxy settings encrypt password at rest, never leak in API, and HubLogger auto-redacts secrets.
	u, sum, err := BuildProxyURL("socks5", "127.0.0.1", 10808, "puser", "super-secret-proxy-pass")
	if err != nil || u.Scheme != "socks5h" || strings.Contains(sum, "super-secret-proxy-pass") {
		t.Fatalf("BuildProxyURL failed: u=%v sum=%q err=%v", u, sum, err)
	}
	if err := hub.Store().SetSecret(context.Background(), secretKeyUpstreamProxyPass, "super-secret-proxy-pass"); err != nil {
		t.Fatalf("SetSecret: %v", err)
	}
	gotPass, err := hub.Store().GetSecret(context.Background(), secretKeyUpstreamProxyPass)
	if err != nil || string(gotPass) != "super-secret-proxy-pass" {
		t.Fatalf("GetSecret mismatch: err=%v", err)
	}
	passStr := string(gotPass)
	gotPass.Clear()
	if _, err := hub.isoPool.ApplyProxy("socks5", "127.0.0.1", 10808, "puser", passStr); err != nil {
		t.Fatalf("ApplyProxy: %v", err)
	}
	if hub.isoPool.ProxySummary() != "socks5://puser@127.0.0.1:10808" {
		t.Fatalf("unexpected ProxySummary: %q", hub.isoPool.ProxySummary())
	}
	hub.hubLog.Error("oauth", "failed with token agy_ent_abcdefghijklmnopqrstuvwxyz and ya29.secret_tok_12345", map[string]any{"password": "raw-password", "proxy": hub.isoPool.ProxySummary()})
	entries := hub.hubLog.Query("error", "oauth", "failed", 10)
	if len(entries) == 0 {
		t.Fatalf("expected error log entry in HubLogger ring")
	}
	if strings.Contains(entries[0].Message, "agy_ent_abcdef") || strings.Contains(entries[0].Message, "ya29.secret") {
		t.Fatalf("HubLogger failed to redact sensitive token in message: %q", entries[0].Message)
	}
	if entries[0].Fields["password"] != "[REDACTED]" {
		t.Fatalf("HubLogger failed to redact password field: %+v", entries[0].Fields)
	}
}

func TestQuotaProfilesAndPerModelLimits(t *testing.T) {
	ctx := context.Background()
	hub, _ := setupTestHub(t, &mockUpstream{})

	if err := hub.Store().EnsureDefaultQuotaProfile(ctx, hub.GetConfig().Baseline); err != nil {
		t.Fatalf("EnsureDefaultQuotaProfile: %v", err)
	}
	lite, err := hub.Store().CreateQuotaProfile(ctx, QuotaProfileInput{
		Name:                 "Lite-Dev",
		Description:          "Only Hydrogen with 2M 5h cap",
		Limit5hTokens:        5_000_000,
		LimitWeeklyTokens:    20_000_000,
		MaxConcurrentStreams: 2,
		MaxOutputTokensCap:   8192,
		AllowedModels:        []string{"gemini-4-hydrogen-high"},
		ModelQuotas: map[string]ModelQuotaRule{
			"gemini-4-hydrogen-high": {Limit5hTokens: 2_000_000, LimitWeeklyTokens: 10_000_000},
		},
	})
	if err != nil {
		t.Fatalf("CreateQuotaProfile: %v", err)
	}
	u, err := hub.Store().CreateUser(ctx, CreateUserInput{
		Username:       "bob",
		DisplayName:    "Bob",
		Password:       "BobStrongPass!2026",
		UseBaseline:    true,
		QuotaProfileID: lite.ID,
	})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	effCfg := hub.EffectiveConfigForUser(ctx, hub.GetConfig(), u)
	if !IsModelAllowed(effCfg.Baseline, u, "gemini-4-hydrogen-high") {
		t.Fatalf("expected gemini-4-hydrogen-high allowed under Lite-Dev")
	}
	if IsModelAllowed(effCfg.Baseline, u, "claude-opus-5-5-high") {
		t.Fatalf("expected claude-opus-5-5-high blocked under Lite-Dev")
	}
	g5, gw, m5, mw := ResolveEffectiveLimits(effCfg.Baseline, u, "gemini-4-hydrogen-high")
	if g5 != 5_000_000 || gw != 20_000_000 || m5 != 2_000_000 || mw != 10_000_000 {
		t.Fatalf("unexpected resolved limits: g5=%d gw=%d m5=%d mw=%d", g5, gw, m5, mw)
	}
	if err := hub.Store().DeleteQuotaProfile(ctx, lite.ID); err != nil {
		t.Fatalf("DeleteQuotaProfile: %v", err)
	}
	uAfter, _ := hub.Store().GetUserByID(ctx, u.ID)
	if uAfter.QuotaProfileID != "" {
		t.Fatalf("expected deleted profile detached from user, got %q", uAfter.QuotaProfileID)
	}
}

func TestUserMaxConcurrentInheritsProfileAndAllowsOverride(t *testing.T) {
	ctx := context.Background()
	hub, _ := setupTestHub(t, &mockUpstream{})
	cfg := hub.GetConfig()
	cfg.Baseline.DefaultMaxConcurrent = 8
	if err := hub.SaveConfig(ctx, cfg); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}
	p, err := hub.Store().CreateQuotaProfile(ctx, QuotaProfileInput{
		Name:                 "Team-8",
		Limit5hTokens:        50_000_000,
		LimitWeeklyTokens:    200_000_000,
		MaxConcurrentStreams: 3,
		MaxOutputTokensCap:   16384,
		AllowedModels:        []string{"*"},
	})
	if err != nil {
		t.Fatalf("CreateQuotaProfile: %v", err)
	}
	u, err := hub.Store().CreateUser(ctx, CreateUserInput{
		Username:       "concuser",
		DisplayName:    "Conc User",
		Password:       "StrongPass!2026",
		UseBaseline:    true,
		QuotaProfileID: p.ID,
		MaxConcurrent:  0,
	})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	if u.MaxConcurrent != 0 {
		t.Fatalf("expected MaxConcurrent=0 (inherit profile), got %d", u.MaxConcurrent)
	}
	eff := hub.EffectiveConfigForUser(ctx, hub.GetConfig(), u)
	var resList []*QuotaReservation
	for i := 0; i < 3; i++ {
		res, rErr := hub.quota.ReserveWithConfig(eff, u, "tok-1", "gemini-4-neon-high", 1000)
		if rErr != nil {
			t.Fatalf("expected slot %d/3 allowed from profile, got %v", i+1, rErr)
		}
		resList = append(resList, res)
	}
	if _, rErr := hub.quota.ReserveWithConfig(eff, u, "tok-1", "gemini-4-neon-high", 1000); rErr == nil {
		t.Fatalf("expected 4th concurrent stream rejected by profile limit 3")
	}
	for _, res := range resList {
		hub.quota.Commit(eff.Baseline, u, res, CommitOutcome{})
	}

	// Explicit per-user override = 1 overrides profile = 3; resetting back to 0 restores inheritance.
	u.MaxConcurrent = 1
	if err := hub.Store().UpdateUser(ctx, u); err != nil {
		t.Fatalf("UpdateUser override=1: %v", err)
	}
	r1, rErr := hub.quota.ReserveWithConfig(eff, u, "tok-1", "gemini-4-neon-high", 1000)
	if rErr != nil {
		t.Fatalf("expected slot 1/1 allowed, got %v", rErr)
	}
	if _, rErr := hub.quota.ReserveWithConfig(eff, u, "tok-1", "gemini-4-neon-high", 1000); rErr == nil {
		t.Fatalf("expected 2nd stream rejected under explicit override=1")
	}
	hub.quota.Commit(eff.Baseline, u, r1, CommitOutcome{})

	u.MaxConcurrent = 0
	if err := hub.Store().UpdateUser(ctx, u); err != nil {
		t.Fatalf("UpdateUser reset=0: %v", err)
	}
	uReloaded, _ := hub.Store().GetUserByID(ctx, u.ID)
	if uReloaded.MaxConcurrent != 0 {
		t.Fatalf("expected MaxConcurrent persisted as 0 after reset, got %d", uReloaded.MaxConcurrent)
	}
	if p.CountingMode != "cache90" {
		t.Fatalf("expected profile counting_mode normalized to cache90, got %q", p.CountingMode)
	}

	// Background utility models (tab_* / gemini-flash-worker-agy) must never consume or be blocked by chat concurrency slots.
	u.MaxConcurrent = 1
	chatRes, rErr := hub.quota.ReserveWithConfig(eff, u, "tok-1", "gemini-4-neon-high", 1000)
	if rErr != nil {
		t.Fatalf("chat slot 1/1 failed: %v", rErr)
	}
	tabRes, tErr := hub.quota.ReserveWithConfig(eff, u, "tok-1", "tab_flash_lite_preview", 500)
	if tErr != nil {
		t.Fatalf("expected tab_flash_lite_preview allowed alongside saturated chat slot, got %v", tErr)
	}
	if tabRes.CountsAsStream {
		t.Fatalf("expected tab_flash_lite_preview not to count as interactive stream slot")
	}
	workerRes, wErr := hub.quota.ReserveWithConfig(eff, u, "tok-1", "gemini-flash-worker-agy", 500)
	if wErr != nil {
		t.Fatalf("expected gemini-flash-worker-agy allowed alongside saturated chat slot, got %v", wErr)
	}
	hub.quota.Commit(eff.Baseline, u, tabRes, CommitOutcome{StatusCode: 200})
	hub.quota.Commit(eff.Baseline, u, workerRes, CommitOutcome{StatusCode: 200})
	// Chat slot must still be held (not decremented by tab/worker Commits).
	if _, rErr := hub.quota.ReserveWithConfig(eff, u, "tok-1", "gemini-4-neon-high", 1000); rErr == nil {
		t.Fatalf("expected 2nd chat stream still rejected while 1st chat is active")
	}
	hub.quota.Commit(eff.Baseline, u, chatRes, CommitOutcome{StatusCode: 200})

	// Unassigned user (QuotaProfileID == "") must inherit default profile automatically.
	defP, err := hub.Store().CreateQuotaProfile(ctx, QuotaProfileInput{
		Name:                 "Default-9",
		IsDefault:            true,
		Limit5hTokens:        60_000_000,
		LimitWeeklyTokens:    240_000_000,
		MaxConcurrentStreams: 9,
		MaxOutputTokensCap:   32768,
		AllowedModels:        []string{"*"},
	})
	if err != nil {
		t.Fatalf("CreateQuotaProfile default: %v", err)
	}
	unassigned := &User{ID: "u-unassigned", Username: "unassigned", Status: "active", UseBaseline: true, QuotaProfileID: ""}
	effDef := hub.EffectiveConfigForUser(ctx, hub.GetConfig(), unassigned)
	if effDef.Baseline.DefaultMaxConcurrent != defP.MaxConcurrentStreams {
		t.Fatalf("expected unassigned user to inherit default profile MaxConcurrent=%d, got %d", defP.MaxConcurrentStreams, effDef.Baseline.DefaultMaxConcurrent)
	}
}

func TestModelGroupingAndSeparateProviderPools(t *testing.T) {
	rawModels := []UpstreamModelMeta{
		{ID: "gemini-helium-low", Family: "gemini"},
		{ID: "gemini-helium-medium", Family: "gemini"},
		{ID: "gemini-helium-high", Family: "gemini"},
		{ID: "gemini-helium-xhigh", Family: "gemini"},
		{ID: "gemini-4-hydrogen-low", Family: "gemini"},
		{ID: "gemini-4-hydrogen-high", Family: "gemini"},
		{ID: "gemini-4-neon-low", Family: "gemini"},
		{ID: "gemini-4-neon-high", Family: "gemini"},
		{ID: "gemini-4-carbon-low", Family: "gemini"},
		{ID: "gemini-4-carbon-high", Family: "gemini"},
		{ID: "claude-sonnet-5-5-low", Family: "claude"},
		{ID: "claude-sonnet-5-5-high", Family: "claude"},
		{ID: "claude-opus-5-5-low", Family: "claude"},
		{ID: "claude-opus-5-5-high", Family: "claude"},
	}
	groups := GroupUpstreamModels(rawModels)
	if len(groups) != 6 {
		t.Fatalf("expected 6 thinking-level groups, got %d: %+v", len(groups), groups)
	}
	pools := map[string]ProviderQuotaPool{
		"gemini": {Enabled: true, BaseGroup: "gemini-helium", Limit5hTokens: 20_000_000, LimitWeeklyTokens: 80_000_000},
		"claude": {Enabled: true, BaseGroup: "claude-sonnet-5-5", Limit5hTokens: 500_000, LimitWeeklyTokens: 1_000_000},
	}
	rules := map[string]ModelGroupRule{
		"gemini-helium":     {Enabled: true, Multiplier: 9.9}, // must be forced to 1.0 as base
		"gemini-4-hydrogen": {Enabled: true, Multiplier: 1.0},
		"gemini-4-neon":     {Enabled: true, Multiplier: 1.7},
		"gemini-4-carbon":   {Enabled: true, Multiplier: 3.0},
		"claude-sonnet-5-5": {Enabled: true, Multiplier: 1.0},
		"claude-opus-5-5":   {Enabled: true, Multiplier: 2.0},
	}
	allowed, mq := ExpandGroupRulesToModels(groups, pools, rules, nil)
	if len(allowed) != len(rawModels) {
		t.Fatalf("expected all %d models enabled, got %d", len(rawModels), len(allowed))
	}
	if mq["gemini-helium-high"].Multiplier != 1.0 {
		t.Fatalf("expected base group multiplier forced to 1.0, got %v", mq["gemini-helium-high"].Multiplier)
	}

	base := BaselinePolicy{
		CountingMode:         "cache90",
		FamilyPools:          pools,
		DefaultAllowedModels: allowed,
		DefaultModelQuotas:   mq,
		DefaultMaxConcurrent: 4,
	}
	u := &User{ID: "u-pool", Username: "pooluser", Status: "active", UseBaseline: true, MaxConcurrent: 4}
	// Verify unified 90%-cache + 1% output normalized token math with multipliers:
	// Standard turn: 1M input (900k cached + 100k uncached) + 10k output -> raw=240k -> 240k/0.24 = 1.00M * mult!
	if got := ComputeEffectiveTokens(1_000_000, 900_000, 10_000, 0, base, u, "gemini-helium-high"); got != 1_000_000 {
		t.Fatalf("helium 1M @ 90%% cache + 10k out -> expected 1M, got %d", got)
	}
	if got := ComputeEffectiveTokens(1_000_000, 900_000, 10_000, 0, base, u, "gemini-4-neon-high"); got != 1_700_000 {
		t.Fatalf("neon 1M @ 90%% cache + 10k out -> expected 1.7M, got %d", got)
	}
	if got := ComputeEffectiveTokens(1_000_000, 900_000, 10_000, 0, base, u, "gemini-4-carbon-high"); got != 3_000_000 {
		t.Fatalf("carbon 1M @ 90%% cache + 10k out -> expected 3M, got %d", got)
	}
	if got := ComputeEffectiveTokens(500_000, 450_000, 5_000, 0, base, u, "claude-opus-5-5-high"); got != 1_000_000 {
		t.Fatalf("opus 0.5M @ 90%% cache + 5k out -> expected 1M, got %d", got)
	}
	// 0% cache (cache miss) costs 4.38x (1M uncached + 10k out = 1.05M / 0.24 = 4,375,000).
	if got := ComputeEffectiveTokens(1_000_000, 0, 10_000, 0, base, u, "gemini-helium-high"); got != 4_375_000 {
		t.Fatalf("helium 1M @ 0%% cache + 10k out -> expected 4,375,000, got %d", got)
	}

	// Verify strict Gemini vs Claude pool isolation in QuotaEngine + SnapshotUserQuota:
	qe, _ := NewQuotaEngine(context.Background(), nil, nil)
	resG, err := qe.Reserve(base, u, "t1", "gemini-4-carbon-high", 100_000)
	if err != nil {
		t.Fatalf("reserve gemini carbon failed: %v", err)
	}
	qe.Commit(base, u, resG, CommitOutcome{InputTokens: 1_000_000, CacheReadTokens: 900_000, OutputTokens: 10_000, HasUsageMeta: true, StatusCode: 200}) // deducts 3M from Gemini only

	resC, err := qe.Reserve(base, u, "t1", "claude-opus-5-5-high", 10_000)
	if err != nil {
		t.Fatalf("reserve claude opus failed: %v", err)
	}
	qe.Commit(base, u, resC, CommitOutcome{InputTokens: 200_000, CacheReadTokens: 180_000, OutputTokens: 2_000, HasUsageMeta: true, StatusCode: 200}) // deducts 400k from Claude only

	snap := qe.SnapshotUserQuota(Config{Baseline: base, OrgName: "Test"}, u, rawModels)
	var gW, cW QuotaBucketView
	for _, b := range snap.Quotas {
		if b.Family == "gemini" && b.Window == WindowWeekly {
			gW = b
		}
		if b.Family == "claude" && b.Window == WindowWeekly {
			cW = b
		}
	}
	if gW.UsedTokens != 3_000_000 || gW.LimitTokens != 80_000_000 {
		t.Fatalf("gemini weekly isolation broken: used=%d limit=%d", gW.UsedTokens, gW.LimitTokens)
	}
	if cW.UsedTokens != 400_000 || cW.LimitTokens != 1_000_000 {
		t.Fatalf("claude weekly isolation broken: used=%d limit=%d", cW.UsedTokens, cW.LimitTokens)
	}
}

func FuzzCanonicalJSONStrict(f *testing.F) {
	f.Add([]byte(`{"model":"a","request":{"x":1}}`))
	f.Add([]byte(`{"model":"a","model":"b"}`))
	f.Add([]byte(`{"a":{"b":{"c":1}}}`))
	f.Fuzz(func(_ *testing.T, data []byte) {
		_, _ = ParseCanonicalJSONStrict(data)
	})
}

func FuzzExtractClientIP(f *testing.F) {
	f.Add("127.0.0.1:8080", "203.0.113.5, 127.0.0.1")
	f.Add("198.51.100.1:9000", "1.2.3.4")
	f.Add("[::1]:42000", "2001:db8::1, ::1")
	f.Fuzz(func(_ *testing.T, remote, xff string) {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.RemoteAddr = remote
		r.Header.Set("X-Forwarded-For", xff)
		_ = ExtractClientIP(r, []string{"127.0.0.1/32", "::1/128"})
	})
}

func BenchmarkHotPathReserveCommit(b *testing.B) {
	dir := b.TempDir()
	kr, _ := NewKeyRing(filepath.Join(dir, "k.key"))
	defer kr.Close()
	st, _ := OpenStore(context.Background(), filepath.Join(dir, "e.db"), kr)
	defer st.Close()
	lb := NewLedgerBatcher(st)
	defer lb.Close()
	qe, _ := NewQuotaEngine(context.Background(), st, lb)
	base := DefaultBaselinePolicy()
	base.Global5hTokens = 1_000_000_000_000
	base.GlobalWeeklyTokens = 10_000_000_000_000
	u := &User{ID: "u1", Username: "bench", Status: "active", UseBaseline: true, MaxConcurrent: 64}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res, err := qe.Reserve(base, u, "t1", "gemini-4-hydrogen-high", 10_000)
		if err != nil {
			b.Fatal(err)
		}
		qe.Commit(base, u, res, CommitOutcome{InputTokens: 10_000, OutputTokens: 500, HasUsageMeta: true, StatusCode: 200})
	}
}

func BenchmarkCanonicalJSONStrict(b *testing.B) {
	sample := []byte(`{"model":"gemini-4-hydrogen-high","project":"p","cascadeId":"c-1","request":{"contents":[{"role":"user","parts":[{"text":"hello world"}]}],"generationConfig":{"maxOutputTokens":4096}}}`)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := ParseCanonicalJSONStrict(sample); err != nil {
			b.Fatal(err)
		}
	}
}

func TestAntiBanWireParityAndAuthenticCatalog(t *testing.T) {
	// 1. Authentic catalog filtering must preserve model metadata, agentModelSorts, defaultAgentModelId, and rewrite quotaInfo.
	rawCatalog := []byte(`{
		"models": {
			"gemini-4-neon-high": {"displayName": "Gemini 4 Neon (High)", "supportsThinking": true, "maxTokens": 1000000, "recommended": true, "quotaInfo": {"remainingFraction": 0.99, "resetTime": "2099-01-01T00:00:00Z"}},
			"claude-opus-5-5-high": {"displayName": "Claude Opus 5.5 (High)", "supportsThinking": true, "maxTokens": 200000, "recommended": true, "quotaInfo": {"remainingFraction": 1.0, "resetTime": "2099-01-01T00:00:00Z"}}
		},
		"defaultAgentModelId": "claude-opus-5-5-high",
		"agentModelSorts": [{"displayName": "Recommended", "groups": [{"modelIds": ["claude-opus-5-5-high", "gemini-4-neon-high"]}]}],
		"commandModelIds": ["claude-opus-5-5-high", "gemini-4-neon-high"],
		"tabModelIds": ["gemini-4-neon-high"]
	}`)
	snap := UserQuotaSnapshot{
		AllowedModels: []string{"gemini-4-neon-high"},
		ModelQuotas: []ModelQuotaView{
			{ModelID: "gemini-4-neon-high", RemainingFraction: 0.42, ResetTime: "2026-12-30T10:00:00Z"},
		},
	}
	filtered, ok := filterAuthenticCatalogJSON(rawCatalog, snap)
	if !ok {
		t.Fatal("filterAuthenticCatalogJSON returned ok=false")
	}
	var doc map[string]any
	if err := json.Unmarshal(filtered, &doc); err != nil {
		t.Fatalf("unmarshal filtered catalog: %v", err)
	}
	models := doc["models"].(map[string]any)
	if _, hasOpus := models["claude-opus-5-5-high"]; hasOpus {
		t.Fatalf("disallowed model leaked into filtered catalog")
	}
	neon := models["gemini-4-neon-high"].(map[string]any)
	if neon["supportsThinking"] != true || neon["displayName"] != "Gemini 4 Neon (High)" {
		t.Fatalf("authentic model metadata lost: %#v", neon)
	}
	qi := neon["quotaInfo"].(map[string]any)
	if qi["remainingFraction"].(float64) != 0.42 || qi["resetTime"] != "2026-12-30T10:00:00Z" {
		t.Fatalf("quotaInfo not rewritten to user personal quota: %#v", qi)
	}
	if doc["defaultAgentModelId"] != "gemini-4-neon-high" {
		t.Fatalf("expected defaultAgentModelId fallback to allowed model, got %v", doc["defaultAgentModelId"])
	}
	sorts := doc["agentModelSorts"].([]any)
	groups := sorts[0].(map[string]any)["groups"].([]any)
	mids := groups[0].(map[string]any)["modelIds"].([]any)
	if len(mids) != 1 || mids[0] != "gemini-4-neon-high" {
		t.Fatalf("agentModelSorts not filtered cleanly: %#v", mids)
	}

	// 2. rewriteCloudCodeBodyForAccount must normalize identity, strip cascadeId, rewrite project & cap maxOutputTokens.
	kr, err := NewKeyRing(filepath.Join(t.TempDir(), "k.key"))
	if err != nil {
		t.Fatal(err)
	}
	defer kr.Close()

	inBody := []byte(`{"model":"gemini-4-neon-high","project":"enterprise-hub-virtual","cascadeId":"c-42","userAgent":"CustomClient/1.0 darwin/arm64","metadata":{"ideType":"VSCODE","platform":"DARWIN_ARM64"},"request":{"sessionId":"raw-sess-1","contents":[{"role":"user","parts":[{"text":"hi"}]}],"tools":[{"functionDeclarations":[]}],"generationConfig":{"maxOutputTokens":65536,"temperature":0.7}}}`)
	rewritten := rewriteCloudCodeBodyForAccount(inBody, "proj-real-pool-1", 16384, true, kr, "acc-1", "user-1")
	var outObj map[string]any
	if err := json.Unmarshal(rewritten, &outObj); err != nil {
		t.Fatalf("unmarshal rewritten body: %v", err)
	}
	if outObj["project"] != "proj-real-pool-1" {
		t.Fatalf("project rewrite failed: %#v", outObj["project"])
	}
	if _, hasCascade := outObj["cascadeId"]; hasCascade {
		t.Fatalf("cascadeId should be stripped from outbound CloudCode payload")
	}
	if outObj["userAgent"] != canonicalEnterpriseUA() {
		t.Fatalf("userAgent not normalized to canonical UA: %#v", outObj["userAgent"])
	}
	meta := outObj["metadata"].(map[string]any)
	if meta["ideType"] != "ANTIGRAVITY" || meta["platform"] != canonicalClientPlatform() {
		t.Fatalf("metadata not normalized: %#v", meta)
	}
	reqObj := outObj["request"].(map[string]any)
	if _, hasTools := reqObj["tools"]; !hasTools {
		t.Fatalf("nested tools field lost during rewrite")
	}
	sessID, _ := reqObj["sessionId"].(string)
	if sessID == "" || sessID == "raw-sess-1" || len(sessID) != 36 {
		t.Fatalf("sessionId not normalized to HMAC UUIDv4: %q", sessID)
	}
	genCfg := reqObj["generationConfig"].(map[string]any)
	if int(genCfg["maxOutputTokens"].(float64)) != 16384 || genCfg["temperature"].(float64) != 0.7 {
		t.Fatalf("maxOutputTokens cap or sibling field failed: %#v", genCfg)
	}

	// 3. Header parity: exact allowlist drops Authorization, Cookie, X-Goog-User-Project, X-Goog-Api-Client, and HMACs trajectory ID.
	src := http.Header{
		"Authorization":          {"Bearer agy_ent_secret"},
		"Cookie":                 {"__Host-agy_ent_admin_sid=secret"},
		"X-Goog-User-Project":    {"enterprise-hub-virtual"},
		"X-Goog-Api-Client":      {"gl-go/1.24"},
		"X-Goog-Request-Reason":  {"cascade"},
		"X-Aicode-Trajectory-Id": {"traj-raw-1"},
		"Accept-Language":        {"fa-IR"},
	}
	dst := http.Header{}
	copySafeEnterpriseLSHeaders(dst, src, kr, "acc-1", "user-1")
	if dst.Get("Authorization") != "" || dst.Get("Cookie") != "" || dst.Get("X-Goog-User-Project") != "" || dst.Get("X-Goog-Api-Client") != "" {
		t.Fatalf("sensitive or fingerprinting header leaked: %#v", dst)
	}
	if dst.Get("X-Goog-Request-Reason") != "cascade" || dst.Get("Accept-Language") != "en-US" {
		t.Fatalf("expected exact allowlisted headers + canonical Accept-Language, got: %#v", dst)
	}
	traj := dst.Get("X-Aicode-Trajectory-Id")
	if traj == "" || traj == "traj-raw-1" || len(traj) != 36 {
		t.Fatalf("X-Aicode-Trajectory-Id not replaced with HMAC UUIDv4: %q", traj)
	}
	if ua := canonicalEnterpriseUA(); !strings.HasPrefix(strings.ToLower(ua), "antigravity/") {
		t.Fatalf("canonicalEnterpriseUA invalid: %q", ua)
	}
}
