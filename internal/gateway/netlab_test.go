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
	"github.com/gorilla/websocket"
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
		NetLabDNSSummary{},
		NetLabProtoSummary{Samples: 4, Succeeded: 0},
		NetLabProtoSummary{Samples: 4, Succeeded: 0},
		NetLabChatProbeSummary{},
		NetLabStreamSummary{},
		NetLabWSSummary{},
		NetLabBenchRequest{},
	)
	if offline.Grade != "Offline" || offline.Score != 0 {
		t.Fatalf("expected Offline/0, got %+v", offline)
	}

	geoBlocked := analyzeNetLabReport(
		netprobe.DiagResult{State: netprobe.DiagVPNTunnelDown},
		NetLabDNSSummary{SystemIP: "192.19.2.103", RealIP: "142.250.180.14", DoHProvider: "Cloudflare DoH", FakeIPDetected: true},
		NetLabProtoSummary{Samples: 4, Succeeded: 0, GeoBlocked: true},
		NetLabProtoSummary{Samples: 4, Succeeded: 0, GeoBlocked: true},
		NetLabChatProbeSummary{Tested: true, GeoBlocked: true},
		NetLabStreamSummary{},
		NetLabWSSummary{},
		NetLabBenchRequest{},
	)
	if geoBlocked.Grade != "Blocked" || !strings.Contains(geoBlocked.Headline, "403") {
		t.Fatalf("expected Blocked grade for 403 geo-block, got %+v", geoBlocked)
	}

	fakeIPAndSlowTLS := analyzeNetLabReport(
		netprobe.DiagResult{State: netprobe.DiagOK},
		NetLabDNSSummary{
			TargetHost:     "daily-cloudcode-pa.googleapis.com",
			SystemIP:       "192.19.2.103",
			RealIP:         "142.250.180.14",
			DoHProvider:    "Cloudflare DoH",
			DoHMs:          40,
			FakeIPDetected: true,
			LocalProxyHop:  true,
		},
		NetLabProtoSummary{
			Samples:         4,
			Succeeded:       4,
			SuccessRatePct:  100,
			TCPLocalHop:     true,
			EstimatedRTTMs:  310,
			NegotiatedProto: "HTTP/1.1",
			H2Downgraded:    true,
			TCP:             NetLabLatencyStats{P50Ms: 1},
			TLS:             NetLabLatencyStats{P50Ms: 621, P95Ms: 630},
			TTFB:            NetLabLatencyStats{P50Ms: 794, P95Ms: 810, JitterMs: 14},
		},
		NetLabProtoSummary{Samples: 4, Succeeded: 4, SuccessRatePct: 100, TTFB: NetLabLatencyStats{P50Ms: 798, P95Ms: 810, JitterMs: 17}},
		NetLabChatProbeSummary{Tested: true, PostBytes: 12288, PostOK: false, MTUSuspected: true, PostError: "i/o timeout"},
		NetLabStreamSummary{Mode: "real_vpn", Attempted: 2, Completed: 2, BandwidthKBps: 50},
		NetLabWSSummary{Tested: true, Mode: "real_vpn", Reachable: false, SkippedReason: "Public WSS echo blocked"},
		NetLabBenchRequest{},
	)
	if !fakeIPAndSlowTLS.RecommendedTuning.PreferHTTP1 || fakeIPAndSlowTLS.RecommendedTuning.TLSTimeoutSec < 25 || fakeIPAndSlowTLS.RecommendedTuning.MaxRetries < 4 {
		t.Fatalf("expected PreferHTTP1, TLSTimeoutSec>=25, MaxRetries>=4 on Fake-IP + slow TLS + H2 downgrade + MTU failure, got %+v", fakeIPAndSlowTLS)
	}
	joinedFindings := strings.Join(fakeIPAndSlowTLS.Findings, "\n")
	for _, want := range []string{"192.19.2.103", "142.250.180.14", "Slow TLS handshake", "silently downgraded", "12 KB chat-sized POST"} {
		if !strings.Contains(joinedFindings, want) {
			t.Fatalf("expected finding containing %q, got:\n%s", want, joinedFindings)
		}
	}

	h2Fragile := analyzeNetLabReport(
		netprobe.DiagResult{State: netprobe.DiagOK},
		NetLabDNSSummary{},
		NetLabProtoSummary{Samples: 5, Succeeded: 2, SuccessRatePct: 40, TTFB: NetLabLatencyStats{P50Ms: 1100, P95Ms: 1900, JitterMs: 420}},
		NetLabProtoSummary{Samples: 5, Succeeded: 5, SuccessRatePct: 100, TTFB: NetLabLatencyStats{P50Ms: 450, P95Ms: 700, JitterMs: 120}},
		NetLabChatProbeSummary{Tested: true, PostOK: true, PostUploadMs: 400},
		NetLabStreamSummary{Mode: "chaos_loopback", Attempted: 3, Completed: 2, MidStreamDrops: 2, RetryRecovered: 1},
		NetLabWSSummary{Tested: true, Mode: "chaos_loopback", Reachable: true, SimulatedDrops: 1, ReconnectOk: true, ReconnectMs: 45},
		NetLabBenchRequest{UseChaos: true, Chaos: ChaosConfig{BlackoutMs: 5000}},
	)
	if !h2Fragile.ResilientNetwork || !h2Fragile.RecommendedTuning.PreferHTTP1 {
		t.Fatalf("expected ResilientNetwork=true and PreferHTTP1=true when H1 >> H2, got %+v", h2Fragile)
	}
	if h2Fragile.RecommendedTuning.HeaderTimeoutSec < 65 || h2Fragile.RecommendedTuning.WSGraceSec < 60 || h2Fragile.RecommendedTuning.SSEKeepaliveSec > 12 {
		t.Fatalf("expected blackout/mid-stream extended timeouts & tightened keepalive, got %+v", h2Fragile.RecommendedTuning)
	}
}

func TestNetLabFakeIPDoHChatStreamAndWSRealPaths(t *testing.T) {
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
	t.Cleanup(func() {
		stopGlobalChaosProxy()
		invalidateProxyConfigCache()
		netLabLastMu.Lock()
		netLabLastRes = nil
		netLabLastMu.Unlock()
	})

	// Seed a test account for optional Live AI chat stream probe.
	acctJSON := `{"email":"user1@example.com","provider":"google_oauth","access_token":"tok1","refresh_token":"ref1","expiry_timestamp":4102444800,"tier":"Paid Pro","tier_id":"g1-pro-tier","license_status":"ok"}`
	if err := os.WriteFile(filepath.Join(accDir, "user1@example.com.json"), []byte(acctJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(accDir, "bindings.json"), []byte(`{"__active_account":"user1@example.com"}`), 0o600)
	accounts.InvalidateCache()

	// 1. Mock DoH JSON resolver returning real Google IPv4.
	dohSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/dns-json")
		_, _ = io.WriteString(w, `{"Answer":[{"type":1,"data":"142.250.180.14"}]}`)
	}))
	defer dohSrv.Close()

	// 2. Mock HTTPS/H2 target accepting both GET (cold + warm) and 12 KB POST + SSE streamGenerateContent.
	var sawPostBytes atomic.Int64
	up := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "streamGenerateContent") {
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w, "data: {\"response\":{\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"OK\"}]}}]}}\n\n")
			return
		}
		if r.Method == http.MethodPost {
			b, _ := io.ReadAll(r.Body)
			sawPostBytes.Store(int64(len(b)))
			w.WriteHeader(http.StatusUnauthorized) // realistic unauthenticated CloudCode response
			_, _ = io.WriteString(w, `{"error":"unauthenticated"}`)
			return
		}
		w.WriteHeader(http.StatusNotFound)
		_, _ = io.WriteString(w, `{"error":"not found"}`)
	}))
	up.EnableHTTP2 = true
	up.StartTLS()
	defer up.Close()

	// 3. Mock real-VPN download stream server returning 32 KB chunked bytes.
	streamSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		fl, _ := w.(http.Flusher)
		chunk := []byte(strings.Repeat("a", 4096))
		for i := 0; i < 8; i++ {
			_, _ = w.Write(chunk)
			if fl != nil {
				fl.Flush()
			}
		}
	}))
	defer streamSrv.Close()

	// 4. Mock real-VPN WSS echo server.
	wsUp := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	wsSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := wsUp.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer c.Close()
		// Emit unsolicited banner first to verify ping matcher skips banners cleanly.
		_ = c.WriteMessage(websocket.TextMessage, []byte("Request served by echo-node"))
		for {
			mt, msg, err := c.ReadMessage()
			if err != nil {
				return
			}
			_ = c.WriteMessage(mt, msg)
		}
	}))
	defer wsSrv.Close()
	wsURL := "wss" + strings.TrimPrefix(wsSrv.URL, "https")

	d := NewDaemonServer(DaemonOptions{UpstreamOrigin: up.URL})
	d.upstreamClient = up.Client()
	tok := d.SessionToken()

	rep := decodeJSONMap(t, doDaemonReq(t, d.Handler(), http.MethodPost, "/api/turbo/net-lab/run", tok, map[string]any{
		"samples":           3,
		"timeoutSec":        5,
		"useChaos":          false,
		"includeH2Compare":  true,
		"includeStreamTest": true,
		"includeWSProbe":    true,
		"includeLiveAIChat": true,
		"streamBytesKB":     32,
		"testTargetUrl":     up.URL,
		"testDoHUrl":        dohSrv.URL,
		"testStreamUrl":     streamSrv.URL,
		"testWsUrl":         wsURL,
		"testSystemIp":      "192.19.2.103",
		"testControlIp":     "192.19.2.104",
	}, nil))
	if ok, _ := rep["ok"].(bool); !ok {
		t.Fatalf("benchmark failed: %v", rep)
	}

	dnsMap, _ := rep["dns"].(map[string]any)
	if fake, _ := dnsMap["fakeIpDetected"].(bool); !fake {
		t.Fatalf("expected FakeIPDetected=true for 192.19.2.103, got %v", dnsMap)
	}
	if realIP, _ := dnsMap["realIp"].(string); realIP != "142.250.180.14" {
		t.Fatalf("expected DoH realIp=142.250.180.14, got %v", dnsMap)
	}

	h2Map, _ := rep["http2"].(map[string]any)
	if proto, _ := h2Map["negotiatedProto"].(string); proto != "HTTP/2.0" {
		t.Fatalf("expected HTTP/2.0 negotiatedProto, got %v", h2Map)
	}
	if succ, _ := h2Map["succeeded"].(float64); succ != 3 {
		t.Fatalf("expected 3 HTTP/2 successes on 404 CloudCode probe, got %v", h2Map)
	}

	chatMap, _ := rep["chatProbe"].(map[string]any)
	if postOk, _ := chatMap["postOk"].(bool); !postOk || sawPostBytes.Load() < 12*1024 {
		t.Fatalf("expected 12KB chat POST success, got chat=%v sawBytes=%d", chatMap, sawPostBytes.Load())
	}
	if liveOk, _ := chatMap["liveAiCompleted"].(bool); !liveOk {
		t.Fatalf("expected opt-in liveAiCompleted=true, got %v", chatMap)
	}

	stMap, _ := rep["stream"].(map[string]any)
	if mode, _ := stMap["mode"].(string); mode != "real_vpn" {
		t.Fatalf("expected stream mode=real_vpn, got %v", stMap)
	}
	if comp, _ := stMap["completed"].(float64); comp != 2 {
		t.Fatalf("expected 2 completed real_vpn stream attempts, got %v", stMap)
	}

	wsMap, _ := rep["websocket"].(map[string]any)
	if mode, _ := wsMap["mode"].(string); mode != "real_vpn" {
		t.Fatalf("expected ws mode=real_vpn, got %v", wsMap)
	}
	if reach, _ := wsMap["reachable"].(bool); !reach {
		t.Fatalf("expected ws reachable=true, got %v", wsMap)
	}
	if rcOk, _ := wsMap["reconnectOk"].(bool); !rcOk {
		t.Fatalf("expected ws reconnectOk=true, got %v", wsMap)
	}

	// 5. Verify 403 Geo-Block target is classified as Blocked (NOT 100% ok).
	geoSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	}))
	defer geoSrv.Close()
	geoRep := decodeJSONMap(t, doDaemonReq(t, d.Handler(), http.MethodPost, "/api/turbo/net-lab/run", tok, map[string]any{
		"samples":           2,
		"timeoutSec":        4,
		"useChaos":          false,
		"includeH2Compare":  false,
		"includeStreamTest": false,
		"includeWSProbe":    true,
		"testTargetUrl":     geoSrv.URL,
		"testWsUrl":         "wss://127.0.0.1:1/unreachable",
	}, nil))
	geoRec, _ := geoRep["recommendation"].(map[string]any)
	if grade, _ := geoRec["grade"].(string); grade != "Blocked" {
		t.Fatalf("expected Blocked grade for 403 target, got %v", geoRec)
	}
	geoWS, _ := geoRep["websocket"].(map[string]any)
	if reach, _ := geoWS["reachable"].(bool); reach {
		t.Fatalf("expected unreachable WSS to report reachable=false, got %v", geoWS)
	}
	if skip, _ := geoWS["skippedReason"].(string); skip == "" {
		t.Fatalf("expected explicit skippedReason on unreachable WSS, got %v", geoWS)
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
