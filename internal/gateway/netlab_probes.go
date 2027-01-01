package gateway

import (
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

var defaultRealWSEndpoints = []string{
	"wss://ws.postman-echo.com/raw",
	"wss://echo.websocket.events",
}

// runSustainedStreamProbe measures genuine download stream throughput, chunk arrival jitter,
// and mid-stream drop recovery through the active proxy/VPN (or through the Chaos Proxy when Chaos is active).
func runSustainedStreamProbe(ctx context.Context, req NetLabBenchRequest, proxyURL string, allowLoopback, insecureTLS bool) NetLabStreamSummary {
	useChaosMode := req.UseChaos || activeChaosRouterProxyURL() != ""
	isTest := os.Getenv("ANTIGRAVITY_TEST") == "1"

	if useChaosMode {
		return runChaosLoopbackStreamProbe(ctx, req, "chaos_loopback")
	}
	if isTest && strings.TrimSpace(req.TestStreamURL) == "" {
		return runChaosLoopbackStreamProbe(ctx, req, "test_loopback")
	}

	started := time.Now()
	totalWant := int64(req.StreamBytesKB) * 1024
	if totalWant <= 0 {
		totalWant = 128 * 1024
	}
	out := NetLabStreamSummary{
		Mode:      "real_vpn",
		Attempted: 2,
	}

	candidates := []string{
		fmt.Sprintf("https://speed.cloudflare.com/__down?bytes=%d", totalWant),
		"https://proof.ovh.net/files/1Mb.dat",
	}
	if isTest && strings.TrimSpace(req.TestStreamURL) != "" {
		candidates = []string{strings.TrimSpace(req.TestStreamURL)}
	}

	timeout := maxDuration(time.Duration(req.TimeoutSec)*time.Second, 8*time.Second)
	cli, cleanup, err := newIsolatedNetLabClient(proxyURL, timeout, allowLoopback || isTest, insecureTLS || isTest, false, "netlab-stream")
	if err != nil {
		out.Error = trimErrMsg(err.Error(), 120)
		return out
	}
	defer cleanup()

	var chunkGaps []int
	var lastErr string
	buf := make([]byte, 16*1024)

	for attempt := 0; attempt < out.Attempted; attempt++ {
		if ctx.Err() != nil {
			break
		}
		var okAttempt bool
		for retry := 0; retry < 2; retry++ {
			target := candidates[retry%len(candidates)]
			if u, uErr := url.Parse(target); uErr == nil && u.Hostname() != "" {
				out.TargetHost = u.Hostname()
			}
			aCtx, cancel := context.WithTimeout(ctx, timeout)
			hReq, _ := http.NewRequestWithContext(aCtx, http.MethodGet, target, nil)
			hReq.Header.Set("Cache-Control", "no-cache")
			resp, doErr := cli.Do(hReq)
			if doErr != nil {
				cancel()
				lastErr = doErr.Error()
				out.MidStreamDrops++
				continue
			}
			if resp.StatusCode != http.StatusOK {
				_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1024))
				_ = resp.Body.Close()
				cancel()
				lastErr = fmt.Sprintf("HTTP %d from %s", resp.StatusCode, out.TargetHost)
				out.MidStreamDrops++
				continue
			}

			var got int64
			lastRead := time.Now()
			lim := io.LimitReader(resp.Body, totalWant)
			var readErr error
			for {
				n, rErr := lim.Read(buf)
				if n > 0 {
					now := time.Now()
					if got > 0 {
						chunkGaps = append(chunkGaps, int(now.Sub(lastRead).Milliseconds()))
					}
					lastRead = now
					got += int64(n)
				}
				if rErr == io.EOF {
					break
				}
				if rErr != nil {
					readErr = rErr
					break
				}
			}
			_ = resp.Body.Close()
			cancel()
			out.TotalBytes += got
			if readErr == nil && got >= totalWant {
				okAttempt = true
				if retry > 0 {
					out.RetryRecovered++
				}
				break
			}
			if readErr != nil {
				lastErr = readErr.Error()
			} else {
				lastErr = fmt.Sprintf("short stream (%d/%d bytes)", got, totalWant)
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
	if len(chunkGaps) > 1 {
		out.ChunkJitterMs = computeLatencyStats(chunkGaps).JitterMs
	}
	if out.Completed == 0 && lastErr != "" {
		out.Error = trimErrMsg(lastErr, 120)
	}
	return out
}

func runChaosLoopbackStreamProbe(ctx context.Context, req NetLabBenchRequest, mode string) NetLabStreamSummary {
	started := time.Now()
	totalWant := int64(req.StreamBytesKB) * 1024
	out := NetLabStreamSummary{
		Mode:       mode,
		TargetHost: "127.0.0.1 (Chaos Lab)",
		Attempted:  3,
	}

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

	tr := &http.Transport{DisableKeepAlives: true}
	if streamProxy != "" {
		if pu, err := url.Parse(streamProxy); err == nil {
			tr.Proxy = http.ProxyURL(pu)
		}
	}
	defer tr.CloseIdleConnections()
	cli := &http.Client{Transport: tr, Timeout: time.Duration(req.TimeoutSec) * time.Second}

	var chunkGaps []int
	buf := make([]byte, 8*1024)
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
			var got int64
			lastRead := time.Now()
			var rErr error
			for {
				n, errRead := resp.Body.Read(buf)
				if n > 0 {
					now := time.Now()
					if got > 0 {
						chunkGaps = append(chunkGaps, int(now.Sub(lastRead).Milliseconds()))
					}
					lastRead = now
					got += int64(n)
				}
				if errRead == io.EOF {
					break
				}
				if errRead != nil {
					rErr = errRead
					break
				}
			}
			_ = resp.Body.Close()
			out.TotalBytes += got
			if rErr == nil && got >= totalWant {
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
	if len(chunkGaps) > 1 {
		out.ChunkJitterMs = computeLatencyStats(chunkGaps).JitterMs
	}
	return out
}

// runWSResilienceProbe tests a real external WSS echo through the active proxy/VPN in Real-Network mode,
// or a chaos-impaired loopback WebSocket server when Chaos Mode is active.
func runWSResilienceProbe(ctx context.Context, req NetLabBenchRequest, proxyURL string, allowLoopback, insecureTLS bool) NetLabWSSummary {
	useChaosMode := req.UseChaos || activeChaosRouterProxyURL() != ""
	isTest := os.Getenv("ANTIGRAVITY_TEST") == "1"

	if useChaosMode {
		return runChaosLoopbackWSProbe(ctx, req, "chaos_loopback")
	}
	if isTest && strings.TrimSpace(req.TestWSURL) == "" {
		return runChaosLoopbackWSProbe(ctx, req, "test_loopback")
	}

	out := NetLabWSSummary{
		Tested: true,
		Mode:   "real_vpn",
	}

	endpoints := defaultRealWSEndpoints
	if isTest && strings.TrimSpace(req.TestWSURL) != "" {
		endpoints = []string{strings.TrimSpace(req.TestWSURL)}
	}

	timeout := minDuration(maxDuration(time.Duration(req.TimeoutSec)*time.Second, 5*time.Second), 8*time.Second)
	cli, cleanup, err := newIsolatedNetLabClient(proxyURL, timeout, allowLoopback || isTest, insecureTLS || isTest, true, "netlab-ws")
	if err != nil {
		out.SkippedReason = "Could not configure proxy dialer for WebSocket probe"
		out.Error = trimErrMsg(err.Error(), 120)
		return out
	}
	defer cleanup()

	tr, _ := cli.Transport.(*http.Transport)
	var wsTLS *tls.Config
	if tr != nil && tr.TLSClientConfig != nil {
		wsTLS = tr.TLSClientConfig.Clone()
	}
	dialer := websocket.Dialer{
		HandshakeTimeout: timeout,
		Proxy:            tr.Proxy,
		NetDialContext:   tr.DialContext,
		TLSClientConfig:  wsTLS,
	}

	var conn *websocket.Conn
	var activeURL string
	var lastErr error
	for _, ep := range endpoints {
		if ctx.Err() != nil {
			break
		}
		t0 := time.Now()
		c, _, dErr := dialer.DialContext(ctx, ep, nil)
		if dErr == nil {
			conn = c
			activeURL = ep
			out.HandshakeMs = int(time.Since(t0).Milliseconds())
			if u, uErr := url.Parse(ep); uErr == nil {
				out.TargetHost = u.Hostname()
			}
			break
		}
		lastErr = dErr
	}
	if conn == nil {
		out.Reachable = false
		out.SkippedReason = "Public WSS echo unreachable or blocked by active proxy"
		if lastErr != nil {
			out.Error = trimErrMsg(lastErr.Error(), 120)
		}
		return out
	}

	out.Reachable = true
	rtts := make([]int, 0, 4)
	for i := 0; i < 4; i++ {
		if ctx.Err() != nil {
			break
		}
		payload := fmt.Sprintf("agy-ping-%d", i)
		pt := time.Now()
		_ = conn.SetWriteDeadline(time.Now().Add(4 * time.Second))
		if wErr := conn.WriteMessage(websocket.TextMessage, []byte(payload)); wErr != nil {
			out.Error = trimErrMsg(wErr.Error(), 120)
			break
		}
		matched := false
		for readTry := 0; readTry < 3; readTry++ {
			_ = conn.SetReadDeadline(time.Now().Add(4 * time.Second))
			_, msg, rErr := conn.ReadMessage()
			if rErr != nil {
				out.Error = trimErrMsg(rErr.Error(), 120)
				break
			}
			if strings.Contains(string(msg), payload) {
				matched = true
				break
			}
		}
		if matched {
			rtts = append(rtts, int(time.Since(pt).Milliseconds()))
		}
	}
	_ = conn.Close()

	// Measure genuine close -> fresh reconnect latency through the same proxy.
	rcStart := time.Now()
	if conn2, _, rErr := dialer.DialContext(ctx, activeURL, nil); rErr == nil {
		out.ReconnectOk = true
		out.ReconnectMs = int(time.Since(rcStart).Milliseconds())
		_ = conn2.Close()
	} else {
		out.ReconnectOk = false
		out.Error = trimErrMsg(rErr.Error(), 120)
	}
	st := computeLatencyStats(rtts)
	out.PingP50Ms = st.P50Ms
	out.PingJitterMs = st.JitterMs
	return out
}

func runChaosLoopbackWSProbe(ctx context.Context, req NetLabBenchRequest, mode string) NetLabWSSummary {
	out := NetLabWSSummary{
		Tested:     true,
		Mode:       mode,
		TargetHost: "127.0.0.1 (Chaos Lab)",
		Reachable:  true,
	}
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
		out.Reachable = false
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

func minDuration(a, b time.Duration) time.Duration {
	if a < b {
		return a
	}
	return b
}

func maxDuration(a, b time.Duration) time.Duration {
	if a > b {
		return a
	}
	return b
}
