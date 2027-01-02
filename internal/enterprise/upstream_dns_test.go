package enterprise

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestUsageFilterDefaultsToTodayAndEnterpriseCustomDNS(t *testing.T) {
	// 1. Omitted range defaults to "today" honoring client tz_offset.
	nowRef := time.Date(2027, 1, 1, 21, 0, 0, 0, time.UTC) // 2027-01-02 00:30 +03:30
	reqDefault := httptest.NewRequest(http.MethodGet, "/enterprise/api/admin/usage/summary?tz_offset=-210", nil)
	f := parseUsageFilterAt(reqDefault, nowRef)
	wantFrom := time.Date(2027, 1, 1, 20, 30, 0, 0, time.UTC)
	if f.RangeLabel != "today" || !f.From.Equal(wantFrom) {
		t.Fatalf("expected default range=today from=%s, got range=%q from=%s", wantFrom, f.RangeLabel, f.From)
	}

	// 2. Enterprise Hub custom DNS mode validation, persistence, live swap, updater routing, and tuning preservation.
	t.Setenv("ANTIGRAVITY_TEST", "1")
	h, err := NewHub(context.Background(), HubOptions{DataDir: t.TempDir()})
	if err != nil {
		t.Fatalf("NewHub: %v", err)
	}
	defer func() { _ = h.Shutdown(context.Background()) }()

	if _, _, _, err := h.SetupAdmin(context.Background(), "admin", "SuperSecureAdminPass#99", "TestOrg"); err != nil {
		t.Fatalf("SetupAdmin: %v", err)
	}
	if err := h.DisableAdmin2FA(context.Background(), "cli", "127.0.0.1"); err != nil {
		t.Fatalf("DisableAdmin2FA: %v", err)
	}
	if mode, err := NormalizeProxyMode("dns"); err != nil || mode != "dns" {
		t.Fatalf("NormalizeProxyMode(dns) failed: %q %v", mode, err)
	}
	handler := h.Handler()

	// Login admin session.
	loginReq := httptest.NewRequest(http.MethodPost, "/enterprise/api/auth/admin/login", strings.NewReader(`{"username":"admin","password":"SuperSecureAdminPass#99"}`))
	loginReq.Header.Set("Content-Type", "application/json")
	loginRec := httptest.NewRecorder()
	handler.ServeHTTP(loginRec, loginReq)
	if loginRec.Code != http.StatusOK {
		t.Fatalf("admin login failed: %d %s", loginRec.Code, loginRec.Body.String())
	}
	var loginBody struct {
		CSRF string `json:"csrf_token"`
	}
	_ = json.Unmarshal(loginRec.Body.Bytes(), &loginBody)
	cookies := loginRec.Result().Cookies()

	doAdmin := func(method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-CSRF-Token", loginBody.CSRF)
		for _, c := range cookies {
			req.AddCookie(c)
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}

	// Reject disallowed metadata IP & invalid scheme fail-closed.
	for _, bad := range []string{
		`{"mode":"dns","dns_servers":["169.254.169.254"],"step_up_password":"SuperSecureAdminPass#99"}`,
		`{"mode":"dns","dns_servers":["ftp://dns.example.org"],"step_up_password":"SuperSecureAdminPass#99"}`,
		`{"mode":"dns","dns_servers":[],"step_up_password":"SuperSecureAdminPass#99"}`,
	} {
		rec := doAdmin(http.MethodPost, "/enterprise/api/admin/proxy", bad)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 for invalid enterprise DNS %s, got %d %s", bad, rec.Code, rec.Body.String())
		}
	}

	// Save valid multi-protocol custom DNS (Shecan UDP + DoH).
	saveBody := `{"mode":"dns","dns_servers":["178.22.122.100","https://free.shecan.ir/dns-query"],"dns_bootstrap":"178.22.122.100","dns_prefer_ipv4":true,"step_up_password":"SuperSecureAdminPass#99"}`
	recSave := doAdmin(http.MethodPost, "/enterprise/api/admin/proxy", saveBody)
	if recSave.Code != http.StatusOK {
		t.Fatalf("save custom DNS failed: %d %s", recSave.Code, recSave.Body.String())
	}
	if !strings.Contains(recSave.Body.String(), `"summary":"dns://178.22.122.100 (UDP) +1"`) {
		t.Fatalf("unexpected DNS save summary: %s", recSave.Body.String())
	}

	// Verify GET /proxy returns persisted DNS fields + presets.
	recGet := doAdmin(http.MethodGet, "/enterprise/api/admin/proxy", "")
	if recGet.Code != http.StatusOK {
		t.Fatalf("GET proxy failed: %d %s", recGet.Code, recGet.Body.String())
	}
	var getOut struct {
		Mode          string   `json:"mode"`
		DNSServers    []string `json:"dns_servers"`
		DNSBootstrap  string   `json:"dns_bootstrap"`
		DNSPreferIPv4 bool     `json:"dns_prefer_ipv4"`
		DNSPresets    []any    `json:"dns_presets"`
		Summary       string   `json:"summary"`
	}
	if err := json.Unmarshal(recGet.Body.Bytes(), &getOut); err != nil {
		t.Fatalf("decode GET proxy: %v", err)
	}
	if getOut.Mode != "dns" || len(getOut.DNSServers) != 2 || getOut.DNSBootstrap != "178.22.122.100:53" || !getOut.DNSPreferIPv4 || len(getOut.DNSPresets) < 5 {
		t.Fatalf("unexpected GET proxy DNS state: %+v", getOut)
	}

	// Verify Hub self-updater options & summary use configured custom DNS.
	upOpts := h.BuildUpdaterOptions(context.Background())
	if len(upOpts.DNSServers) != 2 || upOpts.DNSServers[0] != "178.22.122.100:53" || upOpts.DNSBootstrap != "178.22.122.100:53" || !upOpts.DNSPreferIPv4 {
		t.Fatalf("unexpected updater DNS options: %+v", upOpts)
	}
	if sum := h.BuildUpdaterProxySummary(); sum != "dns://178.22.122.100 (UDP) +1" {
		t.Fatalf("unexpected updater proxy summary: %q", sum)
	}

	// Verify updating network tuning preserves active custom DNS route!
	recTune := doAdmin(http.MethodPost, "/enterprise/api/admin/netlab/tuning", `{"resilient_network":true,"step_up_password":"SuperSecureAdminPass#99"}`)
	if recTune.Code != http.StatusOK {
		t.Fatalf("tuning update failed: %d %s", recTune.Code, recTune.Body.String())
	}
	if got := h.isoPool.ProxySummary(); got != "dns://178.22.122.100 (UDP) +1" {
		t.Fatalf("tuning update dropped active DNS summary: got %q", got)
	}

	// Verify invalid DNS test fails cleanly without error 500.
	recTestBad := doAdmin(http.MethodPost, "/enterprise/api/admin/proxy/test", `{"mode":"dns","dns_servers":["ftp://invalid.example.org"]}`)
	if recTestBad.Code != http.StatusOK || !strings.Contains(recTestBad.Body.String(), `"ok":false`) {
		t.Fatalf("expected clean ok:false on invalid DNS test, got %d %s", recTestBad.Code, recTestBad.Body.String())
	}

	// Verify Custom Host / SNI IP mode saves live, populates updater options, survives tuning updates, and rejects invalid IPs.
	recSaveHosts := doAdmin(http.MethodPost, "/enterprise/api/admin/proxy", `{
		"mode":"hosts",
		"host_ip":"203.0.113.10",
		"host_rules":["198.51.100.20 oauth2.googleapis.com"],
		"step_up_password":"SuperSecureAdminPass#99"
	}`)
	if recSaveHosts.Code != http.StatusOK {
		t.Fatalf("save hosts proxy failed: %d %s", recSaveHosts.Code, recSaveHosts.Body.String())
	}
	recGetHosts := doAdmin(http.MethodGet, "/enterprise/api/admin/proxy", "")
	if recGetHosts.Code != http.StatusOK || !strings.Contains(recGetHosts.Body.String(), `"mode":"hosts"`) || !strings.Contains(recGetHosts.Body.String(), `"host_ip":"203.0.113.10"`) {
		t.Fatalf("unexpected GET hosts proxy state: %d %s", recGetHosts.Code, recGetHosts.Body.String())
	}
	upHostsOpts := h.BuildUpdaterOptions(context.Background())
	if upHostsOpts.HostIP != "203.0.113.10" || len(upHostsOpts.HostRules) != 1 {
		t.Fatalf("unexpected updater hosts options: %+v", upHostsOpts)
	}
	if sum := h.BuildUpdaterProxySummary(); !strings.HasPrefix(sum, "hosts://203.0.113.10") {
		t.Fatalf("unexpected updater hosts summary: %q", sum)
	}
	recBadHost := doAdmin(http.MethodPost, "/enterprise/api/admin/proxy/test", `{"mode":"hosts","host_ip":"127.0.0.1"}`)
	if recBadHost.Code != http.StatusOK || !strings.Contains(recBadHost.Body.String(), `"ok":false`) {
		t.Fatalf("expected clean ok:false on loopback host_ip test, got %d %s", recBadHost.Code, recBadHost.Body.String())
	}
}
