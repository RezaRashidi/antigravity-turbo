// Package netprobe discovers active OS proxy settings, local proxy ports, and TUN/TAP network interfaces.
package netprobe

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/RezaRashidi/antigravity-suite-manager/internal/paths"
	"golang.org/x/net/http/httpproxy"
)

const discoverCacheTTL = 5 * time.Second

var (
	discoverCacheMu     sync.Mutex
	discoverCacheReport Report
	discoverCacheTime   time.Time
)

// Candidate describes a discovered proxy endpoint or TUN interface.
type Candidate struct {
	Label   string `json:"label"`
	URL     string `json:"url"`
	rawURL  string
	Port    int    `json:"port,omitempty"`
	Scheme  string `json:"scheme,omitempty"`
	Source  string `json:"source"`
	Running bool   `json:"running"`
}

// Report aggregates TUN detection and discovered proxy endpoints.
type Report struct {
	TunActive  bool        `json:"tunActive"`
	TunNames   []string    `json:"tunNames"`
	Candidates []Candidate `json:"candidates"`
}

var commonLocalPorts = []struct {
	Port   int
	Scheme string
	Label  string
}{
	{10808, "socks5", "v2rayN / Nekoray SOCKS5 (10808)"},
	{10809, "http", "v2rayN / Nekoray HTTP (10809)"},
	{10800, "socks5", "Local SOCKS5 (10800)"},
	{10801, "http", "Local HTTP Proxy (10801)"},
	{10810, "socks5", "Xray / V2Ray SOCKS5 (10810)"},
	{10811, "http", "Xray / V2Ray HTTP (10811)"},
	{7890, "http", "Clash / Mihomo Mixed (7890)"},
	{7891, "socks5", "Clash SOCKS5 (7891)"},
	{7897, "http", "Clash Verge Mixed (7897)"},
	{2080, "socks5", "Nekobox / Sing-box SOCKS5 (2080)"},
	{2081, "http", "Nekobox / Sing-box HTTP (2081)"},
	{2082, "socks5", "Nekobox / Sing-box Mixed (2082)"},
	{2070, "http", "Mihomo / Clash Mixed (2070)"},
	{2071, "http", "Mihomo / Clash HTTP (2071)"},
	{1075, "socks5", "Throne / Mixed Proxy (1075)"},
	{1076, "socks5", "Throne / Auth Proxy (1076)"},
	{1080, "socks5", "Standard SOCKS5 (1080)"},
	{1081, "http", "Local HTTP Proxy (1081)"},
	{8080, "http", "HTTP Proxy (8080)"},
	{9050, "socks5", "Tor SOCKS5 (9050)"},
	{3128, "http", "Squid / Polipo HTTP (3128)"},
	{8118, "http", "Privoxy HTTP (8118)"},
	{9090, "http", "Local Proxy (9090)"},
}

func isTunInterfaceName(name string) bool {
	ln := strings.ToLower(strings.TrimSpace(name))
	return strings.HasPrefix(ln, "tun") || strings.Contains(ln, "-tun") || strings.Contains(ln, "tun-") ||
		strings.HasPrefix(ln, "tap") || strings.HasPrefix(ln, "kiri") ||
		strings.Contains(ln, "throne") || strings.Contains(ln, "mihomo") ||
		strings.Contains(ln, "singbox") || strings.Contains(ln, "xray") ||
		strings.Contains(ln, "nekoray") || strings.Contains(ln, "wintun") ||
		strings.Contains(ln, "utun") || strings.HasPrefix(ln, "wg") ||
		strings.Contains(ln, "warp")
}

func detectTunInterfaces() (bool, []string) {
	ifaces, err := net.Interfaces()
	if err != nil {
		return false, nil
	}
	var names []string
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 {
			continue
		}
		if isTunInterfaceName(iface.Name) {
			addrs, _ := iface.Addrs()
			if len(addrs) > 0 {
				names = append(names, iface.Name)
			}
		}
	}
	return len(names) > 0, names
}

func sniffLocalProxyProtocol(addr, defaultScheme string) (scheme string, needsAuth bool) {
	scheme = defaultScheme
	conn, err := net.DialTimeout("tcp", addr, 100*time.Millisecond)
	if err != nil {
		return scheme, false
	}
	defer func() { _ = conn.Close() }()
	_ = conn.SetDeadline(time.Now().Add(120 * time.Millisecond))
	// Send minimal SOCKS5 greeting (version 5, 1 method, no-auth).
	if _, err := conn.Write([]byte{0x05, 0x01, 0x00}); err != nil {
		return scheme, false
	}
	var rep [2]byte
	n, _ := conn.Read(rep[:])
	if n >= 2 && rep[0] == 0x05 {
		if rep[1] == 0x02 {
			return "socks5", true
		}
		if rep[1] == 0x00 {
			return "socks5", false
		}
	}
	return scheme, false
}

func isGenericAppPort(addr string) bool {
	_, portStr, err := net.SplitHostPort(addr)
	if err != nil {
		return false
	}
	return portStr == "8080" || portStr == "9090" || portStr == "3128"
}

// verifyLocalHTTPProxy rejects non-proxy HTTP APIs/servers (e.g. Mihomo external-controller,
// Prometheus, or local web apps on 8080) that immediately reply 405/404/501/3xx to HTTP CONNECT.
func verifyLocalHTTPProxy(addr string) (ok bool, needsAuth bool) {
	conn, err := net.DialTimeout("tcp", addr, 100*time.Millisecond)
	if err != nil {
		return false, false
	}
	defer func() { _ = conn.Close() }()
	_ = conn.SetDeadline(time.Now().Add(200 * time.Millisecond))
	if _, err := conn.Write([]byte("CONNECT invalid.invalid:443 HTTP/1.1\r\nHost: invalid.invalid:443\r\n\r\n")); err != nil {
		return false, false
	}
	var buf [128]byte
	n, rErr := conn.Read(buf[:])
	if n == 0 {
		if ne, isNet := rErr.(net.Error); isNet && ne.Timeout() {
			// Generic app/web ports (8080/9090/3128) that stay silent on CONNECT are usually non-proxy servers;
			// dedicated VPN proxy ports attempting upstream DNS for invalid.invalid may exceed 200ms.
			return !isGenericAppPort(addr), false
		}
		return false, false
	}
	line := string(buf[:n])
	if idx := strings.IndexByte(line, '\n'); idx >= 0 {
		line = line[:idx]
	}
	parts := strings.Fields(strings.TrimSpace(line))
	if len(parts) < 2 || !strings.HasPrefix(strings.ToUpper(parts[0]), "HTTP/") {
		return false, false
	}
	code, err := strconv.Atoi(parts[1])
	if err != nil {
		return false, false
	}
	switch code {
	case http.StatusProxyAuthRequired:
		return true, true
	case http.StatusBadRequest, http.StatusUnauthorized,
		http.StatusMethodNotAllowed, http.StatusNotFound, http.StatusNotImplemented,
		http.StatusMovedPermanently, http.StatusFound, http.StatusTemporaryRedirect, http.StatusPermanentRedirect:
		return false, false
	default:
		return true, false
	}
}

func probeLocalPorts() []Candidate {
	results := make([]*Candidate, len(commonLocalPorts))
	var wg sync.WaitGroup
	for i, item := range commonLocalPorts {
		wg.Add(1)
		go func(idx int, it struct {
			Port   int
			Scheme string
			Label  string
		}) {
			defer wg.Done()
			addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(it.Port))
			conn, err := net.DialTimeout("tcp", addr, 100*time.Millisecond)
			if err == nil {
				_ = conn.Close()
				scheme, needsAuth := sniffLocalProxyProtocol(addr, it.Scheme)
				if scheme == "http" {
					isProxy, httpAuth := verifyLocalHTTPProxy(addr)
					if !isProxy {
						return
					}
					needsAuth = needsAuth || httpAuth
				}
				lbl := it.Label
				if needsAuth && !strings.Contains(strings.ToLower(lbl), "auth") {
					lbl += " [auth]"
				}
				results[idx] = &Candidate{
					Label:   lbl,
					URL:     fmt.Sprintf("%s://127.0.0.1:%d", scheme, it.Port),
					Port:    it.Port,
					Scheme:  scheme,
					Source:  "port-probe",
					Running: true,
				}
			}
		}(i, item)
	}
	wg.Wait()
	var out []Candidate
	for _, c := range results {
		if c != nil {
			out = append(out, *c)
		}
	}
	return out
}

// ResetCache clears the cached Discover() report, resets custom DNS cache, and resets pooled safe HTTP transports.
func ResetCache() {
	discoverCacheMu.Lock()
	discoverCacheTime = time.Time{}
	discoverCacheReport = Report{}
	discoverCacheMu.Unlock()
	ResetDNSCache()
	resetSafeTransportPool()
}

// Discover probes OS proxy settings, local VPN ports, and active TUN interfaces (cached for 5s).
func Discover() Report {
	discoverCacheMu.Lock()
	if !discoverCacheTime.IsZero() && time.Since(discoverCacheTime) < discoverCacheTTL {
		rep := cloneReport(discoverCacheReport)
		discoverCacheMu.Unlock()
		return rep
	}
	discoverCacheMu.Unlock()

	tunActive, tunNames := detectTunInterfaces()
	rawCands := osSystemProxies()
	candidates := make([]Candidate, 0, len(rawCands)+4)
	seen := map[string]bool{}
	for _, c := range rawCands {
		dialStr := candidateDialURL(c)
		if u, err := url.Parse(dialStr); err == nil && isSelfRouterProxyURL(u) {
			continue
		}
		if seen[c.URL] {
			continue
		}
		seen[c.URL] = true
		candidates = append(candidates, c)
	}
	for _, c := range probeLocalPorts() {
		if u, err := url.Parse(candidateDialURL(c)); err == nil && isSelfRouterProxyURL(u) {
			continue
		}
		if !seen[c.URL] {
			seen[c.URL] = true
			candidates = append(candidates, c)
		}
	}
	if tunNames == nil {
		tunNames = []string{}
	}
	if candidates == nil {
		candidates = []Candidate{}
	}
	rep := Report{
		TunActive:  tunActive,
		TunNames:   tunNames,
		Candidates: candidates,
	}

	discoverCacheMu.Lock()
	discoverCacheReport = cloneReport(rep)
	discoverCacheTime = time.Now()
	discoverCacheMu.Unlock()
	return rep
}

func cloneReport(rep Report) Report {
	tunNames := make([]string, len(rep.TunNames))
	copy(tunNames, rep.TunNames)
	cands := make([]Candidate, len(rep.Candidates))
	copy(cands, rep.Candidates)
	return Report{
		TunActive:  rep.TunActive,
		TunNames:   tunNames,
		Candidates: cands,
	}
}

func readProxyConfig() (mode string, rawURL string) {
	var cfg struct {
		Mode    string `json:"mode"`
		Enabled *bool  `json:"enabled"`
		URL     string `json:"url"`
	}
	if raw, err := paths.ReadProxyConfigBytes(); err == nil {
		_ = json.Unmarshal(raw, &cfg)
	}
	if cfg.Enabled != nil && !*cfg.Enabled {
		return "direct", ""
	}
	return strings.ToLower(strings.TrimSpace(cfg.Mode)), strings.TrimSpace(cfg.URL)
}

func isManualOrAutoProxyMode(mode string) bool {
	switch mode {
	case "", "auto", "manual", "http", "https", "socks", "socks5", "socks5h":
		return true
	default:
		return false
	}
}

func isSelfRouterProxyURL(u *url.URL) bool {
	if u == nil || u.Host == "" {
		return false
	}
	host := strings.Trim(strings.ToLower(u.Hostname()), "[]")
	if host != "127.0.0.1" && host != "localhost" && host != "::1" {
		return false
	}
	rp := strings.TrimSpace(os.Getenv("ANTIGRAVITY_ROUTER_PORT"))
	if rp == "" {
		rp = "41999"
	}
	return u.Port() == rp
}

func hasExplicitEnvProxy() bool {
	for _, k := range []string{"HTTPS_PROXY", "https_proxy", "HTTP_PROXY", "http_proxy", "ALL_PROXY", "all_proxy"} {
		v := strings.TrimSpace(os.Getenv(k))
		if v == "" {
			continue
		}
		if u, err := url.Parse(v); err == nil && isSelfRouterProxyURL(u) {
			continue
		}
		return true
	}
	return false
}

// hasExplicitConfiguredProxy reports whether an explicit user-configured proxy (config file or env var)
// routes reqURL, ignoring speculative Discover() port probes.
func hasExplicitConfiguredProxy(reqURL *url.URL) bool {
	if reqURL == nil {
		return false
	}
	mode, rawURL := readProxyConfig()
	if mode == "direct" || mode == "tun" {
		return false
	}
	if mode == "dns" {
		return ActiveDNSResolver() != nil
	}
	if rawURL != "" && isManualOrAutoProxyMode(mode) {
		if u, err := url.Parse(rawURL); err == nil && u.Scheme != "" && u.Host != "" {
			return true
		}
	}
	if (mode == "auto" || mode == "") && hasExplicitEnvProxy() {
		if pReq, err := http.NewRequest(http.MethodGet, reqURL.String(), nil); err == nil {
			if pURL, pErr := envProxyFunc(pReq); pErr == nil && pURL != nil && pURL.Host != "" {
				return true
			}
		}
	}
	return false
}

func envProxyFunc(req *http.Request) (*url.URL, error) {
	if req == nil || req.URL == nil {
		return nil, nil
	}
	u, err := httpproxy.FromEnvironment().ProxyFunc()(req.URL)
	if err == nil && isSelfRouterProxyURL(u) {
		return nil, nil
	}
	return u, err
}

func isLoopbackEnvProxyAlive(pFn func(*http.Request) (*url.URL, error)) bool {
	req, err := http.NewRequest(http.MethodGet, "https://daily-cloudcode-pa.googleapis.com", nil)
	if err != nil || pFn == nil {
		return false
	}
	u, err := pFn(req)
	if err != nil || u == nil || u.Host == "" {
		return false
	}
	host := strings.Trim(strings.ToLower(u.Hostname()), "[]")
	if host != "127.0.0.1" && host != "localhost" && host != "::1" {
		return true
	}
	port := u.Port()
	if port == "" {
		switch strings.ToLower(u.Scheme) {
		case "https":
			port = "443"
		case "socks5", "socks5h", "socks":
			port = "1080"
		default:
			port = "80"
		}
	}
	conn, dErr := net.DialTimeout("tcp", net.JoinHostPort(host, port), 120*time.Millisecond)
	if dErr != nil {
		return false
	}
	_ = conn.Close()
	return true
}

// ResolveProxyFunc resolves an active proxy function from proxy.json, env vars, or live port discovery,
// preserving socks5h:// schemes for callers that configure a SOCKS5 DialContext directly.
func ResolveProxyFunc() func(*http.Request) (*url.URL, error) {
	mode, rawURL := readProxyConfig()
	if mode == "direct" || mode == "tun" || mode == "dns" {
		return nil
	}
	if rawURL != "" && isManualOrAutoProxyMode(mode) {
		if u, err := url.Parse(rawURL); err == nil && u.Scheme != "" && u.Host != "" {
			return http.ProxyURL(u)
		}
	}
	if mode == "auto" || mode == "" {
		inTest := os.Getenv("ANTIGRAVITY_TEST") == "1" || isGoTestBinary()
		if hasExplicitEnvProxy() && (inTest || isLoopbackEnvProxyAlive(envProxyFunc)) {
			if req, rErr := http.NewRequest(http.MethodGet, "https://daily-cloudcode-pa.googleapis.com", nil); rErr == nil {
				if u, uErr := envProxyFunc(req); uErr == nil && u != nil && !IsProxyQuarantined(u.String()) {
					return envProxyFunc
				}
			}
		}
		if !inTest {
			rep := Discover()
			if !rep.TunActive && len(rep.Candidates) > 0 {
				for _, c := range rep.Candidates {
					dialStr := candidateDialURL(c)
					if c.Running && dialStr != "" && !IsProxyQuarantined(dialStr) {
						if u, err := url.Parse(dialStr); err == nil && u.Scheme != "" && u.Host != "" && !isSelfRouterProxyURL(u) {
							return http.ProxyURL(u)
						}
					}
				}
				return nil
			}
		}
	}
	return envProxyFunc
}

// HTTPProxyFunc resolves an http.Transport Proxy function from proxy.json (legacy fallback proxy_config.json), env vars, or live port discovery.
// Schemes rejected by net/http's Transport.Proxy (such as socks5h:// or socks://) are normalized to socks5://.
func HTTPProxyFunc() func(*http.Request) (*url.URL, error) {
	pFn := ResolveProxyFunc()
	if pFn == nil {
		return nil
	}
	return func(req *http.Request) (*url.URL, error) {
		u, err := pFn(req)
		if err != nil || u == nil {
			return u, err
		}
		switch strings.ToLower(u.Scheme) {
		case "socks5h", "socks":
			cp := *u
			cp.Scheme = "socks5"
			return &cp, nil
		default:
			return u, nil
		}
	}
}
