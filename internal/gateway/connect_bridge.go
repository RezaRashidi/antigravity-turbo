package gateway

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/RezaRashidi/antigravity-suite-manager/internal/accounts"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/netprobe"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/paths"
	"golang.org/x/net/proxy"
)

const bridgeOAuthScopes = "https://www.googleapis.com/auth/cloud-platform https://www.googleapis.com/auth/userinfo.email https://www.googleapis.com/auth/userinfo.profile https://www.googleapis.com/auth/cclog https://www.googleapis.com/auth/experimentsandconfigs https://www.googleapis.com/auth/aicode"

var (
	googleAPIsTLSMu  sync.Mutex
	googleAPIsTLSDir string
	googleAPIsTLSExp time.Time
	googleAPIsTLSCfg *tls.Config

	connectTunnelSem = make(chan struct{}, 32)
)

func (d *DaemonServer) wrapConnectHandler(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodConnect {
			d.handleConnectBridge(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func isLoopbackRemoteAddr(remoteAddr string) bool {
	if strings.TrimSpace(remoteAddr) == "" {
		return false
	}
	host := remoteAddr
	if h, _, err := net.SplitHostPort(remoteAddr); err == nil {
		host = h
	}
	host = strings.Trim(strings.ToLower(host), "[]")
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func isBlockedConnectTarget(host string) bool {
	h := strings.Trim(strings.ToLower(strings.TrimSpace(host)), "[]")
	if h == "" || h == "localhost" || strings.HasSuffix(h, ".localhost") {
		return true
	}
	if ip := net.ParseIP(h); ip != nil {
		if ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified() || ip.IsMulticast() {
			return true
		}
	}
	return false
}

func loadGoogleAPIsBridgeTLSConfig() (*tls.Config, error) {
	cfgDir := paths.ConfigDir()
	googleAPIsTLSMu.Lock()
	defer googleAPIsTLSMu.Unlock()
	if googleAPIsTLSCfg != nil && googleAPIsTLSDir == cfgDir && time.Until(googleAPIsTLSExp) > 24*time.Hour {
		return googleAPIsTLSCfg, nil
	}
	caCert, caKey, caPEM, err := loadOrCreateLoopbackCA(cfgDir)
	if err != nil {
		return nil, err
	}
	_ = writeCombinedCABundle(cfgDir, caPEM)

	leafKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 62))
	if err != nil {
		return nil, err
	}
	now := time.Now().Add(-time.Hour)
	notAfter := now.Add(30 * 24 * time.Hour)
	tmpl := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: "www.googleapis.com"},
		NotBefore:             now,
		NotAfter:              notAfter,
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		DNSNames: []string{
			"www.googleapis.com",
			"people.googleapis.com",
			"oauth2.googleapis.com",
			"play.googleapis.com",
			"safebrowsing.googleapis.com",
			"clients2.google.com",
			"antigravity.google",
		},
		SubjectKeyId:   subjectKeyIDForECDSA(&leafKey.PublicKey),
		AuthorityKeyId: caCert.SubjectKeyId,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, caCert, &leafKey.PublicKey, caKey)
	if err != nil {
		return nil, err
	}
	tlsCfg := &tls.Config{
		Certificates: []tls.Certificate{{
			Certificate: [][]byte{der, caCert.Raw},
			PrivateKey:  leafKey,
		}},
		NextProtos: []string{"http/1.1"},
		MinVersion: tls.VersionTLS12,
	}
	googleAPIsTLSCfg = tlsCfg
	googleAPIsTLSDir = cfgDir
	googleAPIsTLSExp = notAfter
	return tlsCfg, nil
}

func (d *DaemonServer) resolveBridgeUpstreamProxyURL() string {
	selfPort := strconv.Itoa(d.port)
	isSelf := func(raw string) bool {
		u, err := url.Parse(strings.TrimSpace(raw))
		if err != nil || u.Host == "" {
			return false
		}
		h := strings.Trim(strings.ToLower(u.Hostname()), "[]")
		return (h == "127.0.0.1" || h == "localhost" || h == "::1") && u.Port() == selfPort
	}
	if up := strings.TrimSpace(os.Getenv("ANTIGRAVITY_UPSTREAM_PROXY")); up != "" && !isSelf(up) {
		return up
	}
	if rawCfg, err := paths.ReadProxyConfigBytes(); err == nil {
		var cfg struct {
			Mode    string `json:"mode"`
			Enabled *bool  `json:"enabled"`
			URL     string `json:"url"`
		}
		if json.Unmarshal(rawCfg, &cfg) == nil {
			if cfg.Enabled != nil && !*cfg.Enabled {
				return ""
			}
			m := strings.ToLower(strings.TrimSpace(cfg.Mode))
			if m == "dns" || m == "hosts" || m == "sni" || m == "custom_hosts" || m == "direct" || m == "tun" {
				return ""
			}
			if strings.TrimSpace(cfg.URL) != "" && !isSelf(cfg.URL) {
				return strings.TrimSpace(cfg.URL)
			}
		}
	}
	for _, k := range []string{"HTTPS_PROXY", "https_proxy", "ALL_PROXY", "all_proxy"} {
		if v := strings.TrimSpace(os.Getenv(k)); v != "" && !isSelf(v) {
			return v
		}
	}
	if pFn := netprobe.ResolveProxyFunc(); pFn != nil {
		if req, rErr := http.NewRequest(http.MethodGet, "https://www.googleapis.com", nil); rErr == nil {
			if u, uErr := pFn(req); uErr == nil && u != nil && u.Host != "" && !isSelf(u.String()) {
				return u.String()
			}
		}
	}
	return ""
}

func dialViaUpstreamProxy(ctx context.Context, proxyRaw, targetAddr string) (net.Conn, error) {
	u, err := url.Parse(proxyRaw)
	if err != nil || u.Host == "" {
		return (&net.Dialer{Timeout: 10 * time.Second}).DialContext(ctx, "tcp", targetAddr)
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme == "socks5" || scheme == "socks5h" || scheme == "socks" {
		var auth *proxy.Auth
		if u.User != nil {
			pw, _ := u.User.Password()
			auth = &proxy.Auth{User: u.User.Username(), Password: pw}
		}
		d, err := proxy.SOCKS5("tcp", u.Host, auth, &net.Dialer{Timeout: 10 * time.Second})
		if err != nil {
			return nil, err
		}
		if cd, ok := d.(proxy.ContextDialer); ok {
			return cd.DialContext(ctx, "tcp", targetAddr)
		}
		return d.Dial("tcp", targetAddr)
	}
	conn, err := (&net.Dialer{Timeout: 10 * time.Second}).DialContext(ctx, "tcp", u.Host)
	if err != nil {
		return nil, err
	}
	if scheme == "https" {
		tConn := tls.Client(conn, &tls.Config{ServerName: u.Hostname(), MinVersion: tls.VersionTLS12})
		if hErr := tConn.HandshakeContext(ctx); hErr != nil {
			_ = conn.Close()
			return nil, hErr
		}
		conn = tConn
	}
	proxyAuthHdr := ""
	if u.User != nil {
		pw, _ := u.User.Password()
		cred := base64.StdEncoding.EncodeToString([]byte(u.User.Username() + ":" + pw))
		proxyAuthHdr = "Proxy-Authorization: Basic " + cred + "\r\n"
	}
	if _, err := fmt.Fprintf(conn, "CONNECT %s HTTP/1.1\r\nHost: %s\r\n%s\r\n", targetAddr, targetAddr, proxyAuthHdr); err != nil {
		_ = conn.Close()
		return nil, err
	}
	_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, &http.Request{Method: http.MethodConnect})
	_ = conn.SetReadDeadline(time.Time{})
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		_ = conn.Close()
		return nil, fmt.Errorf("upstream CONNECT status %d", resp.StatusCode)
	}
	if br.Buffered() > 0 {
		if peeked, pErr := br.Peek(br.Buffered()); pErr == nil && len(peeked) > 0 {
			cp := append([]byte(nil), peeked...)
			return &prefixConn{Conn: conn, prefix: cp}, nil
		}
	}
	return conn, nil
}

func (d *DaemonServer) dialConnectUpstream(ctx context.Context, targetAddr string) (net.Conn, error) {
	select {
	case connectTunnelSem <- struct{}{}:
		defer func() { <-connectTunnelSem }()
	case <-ctx.Done():
		return nil, ctx.Err()
	default:
		return nil, fmt.Errorf("too many concurrent CONNECT dials")
	}
	// Enterprise Hub accounts never route through client proxies or anti-sanction custom DNS,
	// reject ISP sinkhole IPs immediately, and use a fast 3s fail-fast dial timeout.
	if d.isEnterpriseHubActiveForBridge() {
		return dialEnterpriseDirectConnect(ctx, targetAddr)
	}
	if px := d.resolveBridgeUpstreamProxyURL(); px != "" {
		return dialViaUpstreamProxy(ctx, px, targetAddr)
	}
	if dnsRes := netprobe.ActiveDNSResolver(); dnsRes != nil {
		return dnsRes.DialContext(ctx, "tcp", targetAddr)
	}
	if hostsRes := netprobe.ActiveHostsResolver(); hostsRes != nil {
		return hostsRes.DialContext(ctx, "tcp", targetAddr)
	}
	return (&net.Dialer{Timeout: 10 * time.Second}).DialContext(ctx, "tcp", targetAddr)
}

func isBridgeUserInfoRequest(r *http.Request) bool {
	auth := strings.TrimSpace(r.Header.Get("Authorization"))
	if len(auth) > 7 && strings.EqualFold(auth[:7], "Bearer ") {
		if accounts.IsEnterpriseBridgeToken(strings.TrimSpace(auth[7:])) {
			return true
		}
	}
	if tok := strings.TrimSpace(r.URL.Query().Get("access_token")); tok != "" {
		return accounts.IsEnterpriseBridgeToken(tok)
	}
	return false
}

func (d *DaemonServer) handleScopedGoogleAPIsBridgeConn(cliConn net.Conn, targetHost string) {
	if targetHost == "" {
		targetHost = "www.googleapis.com"
	}
	tlsCfg, err := loadGoogleAPIsBridgeTLSConfig()
	if err != nil {
		_ = cliConn.Close()
		return
	}
	tConn := tls.Server(cliConn, tlsCfg)
	defer func() { _ = tConn.Close() }()
	_ = tConn.SetDeadline(time.Now().Add(15 * time.Second))
	if err := tConn.Handshake(); err != nil {
		return
	}
	_ = tConn.SetDeadline(time.Time{})

	connCtx, connCancel := context.WithCancel(context.Background())
	defer connCancel()

	var (
		upstreamTr     *http.Transport
		upstreamClient *http.Client
	)
	defer func() {
		if upstreamTr != nil {
			upstreamTr.CloseIdleConnections()
		}
	}()

	br := bufio.NewReader(tConn)
	for {
		_ = tConn.SetReadDeadline(time.Now().Add(30 * time.Second))
		req, rErr := http.ReadRequest(br)
		if rErr != nil {
			break
		}
		_ = tConn.SetReadDeadline(time.Time{})

		entActive := d.isEnterpriseHubActiveForBridge()
		keepAlive := !req.Close && req.ProtoAtLeast(1, 1)
		handled, bodyBuf, canReuse := d.tryServeSyntheticGoogleAuth(tConn, req, targetHost, entActive, keepAlive)
		if handled {
			if !canReuse {
				break
			}
			continue
		}

		if upstreamClient == nil {
			upstreamTr, upstreamClient = d.buildLazyBridgeUpstreamClient(entActive)
		}
		outURL := "https://" + targetHost + req.URL.RequestURI()
		var reqBody io.Reader = req.Body
		if len(bodyBuf) > 0 {
			reqBody = io.MultiReader(bytes.NewReader(bodyBuf), req.Body)
		}
		outReq, reqErr := http.NewRequestWithContext(connCtx, req.Method, outURL, reqBody)
		if reqErr != nil {
			_, _ = io.WriteString(tConn, "HTTP/1.1 502 Bad Gateway\r\nContent-Length: 0\r\nConnection: close\r\n\r\n")
			break
		}
		outReq.Header = req.Header.Clone()
		outReq.Host = targetHost
		outReq.Close = true
		resp, doErr := upstreamClient.Do(outReq)
		if doErr != nil {
			_, _ = io.WriteString(tConn, "HTTP/1.1 502 Bad Gateway\r\nContent-Length: 0\r\nConnection: close\r\n\r\n")
			break
		}
		resp.Close = true
		_ = resp.Write(tConn)
		_ = resp.Body.Close()
		break
	}
}

func closeWriteConn(c net.Conn) {
	if pc, ok := c.(*prefixConn); ok {
		c = pc.Conn
	}
	if tc, ok := c.(*net.TCPConn); ok {
		_ = tc.CloseWrite()
	}
}

func (d *DaemonServer) handleConnectBridge(w http.ResponseWriter, r *http.Request) {
	// Fail-closed trust boundary: loopback non-browser non-ShareGW callers only.
	if !isLoopbackRemoteAddr(r.RemoteAddr) ||
		strings.TrimSpace(r.Header.Get("X-Agy-Remote-Gateway")) == "1" ||
		strings.TrimSpace(r.Header.Get("Origin")) != "" ||
		strings.TrimSpace(r.Header.Get("Sec-Fetch-Site")) != "" {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	target := strings.TrimSpace(r.Host)
	if target == "" {
		target = strings.TrimSpace(r.RequestURI)
	}
	host, portStr, err := net.SplitHostPort(target)
	if err != nil || host == "" {
		http.Error(w, "invalid CONNECT target", http.StatusBadRequest)
		return
	}
	portNum, pErr := strconv.Atoi(portStr)
	if pErr != nil || portNum <= 0 || portNum > 65535 {
		http.Error(w, "invalid CONNECT port", http.StatusBadRequest)
		return
	}
	if isBlockedConnectTarget(host) {
		http.Error(w, "blocked CONNECT target", http.StatusForbidden)
		return
	}
	hj, ok := w.(http.Hijacker)
	if !ok {
		http.Error(w, "hijacking unsupported", http.StatusInternalServerError)
		return
	}
	if d.shouldInterceptGoogleAuthBridge(host, portNum) {
		cliConn, brw, hErr := hj.Hijack()
		if hErr != nil {
			return
		}
		_, _ = io.WriteString(cliConn, "HTTP/1.1 200 Connection Established\r\n\r\n")
		if brw != nil && brw.Reader.Buffered() > 0 {
			if peeked, pErr := brw.Peek(brw.Reader.Buffered()); pErr == nil && len(peeked) > 0 {
				cliConn = &prefixConn{Conn: cliConn, prefix: append([]byte(nil), peeked...)}
			}
		}
		go d.handleScopedGoogleAPIsBridgeConn(cliConn, host)
		return
	}

	upConn, dErr := d.dialConnectUpstream(r.Context(), net.JoinHostPort(host, portStr))
	if dErr != nil {
		http.Error(w, "upstream dial failed", http.StatusBadGateway)
		return
	}
	cliConn, brw, hErr := hj.Hijack()
	if hErr != nil {
		_ = upConn.Close()
		return
	}
	_, _ = io.WriteString(cliConn, "HTTP/1.1 200 Connection Established\r\n\r\n")
	if brw != nil && brw.Reader.Buffered() > 0 {
		if peeked, err := brw.Peek(brw.Reader.Buffered()); err == nil && len(peeked) > 0 {
			_, _ = upConn.Write(peeked)
		}
	}
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		_, _ = io.Copy(upConn, cliConn)
		closeWriteConn(upConn)
	}()
	go func() {
		defer wg.Done()
		_, _ = io.Copy(cliConn, upConn)
		closeWriteConn(cliConn)
	}()
	go func() {
		wg.Wait()
		_ = upConn.Close()
		_ = cliConn.Close()
	}()
}

// BridgeTLSBundlePaths returns local_ca_bundle.pem and local_ca.pem paths under ConfigDir.
func BridgeTLSBundlePaths() (bundlePath, caPath string) {
	cfgDir := paths.ConfigDir()
	return filepath.Join(cfgDir, "local_ca_bundle.pem"), filepath.Join(cfgDir, "local_ca.pem")
}
