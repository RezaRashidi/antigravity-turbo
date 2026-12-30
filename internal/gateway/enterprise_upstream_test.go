package gateway

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/RezaRashidi/antigravity-suite-manager/internal/accounts"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/redact"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/usage"
)

func setupEnterpriseGatewayEnv(t *testing.T) string {
	t.Helper()
	t.Setenv("ANTIGRAVITY_TEST", "1")
	tmp := t.TempDir()
	cfgDir := filepath.Join(tmp, ".config", "antigravity")
	accDir := filepath.Join(cfgDir, "accounts")
	if err := os.MkdirAll(accDir, 0o700); err != nil {
		t.Fatalf("mkdir accounts: %v", err)
	}
	t.Setenv("HOME", tmp)
	t.Setenv("REAL_HOME", tmp)
	t.Setenv("ANTIGRAVITY_CONFIG_DIR", cfgDir)
	t.Setenv("ANTIGRAVITY_ACCOUNTS_DIR", accDir)
	invalidateExperimentsConfigCache()
	accounts.InvalidateCache()
	accounts.ResetProxyTransportPools()
	t.Cleanup(func() {
		entRefreshWG.Wait()
		invalidateExperimentsConfigCache()
		accounts.InvalidateCache()
		accounts.ResetProxyTransportPools()
		entRefreshMu.Lock()
		clear(entLastRefresh)
		entRefreshMu.Unlock()
	})
	return accDir
}

func TestEnterpriseHubClientProxyHeadersGzipMethodAndExperiments(t *testing.T) {
	accDir := setupEnterpriseGatewayEnv(t)

	var mu sync.Mutex
	var lastMethod, lastAuth, lastCascade, lastEnc string
	var lastDecompressed string
	hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/enterprise/api/me/quota" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"ok":true,"quota":{"username":"alice","org_name":"Example","allowed_models":["gemini-2.5-pro"]}}`))
			return
		}
		enc := r.Header.Get("Content-Encoding")
		mu.Lock()
		lastMethod = r.Method
		lastAuth = r.Header.Get("Authorization")
		lastCascade = r.Header.Get("X-Cascade-Id")
		lastEnc = enc
		mu.Unlock()

		switch r.URL.Path {
		case "/enterprise/v1internal/cascadeNuxes":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"nuxes":[]}`))
		case "/enterprise/v1internal:generateContent":
			var bodyBytes []byte
			if strings.EqualFold(enc, "gzip") {
				gr, err := gzip.NewReader(r.Body)
				if err != nil {
					http.Error(w, "bad gzip: "+err.Error(), http.StatusBadRequest)
					return
				}
				bodyBytes, _ = io.ReadAll(gr)
				_ = gr.Close()
			} else {
				bodyBytes, _ = io.ReadAll(r.Body)
			}
			mu.Lock()
			lastDecompressed = string(bodyBytes)
			mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"response":{"candidates":[]}}`))
		case "/enterprise/v1internal:listExperiments":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer hub.Close()

	entDoc := map[string]any{
		"email":          "enterprise-alice-1234",
		"provider":       "enterprise_hub",
		"base_url":       hub.URL,
		"enterprise_url": hub.URL,
		"allow_lan_http": true,
		"is_primary":     true,
		"license_status": "ok",
		"token":          map[string]any{"access_token": "agy_ent_secret99"},
	}
	b, _ := json.Marshal(entDoc)
	_ = os.WriteFile(filepath.Join(accDir, "enterprise-alice-1234.json"), b, 0o600)
	_ = os.WriteFile(filepath.Join(accDir, "bindings.json"), []byte(`{"__active_account":"enterprise-alice-1234"}`), 0o600)
	accounts.InvalidateCache()

	d := NewDaemonServer(DaemonOptions{UsageStore: usage.NewStore()})

	// 1. Preserve GET method and forward Authorization + X-Cascade-Id.
	getReq := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:41999/v1internal/cascadeNuxes", nil)
	getReq.Header.Set("X-Cascade-Id", "cid-get-1")
	getRec := httptest.NewRecorder()
	d.Handler().ServeHTTP(getRec, getReq)
	if getRec.Code != http.StatusOK {
		t.Fatalf("GET cascadeNuxes status=%d body=%s", getRec.Code, getRec.Body.String())
	}
	mu.Lock()
	gotMethod, gotAuth, gotCascade := lastMethod, lastAuth, lastCascade
	mu.Unlock()
	if gotMethod != http.MethodGet || gotAuth != "Bearer agy_ent_secret99" || gotCascade != "cid-get-1" {
		t.Fatalf("unexpected forwarded GET headers: method=%q auth=%q cid=%q", gotMethod, gotAuth, gotCascade)
	}

	// 2. Outbound gzip compression for >= 8192-byte generation request.
	bigPrompt := strings.Repeat("enterprise context padding block ", 400)
	genPayload, _ := json.Marshal(map[string]any{
		"model":   "gemini-2.5-pro",
		"request": map[string]any{"contents": []any{map[string]any{"role": "user", "parts": []any{map[string]any{"text": bigPrompt}}}}},
	})
	if len(genPayload) < entMinOutboundGzipBytes {
		t.Fatalf("test payload too small: %d", len(genPayload))
	}
	genReq := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:41999/v1internal:generateContent", bytes.NewReader(genPayload))
	genReq.Header.Set("Content-Type", "application/json")
	genReq.Header.Set("X-Cascade-Id", "cid-gen-1")
	genRec := httptest.NewRecorder()
	d.Handler().ServeHTTP(genRec, genReq)
	if genRec.Code != http.StatusOK {
		t.Fatalf("generateContent status=%d body=%s", genRec.Code, genRec.Body.String())
	}
	mu.Lock()
	gotEnc, gotDec := lastEnc, lastDecompressed
	mu.Unlock()
	if gotEnc != "gzip" {
		t.Fatalf("expected outbound Content-Encoding=gzip for %d-byte gen body, got %q", len(genPayload), gotEnc)
	}
	if gotDec != string(genPayload) {
		t.Fatalf("decompressed enterprise payload mismatch")
	}

	// 3. Experiments override injected on 200 :listExperiments from Enterprise Hub.
	expReq := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:41999/v1internal:listExperiments", strings.NewReader(`{}`))
	expReq.Header.Set("Content-Type", "application/json")
	expRec := httptest.NewRecorder()
	d.Handler().ServeHTTP(expRec, expReq)
	if expRec.Code != http.StatusOK || !strings.Contains(expRec.Body.String(), `"boolValue":true`) {
		t.Fatalf("expected local experiments overrides injected for enterprise hub, got %d %s", expRec.Code, expRec.Body.String())
	}
}

func TestEnterpriseCrossProviderIsolationSubagentAndBackground(t *testing.T) {
	accDir := setupEnterpriseGatewayEnv(t)

	var entHits, googleHits atomic.Int32
	entHub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/enterprise/v1internal") {
			entHits.Add(1)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true,"response":{"candidates":[]}}`))
	}))
	defer entHub.Close()

	personalGoogle := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		googleHits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"response":{"candidates":[]}}`))
	}))
	defer personalGoogle.Close()

	// Seed BOTH a personal Google account (configured for backgroundModelRouting + workloadDistribution)
	// AND an active enterprise_hub account.
	_ = os.WriteFile(filepath.Join(accDir, "user1@example.com.json"), []byte(`{
		"email":"user1@example.com",
		"provider":"google_oauth",
		"license_status":"ok",
		"available_model_ids":["gemini-2.5-flash-lite","claude-sonnet-4-6"],
		"token":{"access_token":"ya29.personal_secret_token"}
	}`), 0o600)
	entDoc, _ := json.Marshal(map[string]any{
		"email":          "enterprise-alice-9999",
		"provider":       "enterprise_hub",
		"base_url":       entHub.URL,
		"enterprise_url": entHub.URL,
		"allow_lan_http": true,
		"is_primary":     true,
		"license_status": "ok",
		"token":          map[string]any{"access_token": "agy_ent_isolated_tok"},
	})
	_ = os.WriteFile(filepath.Join(accDir, "enterprise-alice-9999.json"), entDoc, 0o600)
	_ = os.WriteFile(filepath.Join(accDir, "bindings.json"), []byte(`{"__active_account":"enterprise-alice-9999"}`), 0o600)
	_ = os.WriteFile(filepath.Join(accDir, "router_policy.json"), []byte(`{
		"failoverPolicy":"smart",
		"backgroundModelRouting":{"mode":"google","modelId":"gemini-2.5-flash-lite"},
		"subagentRouting":{"enabled":true,"accountEmail":"user1@example.com","modelId":"gemini-2.5-flash-lite"}
	}`), 0o600)
	accounts.InvalidateCache()

	d := NewDaemonServer(DaemonOptions{
		HTTPClient:     personalGoogle.Client(),
		UpstreamOrigin: personalGoogle.URL,
		UsageStore:     usage.NewStore(),
	})

	// Background utility request (flash-lite title/summary) must stay on enterprise_hub.
	bgReq := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:41999/v1internal:generateContent", strings.NewReader(`{"model":"gemini-2.5-flash-lite","request":{"contents":[{"role":"user","parts":[{"text":"Generate a short title"}]}]}}`))
	bgReq.Header.Set("Content-Type", "application/json")
	bgRec := httptest.NewRecorder()
	d.Handler().ServeHTTP(bgRec, bgReq)
	if bgRec.Code != http.StatusOK {
		t.Fatalf("background enterprise RPC failed: %d %s", bgRec.Code, bgRec.Body.String())
	}

	// Subagent-header request must also stay on enterprise_hub.
	subReq := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:41999/v1internal:generateContent", strings.NewReader(`{"model":"claude-sonnet-4-6","request":{"contents":[{"role":"user","parts":[{"text":"subagent task"}]}]}}`))
	subReq.Header.Set("Content-Type", "application/json")
	subReq.Header.Set("X-Antigravity-Subagent", "1")
	subRec := httptest.NewRecorder()
	d.Handler().ServeHTTP(subRec, subReq)
	if subRec.Code != http.StatusOK {
		t.Fatalf("subagent enterprise RPC failed: %d %s", subRec.Code, subRec.Body.String())
	}

	if googleHits.Load() != 0 {
		t.Fatalf("CRITICAL ISOLATION BREACH: personal Google upstream received %d requests while enterprise_hub was active", googleHits.Load())
	}
	if entHits.Load() != 2 {
		t.Fatalf("expected 2 requests to enterprise hub, got %d", entHits.Load())
	}
}

func TestAiCodeGRPCDoesNotLeakPersonalGoogleTokensForNonGoogleProviders(t *testing.T) {
	for _, tc := range []struct {
		name     string
		email    string
		provider string
	}{
		{name: "enterprise_hub", email: "enterprise-alice-4444", provider: "enterprise_hub"},
		{name: "codex_oauth", email: "codex-user1@example.com", provider: "codex_oauth"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			accDir := setupEnterpriseGatewayEnv(t)

			var upHits atomic.Int32
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				upHits.Add(1)
				w.WriteHeader(http.StatusOK)
			}))
			defer up.Close()

			// Personal Google account exists in store.Ordered with valid token.
			_ = os.WriteFile(filepath.Join(accDir, "user1@example.com.json"), []byte(`{
				"email":"user1@example.com",
				"provider":"google_oauth",
				"license_status":"ok",
				"token":{"access_token":"ya29.personal_do_not_steal"}
			}`), 0o600)
			// Active account is non-Google.
			activeDoc, _ := json.Marshal(map[string]any{
				"email":          tc.email,
				"provider":       tc.provider,
				"is_primary":     true,
				"license_status": "ok",
				"token":          map[string]any{"access_token": "provider-token"},
			})
			_ = os.WriteFile(filepath.Join(accDir, tc.email+".json"), activeDoc, 0o600)
			_ = os.WriteFile(filepath.Join(accDir, "bindings.json"), []byte(`{"__active_account":"`+tc.email+`"}`), 0o600)
			accounts.InvalidateCache()

			d := NewDaemonServer(DaemonOptions{
				HTTPClient:     up.Client(),
				UpstreamOrigin: up.URL,
				UsageStore:     usage.NewStore(),
			})

			req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:41999/google.gca.aicode.v1alpha1.JetskiRemoteAgentProxyService/StreamVoice", strings.NewReader("payload"))
			req.Header.Set("Content-Type", "application/grpc")
			rec := httptest.NewRecorder()
			d.Handler().ServeHTTP(rec, req)

			if rec.Code != http.StatusOK {
				t.Fatalf("expected HTTP 200 gRPC frame, got %d", rec.Code)
			}
			if got := rec.Header().Get("Grpc-Status"); got != "12" {
				t.Fatalf("expected Grpc-Status=12 (UNIMPLEMENTED), got %q", got)
			}
			if upHits.Load() != 0 {
				t.Fatalf("CRITICAL: handleAiCodeGRPC dialed upstream (%d hits) while %s was active", upHits.Load(), tc.provider)
			}
		})
	}
}

func TestTriggerEnterpriseQuotaRefreshThrottleAndCap(t *testing.T) {
	setupEnterpriseGatewayEnv(t)

	entRefreshMu.Lock()
	clear(entLastRefresh)
	// Pre-fill 128 stale entries to verify bounded eviction.
	stale := time.Now().Add(-20 * time.Minute)
	for i := 0; i < entRefreshMapMaxEntries; i++ {
		entLastRefresh["enterprise-old-"+string(rune('a'+i%26))+time.Duration(i).String()] = stale
	}
	entRefreshMu.Unlock()

	rec := &accounts.RawAccountRecord{
		Email:       "enterprise-throttle-1",
		Provider:    "enterprise_hub",
		BaseURL:     "http://127.0.0.1:1", // unreachable immediately; test checks map throttling/cap only
		AccessToken: redact.Secret("agy_ent_tok"),
	}
	triggerEnterpriseQuotaRefreshAsync(rec, true)

	entRefreshMu.Lock()
	mapSize := len(entLastRefresh)
	firstTS := entLastRefresh["enterprise-throttle-1"]
	entRefreshMu.Unlock()

	if mapSize > entRefreshMapMaxEntries {
		t.Fatalf("expected entLastRefresh capped <= %d, got %d", entRefreshMapMaxEntries, mapSize)
	}
	if firstTS.IsZero() {
		t.Fatalf("expected entLastRefresh timestamp recorded")
	}

	// Second immediate (429) call within 1s must be throttled (timestamp unchanged).
	time.Sleep(15 * time.Millisecond)
	triggerEnterpriseQuotaRefreshAsync(rec, true)
	entRefreshMu.Lock()
	secondTS := entLastRefresh["enterprise-throttle-1"]
	entRefreshMu.Unlock()
	if !secondTS.Equal(firstTS) {
		t.Fatalf("expected immediate 429 refresh within 1s cooldown to be throttled")
	}
}

func TestEnterpriseProxyTimeoutAndGenRPCClassification(t *testing.T) {
	for _, path := range []string{
		"/v1internal:generateContent",
		"/v1internal:generateCode",
		"/v1internal:transformCode",
		"/v1internal:streamGenerateContent",
	} {
		if !isCloudCodeGenRPC(path) {
			t.Fatalf("expected isCloudCodeGenRPC(%q) == true", path)
		}
		if got := enterpriseProxyTimeout(path, false); got != 0 {
			t.Fatalf("expected non-SSE gen RPC %q to use timeout=0, got %v", path, got)
		}
	}
	if got := enterpriseProxyTimeout("/v1internal:listExperiments", true); got != 0 {
		t.Fatalf("expected SSE RPC to use timeout=0, got %v", got)
	}
	if got := enterpriseProxyTimeout("/v1internal:listExperiments", false); got != 30*time.Second {
		t.Fatalf("expected non-gen non-SSE RPC to keep 30s timeout, got %v", got)
	}
}

func TestEnterpriseProxyGzipInputCacheHeadersErrorsAndSSEFlush(t *testing.T) {
	accDir := setupEnterpriseGatewayEnv(t)

	sseGate := make(chan struct{})
	var mu sync.Mutex
	var gotCascade, gotTraj, gotBody string
	hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/enterprise/api/me/quota":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"ok":true,"quota":{"username":"alice","org_name":"Example"}}`))
		case "/enterprise/v1internal:generateContent":
			raw, _ := io.ReadAll(r.Body)
			if strings.EqualFold(r.Header.Get("Content-Encoding"), "gzip") {
				gr, gErr := gzip.NewReader(bytes.NewReader(raw))
				if gErr == nil {
					raw, _ = io.ReadAll(gr)
					_ = gr.Close()
				}
			}
			mu.Lock()
			gotCascade = r.Header.Get("X-Cascade-Id")
			gotTraj = r.Header.Get("X-Aicode-Trajectory-Id")
			gotBody = string(raw)
			mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Content-Encoding", "gzip")
			w.Header().Set("Retry-After", "42")
			w.Header().Set("X-Request-Id", "req-ent-429")
			w.WriteHeader(http.StatusTooManyRequests)
			gw := gzip.NewWriter(w)
			_, _ = gw.Write([]byte(`{"error":"rate_limited"}`))
			_ = gw.Close()
		case "/enterprise/v1internal:streamGenerateContent":
			w.Header().Set("Content-Type", "text/event-stream")
			w.Header().Set("X-Request-Id", "req-sse-7")
			w.WriteHeader(http.StatusOK)
			if fl, ok := w.(http.Flusher); ok {
				fl.Flush()
			}
			<-sseGate
			_, _ = io.WriteString(w, "data: {\"text\":\"hello\"}\n\n")
			if fl, ok := w.(http.Flusher); ok {
				fl.Flush()
			}
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer hub.Close()

	entDoc, _ := json.Marshal(map[string]any{
		"email":          "enterprise-alice-7777",
		"provider":       "enterprise_hub",
		"base_url":       hub.URL,
		"enterprise_url": hub.URL,
		"allow_lan_http": true,
		"is_primary":     true,
		"license_status": "ok",
		"token":          map[string]any{"access_token": "agy_ent_tok77"},
	})
	_ = os.WriteFile(filepath.Join(accDir, "enterprise-alice-7777.json"), entDoc, 0o600)
	_ = os.WriteFile(filepath.Join(accDir, "bindings.json"), []byte(`{"__active_account":"enterprise-alice-7777"}`), 0o600)
	accounts.InvalidateCache()

	d := NewDaemonServer(DaemonOptions{UsageStore: usage.NewStore()})

	// 1. Gzipped client request body is decoded cleanly, reqMeta.CascadeID & X-Aicode-Trajectory-Id are forwarded,
	// and gzipped 429 response body + Retry-After + X-Request-Id headers are decoded & forwarded.
	plainPayload := `{"model":"gemini-2.5-pro","metadata":{"cascadeId":"cid-from-body-9"},"request":{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}}`
	var gzBuf bytes.Buffer
	gw := gzip.NewWriter(&gzBuf)
	_, _ = gw.Write([]byte(plainPayload))
	_ = gw.Close()

	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:41999/v1internal:generateContent", bytes.NewReader(gzBuf.Bytes()))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Content-Encoding", "gzip")
	req.Header.Set("X-Aicode-Trajectory-Id", "traj-42")
	rec := httptest.NewRecorder()
	d.Handler().ServeHTTP(rec, req)

	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 429, got %d body=%s", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("Retry-After") != "42" || rec.Header().Get("X-Request-Id") != "req-ent-429" {
		t.Fatalf("expected Retry-After=42 and X-Request-Id=req-ent-429, got ra=%q rid=%q", rec.Header().Get("Retry-After"), rec.Header().Get("X-Request-Id"))
	}
	if rec.Body.String() != `{"error":"rate_limited"}` {
		t.Fatalf("expected decoded 429 body, got %q", rec.Body.String())
	}
	mu.Lock()
	c, tr, b := gotCascade, gotTraj, gotBody
	mu.Unlock()
	if c != "cid-from-body-9" || tr != "traj-42" || b != plainPayload {
		t.Fatalf("unexpected forwarded metadata/body: cid=%q traj=%q body=%q", c, tr, b)
	}

	// 2. X-Antigravity-Cascade-Id fallback when body cascadeId and X-Cascade-Id are absent.
	fbReq := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:41999/v1internal:generateContent", strings.NewReader(`{"model":"gemini-2.5-pro"}`))
	fbReq.Header.Set("Content-Type", "application/json")
	fbReq.Header.Set("X-Antigravity-Cascade-Id", "cid-antigravity-fb")
	fbRec := httptest.NewRecorder()
	d.Handler().ServeHTTP(fbRec, fbReq)
	mu.Lock()
	fbCid := gotCascade
	mu.Unlock()
	if fbCid != "cid-antigravity-fb" {
		t.Fatalf("expected X-Antigravity-Cascade-Id fallback, got %q", fbCid)
	}

	// 3. SSE headers must be flushed immediately BEFORE the first upstream chunk arrives.
	gwSrv := httptest.NewServer(d.Handler())
	defer gwSrv.Close()
	sseRespCh := make(chan *http.Response, 1)
	sseErrCh := make(chan error, 1)
	go func() {
		resp, err := gwSrv.Client().Post(gwSrv.URL+"/v1internal:streamGenerateContent?alt=sse", "application/json", strings.NewReader(`{"model":"gemini-2.5-pro"}`))
		if err != nil {
			sseErrCh <- err
			return
		}
		sseRespCh <- resp
	}()
	var sseResp *http.Response
	select {
	case err := <-sseErrCh:
		t.Fatalf("SSE request error: %v", err)
	case sseResp = <-sseRespCh:
	case <-time.After(2 * time.Second):
		close(sseGate)
		t.Fatalf("timed out waiting for immediate SSE header flush before first chunk")
	}
	if sseResp.StatusCode != http.StatusOK || sseResp.Header.Get("X-Request-Id") != "req-sse-7" {
		close(sseGate)
		_ = sseResp.Body.Close()
		t.Fatalf("unexpected SSE headers: status=%d rid=%q", sseResp.StatusCode, sseResp.Header.Get("X-Request-Id"))
	}
	close(sseGate)
	sseBody, _ := io.ReadAll(sseResp.Body)
	_ = sseResp.Body.Close()
	if !strings.Contains(string(sseBody), `data: {"text":"hello"}`) {
		t.Fatalf("expected SSE body chunk, got %q", string(sseBody))
	}
}

func TestEnterpriseProxyRecordsUsageTelemetryAndCacheStats(t *testing.T) {
	accDir := setupEnterpriseGatewayEnv(t)

	hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/enterprise/v1internal:streamGenerateContent":
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w, "data: {\"response\":{\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"thinking\",\"thought\":true}]}}]}}\n\n")
			_, _ = io.WriteString(w, "data: {\"response\":{\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"answer\"}]}}],\"usageMetadata\":{\"promptTokenCount\":250000,\"cachedContentTokenCount\":240000,\"candidatesTokenCount\":1200,\"thoughtsTokenCount\":800}}}\n\n")
		case "/enterprise/api/me/quota":
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"ok":true,"quota":{"username":"alice","quotas":[]}}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer hub.Close()

	entDoc, _ := json.Marshal(map[string]any{
		"email":          "enterprise-alice-8888",
		"provider":       "enterprise_hub",
		"base_url":       hub.URL,
		"enterprise_url": hub.URL,
		"allow_lan_http": true,
		"is_primary":     true,
		"license_status": "ok",
		"token":          map[string]any{"access_token": "agy_ent_tok88"},
	})
	_ = os.WriteFile(filepath.Join(accDir, "enterprise-alice-8888.json"), entDoc, 0o600)
	_ = os.WriteFile(filepath.Join(accDir, "bindings.json"), []byte(`{"__active_account":"enterprise-alice-8888"}`), 0o600)
	accounts.InvalidateCache()

	us := usage.NewStore()
	d := NewDaemonServer(DaemonOptions{UsageStore: us})
	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:41999/v1internal:streamGenerateContent?alt=sse",
		strings.NewReader(`{"model":"gemini-4-neon-high","metadata":{"cascadeId":"cid-ent-tel-1"},"request":{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	d.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 SSE, got %d body=%s", rec.Code, rec.Body.String())
	}
	snap := us.ActiveCascade("cid-ent-tel-1")
	toInt := func(v any) int {
		switch x := v.(type) {
		case int:
			return x
		case int64:
			return int(x)
		case float64:
			return int(x)
		default:
			return -1
		}
	}
	if toInt(snap["lastTurnPromptTokens"]) != 250000 || toInt(snap["lastTurnCacheReadTokens"]) != 240000 || toInt(snap["outputTokens"]) < 1200 || toInt(snap["lastTurnCacheHitPct"]) != 96 {
		t.Fatalf("expected full Enterprise usage telemetry recorded in usageStore, got %+v", snap)
	}
	if snap["provider"] != "enterprise_hub" {
		t.Fatalf("expected provider enterprise_hub, got %v", snap["provider"])
	}
}
