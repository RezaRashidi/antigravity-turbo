package netlab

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

// RunBenchmark executes the full 4-stage Network Stress Test and Auto-Analysis pipeline.
func RunBenchmark(ctx context.Context, req BenchRequest, opts RunOptions) Report {
	started := time.Now()
	req = SanitizeBenchRequest(req)

	setStage := func(step, total int, stage string) {
		if opts.OnStage != nil {
			opts.OnStage(step, total, stage)
		}
	}

	targetURL := "https://daily-cloudcode-pa.googleapis.com/"
	allowLoopback := false
	insecureTLS := false
	if os.Getenv("ANTIGRAVITY_TEST") == "1" && strings.TrimSpace(req.TestTargetURL) != "" {
		targetURL = strings.TrimSpace(req.TestTargetURL)
		allowLoopback = true
		insecureTLS = true
	}

	baseProxy := strings.TrimSpace(opts.BaseProxy)
	if baseProxy == "" {
		baseProxy = "auto"
	}
	routeLabel := strings.TrimSpace(opts.RouteLabel)
	if routeLabel == "" {
		if strings.EqualFold(baseProxy, "direct") {
			routeLabel = "DIRECT"
		} else if strings.EqualFold(baseProxy, "auto") {
			routeLabel = "Auto Proxy / System"
		} else {
			routeLabel = netprobe.RedactProxyURL(baseProxy)
		}
	}

	proxyForTest := baseProxy
	if req.UseChaos {
		if ch, err := StartChaosProxyWithMode(req.Chaos, baseProxy, routeLabel, allowLoopback, true); err == nil {
			defer ch.Stop()
			proxyForTest = ch.ListenURL()
			routeLabel = fmt.Sprintf("Chaos[%s] -> %s", req.Chaos.Preset, routeLabel)
		}
	} else if strings.TrimSpace(opts.LiveChaosURL) != "" {
		proxyForTest = strings.TrimSpace(opts.LiveChaosURL)
		routeLabel = "Live Chaos Proxy -> " + routeLabel
	}

	// Stage 1: Encrypted DNS (DoH) + 4-signal Fake-IP detection & connectivity preflight.
	setStage(1, 4, "Resolving Encrypted DNS (DoH) & checking for Fake-IP pools...")
	var diag netprobe.DiagResult
	var dnsSummary DNSSummary
	var preWG sync.WaitGroup
	preWG.Add(2)
	go func() {
		defer preWG.Done()
		if opts.DiagFn != nil {
			diag = opts.DiagFn(ctx)
		} else {
			diag = netprobe.DiagResult{State: netprobe.DiagOK, LANUp: true, WANUp: true, Summary: "Checking upstream"}
		}
	}()
	go func() {
		defer preWG.Done()
		dnsSummary = ProbeEncryptedDNSAndFakeIP(ctx, targetURL, proxyForTest, allowLoopback, insecureTLS, req)
	}()
	preWG.Wait()

	// Stage 2: Cold & Warm HTTP/2 vs HTTP/1.1 handshake + protocol downgrade & 403 checks.
	setStage(2, 4, "Probing TCP, TLS, HTTP/2 vs HTTP/1.1 (cold & warm keep-alive)...")
	timeout := time.Duration(req.TimeoutSec) * time.Second
	var h2Summary, h1Summary ProtoSummary
	var protoWG sync.WaitGroup
	protoWG.Add(1)
	go func() {
		defer protoWG.Done()
		h2Summary = ProbeHTTPProtocolSamples(ctx, targetURL, proxyForTest, req.Samples, timeout, allowLoopback, insecureTLS, false)
	}()
	if req.IncludeH2Compare {
		protoWG.Add(1)
		go func() {
			defer protoWG.Done()
			h1Summary = ProbeHTTPProtocolSamples(ctx, targetURL, proxyForTest, req.Samples, timeout, allowLoopback, insecureTLS, true)
		}()
	}
	protoWG.Wait()

	FinalizeDNSAndHopSignals(&dnsSummary, &h2Summary, &h1Summary)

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
	setStage(3, 4, stage3Label)
	var chatSummary ChatProbeSummary
	var streamSummary StreamSummary
	var wsSummary WSSummary
	var endWG sync.WaitGroup

	if req.IncludeChatProbe == nil || *req.IncludeChatProbe {
		endWG.Add(1)
		go func() {
			defer endWG.Done()
			chatSummary = RunChatShapedProbe(ctx, targetURL, proxyForTest, timeout, allowLoopback, insecureTLS, req, h2Summary.Succeeded+h1Summary.Succeeded, opts.LiveAIFn)
		}()
	}
	if req.IncludeStreamTest {
		endWG.Add(1)
		go func() {
			defer endWG.Done()
			streamSummary = RunSustainedStreamProbe(ctx, req, proxyForTest, allowLoopback, insecureTLS, opts.LiveChaosURL, opts.LiveChaosCfg)
		}()
	}
	if req.IncludeWSProbe {
		endWG.Add(1)
		go func() {
			defer endWG.Done()
			wsSummary = RunWSResilienceProbe(ctx, req, proxyForTest, allowLoopback, insecureTLS, opts.LiveChaosURL)
		}()
	}
	endWG.Wait()

	// Stage 4: Score metrics & generate optimal resilience recommendations.
	setStage(4, 4, "Analyzing metrics & computing optimal resilience settings...")
	rec := AnalyzeReport(diag, dnsSummary, h2Summary, h1Summary, chatSummary, streamSummary, wsSummary, req)
	return Report{
		OK:             true,
		RanAt:          time.Now().UnixMilli(),
		DurationMs:     time.Since(started).Milliseconds(),
		RouteLabel:     routeLabel,
		UsedChaos:      req.UseChaos || strings.TrimSpace(opts.LiveChaosURL) != "",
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

// ProbeHTTPProtocolSamples measures cold and warm TCP, TLS, and TTFB distributions for HTTP/2 or HTTP/1.1.
func ProbeHTTPProtocolSamples(ctx context.Context, targetURL, proxyURL string, samples int, timeout time.Duration, allowLoopback, insecureTLS, disableH2 bool) ProtoSummary {
	out := ProtoSummary{Samples: samples}
	tcpVals := make([]int, 0, samples)
	tlsVals := make([]int, 0, samples)
	ttfbVals := make([]int, 0, samples)
	warmVals := make([]int, 0, 2)
	seenErr := map[string]bool{}
	seenCode := map[int]bool{}
	var warmStarted atomic.Bool
	var mu sync.Mutex

	recordErr := func(msg string) {
		msg = TrimErrMsg(msg, 110)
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
			cli, cleanup, err := NewIsolatedClient(proxyURL, timeout, allowLoopback, insecureTLS, disableH2, fmt.Sprintf("netlab-p-%t-%d", disableH2, idx))
			if err != nil {
				mu.Lock()
				out.PreHeaderDrops++
				recordErr(err.Error())
				mu.Unlock()
				return
			}
			defer cleanup()

			tcpMs, tlsMs, ttfbMs, status, proto, protoMaj, doErr := ExecuteTimedGET(ctx, cli, targetURL, timeout)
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

			if cleanSuccess && warmStarted.CompareAndSwap(false, true) {
				for w := 0; w < 2; w++ {
					if ctx.Err() != nil {
						break
					}
					_, _, wTTFB, wStatus, _, _, wErr := ExecuteTimedGET(ctx, cli, targetURL, timeout)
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
	out.TCP = ComputeLatencyStats(tcpVals)
	out.TLS = ComputeLatencyStats(tlsVals)
	out.TTFB = ComputeLatencyStats(ttfbVals)
	if len(warmVals) > 0 {
		out.WarmTTFB = ComputeLatencyStats(warmVals)
	}
	return out
}

// ExecuteTimedGET executes a single traced HTTP GET and returns TCP, TLS, and TTFB timings.
func ExecuteTimedGET(ctx context.Context, cli *http.Client, targetURL string, timeout time.Duration) (tcpMs, tlsMs, ttfbMs, status int, proto string, protoMajor int, err error) {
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
