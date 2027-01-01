package netlab

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/RezaRashidi/antigravity-suite-manager/internal/netprobe"
)

func chaosRandIntn(n int) int {
	if n <= 1 {
		return 0
	}
	var b [4]byte
	_, _ = rand.Read(b[:])
	return int(binary.BigEndian.Uint32(b[:]) % uint32(n))
}

func sleepContext(ctx context.Context, d time.Duration) bool {
	if d <= 0 {
		return ctx.Err() == nil
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

// ChaosProxy is an ephemeral loopback HTTP/CONNECT proxy that injects configurable latency,
// jitter, bandwidth throttling, drops, and half-open blackouts for non-invasive stress testing.
type ChaosProxy struct {
	mu            sync.RWMutex
	cfg           ChaosConfig
	ln            net.Listener
	srv           *http.Server
	ctx           context.Context
	cancel        context.CancelFunc
	listenURL     string
	upstreamProxy string
	upstreamLabel string
	allowLoopback bool
	benchmarkMode bool
	startedAt     time.Time
	expiresAt     time.Time
	stopTimer     *time.Timer

	totalConns     atomic.Int64
	droppedPre     atomic.Int64
	droppedMid     atomic.Int64
	blackouts      atomic.Int64
	bytesForwarded atomic.Int64
}

// StartChaosProxy starts a loopback ChaosProxy in standard interactive mode.
func StartChaosProxy(cfg ChaosConfig, upstreamProxy, upstreamLabel string, allowLoopback bool) (*ChaosProxy, error) {
	return StartChaosProxyWithMode(cfg, upstreamProxy, upstreamLabel, allowLoopback, false)
}

// StartChaosProxyWithMode starts a loopback ChaosProxy with optional benchmark-bounded blackout timing.
func StartChaosProxyWithMode(cfg ChaosConfig, upstreamProxy, upstreamLabel string, allowLoopback, benchmarkMode bool) (*ChaosProxy, error) {
	cfg = SanitizeChaosConfig(cfg)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("listen chaos proxy: %w", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	now := time.Now()
	exp := now.Add(time.Duration(cfg.AutoStopMin) * time.Minute)
	inst := &ChaosProxy{
		cfg:           cfg,
		ln:            ln,
		ctx:           ctx,
		cancel:        cancel,
		listenURL:     "http://" + ln.Addr().String(),
		upstreamProxy: strings.TrimSpace(upstreamProxy),
		upstreamLabel: upstreamLabel,
		allowLoopback: allowLoopback,
		benchmarkMode: benchmarkMode,
		startedAt:     now,
		expiresAt:     exp,
	}
	inst.srv = &http.Server{
		Handler:           http.HandlerFunc(inst.handleProxyHTTP),
		ReadHeaderTimeout: 15 * time.Second,
	}
	go func() { _ = inst.srv.Serve(ln) }()
	return inst, nil
}

// SetAutoStop registers a timer callback to auto-stop this ChaosProxy after AutoStopMin.
func (c *ChaosProxy) SetAutoStop(d time.Duration, onExpire func()) {
	if c == nil || d <= 0 {
		return
	}
	c.mu.Lock()
	if c.stopTimer != nil {
		c.stopTimer.Stop()
	}
	c.stopTimer = time.AfterFunc(d, func() {
		c.Stop()
		if onExpire != nil {
			onExpire()
		}
	})
	c.mu.Unlock()
}

// ListenURL returns the http://127.0.0.1:<port> URL of this ChaosProxy.
func (c *ChaosProxy) ListenURL() string {
	if c == nil {
		return ""
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.listenURL
}

// Config returns a copy of this ChaosProxy's active ChaosConfig.
func (c *ChaosProxy) Config() ChaosConfig {
	if c == nil {
		return ChaosConfig{}
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.cfg
}

// ActiveRouterURL returns ListenURL only if ApplyToRouter is true and the proxy has not expired.
func (c *ChaosProxy) ActiveRouterURL() string {
	if c == nil {
		return ""
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	if !c.cfg.ApplyToRouter || c.ctx.Err() != nil || time.Now().After(c.expiresAt) {
		return ""
	}
	return c.listenURL
}

// Stop shuts down the loopback listener and cancels any active impairment sleeps.
func (c *ChaosProxy) Stop() {
	if c == nil {
		return
	}
	c.mu.Lock()
	if c.stopTimer != nil {
		c.stopTimer.Stop()
		c.stopTimer = nil
	}
	c.cancel()
	srv := c.srv
	ln := c.ln
	c.mu.Unlock()
	if srv != nil {
		shCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = srv.Shutdown(shCtx)
		cancel()
	}
	if ln != nil {
		_ = ln.Close()
	}
}

// Status reports live running state and counters for this ChaosProxy.
func (c *ChaosProxy) Status() ChaosStatus {
	if c == nil {
		return ChaosStatus{Config: SanitizeChaosConfig(ChaosConfig{Preset: "iran_weak_vpn", LatencyMs: 700, JitterMs: 1100, BandwidthKBps: 45, DropPreHeaderPct: 18, DropMidStreamPct: 12, BlackoutMs: 2500, WSDropEverySec: 15, AutoStopMin: 10})}
	}
	c.mu.RLock()
	cfg := c.cfg
	lu := c.listenURL
	ul := c.upstreamLabel
	sa := c.startedAt
	ea := c.expiresAt
	running := c.ctx.Err() == nil && time.Now().Before(ea)
	c.mu.RUnlock()
	rem := int(time.Until(ea).Seconds())
	if rem < 0 {
		rem = 0
	}
	return ChaosStatus{
		Running:        running,
		ListenURL:      lu,
		ApplyToRouter:  running && cfg.ApplyToRouter,
		UpstreamLabel:  ul,
		Config:         cfg,
		StartedAt:      sa.UnixMilli(),
		ExpiresAt:      ea.UnixMilli(),
		RemainingSec:   rem,
		TotalConns:     c.totalConns.Load(),
		DroppedPre:     c.droppedPre.Load(),
		DroppedMid:     c.droppedMid.Load(),
		Blackouts:      c.blackouts.Load(),
		BytesForwarded: c.bytesForwarded.Load(),
	}
}

func (c *ChaosProxy) dialUpstreamTarget(ctx context.Context, targetAddr string) (net.Conn, error) {
	dialOpts := netprobe.SafeDialOptions{
		AllowLoopback: c.allowLoopback,
		Timeout:       12 * time.Second,
	}
	up := c.upstreamProxy
	if up == "" || strings.EqualFold(up, "direct") || strings.EqualFold(up, "tun") {
		return netprobe.NewSafeDialContext(dialOpts)(ctx, "tcp", targetAddr)
	}
	if strings.EqualFold(up, "auto") {
		pFn := netprobe.ResolveProxyFunc()
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "https://"+targetAddr, nil)
		pu, err := pFn(req)
		if err != nil || pu == nil {
			return netprobe.NewSafeDialContext(dialOpts)(ctx, "tcp", targetAddr)
		}
		up = pu.String()
	}
	u, err := url.Parse(up)
	if err != nil || u.Host == "" {
		return netprobe.NewSafeDialContext(dialOpts)(ctx, "tcp", targetAddr)
	}
	sc := strings.ToLower(u.Scheme)
	if sc == "socks5" || sc == "socks5h" || sc == "socks" {
		dc, dErr := netprobe.BuildSOCKS5DialContext(u, dialOpts, nil)
		if dErr != nil {
			return nil, dErr
		}
		return dc(ctx, "tcp", targetAddr)
	}
	if sc == "http" || sc == "https" {
		pHost := NormalizedProxyHostPort(u)
		pDial := netprobe.NewSafeDialContext(netprobe.SafeDialOptions{
			AllowLoopback:     true,
			AllowedProxyAddrs: []string{pHost},
			Timeout:           12 * time.Second,
		})
		conn, dErr := pDial(ctx, "tcp", pHost)
		if dErr != nil {
			return nil, dErr
		}
		reqStr := fmt.Sprintf("CONNECT %s HTTP/1.1\r\nHost: %s\r\n\r\n", targetAddr, targetAddr)
		if _, wErr := io.WriteString(conn, reqStr); wErr != nil {
			_ = conn.Close()
			return nil, wErr
		}
		br := bufio.NewReader(conn)
		resp, rErr := http.ReadResponse(br, &http.Request{Method: http.MethodConnect})
		if rErr != nil || resp.StatusCode != http.StatusOK {
			_ = conn.Close()
			if rErr != nil {
				return nil, rErr
			}
			return nil, fmt.Errorf("upstream CONNECT rejected (%d)", resp.StatusCode)
		}
		return conn, nil
	}
	return nil, fmt.Errorf("unsupported upstream proxy scheme %q", sc)
}

func (c *ChaosProxy) handleProxyHTTP(w http.ResponseWriter, r *http.Request) {
	c.totalConns.Add(1)
	c.mu.RLock()
	cfg := c.cfg
	c.mu.RUnlock()

	delayMs := cfg.LatencyMs
	if cfg.JitterMs > 0 {
		delayMs += chaosRandIntn(cfg.JitterMs + 1)
	}
	if !sleepContext(r.Context(), time.Duration(delayMs)*time.Millisecond) {
		return
	}
	if cfg.DropPreHeaderPct > 0 && chaosRandIntn(100) < cfg.DropPreHeaderPct {
		c.droppedPre.Add(1)
		if hj, ok := w.(http.Hijacker); ok {
			if conn, _, err := hj.Hijack(); err == nil {
				_ = conn.Close()
				return
			}
		}
		http.Error(w, "chaos pre-header drop", http.StatusBadGateway)
		return
	}

	if r.Method == http.MethodConnect {
		c.handleConnectTunnel(w, r, cfg)
		return
	}
	c.handlePlainHTTP(w, r, cfg)
}

func (c *ChaosProxy) handleConnectTunnel(w http.ResponseWriter, r *http.Request, cfg ChaosConfig) {
	upConn, err := c.dialUpstreamTarget(r.Context(), r.Host)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	hj, ok := w.(http.Hijacker)
	if !ok {
		_ = upConn.Close()
		http.Error(w, "hijack unsupported", http.StatusInternalServerError)
		return
	}
	cliConn, _, err := hj.Hijack()
	if err != nil {
		_ = upConn.Close()
		return
	}
	_, _ = io.WriteString(cliConn, "HTTP/1.1 200 Connection Established\r\n\r\n")

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		c.pipeWithImpairment(upConn, cliConn, cfg, false)
		_ = upConn.Close()
	}()
	go func() {
		defer wg.Done()
		c.pipeWithImpairment(cliConn, upConn, cfg, true)
		_ = cliConn.Close()
	}()
	wg.Wait()
}

func (c *ChaosProxy) handlePlainHTTP(w http.ResponseWriter, r *http.Request, cfg ChaosConfig) {
	targetHost := r.URL.Host
	if targetHost == "" {
		targetHost = r.Host
	}
	if !strings.Contains(targetHost, ":") {
		if strings.EqualFold(r.URL.Scheme, "https") {
			targetHost += ":443"
		} else {
			targetHost += ":80"
		}
	}
	tr := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return c.dialUpstreamTarget(ctx, targetHost)
		},
		DisableKeepAlives: true,
	}
	defer tr.CloseIdleConnections()
	outReq := r.Clone(r.Context())
	outReq.RequestURI = ""
	if outReq.URL.Scheme == "" {
		outReq.URL.Scheme = "http"
	}
	if outReq.URL.Host == "" {
		outReq.URL.Host = r.Host
	}
	resp, err := tr.RoundTrip(outReq)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()
	for k, vals := range resp.Header {
		for _, v := range vals {
			w.Header().Add(k, v)
		}
	}
	w.WriteHeader(resp.StatusCode)
	fl, _ := w.(http.Flusher)
	buf := make([]byte, 8192)
	var sent int64
	didBlackout := false
	dropMid := cfg.DropMidStreamPct > 0 && chaosRandIntn(100) < cfg.DropMidStreamPct
	for {
		n, rErr := resp.Body.Read(buf)
		if n > 0 {
			if cfg.BandwidthKBps > 0 {
				wait := time.Duration(float64(n) / float64(cfg.BandwidthKBps*1024) * float64(time.Second))
				if !sleepContext(r.Context(), wait) {
					return
				}
			}
			if !didBlackout && cfg.BlackoutMs > 0 && sent >= 2048 {
				didBlackout = true
				boMs := cfg.BlackoutMs
				fire := !c.benchmarkMode
				if c.benchmarkMode {
					fire = c.blackouts.CompareAndSwap(0, 1)
					if boMs > 1500 {
						boMs = 1500
					}
				} else {
					c.blackouts.Add(1)
				}
				if fire && !sleepContext(r.Context(), time.Duration(boMs)*time.Millisecond) {
					return
				}
			}
			if dropMid && sent >= 2048 {
				c.droppedMid.Add(1)
				if hj, ok := w.(http.Hijacker); ok {
					if conn, _, hErr := hj.Hijack(); hErr == nil {
						_ = conn.Close()
					}
				}
				return
			}
			if _, wErr := w.Write(buf[:n]); wErr != nil {
				return
			}
			if fl != nil {
				fl.Flush()
			}
			sent += int64(n)
			c.bytesForwarded.Add(int64(n))
		}
		if rErr != nil {
			return
		}
	}
}

func (c *ChaosProxy) pipeWithImpairment(dst, src net.Conn, cfg ChaosConfig, isDownstream bool) {
	buf := make([]byte, 8192)
	var moved int64
	didBlackout := false
	dropMid := isDownstream && cfg.DropMidStreamPct > 0 && chaosRandIntn(100) < cfg.DropMidStreamPct
	dropAfter := int64(4096 + chaosRandIntn(8192))
	for {
		if c.ctx.Err() != nil {
			return
		}
		n, rErr := src.Read(buf)
		if n > 0 {
			if isDownstream && cfg.BandwidthKBps > 0 {
				wait := time.Duration(float64(n) / float64(cfg.BandwidthKBps*1024) * float64(time.Second))
				if !sleepContext(c.ctx, wait) {
					return
				}
			}
			if isDownstream && !didBlackout && cfg.BlackoutMs > 0 && moved >= 3072 {
				didBlackout = true
				boMs := cfg.BlackoutMs
				fire := !c.benchmarkMode
				if c.benchmarkMode {
					fire = c.blackouts.CompareAndSwap(0, 1)
					if boMs > 1500 {
						boMs = 1500
					}
				} else {
					c.blackouts.Add(1)
				}
				if fire && !sleepContext(c.ctx, time.Duration(boMs)*time.Millisecond) {
					return
				}
			}
			if dropMid && moved >= dropAfter {
				c.droppedMid.Add(1)
				_ = dst.Close()
				_ = src.Close()
				return
			}
			if _, wErr := dst.Write(buf[:n]); wErr != nil {
				return
			}
			moved += int64(n)
			c.bytesForwarded.Add(int64(n))
		}
		if rErr != nil {
			if !errors.Is(rErr, io.EOF) {
				return
			}
			return
		}
	}
}
