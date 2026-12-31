package gateway

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/RezaRashidi/antigravity-suite-manager/internal/accounts"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/egress"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/netprobe"
)

func TestNetLabChaosProxyBenchmarkAndTuningEndToEnd(t *testing.T) {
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
	t.Cleanup(func() {
		stopGlobalChaosProxy()
		invalidateProxyConfigCache()
		netLabLastMu.Lock()
		netLabLastRes = nil
		netLabLastMu.Unlock()
	})

	// Local HTTPS + HTTP/2 mock upstream target so zero external network is touched.
	up := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, `{"ok":true}`)
	}))
	up.EnableHTTP2 = true
	up.StartTLS()
	defer up.Close()

	d := NewDaemonServer(DaemonOptions{})
	tok := d.SessionToken()

	// 1. State endpoint returns presets and defaults.
	st := decodeJSONMap(t, doDaemonReq(t, d.Handler(), http.MethodGet, "/api/turbo/net-lab/state", tok, nil, nil))
	if ok, _ := st["ok"].(bool); !ok {
		t.Fatalf("GET /api/turbo/net-lab/state failed: %v", st)
	}
	if presets, _ := st["presets"].([]any); len(presets) < 5 {
		t.Fatalf("expected >=5 chaos presets, got %d", len(presets))
	}

	// 2. Clean benchmark against local TLS/H2 target scores Excellent.
	cleanRep := decodeJSONMap(t, doDaemonReq(t, d.Handler(), http.MethodPost, "/api/turbo/net-lab/run", tok, map[string]any{
		"samples":           3,
		"timeoutSec":        5,
		"useChaos":          false,
		"includeH2Compare":  true,
		"includeStreamTest": true,
		"includeWSProbe":    true,
		"streamBytesKB":     16,
		"testTargetUrl":     up.URL,
	}, nil))
	if ok, _ := cleanRep["ok"].(bool); !ok {
		t.Fatalf("clean benchmark failed: %v", cleanRep)
	}
	rec, _ := cleanRep["recommendation"].(map[string]any)
	if grade, _ := rec["grade"].(string); grade != "Excellent" {
		t.Fatalf("expected Excellent grade on clean local loopback, got %v (full=%v)", rec, cleanRep)
	}

	// 3. Chaos benchmark with heavy BlackoutMs finishes quickly (single capped blackout) and recovers WS cleanly.
	benchStart := time.Now()
	chaosRep := decodeJSONMap(t, doDaemonReq(t, d.Handler(), http.MethodPost, "/api/turbo/net-lab/run", tok, map[string]any{
		"samples":           3,
		"timeoutSec":        6,
		"useChaos":          true,
		"includeH2Compare":  true,
		"includeStreamTest": true,
		"includeWSProbe":    true,
		"streamBytesKB":     16,
		"testTargetUrl":     up.URL,
		"chaos": map[string]any{
			"preset":         "blackout_freeze",
			"latencyMs":      30,
			"jitterMs":       20,
			"blackoutMs":     6000,
			"wsDropEverySec": 10,
			"autoStopMin":    5,
		},
	}, nil))
	if elapsed := time.Since(benchStart); elapsed > 8*time.Second {
		t.Fatalf("chaos benchmark with 6s blackout took too long (%v); expected bounded benchmark blackout", elapsed)
	}
	if used, _ := chaosRep["usedChaos"].(bool); !used {
		t.Fatalf("expected usedChaos=true, got %v", chaosRep)
	}
	chaosRec, _ := chaosRep["recommendation"].(map[string]any)
	chaosTun, _ := chaosRec["recommendedTuning"].(map[string]any)
	if hdrSec, _ := chaosTun["headerTimeoutSec"].(float64); hdrSec < 65 {
		t.Fatalf("expected blackout analyzer to recommend headerTimeoutSec>=65, got %v", chaosTun)
	}
	wsMap, _ := chaosRep["websocket"].(map[string]any)
	if drops, _ := wsMap["simulatedDrops"].(float64); drops < 1 {
		t.Fatalf("expected simulated WS drop during chaos probe, got %v", wsMap)
	}
	if rcOk, _ := wsMap["reconnectOk"].(bool); !rcOk {
		t.Fatalf("expected WS reconnectOk=true after simulated drop, got %v", wsMap)
	}

	// 4. Start live Chaos Proxy with applyToRouter=true without mutating proxy.json, then Stop cleanly.
	startRes := decodeJSONMap(t, doDaemonReq(t, d.Handler(), http.MethodPost, "/api/turbo/net-lab/chaos", tok, map[string]any{
		"action": "start",
		"config": map[string]any{
			"preset":        "flapping_vpn",
			"latencyMs":     50,
			"applyToRouter": true,
			"autoStopMin":   5,
		},
	}, nil))
	chMap, _ := startRes["chaos"].(map[string]any)
	if running, _ := chMap["running"].(bool); !running || activeChaosRouterProxyURL() == "" {
		t.Fatalf("expected active chaos proxy route, got %v url=%q", chMap, activeChaosRouterProxyURL())
	}
	opts := readActiveProxyClientOptions(false)
	if opts.ProxyURL != activeChaosRouterProxyURL() {
		t.Fatalf("expected readActiveProxyClientOptions to route via chaos proxy %q, got %q", activeChaosRouterProxyURL(), opts.ProxyURL)
	}
	_ = doDaemonReq(t, d.Handler(), http.MethodPost, "/api/turbo/net-lab/chaos", tok, map[string]any{"action": "stop"}, nil)
	if activeChaosRouterProxyURL() != "" {
		t.Fatalf("expected chaos router override cleared on stop, got %q", activeChaosRouterProxyURL())
	}

	// 5. Save custom NetworkTuning and verify live propagation + reset.
	tunRes := decodeJSONMap(t, doDaemonReq(t, d.Handler(), http.MethodPost, "/api/turbo/net-lab/tuning", tok, map[string]any{
		"resilientNetwork": true,
		"tuning": map[string]any{
			"dialTimeoutSec":   32,
			"tlsTimeoutSec":    30,
			"headerTimeoutSec": 70,
			"h2IdleSec":        35,
			"h2PingSec":        19,
			"maxRetries":       4,
			"wsGraceSec":       70,
			"sseKeepaliveSec":  10,
			"preferHTTP1":      true,
		},
	}, nil))
	if ok, _ := tunRes["ok"].(bool); !ok {
		t.Fatalf("POST /api/turbo/net-lab/tuning failed: %v", tunRes)
	}
	resOn, eff := readCachedNetworkTuning()
	if !resOn || eff.DialTimeoutSec != 32 || eff.MaxRetries != 4 || eff.WSGraceSec != 70 || eff.SSEKeepaliveSec != 10 || !eff.PreferHTTP1 {
		t.Fatalf("unexpected cached tuning: resOn=%v eff=%+v", resOn, eff)
	}
	if effOpts := readActiveProxyClientOptions(false); !effOpts.DisableHTTP2 {
		t.Fatal("expected PreferHTTP1=true to propagate DisableHTTP2=true into egress options")
	}

	// Reset restores defaults cleanly.
	_ = doDaemonReq(t, d.Handler(), http.MethodPost, "/api/turbo/net-lab/tuning", tok, map[string]any{"reset": true}, nil)
	resAfter, effAfter := readCachedNetworkTuning()
	if resAfter || effAfter.PreferHTTP1 || effAfter.MaxRetries != 2 {
		t.Fatalf("expected reset defaults, got res=%v eff=%+v", resAfter, effAfter)
	}
}

func TestNetLabAnalyzerRecommendations(t *testing.T) {
	offline := analyzeNetLabReport(
		netprobe.DiagResult{State: netprobe.DiagInternetDown, Summary: "ISP down"},
		NetLabProtoSummary{Samples: 4, Succeeded: 0},
		NetLabProtoSummary{Samples: 4, Succeeded: 0},
		NetLabStreamSummary{},
		NetLabWSSummary{},
		NetLabBenchRequest{},
	)
	if offline.Grade != "Offline" || offline.Score != 0 {
		t.Fatalf("expected Offline/0, got %+v", offline)
	}

	h2Fragile := analyzeNetLabReport(
		netprobe.DiagResult{State: netprobe.DiagOK},
		NetLabProtoSummary{Samples: 5, Succeeded: 2, SuccessRatePct: 40, TTFB: NetLabLatencyStats{P50Ms: 1100, P95Ms: 1900, JitterMs: 420}},
		NetLabProtoSummary{Samples: 5, Succeeded: 5, SuccessRatePct: 100, TTFB: NetLabLatencyStats{P50Ms: 450, P95Ms: 700, JitterMs: 120}},
		NetLabStreamSummary{Attempted: 3, Completed: 2, MidStreamDrops: 2, RetryRecovered: 1},
		NetLabWSSummary{Tested: true, SimulatedDrops: 1, ReconnectOk: true, ReconnectMs: 45},
		NetLabBenchRequest{UseChaos: true, Chaos: ChaosConfig{BlackoutMs: 5000}},
	)
	if !h2Fragile.ResilientNetwork || !h2Fragile.RecommendedTuning.PreferHTTP1 {
		t.Fatalf("expected ResilientNetwork=true and PreferHTTP1=true when H1 >> H2, got %+v", h2Fragile)
	}
	if h2Fragile.RecommendedTuning.HeaderTimeoutSec < 65 || h2Fragile.RecommendedTuning.WSGraceSec < 60 || h2Fragile.RecommendedTuning.SSEKeepaliveSec > 12 {
		t.Fatalf("expected blackout/mid-stream extended timeouts & tightened keepalive, got %+v", h2Fragile.RecommendedTuning)
	}
}

func TestCloudCodeStreamRetriesPostHeaderZeroByteDrop(t *testing.T) {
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

	var attempts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := attempts.Add(1)
		if n == 1 {
			// Write HTTP 200 chunked headers, flush 0 body bytes, then abruptly sever TCP socket!
			if hj, ok := w.(http.Hijacker); ok {
				if conn, buf, err := hj.Hijack(); err == nil {
					_, _ = buf.WriteString("HTTP/1.1 200 OK\r\nContent-Type: text/event-stream\r\nTransfer-Encoding: chunked\r\n\r\n")
					_ = buf.Flush()
					_ = conn.Close()
					return
				}
			}
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "data: {\"response\":{\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"zero-byte-recovered\"}]}}]}}\n\n")
	}))
	defer srv.Close()

	d := NewDaemonServer(DaemonOptions{UpstreamOrigin: srv.URL})
	d.upstreamClient = srv.Client()

	reqBody := map[string]any{
		"model":   "gemini-4-hydrogen-high",
		"request": map[string]any{"contents": []any{map[string]any{"role": "user", "parts": []any{map[string]any{"text": "test"}}}}},
	}
	rr := doDaemonReq(t, d.Handler(), http.MethodPost, "/v1internal:streamGenerateContent?alt=sse", "", reqBody, nil)
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), "zero-byte-recovered") {
		t.Fatalf("expected 200 SSE recovery after post-header 0-byte drop, got code=%d body=%s", rr.Code, rr.Body.String())
	}
	if attempts.Load() != 2 {
		t.Fatalf("expected 2 upstream attempts, got %d", attempts.Load())
	}
	_ = egress.NetworkTuning{}
}
