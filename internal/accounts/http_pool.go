package accounts

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/RezaRashidi/antigravity-suite-manager/internal/netprobe"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/paths"
	"golang.org/x/net/http2"
)

var (
	sharedDefaultTransport = &http.Transport{
		Proxy:               http.ProxyFromEnvironment,
		MaxIdleConns:        32,
		MaxIdleConnsPerHost: 8,
		IdleConnTimeout:     90 * time.Second,
	}

	sharedLoopbackTLSTransport = &http.Transport{
		TLSClientConfig:     &tls.Config{InsecureSkipVerify: true},
		MaxIdleConns:        16,
		MaxIdleConnsPerHost: 8,
		IdleConnTimeout:     60 * time.Second,
	}

	codexDirectTransport = &http.Transport{
		Proxy:               nil,
		MaxIdleConns:        32,
		MaxIdleConnsPerHost: 8,
		IdleConnTimeout:     90 * time.Second,
	}

	transportPoolMu         sync.Mutex
	codexTransportPool      = map[string]*http.Transport{}
	customTransportPool     = map[string]http.RoundTripper{}
	enterpriseTransportPool = map[string]*http.Transport{}
)

func httpClient(timeout time.Duration) *http.Client {
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	return &http.Client{
		Timeout:   timeout,
		Transport: sharedDefaultTransport,
	}
}

func loopbackTLSClient(timeout time.Duration) *http.Client {
	if timeout <= 0 {
		timeout = 4 * time.Second
	}
	return &http.Client{
		Timeout:   timeout,
		Transport: sharedLoopbackTLSTransport,
	}
}

func readProxyModeAndURL() (mode, proxyStr string) {
	if raw, err := paths.ReadProxyConfigBytes(); err == nil {
		var cfg struct {
			Enabled *bool  `json:"enabled"`
			Mode    string `json:"mode"`
			URL     string `json:"url"`
		}
		if json.Unmarshal(raw, &cfg) == nil {
			if cfg.Enabled != nil && !*cfg.Enabled {
				return "direct", ""
			}
			mode = strings.ToLower(strings.TrimSpace(cfg.Mode))
			proxyStr = strings.TrimSpace(cfg.URL)
		}
	}
	return mode, proxyStr
}

// ResetProxyTransportPools closes idle connections and clears all cached HTTP transports.
func ResetProxyTransportPools() {
	transportPoolMu.Lock()
	for _, tr := range codexTransportPool {
		if tr != nil {
			tr.CloseIdleConnections()
		}
	}
	clear(codexTransportPool)
	for _, rt := range customTransportPool {
		if c, ok := rt.(interface{ CloseIdleConnections() }); ok {
			c.CloseIdleConnections()
		}
	}
	clear(customTransportPool)
	for _, tr := range enterpriseTransportPool {
		if tr != nil {
			tr.CloseIdleConnections()
		}
	}
	clear(enterpriseTransportPool)
	transportPoolMu.Unlock()
	sharedDefaultTransport.CloseIdleConnections()
	sharedLoopbackTLSTransport.CloseIdleConnections()
	codexDirectTransport.CloseIdleConnections()
}

func directAccountHTTPClient(acctScope string, timeout time.Duration) *http.Client {
	dnsSig := netprobe.ActiveCustomRouteSummary()
	if acctScope == "" && dnsSig == "" {
		return &http.Client{Timeout: timeout, Transport: codexDirectTransport}
	}
	poolKey := "direct|" + dnsSig + "|" + acctScope
	transportPoolMu.Lock()
	if tr, ok := codexTransportPool[poolKey]; ok {
		transportPoolMu.Unlock()
		return &http.Client{Timeout: timeout, Transport: tr}
	}
	transportPoolMu.Unlock()
	tr := &http.Transport{
		Proxy:               nil,
		MaxIdleConns:        8,
		MaxIdleConnsPerHost: 4,
		IdleConnTimeout:     60 * time.Second,
	}
	if dnsSig != "" {
		tr.DialContext = netprobe.NewSafeDialContext(netprobe.SafeDialOptions{
			AllowLoopback: true,
			Timeout:       15 * time.Second,
		})
	}
	transportPoolMu.Lock()
	if existing, ok := codexTransportPool[poolKey]; ok {
		transportPoolMu.Unlock()
		return &http.Client{Timeout: timeout, Transport: existing}
	}
	if len(codexTransportPool) >= 32 {
		for _, old := range codexTransportPool {
			if old != nil {
				old.CloseIdleConnections()
			}
		}
		clear(codexTransportPool)
	}
	codexTransportPool[poolKey] = tr
	transportPoolMu.Unlock()
	return &http.Client{Timeout: timeout, Transport: tr}
}

func codexHTTPClientFromConfig(timeout time.Duration) *http.Client {
	return googleAccountHTTPClientFromConfig("", timeout)
}

// googleAccountHTTPClientFromConfig returns an http.Client whose http.Transport is isolated per accountKey
// so distinct Google OAuth accounts never share one persistent HTTP/2 TCP/TLS socket during OAuth/quota calls.
func googleAccountHTTPClientFromConfig(accountKey string, timeout time.Duration) *http.Client {
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	acctScope := strings.ToLower(strings.TrimSpace(accountKey))
	mode, proxyStr := readProxyModeAndURL()
	if mode == "direct" || mode == "tun" || mode == "dns" || mode == "hosts" {
		return directAccountHTTPClient(acctScope, timeout)
	}
	var pFn func(*http.Request) (*url.URL, error)
	var poolKey string
	if proxyStr == "" {
		pFn = netprobe.ResolveProxyFunc()
		if pFn == nil {
			return directAccountHTTPClient(acctScope, timeout)
		}
		sig, _ := netprobe.ResolveProxySignatureAndAddrs(pFn)
		poolKey = "auto|" + sig + "|" + acctScope
	} else {
		u, perr := url.Parse(proxyStr)
		if perr != nil || u.Host == "" {
			return &http.Client{Timeout: timeout, Transport: sharedDefaultTransport}
		}
		pFn = http.ProxyURL(u)
		poolKey = "manual|" + proxyStr + "|" + acctScope
	}

	transportPoolMu.Lock()
	if tr, ok := codexTransportPool[poolKey]; ok {
		transportPoolMu.Unlock()
		return &http.Client{Timeout: timeout, Transport: tr}
	}
	transportPoolMu.Unlock()

	tr := &http.Transport{
		MaxIdleConns:        16,
		MaxIdleConnsPerHost: 8,
		IdleConnTimeout:     60 * time.Second,
	}
	if err := netprobe.ConfigureTransportProxy(tr, pFn, netprobe.SafeDialOptions{Timeout: 15 * time.Second}); err != nil {
		return &http.Client{Timeout: timeout, Transport: sharedDefaultTransport}
	}

	transportPoolMu.Lock()
	if existing, ok := codexTransportPool[poolKey]; ok {
		transportPoolMu.Unlock()
		return &http.Client{Timeout: timeout, Transport: existing}
	}
	if len(codexTransportPool) >= 32 {
		for _, old := range codexTransportPool {
			if old != nil {
				old.CloseIdleConnections()
			}
		}
		clear(codexTransportPool)
	}
	codexTransportPool[poolKey] = tr
	transportPoolMu.Unlock()
	return &http.Client{Timeout: timeout, Transport: tr}
}

func isLoopbackHostURL(rawURL string) bool {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return false
	}
	host := strings.Trim(strings.ToLower(strings.TrimSpace(u.Hostname())), "[]")
	return host == "localhost" || host == "127.0.0.1" || host == "::1"
}

func endpointHTTPClient(baseURL string, timeout time.Duration, allowUnauthorized bool) *http.Client {
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	mode, proxyStr := readProxyModeAndURL()
	envKey := os.Getenv("HTTPS_PROXY") + "|" + os.Getenv("HTTP_PROXY")
	key := strings.Join([]string{
		mode,
		proxyStr,
		envKey,
		boolKey(isLoopbackHostURL(baseURL)),
		boolKey(allowUnauthorized),
	}, "\x00")

	transportPoolMu.Lock()
	tr := customTransportPool[key]
	transportPoolMu.Unlock()

	if tr == nil {
		cli := netprobe.NewCustomEndpointHTTPClient(baseURL, timeout, allowUnauthorized)
		tr = cli.Transport
		transportPoolMu.Lock()
		if len(customTransportPool) >= 16 {
			for _, old := range customTransportPool {
				if c, ok := old.(interface{ CloseIdleConnections() }); ok {
					c.CloseIdleConnections()
				}
			}
			clear(customTransportPool)
		}
		customTransportPool[key] = tr
		transportPoolMu.Unlock()
	}

	return &http.Client{
		Timeout:       timeout,
		Transport:     tr,
		CheckRedirect: netprobe.NewCustomEndpointRedirectChecker(),
	}
}

func boolKey(b bool) string {
	if b {
		return "1"
	}
	return "0"
}

func normalizeEnterpriseTLSPin(tlsPinSHA256 string) string {
	return strings.ToLower(strings.TrimSpace(strings.ReplaceAll(tlsPinSHA256, ":", "")))
}

func isValidSHA256HexPin(pin string) bool {
	if len(pin) != 64 {
		return false
	}
	_, err := hex.DecodeString(pin)
	return err == nil
}

func buildEnterpriseTLSConfig(pin string, isLAN bool) *tls.Config {
	tlsCfg := &tls.Config{MinVersion: tls.VersionTLS12}
	if pin == "" {
		return tlsCfg
	}
	// On LAN targets, allow self-signed certs verified by exact SPKI pin.
	// On public targets, keep InsecureSkipVerify=false so BOTH WebPKI and SPKI pin are enforced.
	tlsCfg.InsecureSkipVerify = isLAN
	validPin := isValidSHA256HexPin(pin)
	tlsCfg.VerifyConnection = func(cs tls.ConnectionState) error {
		if !validPin {
			return fmt.Errorf("invalid TLS SPKI SHA-256 pin format (expected 64 hex chars)")
		}
		if len(cs.PeerCertificates) == 0 {
			return fmt.Errorf("missing peer certificate")
		}
		spki, err := x509.MarshalPKIXPublicKey(cs.PeerCertificates[0].PublicKey)
		if err != nil {
			return err
		}
		sum := sha256.Sum256(spki)
		got := hex.EncodeToString(sum[:])
		if subtle.ConstantTimeCompare([]byte(got), []byte(pin)) != 1 {
			return fmt.Errorf("TLS SPKI pin mismatch (got %s)", got[:16])
		}
		return nil
	}
	return tlsCfg
}

var enterpriseHostLookup = func(ctx context.Context, host string) ([]net.IPAddr, error) {
	return net.DefaultResolver.LookupIPAddr(ctx, host)
}

func checkEnterpriseDialIP(ip net.IP, isLAN bool) error {
	if ip == nil {
		return errors.New("nil IP")
	}
	if ip4 := ip.To4(); ip4 != nil {
		ip = ip4
		if ip4[0] == 0 || ip4.Equal(net.IPv4bcast) {
			return fmt.Errorf("refusing enterprise dial to disallowed IP %s", ip.String())
		}
	}
	if ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified() || ip.IsMulticast() {
		return fmt.Errorf("refusing enterprise dial to disallowed IP %s", ip.String())
	}
	if isLAN {
		if ip.IsLoopback() || ip.IsPrivate() {
			return nil
		}
		return fmt.Errorf("refusing LAN dial to non-LAN IP %s", ip.String())
	}
	if ip.IsLoopback() {
		return fmt.Errorf("refusing enterprise dial to loopback IP %s", ip.String())
	}
	// Public IPs and RFC1918/ULA private IPs (corporate intranet HTTPS hubs) are permitted.
	return nil
}

// safeEnterpriseDialContext enforces dial-time IP policy for Enterprise Hubs using OS DNS:
// LAN mode restricts to loopback + RFC1918; HTTPS domain mode allows public + RFC1918 intranet IPs
// while always blocking cloud metadata (169.254.0.0/16), loopback (unless isLAN), unspecified, and multicast.
func safeEnterpriseDialContext(timeout time.Duration, isLAN bool) func(ctx context.Context, network, addr string) (net.Conn, error) {
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	dialer := &net.Dialer{Timeout: timeout, KeepAlive: 30 * time.Second}
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, fmt.Errorf("invalid dial address %q: %w", addr, err)
		}
		if _, err := strconv.Atoi(port); err != nil {
			return nil, fmt.Errorf("invalid port in %q", addr)
		}
		cleanHost := strings.Trim(strings.ToLower(strings.TrimSpace(host)), "[]")
		if cleanHost == "" {
			return nil, fmt.Errorf("empty dial host")
		}
		if !isLAN && (cleanHost == "localhost" || strings.HasSuffix(cleanHost, ".localhost") || strings.HasSuffix(cleanHost, ".local") || strings.HasSuffix(cleanHost, ".internal")) {
			return nil, fmt.Errorf("refusing local/internal hostname %q", host)
		}
		if ip := net.ParseIP(cleanHost); ip != nil {
			if err := checkEnterpriseDialIP(ip, isLAN); err != nil {
				return nil, err
			}
			return dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
		}
		addrs, err := enterpriseHostLookup(ctx, cleanHost)
		if err != nil {
			return nil, fmt.Errorf("resolve %q: %w", host, err)
		}
		if len(addrs) == 0 {
			return nil, fmt.Errorf("no IP addresses for %q", host)
		}
		for _, a := range addrs {
			if err := checkEnterpriseDialIP(a.IP, isLAN); err != nil {
				return nil, fmt.Errorf("enterprise host %q resolved to blocked IP: %w", host, err)
			}
		}
		var lastErr error
		for _, a := range addrs {
			conn, dErr := dialer.DialContext(ctx, network, net.JoinHostPort(a.IP.String(), port))
			if dErr == nil {
				return conn, nil
			}
			lastErr = dErr
		}
		return nil, lastErr
	}
}

func enterpriseHTTPTransport(tlsPinSHA256 string, isLAN bool) *http.Transport {
	pin := normalizeEnterpriseTLSPin(tlsPinSHA256)
	// Enterprise Hub accounts ALWAYS connect directly via OS network & OS DNS —
	// never through client proxy settings (auto/http/socks5/env) or anti-sanction custom DNS.
	key := strings.Join([]string{boolKey(isLAN), pin}, "\x00")

	transportPoolMu.Lock()
	if tr, ok := enterpriseTransportPool[key]; ok {
		transportPoolMu.Unlock()
		return tr
	}
	transportPoolMu.Unlock()

	tr := &http.Transport{
		Proxy:                 nil,
		TLSClientConfig:       buildEnterpriseTLSConfig(pin, isLAN),
		MaxIdleConns:          32,
		MaxIdleConnsPerHost:   16,
		IdleConnTimeout:       45 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
		ResponseHeaderTimeout: 300 * time.Second,
		ForceAttemptHTTP2:     pin == "",
		DialContext:           safeEnterpriseDialContext(10*time.Second, isLAN),
	}
	if pin == "" {
		if h2t, err := http2.ConfigureTransports(tr); err == nil && h2t != nil {
			h2t.ReadIdleTimeout = 30 * time.Second
			h2t.PingTimeout = 15 * time.Second
		}
	}

	transportPoolMu.Lock()
	if existing, ok := enterpriseTransportPool[key]; ok {
		transportPoolMu.Unlock()
		tr.CloseIdleConnections()
		return existing
	}
	if len(enterpriseTransportPool) >= 16 {
		for _, old := range enterpriseTransportPool {
			if old != nil {
				old.CloseIdleConnections()
			}
		}
		clear(enterpriseTransportPool)
	}
	enterpriseTransportPool[key] = tr
	transportPoolMu.Unlock()
	return tr
}
