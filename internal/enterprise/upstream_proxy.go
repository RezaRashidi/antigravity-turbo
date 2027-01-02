package enterprise

import (
	"context"
	"crypto/tls"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/RezaRashidi/antigravity-suite-manager/internal/dnsresolve"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/egress"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/netprobe"
	"golang.org/x/net/http2"
)

const secretKeyUpstreamProxyPass = "upstream_proxy_password"

var (
	scanPortsMu   sync.Mutex
	scanPortsAt   time.Time
	scanPortsLast []ScannedProxyPort
)

// ProxyTestResult reports live reachability of Google OAuth and CloudCode through a candidate proxy or custom DNS.
type ProxyTestResult struct {
	OK                 bool                         `json:"ok"`
	ProxySummary       string                       `json:"proxy_summary"`
	LatencyMs          int64                        `json:"latency_ms"`
	DNSLatencyMs       int64                        `json:"dns_latency_ms,omitempty"`
	DNSProbes          []dnsresolve.HostProbeResult `json:"dns_probes,omitempty"`
	OAuthReachable     bool                         `json:"oauth_reachable"`
	OAuthStatus        int                          `json:"oauth_status,omitempty"`
	OAuthError         string                       `json:"oauth_error,omitempty"`
	CloudCodeReachable bool                         `json:"cloudcode_reachable"`
	CloudCodeStatus    int                          `json:"cloudcode_status,omitempty"`
	CloudCodeError     string                       `json:"cloudcode_error,omitempty"`
	Error              string                       `json:"error,omitempty"`
}

// ScannedProxyPort represents one detected local proxy listener on the Enterprise server host.
type ScannedProxyPort struct {
	Mode   string `json:"mode"`
	Host   string `json:"host"`
	Port   int    `json:"port"`
	Source string `json:"source"`
}

// NormalizeProxyMode validates and normalizes proxy mode to "direct", "dns", "socks5", or "http".
func NormalizeProxyMode(mode string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "", "direct", "none", "off":
		return "direct", nil
	case "dns", "custom_dns", "custom-dns", "anti-sanction":
		return "dns", nil
	case "socks5", "socks5h", "socks":
		return "socks5", nil
	case "http", "https":
		return "http", nil
	default:
		return "", fmt.Errorf("%w: unsupported proxy mode %q (use direct, dns, socks5, or http)", ErrInvalidInput, mode)
	}
}

// BuildProxyURL constructs a validated outbound proxy URL (using socks5h:// for remote DNS on SOCKS5)
// and rejects link-local metadata, multicast, or unspecified hosts.
func BuildProxyURL(mode, host string, port int, username, password string) (*url.URL, string, error) {
	norm, err := NormalizeProxyMode(mode)
	if err != nil {
		return nil, "", err
	}
	if norm == "direct" {
		return nil, "direct", nil
	}
	if norm == "dns" {
		return nil, "dns", nil
	}
	h := strings.TrimSpace(host)
	if h == "" || strings.ContainsAny(h, " \t\r\n/@?#") {
		return nil, "", fmt.Errorf("%w: invalid proxy host %q", ErrInvalidInput, host)
	}
	if ip := net.ParseIP(strings.Trim(h, "[]")); ip != nil {
		if ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsMulticast() || ip.IsUnspecified() {
			return nil, "", fmt.Errorf("%w: disallowed proxy IP %q", ErrForbidden, h)
		}
	}
	if port < 1 || port > 65535 {
		return nil, "", fmt.Errorf("%w: proxy port must be between 1 and 65535", ErrInvalidInput)
	}
	scheme := "http"
	displayScheme := "http"
	if norm == "socks5" {
		scheme = "socks5h"
		displayScheme = "socks5"
	}
	u := &url.URL{
		Scheme: scheme,
		Host:   net.JoinHostPort(h, strconv.Itoa(port)),
	}
	if strings.TrimSpace(username) != "" {
		u.User = url.UserPassword(strings.TrimSpace(username), password)
	}
	summary := fmt.Sprintf("%s://%s", displayScheme, u.Host)
	if strings.TrimSpace(username) != "" {
		summary = fmt.Sprintf("%s://%s@%s", displayScheme, strings.TrimSpace(username), u.Host)
	}
	return u, summary, nil
}

func buildUpstreamHTTPClient(mode, host string, port int, username, password string, responseHeaderTimeout time.Duration) (*http.Client, string, error) {
	return buildUpstreamHTTPClientWithTuning(mode, host, port, username, password, responseHeaderTimeout, false, nil)
}

func buildUpstreamHTTPClientWithTuning(mode, host string, port int, username, password string, responseHeaderTimeout time.Duration, resilient bool, tuning *egress.NetworkTuning) (*http.Client, string, error) {
	pURL, summary, err := BuildProxyURL(mode, host, port, username, password)
	if err != nil {
		return nil, "", err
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
		DialContext:           (&net.Dialer{Timeout: dialTimeout, KeepAlive: 30 * time.Second}).DialContext,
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
	}
	if pURL != nil {
		pFn := func(_ *http.Request) (*url.URL, error) { return pURL, nil }
		if err := netprobe.ConfigureTransportProxy(tr, pFn, netprobe.SafeDialOptions{Timeout: dialTimeout}); err != nil {
			return nil, "", fmt.Errorf("configure proxy transport: %w", err)
		}
	}
	if !eff.PreferHTTP1 {
		if h2Tr, hErr := http2.ConfigureTransports(tr); hErr == nil && h2Tr != nil {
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
	}
	return &http.Client{
		Transport: tr,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			// Never leak Google OAuth Authorization headers across external redirects.
			return http.ErrUseLastResponse
		},
	}, summary, nil
}

// ApplyProxy atomically swaps the live outbound HTTP client used for Google OAuth, refresh, and CloudCode calls.
func (p *IsolatedUpstreamPool) ApplyProxy(mode, host string, port int, username, password string) (string, error) {
	p.clientMu.RLock()
	resilient := p.resilientNet
	tun := p.netTuning
	p.clientMu.RUnlock()
	return p.ApplyProxyWithTuning(mode, host, port, username, password, resilient, tun)
}

// ApplyProxyWithTuning atomically swaps the live outbound HTTP client using both proxy and NetworkTuning parameters.
func (p *IsolatedUpstreamPool) ApplyProxyWithTuning(mode, host string, port int, username, password string, resilient bool, tuning *egress.NetworkTuning) (string, error) {
	return p.ApplyOutboundWithTuning(OutboundConfig{
		Mode:     mode,
		Host:     host,
		Port:     port,
		Username: username,
		Password: password,
	}, resilient, tuning)
}

// ProxySummary returns the redacted display string of the currently active outbound proxy ("direct" or "socks5://...").
func (p *IsolatedUpstreamPool) ProxySummary() string {
	p.clientMu.RLock()
	defer p.clientMu.RUnlock()
	if p.proxySummary == "" {
		return "direct"
	}
	return p.proxySummary
}

func (p *IsolatedUpstreamPool) client() *http.Client {
	p.clientMu.RLock()
	defer p.clientMu.RUnlock()
	return p.httpClient
}

func classifyProxyProbeError(err error) string {
	if err == nil {
		return ""
	}
	low := strings.ToLower(err.Error())
	switch {
	case strings.Contains(low, "timeout") || strings.Contains(low, "deadline exceeded"):
		return "timeout"
	case strings.Contains(low, "connection refused"):
		return "connection_refused"
	case strings.Contains(low, "tls") || strings.Contains(low, "x509") || strings.Contains(low, "certificate"):
		return "tls_error"
	case strings.Contains(low, "socks") || strings.Contains(low, "proxyconnect"):
		return "proxy_handshake_failed"
	case strings.Contains(low, "no such host") || strings.Contains(low, "lookup"):
		return "dns_error"
	default:
		return "network_error"
	}
}

// TestProxy probes Google OAuth and CloudCode reachability using candidate proxy settings without leaking raw dial banners.
func (p *IsolatedUpstreamPool) TestProxy(ctx context.Context, mode, host string, port int, username, password string) ProxyTestResult {
	cli, summary, err := buildUpstreamHTTPClient(mode, host, port, username, password, 10*time.Second)
	if err != nil {
		return ProxyTestResult{OK: false, ProxySummary: summary, Error: err.Error()}
	}
	if tr, ok := cli.Transport.(*http.Transport); ok {
		defer tr.CloseIdleConnections()
	}
	start := time.Now()
	res := ProxyTestResult{ProxySummary: summary}

	probe := func(target string) (bool, int, string) {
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

	res.OAuthReachable, res.OAuthStatus, res.OAuthError = probe("https://oauth2.googleapis.com/token")
	res.CloudCodeReachable, res.CloudCodeStatus, res.CloudCodeError = probe(cloudCodeDailyOrigin + "/v1internal")
	res.LatencyMs = time.Since(start).Milliseconds()
	res.OK = res.OAuthReachable && res.CloudCodeReachable
	if !res.OK {
		if res.OAuthError != "" {
			res.Error = "OAuth: " + res.OAuthError
		} else if res.CloudCodeError != "" {
			res.Error = "CloudCode: " + res.CloudCodeError
		}
	}
	p.hubLog.Info("proxy", "proxy connectivity test completed", map[string]any{
		"proxy":      summary,
		"ok":         res.OK,
		"latency_ms": res.LatencyMs,
		"oauth_ok":   res.OAuthReachable,
		"cloud_ok":   res.CloudCodeReachable,
		"error":      res.Error,
	})
	return res
}

// ScanLocalProxyPorts detects running local SOCKS5/HTTP proxy ports on the server host with 5s caching.
func ScanLocalProxyPorts(ctx context.Context) []ScannedProxyPort {
	scanPortsMu.Lock()
	if time.Since(scanPortsAt) < 5*time.Second && scanPortsLast != nil {
		cp := append([]ScannedProxyPort(nil), scanPortsLast...)
		scanPortsMu.Unlock()
		return cp
	}
	scanPortsMu.Unlock()

	seen := map[string]bool{}
	out := make([]ScannedProxyPort, 0, 8)
	add := func(mode, host string, port int, source string) {
		key := fmt.Sprintf("%s:%s:%d", mode, host, port)
		if seen[key] {
			return
		}
		seen[key] = true
		out = append(out, ScannedProxyPort{Mode: mode, Host: host, Port: port, Source: source})
	}

	netprobe.ResetCache()
	rep := netprobe.Discover()
	for _, c := range rep.Candidates {
		if c.URL == "" {
			continue
		}
		u, err := url.Parse(c.URL)
		if err != nil || u.Hostname() == "" {
			continue
		}
		pt, _ := strconv.Atoi(u.Port())
		if pt <= 0 {
			continue
		}
		m := "http"
		if strings.HasPrefix(strings.ToLower(u.Scheme), "socks") {
			m = "socks5"
		}
		add(m, u.Hostname(), pt, c.Label)
	}

	dialer := &net.Dialer{Timeout: 250 * time.Millisecond}
	commonPorts := []int{1080, 1081, 1075, 2070, 2080, 2081, 7890, 7891, 8080, 8118, 9050, 10808, 10809}
	for _, pt := range commonPorts {
		if ctx.Err() != nil {
			break
		}
		addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(pt))
		if seen["socks5:127.0.0.1:"+strconv.Itoa(pt)] || seen["http:127.0.0.1:"+strconv.Itoa(pt)] {
			continue
		}
		conn, err := dialer.DialContext(ctx, "tcp", addr)
		if err != nil {
			continue
		}
		_ = conn.SetDeadline(time.Now().Add(300 * time.Millisecond))
		_, _ = conn.Write([]byte{0x05, 0x01, 0x00})
		buf := make([]byte, 2)
		n, _ := conn.Read(buf)
		_ = conn.Close()
		if n == 2 && buf[0] == 0x05 {
			add("socks5", "127.0.0.1", pt, "local_socks5_sniff")
		} else {
			add("http", "127.0.0.1", pt, "local_tcp_port")
		}
	}

	scanPortsMu.Lock()
	scanPortsAt = time.Now()
	scanPortsLast = append([]ScannedProxyPort(nil), out...)
	scanPortsMu.Unlock()
	return out
}
