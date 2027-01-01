package sharegw

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strings"
	"testing"
)

func TestBuildSuiteAssetTagsAndGuestHTML_MobileViewportAndTelemetry(t *testing.T) {
	srvInjection := buildGuestHTMLInjection(nil, true, true, "")
	for _, want := range []string{
		mobileViewportMetaTag,
		`/_suite/mobile.css`,
		`/_suite/server_shell.js?v=`,
		`apple-mobile-web-app-status-bar-style" content="default"`,
		`name="theme-color" id="agy-theme-color" content="#ffffff"`,
		`document.documentElement.style.colorScheme=t`,
		`AudioWorkletNode`,
	} {
		if !strings.Contains(srvInjection, want) {
			t.Fatalf("server HTML injection missing %q", want)
		}
	}
	if len(srvInjection) > 12*1024 {
		t.Fatalf("expected lean Server Mode HTML injection (<12KB) after extracting server_shell.js, got %d bytes", len(srvInjection))
	}

	fullInjection := buildGuestHTMLInjection(&ShareEntry{Scope: "full"}, false, true, "")
	for _, want := range []string{mobileViewportMetaTag, `/_suite/mobile.css`, `AudioWorkletNode`} {
		if !strings.Contains(fullInjection, want) {
			t.Fatalf("full share injection missing %q", want)
		}
	}

	guestInjection := buildGuestHTMLInjection(&ShareEntry{Scope: "chat", CascadeID: "11111111-2222-3333-4444-555555555555", Mode: "readonly"}, false, true, "")
	for _, want := range []string{
		mobileViewportMetaTag,
		`/_suite/mobile.css`,
		`#antigravity-account-pill`,
		`safe-area-inset-top`,
	} {
		if !strings.Contains(guestInjection, want) {
			t.Fatalf("guest chat injection missing %q", want)
		}
	}

	var loginBuf bytes.Buffer
	err := loginPageTmpl.Execute(&loginBuf, map[string]any{
		"Title": "Sign In", "Heading": "Sign In", "ServerMode": true,
	})
	if err != nil {
		t.Fatalf("login template execute: %v", err)
	}
	loginHTML := loginBuf.String()
	for _, want := range []string{
		`viewport-fit=cover`,
		`interactive-widget=resizes-content`,
		`min-height:100dvh`,
		`font-size:16px`,
	} {
		if !strings.Contains(loginHTML, want) {
			t.Fatalf("login page missing mobile rule %q", want)
		}
	}
}

func TestServeSuiteAsset_MobileCSS_QRShareJS_Telemetry_AndPublicPWAIcons(t *testing.T) {
	s := NewServer(Config{Enabled: true, Username: "admin", PasswordHash: "$2a$10$dummyhashdummyhashdummyhashdummyhashdummyhashdu", Port: 43001})

	// 1. /_suite/mobile.css allowed even in single-chat guest session
	recCSS := httptest.NewRecorder()
	reqCSS := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:42999/_suite/mobile.css", nil)
	if !s.ServeSuiteAsset(recCSS, reqCSS, ShareEntry{Scope: "chat"}, false) {
		t.Fatal("expected ServeSuiteAsset to handle /_suite/mobile.css in chat scope")
	}
	if recCSS.Code != http.StatusOK || !strings.Contains(recCSS.Body.String(), "100dvh") {
		t.Fatalf("unexpected mobile.css response: code=%d len=%d", recCSS.Code, recCSS.Body.Len())
	}

	// 2. /_suite/experiments.js mounts real telemetry bundle (regression for missing 01_core.js filename bug)
	recExp := httptest.NewRecorder()
	reqExp := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:43001/_suite/experiments.js", nil)
	if !s.ServeSuiteAsset(recExp, reqExp, ShareEntry{Scope: "full"}, true) {
		t.Fatal("expected ServeSuiteAsset to handle /_suite/experiments.js")
	}
	if !strings.Contains(recExp.Body.String(), "openUsageDashboardModal") || !strings.Contains(recExp.Body.String(), "suite-speed-telemetry-pill") {
		t.Fatalf("experiments.js missing mounted telemetry parts (01_daily_svg_chart / 02_usage_dashboard_modal / 03_speed_telemetry)")
	}

	// 3. /_suite/multi_account.js includes offline SVG QR generator from 00_qr_svg.js
	recMA := httptest.NewRecorder()
	reqMA := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:43001/_suite/multi_account.js", nil)
	if !s.ServeSuiteAsset(recMA, reqMA, ShareEntry{Scope: "full"}, true) {
		t.Fatal("expected ServeSuiteAsset to handle /_suite/multi_account.js")
	}
	if !strings.Contains(recMA.Body.String(), "__AntigravityQrSvg") {
		t.Fatal("multi_account.js missing 00_qr_svg.js QR code module")
	}

	// 4. Server Mode PWA icons reachable without session cookie (iOS Home Screen fetch)
	for _, iconPath := range []string{"/_suite/icon-192.png", "/_suite/icon-512.png"} {
		recIcon := httptest.NewRecorder()
		reqIcon := httptest.NewRequest(http.MethodGet, "http://192.168.1.42:43001"+iconPath, nil)
		s.serveGatewayHTTP(recIcon, reqIcon, "server")
		if recIcon.Code != http.StatusOK {
			t.Fatalf("expected 200 OK for unauth PWA %s, got %d", iconPath, recIcon.Code)
		}
		if ct := recIcon.Header().Get("Content-Type"); !strings.Contains(ct, "image/png") {
			t.Fatalf("expected image/png for %s, got %q", iconPath, ct)
		}
		if body := recIcon.Body.Bytes(); len(body) < 8 || string(body[:4]) != "\x89PNG" {
			t.Fatalf("expected valid PNG signature for %s", iconPath)
		}
	}
}

func TestMobileHeaderHub_TwoRowComposer_ImmutableCaching_AndSWStaticCache(t *testing.T) {
	s := NewServer(Config{Enabled: true, Username: "admin", PasswordHash: "$2a$10$dummyhashdummyhashdummyhashdummyhashdummyhashdu", Port: 43001})

	// 1. Mobile CSS includes topbar declutter, 2-row composer footer, and hub bottom sheet
	recCSS := httptest.NewRecorder()
	reqCSS := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:43001/_suite/mobile.css?v=test1234", nil)
	if !s.ServeSuiteAsset(recCSS, reqCSS, ShareEntry{Scope: "full"}, true) {
		t.Fatal("expected ServeSuiteAsset to serve /_suite/mobile.css?v=test1234")
	}
	if cc := recCSS.Header().Get("Cache-Control"); !strings.Contains(cc, "immutable") {
		t.Fatalf("expected immutable Cache-Control for versioned mobile.css, got %q", cc)
	}
	cssTxt := recCSS.Body.String()
	for _, want := range []string{
		"#suite-share-topbar-wrapper",
		"#agy-notif-topbar-wrapper",
		"#agy-mobile-composer-strip",
		".agy-composer-footer",
		"#antigravity-account-pill",
		"#suite-speed-telemetry-pill",
		"#agy-mobile-hub-sheet",
	} {
		if !strings.Contains(cssTxt, want) {
			t.Fatalf("mobile_server.css missing %q", want)
		}
	}

	// Unversioned /_suite/* requests keep no-cache for safe revalidation
	recUnver := httptest.NewRecorder()
	reqUnver := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:43001/_suite/mobile.css", nil)
	s.ServeSuiteAsset(recUnver, reqUnver, ShareEntry{Scope: "full"}, true)
	if cc := recUnver.Header().Get("Cache-Control"); cc != "no-cache" {
		t.Fatalf("expected no-cache for unversioned mobile.css, got %q", cc)
	}

	// Versioned PNG icons get immutable cache
	recIcon := httptest.NewRecorder()
	reqIcon := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:43001/_suite/icon-192.png?v=abc123", nil)
	s.ServeSuiteAsset(recIcon, reqIcon, ShareEntry{Scope: "full"}, true)
	if cc := recIcon.Header().Get("Cache-Control"); !strings.Contains(cc, "immutable") {
		t.Fatalf("expected immutable Cache-Control for versioned icon, got %q", cc)
	}

	// 2. HTML head injects decoupled main.js preload (fetchpriority=high) & Server Mode lazy-loads auto_updater.js via Mobile Hub JS
	san := sanitizeHTMLHeadForBrowser(`<html><head><title>Test</title><script src="/main.js?v=99440909"></script></head><body></body></html>`, nil)
	wantMain := `/main.js?v=99440909-` + mainJSSuiteVersion()
	if !strings.Contains(san, `src="`+wantMain+`"`) || !strings.Contains(san, `rel="preload" as="script" fetchpriority="high" href="`+wantMain+`"`) {
		t.Fatalf("expected decoupled main.js src & high-priority preload %q in sanitized HTML, got: %s", wantMain, san)
	}
	srvInj := buildGuestHTMLInjectionWithOpts(nil, true, true, "", false)
	for _, want := range []string{
		`/_suite/server_shell.js?v=`,
		`name="theme-color" id="agy-theme-color" content="#ffffff"`,
	} {
		if !strings.Contains(srvInj, want) {
			t.Fatalf("server HTML injection missing %q", want)
		}
	}
	if strings.Contains(srvInj, `media="(prefers-color-scheme: dark)"`) {
		t.Fatalf("server HTML injection must not emit media-conditioned dark theme-color tags that stick on Android PWA")
	}
	if !strings.Contains(buildManifestJSON(), `"theme_color": "#ffffff"`) {
		t.Fatalf("manifest.webmanifest missing light theme_color")
	}
	if strings.Contains(srvInj, `rel="preload" as="font"`) {
		t.Fatalf("expected font preload removed so main.js gets full mobile boot bandwidth")
	}
	if strings.Contains(srvInj, `/_suite/browser_panel.js`) {
		t.Fatalf("expected /_suite/browser_panel.js skipped when ElectronBrowser/WCV is inactive")
	}
	srvWithBrowser := buildGuestHTMLInjectionWithOpts(nil, true, true, "", true)
	if !strings.Contains(srvWithBrowser, `/_suite/browser_panel.js`) {
		t.Fatalf("expected /_suite/browser_panel.js included when ElectronBrowser/WCV is active")
	}
	if strings.Contains(srvInj, `<script defer src="/_suite/auto_updater.js`) {
		t.Fatalf("expected /_suite/auto_updater.js to be lazy-loaded rather than eagerly deferred")
	}

	// /_suite/server_shell.js serves combined mobile shell + push + hub JS (immutable + 403 for guests)
	recShell := httptest.NewRecorder()
	reqShell := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:43001/_suite/server_shell.js?v=test123", nil)
	if !s.ServeSuiteAsset(recShell, reqShell, ShareEntry{Scope: "full"}, true) || recShell.Code != http.StatusOK {
		t.Fatalf("expected 200 for /_suite/server_shell.js, got code=%d", recShell.Code)
	}
	if cc := recShell.Header().Get("Cache-Control"); !strings.Contains(cc, "immutable") {
		t.Fatalf("expected immutable Cache-Control on versioned server_shell.js, got %q", cc)
	}
	shellJS := recShell.Body.String()
	for _, want := range []string{
		`__agyOpenMobileHubSheet`,
		`__agyEnsureTurboLoaded`,
		`__agyNotifController`,
		`/_suite/auto_updater.js?v=`,
		`agy-shell-update-pill`,
		`agy-mobile-reconn-pill`,
		`agy-clear-shell-cache`,
		`silentWakeProbe`,
		`syncPwaThemeColor`,
		`parseCssColorRGB`,
		`applyThemeColorMeta`,
		`data-agy-theme`,
		`lsRestarted`,
		`agy_shell_dismissed_ver`,
		`agy-pill-dark`,
		`isUserActivelyBusy`,
		`agy_push_sub_ts`,
		`agy_push_vapid_tag`,
		`agy_pwa_theme`,
		`__antigravityMountScrollFix`,
	} {
		if !strings.Contains(shellJS, want) {
			t.Fatalf("server_shell.js missing %q", want)
		}
	}
	recGuestShell := httptest.NewRecorder()
	s.ServeSuiteAsset(recGuestShell, httptest.NewRequest(http.MethodGet, "http://127.0.0.1:43001/_suite/server_shell.js", nil), ShareEntry{Scope: "chat"}, false)
	if recGuestShell.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for guest /_suite/server_shell.js, got %d", recGuestShell.Code)
	}

	// Inline zero-flash boot skeleton HTML includes responsive desktop sidebar + mobile layout without fake colored SVG
	sk := buildInlineBootSkeletonHTML()
	for _, want := range []string{`id="agy-boot-splash"`, `agy-sk-side`, `agy-sk-hero`, `min-width:769px`, `prefers-color-scheme:dark`, `agySkShimmer`, `agy_pwa_theme`, `agy_pwa_bg`, `theme-color`} {
		if !strings.Contains(sk, want) {
			t.Fatalf("inline boot skeleton missing %q", want)
		}
	}
	if strings.Contains(sk, `#34A853`) || strings.Contains(sk, `<svg`) {
		t.Fatalf("inline boot skeleton should not render fake green SVG logo")
	}

	// 3. Service Worker includes split MAIN/STATIC/SHELL caches, icons cache, fail-closed auth purge, and valid JS syntax
	sw := buildServiceWorkerJS()
	for _, want := range []string{
		"isImmutableStaticAsset",
		"isMainCoreAsset",
		"isAppShellNavPath",
		"MAIN_CACHE",
		"STATIC_CACHE",
		"SHELL_CACHE",
		"caches.open(STATIC_CACHE)",
		"caches.open(MAIN_CACHE)",
		"/symbols-icons/",
		"/prism/components/",
		"/i18n/",
		"agy-static-",
		"agy-shell-",
		"agy-auth-expired",
		"agy-shell-updated",
		"agy-clear-shell-cache",
	} {
		if !strings.Contains(sw, want) {
			t.Fatalf("sw.js missing %q", want)
		}
	}
	if nodePath, err := exec.LookPath("node"); err == nil {
		for name, src := range map[string]string{
			"sw.js":           sw,
			"server_shell.js": shellJS,
			"mobile_shell.js": buildMobileShellJS(),
			"boot_splash.js":  buildBootSplashJS(),
			"mobile_hub.js":   buildMobileHeaderHubJS("/_suite/auto_updater.js?v=test"),
			"notif_client.js": buildServerNotificationJS(),
		} {
			cmd := exec.Command(nodePath, "-e", "new Function(require('fs').readFileSync(0,'utf8'))")
			cmd.Stdin = strings.NewReader(src)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("node syntax check failed for %s: %v\n%s", name, err, string(out))
			}
		}
	}
}
