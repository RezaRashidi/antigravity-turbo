package patcher

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/RezaRashidi/antigravity-suite-manager/internal/asarutil"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/paths"
)

func TestStageTurboBinaryStagesSiblingDaemon(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("REAL_HOME", tmp)
	t.Setenv("HOME", tmp)
	t.Setenv("ANTIGRAVITY_CONFIG_DIR", filepath.Join(tmp, ".config", "antigravity"))

	daemonName := "antigravity-daemon"
	if runtime.GOOS == "windows" {
		daemonName += ".exe"
	}
	fakeDaemonSrc := filepath.Join(tmp, "src-bin", daemonName)
	if err := os.MkdirAll(filepath.Dir(fakeDaemonSrc), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fakeDaemonSrc, []byte("fake-daemon-binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ANTIGRAVITY_DAEMON_BIN", fakeDaemonSrc)

	dst, err := StageTurboBinary()
	if err != nil {
		t.Fatalf("StageTurboBinary failed: %v", err)
	}
	if _, err := os.Stat(dst); err != nil {
		t.Fatalf("expected staged turbo binary at %s: %v", dst, err)
	}
	stagedDaemon := filepath.Join(paths.BinDir(), daemonName)
	raw, err := os.ReadFile(stagedDaemon)
	if err != nil || string(raw) != "fake-daemon-binary" {
		t.Fatalf("expected staged sibling daemon at %s, err=%v content=%q", stagedDaemon, err, string(raw))
	}
}

func TestSyncSecondaryIdeSettingsCloudCodeURL(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("REAL_HOME", tmp)
	t.Setenv("HOME", tmp)
	t.Setenv("APPDATA", filepath.Join(tmp, "AppData", "Roaming"))
	t.Setenv("ANTIGRAVITY_IDE_SETTINGS_PATH", "")

	secPath := ideSecondarySettingsPath()
	if secPath == "" {
		t.Fatal("expected non-empty secondary IDE settings path")
	}

	// Must be a no-op when secondary Antigravity profile directory does not exist.
	if err := syncSecondaryIdeSettingsCloudCodeURL("http://127.0.0.1:41999"); err != nil {
		t.Fatalf("unexpected error when secondary dir absent: %v", err)
	}
	if _, err := os.Stat(secPath); !os.IsNotExist(err) {
		t.Fatalf("expected no secondary settings file created when profile dir absent")
	}

	// Create Antigravity/User/settings.json with JSONC comments and verify round-trip sync/remove.
	if err := os.MkdirAll(filepath.Dir(secPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(secPath, []byte("{\n  // keep comment\n  \"editor.tabSize\": 4,\n}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := syncSecondaryIdeSettingsCloudCodeURL("http://127.0.0.1:41999"); err != nil {
		t.Fatalf("syncSecondaryIdeSettingsCloudCodeURL write failed: %v", err)
	}
	raw, err := os.ReadFile(secPath)
	if err != nil {
		t.Fatal(err)
	}
	var cfg map[string]any
	if err := json.Unmarshal(raw, &cfg); err != nil {
		t.Fatalf("invalid JSON after sync: %v (%s)", err, string(raw))
	}
	if cfg["jetski.cloudCodeUrl"] != "http://127.0.0.1:41999" || cfg["editor.tabSize"] != float64(4) {
		t.Fatalf("unexpected secondary settings after sync: %+v", cfg)
	}

	if err := syncSecondaryIdeSettingsCloudCodeURL(""); err != nil {
		t.Fatalf("syncSecondaryIdeSettingsCloudCodeURL remove failed: %v", err)
	}
	rawAfter, err := os.ReadFile(secPath)
	if err != nil {
		t.Fatal(err)
	}
	cfgAfter := map[string]any{}
	if err := json.Unmarshal(rawAfter, &cfgAfter); err != nil {
		t.Fatalf("invalid JSON after remove: %v", err)
	}
	if _, exists := cfgAfter["jetski.cloudCodeUrl"]; exists {
		t.Fatalf("expected jetski.cloudCodeUrl removed on unpatch, got: %+v", cfgAfter)
	}
	if cfgAfter["editor.tabSize"] != float64(4) {
		t.Fatalf("expected existing settings preserved on unpatch, got: %+v", cfgAfter)
	}
}

func TestLegacyExtensionJSAndLinuxWrapperEnvHardening(t *testing.T) {
	tmp := t.TempDir()
	extDir := filepath.Join(tmp, "extensions", "antigravity", "dist")
	if err := os.MkdirAll(extDir, 0o755); err != nil {
		t.Fatal(err)
	}
	extJs := filepath.Join(extDir, "extension.js")
	origExt := "\"use strict\";\nconst cp = require('child_process');\nconst u = \"https://daily-cloudcode-pa.googleapis.com\";\nfunction run() { return cp.spawn('language_server_windows_x64.exe', []); }\n"
	if err := os.WriteFile(extJs, []byte(origExt), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := patchLegacyExtensionJS(extJs); err != nil {
		t.Fatalf("patchLegacyExtensionJS failed: %v", err)
	}
	patchedRaw, err := os.ReadFile(extJs)
	if err != nil {
		t.Fatal(err)
	}
	patched := string(patchedRaw)
	if !strings.Contains(patched, "AGY_EXT_LS_ENV_START") || !strings.Contains(patched, "./agy_router_env.cjs") {
		t.Fatalf("expected spawn hook injected into legacy extension.js, got:\n%s", patched)
	}
	if _, err := os.Stat(filepath.Join(extDir, "agy_router_env.cjs")); err != nil {
		t.Fatalf("expected agy_router_env.cjs copied next to legacy extension.js: %v", err)
	}

	unpatchLegacyExtensionJS(extJs)
	restoredRaw, err := os.ReadFile(extJs)
	if err != nil {
		t.Fatal(err)
	}
	if string(restoredRaw) != origExt {
		t.Fatalf("expected unpatchLegacyExtensionJS to restore exact original extension.js\ngot:\n%s\nwant:\n%s", string(restoredRaw), origExt)
	}
	if _, err := os.Stat(filepath.Join(extDir, "agy_router_env.cjs")); !os.IsNotExist(err) {
		t.Fatalf("expected agy_router_env.cjs removed on unpatch")
	}

	if runtime.GOOS == "linux" {
		ideDir := filepath.Join(tmp, "linux-ide")
		binDir := filepath.Join(ideDir, "resources", "app", "extensions", "antigravity", "bin")
		if err := os.MkdirAll(binDir, 0o755); err != nil {
			t.Fatal(err)
		}
		elfStub := append([]byte{0x7f, 'E', 'L', 'F'}, []byte("stub-ls-binary")...)
		lsPath := filepath.Join(binDir, "language_server_linux_x64")
		if err := os.WriteFile(lsPath, elfStub, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := patchIdeLanguageServerWrapper(ideDir); err != nil {
			t.Fatalf("patchIdeLanguageServerWrapper failed: %v", err)
		}
		wrapperRaw, err := os.ReadFile(lsPath)
		if err != nil {
			t.Fatal(err)
		}
		wrapper := string(wrapperRaw)
		for _, want := range []string{
			`EFF_HOME="${REAL_HOME:-${HOME}}"`,
			`sleep 0.15`,
			`antigravity-enterprise-bridge|agy-enterprise-bridge-token`,
			`AGY_CLI_FORCE_FILE_TOKEN_STORAGE=1`,
			`AICODE_TELEMETRY_ENDPOINT_URL`,
			`BAICODE_REMOTE_AGENT_ENDPOINT_URL`,
			`GOOGLE_GEMINI_BASE_URL`,
			`local_ca_merged.pem`,
			`[[ -z "$_it" || "$_it" == "*" ]] && continue`,
		} {
			if !strings.Contains(wrapper, want) {
				t.Fatalf("Linux LS wrapper missing %q:\n%s", want, wrapper)
			}
		}
		if bashPath, err := exec.LookPath("bash"); err == nil {
			if out, synErr := exec.Command(bashPath, "-n", lsPath).CombinedOutput(); synErr != nil {
				t.Fatalf("generated Linux LS wrapper failed bash -n syntax check: %v\n%s", synErr, string(out))
			}
		}
	}
}

func TestAppAndRouterEnv3OSContractBehaviorViaNode(t *testing.T) {
	nodeBin, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed in test PATH")
	}

	tmp := t.TempDir()
	t.Setenv("REAL_HOME", filepath.Join(tmp, "home"))

	// Verify patched App languageServer.js passes node --check and carries 5000ms wait + full endpoints.
	appDir := filepath.Join(tmp, "app")
	srcDir := filepath.Join(tmp, "src-asar")
	dist := filepath.Join(srcDir, "dist")
	_ = os.MkdirAll(filepath.Join(dist, "ideInstall"), 0o755)
	_ = os.MkdirAll(filepath.Join(appDir, "resources"), 0o755)
	_ = os.WriteFile(filepath.Join(srcDir, "package.json"), []byte(`{"name":"antigravity","version":"2.43.0","main":"dist/main.js"}`), 0o644)
	_ = os.WriteFile(filepath.Join(dist, "main.js"), []byte("electron_1.app.whenReady().then(() => {});\n"), 0o644)
	_ = os.WriteFile(filepath.Join(dist, "preload.js"), []byte("const electron_1 = require('electron');\n"), 0o644)
	_ = os.WriteFile(filepath.Join(dist, "lsDefaults.js"), []byte("exports.LS_CLOUD_CODE_ENDPOINT = 'https://daily-cloudcode-pa.googleapis.com';\n"), 0o644)
	_ = os.WriteFile(filepath.Join(dist, "languageServer.js"), []byte("async function startLanguageServer(port, csrf, options = {}) {\n    const env = {};\n    env['ANTIGRAVITY_SERVER_CSRF_TOKEN'] = csrf;\n}\n"), 0o644)
	_ = os.WriteFile(filepath.Join(dist, "ipcHandlers.js"), []byte("function registerIpcHandlers() {}\n"), 0o644)
	_ = os.WriteFile(filepath.Join(dist, "ideInstall", "constants.js"), []byte("switch(process.platform) { case 'linux': return '/opt/antigravity'; }\n"), 0o644)
	_ = os.WriteFile(filepath.Join(dist, "utils.js"), []byte("async function setup(win, url) { await win.loadURL(url); }\n"), 0o644)
	asarPath := filepath.Join(appDir, "resources", "app.asar")
	if err := asarutil.Pack(asarPath, srcDir, map[string]bool{}); err != nil {
		t.Fatal(err)
	}
	if _, err := PatchApp(appDir, []string{"selector"}, true); err != nil {
		t.Fatalf("PatchApp([selector]) failed: %v", err)
	}
	lsJS, err := asarutil.ReadFile(asarPath, "dist/languageServer.js")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"ensureGoDaemonRunning(rp, 5000)",
		"CLOUD_CODE_URL",
		"AICODE_PREDICTION_ENDPOINT_URL",
		"AICODE_REMOTE_AGENT_ENDPOINT_URL",
		"AICODE_TELEMETRY_ENDPOINT_URL",
		"BAICODE_ENDPOINT_URL",
		"BAICODE_TELEMETRY_ENDPOINT_URL",
		"GOOGLE_GEMINI_BASE_URL",
		"local_ca_merged.pem",
		"s !== '*'",
	} {
		if !strings.Contains(string(lsJS), want) {
			t.Fatalf("patched dist/languageServer.js missing %q", want)
		}
	}
	lsCheckFile := filepath.Join(tmp, "check_ls.js")
	if err := os.WriteFile(lsCheckFile, lsJS, 0o644); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(nodeBin, "--check", lsCheckFile).CombinedOutput(); err != nil {
		t.Fatalf("patched languageServer.js failed node --check: %v\n%s", err, string(out))
	}

	// Execute real runtime tests against agy_router_env.js and agy_turbo_client.js for Linux, macOS, and Windows.
	repoRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	routerEnvPath := filepath.Join(repoRoot, "bin", "lib", "patch", "agy_router_env.js")
	turboClientPath := filepath.Join(repoRoot, "bin", "lib", "patch", "agy_turbo_client.js")
	script := `
const assert = require('assert');
const fs = require('fs');
const path = require('path');
const routerEnv = require(process.argv[1]);
const turboClient = require(process.argv[2]);
const tmp = process.argv[3];

const cfgDir = path.join(tmp, '.config', 'antigravity');
const accDir = path.join(cfgDir, 'accounts');
fs.mkdirSync(accDir, { recursive: true });
const caCert = path.join(cfgDir, 'local_ca.pem');
const caBundle = path.join(cfgDir, 'local_ca_bundle.pem');
const corpCA = path.join(tmp, 'corp_ca.pem');
fs.writeFileSync(caCert, '-----BEGIN CERTIFICATE-----\nLOCALCA\n-----END CERTIFICATE-----\n');
fs.writeFileSync(caBundle, '-----BEGIN CERTIFICATE-----\nSYSCA\n-----END CERTIFICATE-----\n');
fs.writeFileSync(corpCA, '-----BEGIN CERTIFICATE-----\nCORPCA\n-----END CERTIFICATE-----\n');
fs.writeFileSync(path.join(accDir, 'enterprise-user1-abcd.json'), JSON.stringify({ provider: 'enterprise_hub' }));

const target = routerEnv.resolveRouterTarget({ ANTIGRAVITY_ROUTER_PORT: '41999' });

// 1. Windows: NO_PROXY=* stripped, NEVER sets SSL_CERT_FILE, sets AGY_CA_CERT & merges custom corp CA, ignores HOME in favor of USERPROFILE.
const winOut = routerEnv.applyRouterEnv({
  NO_PROXY: '*',
  no_proxy: '*,intranet.example.org',
  ANTIGRAVITY_CONFIG_DIR: cfgDir,
  AGY_CA_CERT: corpCA,
  CLOUD_CODE_URL: 'https://daily-cloudcode-pa.googleapis.com',
}, target, fs, { platform: 'win32', baseProcessEnv: {} });
assert.strictEqual(winOut.HTTPS_PROXY, 'http://127.0.0.1:41999');
assert.strictEqual(winOut.NO_PROXY, '127.0.0.1,localhost,::1');
assert.strictEqual(winOut.no_proxy, 'intranet.example.org,127.0.0.1,localhost,::1');
assert.strictEqual(winOut.SSL_CERT_FILE, undefined);
const mergedPath = path.join(cfgDir, 'local_ca_merged.pem');
assert.strictEqual(winOut.AGY_CA_CERT, mergedPath);
assert.strictEqual(winOut.AGY_LLM_GATEWAY_CA_CERT, mergedPath);
assert.strictEqual(winOut.NODE_EXTRA_CA_CERTS, mergedPath);
const mergedRaw = fs.readFileSync(mergedPath, 'utf8');
assert.ok(mergedRaw.includes('CORPCA') && mergedRaw.includes('LOCALCA'));
for (const k of ['AICODE_ENDPOINT_URL','AICODE_PREDICTION_ENDPOINT_URL','AICODE_MANAGEMENT_ENDPOINT_URL','AICODE_REMOTE_AGENT_ENDPOINT_URL','AICODE_TELEMETRY_ENDPOINT_URL','BAICODE_ENDPOINT_URL','BAICODE_PREDICTION_ENDPOINT_URL','BAICODE_MANAGEMENT_ENDPOINT_URL','BAICODE_REMOTE_AGENT_ENDPOINT_URL','BAICODE_TELEMETRY_ENDPOINT_URL']) {
  assert.strictEqual(winOut[k], 'https://localhost:41999', 'missing ' + k);
}
assert.strictEqual(winOut.CLOUD_CODE_URL, 'http://127.0.0.1:41999');
assert.strictEqual(winOut.GOOGLE_GEMINI_BASE_URL, 'http://127.0.0.1:41999/gemini-native');

// Windows readConfiguredProxyUrl MUST ignore HOME and use USERPROFILE.
const winWrongHome = path.join(tmp, 'msys-home');
const winUserProfile = path.join(tmp, 'win-profile');
fs.mkdirSync(path.join(winWrongHome, '.config', 'antigravity'), { recursive: true });
fs.mkdirSync(path.join(winUserProfile, '.config', 'antigravity'), { recursive: true });
fs.writeFileSync(path.join(winWrongHome, '.config', 'antigravity', 'proxy.json'), JSON.stringify({ enabled: true, mode: 'http', url: 'http://wrong.example.org:8080' }));
fs.writeFileSync(path.join(winUserProfile, '.config', 'antigravity', 'proxy.json'), JSON.stringify({ enabled: true, mode: 'http', url: 'http://right.example.org:8080' }));
const gotProxy = routerEnv.readConfiguredProxyUrl({ HOME: winWrongHome, USERPROFILE: winUserProfile }, fs, { platform: 'win32', baseProcessEnv: {} });
assert.strictEqual(gotProxy, 'http://right.example.org:8080');

// Windows LOCALAPPDATA\antigravity-turbo binary discovery.
const winLocalApp = path.join(tmp, 'LocalAppData');
const winTurboDir = path.join(winLocalApp, 'antigravity-turbo');
fs.mkdirSync(winTurboDir, { recursive: true });
const winDaemonExe = path.join(winTurboDir, 'antigravity-daemon.exe');
const winTurboExe = path.join(winTurboDir, 'antigravity-turbo.exe');
fs.writeFileSync(winDaemonExe, 'daemon');
fs.writeFileSync(winTurboExe, 'turbo');
assert.strictEqual(turboClient.resolveDaemonBinary('win32', { LOCALAPPDATA: winLocalApp }, fs), winDaemonExe);
assert.strictEqual(turboClient.resolveTurboBinary('win32', { LOCALAPPDATA: winLocalApp }, fs), winTurboExe);

// 2. macOS: deletes default SSL_CERT_FILE=/etc/ssl/cert.pem, overwrites default NODE_EXTRA_CA_CERTS, preserves custom SSL_CERT_FILE.
const macOut = routerEnv.applyRouterEnv({
  ANTIGRAVITY_CONFIG_DIR: cfgDir,
  SSL_CERT_FILE: '/etc/ssl/cert.pem',
  NODE_EXTRA_CA_CERTS: '/etc/ssl/cert.pem',
  NO_PROXY: '*',
}, target, fs, { platform: 'darwin', baseProcessEnv: {} });
assert.strictEqual('SSL_CERT_FILE' in macOut, false);
assert.strictEqual(macOut.AGY_CA_CERT, caCert);
assert.strictEqual(macOut.NODE_EXTRA_CA_CERTS, caCert);
assert.strictEqual(macOut.NO_PROXY, '127.0.0.1,localhost,::1');

const macCustom = routerEnv.applyRouterEnv({
  ANTIGRAVITY_CONFIG_DIR: cfgDir,
  SSL_CERT_FILE: corpCA,
}, target, fs, { platform: 'darwin', baseProcessEnv: {} });
assert.strictEqual(macCustom.SSL_CERT_FILE, corpCA);

// 3. Linux: overwrites default /etc/ssl/certs/ca-certificates.crt with local_ca_bundle.pem, preserves custom SSL_CERT_FILE.
const linOut = routerEnv.applyRouterEnv({
  ANTIGRAVITY_CONFIG_DIR: cfgDir,
  SSL_CERT_FILE: '/etc/ssl/certs/ca-certificates.crt',
  NODE_EXTRA_CA_CERTS: '/etc/ssl/certs/ca-certificates.crt',
  NO_PROXY: '*',
}, target, fs, { platform: 'linux', baseProcessEnv: {} });
assert.strictEqual(linOut.SSL_CERT_FILE, caBundle);
assert.strictEqual(linOut.AGY_CA_CERT, caCert);
assert.strictEqual(linOut.NODE_EXTRA_CA_CERTS, caCert);
assert.strictEqual(linOut.NO_PROXY, '127.0.0.1,localhost,::1');

const linCustom = routerEnv.applyRouterEnv({
  ANTIGRAVITY_CONFIG_DIR: cfgDir,
  SSL_CERT_FILE: corpCA,
}, target, fs, { platform: 'linux', baseProcessEnv: {} });
assert.strictEqual(linCustom.SSL_CERT_FILE, corpCA);
`
	cmd := exec.Command(nodeBin, "-e", script, routerEnvPath, turboClientPath, tmp)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("Node 3-OS router env contract test failed: %v\n%s", err, string(out))
	}
}
