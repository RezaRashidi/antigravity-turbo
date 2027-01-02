package gateway

import (
	"context"
	"encoding/json"
	"errors"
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

	"github.com/RezaRashidi/antigravity-suite-manager/internal/accounts"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/netprobe"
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

	// Wrapped url.Error(context.Canceled) must NEVER falsely mark Enterprise Hub unreachable.
	rec := &accounts.RawAccountRecord{Email: "enterprise-dom-user1", Provider: "enterprise_hub", BaseURL: "https://hub.example.org"}
	d.noteEnterpriseUpstreamResult(rec, 0, &url.Error{Op: "Post", URL: "https://hub.example.org/enterprise/v1internal:streamGenerateContent", Err: context.Canceled})
	psCancel := decodeJSONMap(t, doDaemonReq(t, d.Handler(), http.MethodGet, "/api/multi-account/proxy-status", tok, nil, nil))
	if psCancel["vpnStatus"] != "ok" {
		t.Fatalf("wrapped context.Canceled must not trigger unreachable banner, got %+v", psCancel)
	}

	// Verbose Go url.Error must be summarized to its actual cause (not truncated inside URL), and auto-recover on healthy probe.
	d.noteEnterpriseUpstreamResult(rec, 0, &url.Error{Op: "Post", URL: "https://hub.example.org/enterprise/v1internal:streamGenerateContent", Err: errors.New("i/o timeout")})
	if got := d.lastEntHealthState.LastError; got != "i/o timeout" {
		t.Fatalf("expected concise summarized error 'i/o timeout', got %q", got)
	}
	// Reset recovery throttle and poll proxy-status -> must auto-probe /enterprise/healthz and self-heal to ok!
	d.lastRecoveryProbe = time.Time{}
	psHealed := decodeJSONMap(t, doDaemonReq(t, d.Handler(), http.MethodGet, "/api/multi-account/proxy-status", tok, nil, nil))
	if psHealed["vpnStatus"] != "ok" {
		t.Fatalf("expected enterprise domain status to auto-recover to ok via /enterprise/healthz, got %+v", psHealed)
	}

	// Custom Host / SNI IP mode saves & activates netprobe.ActiveHostsResolver for Google domains while excluding Enterprise Hub.
	pcHosts := decodeJSONMap(t, doDaemonReq(t, d.Handler(), http.MethodPost, "/api/multi-account/proxy-config", tok, map[string]any{
		"mode":       "hosts",
		"host_ip":    "203.0.113.10",
		"host_rules": []string{"198.51.100.20 oauth2.googleapis.com"},
	}, nil))
	if pcHosts["ok"] != true {
		t.Fatalf("expected hosts proxy-config ok=true, got %+v", pcHosts)
	}
	hres := netprobe.ActiveHostsResolver()
	if hres == nil {
		t.Fatalf("expected active netprobe.ActiveHostsResolver after saving mode=hosts")
	}
	if ip, ok := hres.Match("daily-cloudcode-pa.googleapis.com"); !ok || ip.String() != "203.0.113.10" {
		t.Fatalf("expected googleapis mapped to 203.0.113.10, got %v ok=%v", ip, ok)
	}
	if ip, ok := hres.Match("hub.example.org"); ok || ip != nil {
		t.Fatalf("enterprise hub domain must NOT be overridden by custom hosts, got %v", ip)
	}
	badHostTest := decodeJSONMap(t, doDaemonReq(t, d.Handler(), http.MethodPost, "/api/multi-account/proxy-test", tok, map[string]any{
		"mode":    "hosts",
		"host_ip": "127.0.0.1",
	}, nil))
	if badHostTest["ok"] != false {
		t.Fatalf("expected invalid loopback host_ip test to return ok=false, got %+v", badHostTest)
	}
}

type entTestRoundTripFunc func(*http.Request) (*http.Response, error)

func (f entTestRoundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestEnterpriseSplitAppIDEIsolationAndZeroIntlDiagnostics(t *testing.T) {
	accDir := setupEnterpriseGatewayEnv(t)

	var entQuotaHits, googleHits atomic.Int32
	entHub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/enterprise/api/me/quota":
			entQuotaHits.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"ok":true,"quota":{"username":"alice","org_name":"Example","allowed_models":["gemini-2.5-pro"]}}`))
		case "/enterprise/api/client/update/turbo":
			if r.Header.Get("Authorization") != "Bearer agy_ent_split_tok" {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"ok":true,"latest_version":"99.4.0","asset_name":"antigravity-turbo-linux-amd64","sha256":"0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef","download_url":"` + "http://" + r.Host + `/enterprise/api/client/update/download?asset=antigravity-turbo-linux-amd64"}`))
		case "/enterprise/api/client/update/patch-versions":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"patches":{"selector":{"label":"Selector","version":"99.0.0","targets":["app","ide"]}}}`))
		default:
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"response":{"candidates":[{"content":{"parts":[{"text":"ent-ok"}]}}]}}`))
		}
	}))
	defer entHub.Close()

	googleSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		googleHits.Add(1)
		w.WriteHeader(http.StatusForbidden)
	}))
	defer googleSrv.Close()

	_ = os.WriteFile(filepath.Join(accDir, "user1@example.com.json"),
		[]byte(`{"email":"user1@example.com","provider":"google_oauth","license_status":"ok","token":{"access_token":"tok_personal"}}`), 0o600)
	entDoc, _ := json.Marshal(map[string]any{
		"email":          "enterprise-ide-user1",
		"provider":       "enterprise_hub",
		"base_url":       entHub.URL,
		"enterprise_url": entHub.URL,
		"allow_lan_http": true,
		"license_status": "ok",
		"token":          map[string]any{"access_token": "agy_ent_split_tok"},
	})
	_ = os.WriteFile(filepath.Join(accDir, "enterprise-ide-user1.json"), entDoc, 0o600)
	// Split mode: ActiveDefault & ActiveApp are Google, ActiveIde is Enterprise Hub.
	_ = os.WriteFile(filepath.Join(accDir, "bindings.json"), []byte(`{
		"__shared_app_ide": false,
		"__active_account": "user1@example.com",
		"__active_app_account": "user1@example.com",
		"__active_ide_account": "enterprise-ide-user1",
		"old-google-cid": {"email": "user1@example.com", "model": "gemini-4-neon-high"}
	}`), 0o600)
	accounts.InvalidateCache()

	d := NewDaemonServer(DaemonOptions{UpstreamOrigin: googleSrv.URL, HTTPClient: googleSrv.Client()})

	// 1. activeEnterpriseProxyTarget inspects ActiveDefault, ActiveApp, ActiveIde.
	if tgt := d.activeEnterpriseProxyTarget(); tgt.Scope != "enterprise_lan" || tgt.Email != "enterprise-ide-user1" {
		t.Fatalf("expected activeEnterpriseProxyTarget to detect ActiveIde enterprise_hub, got %+v", tgt)
	}
	if tgtApp := d.activeEnterpriseProxyTargetFor("app"); tgtApp.Scope != "google" {
		t.Fatalf("expected activeEnterpriseProxyTargetFor(app)=google, got %+v", tgtApp)
	}
	if tgtIDE := d.activeEnterpriseProxyTargetFor("ide"); tgtIDE.Scope != "enterprise_lan" {
		t.Fatalf("expected activeEnterpriseProxyTargetFor(ide)=enterprise_lan, got %+v", tgtIDE)
	}

	// 2. buildDiagInput sets SkipExternalWAN=true for BOTH enterprise_lan AND enterprise_domain.
	if di := d.buildDiagInput(netprobe.Report{}, 502, "timeout", false); !di.SkipExternalWAN {
		t.Fatalf("expected SkipExternalWAN=true for enterprise_lan")
	}
	_ = os.WriteFile(filepath.Join(accDir, "enterprise-dom-user2.json"),
		[]byte(`{"email":"enterprise-dom-user2","provider":"enterprise_hub","base_url":"https://hub.example.org","enterprise_url":"https://hub.example.org","license_status":"ok","token":{"access_token":"agy_ent_dom"}}`), 0o600)
	_ = accounts.SetActiveTarget("enterprise-dom-user2", "both")
	accounts.InvalidateCache()
	if diDom := d.buildDiagInput(netprobe.Report{}, 502, "timeout", false); !diDom.SkipExternalWAN {
		t.Fatalf("expected SkipExternalWAN=true for enterprise_domain")
	}

	// 3. Old Google-bound chat opened while active target is enterprise_hub MUST NOT leak to Google.
	store := accounts.GetCachedStore()
	rec, em := d.resolveAccountForCascadeOrParent(store, "old-google-cid", "", "app", false)
	if rec == nil || rec.Provider != "enterprise_hub" || em != "enterprise-dom-user2" {
		t.Fatalf("expected old Google chat to stay isolated on active enterprise_hub, got rec=%+v em=%q", rec, em)
	}

	// 4. aicode_grpc MUST NOT fall back to store.Ordered Google account when any active target is enterprise_hub or bridge token is sent.
	_ = os.WriteFile(filepath.Join(accDir, "bindings.json"), []byte(`{
		"__shared_app_ide": false,
		"__active_account": "",
		"__active_app_account": "",
		"__active_ide_account": "enterprise-ide-user1"
	}`), 0o600)
	accounts.InvalidateCache()
	grpcReq := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:41999/google.gca.aicode.v1alpha1.JetskiRemoteAgentProxyService/StreamVoice", strings.NewReader("payload"))
	grpcReq.Header.Set("Content-Type", "application/grpc")
	grpcRec := httptest.NewRecorder()
	d.Handler().ServeHTTP(grpcRec, grpcReq)
	if grpcRec.Header().Get("Grpc-Status") != "12" || googleHits.Load() != 0 {
		t.Fatalf("expected Grpc-Status=12 and 0 google hits, got status=%q hits=%d", grpcRec.Header().Get("Grpc-Status"), googleHits.Load())
	}

	// 5. GET /api/multi-account/state?refresh=1&wait=1 refreshes ONLY enterprise_hub when active (zero Google sweep).
	_ = accounts.SetActiveTarget("enterprise-ide-user1", "both")
	accounts.InvalidateCache()
	tok := d.SessionToken()
	rrRefresh := doDaemonReq(t, d.Handler(), http.MethodGet, "/api/multi-account/state?refresh=1&wait=1", tok, nil, nil)
	if rrRefresh.Code != http.StatusOK || entQuotaHits.Load() < 1 || googleHits.Load() != 0 {
		t.Fatalf("enterprise-only refresh failed: code=%d entHits=%d googleHits=%d", rrRefresh.Code, entQuotaHits.Load(), googleHits.Load())
	}

	// 6. Enterprise Hub client mirror consumer + patch_cache URL allowlist.
	chk, err := d.cachedSelfCheck(context.Background(), true)
	if err != nil || chk == nil || chk["latestVersion"] != "99.4.0" || chk["source"] != "enterprise_mirror" {
		t.Fatalf("expected enterprise mirror self-update metadata, got chk=%+v err=%v", chk, err)
	}
	if _, err := d.validateDetachedUpdateURL(entHub.URL + "/enterprise/api/client/update/download?asset=antigravity-turbo"); err != nil {
		t.Fatalf("expected active enterprise mirror download URL allowed, got err=%v", err)
	}
	if _, err := d.validateDetachedUpdateURL("https://evil.example.org/enterprise/api/client/update/download?asset=x"); err == nil {
		t.Fatal("expected non-active mirror host rejected")
	}
	if _, err := d.validateDetachedUpdateURL(entHub.URL + "/enterprise/other/path"); err == nil {
		t.Fatal("expected non-update path on mirror host rejected")
	}
}

func TestEnterpriseClientLogin_ScenarioBActivatesUnlessDisabled(t *testing.T) {
	accDir := setupEnterpriseGatewayEnv(t)
	_ = os.WriteFile(filepath.Join(accDir, "user1@example.com.json"),
		[]byte(`{"email":"user1@example.com","provider":"google_oauth","license_status":"ok","token":{"access_token":"tok_personal"}}`), 0o600)
	_ = accounts.SetActiveTarget("user1@example.com", "both")
	accounts.InvalidateCache()

	entHub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/enterprise/api/auth/login":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"ok":true,"token":"agy_ent_login_tok","username":"alice","org_name":"ExampleOrg"}`))
		case "/enterprise/api/me/quota":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"ok":true,"quota":{"username":"alice","org_name":"ExampleOrg","allowed_models":["gemini-2.5-pro"]}}`))
		default:
			w.WriteHeader(http.StatusOK)
		}
	}))
	defer entHub.Close()

	d := NewDaemonServer(DaemonOptions{})
	tok := d.SessionToken()

	// 1. Explicit activate:false preserves existing Google active account.
	rrNoAct := doDaemonReq(t, d.Handler(), http.MethodPost, "/api/enterprise/client/login", tok, map[string]any{
		"server_url":     entHub.URL,
		"token":          "agy_ent_login_tok",
		"allow_lan_http": true,
		"activate":       false,
	}, nil)
	if rrNoAct.Code != http.StatusOK {
		t.Fatalf("login activate=false failed: %d %s", rrNoAct.Code, rrNoAct.Body.String())
	}
	if snap := accounts.GetCachedStore().Snapshot; snap.ActiveDefault != "user1@example.com" {
		t.Fatalf("expected active account unchanged with activate=false, got %q", snap.ActiveDefault)
	}

	// 2. Default Scenario B login (len(accounts) > 1) MUST activate the Enterprise account.
	rrAct := doDaemonReq(t, d.Handler(), http.MethodPost, "/api/enterprise/client/login", tok, map[string]any{
		"server_url":     entHub.URL,
		"token":          "agy_ent_login_tok",
		"allow_lan_http": true,
	}, nil)
	if rrAct.Code != http.StatusOK {
		t.Fatalf("login Scenario B failed: %d %s", rrAct.Code, rrAct.Body.String())
	}
	snap := accounts.GetCachedStore().Snapshot
	if !strings.HasPrefix(snap.ActiveDefault, "enterprise-") || snap.ActiveApp != snap.ActiveDefault || snap.ActiveIde != snap.ActiveDefault {
		t.Fatalf("expected Scenario B Enterprise login to activate both App & IDE, got default=%q app=%q ide=%q", snap.ActiveDefault, snap.ActiveApp, snap.ActiveIde)
	}
}

type failingDelayAdmin struct {
	mockTestAdminOps
	selfCalls atomic.Int32
	relCalls  atomic.Int32
	delay     time.Duration
	failSelf  bool
}

func (a *failingDelayAdmin) CheckSelfUpdate(ctx context.Context) (any, error) {
	a.selfCalls.Add(1)
	select {
	case <-time.After(a.delay):
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	if a.failSelf {
		return nil, errors.New("dial tcp: international internet unreachable")
	}
	return map[string]any{"currentVersion": "4.0.0", "latestVersion": "4.0.0", "updateAvailable": false}, nil
}

func (a *failingDelayAdmin) FetchReleases(ctx context.Context, _ string) ([]ReleaseSummary, error) {
	a.relCalls.Add(1)
	select {
	case <-time.After(a.delay):
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	return nil, errors.New("offline")
}

func TestSelfUpdateCheck_OfflineNoStampede(t *testing.T) {
	setupIsolatedGatewayEnv(t)
	adm := &failingDelayAdmin{delay: 120 * time.Millisecond, failSelf: true}
	d := NewDaemonServer(DaemonOptions{SessionToken: "test-tok-dedup-123456", AdminOps: adm})

	// 8 concurrent offline checks must collapse into exactly 1 underlying call.
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _ = d.cachedSelfCheck(context.Background(), false)
		}()
	}
	wg.Wait()
	if got := adm.selfCalls.Load(); got != 1 {
		t.Fatalf("expected 1 deduplicated CheckSelfUpdate call, got %d", got)
	}

	// Immediate follow-up poll must hit 5-minute negative cache (0 new calls).
	if _, err := d.cachedSelfCheck(context.Background(), false); err == nil {
		t.Fatal("expected cached offline error returned")
	}
	if got := adm.selfCalls.Load(); got != 1 {
		t.Fatalf("expected negative cache to keep CheckSelfUpdate count=1, got %d", got)
	}
}
