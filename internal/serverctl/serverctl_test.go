package serverctl

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/RezaRashidi/antigravity-suite-manager/internal/sharegw"
)

func TestServerSetupNginxUnitAndStatus(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("ANTIGRAVITY_TEST", "1")
	t.Setenv("REAL_HOME", tmp)
	t.Setenv("ANTIGRAVITY_CONFIG_DIR", filepath.Join(tmp, "cfg"))

	en := true
	user := "opsadmin"
	pw := "StrongServerPass!42"
	dom := "agy.example.org"
	strict := true
	view, ports, _, err := ApplyServerConfig(sharegw.ServerUpdateInput{
		Enabled:          &en,
		Username:         &user,
		Password:         &pw,
		Domain:           &dom,
		StrictDomainOnly: &strict,
	}, 41999)
	if err != nil {
		t.Fatalf("ApplyServerConfig failed: %v", err)
	}
	if !view.Enabled || view.Username != "opsadmin" || view.BindIP != "127.0.0.1" || !view.TrustProxy || !view.StrictDomainOnly || ports.Server != 43001 {
		t.Fatalf("unexpected ServerConfigView: %+v ports=%+v", view, ports)
	}

	st, err := LoadStatus(41999)
	if err != nil {
		t.Fatalf("LoadStatus failed: %v", err)
	}
	if ok, _ := st["ok"].(bool); !ok {
		t.Fatalf("expected ok=true in LoadStatus")
	}

	nginx := RenderNginxConfig("agy.example.org", 43001, "127.0.0.1")
	for _, want := range []string{"server_name agy.example.org;", "proxy_pass http://127.0.0.1:43001;", "X-Forwarded-Proto $scheme;", "X-Forwarded-For $remote_addr;", "gzip on;", "Strict-Transport-Security"} {
		if !strings.Contains(nginx, want) {
			t.Fatalf("nginx config missing %q", want)
		}
	}

	unit := BuildSystemdUnit("/usr/local/bin/antigravity-turbo", 41999, true, "", false)
	for _, want := range []string{"Restart=always", "NoNewPrivileges=true", "UMask=0077", "KillMode=control-group", "LimitNOFILE=65536", "GOMEMLIMIT=256MiB", "server run --port 41999 --with-app=true", "WantedBy=default.target"} {
		if !strings.Contains(unit, want) {
			t.Fatalf("systemd unit missing %q:\n%s", want, unit)
		}
	}

	if _, _, _, err := RevokeSessions("", 41999); err != nil {
		t.Fatalf("RevokeSessions failed: %v", err)
	}

	sysUnit := BuildSystemdUnit("/usr/local/bin/antigravity-turbo", 41999, true, "", true)
	for _, want := range []string{"Environment=HOME=", "WorkingDirectory=", "WantedBy=multi-user.target"} {
		if !strings.Contains(sysUnit, want) {
			t.Fatalf("system unit missing %q:\n%s", want, sysUnit)
		}
	}
}

func TestResolveAppLSBinaryAndStandaloneCommand(t *testing.T) {
	tmp := t.TempDir()
	lsPath := filepath.Join(tmp, "resources", "bin", "language_server")
	if err := os.MkdirAll(filepath.Dir(lsPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(lsPath, []byte("stub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got := resolveAppLSBinary(tmp); got != lsPath {
		t.Fatalf("resolveAppLSBinary = %q, want %q", got, lsPath)
	}
	if got := resolveAppLSBinary(t.TempDir()); got != "" {
		t.Fatalf("expected empty LS path when missing, got %q", got)
	}
	bin, args := buildStandaloneLSCommand(lsPath, "2.42.0", 42010, "deadbeefcsrf")
	if bin != lsPath {
		t.Fatalf("bin = %q, want %q", bin, lsPath)
	}
	joined := strings.Join(args, " ")
	for _, want := range []string{
		"--standalone",
		"--subclient_type hub",
		"--override_ide_version 2.42.0",
		"--csrf_token deadbeefcsrf",
		"--app_data_dir antigravity",
		"--cloud_code_endpoint http://127.0.0.1:42010",
		"--enable_sidecars",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("standalone LS args missing %q: %s", want, joined)
		}
	}
}

func TestElectronBrowserFlagPersistence(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("ANTIGRAVITY_TEST", "1")
	t.Setenv("REAL_HOME", tmp)
	t.Setenv("ANTIGRAVITY_CONFIG_DIR", filepath.Join(tmp, "cfg"))

	if readSavedElectronBrowserFlag() {
		t.Fatal("expected readSavedElectronBrowserFlag() == false before config exists")
	}
	en := true
	eb := true
	pw := "ElectronBrowserPass!99"
	view, _, _, err := ApplyServerConfig(sharegw.ServerUpdateInput{
		Enabled:         &en,
		ElectronBrowser: &eb,
		Password:        &pw,
	}, 41999)
	if err != nil {
		t.Fatalf("ApplyServerConfig failed: %v", err)
	}
	if !view.ElectronBrowser {
		t.Fatalf("expected view.ElectronBrowser=true, got %+v", view)
	}
	if !readSavedElectronBrowserFlag() {
		t.Fatal("expected readSavedElectronBrowserFlag() == true after saving electronBrowser=true")
	}
}

func envSliceToMap(env []string) map[string]string {
	m := make(map[string]string, len(env))
	for _, kv := range env {
		if k, v, ok := strings.Cut(kv, "="); ok {
			m[k] = v
		}
	}
	return m
}

func TestAppendEnterpriseBridgeEnv3OSContract(t *testing.T) {
	tmp := t.TempDir()
	cfgDir := filepath.Join(tmp, "cfg")
	if err := os.MkdirAll(cfgDir, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ANTIGRAVITY_TEST", "1")
	t.Setenv("REAL_HOME", tmp)
	t.Setenv("ANTIGRAVITY_CONFIG_DIR", cfgDir)

	caCert := filepath.Join(cfgDir, "local_ca.pem")
	caBundle := filepath.Join(cfgDir, "local_ca_bundle.pem")
	corpCA := filepath.Join(tmp, "corp_ca.pem")
	_ = os.WriteFile(caCert, []byte("-----BEGIN CERTIFICATE-----\nLOCALCA\n-----END CERTIFICATE-----\n"), 0o644)
	_ = os.WriteFile(caBundle, []byte("-----BEGIN CERTIFICATE-----\nSYSCA\n-----END CERTIFICATE-----\n"), 0o644)
	_ = os.WriteFile(corpCA, []byte("-----BEGIN CERTIFICATE-----\nCORPCA\n-----END CERTIFICATE-----\n"), 0o644)

	// 1. Windows: strips NO_PROXY=*, NEVER sets SSL_CERT_FILE, sets all 12 endpoints, merges custom AGY_CA_CERT.
	winEnv := envSliceToMap(appendEnterpriseBridgeEnvForOS([]string{
		"NO_PROXY=*,corp.example.org",
		"no_proxy=*",
		"HTTPS_PROXY=http://proxy.example.org:8080",
		"AGY_CA_CERT=" + corpCA,
		"CLOUD_CODE_URL=https://daily-cloudcode-pa.googleapis.com",
	}, 41999, "windows"))
	if _, hasSSL := winEnv["SSL_CERT_FILE"]; hasSSL {
		t.Fatalf("Windows supervisor env MUST NOT set SSL_CERT_FILE, got %q", winEnv["SSL_CERT_FILE"])
	}
	if winEnv["NO_PROXY"] != "corp.example.org,127.0.0.1,localhost,::1" || winEnv["no_proxy"] != winEnv["NO_PROXY"] {
		t.Fatalf("expected * stripped from NO_PROXY/no_proxy, got NO_PROXY=%q no_proxy=%q", winEnv["NO_PROXY"], winEnv["no_proxy"])
	}
	if winEnv["HTTPS_PROXY"] != "http://127.0.0.1:41999" || winEnv["ANTIGRAVITY_UPSTREAM_PROXY"] != "http://proxy.example.org:8080" {
		t.Fatalf("unexpected proxy routing: %+v", winEnv)
	}
	mergedPath := filepath.Join(cfgDir, "local_ca_merged.pem")
	if winEnv["AGY_CA_CERT"] != mergedPath || winEnv["AGY_LLM_GATEWAY_CA_CERT"] != mergedPath || winEnv["NODE_EXTRA_CA_CERTS"] != mergedPath {
		t.Fatalf("expected merged CA cert on Windows, got AGY=%q GW=%q NODE=%q", winEnv["AGY_CA_CERT"], winEnv["AGY_LLM_GATEWAY_CA_CERT"], winEnv["NODE_EXTRA_CA_CERTS"])
	}
	mergedRaw, err := os.ReadFile(mergedPath)
	if err != nil || !strings.Contains(string(mergedRaw), "CORPCA") || !strings.Contains(string(mergedRaw), "LOCALCA") {
		t.Fatalf("merged CA missing corporate or local cert: err=%v raw=%q", err, string(mergedRaw))
	}
	for _, k := range supervisorEndpointKeys {
		if winEnv[k] == "" || strings.Contains(winEnv[k], "googleapis.com") {
			t.Fatalf("expected %s overridden to local router, got %q", k, winEnv[k])
		}
	}

	// 2. macOS: deletes default /etc/ssl/cert.pem SSL_CERT_FILE and replaces default NODE_EXTRA_CA_CERTS.
	macEnv := envSliceToMap(appendEnterpriseBridgeEnvForOS([]string{
		"SSL_CERT_FILE=/etc/ssl/cert.pem",
		"NODE_EXTRA_CA_CERTS=/etc/ssl/cert.pem",
		"NO_PROXY=*",
	}, 41999, "darwin"))
	if _, hasSSL := macEnv["SSL_CERT_FILE"]; hasSSL {
		t.Fatalf("macOS supervisor env must delete default /etc/ssl/cert.pem SSL_CERT_FILE, got %q", macEnv["SSL_CERT_FILE"])
	}
	if macEnv["AGY_CA_CERT"] != caCert || macEnv["NODE_EXTRA_CA_CERTS"] != caCert {
		t.Fatalf("macOS CA env mismatch: AGY=%q NODE=%q", macEnv["AGY_CA_CERT"], macEnv["NODE_EXTRA_CA_CERTS"])
	}
	if macEnv["NO_PROXY"] != "127.0.0.1,localhost,::1" {
		t.Fatalf("macOS NO_PROXY=%q, want 127.0.0.1,localhost,::1", macEnv["NO_PROXY"])
	}

	// 3. Linux: overwrites default system bundle with local_ca_bundle.pem and preserves custom corporate SSL_CERT_FILE.
	linEnv := envSliceToMap(appendEnterpriseBridgeEnvForOS([]string{
		"SSL_CERT_FILE=/etc/ssl/certs/ca-certificates.crt",
		"NODE_EXTRA_CA_CERTS=/etc/ssl/certs/ca-certificates.crt",
		"NO_PROXY=*",
	}, 41999, "linux"))
	if linEnv["SSL_CERT_FILE"] != caBundle || linEnv["AGY_CA_CERT"] != caCert || linEnv["NODE_EXTRA_CA_CERTS"] != caCert {
		t.Fatalf("Linux CA env mismatch: SSL=%q AGY=%q NODE=%q", linEnv["SSL_CERT_FILE"], linEnv["AGY_CA_CERT"], linEnv["NODE_EXTRA_CA_CERTS"])
	}
	linCustom := envSliceToMap(appendEnterpriseBridgeEnvForOS([]string{
		"SSL_CERT_FILE=" + corpCA,
	}, 41999, "linux"))
	if linCustom["SSL_CERT_FILE"] != corpCA {
		t.Fatalf("Linux custom SSL_CERT_FILE must be preserved, got %q", linCustom["SSL_CERT_FILE"])
	}
}
