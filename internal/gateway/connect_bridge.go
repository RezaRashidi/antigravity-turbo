package gateway

import (
	"bufio"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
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
	"github.com/RezaRashidi/antigravity-suite-manager/internal/paths"
	"golang.org/x/net/proxy"
)

const bridgeOAuthScopes = "https://www.googleapis.com/auth/cloud-platform https://www.googleapis.com/auth/userinfo.email https://www.googleapis.com/auth/userinfo.profile https://www.googleapis.com/auth/cclog https://www.googleapis.com/auth/experimentsandconfigs https://www.googleapis.com/auth/aicode"

var (
	googleAPIsTLSMu  sync.Mutex
	googleAPIsTLSExp time.Time
	googleAPIsTLSCfg *tls.Config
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
	googleAPIsTLSMu.Lock()
	defer googleAPIsTLSMu.Unlock()
	if googleAPIsTLSCfg != nil && time.Until(googleAPIsTLSExp) > 24*time.Hour {
		return googleAPIsTLSCfg, nil
	}
	cfgDir := paths.ConfigDir()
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
		DNSNames:              []string{"www.googleapis.com"},
		SubjectKeyId:          subjectKeyIDForECDSA(&leafKey.PublicKey),
		AuthorityKeyId:        caCert.SubjectKeyId,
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
			if m != "direct" && m != "tun" && strings.TrimSpace(cfg.URL) != "" && !isSelf(cfg.URL) {
				return strings.TrimSpace(cfg.URL)
			}
		}
	}
	for _, k := range []string{"HTTPS_PROXY", "https_proxy", "ALL_PROXY", "all_proxy"} {
		if v := strings.TrimSpace(os.Getenv(k)); v != "" && !isSelf(v) {
			return v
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
		return d.Dial("tcp", targetAddr)
	}
	conn, err := (&net.Dialer{Timeout: 10 * time.Second}).DialContext(ctx, "tcp", u.Host)
	if err != nil {
		return nil, err
	}
	if _, err := fmt.Fprintf(conn, "CONNECT %s HTTP/1.1\r\nHost: %s\r\n\r\n", targetAddr, targetAddr); err != nil {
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
	return conn, nil
}

func (d *DaemonServer) dialConnectUpstream(ctx context.Context, targetAddr string) (net.Conn, error) {
	if px := d.resolveBridgeUpstreamProxyURL(); px != "" {
		return dialViaUpstreamProxy(ctx, px, targetAddr)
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

func (d *DaemonServer) handleScopedGoogleAPIsBridgeConn(cliConn net.Conn) {
	tlsCfg, err := loadGoogleAPIsBridgeTLSConfig()
	if err != nil {
		_ = cliConn.Close()
		return
	}
	tConn := tls.Server(cliConn, tlsCfg)
	_ = tConn.SetDeadline(time.Now().Add(15 * time.Second))
	if err := tConn.Handshake(); err != nil {
		_ = tConn.Close()
		return
	}
	_ = tConn.SetDeadline(time.Time{})

	upstreamClient := &http.Client{
		Timeout: 30 * time.Second,
		Transport: &http.Transport{
			Proxy: func(_ *http.Request) (*url.URL, error) {
				if px := d.resolveBridgeUpstreamProxyURL(); px != "" {
					return url.Parse(px)
				}
				return nil, nil
			},
			TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12},
		},
	}

	br := bufio.NewReader(tConn)
	for {
		_ = tConn.SetReadDeadline(time.Now().Add(60 * time.Second))
		req, rErr := http.ReadRequest(br)
		if rErr != nil {
			break
		}
		_ = tConn.SetReadDeadline(time.Time{})
		if (req.URL.Path == "/oauth2/v2/userinfo" || req.URL.Path == "/oauth2/v3/tokeninfo") && isBridgeUserInfoRequest(req) {
			var payload []byte
			if req.URL.Path == "/oauth2/v2/userinfo" {
				payload, _ = json.Marshal(map[string]any{
					"id":             "0",
					"email":          accounts.EnterpriseBridgeIdentityEmail,
					"verified_email": true,
					"name":           "Enterprise Workspace",
				})
			} else {
				payload, _ = json.Marshal(map[string]any{
					"sub":            "0",
					"email":          accounts.EnterpriseBridgeIdentityEmail,
					"email_verified": "true",
					"expires_in":     "999999999",
					"scope":          bridgeOAuthScopes,
				})
			}
			_, _ = fmt.Fprintf(tConn, "HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: %d\r\nConnection: close\r\n\r\n%s", len(payload), payload)
			break
		}
		// All non-bridge requests (e.g., Gmail/Drive/Calendar plugin real OAuth userinfo or API calls)
		// pass straight through to the real https://www.googleapis.com with strict TLS verification.
		outURL := "https://www.googleapis.com" + req.URL.RequestURI()
		outReq, err := http.NewRequestWithContext(context.Background(), req.Method, outURL, req.Body)
		if err != nil {
			_, _ = io.WriteString(tConn, "HTTP/1.1 502 Bad Gateway\r\nContent-Length: 0\r\nConnection: close\r\n\r\n")
			break
		}
		outReq.Header = req.Header.Clone()
		outReq.Host = "www.googleapis.com"
		resp, err := upstreamClient.Do(outReq)
		if err != nil {
			_, _ = io.WriteString(tConn, "HTTP/1.1 502 Bad Gateway\r\nContent-Length: 0\r\nConnection: close\r\n\r\n")
			break
		}
		resp.Close = true
		_ = resp.Write(tConn)
		_ = resp.Body.Close()
		break
	}
	_ = tConn.Close()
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
	if strings.EqualFold(host, "www.googleapis.com") && portNum == 443 && accounts.IsEnterpriseBridgeTokenActive() {
		cliConn, _, hErr := hj.Hijack()
		if hErr != nil {
			return
		}
		_, _ = io.WriteString(cliConn, "HTTP/1.1 200 Connection Established\r\n\r\n")
		go d.handleScopedGoogleAPIsBridgeConn(cliConn)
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
	go func() {
		_, _ = io.Copy(upConn, cliConn)
		if tc, ok := upConn.(*net.TCPConn); ok {
			_ = tc.CloseWrite()
		} else {
			_ = upConn.Close()
		}
	}()
	go func() {
		_, _ = io.Copy(cliConn, upConn)
		if tc, ok := cliConn.(*net.TCPConn); ok {
			_ = tc.CloseWrite()
		} else {
			_ = cliConn.Close()
		}
	}()
}

// BridgeTLSBundlePaths returns local_ca_bundle.pem and local_ca.pem paths under ConfigDir.
func BridgeTLSBundlePaths() (bundlePath, caPath string) {
	cfgDir := paths.ConfigDir()
	return filepath.Join(cfgDir, "local_ca_bundle.pem"), filepath.Join(cfgDir, "local_ca.pem")
}
