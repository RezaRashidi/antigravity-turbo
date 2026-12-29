package gateway

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/RezaRashidi/antigravity-suite-manager/internal/accounts"
)

func TestProxyStatus_EnterpriseLANSuppressesGoogleProxyAndBanner(t *testing.T) {
	tmp := t.TempDir()
	accDir := filepath.Join(tmp, "accounts")
	if err := os.MkdirAll(accDir, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ANTIGRAVITY_TEST", "1")
	t.Setenv("HOME", tmp)
	t.Setenv("ANTIGRAVITY_ACCOUNTS_DIR", accDir)

	entJSON := `{"email":"enterprise-lan-user1","provider":"enterprise_hub","base_url":"http://192.168.10.122:42000","enterprise_url":"http://192.168.10.122:42000","allow_lan_http":true,"access_token":"agy_ent_test","expiry_timestamp":4102444800}`
	if err := os.WriteFile(filepath.Join(accDir, "enterprise-lan-user1.json"), []byte(entJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(accDir, "bindings.json"), []byte(`{"__active_account":"enterprise-lan-user1"}`), 0o600)
	accounts.InvalidateCache()

	var googleHits atomic.Int32
	googleSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		googleHits.Add(1)
		w.WriteHeader(http.StatusForbidden)
	}))
	defer googleSrv.Close()

	d := NewDaemonServer(DaemonOptions{UpstreamOrigin: googleSrv.URL})
	d.upstreamClient = googleSrv.Client()
	// Simulate stale Google VPN-off HTTP 403 recorded before switching to Enterprise LAN.
	d.recordProxyRuntimeFailure(http.StatusForbidden, "HTTP 403 (IP/VPN blocked)")
	tok := d.SessionToken()

	ps := decodeJSONMap(t, doDaemonReq(t, d.Handler(), http.MethodGet, "/api/multi-account/proxy-status", tok, nil, nil))
	if ps["vpnStatus"] != "ok" || ps["enterpriseScope"] != "lan" || ps["proxyRequired"] != false {
		t.Fatalf("expected enterprise LAN status ok without proxy banner, got %+v", ps)
	}

	sc := decodeJSONMap(t, doDaemonReq(t, d.Handler(), http.MethodPost, "/api/multi-account/proxy-scan", tok, map[string]any{"allowDirect": true}, nil))
	if sc["ok"] != true {
		t.Fatalf("expected enterprise LAN scan ok=true, got %+v", sc)
	}

	pt := decodeJSONMap(t, doDaemonReq(t, d.Handler(), http.MethodPost, "/api/multi-account/proxy-test", tok, map[string]any{}, nil))
	if pt["ok"] != true || pt["redactedProxy"] != "direct" {
		t.Fatalf("expected enterprise LAN test ok=true direct, got %+v", pt)
	}

	if googleHits.Load() != 0 {
		t.Fatalf("expected 0 requests to Google upstream when Enterprise LAN account active, got %d", googleHits.Load())
	}
}

func TestProxyStatus_EnterpriseDomainChecksOwnHealthzNotGoogle(t *testing.T) {
	tmp := t.TempDir()
	accDir := filepath.Join(tmp, "accounts")
	if err := os.MkdirAll(accDir, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ANTIGRAVITY_TEST", "1")
	t.Setenv("HOME", tmp)
	t.Setenv("ANTIGRAVITY_ACCOUNTS_DIR", accDir)

	entJSON := `{"email":"enterprise-dom-user1","provider":"enterprise_hub","base_url":"https://hub.example.org","enterprise_url":"https://hub.example.org","access_token":"agy_ent_test","expiry_timestamp":4102444800}`
	if err := os.WriteFile(filepath.Join(accDir, "enterprise-dom-user1.json"), []byte(entJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(accDir, "bindings.json"), []byte(`{"__active_account":"enterprise-dom-user1"}`), 0o600)
	accounts.InvalidateCache()

	var googleHits, healthHits atomic.Int32
	var healthStatus atomic.Int32
	healthStatus.Store(http.StatusOK)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/enterprise/healthz" && r.Host == "hub.example.org" {
			healthHits.Add(1)
			w.WriteHeader(int(healthStatus.Load()))
			return
		}
		if strings.HasPrefix(r.URL.Path, "/v1internal") {
			googleHits.Add(1)
		}
		w.WriteHeader(http.StatusForbidden)
	}))
	defer srv.Close()

	// Route hub.example.org to the local test server without calling real DNS/internet.
	rt := entTestRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		clone := req.Clone(req.Context())
		clone.URL.Scheme = "http"
		clone.URL.Host = strings.TrimPrefix(srv.URL, "http://")
		clone.Host = req.URL.Host
		return srv.Client().Transport.RoundTrip(clone)
	})

	d := NewDaemonServer(DaemonOptions{UpstreamOrigin: srv.URL})
	d.upstreamClient = &http.Client{Transport: rt}
	// Stale Google 403 must not leak into Enterprise domain status.
	d.recordProxyRuntimeFailure(http.StatusForbidden, "HTTP 403 (IP/VPN blocked)")
	tok := d.SessionToken()

	ps := decodeJSONMap(t, doDaemonReq(t, d.Handler(), http.MethodGet, "/api/multi-account/proxy-status", tok, nil, nil))
	if ps["vpnStatus"] != "ok" || ps["enterpriseScope"] != "domain" || ps["targetHost"] != "hub.example.org" {
		t.Fatalf("expected healthy enterprise domain status, got %+v", ps)
	}
	if healthHits.Load() < 1 || googleHits.Load() != 0 {
		t.Fatalf("expected enterprise /enterprise/healthz check only (health=%d google=%d)", healthHits.Load(), googleHits.Load())
	}

	healthStatus.Store(http.StatusBadGateway)
	sc := decodeJSONMap(t, doDaemonReq(t, d.Handler(), http.MethodPost, "/api/multi-account/proxy-scan", tok, map[string]any{}, nil))
	if sc["ok"] != false {
		t.Fatalf("expected scan ok=false when enterprise /enterprise/healthz returns 502, got %+v", sc)
	}
	psDown := decodeJSONMap(t, doDaemonReq(t, d.Handler(), http.MethodGet, "/api/multi-account/proxy-status", tok, nil, nil))
	if psDown["vpnStatus"] != "vpn_disconnected" || psDown["lastError"] != "HTTP 502" {
		t.Fatalf("expected enterprise domain vpn_disconnected HTTP 502, got %+v", psDown)
	}

	healthStatus.Store(http.StatusOK)
	pt := decodeJSONMap(t, doDaemonReq(t, d.Handler(), http.MethodPost, "/api/multi-account/proxy-test", tok, map[string]any{}, nil))
	if pt["ok"] != true || pt["redactedProxy"] != "hub.example.org" {
		t.Fatalf("expected proxy-test ok=true against hub.example.org, got %+v", pt)
	}
	if googleHits.Load() != 0 {
		t.Fatalf("expected 0 requests to Google upstream for enterprise domain, got %d", googleHits.Load())
	}
}

type entTestRoundTripFunc func(*http.Request) (*http.Response, error)

func (f entTestRoundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
