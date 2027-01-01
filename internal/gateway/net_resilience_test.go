package gateway

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/RezaRashidi/antigravity-suite-manager/internal/accounts"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/netprobe"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/sharegw"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/usage"
)

type flakyRoundTripper struct {
	failCount atomic.Int32
	attempts  atomic.Int32
	base      http.RoundTripper
}

func (f *flakyRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	n := f.attempts.Add(1)
	if n <= f.failCount.Load() {
		return nil, io.ErrUnexpectedEOF
	}
	return f.base.RoundTrip(req)
}

func TestCloudCodeStreamRetriesTransientNetworkErrorAndPreservesAccountHealth(t *testing.T) {
	tmp := t.TempDir()
	cfgDir := filepath.Join(tmp, "cfg")
	accDir := filepath.Join(cfgDir, "accounts")
	if err := os.MkdirAll(accDir, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ANTIGRAVITY_TEST", "1")
	t.Setenv("HOME", tmp)
	t.Setenv("REAL_HOME", tmp)
	t.Setenv("ANTIGRAVITY_CONFIG_DIR", cfgDir)
	t.Setenv("ANTIGRAVITY_ACCOUNTS_DIR", accDir)
	invalidateProxyConfigCache()
	t.Cleanup(invalidateProxyConfigCache)

	acctJSON := `{"email":"user1@example.com","provider":"google_oauth","access_token":"tok1","refresh_token":"ref1","expiry_timestamp":4102444800,"tier":"Paid Pro","tier_id":"g1-pro-tier","license_status":"ok"}`
	if err := os.WriteFile(filepath.Join(accDir, "user1@example.com.json"), []byte(acctJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(accDir, "bindings.json"), []byte(`{"__active_account":"user1@example.com"}`), 0o600)
	accounts.InvalidateCache()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "data: {\"response\":{\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"resilient-ok\"}]}}]}}\n\n")
	}))
	defer srv.Close()

	rt := &flakyRoundTripper{base: srv.Client().Transport}
	rt.failCount.Store(2)

	d := NewDaemonServer(DaemonOptions{UpstreamOrigin: srv.URL})
	d.upstreamClient = &http.Client{Transport: rt}

	reqBody := map[string]any{
		"model":   "gemini-4-hydrogen-high",
		"request": map[string]any{"contents": []any{map[string]any{"role": "user", "parts": []any{map[string]any{"text": "ping"}}}}},
	}
	rr := doDaemonReq(t, d.Handler(), http.MethodPost, "/v1internal:streamGenerateContent?alt=sse", "", reqBody, nil)
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), "resilient-ok") {
		t.Fatalf("expected 200 SSE recovery after 2 transient drops, got code=%d body=%s", rr.Code, rr.Body.String())
	}
	if got := rt.attempts.Load(); got != 3 {
		t.Fatalf("expected 3 attempts (2 retries + 1 success), got %d", got)
	}
	rawAcc, err := os.ReadFile(filepath.Join(accDir, "user1@example.com.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(rawAcc), `"license_status":"ok"`) {
		t.Fatalf("expected account health preserved on transient retries, got %s", string(rawAcc))
	}
}

func TestEnterpriseUpstreamRetriesTransientTCPDrop(t *testing.T) {
	accDir := setupEnterpriseGatewayEnv(t)
	var hits atomic.Int32
	hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/enterprise/api/me/quota" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"ok":true,"quota":{"username":"alice","allowed_models":["gemini-2.5-pro"]}}`)
			return
		}
		if hits.Add(1) == 1 {
			if hj, ok := w.(http.Hijacker); ok {
				if conn, _, err := hj.Hijack(); err == nil {
					_ = conn.Close()
					return
				}
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"response":{"candidates":[{"content":{"parts":[{"text":"ent-recovered"}]}}]}}`)
	}))
	defer hub.Close()

	entDoc := map[string]any{
		"email":          "enterprise-alice-retry",
		"provider":       "enterprise_hub",
		"base_url":       hub.URL,
		"enterprise_url": hub.URL,
		"allow_lan_http": true,
		"is_primary":     true,
		"license_status": "ok",
		"token":          map[string]any{"access_token": "agy_ent_retry_tok"},
	}
	b, _ := json.Marshal(entDoc)
	_ = os.WriteFile(filepath.Join(accDir, "enterprise-alice-retry.json"), b, 0o600)
	_ = os.WriteFile(filepath.Join(accDir, "bindings.json"), []byte(`{"__active_account":"enterprise-alice-retry"}`), 0o600)
	accounts.InvalidateCache()

	d := NewDaemonServer(DaemonOptions{UsageStore: usage.NewStore()})
	reqBody := map[string]any{
		"model":   "gemini-2.5-pro",
		"request": map[string]any{"contents": []any{map[string]any{"role": "user", "parts": []any{map[string]any{"text": "hi"}}}}},
	}
	rr := doDaemonReq(t, d.Handler(), http.MethodPost, "/v1internal:generateContent", "", reqBody, nil)
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), "ent-recovered") {
		t.Fatalf("expected enterprise retry recovery 200 OK, got code=%d body=%s", rr.Code, rr.Body.String())
	}
	if hits.Load() < 2 {
		t.Fatalf("expected at least 2 upstream hits, got %d", hits.Load())
	}
}

func TestAiCodeGRPCRetriesSmallBufferedRequest(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("ANTIGRAVITY_TEST", "1")
	t.Setenv("HOME", tmp)
	t.Setenv("ANTIGRAVITY_CONFIG_DIR", filepath.Join(tmp, "cfg"))
	t.Setenv("ANTIGRAVITY_ACCOUNTS_DIR", filepath.Join(tmp, "cfg", "accounts"))

	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/grpc")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(append([]byte("OK:"), body...))
	}))
	defer up.Close()

	rt := &flakyRoundTripper{base: up.Client().Transport}
	rt.failCount.Store(1)

	d := NewDaemonServer(DaemonOptions{
		HTTPClient:     &http.Client{Transport: rt},
		UpstreamOrigin: up.URL,
	})

	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:41999/google.gca.aicode.v1alpha1.JetskiRemoteAgentProxyService/Ping", bytes.NewReader([]byte("payload")))
	req.Header.Set("Content-Type", "application/grpc")
	rr := httptest.NewRecorder()
	d.Handler().ServeHTTP(rr, req)

	if rr.Code != http.StatusOK || rr.Body.String() != "OK:payload" {
		t.Fatalf("expected gRPC retry recovery OK:payload, got code=%d body=%q", rr.Code, rr.Body.String())
	}
	if rt.attempts.Load() != 2 {
		t.Fatalf("expected 2 gRPC upstream attempts, got %d", rt.attempts.Load())
	}
}

func TestResilientNetworkConfigAndRegisterWCV(t *testing.T) {
	tmp := t.TempDir()
	cfgDir := filepath.Join(tmp, "cfg")
	if err := os.MkdirAll(cfgDir, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ANTIGRAVITY_TEST", "1")
	t.Setenv("HOME", tmp)
	t.Setenv("REAL_HOME", tmp)
	t.Setenv("ANTIGRAVITY_CONFIG_DIR", cfgDir)
	t.Setenv("ANTIGRAVITY_ACCOUNTS_DIR", filepath.Join(cfgDir, "accounts"))
	invalidateProxyConfigCache()
	t.Cleanup(invalidateProxyConfigCache)

	sh := sharegw.NewServer(sharegw.DefaultConfig())
	d := NewDaemonServer(DaemonOptions{ShareServer: sh})
	tok := d.SessionToken()

	rr := doDaemonReq(t, d.Handler(), http.MethodPost, "/api/multi-account/proxy-config", tok, map[string]any{
		"mode":             "auto",
		"resilientNetwork": true,
	}, nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("POST /api/multi-account/proxy-config failed: %d %s", rr.Code, rr.Body.String())
	}
	if !isResilientNetworkEnabled() {
		t.Fatal("expected isResilientNetworkEnabled() == true after saving resilientNetwork=true")
	}

	getRes := decodeJSONMap(t, doDaemonReq(t, d.Handler(), http.MethodGet, "/api/multi-account/proxy-status", tok, nil, nil))
	cfgMap, _ := getRes["config"].(map[string]any)
	if enabled, _ := cfgMap["resilientNetwork"].(bool); !enabled {
		t.Fatalf("expected GET /api/multi-account/proxy-status config.resilientNetwork=true, got %v", getRes)
	}

	badWCV := doDaemonReq(t, d.Handler(), http.MethodPost, "/api/share/register-wcv", tok, map[string]any{
		"port":  80,
		"token": "short",
	}, nil)
	if badWCV.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid register-wcv payload, got %d", badWCV.Code)
	}
	okWCV := doDaemonReq(t, d.Handler(), http.MethodPost, "/api/share/register-wcv", tok, map[string]any{
		"port":  45123,
		"token": "0123456789abcdef0123456789abcdef",
		"pid":   os.Getpid(),
	}, nil)
	if okWCV.Code != http.StatusOK {
		t.Fatalf("expected 200 for valid register-wcv payload, got %d %s", okWCV.Code, okWCV.Body.String())
	}

	if !isRetryableNetworkErr(nil, errors.New("proxyconnect tcp: dial tcp 127.0.0.1:10809: connection refused")) {
		t.Fatal("expected proxyconnect connection refused classified as retryable")
	}
}

type toggleOutageRoundTripper struct {
	offline  atomic.Bool
	tok1Hits atomic.Int32
	tok2Hits atomic.Int32
	base     http.RoundTripper
}

func (rt *toggleOutageRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	switch req.Header.Get("Authorization") {
	case "Bearer tok1":
		rt.tok1Hits.Add(1)
	case "Bearer tok2":
		rt.tok2Hits.Add(1)
	}
	if rt.offline.Load() {
		return nil, io.EOF
	}
	return rt.base.RoundTrip(req)
}

func TestInternetOutageStopsInsteadOfSwitchingAccountOrCooldown(t *testing.T) {
	tmp := t.TempDir()
	cfgDir := filepath.Join(tmp, "cfg")
	accDir := filepath.Join(cfgDir, "accounts")
	if err := os.MkdirAll(accDir, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ANTIGRAVITY_TEST", "1")
	t.Setenv("HOME", tmp)
	t.Setenv("REAL_HOME", tmp)
	t.Setenv("ANTIGRAVITY_CONFIG_DIR", cfgDir)
	t.Setenv("ANTIGRAVITY_ACCOUNTS_DIR", accDir)
	invalidateProxyConfigCache()
	t.Cleanup(invalidateProxyConfigCache)

	acct1 := `{"email":"user1@example.com","provider":"google_oauth","access_token":"tok1","refresh_token":"ref1","expiry_timestamp":4102444800,"tier":"Paid Ultra","tier_id":"g1-ultra-tier","license_status":"ok"}`
	acct2 := `{"email":"user2@example.com","provider":"google_oauth","access_token":"tok2","refresh_token":"ref2","expiry_timestamp":4102444800,"tier":"Paid Pro","tier_id":"g1-pro-tier","license_status":"ok"}`
	if err := os.WriteFile(filepath.Join(accDir, "user1@example.com.json"), []byte(acct1), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(accDir, "user2@example.com.json"), []byte(acct2), 0o600); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(accDir, "bindings.json"), []byte(`{"__active_account":"user1@example.com"}`), 0o600)
	accounts.InvalidateCache()

	var force429OnTok1 atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if force429OnTok1.Load() && r.Header.Get("Authorization") == "Bearer tok1" {
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = io.WriteString(w, `{"error":{"code":429,"message":"quota exhausted"}}`)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "data: {\"response\":{\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"ok-from-"+r.Header.Get("Authorization")+"\"}]}}]}}\n\n")
	}))
	defer srv.Close()

	rt := &toggleOutageRoundTripper{base: srv.Client().Transport}
	rt.offline.Store(true)

	d := NewDaemonServer(DaemonOptions{UpstreamOrigin: srv.URL})
	d.upstreamClient = &http.Client{Transport: rt}
	tok := d.SessionToken()
	// Pre-seed healthy DiagOK to verify stale DiagOK is cleared on runtime outage.
	d.recordProxyRuntimeSuccess(http.StatusOK)

	reqBody := map[string]any{
		"model":     "gemini-4-neon-xhigh",
		"cascadeId": "cas-outage-stop",
		"request":   map[string]any{"contents": []any{map[string]any{"role": "user", "parts": []any{map[string]any{"text": "hi"}}}}},
	}
	rr := doDaemonReq(t, d.Handler(), http.MethodPost, "/v1internal:streamGenerateContent?alt=sse", "", reqBody, nil)
	if rr.Code == http.StatusOK {
		t.Fatalf("expected error status during internet outage, got 200 body=%s", rr.Body.String())
	}
	if rt.tok2Hits.Load() != 0 {
		t.Fatalf("expected ZERO failover hits to secondary account user2 during outage, got %d", rt.tok2Hits.Load())
	}
	if !d.pool.IsHealthy("user1@example.com") {
		t.Fatal("expected primary account NOT marked in cooldown after network outage")
	}
	// Verify proxy status cleared stale DiagOK.
	ps := decodeJSONMap(t, doDaemonReq(t, d.Handler(), http.MethodGet, "/api/multi-account/proxy-status", tok, nil, nil))
	if ps["vpnStatus"] != "vpn_disconnected" || ps["diagState"] == "ok" {
		t.Fatalf("expected vpn_disconnected and non-ok diagState after outage, got %v", ps)
	}
	// Verify no failover event was emitted.
	evs := decodeJSONMap(t, doDaemonReq(t, d.Handler(), http.MethodGet, "/api/multi-account/events?since=0", tok, nil, nil))
	if list, _ := evs["events"].([]any); len(list) > 0 {
		for _, item := range list {
			if m, _ := item.(map[string]any); m["type"] == "failover" {
				t.Fatalf("unexpected failover UI event during internet outage: %v", m)
			}
		}
	}

	// Internet returns: next turn MUST stay on primary account user1 (tok1), NOT jump to user2.
	rt.offline.Store(false)
	rr2 := doDaemonReq(t, d.Handler(), http.MethodPost, "/v1internal:streamGenerateContent?alt=sse", "", reqBody, nil)
	if rr2.Code != http.StatusOK || !strings.Contains(rr2.Body.String(), "Bearer tok1") {
		t.Fatalf("expected recovery turn to stay on primary user1 (tok1), got code=%d body=%s", rr2.Code, rr2.Body.String())
	}
	if rt.tok2Hits.Load() != 0 {
		t.Fatalf("expected secondary account still untouched after outage recovery, got %d hits", rt.tok2Hits.Load())
	}

	// Contrast: genuine HTTP 429 Quota Exhausted on user1 STILL fails over cleanly to user2.
	force429OnTok1.Store(true)
	rr3 := doDaemonReq(t, d.Handler(), http.MethodPost, "/v1internal:streamGenerateContent?alt=sse", "", reqBody, nil)
	if rr3.Code != http.StatusOK || !strings.Contains(rr3.Body.String(), "Bearer tok2") {
		t.Fatalf("expected genuine 429 to still fail over to user2 (tok2), got code=%d body=%s", rr3.Code, rr3.Body.String())
	}
	if shouldRebindAfterFailover(io.EOF) || shouldRebindAfterFailover(errors.New("read tcp: connection reset by peer")) {
		t.Fatal("expected shouldRebindAfterFailover to return false for transport errors")
	}
}

func TestJSONGeoBlockStopsFailoverAndDirectModeDiagIgnoresUnusedCandidates(t *testing.T) {
	tmp := t.TempDir()
	cfgDir := filepath.Join(tmp, "cfg")
	accDir := filepath.Join(cfgDir, "accounts")
	if err := os.MkdirAll(accDir, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ANTIGRAVITY_TEST", "1")
	t.Setenv("HOME", tmp)
	t.Setenv("REAL_HOME", tmp)
	t.Setenv("ANTIGRAVITY_CONFIG_DIR", cfgDir)
	t.Setenv("ANTIGRAVITY_ACCOUNTS_DIR", accDir)
	_ = os.WriteFile(filepath.Join(cfgDir, "proxy.json"), []byte(`{"mode":"direct","enabled":false,"url":""}`), 0o600)
	invalidateProxyConfigCache()
	t.Cleanup(invalidateProxyConfigCache)

	acct1 := `{"email":"user1@example.com","provider":"google_oauth","access_token":"tok1","refresh_token":"ref1","expiry_timestamp":4102444800,"tier":"Paid Ultra","tier_id":"g1-ultra-tier","license_status":"ok"}`
	acct2 := `{"email":"user2@example.com","provider":"google_oauth","access_token":"tok2","refresh_token":"ref2","expiry_timestamp":4102444800,"tier":"Paid Pro","tier_id":"g1-pro-tier","license_status":"ok"}`
	_ = os.WriteFile(filepath.Join(accDir, "user1@example.com.json"), []byte(acct1), 0o600)
	_ = os.WriteFile(filepath.Join(accDir, "user2@example.com.json"), []byte(acct2), 0o600)
	_ = os.WriteFile(filepath.Join(accDir, "bindings.json"), []byte(`{"__active_account":"user1@example.com"}`), 0o600)
	accounts.InvalidateCache()

	var tok2Hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") == "Bearer tok2" {
			tok2Hits.Add(1)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, `{"error":{"code":400,"message":"User location is not supported for the API use."}}`)
	}))
	defer srv.Close()

	d := NewDaemonServer(DaemonOptions{UpstreamOrigin: srv.URL})
	d.upstreamClient = srv.Client()
	tok := d.SessionToken()

	rr := doDaemonReq(t, d.Handler(), http.MethodPost, "/v1internal:streamGenerateContent?alt=sse", "", map[string]any{
		"model":   "gemini-4-neon-xhigh",
		"request": map[string]any{"contents": []any{map[string]any{"role": "user", "parts": []any{map[string]any{"text": "hi"}}}}},
	}, nil)
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 passthrough for JSON geo-block, got %d body=%s", rr.Code, rr.Body.String())
	}
	if tok2Hits.Load() != 0 {
		t.Fatalf("expected zero failover to user2 on JSON geo-block, got %d", tok2Hits.Load())
	}
	ps := decodeJSONMap(t, doDaemonReq(t, d.Handler(), http.MethodGet, "/api/multi-account/proxy-status", tok, nil, nil))
	if ps["vpnStatus"] != "vpn_disconnected" {
		t.Fatalf("expected vpn_disconnected after JSON geo-block, got %v", ps)
	}

	// Verify buildDiagInput honors mode="direct" even when unrelated local proxy candidates are running.
	diagIn := d.buildDiagInput(netprobe.Report{
		Candidates: []netprobe.Candidate{{URL: "http://127.0.0.1:7890", Running: true}},
	}, 0, "EOF", false)
	if diagIn.ActiveProxy != "direct" {
		t.Fatalf("expected direct mode buildDiagInput ActiveProxy='direct', got %q", diagIn.ActiveProxy)
	}
}
