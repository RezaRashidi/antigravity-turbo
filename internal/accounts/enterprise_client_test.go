package accounts

import (
	"context"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/RezaRashidi/antigravity-suite-manager/internal/netprobe"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/redact"
)

func setupEnterpriseTestEnv(t *testing.T) string {
	t.Helper()
	t.Setenv("ANTIGRAVITY_TEST", "1")
	tmp := t.TempDir()
	cfgDir := filepath.Join(tmp, ".config", "antigravity")
	accDir := filepath.Join(cfgDir, "accounts")
	t.Setenv("HOME", tmp)
	t.Setenv("REAL_HOME", tmp)
	t.Setenv("ANTIGRAVITY_CONFIG_DIR", cfgDir)
	t.Setenv("ANTIGRAVITY_ACCOUNTS_DIR", accDir)
	InvalidateCache()
	ResetProxyTransportPools()
	t.Cleanup(func() {
		InvalidateCache()
		ResetProxyTransportPools()
	})
	return accDir
}

func TestParseEnterpriseConnectLinkAndValidation(t *testing.T) {
	srv, tok, org, err := ParseEnterpriseConnectLink("agy-ent://192.168.1.10:42000?token=agy_ent_testtoken123&scheme=http&org=Acme%20Corp")
	if err != nil {
		t.Fatalf("LAN connect link failed: %v", err)
	}
	if srv != "http://192.168.1.10:42000" || tok != "agy_ent_testtoken123" || org != "Acme Corp" {
		t.Fatalf("unexpected LAN parse: srv=%q tok=%q org=%q", srv, tok, org)
	}
	// Plain HTTP on RFC1918 LAN requires allowLANHTTP=true.
	if _, _, vErr := ValidateEnterpriseServerURL(context.Background(), srv, false); vErr == nil {
		t.Fatalf("expected LAN HTTP without allowLANHTTP to fail")
	}
	if validated, isLAN, vErr := ValidateEnterpriseServerURL(context.Background(), srv, true); vErr != nil || !isLAN || validated != srv {
		t.Fatalf("LAN URL validation with allowLANHTTP=true failed: validated=%q isLAN=%v err=%v", validated, isLAN, vErr)
	}
	// HTTPS on LAN does not require allowLANHTTP.
	if validated, isLAN, vErr := ValidateEnterpriseServerURL(context.Background(), "https://192.168.1.10:42000", false); vErr != nil || !isLAN || validated != "https://192.168.1.10:42000" {
		t.Fatalf("LAN HTTPS validation failed: validated=%q isLAN=%v err=%v", validated, isLAN, vErr)
	}
	// Loopback HTTP is allowed even with allowLANHTTP=false.
	for _, loop := range []string{"http://127.0.0.1:42000", "http://localhost:42000"} {
		if validated, isLAN, vErr := ValidateEnterpriseServerURL(context.Background(), loop, false); vErr != nil || !isLAN || validated != loop {
			t.Fatalf("loopback HTTP %q failed: validated=%q isLAN=%v err=%v", loop, validated, isLAN, vErr)
		}
	}

	srvPub, tokPub, orgPub, err := ParseEnterpriseConnectLink("agy-ent://hub.example.org?token=agy_ent_pubtoken456&org=Example")
	if err != nil {
		t.Fatalf("HTTPS connect link failed: %v", err)
	}
	if srvPub != "https://hub.example.org" || tokPub != "agy_ent_pubtoken456" || orgPub != "Example" {
		t.Fatalf("unexpected HTTPS parse: srv=%q tok=%q org=%q", srvPub, tokPub, orgPub)
	}
	if validated, isLAN, vErr := ValidateEnterpriseServerURL(context.Background(), srvPub, false); vErr != nil || isLAN || validated != srvPub {
		t.Fatalf("public HTTPS validation failed: validated=%q isLAN=%v err=%v", validated, isLAN, vErr)
	}

	// Public HTTP scheme via connect link must STILL be rejected by ValidateEnterpriseServerURL.
	badPubHTTP, _, _, err := ParseEnterpriseConnectLink("agy-ent://hub.example.org?token=agy_ent_pubtoken456&scheme=http")
	if err != nil {
		t.Fatalf("parse failed unexpectedly: %v", err)
	}
	if _, _, vErr := ValidateEnterpriseServerURL(context.Background(), badPubHTTP, true); vErr == nil || !strings.Contains(vErr.Error(), "HTTPS is required") {
		t.Fatalf("expected public HTTP rejection, got: %v", vErr)
	}

	// Userinfo, query, fragment, link-local metadata, and internal suffixes must all be rejected.
	for _, badURL := range []string{
		"https://user:pass@hub.example.org",
		"https://hub.example.org?foo=bar",
		"https://hub.example.org#frag",
		"http://169.254.169.254",
		"https://169.254.169.254",
		"https://hub.internal",
		"https://hub.local",
		"ftp://hub.example.org",
	} {
		if _, _, vErr := ValidateEnterpriseServerURL(context.Background(), badURL, true); vErr == nil {
			t.Fatalf("expected ValidateEnterpriseServerURL(%q) to fail", badURL)
		}
	}

	// 24h single-use invite link parsing (invite= checked first, backward compatible with token=).
	srvInv, codeInv, orgInv, err := ParseEnterpriseConnectLink("agy-ent://hub.example.org?invite=agy_inv_oneuse123&org=Acme")
	if err != nil {
		t.Fatalf("invite connect link failed: %v", err)
	}
	if srvInv != "https://hub.example.org" || codeInv != "agy_inv_oneuse123" || orgInv != "Acme" {
		t.Fatalf("unexpected invite parse: srv=%q code=%q org=%q", srvInv, codeInv, orgInv)
	}
	_, prefCode, _, err := ParseEnterpriseConnectLink("agy-ent://hub.example.org?invite=agy_inv_first&token=agy_ent_second")
	if err != nil || prefCode != "agy_inv_first" {
		t.Fatalf("expected invite= to take precedence over token=, got code=%q err=%v", prefCode, err)
	}

	// Bad scheme, invalid invite prefix, or missing token must fail.
	for _, bad := range []string{
		"",
		"https://hub.example.org?token=agy_ent_abc",
		"agy-ent://192.168.1.10:42000?token=not_valid",
		"agy-ent://192.168.1.10:42000?invite=not_valid&token=agy_ent_abc",
		"agy-ent://?token=agy_ent_abc",
	} {
		if _, _, _, pErr := ParseEnterpriseConnectLink(bad); pErr == nil {
			t.Fatalf("expected error for invalid connect link %q", bad)
		}
	}
}

func TestBuildEnterpriseHTTPClientPoolingAndStreamingTimeout(t *testing.T) {
	setupEnterpriseTestEnv(t)

	// timeout == 0 MUST remain 0 so SSE streams are not killed after 15 seconds.
	cStream := BuildEnterpriseHTTPClient("", true, 0)
	if cStream.Timeout != 0 {
		t.Fatalf("expected streaming client timeout 0, got %v", cStream.Timeout)
	}
	cNeg := BuildEnterpriseHTTPClient("", true, -1)
	if cNeg.Timeout != 15*time.Second {
		t.Fatalf("expected negative timeout to fall back to 15s, got %v", cNeg.Timeout)
	}
	// Pooled transport reuse for identical parameters.
	if cStream.Transport != cNeg.Transport {
		t.Fatalf("expected BuildEnterpriseHTTPClient to reuse pooled transport")
	}
	tr, ok := cStream.Transport.(*http.Transport)
	if !ok || !tr.ForceAttemptHTTP2 {
		t.Fatalf("expected standard TLS (empty pin) transport to enable ForceAttemptHTTP2")
	}
	if tr.IdleConnTimeout != 45*time.Second || tr.TLSHandshakeTimeout != 10*time.Second ||
		tr.ExpectContinueTimeout != 1*time.Second || tr.ResponseHeaderTimeout != 300*time.Second {
		t.Fatalf("unexpected enterprise transport timeouts: idle=%v tls=%v expect=%v respHdr=%v",
			tr.IdleConnTimeout, tr.TLSHandshakeTimeout, tr.ExpectContinueTimeout, tr.ResponseHeaderTimeout)
	}
	if tr.TLSNextProto["h2"] == nil && (tr.Protocols == nil || !tr.Protocols.HTTP2()) {
		t.Fatalf("expected http2.ConfigureTransports to wire h2 when pin is empty")
	}

	// Public pinned transport keeps InsecureSkipVerify=false (WebPKI + SPKI pin), LAN pinned allows self-signed.
	// Enterprise Hub transport MUST ALWAYS bypass client proxy (Proxy == nil) & custom DNS even when proxy.json/HTTPS_PROXY are set.
	cfgDir := filepath.Dir(AccountsDir())
	_ = os.WriteFile(filepath.Join(cfgDir, "proxy.json"), []byte(`{"mode":"http","enabled":true,"url":"http://127.0.0.1:1"}`+"\n"), 0o600)
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:1")
	ResetProxyTransportPools()
	pubDirect := BuildEnterpriseHTTPClient("", false, 10*time.Second)
	if pubDirectTr, ok := pubDirect.Transport.(*http.Transport); !ok || pubDirectTr.Proxy != nil {
		t.Fatalf("enterprise transport must ALWAYS set Proxy=nil regardless of proxy.json/HTTPS_PROXY")
	}

	validPin := strings.Repeat("ab", 32)
	cPubPin := BuildEnterpriseHTTPClient(validPin, false, 10*time.Second)
	pubTr := cPubPin.Transport.(*http.Transport)
	if pubTr.TLSClientConfig.InsecureSkipVerify {
		t.Fatalf("public SPKI-pinned transport must keep InsecureSkipVerify=false")
	}
	if pubTr.TLSClientConfig.VerifyConnection == nil {
		t.Fatalf("public SPKI-pinned transport must wire VerifyConnection")
	}
	if pubTr.ForceAttemptHTTP2 {
		t.Fatalf("pinned transport should not force HTTP/2")
	}

	cLanPin := BuildEnterpriseHTTPClient(validPin, true, 10*time.Second)
	lanTr := cLanPin.Transport.(*http.Transport)
	if !lanTr.TLSClientConfig.InsecureSkipVerify || lanTr.TLSClientConfig.VerifyConnection == nil {
		t.Fatalf("LAN SPKI-pinned transport must set InsecureSkipVerify=true + VerifyConnection")
	}

	// ResetProxyTransportPools clears the enterprise pool so a new transport is allocated.
	ResetProxyTransportPools()
	cAfterReset := BuildEnterpriseHTTPClient("", true, 0)
	if cAfterReset.Transport == cStream.Transport {
		t.Fatalf("expected ResetProxyTransportPools to replace cached enterprise transport")
	}

	// Verify real TLS SPKI pin enforcement (pass on exact pin, fail on malformed/wrong pin).
	tlsSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer tlsSrv.Close()
	leafCert := tlsSrv.Certificate()
	spki, err := x509.MarshalPKIXPublicKey(leafCert.PublicKey)
	if err != nil {
		t.Fatalf("MarshalPKIXPublicKey: %v", err)
	}
	sum := sha256.Sum256(spki)
	goodPin := hex.EncodeToString(sum[:])

	okCli := BuildEnterpriseHTTPClient(goodPin, true, 5*time.Second)
	resp, err := okCli.Get(tlsSrv.URL)
	if err != nil {
		t.Fatalf("expected matching LAN SPKI pin to succeed, got: %v", err)
	}
	_ = resp.Body.Close()

	badPinCli := BuildEnterpriseHTTPClient("not-64-hex", true, 5*time.Second)
	if _, err := badPinCli.Get(tlsSrv.URL); err == nil {
		t.Fatalf("expected malformed SPKI pin to fail closed")
	}
}

func TestEnterpriseClientLoginConnectLinkAndPassword(t *testing.T) {
	accDir := setupEnterpriseTestEnv(t)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/enterprise/api/me/quota":
			if r.Header.Get("Authorization") != "Bearer agy_ent_linktok123" {
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte(`{"ok":false,"error":"bad token"}`))
				return
			}
			_, _ = w.Write([]byte(`{"ok":true,"quota":{"username":"alice","display_name":"Alice","org_name":"Example Org","status":"active","allowed_models":["gemini-2.5-pro"],"quotas":[{"family":"gemini","remaining_pct":95}]}}`))
		case "/enterprise/api/auth/login":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body["username"] != "bob" || body["password"] != "secret-pass" {
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte(`{"ok":false,"error":"invalid credentials"}`))
				return
			}
			_, _ = w.Write([]byte(`{"ok":true,"token":"agy_ent_pwdtok456","username":"bob","display_name":"Bob","org_name":"Example Org","quota":{"username":"bob","display_name":"Bob","org_name":"Example Org","allowed_models":["claude-sonnet-4-6"],"quotas":[{"family":"claude","remaining_pct":88}]}}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	u, _ := url.Parse(srv.URL)
	connectLink := "agy-ent://" + u.Host + "?token=agy_ent_linktok123&scheme=http&org=Example%20Org"
	acc1, err := EnterpriseClientLogin(context.Background(), EnterpriseLoginRequest{
		ConnectLink: connectLink,
	})
	if err != nil {
		t.Fatalf("ConnectLink login failed: %v", err)
	}
	if acc1.Provider != "enterprise_hub" || !strings.HasPrefix(acc1.Email, "enterprise-alice-") {
		t.Fatalf("unexpected connect-link account: %+v", acc1)
	}
	raw1, err := os.ReadFile(filepath.Join(accDir, acc1.Email+".json"))
	if err != nil || !strings.Contains(string(raw1), `"allow_lan_http": true`) {
		t.Fatalf("expected persisted allow_lan_http=true for LAN HTTP connect link, err=%v doc=%s", err, string(raw1))
	}

	// Username/password flow against loopback HTTP server.
	acc2, err := EnterpriseClientLogin(context.Background(), EnterpriseLoginRequest{
		ServerURL: srv.URL,
		Username:  "bob",
		Password:  "secret-pass",
	})
	if err != nil {
		t.Fatalf("password login failed: %v", err)
	}
	if acc2.Provider != "enterprise_hub" || !strings.HasPrefix(acc2.Email, "enterprise-bob-") {
		t.Fatalf("unexpected password login account: %+v", acc2)
	}
}

func TestRefreshEnterpriseQuotaSingleflightAndStatusUpdates(t *testing.T) {
	setupEnterpriseTestEnv(t)

	var hits atomic.Int32
	var mode atomic.Int32 // 0=200 slow, 1=401, 2=403
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/enterprise/api/me/quota" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		hits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		switch mode.Load() {
		case 1:
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"ok":false,"error":"revoked"}`))
		case 2:
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"ok":false,"error":"account suspended"}`))
		default:
			time.Sleep(60 * time.Millisecond)
			_, _ = w.Write([]byte(`{"ok":true,"quota":{"username":"alice","org_name":"Example","allowed_models":["gemini-2.5-pro"],"quotas":[{"family":"gemini","remaining_pct":77}]}}`))
		}
	}))
	defer srv.Close()

	// Seed an enterprise account on disk via login first.
	mode.Store(0)
	acc, err := EnterpriseClientLogin(context.Background(), EnterpriseLoginRequest{
		ServerURL: srv.URL,
		Token:     "agy_ent_sftok",
	})
	if err != nil {
		t.Fatalf("seed login failed: %v", err)
	}
	hits.Store(0)

	rec := &RawAccountRecord{
		Email:       acc.Email,
		Provider:    "enterprise_hub",
		BaseURL:     srv.URL,
		AccessToken: redact.Secret("agy_ent_sftok"),
		RawDoc:      map[string]any{"allow_lan_http": true},
	}

	// 1. Concurrent RefreshEnterpriseQuota calls collapse into a single upstream request via singleflight.
	var wg sync.WaitGroup
	errs := make(chan error, 6)
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs <- RefreshEnterpriseQuota(context.Background(), rec)
		}()
	}
	wg.Wait()
	close(errs)
	for e := range errs {
		if e != nil {
			t.Fatalf("unexpected concurrent refresh error: %v", e)
		}
	}
	if got := hits.Load(); got != 1 {
		t.Fatalf("expected singleflight to coalesce 6 concurrent refreshes into 1 HTTP call, got %d", got)
	}

	// 2. 401 marks account unhealthy as auth_failed.
	mode.Store(1)
	if err := RefreshEnterpriseQuota(context.Background(), rec); err == nil {
		t.Fatalf("expected 401 refresh error")
	}
	InvalidateCache()
	cs := GetCachedStore()
	if got := cs.ByID[strings.ToLower(acc.Email)]; got == nil || got.LicenseStatus != "auth_failed" {
		t.Fatalf("expected 401 to set license_status=auth_failed, got %+v", got)
	}

	// 3. 403 marks account unhealthy as no_license (SUSPENDED).
	mode.Store(2)
	if err := RefreshEnterpriseQuota(context.Background(), rec); err == nil {
		t.Fatalf("expected 403 refresh error")
	}
	InvalidateCache()
	cs = GetCachedStore()
	if got := cs.ByID[strings.ToLower(acc.Email)]; got == nil || got.LicenseStatus != "no_license" {
		t.Fatalf("expected 403 to set license_status=no_license, got %+v", got)
	}
}

func TestEnterpriseClientLoginInviteRedeemAndErrors(t *testing.T) {
	accDir := setupEnterpriseTestEnv(t)

	var lastCode, lastDevice string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/enterprise/api/auth/invite/redeem" || r.Method != http.MethodPost {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		var body struct {
			InviteCode string `json:"invite_code"`
			DeviceInfo string `json:"device_info"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		lastCode = body.InviteCode
		lastDevice = body.DeviceInfo
		w.Header().Set("Content-Type", "application/json")
		switch body.InviteCode {
		case "agy_inv_good123":
			_, _ = w.Write([]byte(`{"ok":true,"token":"agy_ent_redeemed99","username":"carol","display_name":"Carol","org_name":"Example Org","quota":{"username":"carol","display_name":"Carol","org_name":"Example Org","allowed_models":["gemini-2.5-pro"],"quotas":[{"family":"gemini","remaining_pct":90}]}}`))
		case "agy_inv_expired":
			w.WriteHeader(http.StatusGone)
			_, _ = w.Write([]byte(`{"ok":false,"error":"invite_expired"}`))
		case "agy_inv_used":
			w.WriteHeader(http.StatusGone)
			_, _ = w.Write([]byte(`{"ok":false,"error":"invite_already_used"}`))
		case "agy_inv_revoked":
			w.WriteHeader(http.StatusGone)
			_, _ = w.Write([]byte(`{"ok":false,"error":"invite_revoked"}`))
		default:
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"ok":false,"error":"unknown_invite"}`))
		}
	}))
	defer srv.Close()

	u, _ := url.Parse(srv.URL)
	acc, err := EnterpriseClientLogin(context.Background(), EnterpriseLoginRequest{
		ConnectLink: "agy-ent://" + u.Host + "?invite=agy_inv_good123&scheme=http&org=Example%20Org",
	})
	if err != nil {
		t.Fatalf("invite redeem login failed: %v", err)
	}
	if lastCode != "agy_inv_good123" || strings.TrimSpace(lastDevice) == "" {
		t.Fatalf("expected invite_code and non-empty device_info, got code=%q dev=%q", lastCode, lastDevice)
	}
	if acc.Provider != "enterprise_hub" || !strings.HasPrefix(acc.Email, "enterprise-carol-") {
		t.Fatalf("unexpected redeemed account: %+v", acc)
	}
	raw, err := os.ReadFile(filepath.Join(accDir, acc.Email+".json"))
	if err != nil || !strings.Contains(string(raw), `"access_token": "agy_ent_redeemed99"`) {
		t.Fatalf("expected redeemed bearer token persisted, err=%v doc=%s", err, string(raw))
	}

	for _, tc := range []struct {
		code string
		want string
	}{
		{"agy_inv_expired", "Invite link expired (24h limit). Please ask your administrator for a new invite link."},
		{"agy_inv_used", "Invite link was already used on another device. Please ask your administrator for a new invite link."},
		{"agy_inv_revoked", "Invite link was revoked by your administrator."},
	} {
		_, rErr := EnterpriseClientLogin(context.Background(), EnterpriseLoginRequest{
			ServerURL: srv.URL,
			Token:     tc.code,
		})
		if rErr == nil || rErr.Error() != tc.want {
			t.Fatalf("invite %s: got err=%v, want %q", tc.code, rErr, tc.want)
		}
	}
}

func TestSOCKS5ProxyDialTimeSSRFGuard(t *testing.T) {
	blocked := []string{
		"socks5://169.254.169.254:1080",
		"socks5://[fe80::1]:1080",
		"socks5://metadata.google.internal:1080",
		"socks5://metadata.goog:1080",
		"socks5://0.0.0.0:1080",
		"socks5://[::]:1080",
		"socks5://224.0.0.1:1080",
	}
	for _, raw := range blocked {
		pURL, err := url.Parse(raw)
		if err != nil {
			t.Fatalf("parse %s: %v", raw, err)
		}
		dc, err := netprobe.BuildSOCKS5DialContext(pURL, netprobe.SafeDialOptions{Timeout: 2 * time.Second}, nil)
		if err != nil {
			t.Fatalf("BuildSOCKS5DialContext(%s): %v", raw, err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		conn, dErr := dc(ctx, "tcp", "1.1.1.1:443")
		cancel()
		if conn != nil {
			_ = conn.Close()
		}
		if dErr == nil || !strings.Contains(dErr.Error(), "refusing SSRF dial") {
			t.Fatalf("expected SSRF refusal for proxy %s, got err=%v", raw, dErr)
		}
	}

	// Loopback proxy must still be dialed (not blocked by SSRF guard).
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()
	accepted := make(chan struct{}, 1)
	go func() {
		c, aErr := ln.Accept()
		if aErr == nil {
			accepted <- struct{}{}
			_ = c.Close()
		}
	}()
	loopURL, _ := url.Parse("socks5://" + ln.Addr().String())
	dc, err := netprobe.BuildSOCKS5DialContext(loopURL, netprobe.SafeDialOptions{Timeout: 2 * time.Second}, nil)
	if err != nil {
		t.Fatalf("BuildSOCKS5DialContext(loopback): %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	_, dErr := dc(ctx, "tcp", "1.1.1.1:443")
	cancel()
	if dErr != nil && strings.Contains(dErr.Error(), "refusing SSRF dial") {
		t.Fatalf("loopback SOCKS5 proxy should not be blocked by SSRF guard: %v", dErr)
	}
	select {
	case <-accepted:
	case <-time.After(time.Second):
		t.Fatalf("expected loopback SOCKS5 proxy listener to receive connection")
	}
}

func TestEnterpriseDialContextAllowsRFC1918IntranetAndBlocksMetadataLoopback(t *testing.T) {
	// RFC1918 intranet IPs must pass IP policy for non-LAN HTTPS Enterprise Hub domains.
	for _, allowed := range []string{"192.168.10.5", "10.20.30.40", "172.16.5.9", "203.0.113.10"} {
		if err := checkEnterpriseDialIP(net.ParseIP(allowed), false); err != nil {
			t.Fatalf("expected HTTPS Enterprise Hub IP %s allowed, got error: %v", allowed, err)
		}
	}
	// Cloud metadata, loopback (when !isLAN), unspecified, multicast, broadcast MUST stay strictly blocked.
	for _, blocked := range []string{"169.254.169.254", "fe80::1", "127.0.0.1", "::1", "0.0.0.0", "::", "224.0.0.1", "255.255.255.255"} {
		if err := checkEnterpriseDialIP(net.ParseIP(blocked), false); err == nil {
			t.Fatalf("expected HTTPS Enterprise Hub IP %s strictly blocked", blocked)
		}
	}
	// Loopback IS allowed when isLAN == true, while metadata & public IPs remain blocked.
	if err := checkEnterpriseDialIP(net.ParseIP("127.0.0.1"), true); err != nil {
		t.Fatalf("expected 127.0.0.1 allowed when isLAN=true, got: %v", err)
	}
	if err := checkEnterpriseDialIP(net.ParseIP("169.254.169.254"), true); err == nil {
		t.Fatal("expected 169.254.169.254 blocked even when isLAN=true")
	}
	if err := checkEnterpriseDialIP(net.ParseIP("203.0.113.10"), true); err == nil {
		t.Fatal("expected public IP blocked when isLAN=true")
	}

	// Verify safeEnterpriseDialContext resolves corporate intranet HTTPS hostnames to RFC1918 without SSRF refusal,
	// while still refusing hosts resolving to metadata or loopback.
	prevLookup := enterpriseHostLookup
	t.Cleanup(func() { enterpriseHostLookup = prevLookup })

	dialNonLAN := safeEnterpriseDialContext(150*time.Millisecond, false)
	enterpriseHostLookup = func(_ context.Context, host string) ([]net.IPAddr, error) {
		switch host {
		case "hub.company.example":
			return []net.IPAddr{{IP: net.ParseIP("192.168.10.5")}}, nil
		case "meta.company.example":
			return []net.IPAddr{{IP: net.ParseIP("169.254.169.254")}}, nil
		case "loop.company.example":
			return []net.IPAddr{{IP: net.ParseIP("127.0.0.1")}}, nil
		default:
			return nil, net.UnknownNetworkError("not found")
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	conn, err := dialNonLAN(ctx, "tcp", "hub.company.example:443")
	if conn != nil {
		_ = conn.Close()
	}
	if err != nil && (strings.Contains(err.Error(), "refusing") || strings.Contains(err.Error(), "blocked")) {
		t.Fatalf("corporate intranet HTTPS hub resolving to RFC1918 must NOT be blocked as SSRF: %v", err)
	}
	if _, err := dialNonLAN(ctx, "tcp", "meta.company.example:443"); err == nil || !strings.Contains(err.Error(), "blocked IP") {
		t.Fatalf("expected metadata IP rejected, got: %v", err)
	}
	if _, err := dialNonLAN(ctx, "tcp", "loop.company.example:443"); err == nil || !strings.Contains(err.Error(), "blocked IP") {
		t.Fatalf("expected loopback IP rejected for non-LAN HTTPS hub, got: %v", err)
	}
}

func TestRefreshLiveAccountsSkipsNonEnterpriseWhenEnterpriseActive(t *testing.T) {
	accDir := setupEnterpriseTestEnv(t)
	t.Setenv("ANTIGRAVITY_ROUTER_PORT", "59999")
	t.Setenv("ANTIGRAVITY_LIVE_QUOTA_TEST", "1")

	var entHits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/enterprise/api/me/quota" {
			entHits.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"ok":true,"quota":{"username":"alice","org_name":"Example","allowed_models":["gemini-2.5-pro"],"quotas":[{"family":"gemini","remaining_pct":91}]}}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	// Seed an enterprise account + a dead Google account (with proxy pointing to closed port so any dial would fail/stall).
	acc, err := EnterpriseClientLogin(context.Background(), EnterpriseLoginRequest{
		ServerURL: srv.URL,
		Token:     "agy_ent_refresh_only",
	})
	if err != nil {
		t.Fatalf("EnterpriseClientLogin failed: %v", err)
	}
	googleDoc := `{"email":"user1@example.com","provider":"google_oauth","license_status":"ok","token":{"access_token":"ya29.dead_google","refresh_token":"1//dead_google_rt","expiry":"2020-01-01T00:00:00Z"}}`
	if err := os.WriteFile(filepath.Join(accDir, "user1@example.com.json"), []byte(googleDoc), 0o600); err != nil {
		t.Fatal(err)
	}
	// Configure blackhole proxy for non-enterprise accounts to prove Google is NOT dialed at all.
	_ = os.WriteFile(filepath.Join(filepath.Dir(accDir), "proxy.json"), []byte(`{"enabled":true,"mode":"http","url":"http://127.0.0.1:1"}`), 0o600)
	if err := SetActiveTarget(acc.Email, "both"); err != nil {
		t.Fatal(err)
	}
	InvalidateCache()
	entHits.Store(0)

	start := time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := RefreshLiveAccounts(ctx, "", true); err != nil {
		t.Fatalf("RefreshLiveAccounts failed: %v", err)
	}
	elapsed := time.Since(start)
	if entHits.Load() != 1 {
		t.Fatalf("expected exactly 1 enterprise quota refresh hit, got %d", entHits.Load())
	}
	if elapsed > 2*time.Second {
		t.Fatalf("expected Enterprise-only sweep to finish quickly without dialing Google, took %v", elapsed)
	}
	// Verify Google account was untouched (not marked auth_failed/network_error by a skipped refresh).
	rawG, _ := os.ReadFile(filepath.Join(accDir, "user1@example.com.json"))
	if !strings.Contains(string(rawG), `"license_status":"ok"`) {
		t.Fatalf("expected skipped Google account untouched during Enterprise-active sweep, got: %s", string(rawG))
	}
}
