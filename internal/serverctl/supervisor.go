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
		if accounts.IsEnterpriseBridgeTokenActive() {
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

func appendEnterpriseBridgeEnv(baseEnv []string, routerPort int) []string {
	out := make([]string, 0, len(baseEnv)+8)
	var prevHTTPS string
	for _, kv := range baseEnv {
		if strings.HasPrefix(kv, "HTTPS_PROXY=") {
			prevHTTPS = strings.TrimPrefix(kv, "HTTPS_PROXY=")
			continue
		}
		if strings.HasPrefix(kv, "https_proxy=") {
			if prevHTTPS == "" {
				prevHTTPS = strings.TrimPrefix(kv, "https_proxy=")
			}
			continue
		}
		if strings.HasPrefix(kv, "AGY_CLI_FORCE_FILE_TOKEN_STORAGE=") ||
			strings.HasPrefix(kv, "NO_PROXY=") || strings.HasPrefix(kv, "no_proxy=") {
			continue
		}
		out = append(out, kv)
	}
	ep := fmt.Sprintf("http://127.0.0.1:%d", routerPort)
	if prevHTTPS != "" && !strings.Contains(prevHTTPS, ep) {
		out = append(out, "ANTIGRAVITY_UPSTREAM_PROXY="+prevHTTPS)
	}
	out = append(out,
		"AGY_CLI_FORCE_FILE_TOKEN_STORAGE=1",
		"HTTPS_PROXY="+ep,
		"https_proxy="+ep,
		"NO_PROXY=127.0.0.1,localhost,::1",
		"no_proxy=127.0.0.1,localhost,::1",
	)
	cfgDir := paths.ConfigDir()
	caBundle := filepath.Join(cfgDir, "local_ca_bundle.pem")
	caCert := filepath.Join(cfgDir, "local_ca.pem")
	if _, err := os.Stat(caBundle); err == nil {
		out = append(out, "SSL_CERT_FILE="+caBundle)
	}
	if _, err := os.Stat(caCert); err == nil {
		out = append(out, "NODE_EXTRA_CA_CERTS="+caCert)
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
