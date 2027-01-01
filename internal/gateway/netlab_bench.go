package gateway

import (
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptrace"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/RezaRashidi/antigravity-suite-manager/internal/netprobe"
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

	// Stage 1: Encrypted DNS (DoH) + 4-signal Fake-IP detection & connectivity preflight.
	setNetLabStage(1, 4, "Resolving Encrypted DNS (DoH) & checking for Fake-IP pools...")
	var diag netprobe.DiagResult
	var dnsSummary NetLabDNSSummary
	var preWG sync.WaitGroup
	preWG.Add(2)
	go func() {
		defer preWG.Done()
		rep := d.discoverForStatusPoll()
		diag = netprobe.DiagnoseConnectivity(ctx, netprobe.DiagInput{
			Mode:            mode,
			ActiveProxy:     savedURL,
			Report:          rep,
			UpstreamOK:      false,
			SkipExternalWAN: os.Getenv("ANTIGRAVITY_TEST") == "1",
		})
	}()
	go func() {
		defer preWG.Done()
		dnsSummary = probeEncryptedDNSAndFakeIP(ctx, targetURL, proxyForTest, allowLoopback, insecureTLS, req)
	}()
	preWG.Wait()

	// Stage 2: Cold & Warm HTTP/2 vs HTTP/1.1 handshake + protocol downgrade & 403 checks.
	setNetLabStage(2, 4, "Probing TCP, TLS, HTTP/2 vs HTTP/1.1 (cold & warm keep-alive)...")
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

	finalizeDNSAndHopSignals(&dnsSummary, &h2Summary, &h1Summary)

	if h2Summary.GeoBlocked || h1Summary.GeoBlocked {
		diag.State = netprobe.DiagVPNTunnelDown
		diag.SubReason = "vpn_exit_blocked_403"
		diag.Summary = "VPN exit IP blocked by Google (HTTP 403) — switch VPN server/location"
		diag.LANUp = true
		diag.WANUp = true
	} else if h2Summary.Succeeded > 0 || h1Summary.Succeeded > 0 {
		diag.State = netprobe.DiagOK
		diag.LANUp = true
		diag.WANUp = true
		diag.Summary = "Connected"
	}

	// Stage 3: Realistic Chat POST (12 KB), optional Live AI stream, genuine Stream & WSS probes.
	stage3Label := "Testing 12 KB chat POST (MTU), real stream throughput & WebSocket..."
	if req.IncludeLiveAIChat {
		stage3Label = "Testing 12 KB chat POST, live AI stream, download speed & WebSocket..."
	}
	setNetLabStage(3, 4, stage3Label)
	var chatSummary NetLabChatProbeSummary
	var streamSummary NetLabStreamSummary
	var wsSummary NetLabWSSummary
	var endWG sync.WaitGroup

	if req.IncludeChatProbe == nil || *req.IncludeChatProbe {
		endWG.Add(1)
		go func() {
			defer endWG.Done()
			chatSummary = d.runChatShapedProbe(ctx, targetURL, proxyForTest, timeout, allowLoopback, insecureTLS, req, h2Summary.Succeeded+h1Summary.Succeeded)
		}()
	}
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
			wsSummary = runWSResilienceProbe(ctx, req, proxyForTest, allowLoopback, insecureTLS)
		}()
	}
	endWG.Wait()

	// Stage 4: Score metrics & generate optimal resilience recommendations.
	setNetLabStage(4, 4, "Analyzing metrics & computing optimal resilience settings...")
	rec := analyzeNetLabReport(diag, dnsSummary, h2Summary, h1Summary, chatSummary, streamSummary, wsSummary, req)
	return NetLabReport{
		OK:             true,
		RanAt:          time.Now().UnixMilli(),
		DurationMs:     time.Since(started).Milliseconds(),
		RouteLabel:     routeLabel,
		UsedChaos:      req.UseChaos || activeChaosRouterProxyURL() != "",
		ChaosPreset:    req.Chaos.Preset,
		Diag:           diag,
		DNS:            dnsSummary,
		HTTP2:          h2Summary,
		HTTP1:          h1Summary,
		ChatProbe:      chatSummary,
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
	warmVals := make([]int, 0, 2)
	seenErr := map[string]bool{}
	seenCode := map[int]bool{}
	var warmStarted atomic.Bool
	var mu sync.Mutex

	recordErr := func(msg string) {
		msg = trimErrMsg(msg, 110)
		if msg != "" && !seenErr[msg] && len(out.Errors) < 4 {
			seenErr[msg] = true
			out.Errors = append(out.Errors, msg)
		}
	}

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
			// Isolated transport per sample measures genuine cold TCP+TLS handshakes without evicting chat pools.
			cli, cleanup, err := newIsolatedNetLabClient(proxyURL, timeout, allowLoopback, insecureTLS, disableH2, fmt.Sprintf("netlab-p-%t-%d", disableH2, idx))
			if err != nil {
				mu.Lock()
				out.PreHeaderDrops++
				recordErr(err.Error())
				mu.Unlock()
				return
			}
			defer cleanup()

			tcpMs, tlsMs, ttfbMs, status, proto, protoMaj, doErr := executeTimedGET(ctx, cli, targetURL, timeout)
			if doErr != nil {
				mu.Lock()
				out.PreHeaderDrops++
				recordErr(doErr.Error())
				mu.Unlock()
				return
			}

			mu.Lock()
			if status > 0 && !seenCode[status] && len(out.StatusCodes) < 4 {
				seenCode[status] = true
				out.StatusCodes = append(out.StatusCodes, status)
			}
			if proto != "" && out.NegotiatedProto == "" {
				out.NegotiatedProto = proto
			}
			if !disableH2 && strings.HasPrefix(strings.ToLower(targetURL), "https://") && protoMaj > 0 && protoMaj < 2 {
				out.H2Downgraded = true
			}
			tcpVals = append(tcpVals, tcpMs)
			tlsVals = append(tlsVals, tlsMs)
			ttfbVals = append(ttfbVals, ttfbMs)

			var cleanSuccess bool
			switch {
			case status == http.StatusForbidden:
				out.GeoBlocked = true
				out.ProxyOrUpstreamErrors++
				recordErr("HTTP 403 Geo-Blocked by Google (exit IP rejected)")
			case status == http.StatusProxyAuthRequired || status >= 500:
				out.ProxyOrUpstreamErrors++
				recordErr(fmt.Sprintf("HTTP %d proxy/upstream error", status))
			default:
				out.Succeeded++
				cleanSuccess = true
			}
			mu.Unlock()

			// Run 2 warm keep-alive samples on the first healthy connection to compare Warm vs Cold TTFB.
			if cleanSuccess && warmStarted.CompareAndSwap(false, true) {
				for w := 0; w < 2; w++ {
					if ctx.Err() != nil {
						break
					}
					_, _, wTTFB, wStatus, _, _, wErr := executeTimedGET(ctx, cli, targetURL, timeout)
					if wErr == nil && wStatus != http.StatusForbidden && wStatus != http.StatusProxyAuthRequired && wStatus < 500 {
						mu.Lock()
						warmVals = append(warmVals, wTTFB)
						mu.Unlock()
					}
				}
			}
		}(i)
	}
	wg.Wait()

	if samples > 0 {
		out.SuccessRatePct = int(math.Round(float64(out.Succeeded) * 100 / float64(samples)))
	}
	out.TCP = computeLatencyStats(tcpVals)
	out.TLS = computeLatencyStats(tlsVals)
	out.TTFB = computeLatencyStats(ttfbVals)
	if len(warmVals) > 0 {
		out.WarmTTFB = computeLatencyStats(warmVals)
	}
	return out
}

func executeTimedGET(ctx context.Context, cli *http.Client, targetURL string, timeout time.Duration) (tcpMs, tlsMs, ttfbMs, status int, proto string, protoMajor int, err error) {
	var tcpStart, tlsStart, reqStart time.Time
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
	defer cancel()
	req, _ := http.NewRequestWithContext(sCtx, http.MethodGet, targetURL, nil)
	req.Header.Set("Cache-Control", "no-cache")
	reqStart = time.Now()
	resp, doErr := cli.Do(req)
	if doErr != nil {
		return 0, 0, 0, 0, "", 0, doErr
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	_ = resp.Body.Close()
	if ttfbMs <= 0 {
		ttfbMs = int(time.Since(reqStart).Milliseconds())
	}
	return tcpMs, tlsMs, ttfbMs, resp.StatusCode, resp.Proto, resp.ProtoMajor, nil
}
