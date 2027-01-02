package gui

import (
	"image"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/widget"
)

func TestRunAsyncKeyBlocksDuplicateActiveExecution(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("REAL_HOME", tmp)
	t.Setenv("ANTIGRAVITY_CONFIG_DIR", filepath.Join(tmp, ".config", "antigravity"))
	t.Setenv("ANTIGRAVITY_ACCOUNTS_DIR", filepath.Join(tmp, ".config", "antigravity", "accounts"))
	t.Setenv("ANTIGRAVITY_TEST", "1")
	t.Setenv("ANTIGRAVITY_ROUTER_PORT", "1")

	st := newShellAppState(nil, "", "")
	started := make(chan struct{})
	release := make(chan struct{})
	var runs atomic.Int32

	st.runAsyncKey("patch:all", "Applying App + IDE patches", func() (string, error) {
		runs.Add(1)
		close(started)
		<-release
		return "Patched", nil
	})
	<-started

	// Rapid duplicate re-clicks on the SAME action key while active must be ignored.
	for i := 0; i < 3; i++ {
		st.runAsyncKey("patch:all", "Applying App + IDE patches", func() (string, error) {
			runs.Add(1)
			return "Duplicate", nil
		})
	}
	// Dismissing toast while running must NOT clear active job banner.
	st.dismissBanner()
	st.mu.Lock()
	bannerWhileRunning := st.jobBanner
	runningNow := st.jobRunning
	st.mu.Unlock()
	if !runningNow || bannerWhileRunning == "" {
		t.Fatalf("expected active running banner preserved on dismiss, got running=%v banner=%q", runningNow, bannerWhileRunning)
	}

	close(release)
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		st.mu.Lock()
		done := !st.jobRunning && len(st.jobQueue) == 0
		st.mu.Unlock()
		if done {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if got := runs.Load(); got != 1 {
		t.Fatalf("expected duplicate active keyed clicks to run strictly once, got %d", got)
	}
	if snap := st.CurrentSnapshot(); snap.JobRunning {
		t.Fatalf("expected published ViewSnapshot JobRunning=false after job completion")
	}
	st.dismissBanner()
	st.mu.Lock()
	afterDismiss := st.jobBanner
	st.mu.Unlock()
	if afterDismiss != "" {
		t.Fatalf("expected dismissBanner to clear completed toast, got %q", afterDismiss)
	}
}

func TestStartupLoadingDoesNotDeadlockRunAsync(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("REAL_HOME", tmp)
	t.Setenv("ANTIGRAVITY_CONFIG_DIR", filepath.Join(tmp, ".config", "antigravity"))
	t.Setenv("ANTIGRAVITY_ACCOUNTS_DIR", filepath.Join(tmp, ".config", "antigravity", "accounts"))
	t.Setenv("ANTIGRAVITY_TEST", "1")
	t.Setenv("ANTIGRAVITY_ROUTER_PORT", "1")

	st := newShellAppState(nil, "", "")
	st.setStartupLoading(true, "Loading installed instances...")
	doneCh := make(chan struct{})
	st.runAsyncKey("paths:scan", "Scanning paths", func() (string, error) {
		close(doneCh)
		return "Scanned", nil
	})
	st.setStartupLoading(false, "")

	select {
	case <-doneCh:
	case <-time.After(3 * time.Second):
		t.Fatalf("runAsyncKey deadlocked when triggered during startupLoading")
	}
}

func TestAnimFloatEasingAndTabScrollRetention(t *testing.T) {
	var a animFloat
	t0 := time.Now()
	a.SetImmediate(0)
	a.Set(t0, 1, 200*time.Millisecond)
	if !a.Active() {
		t.Fatalf("expected animation active immediately after Set")
	}
	var ops op.Ops
	midGtx := layout.Context{Ops: &ops, Now: t0.Add(100 * time.Millisecond)}
	mid := a.Value(midGtx)
	if mid <= 0.5 || mid >= 1.0 {
		t.Fatalf("expected ease-out midpoint in (0.5, 1.0), got %v", mid)
	}
	endGtx := layout.Context{Ops: &ops, Now: t0.Add(250 * time.Millisecond)}
	end := a.Value(endGtx)
	if end != 1.0 || a.Active() {
		t.Fatalf("expected animation settled at 1.0 and inactive, got val=%v active=%v", end, a.Active())
	}

	var ui uiAnimState
	ui.init()
	savedPos := layout.Position{First: 0, Offset: 320}
	pos1 := ui.triggerTabTransition(t0, secControl, savedPos, secPatches)
	if pos1.Offset != 0 {
		t.Fatalf("expected fresh tab scroll offset 0, got %+v", pos1)
	}
	posBack := ui.triggerTabTransition(t0.Add(time.Second), secPatches, layout.Position{Offset: 90}, secControl)
	if posBack.Offset != 320 {
		t.Fatalf("expected previous Control Center scroll restored to 320, got %+v", posBack)
	}
}

func TestAllTabsRenderCleanlyWhileBusyAndIdleAcrossThemesAndWidths(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("REAL_HOME", tmp)
	t.Setenv("ANTIGRAVITY_CONFIG_DIR", filepath.Join(tmp, ".config", "antigravity"))
	t.Setenv("ANTIGRAVITY_ACCOUNTS_DIR", filepath.Join(tmp, ".config", "antigravity", "accounts"))
	t.Setenv("ANTIGRAVITY_TEST", "1")
	t.Setenv("ANTIGRAVITY_ROUTER_PORT", "1")

	appDir, ideDir := newMockTestDirs(t)
	st := NewAppState(nil, appDir, ideDir)
	st.cliOutput = "sample output\nline 2"
	st.logTail = "daemon log line 1\nline 2"

	for _, busy := range []bool{false, true} {
		st.mu.Lock()
		st.jobRunning = busy
		if busy {
			st.activeJobKey = "patch:all"
			st.activeJobLabel = "Checking & updating App + IDE patches"
			st.jobBanner = "Checking & updating App + IDE patches..."
		} else {
			st.activeJobKey = ""
			st.activeJobLabel = ""
			st.jobBanner = ""
		}
		st.mu.Unlock()

		for _, dark := range []bool{false, true} {
			st.dark = dark
			th, pal := NewAppleTheme(dark)
			for _, width := range []int{520, 1080} {
				for sec := 0; sec < len(navLabels); sec++ {
					st.section = sec
					var ops op.Ops
					gtx := layout.Context{
						Ops:         &ops,
						Now:         time.Now(),
						Constraints: layout.Exact(image.Pt(width, 720)),
					}
					st.layoutRoot(gtx)
				}
				var ops op.Ops
				gtx := layout.Context{
					Ops:         &ops,
					Now:         time.Now(),
					Constraints: layout.Constraints{Max: image.Pt(width, 720)},
				}
				var clk widget.Clickable
				d := st.actionButtonWidget(th, pal, &clk, "Apply All Patches", "patch:all", true)(gtx)
				if d.Size.X <= 0 || d.Size.Y <= 0 {
					t.Fatalf("empty actionButtonWidget dims (busy=%v dark=%v w=%d): %+v", busy, dark, width, d.Size)
				}
			}
		}
	}
}

func TestIconThemesProxyClearAndExpDirtyPreserved(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("REAL_HOME", tmp)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, ".config"))
	t.Setenv("ANTIGRAVITY_CONFIG_DIR", filepath.Join(tmp, ".config", "antigravity"))
	t.Setenv("ANTIGRAVITY_ACCOUNTS_DIR", filepath.Join(tmp, ".config", "antigravity", "accounts"))
	t.Setenv("ANTIGRAVITY_TEST", "1")
	t.Setenv("ANTIGRAVITY_ROUTER_PORT", "1")

	if err := saveIconThemesFile("white", "white", "black"); err != nil {
		t.Fatalf("saveIconThemesFile: %v", err)
	}
	st := newShellAppState(nil, "", "")
	if st.iconAcc1Theme != "white" || st.iconAcc2Theme != "white" || st.iconIdeTheme != "black" {
		t.Fatalf("expected persisted icon themes loaded on startup, got %s/%s/%s", st.iconAcc1Theme, st.iconAcc2Theme, st.iconIdeTheme)
	}

	if err := writeProxyConfigFile("http", "http://127.0.0.1:2070"); err != nil {
		t.Fatalf("writeProxyConfigFile set: %v", err)
	}
	if cfg := readProxyConfigFile(); cfg.URL != "http://127.0.0.1:2070" {
		t.Fatalf("expected saved proxy URL, got %+v", cfg)
	}
	if err := writeProxyConfigFile("http", ""); err != nil {
		t.Fatalf("writeProxyConfigFile clear: %v", err)
	}
	if cfg := readProxyConfigFile(); cfg.URL != "" {
		t.Fatalf("expected cleared proxy URL, got %+v", cfg)
	}

	// Custom DNS mode persists & each DNS preset has a distinct widget.Clickable (no widget aliasing).
	if len(st.dnsPresetBtns) < 5 {
		t.Fatalf("expected >=5 DNS presets in GUI state, got %d", len(st.dnsPresetBtns))
	}
	seenPtr := map[any]bool{}
	for _, pb := range st.dnsPresetBtns {
		if seenPtr[&pb.btn] {
			t.Fatalf("duplicate widget.Clickable pointer across DNS preset buttons")
		}
		seenPtr[&pb.btn] = true
	}
	if sum, err := writeDNSConfigFile([]string{"178.22.122.100", "185.51.200.2"}, "", true); err != nil || sum != "dns://178.22.122.100 (UDP) +1" {
		t.Fatalf("writeDNSConfigFile failed: sum=%q err=%v", sum, err)
	}
	if cfg := readProxyConfigFile(); cfg.Mode != "dns" || len(cfg.DNSServers) != 2 || cfg.DNSServers[0] != "178.22.122.100:53" {
		t.Fatalf("expected persisted custom DNS config, got %+v", cfg)
	}
	// Custom Host / SNI IP mode persists & rejects loopback/private SSRF targets.
	if _, err := writeHostsConfigFile("127.0.0.1", nil); err == nil {
		t.Fatalf("expected loopback host IP to be rejected")
	}
	if sum, err := writeHostsConfigFile("203.0.113.10", []string{"198.51.100.20 oauth2.googleapis.com"}); err != nil || !strings.HasPrefix(sum, "hosts://203.0.113.10") {
		t.Fatalf("writeHostsConfigFile failed: sum=%q err=%v", sum, err)
	}
	if cfg := readProxyConfigFile(); cfg.Mode != "hosts" || cfg.HostIP != "203.0.113.10" || len(cfg.HostRules) != 1 {
		t.Fatalf("expected persisted custom Host IP config, got %+v", cfg)
	}

	// Unsaved experiment toggle edits must survive background refresh when expDirty is true.
	st.expToggles[0].toggle.Value = false
	st.expDirty = true
	st.applyRefreshSnapshot(&refreshSnapshot{
		expMap: map[string]bool{st.expToggles[0].id: true},
	})
	if st.expToggles[0].toggle.Value {
		t.Fatalf("expected unsaved experiment toggle preserved across background refresh")
	}
}

func TestRefreshUsageAsyncDropsStaleOutOfOrderResponse(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("REAL_HOME", tmp)
	t.Setenv("ANTIGRAVITY_CONFIG_DIR", filepath.Join(tmp, ".config", "antigravity"))
	t.Setenv("ANTIGRAVITY_ACCOUNTS_DIR", filepath.Join(tmp, ".config", "antigravity", "accounts"))
	t.Setenv("ANTIGRAVITY_TEST", "1")
	t.Setenv("ANTIGRAVITY_ROUTER_PORT", "1")

	st := newShellAppState(nil, "", "")
	slowGate := make(chan struct{})
	fastDone := make(chan struct{})
	var onceFast sync.Once
	st.fetchUsageFn = func(rangeStr, _, _ string) (UsageDashboardData, bool) {
		if rangeStr == "30d" {
			<-slowGate
			return UsageDashboardData{Range: "30d", Totals: UsageTotals{TotalTokens: 111}}, true
		}
		if rangeStr == "7d" {
			defer onceFast.Do(func() { close(fastDone) })
			return UsageDashboardData{Range: "7d", Totals: UsageTotals{TotalTokens: 777}}, true
		}
		return UsageDashboardData{Range: rangeStr}, true
	}

	st.RefreshUsageAsync("30d")
	time.Sleep(15 * time.Millisecond)
	st.RefreshUsageAsync("7d")
	<-fastDone
	time.Sleep(30 * time.Millisecond)
	close(slowGate)
	time.Sleep(50 * time.Millisecond)

	st.mu.Lock()
	gotRange := st.rangeUsage.Range
	gotTok := st.rangeUsage.Totals.TotalTokens
	st.mu.Unlock()
	if gotRange != "7d" || gotTok != 777 {
		t.Fatalf("expected newer 7d usage (777) preserved over stale 30d response, got range=%q tok=%d", gotRange, gotTok)
	}
}
