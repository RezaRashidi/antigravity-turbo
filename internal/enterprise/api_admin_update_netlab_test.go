package enterprise

import (
	"bytes"
	"context"
	"encoding/base32"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func testTOTPCode(t *testing.T, base32Secret string, stepOffset int64) string {
	t.Helper()
	raw, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(strings.ToUpper(strings.TrimSpace(base32Secret)))
	if err != nil {
		t.Fatalf("decode totp secret: %v", err)
	}
	return computeTOTPCode(raw, time.Now().UTC().Unix()/30+stepOffset)
}

func loginTestAdmin(t *testing.T, handler http.Handler, totpSecret string) (string, string) {
	t.Helper()
	code := testTOTPCode(t, totpSecret, -1)
	body, _ := json.Marshal(map[string]any{
		"username":  "admin",
		"password":  "SuperStrongAdminPass!2026",
		"totp_code": code,
	})
	req := httptest.NewRequest(http.MethodPost, "https://hub.example.org/enterprise/api/auth/admin/login", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "https://hub.example.org")
	req.Header.Set("X-Forwarded-Proto", "https")
	req.RemoteAddr = "127.0.0.1:41234"
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("admin login failed: %d %s", rec.Code, rec.Body.String())
	}
	var parsed map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &parsed)
	csrf, _ := parsed["csrf_token"].(string)
	wantCookie := SessionCookieNameForRole("admin", true)
	var cookie string
	for _, c := range rec.Result().Cookies() {
		if c.Name == wantCookie {
			cookie = c.Name + "=" + c.Value
		}
	}
	if cookie == "" || csrf == "" {
		t.Fatalf("missing admin cookie or csrf: cookie=%q csrf=%q", cookie, csrf)
	}
	return cookie, csrf
}

func doAdminJSONReq(t *testing.T, handler http.Handler, method, path, cookie, csrf string, payload any) *httptest.ResponseRecorder {
	t.Helper()
	var bodyReader io.Reader
	if payload != nil {
		raw, _ := json.Marshal(payload)
		bodyReader = bytes.NewReader(raw)
	}
	req := httptest.NewRequest(method, "https://hub.example.org"+path, bodyReader)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "https://hub.example.org")
	req.Header.Set("X-Forwarded-Proto", "https")
	if cookie != "" {
		req.Header.Set("Cookie", cookie)
	}
	if csrf != "" {
		req.Header.Set("X-CSRF-Token", csrf)
	}
	req.RemoteAddr = "127.0.0.1:41234"
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

func TestEnterpriseAdminUpdateSecurityAuditAndAssets(t *testing.T) {
	t.Setenv("ANTIGRAVITY_TEST", "1")
	hub, sec := setupTestHub(t, &mockUpstream{})
	h := hub.Handler()

	// 1. Unauthenticated access must fail closed.
	unauth := doAdminJSONReq(t, h, http.MethodGet, "/enterprise/api/admin/update", "", "", nil)
	if unauth.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for unauthenticated /update, got %d", unauth.Code)
	}

	cookie, csrf := loginTestAdmin(t, h, sec)

	// 2. GET /update returns version, pid, writable, cli_command, and status.
	stRec := doAdminJSONReq(t, h, http.MethodGet, "/enterprise/api/admin/update", cookie, csrf, nil)
	if stRec.Code != http.StatusOK {
		t.Fatalf("GET /update failed: %d %s", stRec.Code, stRec.Body.String())
	}
	var st map[string]any
	_ = json.Unmarshal(stRec.Body.Bytes(), &st)
	if ok, _ := st["ok"].(bool); !ok || st["current_version"] == "" || st["cli_command"] == "" {
		t.Fatalf("unexpected /update payload: %v", st)
	}
	if cliCmd, _ := st["cli_command"].(string); !strings.Contains(cliCmd, "systemctl reload antigravity-hub") || !strings.Contains(cliCmd, "--data-dir ") {
		t.Fatalf("expected cli_command to target antigravity-hub with --data-dir, got %q", cliCmd)
	}
	if _, hasProxy := st["update_proxy"]; !hasProxy {
		t.Fatalf("expected update_proxy field in /update payload: %v", st)
	}

	// 3. POST /update/apply and /update/restart MUST reject missing/invalid step-up re-auth.
	noStep := doAdminJSONReq(t, h, http.MethodPost, "/enterprise/api/admin/update/apply", cookie, csrf, map[string]any{
		"force": false,
	})
	if noStep.Code != http.StatusForbidden {
		t.Fatalf("expected 403 step_up_reauth_required on /update/apply without password/TOTP, got %d %s", noStep.Code, noStep.Body.String())
	}
	noStepRestart := doAdminJSONReq(t, h, http.MethodPost, "/enterprise/api/admin/update/restart", cookie, csrf, map[string]any{
		"drain_timeout_sec": 30,
	})
	if noStepRestart.Code != http.StatusForbidden {
		t.Fatalf("expected 403 step_up_reauth_required on /update/restart, got %d", noStepRestart.Code)
	}

	// 4. Valid step-up password + TOTP succeeds cleanly (202 Accepted) and appends verifiable Audit Chain entries.
	code0 := testTOTPCode(t, sec, 0)
	applyRec := doAdminJSONReq(t, h, http.MethodPost, "/enterprise/api/admin/update/apply", cookie, csrf, map[string]any{
		"drain_timeout_sec": 45,
		"step_up_password":  "SuperStrongAdminPass!2026",
		"step_up_totp":      code0,
	})
	if applyRec.Code != http.StatusAccepted {
		t.Fatalf("expected 202 on valid step-up /update/apply, got %d %s", applyRec.Code, applyRec.Body.String())
	}

	// 5. Concurrent update guard returns 409 Conflict when updateRunning is true.
	hub.updateMu.Lock()
	hub.updateRunning = true
	hub.updateMu.Unlock()
	code1 := testTOTPCode(t, sec, 1)
	conflictRec := doAdminJSONReq(t, h, http.MethodPost, "/enterprise/api/admin/update/apply", cookie, csrf, map[string]any{
		"step_up_password": "SuperStrongAdminPass!2026",
		"step_up_totp":     code1,
	})
	hub.updateMu.Lock()
	hub.updateRunning = false
	hub.updateMu.Unlock()
	if conflictRec.Code != http.StatusConflict {
		t.Fatalf("expected 409 Conflict when update already running, got %d", conflictRec.Code)
	}

	// 6. Restart with step-up returns 202 and Audit Chain remains cryptographically intact.
	cfgReset := hub.GetConfig()
	cfgReset.AdminLastTOTPStep = 0
	_ = hub.SaveConfig(context.Background(), cfgReset)
	restartRec := doAdminJSONReq(t, h, http.MethodPost, "/enterprise/api/admin/update/restart", cookie, csrf, map[string]any{
		"drain_timeout_sec": 30,
		"step_up_password":  "SuperStrongAdminPass!2026",
		"step_up_totp":      code0,
	})
	if restartRec.Code != http.StatusAccepted {
		t.Fatalf("expected 202 on /update/restart, got %d %s", restartRec.Code, restartRec.Body.String())
	}
	if _, brokenID, vErr := hub.Audit().VerifyAuditChain(context.Background()); vErr != nil {
		t.Fatalf("audit chain broken at %d: %v", brokenID, vErr)
	}

	// 7. Embedded Admin UI assets include admin_updates.js and admin_netlab.js with cache-busted versions.
	htmlRec := doAdminJSONReq(t, h, http.MethodGet, "/enterprise/admin", cookie, csrf, nil)
	if htmlRec.Code != http.StatusOK || !strings.Contains(htmlRec.Body.String(), "admin_updates.js?v=") || !strings.Contains(htmlRec.Body.String(), "admin_netlab.js?v=") {
		t.Fatalf("admin.html missing versioned update/netlab script tags: %d", htmlRec.Code)
	}
	for _, asset := range []string{"/enterprise/assets/admin_updates.js", "/enterprise/assets/admin_netlab.js"} {
		aRec := doAdminJSONReq(t, h, http.MethodGet, asset, cookie, csrf, nil)
		if aRec.Code != http.StatusOK || aRec.Body.Len() < 1000 {
			t.Fatalf("expected 200 for %s, got %d len=%d", asset, aRec.Code, aRec.Body.Len())
		}
	}

	// 8. /enterprise/healthz reports version, pid, draining, zero_downtime.
	hzRec := doAdminJSONReq(t, h, http.MethodGet, "/enterprise/healthz", "", "", nil)
	if hzRec.Code != http.StatusOK || !strings.Contains(hzRec.Body.String(), `"version"`) || !strings.Contains(hzRec.Body.String(), `"pid"`) {
		t.Fatalf("unexpected /enterprise/healthz: %d %s", hzRec.Code, hzRec.Body.String())
	}
}

func TestEnterpriseAdminNetLabAsyncBenchSSRFAndTuning(t *testing.T) {
	t.Setenv("ANTIGRAVITY_TEST", "1")
	hub, sec := setupTestHub(t, &mockUpstream{})
	h := hub.Handler()

	// Unauthenticated netlab state fails closed.
	if unauth := doAdminJSONReq(t, h, http.MethodGet, "/enterprise/api/admin/netlab/state", "", "", nil); unauth.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for unauth netlab state, got %d", unauth.Code)
	}
	cookie, csrf := loginTestAdmin(t, h, sec)

	// SSRF protection: link-local metadata IP as draft proxy is rejected.
	ssrfRec := doAdminJSONReq(t, h, http.MethodPost, "/enterprise/api/admin/netlab/run", cookie, csrf, map[string]any{
		"route_source": "draft",
		"proxy": map[string]any{
			"mode": "http",
			"host": "169.254.169.254",
			"port": 80,
		},
	})
	if ssrfRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 rejecting link-local proxy IP, got %d %s", ssrfRec.Code, ssrfRec.Body.String())
	}

	// Local mock DoH & HTTPS/H2 upstream for zero-external-network end-to-end async benchmark.
	dohSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/dns-json")
		_, _ = io.WriteString(w, `{"Answer":[{"type":1,"data":"142.250.180.14"}]}`)
	}))
	defer dohSrv.Close()

	upSrv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, `{"ok":true}`)
	}))
	upSrv.EnableHTTP2 = true
	upSrv.StartTLS()
	defer upSrv.Close()

	// Start async benchmark (must return 202 immediately, preventing Nginx 30s 504 timeouts).
	runRec := doAdminJSONReq(t, h, http.MethodPost, "/enterprise/api/admin/netlab/run", cookie, csrf, map[string]any{
		"route_source": "active",
		"bench": map[string]any{
			"samples":           2,
			"timeoutSec":        5,
			"includeH2Compare":  true,
			"includeChatProbe":  true,
			"includeStreamTest": true,
			"includeWSProbe":    true,
			"includeLiveAIChat": true,
			"streamBytesKB":     16,
			"testTargetUrl":     upSrv.URL,
			"testDoHUrl":        dohSrv.URL,
			"testSystemIp":      "198.18.19.26",
			"testControlIp":     "198.18.19.99",
		},
	})
	if runRec.Code != http.StatusAccepted {
		t.Fatalf("expected 202 Accepted on /netlab/run, got %d %s", runRec.Code, runRec.Body.String())
	}

	// Poll /netlab/state until finished.
	var lastResult map[string]any
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		stRec := doAdminJSONReq(t, h, http.MethodGet, "/enterprise/api/admin/netlab/state", cookie, csrf, nil)
		if stRec.Code != http.StatusOK {
			t.Fatalf("GET /netlab/state failed: %d", stRec.Code)
		}
		var body map[string]any
		_ = json.Unmarshal(stRec.Body.Bytes(), &body)
		if running, _ := body["running"].(bool); !running {
			if lr, ok := body["last_result"].(map[string]any); ok {
				lastResult = lr
				break
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	if lastResult == nil {
		t.Fatal("timed out waiting for async enterprise netlab benchmark to finish")
	}
	rep, _ := lastResult["report"].(map[string]any)
	dnsMap, _ := rep["dns"].(map[string]any)
	if fake, _ := dnsMap["fakeIpDetected"].(bool); !fake {
		t.Fatalf("expected Fake-IP detected in enterprise netlab report, got %v", dnsMap)
	}
	chatMap, _ := rep["chatProbe"].(map[string]any)
	if completed, _ := chatMap["liveAiCompleted"].(bool); !completed {
		t.Fatalf("expected live pool AI probe completed via mockUpstream, got %v", chatMap)
	}

	// Tuning save requires Step-Up Re-Auth, updates Config & live isoPool, and records Audit entry.
	noStepTune := doAdminJSONReq(t, h, http.MethodPost, "/enterprise/api/admin/netlab/tuning", cookie, csrf, map[string]any{
		"resilient_network": true,
	})
	if noStepTune.Code != http.StatusForbidden {
		t.Fatalf("expected 403 step-up required on /netlab/tuning, got %d", noStepTune.Code)
	}
	code0 := testTOTPCode(t, sec, 0)
	tuneRec := doAdminJSONReq(t, h, http.MethodPost, "/enterprise/api/admin/netlab/tuning", cookie, csrf, map[string]any{
		"resilient_network": true,
		"tuning": map[string]any{
			"dialTimeoutSec":   28,
			"tlsTimeoutSec":    26,
			"headerTimeoutSec": 60,
			"preferHTTP1":      true,
		},
		"step_up_password": "SuperStrongAdminPass!2026",
		"step_up_totp":     code0,
	})
	if tuneRec.Code != http.StatusOK {
		t.Fatalf("POST /netlab/tuning failed: %d %s", tuneRec.Code, tuneRec.Body.String())
	}
	savedCfg := hub.GetConfig()
	if !savedCfg.ResilientNetwork || savedCfg.NetworkTuning == nil || !savedCfg.NetworkTuning.PreferHTTP1 || savedCfg.NetworkTuning.DialTimeoutSec != 28 {
		t.Fatalf("expected persisted network tuning, got %+v", savedCfg)
	}
	if tr, ok := hub.isoPool.client().Transport.(*http.Transport); !ok || tr.ForceAttemptHTTP2 {
		t.Fatal("expected live isoPool transport to disable HTTP/2 when PreferHTTP1=true")
	}

	// Reset tuning restores defaults cleanly.
	code1 := testTOTPCode(t, sec, 1)
	resetRec := doAdminJSONReq(t, h, http.MethodPost, "/enterprise/api/admin/netlab/tuning", cookie, csrf, map[string]any{
		"reset":            true,
		"step_up_password": "SuperStrongAdminPass!2026",
		"step_up_totp":     code1,
	})
	if resetRec.Code != http.StatusOK {
		t.Fatalf("reset /netlab/tuning failed: %d", resetRec.Code)
	}
	if after := hub.GetConfig(); after.ResilientNetwork || after.NetworkTuning != nil {
		t.Fatalf("expected reset tuning, got %+v", after)
	}
}
