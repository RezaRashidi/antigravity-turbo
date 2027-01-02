package serverctl

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/RezaRashidi/antigravity-suite-manager/internal/accounts"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/paths"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/safefs"
)

// SupervisorOptions configures headless Server Mode process supervision.
type SupervisorOptions struct {
	AppDir          string
	RouterPort      int
	ElectronBrowser bool
}

// SuperviseHeadlessApp keeps the Antigravity Language Server running on default router port 41999.
func SuperviseHeadlessApp(ctx context.Context, appDir string) {
	SuperviseHeadlessAppWithOptions(ctx, SupervisorOptions{AppDir: appDir, RouterPort: 41999})
}

// SuperviseHeadlessAppWithPort prefers running standalone language_server directly (no Electron/Xvfb CPU overhead),
// falling back to headless Antigravity App when the standalone LS binary is absent or electronBrowser is enabled.
func SuperviseHeadlessAppWithPort(ctx context.Context, appDir string, routerPort int) {
	SuperviseHeadlessAppWithOptions(ctx, SupervisorOptions{AppDir: appDir, RouterPort: routerPort})
}

func readSavedElectronBrowserFlag() bool {
	raw, err := os.ReadFile(filepath.Join(paths.ConfigDir(), "shares.json"))
	if err != nil {
		return false
	}
	var doc struct {
		Server struct {
			ElectronBrowser bool `json:"electronBrowser"`
		} `json:"server"`
	}
	if json.Unmarshal(raw, &doc) == nil {
		return doc.Server.ElectronBrowser
	}
	return false
}

// SuperviseHeadlessAppWithOptions supervises either standalone language_server (lean default) or the
// full Electron Antigravity App under Xvfb when ElectronBrowser is enabled for live WCV streaming.
func SuperviseHeadlessAppWithOptions(ctx context.Context, opts SupervisorOptions) {
	if os.Getenv("ANTIGRAVITY_TEST") == "1" {
		return
	}
	routerPort := opts.RouterPort
	if routerPort <= 0 {
		routerPort = 41999
	}
	appDir := opts.AppDir
	EnsureNeedrestartIgnored()
	backoff := 3 * time.Second
	for {
		select {
		case <-ctx.Done():
			return
		default:
		}
		if _, hasLS := paths.DiscoverLSRuntime(); hasLS {
			backoff = 3 * time.Second
			select {
			case <-ctx.Done():
				return
			case <-time.After(5 * time.Second):
				continue
			}
		}
		appInfo := paths.DetectApp(appDir)
		lsExe := resolveAppLSBinary(appInfo.Dir)
		if lsExe == "" && (!appInfo.Installed || strings.TrimSpace(appInfo.Executable) == "") {
			select {
			case <-ctx.Done():
				return
			case <-time.After(15 * time.Second):
				continue
			}
		}
		waitForRouterReady(ctx, routerPort, 8*time.Second)
		accounts.EnsureHeadlessNativeTokenMirror()
		_, _ = accounts.EnsureSmartOnboardingBridge()
		useElectron := (opts.ElectronBrowser || readSavedElectronBrowserFlag()) && appInfo.Installed && strings.TrimSpace(appInfo.Executable) != ""
		var bin string
		var args []string
		label := "Antigravity App"
		if useElectron {
			bin, args = buildHeadlessAppCommand(appInfo.Executable)
			label = "Antigravity Electron App (Xvfb/WCV browser mode)"
		} else if lsExe != "" {
			bin, args = buildStandaloneLSCommand(lsExe, appInfo.Version, routerPort, randomCSRFToken())
			label = "standalone language_server"
		} else {
			bin, args = buildHeadlessAppCommand(appInfo.Executable)
		}
		cmd := exec.Command(bin, args...)
		prepareSupervisorCmd(cmd)
		if accounts.IsEnterpriseBridgeTokenActive() || accounts.HasEnterpriseAccountConfigured() {
			cmd.Env = appendEnterpriseBridgeEnv(os.Environ(), routerPort)
		} else {
			cmd.Env = appendHeadlessFileStorageEnv(os.Environ())
		}
		if useElectron {
			cmd.Env = append(cmd.Env,
				"ANTIGRAVITY_SERVER_BROWSER_BRIDGE=1",
				"ANTIGRAVITY_SHARED_BROWSER_SESSION=1",
				fmt.Sprintf("ANTIGRAVITY_ROUTER_PORT=%d", routerPort),
			)
		}
		cmd.Stdout = os.Stderr
		cmd.Stderr = os.Stderr
		if err := cmd.Start(); err != nil {
			fmt.Fprintf(os.Stderr, "server-supervisor: failed to launch %s (%v)\n", label, err)
		} else {
			fmt.Fprintf(os.Stderr, "server-supervisor: started %s (%s)\n", label, bin)
			waitDone := make(chan error, 1)
			go func() {
				waitDone <- cmd.Wait()
			}()
			var waitErr error
			select {
			case waitErr = <-waitDone:
			case <-ctx.Done():
				stopSupervisorCmd(cmd)
				waitErr = <-waitDone
			}
			if ctx.Err() != nil {
				return
			}
			fmt.Fprintf(os.Stderr, "server-supervisor: %s exited (%v); restarting in %s\n", label, waitErr, backoff)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		if backoff < 30*time.Second {
			backoff *= 2
		}
	}
}

func resolveAppLSBinary(appDir string) string {
	dir := strings.TrimSpace(appDir)
	if dir == "" {
		return ""
	}
	for _, rel := range []string{
		"resources/bin/language_server",
		"resources/bin/language_server.exe",
		"Contents/Resources/bin/language_server",
	} {
		cand := filepath.Join(dir, filepath.FromSlash(rel))
		if fi, err := os.Stat(cand); err == nil && !fi.IsDir() {
			return cand
		}
	}
	return ""
}

func randomCSRFToken() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("agy-%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(b[:])
}

func buildStandaloneLSCommand(lsExe, appVersion string, routerPort int, csrfToken string) (string, []string) {
	if routerPort <= 0 {
		routerPort = 41999
	}
	args := []string{
		"--standalone",
		"--override_ide_name", "antigravity",
		"--subclient_type", "hub",
	}
	if v := strings.TrimSpace(appVersion); v != "" {
		args = append(args, "--override_ide_version", v)
	}
	args = append(args,
		"--override_user_agent_name", "antigravity",
		"--https_server_port", "0",
		"--http_server_port", "0",
	)
	// language_server only writes daemon/hub_<port>.json (needed by DiscoverLSRuntime) when --csrf_token is set.
	if tok := strings.TrimSpace(csrfToken); tok != "" {
		args = append(args, "--csrf_token", tok)
	}
	args = append(args,
		"--app_data_dir", "antigravity",
		"--api_server_url", "https://generativelanguage.googleapis.com",
		"--cloud_code_endpoint", fmt.Sprintf("http://127.0.0.1:%d", routerPort),
		"--enable_sidecars",
	)
	return lsExe, args
}

func buildHeadlessAppCommand(appExe string) (string, []string) {
	appArgs := []string{"--password-store=basic"}
	if runtime.GOOS == "linux" {
		hasDisplay := strings.TrimSpace(os.Getenv("DISPLAY")) != "" || strings.TrimSpace(os.Getenv("WAYLAND_DISPLAY")) != ""
		if !hasDisplay {
			if xvfb, err := exec.LookPath("xvfb-run"); err == nil {
				args := []string{
					"-a", "-s", "-screen 0 1280x720x24", "--",
					appExe,
					"--no-sandbox",
					"--disable-gpu",
					"--disable-gpu-compositing",
					"--disable-software-rasterizer",
					"--disable-smooth-scrolling",
					"--disable-dev-shm-usage",
					"--password-store=basic",
				}
				return xvfb, args
			}
			appArgs = append(appArgs,
				"--ozone-platform=headless",
				"--no-sandbox",
				"--disable-gpu",
				"--disable-gpu-compositing",
				"--disable-software-rasterizer",
				"--disable-dev-shm-usage",
			)
		}
	}
	return appExe, appArgs
}

func isDefaultSystemCABundle(p string) bool {
	s := strings.TrimSpace(p)
	if s == "" {
		return true
	}
	switch s {
	case "/etc/ssl/cert.pem", "/etc/ssl/certs/ca-certificates.crt", "/etc/ssl/ca-bundle.pem":
		return true
	}
	return strings.HasPrefix(s, "/etc/pki/")
}

func sanitizeEnterpriseNoProxy(raw string) string {
	var parts []string
	seen := map[string]bool{}
	for _, seg := range strings.Split(raw, ",") {
		item := strings.TrimSpace(seg)
		if item == "" || item == "*" {
			continue
		}
		low := strings.ToLower(item)
		if !seen[low] {
			seen[low] = true
			parts = append(parts, item)
		}
	}
	for _, h := range []string{"127.0.0.1", "localhost", "::1"} {
		if !seen[h] {
			seen[h] = true
			parts = append(parts, h)
		}
	}
	return strings.Join(parts, ",")
}

func shouldOverrideEndpointEnv(val string) bool {
	s := strings.TrimSpace(val)
	return s == "" || strings.Contains(strings.ToLower(s), ".googleapis.com")
}

func mergeCustomAndLocalCA(cfgDir, customPath, localCAPath string) string {
	cur := strings.TrimSpace(customPath)
	mergedPath := filepath.Join(cfgDir, "local_ca_merged.pem")
	if cur == "" || cur == localCAPath || cur == mergedPath || isDefaultSystemCABundle(cur) {
		return localCAPath
	}
	customRaw, err1 := os.ReadFile(cur)
	localRaw, err2 := os.ReadFile(localCAPath)
	if err1 != nil || err2 != nil {
		return localCAPath
	}
	a := strings.TrimSpace(string(customRaw))
	b := strings.TrimSpace(string(localRaw))
	content := a + "\n"
	if !strings.Contains(a, b) {
		content += b + "\n"
	}
	if safefs.WriteFileAtomic(mergedPath, []byte(content), 0o644) == nil {
		return mergedPath
	}
	return localCAPath
}

var supervisorEndpointKeys = []string{
	"CLOUD_CODE_URL",
	"AICODE_ENDPOINT_URL",
	"AICODE_PREDICTION_ENDPOINT_URL",
	"AICODE_MANAGEMENT_ENDPOINT_URL",
	"AICODE_REMOTE_AGENT_ENDPOINT_URL",
	"AICODE_TELEMETRY_ENDPOINT_URL",
	"BAICODE_ENDPOINT_URL",
	"BAICODE_PREDICTION_ENDPOINT_URL",
	"BAICODE_MANAGEMENT_ENDPOINT_URL",
	"BAICODE_REMOTE_AGENT_ENDPOINT_URL",
	"BAICODE_TELEMETRY_ENDPOINT_URL",
	"GOOGLE_GEMINI_BASE_URL",
}

func appendEnterpriseBridgeEnv(baseEnv []string, routerPort int) []string {
	return appendEnterpriseBridgeEnvForOS(baseEnv, routerPort, runtime.GOOS)
}

func appendEnterpriseBridgeEnvForOS(baseEnv []string, routerPort int, goos string) []string {
	epKeySet := make(map[string]bool, len(supervisorEndpointKeys))
	for _, k := range supervisorEndpointKeys {
		epKeySet[k] = true
	}

	out := make([]string, 0, len(baseEnv)+24)
	existingEp := map[string]string{}
	var prevHTTPS, prevNoProxy, prevAgyCA, prevSSLCert, prevNodeExtraCA string
	for _, kv := range baseEnv {
		k, v, hasEq := strings.Cut(kv, "=")
		if !hasEq {
			out = append(out, kv)
			continue
		}
		switch k {
		case "HTTPS_PROXY":
			prevHTTPS = v
			continue
		case "https_proxy":
			if prevHTTPS == "" {
				prevHTTPS = v
			}
			continue
		case "NO_PROXY":
			prevNoProxy = v
			continue
		case "no_proxy":
			if prevNoProxy == "" {
				prevNoProxy = v
			}
			continue
		case "AGY_CLI_FORCE_FILE_TOKEN_STORAGE", "AGY_LLM_GATEWAY_CA_CERT":
			continue
		case "AGY_CA_CERT":
			prevAgyCA = v
			continue
		case "SSL_CERT_FILE":
			prevSSLCert = v
			continue
		case "NODE_EXTRA_CA_CERTS":
			prevNodeExtraCA = v
			continue
		}
		if epKeySet[k] {
			existingEp[k] = v
			continue
		}
		out = append(out, kv)
	}
	ep := fmt.Sprintf("http://127.0.0.1:%d", routerPort)
	tlsEp := fmt.Sprintf("https://localhost:%d", routerPort)
	if prevHTTPS != "" && !strings.Contains(prevHTTPS, ep) {
		out = append(out, "ANTIGRAVITY_UPSTREAM_PROXY="+prevHTTPS)
	}
	cleanNP := sanitizeEnterpriseNoProxy(prevNoProxy)
	out = append(out,
		"AGY_CLI_FORCE_FILE_TOKEN_STORAGE=1",
		"HTTPS_PROXY="+ep,
		"https_proxy="+ep,
		"NO_PROXY="+cleanNP,
		"no_proxy="+cleanNP,
	)
	for _, k := range supervisorEndpointKeys {
		target := tlsEp
		if k == "CLOUD_CODE_URL" {
			target = ep
		} else if k == "GOOGLE_GEMINI_BASE_URL" {
			target = ep + "/gemini-native"
		}
		if cur := existingEp[k]; !shouldOverrideEndpointEnv(cur) {
			out = append(out, k+"="+cur)
		} else {
			out = append(out, k+"="+target)
		}
	}
	return appendSupervisorCATrustEnv(out, paths.ConfigDir(), goos, prevAgyCA, prevSSLCert, prevNodeExtraCA)
}

func appendSupervisorCATrustEnv(out []string, cfgDir, goos, prevAgyCA, prevSSLCert, prevNodeExtraCA string) []string {
	caBundle := filepath.Join(cfgDir, "local_ca_bundle.pem")
	caCert := filepath.Join(cfgDir, "local_ca.pem")
	if _, err := os.Stat(caCert); err != nil {
		for _, pair := range [][2]string{{"AGY_CA_CERT", prevAgyCA}, {"SSL_CERT_FILE", prevSSLCert}, {"NODE_EXTRA_CA_CERTS", prevNodeExtraCA}} {
			if pair[1] != "" {
				out = append(out, pair[0]+"="+pair[1])
			}
		}
		return out
	}
	effCA := mergeCustomAndLocalCA(cfgDir, prevAgyCA, caCert)
	out = append(out, "AGY_CA_CERT="+effCA, "AGY_LLM_GATEWAY_CA_CERT="+effCA)
	switch goos {
	case "windows":
		if prevSSLCert != "" {
			out = append(out, "SSL_CERT_FILE="+prevSSLCert)
		}
		if isDefaultSystemCABundle(prevNodeExtraCA) {
			prevNodeExtraCA = effCA
		}
		out = append(out, "NODE_EXTRA_CA_CERTS="+prevNodeExtraCA)
	case "darwin":
		if s := strings.TrimSpace(prevSSLCert); s != "" && s != "/etc/ssl/cert.pem" {
			out = append(out, "SSL_CERT_FILE="+prevSSLCert)
		}
		if s := strings.TrimSpace(prevNodeExtraCA); s == "" || s == "/etc/ssl/cert.pem" {
			prevNodeExtraCA = effCA
		}
		out = append(out, "NODE_EXTRA_CA_CERTS="+prevNodeExtraCA)
	default:
		if isDefaultSystemCABundle(prevSSLCert) {
			if _, bErr := os.Stat(caBundle); bErr == nil {
				out = append(out, "SSL_CERT_FILE="+caBundle)
			}
		} else {
			out = append(out, "SSL_CERT_FILE="+prevSSLCert)
		}
		if isDefaultSystemCABundle(prevNodeExtraCA) {
			prevNodeExtraCA = effCA
		}
		out = append(out, "NODE_EXTRA_CA_CERTS="+prevNodeExtraCA)
	}
	return out
}

func appendHeadlessFileStorageEnv(baseEnv []string) []string {
	out := make([]string, 0, len(baseEnv)+1)
	for _, kv := range baseEnv {
		if strings.HasPrefix(kv, "AGY_CLI_FORCE_FILE_TOKEN_STORAGE=") {
			continue
		}
		out = append(out, kv)
	}
	return append(out, "AGY_CLI_FORCE_FILE_TOKEN_STORAGE=1")
}

func waitForRouterReady(ctx context.Context, routerPort int, maxWait time.Duration) {
	deadline := time.Now().Add(maxWait)
	cli := &http.Client{Timeout: 800 * time.Millisecond}
	healthURL := fmt.Sprintf("http://127.0.0.1:%d/health", routerPort)
	for time.Now().Before(deadline) {
		if ctx.Err() != nil {
			return
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, healthURL, nil)
		if err == nil {
			if resp, rErr := cli.Do(req); rErr == nil {
				var body struct {
					Status string `json:"status"`
					Ready  *bool  `json:"ready"`
				}
				_ = json.NewDecoder(resp.Body).Decode(&body)
				_ = resp.Body.Close()
				if resp.StatusCode == http.StatusOK && (body.Ready == nil || *body.Ready) {
					return
				}
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(150 * time.Millisecond):
		}
	}
}
