package gateway

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/RezaRashidi/antigravity-suite-manager/internal/accounts"
)

func TestConnectBridgeSecurityGuards(t *testing.T) {
	d := NewDaemonServer(DaemonOptions{})
	h := d.wrapConnectHandler(d.Handler())

	cases := []struct {
		name   string
		host   string
		remote string
		hdrs   map[string]string
		want   int
	}{
		{"sharegw_blocked", "www.googleapis.com:443", "127.0.0.1:50000", map[string]string{"X-Agy-Remote-Gateway": "1"}, http.StatusForbidden},
		{"origin_blocked", "www.googleapis.com:443", "127.0.0.1:50000", map[string]string{"Origin": "https://evil.example.org"}, http.StatusForbidden},
		{"non_loopback_remote_blocked", "www.googleapis.com:443", "192.0.2.10:50000", nil, http.StatusForbidden},
		{"ssrf_loopback_blocked", "127.0.0.1:41999", "127.0.0.1:50000", nil, http.StatusForbidden},
		{"ssrf_metadata_blocked", "169.254.169.254:80", "127.0.0.1:50000", nil, http.StatusForbidden},
		{"ssrf_localhost_blocked", "localhost:8080", "127.0.0.1:50000", nil, http.StatusForbidden},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodConnect, "http://"+tc.host, nil)
			req.Host = tc.host
			req.RemoteAddr = tc.remote
			for k, v := range tc.hdrs {
				req.Header.Set(k, v)
			}
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != tc.want {
				t.Fatalf("%s: got %d, want %d (%s)", tc.name, rec.Code, tc.want, rec.Body.String())
			}
		})
	}
}

func TestConnectBridgeScopedGoogleUserinfoAndTokeninfo(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("ANTIGRAVITY_TEST", "1")
	t.Setenv("ANTIGRAVITY_ENABLE_BRIDGE_IN_TEST", "1")
	t.Setenv("HOME", tmp)
	t.Setenv("REAL_HOME", "")
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, ".config"))
	t.Setenv("ANTIGRAVITY_CONFIG_DIR", filepath.Join(tmp, ".config", "antigravity"))
	t.Setenv("ANTIGRAVITY_ACCOUNTS_DIR", filepath.Join(tmp, ".config", "antigravity", "accounts"))
	if err := os.MkdirAll(filepath.Join(tmp, ".config", "antigravity", "accounts"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(tmp, ".gemini"), 0o700); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(tmp, ".config", "antigravity", "accounts", "ent@example.org.json"),
		[]byte(`{"email":"ent@example.org","provider":"enterprise_hub","license_status":"ok","token":{"access_token":"ent_1"}}`), 0o600)
	if act, err := accounts.EnsureSmartOnboardingBridge(); err != nil || !act {
		t.Fatalf("EnsureSmartOnboardingBridge failed: act=%v err=%v", act, err)
	}

	d := NewDaemonServer(DaemonOptions{})
	baseURL, err := d.Start(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	pxURL, _ := url.Parse(baseURL)
	bundlePath, _ := BridgeTLSBundlePaths()
	caPEM, err := os.ReadFile(bundlePath)
	if err != nil {
		t.Fatalf("missing CA bundle: %v", err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(caPEM) {
		t.Fatal("failed to parse local CA bundle")
	}
	cli := &http.Client{
		Transport: &http.Transport{
			Proxy:           http.ProxyURL(pxURL),
			TLSClientConfig: &tls.Config{RootCAs: pool},
		},
	}

	// 1. /oauth2/v2/userinfo with bridge token -> 200 JSON
	req1, _ := http.NewRequest(http.MethodGet, "https://www.googleapis.com/oauth2/v2/userinfo", nil)
	req1.Header.Set("Authorization", "Bearer "+accounts.EnterpriseBridgeAccessToken)
	resp1, err := cli.Do(req1)
	if err != nil {
		t.Fatalf("userinfo bridge call failed: %v", err)
	}
	b1, _ := io.ReadAll(resp1.Body)
	_ = resp1.Body.Close()
	if resp1.StatusCode != http.StatusOK || !strings.Contains(string(b1), accounts.EnterpriseBridgeIdentityEmail) {
		t.Fatalf("unexpected userinfo response: %d %s", resp1.StatusCode, string(b1))
	}

	// 2. /oauth2/v3/tokeninfo with bridge token -> 200 JSON with 6 scopes
	resp2, err := cli.Get("https://www.googleapis.com/oauth2/v3/tokeninfo?access_token=" + accounts.EnterpriseBridgeAccessToken)
	if err != nil {
		t.Fatalf("tokeninfo bridge call failed: %v", err)
	}
	b2, _ := io.ReadAll(resp2.Body)
	_ = resp2.Body.Close()
	if resp2.StatusCode != http.StatusOK || !strings.Contains(string(b2), "userinfo.email") || !strings.Contains(string(b2), "aicode") {
		t.Fatalf("unexpected tokeninfo response: %d %s", resp2.StatusCode, string(b2))
	}

	// 3. /token refresh on oauth2.googleapis.com with bridge token -> 200 JSON locally (zero Google call)
	resp3, err := cli.Post("https://oauth2.googleapis.com/token", "application/x-www-form-urlencoded", strings.NewReader("grant_type=refresh_token&refresh_token=dummy"))
	if err != nil {
		t.Fatalf("oauth2 /token refresh bridge call failed: %v", err)
	}
	b3, _ := io.ReadAll(resp3.Body)
	_ = resp3.Body.Close()
	if resp3.StatusCode != http.StatusOK || !strings.Contains(string(b3), accounts.EnterpriseBridgeAccessToken) {
		t.Fatalf("unexpected oauth2 /token response: %d %s", resp3.StatusCode, string(b3))
	}
}

func TestConnectBridgeEnterpriseActiveWithoutBridgeToken(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("ANTIGRAVITY_TEST", "1")
	t.Setenv("ANTIGRAVITY_ROUTER_PORT", "1")
	t.Setenv("HOME", tmp)
	t.Setenv("REAL_HOME", "")
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, ".config"))
	t.Setenv("ANTIGRAVITY_CONFIG_DIR", filepath.Join(tmp, ".config", "antigravity"))
	t.Setenv("ANTIGRAVITY_ACCOUNTS_DIR", filepath.Join(tmp, ".config", "antigravity", "accounts"))
	accDir := filepath.Join(tmp, ".config", "antigravity", "accounts")
	if err := os.MkdirAll(accDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(tmp, ".gemini"), 0o700); err != nil {
		t.Fatal(err)
	}
	// Real Google token exists natively on disk (no synthetic bridge file!), while active Turbo account is enterprise_hub.
	_ = os.WriteFile(filepath.Join(tmp, ".gemini", "jetski-standalone-oauth-token"),
		[]byte(`{"token":{"access_token":"real_expired_google_tok","refresh_token":"real_refresh","expiry":"2020-01-01T00:00:00Z"},"id_token_email":"user1@example.com"}`), 0o600)
	_ = os.WriteFile(filepath.Join(accDir, "enterprise-alice-hub.json"),
		[]byte(`{"email":"enterprise-alice-hub","provider":"enterprise_hub","base_url":"https://hub.example.org","token":{"access_token":"agy_ent_tok"},"license_status":"ok"}`), 0o600)
	if err := accounts.SetActiveTarget("enterprise-alice-hub", "both"); err != nil {
		t.Fatalf("SetActiveTarget failed: %v", err)
	}
	accounts.InvalidateCache()
	t.Cleanup(accounts.InvalidateCache)

	if accounts.IsEnterpriseBridgeTokenActive() {
		t.Fatalf("expected bridge token NOT active when real Google token exists on disk")
	}

	d := NewDaemonServer(DaemonOptions{})
	baseURL, err := d.Start(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	pxURL, _ := url.Parse(baseURL)
	_, caPath := BridgeTLSBundlePaths()
	caPEM, err := os.ReadFile(caPath)
	if err != nil {
		t.Fatalf("missing local_ca.pem: %v", err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(caPEM) {
		t.Fatal("failed to parse local_ca.pem")
	}
	cli := &http.Client{
		Transport: &http.Transport{
			Proxy:           http.ProxyURL(pxURL),
			TLSClientConfig: &tls.Config{RootCAs: pool},
		},
	}

	// OAuth refresh_token must be synthesized locally so Enterprise loads models with ZERO VPN/Google access.
	respTok, err := cli.Post("https://oauth2.googleapis.com/token", "application/x-www-form-urlencoded", strings.NewReader("grant_type=refresh_token&refresh_token=stale_google_rt"))
	if err != nil {
		t.Fatalf("oauth2 refresh without VPN failed: %v", err)
	}
	bTok, _ := io.ReadAll(respTok.Body)
	_ = respTok.Body.Close()
	if respTok.StatusCode != http.StatusOK || !strings.Contains(string(bTok), `"access_token"`) {
		t.Fatalf("expected local 200 refresh token response, got %d %s", respTok.StatusCode, string(bTok))
	}

	// Userinfo with stale non-bridge Google bearer must preserve stored id_token_email (Scenario B)
	// so LS never evicts the real Google account while Enterprise Hub is active.
	reqUI, _ := http.NewRequest(http.MethodGet, "https://www.googleapis.com/oauth2/v2/userinfo", nil)
	reqUI.Header.Set("Authorization", "Bearer real_expired_google_tok")
	respUI, err := cli.Do(reqUI)
	if err != nil {
		t.Fatalf("userinfo without VPN failed: %v", err)
	}
	bUI, _ := io.ReadAll(respUI.Body)
	_ = respUI.Body.Close()
	if respUI.StatusCode != http.StatusOK || !strings.Contains(string(bUI), "user1@example.com") {
		t.Fatalf("expected Scenario B preserved email user1@example.com, got %d %s", respUI.StatusCode, string(bUI))
	}
}

func TestConnectBridge_ZeroIntlInternet_ScenarioA_And_B(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("ANTIGRAVITY_TEST", "1")
	t.Setenv("ANTIGRAVITY_ROUTER_PORT", "1")
	t.Setenv("HOME", tmp)
	t.Setenv("REAL_HOME", tmp)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, ".config"))
	t.Setenv("ANTIGRAVITY_CONFIG_DIR", filepath.Join(tmp, ".config", "antigravity"))
	t.Setenv("ANTIGRAVITY_ACCOUNTS_DIR", filepath.Join(tmp, ".config", "antigravity", "accounts"))
	accDir := filepath.Join(tmp, ".config", "antigravity", "accounts")
	if err := os.MkdirAll(accDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(tmp, ".gemini"), 0o700); err != nil {
		t.Fatal(err)
	}
	// Seed Scenario B native Google token file + active Enterprise Hub account.
	_ = os.WriteFile(filepath.Join(tmp, ".gemini", "jetski-standalone-oauth-token-unified"),
		[]byte(`{"token":{"access_token":"real_stale_tok","refresh_token":"real_rt"},"id_token_email":"user2@example.com"}`), 0o600)
	_ = os.WriteFile(filepath.Join(accDir, "enterprise-alice-hub.json"),
		[]byte(`{"email":"enterprise-alice-hub","provider":"enterprise_hub","base_url":"https://hub.example.org","token":{"access_token":"agy_ent_tok"},"license_status":"ok"}`), 0o600)
	if err := accounts.SetActiveTarget("enterprise-alice-hub", "both"); err != nil {
		t.Fatalf("SetActiveTarget failed: %v", err)
	}
	accounts.InvalidateCache()
	t.Cleanup(accounts.InvalidateCache)

	d := NewDaemonServer(DaemonOptions{})
	baseURL, err := d.Start(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	pxURL, _ := url.Parse(baseURL)
	_, caPath := BridgeTLSBundlePaths()
	caPEM, err := os.ReadFile(caPath)
	if err != nil {
		t.Fatalf("missing local_ca.pem: %v", err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(caPEM) {
		t.Fatal("failed to parse local_ca.pem")
	}
	cli := &http.Client{
		Timeout: 4 * time.Second,
		Transport: &http.Transport{
			Proxy:               http.ProxyURL(pxURL),
			TLSClientConfig:     &tls.Config{RootCAs: pool},
			MaxIdleConnsPerHost: 2,
		},
	}

	// 1. Auth synthesis endpoints across oauth2.googleapis.com, www.googleapis.com, people.googleapis.com
	//    Verify Scenario B returns stored native email (user2@example.com) and bridge token returns EnterpriseBridgeIdentityEmail.
	authChecks := []struct {
		method    string
		url       string
		bearer    string
		body      string
		wantSub   string
		wantEmail string
	}{
		{http.MethodGet, "https://oauth2.googleapis.com/tokeninfo?access_token=stale", "", "", `"expires_in"`, "user2@example.com"},
		{http.MethodPost, "https://oauth2.googleapis.com/tokeninfo", "real_stale_tok", "access_token=real_stale_tok", `"expires_in"`, "user2@example.com"},
		{http.MethodGet, "https://www.googleapis.com/oauth2/v1/userinfo", "real_stale_tok", "", `"verified_email"`, "user2@example.com"},
		{http.MethodGet, "https://www.googleapis.com/oauth2/v3/userinfo", "real_stale_tok", "", `"verified_email"`, "user2@example.com"},
		{http.MethodGet, "https://www.googleapis.com/userinfo/v2/me", "real_stale_tok", "", `"verified_email"`, "user2@example.com"},
		{http.MethodGet, "https://www.googleapis.com/oauth2/v2/tokeninfo?access_token=real_stale_tok", "", "", `"expires_in"`, "user2@example.com"},
		{http.MethodGet, "https://people.googleapis.com/v1/people/me", "real_stale_tok", "", `"people/0"`, "user2@example.com"},
		{http.MethodGet, "https://www.googleapis.com/userinfo/v2/me", accounts.EnterpriseBridgeAccessToken, "", `"verified_email"`, accounts.EnterpriseBridgeIdentityEmail},
		{http.MethodGet, "https://oauth2.googleapis.com/tokeninfo?access_token=" + accounts.EnterpriseBridgeAccessToken, "", "", `"expires_in"`, accounts.EnterpriseBridgeIdentityEmail},
	}
	for _, tc := range authChecks {
		var bodyR io.Reader
		if tc.body != "" {
			bodyR = strings.NewReader(tc.body)
		}
		req, _ := http.NewRequest(tc.method, tc.url, bodyR)
		if tc.bearer != "" {
			req.Header.Set("Authorization", "Bearer "+tc.bearer)
		}
		resp, err := cli.Do(req)
		if err != nil {
			t.Fatalf("%s %s failed: %v", tc.method, tc.url, err)
		}
		raw, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK || !strings.Contains(string(raw), tc.wantSub) || !strings.Contains(string(raw), tc.wantEmail) {
			t.Fatalf("%s %s: got %d %s (want %q & %q)", tc.method, tc.url, resp.StatusCode, string(raw), tc.wantSub, tc.wantEmail)
		}
	}

	// 2. Keep-alive connection reuse: send two consecutive requests on www.googleapis.com using MaxConnsPerHost=1.
	kaCli := &http.Client{
		Timeout: 4 * time.Second,
		Transport: &http.Transport{
			Proxy:               http.ProxyURL(pxURL),
			TLSClientConfig:     &tls.Config{RootCAs: pool},
			MaxIdleConnsPerHost: 1,
			MaxConnsPerHost:     1,
		},
	}
	for i := 0; i < 2; i++ {
		resp, err := kaCli.Get("https://www.googleapis.com/oauth2/v2/userinfo")
		if err != nil {
			t.Fatalf("keep-alive request %d failed: %v", i, err)
		}
		_, _ = io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("keep-alive request %d status=%d", i, resp.StatusCode)
		}
	}

	// 3. Telemetry & metadata fast-sink hosts (when Enterprise Hub active) -> instant <50ms, 0 outbound Google dials.
	telemetryChecks := []struct {
		method   string
		url      string
		wantCode int
		wantSub  string
	}{
		{http.MethodPost, "https://play.googleapis.com/log", http.StatusOK, "{}"},
		{http.MethodPost, "https://safebrowsing.googleapis.com/v4/threatMatches:find", http.StatusOK, "{}"},
		{http.MethodGet, "https://clients2.google.com/service/update2/crx", http.StatusNoContent, ""},
		{http.MethodGet, "https://antigravity.google/api/releases.json", http.StatusOK, "{}"},
		{http.MethodGet, "https://antigravity.google/api/learning-index.json", http.StatusOK, "{}"},
		{http.MethodGet, "https://antigravity.google/oauth/client-metadata.json", http.StatusOK, `"client_id"`},
	}
	for _, tc := range telemetryChecks {
		start := time.Now()
		req, _ := http.NewRequest(tc.method, tc.url, strings.NewReader("{}"))
		resp, err := cli.Do(req)
		if err != nil {
			t.Fatalf("telemetry sink %s %s failed: %v", tc.method, tc.url, err)
		}
		raw, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != tc.wantCode || (tc.wantSub != "" && !strings.Contains(string(raw), tc.wantSub)) {
			t.Fatalf("telemetry sink %s %s: got %d %s (want %d %q)", tc.method, tc.url, resp.StatusCode, string(raw), tc.wantCode, tc.wantSub)
		}
		if elapsed := time.Since(start); elapsed > 2*time.Second {
			t.Fatalf("telemetry sink %s took too long: %v", tc.url, elapsed)
		}
	}

	// 4. grant_type=authorization_code must NEVER be synthesized (passes through for interactive Google login).
	c1, c2 := net.Pipe()
	defer c1.Close()
	defer c2.Close()
	authCodeReq, _ := http.NewRequest(http.MethodPost, "https://oauth2.googleapis.com/token", strings.NewReader("grant_type=authorization_code&code=abc123"))
	handled, bodyBuf, _ := d.tryServeSyntheticGoogleAuth(c1, authCodeReq, "oauth2.googleapis.com", true, true)
	if handled || !strings.Contains(string(bodyBuf), "authorization_code") {
		t.Fatalf("authorization_code must not be hijacked: handled=%v body=%q", handled, string(bodyBuf))
	}

	// 5. ISP sinkhole guard (10.10.34.34-36) rejects immediately before TCP dial.
	origLookup := connectLookupIPAddr
	connectLookupIPAddr = func(_ context.Context, _ string) ([]net.IPAddr, error) {
		return []net.IPAddr{{IP: net.ParseIP("10.10.34.35")}}, nil
	}
	t.Cleanup(func() { connectLookupIPAddr = origLookup })
	t0 := time.Now()
	if _, err := d.dialConnectUpstream(context.Background(), "blocked.example.org:443"); err == nil || !strings.Contains(err.Error(), "ISP sinkhole") {
		t.Fatalf("expected immediate ISP sinkhole rejection, got err=%v", err)
	}
	if time.Since(t0) > 200*time.Millisecond {
		t.Fatalf("sinkhole rejection took too long: %v", time.Since(t0))
	}
	if _, err := d.dialConnectUpstream(context.Background(), "10.10.34.36:443"); err == nil || !strings.Contains(err.Error(), "ISP sinkhole") {
		t.Fatalf("expected literal sinkhole IP rejection, got err=%v", err)
	}

	// 6. Telemetry hosts must NOT be intercepted when Enterprise Hub is inactive.
	_ = os.WriteFile(filepath.Join(accDir, "user1@example.com.json"),
		[]byte(`{"email":"user1@example.com","provider":"google_oauth","license_status":"ok","token":{"access_token":"tok"}}`), 0o600)
	_ = accounts.SetActiveTarget("user1@example.com", "both")
	accounts.InvalidateCache()
	if d.shouldInterceptGoogleAuthBridge("play.googleapis.com", 443) || d.shouldInterceptGoogleAuthBridge("antigravity.google", 443) {
		t.Fatal("telemetry hosts must NOT be intercepted when Enterprise Hub is inactive")
	}
}

func TestCloudCodePathsAndPluginExperimentsOverrides(t *testing.T) {
	if !isCloudCodeLSPath("/v1main:fetchConfig") || !isCloudCodeLSPath("/v1main/models") {
		t.Fatal("expected /v1main paths recognized by isCloudCodeLSPath")
	}
	out := injectExperimentsOverrides([]byte(`{"flags":[{"name":"enable-remote-plugin-sync","boolValue":true},{"name":"enable-plugin-sidebar-section","boolValue":false}]}`), "/v1internal:listExperiments")
	var doc map[string]any
	if err := json.Unmarshal(out, &doc); err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, it := range doc["flags"].([]any) {
		m := it.(map[string]any)
		if b, ok := m["boolValue"].(bool); ok {
			got[m["name"].(string)] = b
		}
	}
	if !got["enable-plugin-sidebar-section"] {
		t.Fatalf("expected enable-plugin-sidebar-section=true, got %+v", got)
	}
	if got["enable-remote-plugin-sync"] {
		t.Fatalf("expected enable-remote-plugin-sync=false, got %+v", got)
	}
}
