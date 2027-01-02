package enterprise

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/RezaRashidi/antigravity-suite-manager/internal/accounts"
)

func loginTestAdminCookies(t *testing.T, h *Hub, totpSec string) ([]*http.Cookie, string) {
	t.Helper()
	code := testTOTPCode(t, totpSec, 0)
	body, _ := json.Marshal(map[string]string{
		"username":  "admin",
		"password":  "SuperStrongAdminPass!2026",
		"totp_code": code,
	})
	req := httptest.NewRequest(http.MethodPost, "https://hub.example.org/enterprise/api/auth/admin/login", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("admin login failed: %d %s", w.Code, w.Body.String())
	}
	var res struct {
		OK        bool   `json:"ok"`
		CSRFToken string `json:"csrf_token"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &res); err != nil || !res.OK || res.CSRFToken == "" {
		t.Fatalf("unexpected login body: %s", w.Body.String())
	}
	return w.Result().Cookies(), res.CSRFToken
}

func doAdminReq(t *testing.T, h *Hub, cookies []*http.Cookie, csrf, method, target string, payload any) *httptest.ResponseRecorder {
	t.Helper()
	var body *bytes.Reader
	if payload != nil {
		b, _ := json.Marshal(payload)
		body = bytes.NewReader(b)
	} else {
		body = bytes.NewReader(nil)
	}
	req := httptest.NewRequest(method, "https://hub.example.org"+target, body)
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if csrf != "" && method != http.MethodGet {
		req.Header.Set("X-CSRF-Token", csrf)
	}
	for _, c := range cookies {
		req.AddCookie(c)
	}
	w := httptest.NewRecorder()
	h.Handler().ServeHTTP(w, req)
	return w
}

func TestHeadlessOAuthConfigDBAndDataDirDiscovery(t *testing.T) {
	// Ensure no host env vars, desktop oauth_credentials.json, or host LS binaries interfere.
	t.Setenv("ANTIGRAVITY_TEST", "1")
	t.Setenv("ANTIGRAVITY_LS_BINARY", "")
	t.Setenv("ANTIGRAVITY_GOOGLE_CLIENT_ID", "")
	t.Setenv("ANTIGRAVITY_GOOGLE_CLIENT_SECRET", "")
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())

	hub, totpSec := setupTestHub(t, nil)
	cookies, csrf := loginTestAdminCookies(t, hub, totpSec)

	// 1. Fresh headless server with no creds fails with actionable error.
	if _, _, err := hub.isoPool.StartGoogleOAuth(); err == nil {
		t.Fatalf("expected error when no OAuth credentials configured on headless server")
	} else if !strings.Contains(err.Error(), "Upstream Pool") || !strings.Contains(err.Error(), "oauth-config") {
		t.Fatalf("expected helpful headless hint in error, got: %v", err)
	}

	// 2. Save via Admin API using raw oauth_credentials.json (synthetic test credentials).
	testCID := "1071006060591-testclient001.apps.googleusercontent.com"
	testSec := "GOCSPX-testonlysecretvalue99999"
	rawJSON := `{"client_id":"` + testCID + `","client_secret":"` + testSec + `"}`
	w := doAdminReq(t, hub, cookies, csrf, http.MethodPut, "/enterprise/api/admin/upstream/oauth-config", map[string]any{
		"raw_json": rawJSON,
	})
	if w.Code != http.StatusOK {
		t.Fatalf("save oauth-config failed: %d %s", w.Code, w.Body.String())
	}
	// Response must NEVER leak the raw secret.
	if strings.Contains(w.Body.String(), testSec) {
		t.Fatalf("response leaked raw client_secret: %s", w.Body.String())
	}

	// 3. GET /upstream reports configured DB status without secret.
	wUp := doAdminReq(t, hub, cookies, csrf, http.MethodGet, "/enterprise/api/admin/upstream", nil)
	if wUp.Code != http.StatusOK {
		t.Fatalf("GET /upstream failed: %d %s", wUp.Code, wUp.Body.String())
	}
	if strings.Contains(wUp.Body.String(), testSec) {
		t.Fatalf("GET /upstream leaked raw client_secret")
	}
	var upRes struct {
		OK          bool            `json:"ok"`
		OAuthStatus OAuthCredStatus `json:"oauth_status"`
	}
	if err := json.Unmarshal(wUp.Body.Bytes(), &upRes); err != nil || !upRes.OAuthStatus.Configured || upRes.OAuthStatus.Source != "db" || !upRes.OAuthStatus.DBConfigured {
		t.Fatalf("unexpected oauth_status: %+v", upRes.OAuthStatus)
	}

	// 4. StartGoogleOAuth now succeeds on headless server without env vars or desktop Antigravity!
	sid, authURL, err := hub.isoPool.StartGoogleOAuth()
	if err != nil || sid == "" || !strings.Contains(authURL, testCID) {
		t.Fatalf("expected StartGoogleOAuth to succeed using DB creds, got sid=%q err=%v", sid, err)
	}

	// 5. Clear DB creds -> fallback to <data-dir>/oauth_credentials.json.
	wClr := doAdminReq(t, hub, cookies, csrf, http.MethodPut, "/enterprise/api/admin/upstream/oauth-config", map[string]any{"clear": true})
	if wClr.Code != http.StatusOK {
		t.Fatalf("clear oauth-config failed: %d %s", wClr.Code, wClr.Body.String())
	}
	ddPath := filepath.Join(hub.dataDir, "oauth_credentials.json")
	if err := os.WriteFile(ddPath, []byte(rawJSON), 0o600); err != nil {
		t.Fatalf("write data-dir oauth_credentials.json: %v", err)
	}
	st := hub.UpstreamOAuthStatus(context.Background())
	if !st.Configured || st.Source != "data_dir" {
		t.Fatalf("expected data_dir fallback, got: %+v", st)
	}

	// 6. AutoSeedOAuthCreds persists verified creds into encrypted DB.
	hub.isoPool.AutoSeedOAuthCreds(context.Background(), accounts.GoogleOAuthCred{ClientID: testCID, ClientSecret: testSec})
	st2 := hub.UpstreamOAuthStatus(context.Background())
	if !st2.DBConfigured || st2.Source != "db" {
		t.Fatalf("expected AutoSeedOAuthCreds to populate DB, got: %+v", st2)
	}
}

func TestAdminLiveStreamsEndpointAndSSEPush(t *testing.T) {
	hub, totpSec := setupTestHub(t, &mockUpstream{})

	// Unauthenticated requests must fail closed with 401.
	for _, p := range []string{"/enterprise/api/admin/overview/live", "/enterprise/api/admin/overview/events"} {
		w := httptest.NewRecorder()
		hub.Handler().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "https://hub.example.org"+p, nil))
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("expected 401 for unauth %s, got %d", p, w.Code)
		}
	}

	// Start real HTTPS test server to exercise true streaming SSE delivery with Secure admin cookies.
	ts := httptest.NewTLSServer(hub.Handler())
	defer ts.Close()

	// Log in once over the TLS client (avoids TOTP replay and matches 127.0.0.1 session IP).
	loginBody, _ := json.Marshal(map[string]string{
		"username":  "admin",
		"password":  "SuperStrongAdminPass!2026",
		"totp_code": testTOTPCode(t, totpSec, 0),
	})
	lResp, err := ts.Client().Post(ts.URL+"/enterprise/api/auth/admin/login", "application/json", bytes.NewReader(loginBody))
	if err != nil || lResp.StatusCode != http.StatusOK {
		t.Fatalf("TLS admin login failed: err=%v resp=%v", err, lResp)
	}
	tsCookies := lResp.Cookies()
	_ = lResp.Body.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/enterprise/api/admin/overview/events", nil)
	for _, c := range tsCookies {
		req.AddCookie(c)
	}
	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatalf("connect SSE: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.Contains(resp.Header.Get("Content-Type"), "text/event-stream") {
		t.Fatalf("unexpected SSE headers: status=%d ct=%q", resp.StatusCode, resp.Header.Get("Content-Type"))
	}

	readNextLive := func() map[string]any {
		t.Helper()
		sc := bufio.NewScanner(resp.Body)
		for sc.Scan() {
			line := sc.Text()
			if strings.HasPrefix(line, "data: ") {
				var m map[string]any
				if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &m); err != nil {
					t.Fatalf("decode SSE JSON: %v", err)
				}
				return m
			}
		}
		t.Fatalf("SSE stream closed unexpectedly: %v", sc.Err())
		return nil
	}

	// Initial frame has 0 active streams.
	first := readNextLive()
	if first["active_streams"].(float64) != 0 {
		t.Fatalf("expected 0 initial active streams, got %v", first["active_streams"])
	}

	// Create user and register a live stream -> SSE must push immediately!
	cfg := hub.GetConfig()
	cfg.Baseline.DefaultAllowedModels = []string{"gemini-4-neon-high"}
	if err := hub.SaveConfig(context.Background(), cfg); err != nil {
		t.Fatal(err)
	}
	u, err := hub.Store().CreateUser(context.Background(), CreateUserInput{
		Username: "alice", DisplayName: "Alice", Password: "AlicePassword!2026", UseBaseline: true,
	})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	res, err := hub.Quota().ReserveWithConfig(hub.GetConfig(), u, "tok_1", "gemini-4-neon-high", 1000)
	if err != nil {
		t.Fatalf("Reserve: %v", err)
	}
	_, streamCancel := context.WithCancel(context.Background())
	defer streamCancel()
	hub.Quota().RegisterLiveStream(res, u.Username, streamCancel)
	hub.Quota().SetStreamUpstream(res, "pool1@example.com")

	// Lightweight /overview/live must reflect 1 active stream immediately.
	liveReq, _ := http.NewRequest(http.MethodGet, ts.URL+"/enterprise/api/admin/overview/live", nil)
	for _, c := range tsCookies {
		liveReq.AddCookie(c)
	}
	liveResp, lErr := ts.Client().Do(liveReq)
	if lErr != nil || liveResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /overview/live failed: err=%v resp=%v", lErr, liveResp)
	}
	var livePayload map[string]any
	if err := json.NewDecoder(liveResp.Body).Decode(&livePayload); err != nil || livePayload["active_streams"].(float64) != 1 {
		t.Fatalf("expected active_streams=1 on /overview/live, got %v err=%v", livePayload, err)
	}
	_ = liveResp.Body.Close()

	// SSE push arrives immediately with active_streams == 1.
	pushed := readNextLive()
	if pushed["active_streams"].(float64) != 1 {
		t.Fatalf("expected SSE active_streams=1, got %v", pushed)
	}

	// Commit stream -> SSE pushes active_streams == 0.
	hub.Quota().Commit(hub.GetConfig().Baseline, u, res, CommitOutcome{
		InputTokens: 1000, OutputTokens: 200, StatusCode: 200, HasUsageMeta: true, IsStream: true,
	})
	deadline := time.Now().Add(2 * time.Second)
	gotZero := false
	for time.Now().Before(deadline) {
		ev := readNextLive()
		if ev["active_streams"].(float64) == 0 {
			gotZero = true
			break
		}
	}
	if !gotZero {
		t.Fatalf("expected SSE active_streams=0 after Commit")
	}

	// Verify CloseAll terminates active SSE handler immediately without hanging drain.
	hub.liveHub.CloseAll()
	_, _ = resp.Body.Read(make([]byte, 16))
}

func TestBulkResetQuotaAllUsersAndPerFamilyIsolation(t *testing.T) {
	hub, totpSec := setupTestHub(t, &mockUpstream{})
	cookies, csrf := loginTestAdminCookies(t, hub, totpSec)
	ctx := context.Background()

	// Configure distinct Gemini and Claude pools + per-model limits.
	cfg := hub.GetConfig()
	cfg.Baseline.FamilyPools = map[string]ProviderQuotaPool{
		"gemini": {Enabled: true, Limit5hTokens: 10_000_000, LimitWeeklyTokens: 40_000_000},
		"claude": {Enabled: true, Limit5hTokens: 10_000_000, LimitWeeklyTokens: 40_000_000},
	}
	cfg.Baseline.DefaultModelQuotas = map[string]ModelQuotaRule{
		"gemini-4-neon-high":   {Limit5hTokens: 5_000_000, LimitWeeklyTokens: 20_000_000, Multiplier: 1.0},
		"claude-opus-5-5-high": {Limit5hTokens: 5_000_000, LimitWeeklyTokens: 20_000_000, Multiplier: 1.0},
	}
	cfg.Baseline.DefaultAllowedModels = []string{"gemini-4-neon-high", "claude-opus-5-5-high"}
	if err := hub.SaveConfig(ctx, cfg); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}

	alice, err := hub.Store().CreateUser(ctx, CreateUserInput{Username: "alice", Password: "AlicePassword!2026", UseBaseline: true})
	if err != nil {
		t.Fatal(err)
	}
	bob, err := hub.Store().CreateUser(ctx, CreateUserInput{Username: "bob", Password: "BobPassword!2026", UseBaseline: true})
	if err != nil {
		t.Fatal(err)
	}

	recordTurn := func(u *User, model string) {
		t.Helper()
		res, err := hub.Quota().ReserveWithConfig(hub.GetConfig(), u, "tok_x", model, 1000)
		if err != nil {
			t.Fatalf("Reserve %s/%s: %v", u.Username, model, err)
		}
		hub.Quota().Commit(hub.GetConfig().Baseline, u, res, CommitOutcome{
			InputTokens: 200_000, CacheReadTokens: 0, OutputTokens: 20_000, HasUsageMeta: true, StatusCode: 200,
		})
	}
	for _, u := range []*User{alice, bob} {
		recordTurn(u, "gemini-4-neon-high")
		recordTurn(u, "claude-opus-5-5-high")
	}

	upModels := []UpstreamModelMeta{
		{ID: "gemini-4-neon-high", Family: "gemini"},
		{ID: "claude-opus-5-5-high", Family: "claude"},
	}
	bucketUsed := func(u *User, fam, win string) int64 {
		snap := hub.Quota().SnapshotUserQuota(hub.GetConfig(), u, upModels)
		for _, q := range snap.Quotas {
			if q.Family == fam && q.Window == win {
				return q.UsedTokens
			}
		}
		return -1
	}
	modelWeeklyUsed := func(u *User, mid string) int64 {
		snap := hub.Quota().SnapshotUserQuota(hub.GetConfig(), u, upModels)
		for _, mq := range snap.ModelQuotas {
			if mq.ModelID == mid {
				return mq.UsedWeeklyTokens
			}
		}
		return -1
	}

	// Bulk reset ONLY Gemini Weekly across all users!
	w := doAdminReq(t, hub, cookies, csrf, http.MethodPost, "/enterprise/api/admin/users/reset-quota-all", map[string]any{
		"window": "weekly",
		"family": "gemini",
		"reason": "new_year_gemini_reset",
	})
	if w.Code != http.StatusOK {
		t.Fatalf("bulk reset failed: %d %s", w.Code, w.Body.String())
	}

	for _, u := range []*User{alice, bob} {
		if got := bucketUsed(u, "gemini", WindowWeekly); got != 0 {
			t.Fatalf("%s gemini weekly should be 0 after gemini weekly reset, got %d", u.Username, got)
		}
		if got := modelWeeklyUsed(u, "gemini-4-neon-high"); got != 0 {
			t.Fatalf("%s gemini-4-neon-high weekly should be 0 after gemini weekly reset, got %d", u.Username, got)
		}
		if got := bucketUsed(u, "claude", WindowWeekly); got <= 0 {
			t.Fatalf("%s claude weekly MUST stay intact after gemini-only reset, got %d", u.Username, got)
		}
		if got := modelWeeklyUsed(u, "claude-opus-5-5-high"); got <= 0 {
			t.Fatalf("%s claude-opus-5-5-high weekly MUST stay intact after gemini-only reset, got %d", u.Username, got)
		}
		if got := bucketUsed(u, "gemini", Window5h); got <= 0 {
			t.Fatalf("%s gemini 5h MUST stay intact after weekly-only reset, got %d", u.Username, got)
		}
	}

	// Bulk reset BOTH windows across ALL families.
	wAll := doAdminReq(t, hub, cookies, csrf, http.MethodPost, "/enterprise/api/admin/users/reset-quota-all", map[string]any{
		"window": "both",
		"family": "all",
	})
	if wAll.Code != http.StatusOK {
		t.Fatalf("bulk reset all failed: %d %s", wAll.Code, wAll.Body.String())
	}
	for _, u := range []*User{alice, bob} {
		for _, fam := range []string{"gemini", "claude"} {
			for _, win := range []string{Window5h, WindowWeekly} {
				if got := bucketUsed(u, fam, win); got != 0 {
					t.Fatalf("%s %s/%s should be 0 after full bulk reset, got %d", u.Username, fam, win, got)
				}
			}
		}
	}
}

func TestDetectAndSyncEarlyUpstreamQuotaResetGeminiOnly(t *testing.T) {
	// 1. Unit tests for DetectUpstreamQuotaResets (exact New Year signature + jitter immunity).
	prev := []QuotaBucketView{
		{Family: "gemini", Window: WindowWeekly, Fraction: 0.8017, ResetTime: "2027-01-04T09:33:08Z"},
		{Family: "claude", Window: WindowWeekly, Fraction: 0.8520, ResetTime: "2027-01-05T13:09:40Z"},
		{Family: "gemini", Window: Window5h, Fraction: 0.9830, ResetTime: "2027-01-02T09:54:40Z"},
	}
	next := []QuotaBucketView{
		{Family: "gemini", Window: WindowWeekly, Fraction: 0.9883, ResetTime: "2027-01-04T09:33:08Z"}, // +18.7% early refill, SAME reset_at!
		{Family: "claude", Window: WindowWeekly, Fraction: 0.8520, ResetTime: "2027-01-05T13:09:40Z"}, // unchanged!
		{Family: "gemini", Window: Window5h, Fraction: 0.9872, ResetTime: "2027-01-02T09:54:40Z"},     // +0.42% normal noise -> MUST ignore!
	}
	resets := DetectUpstreamQuotaResets(prev, next)
	if len(resets) != 1 || resets[0].Family != "gemini" || resets[0].Window != WindowWeekly || resets[0].Reason != "upstream_early_refill" {
		t.Fatalf("expected exactly 1 gemini weekly early refill, got %+v", resets)
	}

	// Idle flip detection (reset_at -> "" at 100%).
	idleResets := DetectUpstreamQuotaResets(
		[]QuotaBucketView{{Family: "claude", Window: Window5h, Fraction: 0.96, ResetTime: "2027-01-02T10:00:00Z"}},
		[]QuotaBucketView{{Family: "claude", Window: Window5h, Fraction: 1.0, ResetTime: ""}},
	)
	if len(idleResets) != 1 || idleResets[0].Family != "claude" || idleResets[0].Reason != "upstream_reset_idle" {
		t.Fatalf("expected claude 5h idle reset, got %+v", idleResets)
	}

	// 2. End-to-end Hub sync: Gemini-only early refill clears Gemini weekly while leaving Claude weekly intact.
	hub, _ := setupTestHub(t, &mockUpstream{})
	ctx := context.Background()
	cfg := hub.GetConfig()
	cfg.WeeklyResetMode = "auto"
	cfg.Baseline.FamilyPools = map[string]ProviderQuotaPool{
		"gemini": {Enabled: true, Limit5hTokens: 10_000_000, LimitWeeklyTokens: 40_000_000},
		"claude": {Enabled: true, Limit5hTokens: 10_000_000, LimitWeeklyTokens: 40_000_000},
	}
	cfg.Baseline.DefaultAllowedModels = []string{"gemini-4-neon-high", "claude-opus-5-5-high"}
	if err := hub.SaveConfig(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	acc, err := hub.Store().UpsertUpstreamAccount(ctx, UpsertUpstreamInput{
		Email: "pool@example.com", Enabled: true, Priority: 100, AccessToken: "tok_access", RefreshToken: "tok_ref",
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = hub.Store().UpdateUpstreamTelemetry(ctx, acc.ID, "Ultra", "Ultra", "proj-1", "ok", "", next, nil)
	if list, err := hub.Store().ListUpstreamAccountsCached(ctx); err == nil {
		hub.Quota().SetUpstreamAccounts(list)
	}

	alice, err := hub.Store().CreateUser(ctx, CreateUserInput{Username: "alice", Password: "AlicePassword!2026", UseBaseline: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, mid := range []string{"gemini-4-neon-high", "claude-opus-5-5-high"} {
		res, rErr := hub.Quota().ReserveWithConfig(hub.GetConfig(), alice, "t1", mid, 1000)
		if rErr != nil {
			t.Fatal(rErr)
		}
		hub.Quota().Commit(hub.GetConfig().Baseline, alice, res, CommitOutcome{
			InputTokens: 200_000, OutputTokens: 20_000, HasUsageMeta: true, StatusCode: 200,
		})
	}

	// Trigger automatic early reset handler for Gemini weekly ONLY.
	hub.handleUpstreamQuotaReset(ctx, acc.ID, acc.Email, resets)

	upModels := []UpstreamModelMeta{
		{ID: "gemini-4-neon-high", Family: "gemini"},
		{ID: "claude-opus-5-5-high", Family: "claude"},
	}
	snap := hub.Quota().SnapshotUserQuota(hub.GetConfig(), alice, upModels)
	var gemW, claW int64 = -1, -1
	for _, q := range snap.Quotas {
		if q.Family == "gemini" && q.Window == WindowWeekly {
			gemW = q.UsedTokens
		}
		if q.Family == "claude" && q.Window == WindowWeekly {
			claW = q.UsedTokens
		}
	}
	if gemW != 0 {
		t.Fatalf("expected gemini weekly auto-reset to 0, got %d", gemW)
	}
	if claW <= 0 {
		t.Fatalf("expected claude weekly to remain untouched (>0), got %d", claW)
	}
}
