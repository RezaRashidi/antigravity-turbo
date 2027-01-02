package netprobe

import (
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestHTTPProxyFuncModesAndLegacyFallback(t *testing.T) {
	tmp := t.TempDir()
	cfgDir := filepath.Join(tmp, ".config", "antigravity")
	if err := os.MkdirAll(cfgDir, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("REAL_HOME", tmp)
	t.Setenv("HOME", tmp)
	t.Setenv("ANTIGRAVITY_CONFIG_DIR", cfgDir)
	t.Setenv("ANTIGRAVITY_TEST", "1")
	req := httptest.NewRequest(http.MethodGet, "https://example.org", nil)

	// 1) Legacy proxy_config.json fallback works when proxy.json absent
	_ = os.WriteFile(filepath.Join(cfgDir, "proxy_config.json"), []byte(`{"mode":"http","url":"http://127.0.0.1:7890"}`+"\n"), 0o600)
	pf := HTTPProxyFunc()
	u, err := pf(req)
	if err != nil || u == nil || u.String() != "http://127.0.0.1:7890" {
		t.Fatalf("expected legacy proxy_config.json url, got %v (%v)", u, err)
	}

	// 2) Primary proxy.json overrides proxy_config.json
	_ = os.WriteFile(filepath.Join(cfgDir, "proxy.json"), []byte(`{"mode":"manual","url":"socks5://127.0.0.1:1080"}`+"\n"), 0o600)
	pf2 := HTTPProxyFunc()
	u2, err := pf2(req)
	if err != nil || u2 == nil || u2.String() != "socks5://127.0.0.1:1080" {
		t.Fatalf("expected primary proxy.json url, got %v (%v)", u2, err)
	}

	// 3) Direct mode returns nil proxy func
	_ = os.WriteFile(filepath.Join(cfgDir, "proxy.json"), []byte(`{"mode":"direct"}`+"\n"), 0o600)
	if HTTPProxyFunc() != nil {
		t.Fatalf("expected nil ProxyFunc for direct mode")
	}

	rep := Discover()
	if rep.TunNames == nil || rep.Candidates == nil {
		t.Fatalf("expected non-nil slices from Discover()")
	}

	// Verify env proxy password redaction in Candidate.URL
	t.Setenv("HTTPS_PROXY", "http://alice:supersecret@127.0.0.1:7890")
	ResetCache()
	repEnv := Discover()
	for _, c := range repEnv.Candidates {
		if c.Source == "env" && (c.URL == "http://alice:supersecret@127.0.0.1:7890") {
			t.Fatalf("expected env proxy password redacted in Candidate.URL, got %q", c.URL)
		}
	}
	t.Setenv("HTTPS_PROXY", "")
	ResetCache()
}

func TestNewSafeHTTPClientAllowsLocalProxyAndPoolsTransport(t *testing.T) {
	ResetCache()
	defer ResetCache()

	proxySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("via-proxy"))
	}))
	defer proxySrv.Close()

	blockedLocal := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer blockedLocal.Close()

	tmp := t.TempDir()
	cfgDir := filepath.Join(tmp, ".config", "antigravity")
	_ = os.MkdirAll(cfgDir, 0o700)
	t.Setenv("REAL_HOME", tmp)
	t.Setenv("HOME", tmp)
	t.Setenv("ANTIGRAVITY_CONFIG_DIR", cfgDir)
	t.Setenv("ANTIGRAVITY_TEST", "1")
	_ = os.WriteFile(filepath.Join(cfgDir, "proxy.json"), []byte(`{"mode":"http","url":"`+proxySrv.URL+`"}`), 0o600)

	c1 := NewSafeHTTPClient(5 * time.Second)
	c2 := NewSafeHTTPClient(10 * time.Second)
	if c1.Transport != c2.Transport {
		t.Fatalf("expected pooled Transport reuse across NewSafeHTTPClient calls")
	}

	// Request through local proxy succeeds (SafeDialContext allows the resolved proxy addr)
	res, err := c1.Get("http://example.org/test")
	if err != nil {
		t.Fatalf("expected request via local HTTP proxy to succeed, got: %v", err)
	}
	_ = res.Body.Close()

	// Direct dial to a non-proxy loopback port must still be blocked
	_ = os.WriteFile(filepath.Join(cfgDir, "proxy.json"), []byte(`{"mode":"direct"}`), 0o600)
	cDirect := NewSafeHTTPClient(5 * time.Second)
	if res2, err := cDirect.Get(blockedLocal.URL); err == nil {
		_ = res2.Body.Close()
		t.Fatalf("expected direct loopback request to %s to be blocked", blockedLocal.URL)
	}
}

func TestSOCKS5HProxyConfigUsesSOCKS5DialerNotHTTPProxyURL(t *testing.T) {
	ResetCache()
	defer ResetCache()

	tmp := t.TempDir()
	cfgDir := filepath.Join(tmp, ".config", "antigravity")
	_ = os.MkdirAll(cfgDir, 0o700)
	t.Setenv("REAL_HOME", tmp)
	t.Setenv("HOME", tmp)
	t.Setenv("ANTIGRAVITY_CONFIG_DIR", cfgDir)
	t.Setenv("ANTIGRAVITY_TEST", "1")
	_ = os.WriteFile(filepath.Join(cfgDir, "proxy.json"), []byte(`{"mode":"manual","url":"socks5h://alice:secret@127.0.0.1:10808"}`), 0o600)

	// HTTPProxyFunc normalizes socks5h -> socks5 so raw http.Transport.Proxy callers never fail on scheme "socks5h".
	req := httptest.NewRequest(http.MethodGet, "https://example.org", nil)
	if u, err := HTTPProxyFunc()(req); err != nil || u == nil || u.Scheme != "socks5" {
		t.Fatalf("expected normalized socks5 scheme from HTTPProxyFunc, got %v (%v)", u, err)
	}

	// ResolveProxyFunc preserves socks5h, and ConfigureTransportProxy clears tr.Proxy & sets SOCKS5 DialContext.
	tr := &http.Transport{}
	if err := ConfigureTransportProxy(tr, ResolveProxyFunc(), SafeDialOptions{Timeout: 2 * time.Second}); err != nil {
		t.Fatalf("ConfigureTransportProxy failed: %v", err)
	}
	if tr.Proxy != nil {
		t.Fatalf("expected tr.Proxy == nil for socks5h:// transport")
	}
	if tr.DialContext == nil {
		t.Fatalf("expected non-nil SOCKS5 DialContext")
	}
}

func TestIsTunInterfaceNameDetectsModernClients(t *testing.T) {
	for _, wantTrue := range []string{"tun0", "throne-tun", "kiri0", "xray-tun", "nekoray-tun", "mihomo0", "singbox_tun", "utun4", "wg0"} {
		if !isTunInterfaceName(wantTrue) {
			t.Fatalf("expected isTunInterfaceName(%q)=true", wantTrue)
		}
	}
	for _, wantFalse := range []string{"eno1", "eth0", "wlan0", "docker0", "br-30b80edd99e5", "lo"} {
		if isTunInterfaceName(wantFalse) {
			t.Fatalf("expected isTunInterfaceName(%q)=false", wantFalse)
		}
	}
}

func TestCommonLocalPortsAndSOCKS5Sniff(t *testing.T) {
	seen := map[int]bool{}
	for _, item := range commonLocalPorts {
		seen[item.Port] = true
	}
	for _, reqPort := range []int{1075, 1076, 2070, 2080, 7890, 10808} {
		if !seen[reqPort] {
			t.Fatalf("expected commonLocalPorts to include %d", reqPort)
		}
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	go func() {
		conn, aErr := ln.Accept()
		if aErr != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		var buf [3]byte
		if _, rErr := conn.Read(buf[:]); rErr == nil && buf[0] == 0x05 {
			_, _ = conn.Write([]byte{0x05, 0x00})
		}
	}()
	scheme, needsAuth, ok := VerifyLocalProxy(ln.Addr().String(), "http")
	if !ok || scheme != "socks5" || needsAuth {
		t.Fatalf("expected socks5/no-auth verify, got scheme=%q auth=%v ok=%v", scheme, needsAuth, ok)
	}
}

func TestVerifyLocalProxy_RFC1928AuthAndStrictHTTP(t *testing.T) {
	// 1. SOCKS5 requiring user/pass (0x02) must be detected as socks5 with needsAuth=true.
	lnAuth, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = lnAuth.Close() }()
	go func() {
		conn, aErr := lnAuth.Accept()
		if aErr != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		var buf [4]byte
		if n, rErr := conn.Read(buf[:]); rErr == nil && n >= 3 && buf[0] == 0x05 {
			_, _ = conn.Write([]byte{0x05, 0x02})
		}
	}()
	if sc, auth, ok := VerifyLocalProxy(lnAuth.Addr().String(), "socks5"); !ok || sc != "socks5" || !auth {
		t.Fatalf("expected socks5 auth=true ok=true, got sc=%q auth=%v ok=%v", sc, auth, ok)
	}

	// 2. Non-proxy HTTP 400/500 server on a socks5-hint port must be REJECTED (not mislabeled as socks5 or http!).
	lnBad, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = lnBad.Close() }()
	go func() {
		for {
			conn, aErr := lnBad.Accept()
			if aErr != nil {
				return
			}
			go func(c net.Conn) {
				defer func() { _ = c.Close() }()
				var buf [256]byte
				_, _ = c.Read(buf[:])
				_, _ = c.Write([]byte("HTTP/1.1 400 Bad Request\r\nContent-Length: 0\r\n\r\n"))
			}(conn)
		}
	}()
	if sc, auth, ok := VerifyLocalProxy(lnBad.Addr().String(), "socks5"); ok {
		t.Fatalf("expected HTTP 400 app on socks5 port to be rejected, got sc=%q auth=%v ok=%v", sc, auth, ok)
	}
}

func TestIsLoopbackEnvProxyAlive(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	aliveURL := "http://" + ln.Addr().String()
	t.Setenv("HTTPS_PROXY", aliveURL)
	if !isLoopbackEnvProxyAlive(envProxyFunc) {
		_ = ln.Close()
		t.Fatalf("expected live loopback env proxy %s to report alive", aliveURL)
	}
	_ = ln.Close()
	if isLoopbackEnvProxyAlive(envProxyFunc) {
		t.Fatalf("expected closed loopback env proxy %s to report dead", aliveURL)
	}
	t.Setenv("HTTPS_PROXY", "http://proxy.example.org:8080")
	if !isLoopbackEnvProxyAlive(envProxyFunc) {
		t.Fatalf("expected remote env proxy to stay allowed without local dial")
	}
}

func TestVerifyLocalHTTPProxyRejectsNonProxyAPIs(t *testing.T) {
	// Simulate Mihomo external-controller REST API replying 405 Method Not Allowed to CONNECT.
	apiLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = apiLn.Close() }()
	go func() {
		conn, aErr := apiLn.Accept()
		if aErr != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		var buf [256]byte
		_, _ = conn.Read(buf[:])
		_, _ = conn.Write([]byte("HTTP/1.1 405 Method Not Allowed\r\nContent-Length: 0\r\n\r\n"))
	}()
	if ok, _ := verifyLocalHTTPProxy(apiLn.Addr().String()); ok {
		t.Fatalf("expected 405 Method Not Allowed server to be rejected as HTTP proxy")
	}

	// Simulate non-proxy origin web server replying 400 Bad Request to CONNECT.
	badReqLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = badReqLn.Close() }()
	go func() {
		conn, aErr := badReqLn.Accept()
		if aErr != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		var buf [256]byte
		_, _ = conn.Read(buf[:])
		_, _ = conn.Write([]byte("HTTP/1.1 400 Bad Request\r\nContent-Length: 0\r\n\r\n"))
	}()
	if ok, _ := verifyLocalHTTPProxy(badReqLn.Addr().String()); ok {
		t.Fatalf("expected 400 Bad Request origin web server to be rejected as HTTP proxy")
	}

	// Simulate real HTTP proxy requiring auth (407 Proxy Authentication Required).
	proxyLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = proxyLn.Close() }()
	go func() {
		conn, aErr := proxyLn.Accept()
		if aErr != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		var buf [256]byte
		_, _ = conn.Read(buf[:])
		_, _ = conn.Write([]byte("HTTP/1.1 407 Proxy Authentication Required\r\nContent-Length: 0\r\n\r\n"))
	}()
	if ok, auth := verifyLocalHTTPProxy(proxyLn.Addr().String()); !ok || !auth {
		t.Fatalf("expected 407 HTTP proxy to be accepted with needsAuth=true, got ok=%v auth=%v", ok, auth)
	}
}

func TestCustomDNSModeInProxyConfigAndResolverCache(t *testing.T) {
	tmp := t.TempDir()
	cfgDir := filepath.Join(tmp, ".config", "antigravity")
	if err := os.MkdirAll(cfgDir, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("REAL_HOME", tmp)
	t.Setenv("HOME", tmp)
	t.Setenv("ANTIGRAVITY_CONFIG_DIR", cfgDir)
	t.Setenv("ANTIGRAVITY_TEST", "1")
	ResetCache()
	defer ResetCache()

	dnsJSON := `{"mode":"dns","enabled":true,"dns_servers":["178.22.122.100","https://free.shecan.ir/dns-query"],"dns_bootstrap":"178.22.122.100","dns_prefer_ipv4":true}`
	if err := os.WriteFile(filepath.Join(cfgDir, "proxy.json"), []byte(dnsJSON+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ResetCache()

	if pf := ResolveProxyFunc(); pf != nil {
		t.Fatalf("expected nil ProxyFunc when mode=dns so transport uses custom DNS dialer")
	}
	if res := ActiveDNSResolver(); res == nil {
		t.Fatalf("expected active custom DNS resolver when mode=dns")
	}
	if sum := ActiveDNSSummary(); sum != "dns://178.22.122.100 (UDP) +1" {
		t.Fatalf("unexpected ActiveDNSSummary: %q", sum)
	}
	reqURL := httptest.NewRequest(http.MethodGet, "https://oauth2.googleapis.com/token", nil).URL
	if !hasExplicitConfiguredProxy(reqURL) {
		t.Fatalf("expected hasExplicitConfiguredProxy(reqURL) true in custom dns mode")
	}

	// Verify localhost resolution still works with AllowLoopback when custom DNS is active.
	ips, err := resolveHostIPs(t.Context(), "localhost", "localhost", false, func(ip net.IP) error {
		if ip.IsLoopback() {
			return nil
		}
		return os.ErrPermission
	})
	if err != nil || len(ips) == 0 {
		t.Fatalf("expected localhost to resolve cleanly when custom DNS active, got ips=%v err=%v", ips, err)
	}
	// Verify bypassCustomDNS=true always skips ActiveDNSResolver().
	ipsBypass, err := resolveHostIPs(t.Context(), "localhost", "localhost", true, func(ip net.IP) error {
		if ip.IsLoopback() {
			return nil
		}
		return os.ErrPermission
	})
	if err != nil || len(ipsBypass) == 0 {
		t.Fatalf("expected bypassCustomDNS=true to use OS DNS cleanly, got ips=%v err=%v", ipsBypass, err)
	}

	// Switching back to direct clears custom DNS resolver cleanly.
	if err := os.WriteFile(filepath.Join(cfgDir, "proxy.json"), []byte(`{"mode":"direct"}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ResetCache()
	if res := ActiveDNSResolver(); res != nil {
		t.Fatalf("expected nil DNS resolver after switching to direct mode")
	}
}
