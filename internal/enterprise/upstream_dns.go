package enterprise

import (
	"context"
	"crypto/tls"
	"fmt"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/RezaRashidi/antigravity-suite-manager/internal/dnsresolve"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/egress"
	"golang.org/x/net/http2"
)

// OutboundConfig defines the upstream outbound transport route for Enterprise Hub:
// either direct, an explicit SOCKS5/HTTP proxy, anti-sanction / custom DNS servers, or custom Host SNI IP overrides.
type OutboundConfig struct {
	Mode          string
	Host          string
	Port          int
	Username      string
	Password      string
	DNSServers    []string
	DNSBootstrap  string
	DNSPreferIPv4 bool
	HostIP        string
	HostRules     []string
}

// EffectiveDNSPreferIPv4 returns true unless DNSPreferIPv4 is explicitly set to false.
func (c Config) EffectiveDNSPreferIPv4() bool {
	if c.DNSPreferIPv4 == nil {
		return true
	}
	return *c.DNSPreferIPv4
}

// OutboundConfigFromHubConfig projects persisted Hub Config + decrypted proxy password into OutboundConfig.
func OutboundConfigFromHubConfig(cfg Config, proxyPassword string) OutboundConfig {
	return OutboundConfig{
		Mode:          cfg.ProxyMode,
		Host:          cfg.ProxyHost,
		Port:          cfg.ProxyPort,
		Username:      cfg.ProxyUsername,
		Password:      proxyPassword,
		DNSServers:    append([]string(nil), cfg.DNSServers...),
		DNSBootstrap:  cfg.DNSBootstrap,
		DNSPreferIPv4: cfg.EffectiveDNSPreferIPv4(),
		HostIP:        cfg.HostIP,
		HostRules:     append([]string(nil), cfg.HostRules...),
	}
}

func buildCustomDialHTTPClient(
	dialFn func(context.Context, string, string) (net.Conn, error),
	responseHeaderTimeout time.Duration,
	resilient bool,
	tuning *egress.NetworkTuning,
) *http.Client {
	var rawTun egress.NetworkTuning
	if tuning != nil {
		rawTun = *tuning
	}
	eff := rawTun.Normalized(resilient)
	tlsTimeout := time.Duration(eff.TLSTimeoutSec) * time.Second
	if tlsTimeout <= 0 {
		tlsTimeout = 10 * time.Second
	}
	if responseHeaderTimeout <= 0 {
		responseHeaderTimeout = 300 * time.Second
	}
	if hdr := time.Duration(eff.HeaderTimeoutSec) * time.Second; hdr > responseHeaderTimeout {
		responseHeaderTimeout = hdr
	}
	tr := &http.Transport{
		Proxy:                 nil,
		DialContext:           dialFn,
		TLSClientConfig:       &tls.Config{MinVersion: tls.VersionTLS12},
		MaxIdleConns:          128,
		MaxIdleConnsPerHost:   64,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   tlsTimeout,
		ExpectContinueTimeout: 1 * time.Second,
		ResponseHeaderTimeout: responseHeaderTimeout,
		DisableCompression:    true,
		ForceAttemptHTTP2:     !eff.PreferHTTP1,
	}
	if eff.PreferHTTP1 {
		tr.TLSNextProto = map[string]func(string, *tls.Conn) http.RoundTripper{}
	} else if h2Tr, hErr := http2.ConfigureTransports(tr); hErr == nil && h2Tr != nil {
		h2Idle := time.Duration(eff.H2IdleSec) * time.Second
		if h2Idle <= 0 {
			h2Idle = 30 * time.Second
		}
		h2Ping := time.Duration(eff.H2PingSec) * time.Second
		if h2Ping <= 0 {
			h2Ping = 15 * time.Second
		}
		h2Tr.ReadIdleTimeout = h2Idle
		h2Tr.PingTimeout = h2Ping
	}
	return &http.Client{
		Transport: tr,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			// Never leak Google OAuth Authorization headers across external redirects.
			return http.ErrUseLastResponse
		},
	}
}

func buildUpstreamHTTPClientWithOutbound(
	cfg OutboundConfig,
	responseHeaderTimeout time.Duration,
	resilient bool,
	tuning *egress.NetworkTuning,
) (*http.Client, *dnsresolve.Resolver, string, error) {
	norm, err := NormalizeProxyMode(cfg.Mode)
	if err != nil {
		return nil, nil, "", err
	}
	if norm != "dns" && norm != "hosts" {
		cli, summary, err := buildUpstreamHTTPClientWithTuning(norm, cfg.Host, cfg.Port, cfg.Username, cfg.Password, responseHeaderTimeout, resilient, tuning)
		return cli, nil, summary, err
	}

	var rawTun egress.NetworkTuning
	if tuning != nil {
		rawTun = *tuning
	}
	eff := rawTun.Normalized(resilient)
	dialTimeout := time.Duration(eff.DialTimeoutSec) * time.Second
	if dialTimeout <= 0 {
		dialTimeout = 10 * time.Second
	}

	if norm == "hosts" {
		normIP, err := dnsresolve.NormalizeHostIP(cfg.HostIP, false)
		if err != nil {
			return nil, nil, "", fmt.Errorf("%w: %v", ErrInvalidInput, err)
		}
		parsedRules, err := dnsresolve.ParseHostRuleLines(cfg.HostRules, false)
		if err != nil {
			return nil, nil, "", fmt.Errorf("%w: %v", ErrInvalidInput, err)
		}
		if normIP == "" && len(parsedRules) == 0 {
			return nil, nil, "", fmt.Errorf("%w: target host IP or at least one host rule is required", ErrInvalidInput)
		}
		hres, err := dnsresolve.NewHostsResolver(dnsresolve.HostsConfig{
			DefaultIP:   normIP,
			Rules:       parsedRules,
			DialTimeout: dialTimeout,
		})
		if err != nil {
			return nil, nil, "", fmt.Errorf("%w: %v", ErrInvalidInput, err)
		}
		cli := buildCustomDialHTTPClient(hres.DialContext, responseHeaderTimeout, resilient, tuning)
		return cli, nil, dnsresolve.HostsSummary(normIP, parsedRules), nil
	}

	servers, err := dnsresolve.NormalizeServers(cfg.DNSServers)
	if err != nil {
		return nil, nil, "", fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}
	bootstrap, err := dnsresolve.ValidateBootstrap(cfg.DNSBootstrap)
	if err != nil {
		return nil, nil, "", fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}
	resolver, err := dnsresolve.NewResolver(dnsresolve.Config{
		Servers:     servers,
		Bootstrap:   bootstrap,
		PreferIPv4:  cfg.DNSPreferIPv4,
		Timeout:     4 * time.Second,
		DialTimeout: dialTimeout,
	})
	if err != nil {
		return nil, nil, "", fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}
	cli := buildCustomDialHTTPClient(resolver.DialContext, responseHeaderTimeout, resilient, tuning)
	return cli, resolver, dnsresolve.Summary(servers), nil
}

// ApplyOutbound atomically swaps the live outbound HTTP client (proxy or custom DNS) preserving active tuning.
func (p *IsolatedUpstreamPool) ApplyOutbound(cfg OutboundConfig) (string, error) {
	p.clientMu.RLock()
	resilient := p.resilientNet
	tun := p.netTuning
	p.clientMu.RUnlock()
	return p.ApplyOutboundWithTuning(cfg, resilient, tun)
}

// ApplyOutboundWithTuning atomically swaps the live outbound HTTP client and optional custom DNS resolver.
func (p *IsolatedUpstreamPool) ApplyOutboundWithTuning(cfg OutboundConfig, resilient bool, tuning *egress.NetworkTuning) (string, error) {
	cli, resolver, summary, err := buildUpstreamHTTPClientWithOutbound(cfg, 300*time.Second, resilient, tuning)
	if err != nil {
		return "", err
	}
	var tunCopy *egress.NetworkTuning
	if tuning != nil {
		cp := *tuning
		tunCopy = &cp
	}
	p.clientMu.Lock()
	oldCli := p.httpClient
	oldRes := p.dnsResolver
	p.httpClient = cli
	p.dnsResolver = resolver
	p.proxySummary = summary
	p.resilientNet = resilient
	p.netTuning = tunCopy
	p.clientMu.Unlock()

	if oldCli != nil {
		if tr, ok := oldCli.Transport.(*http.Transport); ok {
			tr.CloseIdleConnections()
		}
	}
	if oldRes != nil {
		_ = oldRes.Close()
	}
	p.hubLog.Info("proxy", "outbound upstream transport updated", map[string]any{
		"route":             summary,
		"resilient_network": resilient,
	})
	return summary, nil
}

// TestDNS probes DNS resolution + live Google OAuth & CloudCode HTTPS reachability through candidate DNS servers.
func (p *IsolatedUpstreamPool) TestDNS(ctx context.Context, servers []string, bootstrap string, preferIPv4 bool) ProxyTestResult {
	cfg := OutboundConfig{
		Mode:          "dns",
		DNSServers:    servers,
		DNSBootstrap:  bootstrap,
		DNSPreferIPv4: preferIPv4,
	}
	cli, res, summary, err := buildUpstreamHTTPClientWithOutbound(cfg, 10*time.Second, false, nil)
	if err != nil {
		return ProxyTestResult{OK: false, ProxySummary: summary, Error: err.Error()}
	}
	defer func() {
		if tr, ok := cli.Transport.(*http.Transport); ok {
			tr.CloseIdleConnections()
		}
		if res != nil {
			_ = res.Close()
		}
	}()

	start := time.Now()
	dnsStart := time.Now()
	dnsCtx, dnsCancel := context.WithTimeout(ctx, 8*time.Second)
	probes := res.Probe(dnsCtx, dnsresolve.DefaultProbeDomains())
	dnsCancel()
	dnsLatencyMs := time.Since(dnsStart).Milliseconds()

	dnsOK := len(probes) > 0
	var firstDNSErr string
	for _, pr := range probes {
		if pr.Error != "" || len(pr.IPs) == 0 {
			dnsOK = false
			if firstDNSErr == "" {
				if pr.Error != "" {
					firstDNSErr = pr.Host + ": " + pr.Error
				} else {
					firstDNSErr = pr.Host + ": empty answer"
				}
			}
		}
	}

	out := ProxyTestResult{
		ProxySummary: summary,
		DNSLatencyMs: dnsLatencyMs,
		DNSProbes:    probes,
	}

	probeHTTP := func(target string) (bool, int, string) {
		pCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		req, _ := http.NewRequestWithContext(pCtx, http.MethodHead, target, nil)
		req.Header.Set("User-Agent", p.EffectiveUserAgent())
		resp, dErr := cli.Do(req)
		if dErr != nil {
			return false, 0, classifyProxyProbeError(dErr)
		}
		_ = resp.Body.Close()
		return true, resp.StatusCode, ""
	}

	out.OAuthReachable, out.OAuthStatus, out.OAuthError = probeHTTP("https://oauth2.googleapis.com/token")
	out.CloudCodeReachable, out.CloudCodeStatus, out.CloudCodeError = probeHTTP(cloudCodeDailyOrigin + "/v1internal")
	out.LatencyMs = time.Since(start).Milliseconds()
	out.OK = dnsOK && out.OAuthReachable && out.CloudCodeReachable
	if !out.OK {
		switch {
		case !dnsOK && firstDNSErr != "":
			out.Error = "DNS: " + firstDNSErr
		case out.OAuthError != "":
			out.Error = "OAuth: " + out.OAuthError
		case out.CloudCodeError != "":
			out.Error = "CloudCode: " + out.CloudCodeError
		default:
			out.Error = "DNS or upstream probe failed"
		}
	}
	p.hubLog.Info("proxy", "custom DNS connectivity test completed", map[string]any{
		"route":          summary,
		"ok":             out.OK,
		"dns_latency_ms": out.DNSLatencyMs,
		"latency_ms":     out.LatencyMs,
		"oauth_ok":       out.OAuthReachable,
		"cloud_ok":       out.CloudCodeReachable,
		"error":          out.Error,
	})
	return out
}

func normalizeOutboundForRun(mode, host string, port int, user, pass string, dnsServers []string, dnsBootstrap string, hostIP string, hostRules []string) (baseProxy, summary string, normDNS []string, normBoot, normHostIP string, normHostRules []string, err error) {
	switch mode {
	case "dns":
		normDNS, err = dnsresolve.NormalizeServers(dnsServers)
		if err != nil {
			return "", "", nil, "", "", nil, err
		}
		normBoot, err = dnsresolve.ValidateBootstrap(dnsBootstrap)
		if err != nil {
			return "", "", nil, "", "", nil, err
		}
		return "direct", dnsresolve.Summary(normDNS), normDNS, normBoot, hostIP, hostRules, nil
	case "hosts":
		normHostIP, err = dnsresolve.NormalizeHostIP(hostIP, false)
		if err != nil {
			return "", "", nil, "", "", nil, err
		}
		parsedRules, rErr := dnsresolve.ParseHostRuleLines(hostRules, false)
		if rErr != nil {
			return "", "", nil, "", "", nil, rErr
		}
		if normHostIP == "" && len(parsedRules) == 0 {
			return "", "", nil, "", "", nil, fmt.Errorf("target host IP or at least one host rule is required")
		}
		return "direct", dnsresolve.HostsSummary(normHostIP, parsedRules), dnsServers, dnsBootstrap, normHostIP, dnsresolve.FormatHostRuleLines(parsedRules), nil
	default:
		pURL, s, pErr := BuildProxyURL(mode, host, port, user, pass)
		if pErr != nil {
			return "", "", nil, "", "", nil, pErr
		}
		bp := "direct"
		if pURL != nil {
			bp = pURL.String()
		}
		return bp, s, dnsServers, dnsBootstrap, hostIP, hostRules, nil
	}
}

// TestHosts probes custom Host / SNI IP domain mappings + live Google OAuth & CloudCode HTTPS reachability.
func (p *IsolatedUpstreamPool) TestHosts(ctx context.Context, hostIP string, hostRules []string) ProxyTestResult {
	normIP, err := dnsresolve.NormalizeHostIP(strings.TrimSpace(hostIP), false)
	if err != nil {
		return ProxyTestResult{OK: false, ProxySummary: "hosts://invalid", Error: err.Error()}
	}
	parsedRules, err := dnsresolve.ParseHostRuleLines(hostRules, false)
	if err != nil {
		return ProxyTestResult{OK: false, ProxySummary: "hosts://invalid", Error: err.Error()}
	}
	if normIP == "" && len(parsedRules) == 0 {
		return ProxyTestResult{OK: false, ProxySummary: "hosts://invalid", Error: "target host IP or at least one host rule is required"}
	}
	summary := dnsresolve.HostsSummary(normIP, parsedRules)
	hres, err := dnsresolve.NewHostsResolver(dnsresolve.HostsConfig{
		DefaultIP:   normIP,
		Rules:       parsedRules,
		DialTimeout: 10 * time.Second,
	})
	if err != nil {
		return ProxyTestResult{OK: false, ProxySummary: summary, Error: err.Error()}
	}
	cli := buildCustomDialHTTPClient(hres.DialContext, 10*time.Second, false, nil)
	defer func() {
		if tr, ok := cli.Transport.(*http.Transport); ok {
			tr.CloseIdleConnections()
		}
	}()

	start := time.Now()
	probeCtx, probeCancel := context.WithTimeout(ctx, 8*time.Second)
	probes := hres.Probe(probeCtx, dnsresolve.DefaultProbeDomains())
	probeCancel()
	dnsLatencyMs := time.Since(start).Milliseconds()

	out := ProxyTestResult{
		ProxySummary: summary,
		DNSLatencyMs: dnsLatencyMs,
		DNSProbes:    probes,
	}
	probeHTTP := func(target string) (bool, int, string) {
		pCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		req, _ := http.NewRequestWithContext(pCtx, http.MethodHead, target, nil)
		req.Header.Set("User-Agent", p.EffectiveUserAgent())
		resp, dErr := cli.Do(req)
		if dErr != nil {
			return false, 0, classifyProxyProbeError(dErr)
		}
		_ = resp.Body.Close()
		return true, resp.StatusCode, ""
	}
	out.OAuthReachable, out.OAuthStatus, out.OAuthError = probeHTTP("https://oauth2.googleapis.com/token")
	out.CloudCodeReachable, out.CloudCodeStatus, out.CloudCodeError = probeHTTP(cloudCodeDailyOrigin + "/v1internal")
	out.LatencyMs = time.Since(start).Milliseconds()
	out.OK = out.OAuthReachable && out.CloudCodeReachable
	if !out.OK {
		if out.OAuthError != "" {
			out.Error = "OAuth: " + out.OAuthError
		} else if out.CloudCodeError != "" {
			out.Error = "CloudCode: " + out.CloudCodeError
		} else {
			out.Error = "Host SNI upstream probe failed"
		}
	}
	p.hubLog.Info("proxy", "custom host SNI IP connectivity test completed", map[string]any{
		"route":      summary,
		"ok":         out.OK,
		"latency_ms": out.LatencyMs,
		"oauth_ok":   out.OAuthReachable,
		"cloud_ok":   out.CloudCodeReachable,
		"error":      out.Error,
	})
	return out
}
