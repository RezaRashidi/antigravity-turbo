package gateway

import (
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/RezaRashidi/antigravity-suite-manager/internal/egress"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/netprobe"
	"github.com/gorilla/websocket"
)

func (d *DaemonServer) runNetworkLabBenchmark(ctx context.Context, req NetLabBenchRequest) NetLabReport {
	started := time.Now()
	req = sanitizeBenchRequest(req)

	targetURL := "https://daily-cloudcode-pa.googleapis.com/"
	allowLoopback := false
	insecureTLS := false
	if os.Getenv("ANTIGRAVITY_TEST") == "1" && strings.TrimSpace(req.TestTargetURL) != "" {
		targetURL = strings.TrimSpace(req.TestTargetURL)
		allowLoopback = true
		insecureTLS = true
	}

	mode, enabled, savedURL, _ := readCachedProxyConfigFull()
	baseProxy := "auto"
	routeLabel := "Auto Proxy / System"
	if !enabled || mode == "direct" || mode == "tun" {
		baseProxy = "direct"
		routeLabel = strings.ToUpper(mode)
	} else if savedURL != "" {
		baseProxy = savedURL
		routeLabel = netprobe.RedactProxyURL(savedURL)
	}

	proxyForTest := baseProxy
	var tempChaos *chaosProxyInstance
	if req.UseChaos {
		if ch, err := startChaosProxyInstanceWithMode(req.Chaos, baseProxy, routeLabel, allowLoopback, true); err == nil {
			tempChaos = ch
			defer tempChaos.stop()
			proxyForTest = ch.listenURL
			routeLabel = fmt.Sprintf("Chaos[%s] -> %s", req.Chaos.Preset, routeLabel)
		}
	} else if liveChaos := activeChaosRouterProxyURL(); liveChaos != "" {
		proxyForTest = liveChaos
		routeLabel = "Live Chaos Proxy -> " + routeLabel
	}

	setNetLabStage(1, 3, "Probing TCP, TLS, HTTP/2 & HTTP/1.1 latency...")
	rep := d.discoverForStatusPoll()
	diag := netprobe.DiagnoseConnectivity(ctx, netprobe.DiagInput{
		Mode:            mode,
		ActiveProxy:     savedURL,
		Report:          rep,
		UpstreamOK:      false,
		SkipExternalWAN: os.Getenv("ANTIGRAVITY_TEST") == "1",
	})

	timeout := time.Duration(req.TimeoutSec) * time.Second
	var h2Summary, h1Summary NetLabProtoSummary
	var protoWG sync.WaitGroup
	protoWG.Add(1)
	go func() {
		defer protoWG.Done()
		h2Summary = probeHTTPProtocolSamples(ctx, targetURL, proxyForTest, req.Samples, timeout, allowLoopback, insecureTLS, false)
	}()
	if req.IncludeH2Compare {
		protoWG.Add(1)
		go func() {
			defer protoWG.Done()
			h1Summary = probeHTTPProtocolSamples(ctx, targetURL, proxyForTest, req.Samples, timeout, allowLoopback, insecureTLS, true)
		}()
	}
	protoWG.Wait()
	if h2Summary.Succeeded > 0 || h1Summary.Succeeded > 0 {
		diag.State = netprobe.DiagOK
		diag.LANUp = true
		diag.WANUp = true
		diag.Summary = "Connected"
	}

	setNetLabStage(2, 3, "Testing SSE stream endurance & WebSocket reconnect...")
	var streamSummary NetLabStreamSummary
	var wsSummary NetLabWSSummary
	var endWG sync.WaitGroup
	if req.IncludeStreamTest {
		endWG.Add(1)
		go func() {
			defer endWG.Done()
			streamSummary = runSustainedStreamProbe(ctx, req, proxyForTest, allowLoopback, insecureTLS)
		}()
	}
	if req.IncludeWSProbe {
		endWG.Add(1)
		go func() {
			defer endWG.Done()
			wsSummary = runLoopbackWSResilienceProbe(ctx, req)
		}()
	}
	endWG.Wait()

	setNetLabStage(3, 3, "Analyzing metrics & computing optimal tuning...")
	rec := analyzeNetLabReport(diag, h2Summary, h1Summary, streamSummary, wsSummary, req)
	return NetLabReport{
		OK:             true,
		RanAt:          time.Now().UnixMilli(),
		DurationMs:     time.Since(started).Milliseconds(),
		RouteLabel:     routeLabel,
		UsedChaos:      req.UseChaos || activeChaosRouterProxyURL() != "",
		ChaosPreset:    req.Chaos.Preset,
		Diag:           diag,
		HTTP2:          h2Summary,
		HTTP1:          h1Summary,
		Stream:         streamSummary,
		WebSocket:      wsSummary,
		Recommendation: rec,
	}
}

func probeHTTPProtocolSamples(ctx context.Context, targetURL, proxyURL string, samples int, timeout time.Duration, allowLoopback, insecureTLS, disableH2 bool) NetLabProtoSummary {
	out := NetLabProtoSummary{Samples: samples}
	tcpVals := make([]int, 0, samples)
	tlsVals := make([]int, 0, samples)
	ttfbVals := make([]int, 0, samples)
	seenErr := map[string]bool{}
	var mu sync.Mutex

	// Run up to 2 probes concurrently so high-latency Chaos benchmarks stay snappy
	// without overwhelming weak VPN tunnels.
	sem := make(chan struct{}, 2)
	var wg sync.WaitGroup
	for i := 0; i < samples; i++ {
		if ctx.Err() != nil {
			break
		}
		wg.Add(1)
		sem <- struct{}{}
		go func(idx int) {
			defer wg.Done()
			defer func() { <-sem }()
			if ctx.Err() != nil {
				return
			}
			// Use a fresh client per sample so TCP & TLS handshake latencies are genuinely measured.
			cli, err := egress.NewHTTPClientWithOptions(egress.ClientOptions{
				AccountKey:    fmt.Sprintf("netlab-%t-%d-%d", disableH2, idx, time.Now().UnixNano()),
				ProxyURL:      proxyURL,
				AutoProxy:     strings.EqualFold(proxyURL, "auto") || proxyURL == "",
				Timeout:       timeout,
				AllowLoopback: allowLoopback,
				InsecureTLS:   insecureTLS,
				DisableHTTP2:  disableH2,
			})
			if err != nil {
				mu.Lock()
				out.PreHeaderDrops++
				mu.Unlock()
				return
			}
			if tr, ok := cli.Transport.(*http.Transport); ok && tr != nil {
				defer tr.CloseIdleConnections()
			}

			var tcpStart, tlsStart, reqStart time.Time
			var tcpMs, tlsMs, ttfbMs int
			trace := &httptrace.ClientTrace{
				ConnectStart: func(_, _ string) { tcpStart = time.Now() },
				ConnectDone: func(_, _ string, e error) {
					if e == nil && !tcpStart.IsZero() {
						tcpMs = int(time.Since(tcpStart).Milliseconds())
					}
				},
				TLSHandshakeStart: func() { tlsStart = time.Now() },
				TLSHandshakeDone: func(_ tls.ConnectionState, e error) {
					if e == nil && !tlsStart.IsZero() {
						tlsMs = int(time.Since(tlsStart).Milliseconds())
					}
				},
				GotFirstResponseByte: func() {
					if !reqStart.IsZero() {
						ttfbMs = int(time.Since(reqStart).Milliseconds())
					}
				},
			}
			sCtx, cancel := context.WithTimeout(httptrace.WithClientTrace(ctx, trace), timeout)
			req, _ := http.NewRequestWithContext(sCtx, http.MethodGet, targetURL, nil)
			req.Header.Set("Cache-Control", "no-cache")
			reqStart = time.Now()
			resp, doErr := cli.Do(req)
			if doErr != nil {
				cancel()
				msg := strings.TrimSpace(doErr.Error())
				if len(msg) > 110 {
					msg = msg[:110]
				}
				mu.Lock()
				out.PreHeaderDrops++
				if !seenErr[msg] && len(out.Errors) < 4 {
					seenErr[msg] = true
					out.Errors = append(out.Errors, msg)
				}
				mu.Unlock()
				return
			}
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
			_ = resp.Body.Close()
			cancel()
			if ttfbMs <= 0 {
				ttfbMs = int(time.Since(reqStart).Milliseconds())
			}
			mu.Lock()
			out.Succeeded++
			tcpVals = append(tcpVals, tcpMs)
			tlsVals = append(tlsVals, tlsMs)
			ttfbVals = append(ttfbVals, ttfbMs)
			mu.Unlock()
		}(i)
	}
	wg.Wait()

	if samples > 0 {
		out.SuccessRatePct = int(math.Round(float64(out.Succeeded) * 100 / float64(samples)))
	}
	out.TCP = computeLatencyStats(tcpVals)
	out.TLS = computeLatencyStats(tlsVals)
	out.TTFB = computeLatencyStats(ttfbVals)
	return out
}

// runSustainedStreamProbe tests real chunked SSE streaming + retry survival through a local echo
// SSE producer chained through the Chaos Proxy (when enabled) or live target headers+body.
func runSustainedStreamProbe(ctx context.Context, req NetLabBenchRequest, proxyURL string, allowLoopback, insecureTLS bool) NetLabStreamSummary {
	started := time.Now()
	totalWant := int64(req.StreamBytesKB) * 1024
	out := NetLabStreamSummary{Attempted: 3}

	// Spin up an ephemeral loopback SSE producer so sustained streaming never spams Google APIs
	// while still passing through the exact Chaos Proxy pipeline when UseChaos is enabled.
	sseSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		fl, _ := w.(http.Flusher)
		chunk := []byte("data: " + strings.Repeat("x", 1016) + "\n\n")
		var written int64
		for written < totalWant {
			if r.Context().Err() != nil {
				return
			}
			n, err := w.Write(chunk)
			if err != nil {
				return
			}
			if fl != nil {
				fl.Flush()
			}
			written += int64(n)
		}
	}))
	defer sseSrv.Close()

	// Chain local SSE producer through a dedicated loopback Chaos Proxy when chaos is requested.
	streamProxy := ""
	if req.UseChaos {
		if ch, err := startChaosProxyInstanceWithMode(req.Chaos, "direct", "loopback-sse", true, true); err == nil {
			defer ch.stop()
			streamProxy = ch.listenURL
		}
	} else if liveChaos := activeChaosRouterProxyURL(); liveChaos != "" {
		globalChaosMu.RLock()
		cfgCopy := globalChaosInst.cfg
		globalChaosMu.RUnlock()
		if ch, err := startChaosProxyInstanceWithMode(cfgCopy, "direct", "loopback-sse", true, true); err == nil {
			defer ch.stop()
			streamProxy = ch.listenURL
		}
	}

	_ = proxyURL
	_ = allowLoopback
	_ = insecureTLS
	tr := &http.Transport{DisableKeepAlives: true}
	if streamProxy != "" {
		if pu, err := url.Parse(streamProxy); err == nil {
			tr.Proxy = http.ProxyURL(pu)
		}
	}
	defer tr.CloseIdleConnections()
	cli := &http.Client{Transport: tr, Timeout: time.Duration(req.TimeoutSec) * time.Second}

	for attempt := 0; attempt < out.Attempted; attempt++ {
		if ctx.Err() != nil {
			break
		}
		var okAttempt bool
		for retry := 0; retry < 3; retry++ {
			hReq, _ := http.NewRequestWithContext(ctx, http.MethodGet, sseSrv.URL+"/sse", nil)
			resp, err := cli.Do(hReq)
			if err != nil {
				continue
			}
			n, rErr := io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
			out.TotalBytes += n
			if rErr == nil && n >= totalWant {
				okAttempt = true
				if retry > 0 {
					out.RetryRecovered++
				}
				break
			}
			out.MidStreamDrops++
		}
		if okAttempt {
			out.Completed++
		}
	}
	out.DurationMs = time.Since(started).Milliseconds()
	if out.DurationMs > 0 && out.TotalBytes > 0 {
		out.BandwidthKBps = math.Round((float64(out.TotalBytes)/1024.0)/(float64(out.DurationMs)/1000.0)*10) / 10
	}
	return out
}

func runLoopbackWSResilienceProbe(ctx context.Context, req NetLabBenchRequest) NetLabWSSummary {
	out := NetLabWSSummary{Tested: true}
	up := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	var mu sync.Mutex
	dropOnce := req.UseChaos && (req.Chaos.WSDropEverySec > 0 || req.Chaos.DropMidStreamPct > 0 || req.Chaos.DropPreHeaderPct > 0)
	var dropped bool

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		for {
			mt, msg, err := conn.ReadMessage()
			if err != nil {
				return
			}
			if req.UseChaos && req.Chaos.LatencyMs > 0 {
				d := time.Duration(minInt(req.Chaos.LatencyMs, 400)) * time.Millisecond
				if req.Chaos.JitterMs > 0 {
					d += time.Duration(chaosRandIntn(minInt(req.Chaos.JitterMs, 250)+1)) * time.Millisecond
				}
				if !sleepContext(r.Context(), d) {
					return
				}
			}
			mu.Lock()
			shouldDrop := dropOnce && !dropped && strings.Contains(string(msg), "ping-2")
			if shouldDrop {
				dropped = true
			}
			mu.Unlock()
			if shouldDrop {
				_ = conn.Close()
				return
			}
			_ = conn.WriteMessage(mt, msg)
		}
	}))
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
	t0 := time.Now()
	dialer := websocket.Dialer{HandshakeTimeout: 4 * time.Second}
	conn, _, err := dialer.DialContext(ctx, wsURL, nil)
	if err != nil {
		out.Error = err.Error()
		return out
	}
	out.HandshakeMs = int(time.Since(t0).Milliseconds())

	rtts := make([]int, 0, 4)
	for i := 0; i < 4; i++ {
		pt := time.Now()
		_ = conn.SetWriteDeadline(time.Now().Add(3 * time.Second))
		wErr := conn.WriteMessage(websocket.TextMessage, []byte(fmt.Sprintf("ping-%d", i)))
		_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
		_, _, rErr := conn.ReadMessage()
		if wErr != nil || rErr != nil {
			out.SimulatedDrops++
			_ = conn.Close()
			rcStart := time.Now()
			conn2, _, dErr := dialer.DialContext(ctx, wsURL, nil)
			if dErr != nil {
				out.Error = dErr.Error()
				return out
			}
			conn = conn2
			out.ReconnectOk = true
			out.ReconnectMs = int(time.Since(rcStart).Milliseconds())
			continue
		}
		rtts = append(rtts, int(time.Since(pt).Milliseconds()))
	}
	_ = conn.Close()
	if !dropOnce {
		out.ReconnectOk = true
	}
	st := computeLatencyStats(rtts)
	out.PingP50Ms = st.P50Ms
	out.PingJitterMs = st.JitterMs
	return out
}
