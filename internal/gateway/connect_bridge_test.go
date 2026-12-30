package gateway

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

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
