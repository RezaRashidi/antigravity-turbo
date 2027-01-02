package gateway

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/RezaRashidi/antigravity-suite-manager/internal/accounts"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/netprobe"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/paths"
)

const (
	enterpriseConnectDialTimeout = 3 * time.Second
	maxBridgeReqBodyBytes        = 64 << 10
	antigravityClientMetadata    = `{"client_id":"https://antigravity.google/oauth/client-metadata.json","client_name":"Antigravity","redirect_uris":["http://127.0.0.1/oauth-callback"]}`
)

var (
	connectLookupIPAddr = func(ctx context.Context, host string) ([]net.IPAddr, error) {
		return net.DefaultResolver.LookupIPAddr(ctx, host)
	}

	nativeEmailCacheMu     sync.Mutex
	nativeEmailCacheDir    string
	nativeEmailCacheSig    string
	nativeEmailCacheResult string
)

func isIranianSinkholeIP(ip net.IP) bool {
	ip4 := ip.To4()
	return ip4 != nil && ip4[0] == 10 && ip4[1] == 10 && ip4[2] == 34 && ip4[3] >= 34 && ip4[3] <= 36
}

func dialEnterpriseDirectConnect(ctx context.Context, targetAddr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(targetAddr)
	if err != nil {
		return nil, fmt.Errorf("invalid CONNECT target %q: %w", targetAddr, err)
	}
	dialCtx, cancel := context.WithTimeout(ctx, enterpriseConnectDialTimeout)
	defer cancel()
	dialer := &net.Dialer{Timeout: enterpriseConnectDialTimeout, KeepAlive: 30 * time.Second}

	cleanHost := strings.Trim(strings.TrimSpace(host), "[]")
	if ip := net.ParseIP(cleanHost); ip != nil {
		if isIranianSinkholeIP(ip) {
			return nil, fmt.Errorf("international internet unreachable (ISP sinkhole %s)", ip.String())
		}
		return dialer.DialContext(dialCtx, "tcp", net.JoinHostPort(ip.String(), port))
	}

	addrs, lErr := connectLookupIPAddr(dialCtx, cleanHost)
	if lErr != nil {
		return nil, lErr
	}
	if len(addrs) == 0 {
		return nil, fmt.Errorf("DNS lookup returned no addresses for %s", cleanHost)
	}
	for _, a := range addrs {
		if isIranianSinkholeIP(a.IP) {
			return nil, fmt.Errorf("international internet unreachable (ISP sinkhole %s for %s)", a.IP.String(), cleanHost)
		}
	}
	return dialer.DialContext(dialCtx, "tcp", net.JoinHostPort(addrs[0].IP.String(), port))
}

func (d *DaemonServer) buildLazyBridgeUpstreamClient(entActive bool) (*http.Transport, *http.Client) {
	tr := &http.Transport{
		Proxy: func(_ *http.Request) (*url.URL, error) {
			if entActive {
				return nil, nil
			}
			if px := d.resolveBridgeUpstreamProxyURL(); px != "" {
				u, uErr := url.Parse(px)
				if uErr != nil {
					return nil, uErr
				}
				if strings.EqualFold(u.Scheme, "socks5h") || strings.EqualFold(u.Scheme, "socks") {
					u.Scheme = "socks5"
				}
				return u, nil
			}
			return nil, nil
		},
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			if entActive {
				return dialEnterpriseDirectConnect(ctx, addr)
			}
			if d.resolveBridgeUpstreamProxyURL() == "" {
				if dnsRes := netprobe.ActiveDNSResolver(); dnsRes != nil {
					return dnsRes.DialContext(ctx, network, addr)
				}
				if hostsRes := netprobe.ActiveHostsResolver(); hostsRes != nil {
					return hostsRes.DialContext(ctx, network, addr)
				}
			}
			return (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}).DialContext(ctx, network, addr)
		},
		IdleConnTimeout: 30 * time.Second,
		TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12},
	}
	timeout := 30 * time.Second
	if entActive {
		timeout = 6 * time.Second
	}
	return tr, &http.Client{
		Timeout:   timeout,
		Transport: tr,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

func (d *DaemonServer) isEnterpriseHubActiveForBridge() bool {
	tgt := d.activeEnterpriseProxyTarget()
	if tgt.Scope == "enterprise_domain" || tgt.Scope == "enterprise_lan" {
		return true
	}
	store := d.accountsLoad()
	cached := accounts.GetCachedStore()
	if cached == nil {
		return false
	}
	for _, em := range []string{store.ActiveDefault, store.ActiveApp, store.ActiveIde} {
		k := strings.ToLower(strings.TrimSpace(em))
		if k == "" {
			continue
		}
		if rec := cached.ByID[k]; rec != nil && rec.Provider == "enterprise_hub" {
			return true
		}
	}
	return false
}

func isEnterpriseTelemetrySinkHost(host string) bool {
	return strings.EqualFold(host, "play.googleapis.com") ||
		strings.EqualFold(host, "safebrowsing.googleapis.com") ||
		strings.EqualFold(host, "clients2.google.com") ||
		strings.EqualFold(host, "antigravity.google")
}

func (d *DaemonServer) shouldInterceptGoogleAuthBridge(host string, portNum int) bool {
	if portNum != 443 {
		return false
	}
	isAuthHost := strings.EqualFold(host, "www.googleapis.com") ||
		strings.EqualFold(host, "people.googleapis.com") ||
		strings.EqualFold(host, "oauth2.googleapis.com")
	if isAuthHost {
		return accounts.IsEnterpriseBridgeTokenActive() || d.isEnterpriseHubActiveForBridge()
	}
	if isEnterpriseTelemetrySinkHost(host) {
		return d.isEnterpriseHubActiveForBridge()
	}
	return false
}

func oauthGrantType(body []byte) string {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		return ""
	}
	if trimmed[0] == '{' {
		var doc struct {
			GrantType string `json:"grant_type"`
		}
		if json.Unmarshal(trimmed, &doc) == nil {
			return strings.ToLower(strings.TrimSpace(doc.GrantType))
		}
		return ""
	}
	vals, err := url.ParseQuery(string(trimmed))
	if err != nil {
		low := strings.ToLower(string(trimmed))
		if strings.Contains(low, "grant_type=authorization_code") {
			return "authorization_code"
		}
		if strings.Contains(low, "grant_type=refresh_token") {
			return "refresh_token"
		}
		return ""
	}
	return strings.ToLower(strings.TrimSpace(vals.Get("grant_type")))
}

func isOAuthRefreshTokenBody(body []byte) bool {
	return oauthGrantType(body) == "refresh_token"
}

// readStoredNativeGoogleEmail inspects ~/.gemini/jetski-standalone-oauth-token* for a stored
// non-bridge id_token_email (Scenario B) so synthetic userinfo/tokeninfo responses match LS's
// cached identity and prevent eviction/logout while Enterprise Hub is active.
func readStoredNativeGoogleEmail() string {
	gemDir := filepath.Join(paths.HomeDir(), ".gemini")
	cands := []string{
		filepath.Join(gemDir, "jetski-standalone-oauth-token-unified"),
		filepath.Join(gemDir, "jetski-standalone-oauth-token"),
	}
	var sigB strings.Builder
	for _, fp := range cands {
		if st, err := os.Stat(fp); err == nil {
			fmt.Fprintf(&sigB, "%d:%d|", st.ModTime().UnixNano(), st.Size())
		} else {
			sigB.WriteString("-|")
		}
	}
	sig := sigB.String()

	nativeEmailCacheMu.Lock()
	if nativeEmailCacheDir == gemDir && nativeEmailCacheSig == sig {
		res := nativeEmailCacheResult
		nativeEmailCacheMu.Unlock()
		return res
	}
	nativeEmailCacheMu.Unlock()

	found := ""
	for _, fp := range cands {
		raw, err := os.ReadFile(fp)
		if err != nil || len(raw) == 0 || accounts.IsEnterpriseBridgeTokenDoc(raw) {
			continue
		}
		clean := bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF})
		var doc struct {
			IDTokenEmail string `json:"id_token_email"`
			Email        string `json:"email"`
		}
		if json.Unmarshal(clean, &doc) != nil {
			continue
		}
		em := strings.TrimSpace(doc.IDTokenEmail)
		if em == "" {
			em = strings.TrimSpace(doc.Email)
		}
		if em != "" && strings.Contains(em, "@") && !accounts.IsEnterpriseBridgeEmail(em) {
			found = em
			break
		}
	}

	nativeEmailCacheMu.Lock()
	nativeEmailCacheDir = gemDir
	nativeEmailCacheSig = sig
	nativeEmailCacheResult = found
	nativeEmailCacheMu.Unlock()
	return found
}

func resolveSyntheticBridgeIdentityEmail(isBridgeTok, entActive bool) string {
	if !isBridgeTok && entActive {
		if nativeEmail := readStoredNativeGoogleEmail(); nativeEmail != "" {
			return nativeEmail
		}
	}
	return accounts.EnterpriseBridgeIdentityEmail
}

func connHeaderValue(keepAlive bool) string {
	if keepAlive {
		return "keep-alive"
	}
	return "close"
}

func writeLocalBridgeJSON(conn net.Conn, statusLine string, payload []byte, keepAlive bool) {
	_, _ = fmt.Fprintf(conn, "HTTP/1.1 %s\r\nContent-Type: application/json\r\nContent-Length: %d\r\nConnection: %s\r\n\r\n%s",
		statusLine, len(payload), connHeaderValue(keepAlive), payload)
}

func writeLocalBridgeNoContent(conn net.Conn, keepAlive bool) {
	_, _ = fmt.Fprintf(conn, "HTTP/1.1 204 No Content\r\nConnection: %s\r\n\r\n", connHeaderValue(keepAlive))
}

func readBridgeRequestBody(req *http.Request) ([]byte, bool) {
	if req == nil || req.Body == nil {
		return nil, true
	}
	buf, err := io.ReadAll(io.LimitReader(req.Body, maxBridgeReqBodyBytes+1))
	if err != nil {
		return buf, false
	}
	if len(buf) > maxBridgeReqBodyBytes {
		return buf[:maxBridgeReqBodyBytes], false
	}
	_ = req.Body.Close()
	return buf, true
}

func (d *DaemonServer) tryServeTelemetrySink(tConn net.Conn, req *http.Request, targetHost string, keepAlive bool) (bool, bool) {
	switch strings.ToLower(strings.TrimSpace(targetHost)) {
	case "play.googleapis.com", "safebrowsing.googleapis.com":
		_, drained := readBridgeRequestBody(req)
		reuse := keepAlive && drained
		writeLocalBridgeJSON(tConn, "200 OK", []byte(`{}`), reuse)
		return true, reuse
	case "clients2.google.com":
		_, drained := readBridgeRequestBody(req)
		reuse := keepAlive && drained
		writeLocalBridgeNoContent(tConn, reuse)
		return true, reuse
	case "antigravity.google":
		switch req.URL.Path {
		case "/api/releases.json", "/api/learning-index.json":
			_, drained := readBridgeRequestBody(req)
			reuse := keepAlive && drained
			writeLocalBridgeJSON(tConn, "200 OK", []byte(`{}`), reuse)
			return true, reuse
		case "/oauth/client-metadata.json":
			_, drained := readBridgeRequestBody(req)
			reuse := keepAlive && drained
			writeLocalBridgeJSON(tConn, "200 OK", []byte(antigravityClientMetadata), reuse)
			return true, reuse
		}
	}
	return false, false
}

// tryServeSyntheticGoogleAuth locally satisfies Google OAuth refresh, userinfo, tokeninfo,
// People API probes, and non-essential telemetry/metadata hosts when the onboarding bridge OR
// an Enterprise Hub account is active, eliminating all Google internet/VPN dependencies.
func (d *DaemonServer) tryServeSyntheticGoogleAuth(tConn net.Conn, req *http.Request, targetHost string, entActive, keepAlive bool) (bool, []byte, bool) {
	if entActive && isEnterpriseTelemetrySinkHost(targetHost) {
		if handled, reuse := d.tryServeTelemetrySink(tConn, req, targetHost, keepAlive); handled {
			return true, nil, reuse
		}
	}

	isBridgeTok := isBridgeUserInfoRequest(req)

	if strings.EqualFold(targetHost, "oauth2.googleapis.com") {
		bodyBuf, drained := readBridgeRequestBody(req)
		reuse := keepAlive && drained
		if req.URL.Path == "/token" {
			gt := oauthGrantType(bodyBuf)
			// Never hijack interactive Google OAuth login authorization_code exchanges.
			if gt == "authorization_code" {
				return false, bodyBuf, false
			}
			if isBridgeTok || (entActive && gt == "refresh_token") {
				payload, _ := json.Marshal(map[string]any{
					"access_token": accounts.EnterpriseBridgeAccessToken,
					"token_type":   "Bearer",
					"expires_in":   3600,
					"scope":        bridgeOAuthScopes,
				})
				writeLocalBridgeJSON(tConn, "200 OK", payload, reuse)
				return true, nil, reuse
			}
		}
		if req.URL.Path == "/tokeninfo" && (isBridgeTok || entActive) {
			identEmail := resolveSyntheticBridgeIdentityEmail(isBridgeTok, entActive)
			payload, _ := json.Marshal(map[string]any{
				"sub":            "0",
				"email":          identEmail,
				"email_verified": "true",
				"expires_in":     "999999999",
				"scope":          bridgeOAuthScopes,
			})
			writeLocalBridgeJSON(tConn, "200 OK", payload, reuse)
			return true, nil, reuse
		}
		if isBridgeTok {
			writeLocalBridgeJSON(tConn, "401 Unauthorized", []byte(`{"error":"bridge_token_local_only"}`), reuse)
			return true, nil, reuse
		}
		return false, bodyBuf, false
	}

	isSimUserInfo := req.URL.Path == "/oauth2/v1/userinfo" ||
		req.URL.Path == "/oauth2/v2/userinfo" ||
		req.URL.Path == "/oauth2/v3/userinfo" ||
		req.URL.Path == "/userinfo/v2/me"
	isSimTokenInfo := req.URL.Path == "/oauth2/v1/tokeninfo" ||
		req.URL.Path == "/oauth2/v2/tokeninfo" ||
		req.URL.Path == "/oauth2/v3/tokeninfo"
	isPeople := strings.EqualFold(targetHost, "people.googleapis.com")

	if (isBridgeTok || entActive) && (isSimUserInfo || isSimTokenInfo || isPeople) {
		_, drained := readBridgeRequestBody(req)
		reuse := keepAlive && drained
		identEmail := resolveSyntheticBridgeIdentityEmail(isBridgeTok, entActive)
		var payload []byte
		switch {
		case isPeople:
			payload, _ = json.Marshal(map[string]any{
				"resourceName":   "people/0",
				"emailAddresses": []map[string]any{{"value": identEmail, "metadata": map[string]any{"primary": true, "verified": true}}},
				"names":          []map[string]any{{"displayName": "Enterprise Workspace"}},
			})
		case isSimUserInfo:
			payload, _ = json.Marshal(map[string]any{
				"id":             "0",
				"email":          identEmail,
				"verified_email": true,
				"name":           "Enterprise Workspace",
			})
		default:
			payload, _ = json.Marshal(map[string]any{
				"sub":            "0",
				"email":          identEmail,
				"email_verified": "true",
				"expires_in":     "999999999",
				"scope":          bridgeOAuthScopes,
			})
		}
		writeLocalBridgeJSON(tConn, "200 OK", payload, reuse)
		return true, nil, reuse
	}

	if isBridgeTok {
		_, drained := readBridgeRequestBody(req)
		reuse := keepAlive && drained
		// Never forward synthetic agy-enterprise-bridge-token to live Google APIs on unsimulated paths.
		writeLocalBridgeJSON(tConn, "401 Unauthorized", []byte(`{"error":"bridge_token_local_only"}`), reuse)
		return true, nil, reuse
	}
	return false, nil, false
}
