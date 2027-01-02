package enterprise

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestUserActivityLogAuthInvitesConnectionsAndQuota(t *testing.T) {
	hub, totpSec := setupTestHub(t, &mockUpstream{})
	cookies, csrf := loginTestAdminCookies(t, hub, totpSec)
	ctx := context.Background()

	// Configure allowed models and tight 5h quota to test quota/model denial logging too.
	cfg := hub.GetConfig()
	cfg.Baseline.DefaultAllowedModels = []string{"gemini-4-neon-high"}
	if err := hub.SaveConfig(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	alice, err := hub.Store().CreateUser(ctx, CreateUserInput{
		Username: "alice", DisplayName: "Alice", Password: "AlicePassword!2026", UseBaseline: true,
	})
	if err != nil {
		t.Fatal(err)
	}

	postAuth := func(path, ip string, payload any) *httptest.ResponseRecorder {
		b, _ := json.Marshal(payload)
		req := httptest.NewRequest(http.MethodPost, "https://hub.example.org"+path, bytes.NewReader(b))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", "https://hub.example.org")
		req.RemoteAddr = ip + ":54321"
		w := httptest.NewRecorder()
		hub.Handler().ServeHTTP(w, req)
		return w
	}

	// 1. Failed login: wrong password (secret password must NEVER appear in activity log!).
	wrongPw := "WrongSuperSecretPass!9999"
	wBadPw := postAuth("/enterprise/api/auth/login", "198.51.100.10", map[string]any{
		"username": "alice", "password": wrongPw,
	})
	if wBadPw.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for bad password, got %d", wBadPw.Code)
	}

	// 2. Failed login: unknown user.
	wUnk := postAuth("/enterprise/api/auth/login", "198.51.100.11", map[string]any{
		"username": "ghost_user", "password": "SomePassword!2026",
	})
	if wUnk.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for unknown user, got %d", wUnk.Code)
	}

	// 3. Successful portal login + logout.
	wPortal := postAuth("/enterprise/api/auth/login", "198.51.100.12", map[string]any{
		"username": "alice", "password": "AlicePassword!2026", "issue_token": false,
	})
	if wPortal.Code != http.StatusOK {
		t.Fatalf("expected 200 portal login, got %d %s", wPortal.Code, wPortal.Body.String())
	}

	// 4. Successful App/IDE login (issue_token=true) -> bearer connect + IP switch + invalid bearer token.
	wApp := postAuth("/enterprise/api/auth/login", "198.51.100.12", map[string]any{
		"username": "alice", "password": "AlicePassword!2026", "issue_token": true, "device_info": "Linux Desktop",
	})
	if wApp.Code != http.StatusOK {
		t.Fatalf("expected 200 client token login, got %d %s", wApp.Code, wApp.Body.String())
	}
	var appRes struct {
		Token string `json:"token"`
	}
	_ = json.Unmarshal(wApp.Body.Bytes(), &appRes)
	if appRes.Token == "" {
		t.Fatalf("expected issued raw token")
	}

	callQuota := func(tok, ip string) int {
		req := httptest.NewRequest(http.MethodGet, "https://hub.example.org/enterprise/api/me/quota", nil)
		req.Header.Set("Authorization", "Bearer "+tok)
		req.RemoteAddr = ip + ":44444"
		w := httptest.NewRecorder()
		hub.Handler().ServeHTTP(w, req)
		return w.Code
	}
	// First request -> session_start; second same IP -> deduped (0 extra rows); new IP -> ip_changed!
	if code := callQuota(appRes.Token, "198.51.100.12"); code != http.StatusOK {
		t.Fatalf("expected 200 on first bearer call, got %d", code)
	}
	if code := callQuota(appRes.Token, "198.51.100.12"); code != http.StatusOK {
		t.Fatalf("expected 200 on second bearer call, got %d", code)
	}
	if code := callQuota(appRes.Token, "203.0.113.55"); code != http.StatusOK {
		t.Fatalf("expected 200 on switched IP bearer call, got %d", code)
	}
	// Invalid bearer token -> client_auth_failed (raw token never leaked).
	fakeTok := "agy_ent_invalidsecretvalue999999999999"
	if code := callQuota(fakeTok, "203.0.113.99"); code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for fake token, got %d", code)
	}

	// 5. Invite redeem success + replay (invite_used) failure!
	rawInv, _, err := hub.Store().CreateInvite(ctx, alice.ID, "laptop", "admin", 30, false)
	if err != nil {
		t.Fatal(err)
	}
	wInv1 := postAuth("/enterprise/api/auth/invite/redeem", "198.51.100.20", map[string]any{
		"invite_code": rawInv, "device_info": "macOS Laptop",
	})
	if wInv1.Code != http.StatusOK {
		t.Fatalf("expected 200 invite redeem, got %d %s", wInv1.Code, wInv1.Body.String())
	}
	wInv2 := postAuth("/enterprise/api/auth/invite/redeem", "198.51.100.21", map[string]any{
		"invite_code": rawInv, "device_info": "Other PC",
	})
	if wInv2.Code != http.StatusGone {
		t.Fatalf("expected 410 for already-used invite, got %d", wInv2.Code)
	}

	// 6. Unauthenticated access to /user-activity must fail closed with 401.
	wUnauth := httptest.NewRecorder()
	hub.Handler().ServeHTTP(wUnauth, httptest.NewRequest(http.MethodGet, "https://hub.example.org/enterprise/api/admin/user-activity", nil))
	if wUnauth.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for unauth user-activity, got %d", wUnauth.Code)
	}

	// 7. Query full activity log as admin and verify every event + zero secret leakage!
	wAct := doAdminReq(t, hub, cookies, csrf, http.MethodGet, "/enterprise/api/admin/user-activity?limit=100", nil)
	if wAct.Code != http.StatusOK {
		t.Fatalf("GET /user-activity failed: %d %s", wAct.Code, wAct.Body.String())
	}
	rawBody := wAct.Body.String()
	if strings.Contains(rawBody, wrongPw) || strings.Contains(rawBody, appRes.Token) || strings.Contains(rawBody, fakeTok) || strings.Contains(rawBody, rawInv) {
		t.Fatalf("activity log leaked raw password/token/invite secret!")
	}
	var actRes struct {
		OK      bool                `json:"ok"`
		Total   int64               `json:"total"`
		Entries []UserActivityEntry `json:"entries"`
		Summary map[string]int64    `json:"summary"`
	}
	if err := json.Unmarshal(wAct.Body.Bytes(), &actRes); err != nil || !actRes.OK {
		t.Fatalf("decode user-activity: %v %s", err, rawBody)
	}

	seen := map[string]int{}
	for _, e := range actRes.Entries {
		seen[e.EventType+":"+e.Reason]++
	}
	wantKeys := []string{
		"user_login_failed:invalid_password",
		"user_login_failed:unknown_user",
		"user_login:",
		"client_token_login:",
		"client_connected:session_start",
		"client_connected:ip_changed",
		"client_auth_failed:invalid_or_revoked_token",
		"invite_redeem:",
		"invite_redeem_failed:invite_used",
	}
	for _, k := range wantKeys {
		if seen[k] == 0 {
			t.Fatalf("missing expected user activity event %q; got=%v", k, seen)
		}
	}
	// Steady-state same-IP call must NOT duplicate session_start!
	if seen["client_connected:session_start"] != 1 {
		t.Fatalf("expected exactly 1 session_start (steady traffic deduped), got %d", seen["client_connected:session_start"])
	}

	// 8. Verify Failures Only filter + per-user filter + CSV export.
	wFail := doAdminReq(t, hub, cookies, csrf, http.MethodGet, "/enterprise/api/admin/user-activity?group=failures&user_id="+alice.ID, nil)
	if wFail.Code != http.StatusOK {
		t.Fatalf("failures filter failed: %d", wFail.Code)
	}
	var failRes struct {
		Entries []UserActivityEntry `json:"entries"`
	}
	_ = json.Unmarshal(wFail.Body.Bytes(), &failRes)
	if len(failRes.Entries) < 2 {
		t.Fatalf("expected at least 2 failures for alice (invalid_password + invite_used), got %d", len(failRes.Entries))
	}
	for _, e := range failRes.Entries {
		if e.Status != "error" && e.Status != "warn" {
			t.Fatalf("group=failures returned non-failure status %q", e.Status)
		}
	}

	wCSV := doAdminReq(t, hub, cookies, csrf, http.MethodGet, "/enterprise/api/admin/user-activity/export?format=csv", nil)
	if wCSV.Code != http.StatusOK || !strings.Contains(wCSV.Header().Get("Content-Type"), "text/csv") || !strings.Contains(wCSV.Body.String(), "invite_used") {
		t.Fatalf("CSV export failed: code=%d ct=%q", wCSV.Code, wCSV.Header().Get("Content-Type"))
	}

	// 9. Verify retention pruning cleans aged entries cleanly.
	oldTS := time.Now().UTC().AddDate(0, 0, -120).Format(time.RFC3339)
	_, _ = hub.Store().writerDB.ExecContext(ctx, `UPDATE enterprise_user_activity_log SET created_at = ? WHERE event_type = 'user_login'`, oldTS)
	if err := hub.Store().PruneRetention(ctx, 30); err != nil {
		t.Fatalf("PruneRetention: %v", err)
	}
	var left int
	_ = hub.Store().readerDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM enterprise_user_activity_log WHERE event_type = 'user_login'`).Scan(&left)
	if left != 0 {
		t.Fatalf("expected aged user_activity row pruned, got %d remaining", left)
	}
}
