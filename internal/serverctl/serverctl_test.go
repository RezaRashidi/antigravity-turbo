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
