package gui

import (
	"context"
	"net"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"gioui.org/app"
	"gioui.org/widget"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/accounts"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/backups"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/features"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/installer"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/netprobe"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/patcher"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/paths"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/updater"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/version"
)

// AppState manages the 8-section Material Design 3 GUI state & background jobs matching In-App Turbo.
type AppState struct {
	mu      sync.Mutex
	win     *app.Window
	appOv   string
	ideOv   string
	dark    bool
	section int // 0..7

	// Snapshot state
	appInfo            paths.InstallInfo
	ideInfo            paths.InstallInfo
	appPatches         []patcher.TargetPatchStatus
	idePatches         []patcher.TargetPatchStatus
	instances          []InstanceItem
	selectedInst       int
	featureMap         map[string]features.FeatureSpec
	netReport          netprobe.Report
	proxyCfg           ProxyConfig
	failoverPolicy     string
	rtlCfg             RtlConfig
	selfCheck          updater.SelfCheckResult
	remotePatches      map[string]version.PatchMeta
	remotePatchErr     string
	appReleases        []installer.Release
	ideReleases        []installer.Release
	accSnapshot        accounts.Snapshot
	backupsList        []backups.BackupEntry
	backupManifest     []backups.CategorySpec
	errors             []ErrorRecord
	logTail            string
	cliOutput          string
	modelsOnline       map[int]bool
	expFlags           map[string]bool
	todayUsage         UsageDashboardData
	rangeUsage         UsageDashboardData
	usageRange         string
	selectedUsageDay   int
	jobRunning         bool
	startupLoading     bool
	jobQueue           []asyncJob
	guiUpdating        bool
	guiUpdatePct       int
	guiUpdateStage     string
	remoteCheckRunning bool
	activeJobKey       string
	activeJobLabel     string
	jobBanner          string
	jobErr             string
	toastKind          string
	toastShownAt       time.Time
	toastDuration      time.Duration
	toastExpires       time.Time
	lastRefresh        time.Time
	lastErrPoll        time.Time
	lastErrQuery       string
	errDaemonLog       bool
	expDirty           bool
	lastUsageFrom      string
	lastUsageTo        string
	activeTarget       string // "app" or "ide"
	anim               uiAnimState

	// Confirm-twice map for destructive actions
	confirmKeys map[string]time.Time
	selectables map[string]*widget.Selectable

	// Sidebar & header widgets
	navBtns       [12]widget.Clickable
	themeBtn      widget.Clickable
	themeBool     widget.Bool
	refreshBtn    widget.Clickable
	toastCloseBtn widget.Clickable
	githubBtn     widget.Clickable

	// Control Center & Per-Instance widgets
	guiUpdateBtn          widget.Clickable
	releaseSingleInstance func()
	restartAppPending     bool
	restartIdePending     bool
	restartAppMsg         string
	restartIdeMsg         string
	restartAppBtn         widget.Clickable
	restartIdeBtn         widget.Clickable
	dismissRestartAppBtn  widget.Clickable
	dismissRestartIdeBtn  widget.Clickable
	appKpiUpdateBtn       widget.Clickable
	ideKpiUpdateBtn       widget.Clickable
	ccGithubBtn           widget.Clickable
	checkAllUpdBtn        widget.Clickable
	updAllPatchesBtn      widget.Clickable
	openUsageTabBtn       widget.Clickable
	todayUsageRefBtn      widget.Clickable
	instBtns              []*instanceRowBtn
	applyDirBtn           widget.Clickable
	detectRelocBtn        widget.Clickable
	shortcutBtn           widget.Clickable

	// Accounts & Quotas widgets
	accRows          []*accountRowBtns
	accSharedBtn     widget.Clickable
	smartSwitchBtn   widget.Clickable
	accAddOAuthBtn   widget.Clickable
	accRefreshAllBtn widget.Clickable
	policySmartBtn   widget.Clickable
	policyManualBtn  widget.Clickable
	prov             providerUIState
	addons           addonUIState

	// Patches, Updates, Checksums, Experiments & Models widgets
	targetAppBtn     widget.Clickable
	targetIdeBtn     widget.Clickable
	updTargetBtn     widget.Clickable
	patchAllBtn      widget.Clickable
	forceRepatchBtn  widget.Clickable
	unpatchAllBtn    widget.Clickable
	syncChecksumsBtn widget.Clickable
	patchToggles     map[string]*patchClickSet

	// RTL & Reading widgets
	rtlEnableBool widget.Bool
	rtlForceBool  widget.Bool
	rtlFsBtn      widget.Clickable
	rtlLhBtn      widget.Clickable
	rtlSaveBtn    widget.Clickable

	// Flags & Usage widgets
	expToggles          []*expFlagSet
	saveExpBtn          widget.Clickable
	pricing             pricingUIState
	usageRangeBtns      [7]widget.Clickable // today, yesterday, 48h, 7d, 30d, all, custom
	usageDashRefreshBtn widget.Clickable
	usageCustomApplyBtn widget.Clickable
	usageDayBtns        []*usageBarBtn

	// Updates & Repo widgets
	selfUpdateBtn    widget.Clickable
	checkReleasesBtn widget.Clickable
	installLatestBtn widget.Clickable
	downgradeBtn     widget.Clickable
	forceReinstBtn   widget.Clickable
	updateRepoBtn    widget.Clickable
	installUrlBtn    widget.Clickable
	appRelBtns       []*releaseBtn
	ideRelBtns       []*releaseBtn

	// Backups, Data, Export/Import & Icons widgets
	selectedBackupIdx int
	backupCatBtns     [5]widget.Clickable // all, history, suite, app, ide selector cards
	backupCreateBtn   widget.Clickable
	backupRefreshBtn  widget.Clickable
	backupRows        []*backupRowBtn
	exportBtns        [3]widget.Clickable // history, suite, all
	importArchiveBtn  widget.Clickable
	cleanCacheBtn     widget.Clickable
	cleanDataBtns     [3]widget.Clickable // app, ide, history
	uninstallBtns     [1]widget.Clickable // app-keep
	migrateChatsBtn   widget.Clickable
	iconApplyBtn      widget.Clickable
	iconAcc1CycleBtn  widget.Clickable
	iconAcc2CycleBtn  widget.Clickable
	iconIdeCycleBtn   widget.Clickable
	iconAcc1Theme     string
	iconAcc2Theme     string
	iconIdeTheme      string

	// Network, Benchmarks & Services widgets
	proxyModeBtns   [6]widget.Clickable // auto, direct (inc. tun), dns, hosts, http, socks5
	proxySaveBtn    widget.Clickable
	dnsSaveBtn      widget.Clickable
	dnsTestBtn      widget.Clickable
	dnsPreferV4Bool widget.Bool
	dnsPanelOpen    bool
	hostsSaveBtn    widget.Clickable
	hostsTestBtn    widget.Clickable
	hostsPanelOpen  bool
	dnsPresetBtns   []*dnsPresetBtn
	netScanBtn      widget.Clickable
	benchGoBtn      widget.Clickable
	benchFullBtn    widget.Clickable
	usageBtn        widget.Clickable
	restartSvcBtn   widget.Clickable
	candBtns        []*candBtn

	// Errors & Traffic widgets
	errSearchBtn       widget.Clickable
	errClearBtn        widget.Clickable
	errRefreshBtn      widget.Clickable
	errCatBtn          widget.Clickable
	errDaemonLogBool   widget.Bool
	errDiagExportBtn   widget.Clickable
	errDiagConfirmBtn  widget.Clickable
	errDiagCancelBtn   widget.Clickable
	errDiagCopyBtn     widget.Clickable
	errCategoryIdx     int
	errDiagConfirmOpen bool
	errDiagResultPath  string
	errAutoBool        widget.Bool
	errCopyBtns        []widget.Clickable

	// Text inputs
	customURLIn    widget.Editor
	proxyURLIn     widget.Editor
	dnsPrimaryIn   widget.Editor
	dnsSecondaryIn widget.Editor
	dnsBootstrapIn widget.Editor
	hostIPIn       widget.Editor
	hostRulesIn    widget.Editor
	errSearchIn    widget.Editor
	appDirIn       widget.Editor
	ideDirIn       widget.Editor
	importPathIn   widget.Editor
	backupLabelIn  widget.Editor
	rtlFaIn        widget.Editor
	rtlEnIn        widget.Editor
	rtlCodeIn      widget.Editor
	usageFromIn    widget.Editor
	usageToIn      widget.Editor

	list         widget.List
	navList      widget.List
	pendingSnap  *refreshSnapshot
	pendingUsage *pendingUsageUpdate
	pendingRem   *pendingRemoteUpdate
	pendingUIFns []func()
	errPollBusy  atomic.Bool
	uiLoopActive atomic.Bool
	usageReqSeq  atomic.Uint64
	snapPtr      atomic.Pointer[ViewSnapshot]
	checkSelfFn  func(context.Context) updater.SelfCheckResult
	fetchUsageFn func(string, string, string) (UsageDashboardData, bool)
}

func (s *AppState) isDirectHeadlessUI() bool {
	return s.win == nil && !s.uiLoopActive.Load()
}

func newShellAppState(w *app.Window, appDirOv, ideDirOv string) *AppState {
	isDark, hasPref := readGuiThemePref()
	if !hasPref {
		isDark = DetectSystemDarkTheme()
	}
	a1Icon, a2Icon, ideIcon := readIconThemesFile()
	st := &AppState{
		win:              w,
		appOv:            appDirOv,
		ideOv:            ideDirOv,
		dark:             isDark,
		themeBool:        widget.Bool{Value: isDark},
		activeTarget:     "app",
		usageRange:       "7d",
		selectedUsageDay: -1,
		dnsPreferV4Bool:  widget.Bool{Value: true},
		iconAcc1Theme:    a1Icon,
		iconAcc2Theme:    a2Icon,
		iconIdeTheme:     ideIcon,
		featureMap:       features.ByID(),
		backupManifest:   backups.CategoryManifest(),
		confirmKeys:      map[string]time.Time{},
		patchToggles:     map[string]*patchClickSet{},
		modelsOnline:     map[int]bool{},
		expFlags:         map[string]bool{},
	}
	st.anim.init()
	st.list.Axis = 1
	st.navList.Axis = 1
	for _, ed := range []*widget.Editor{
		&st.customURLIn, &st.proxyURLIn, &st.dnsPrimaryIn, &st.dnsSecondaryIn, &st.dnsBootstrapIn, &st.hostIPIn, &st.errSearchIn,
		&st.appDirIn, &st.ideDirIn, &st.importPathIn, &st.backupLabelIn,
		&st.rtlFaIn, &st.rtlEnIn, &st.rtlCodeIn, &st.usageFromIn, &st.usageToIn,
	} {
		ed.SingleLine = true
	}
	st.initDNSPresetBtns()
	todayStr := time.Now().Format("2006-01-02")
	fromStr := time.Now().AddDate(0, 0, -2).Format("2006-01-02")
	st.usageFromIn.SetText(fromStr)
	st.usageToIn.SetText(todayStr)
	st.lastUsageFrom = fromStr
	st.lastUsageTo = todayStr
	for _, item := range expDefaultsCatalog {
		st.expToggles = append(st.expToggles, &expFlagSet{id: item.id, label: item.label, toggle: widget.Bool{Value: item.defaultVal}})
	}
	st.prov.init()
	st.addons.init()
	st.pricing.init()
	return st
}

// NewAppState constructs an AppState snapshot synchronized with local App/IDE state.
func NewAppState(w *app.Window, appDirOv, ideDirOv string) *AppState {
	st := newShellAppState(w, appDirOv, ideDirOv)
	st.RefreshSync()
	return st
}

func (s *AppState) isFeatureVisible(id string) bool {
	f, ok := s.featureMap[id]
	if !ok {
		return true
	}
	return f.SupportedOnCurrentOS
}

func (s *AppState) invalidate() {
	if s.win != nil {
		s.win.Invalidate()
	}
}

const asyncToastHandled = "\x00__ASYNC_TOAST_HANDLED__"

func (s *AppState) sel(key string) *widget.Selectable {
	if s.selectables == nil {
		s.selectables = map[string]*widget.Selectable{}
	}
	st := s.selectables[key]
	if st == nil {
		st = &widget.Selectable{}
		s.selectables[key] = st
	}
	return st
}

func (s *AppState) isConfirmArmed(key string) bool {
	exp, ok := s.confirmKeys[key]
	if !ok {
		return false
	}
	if time.Now().After(exp) {
		delete(s.confirmKeys, key)
		return false
	}
	return true
}

func (s *AppState) armOrConsumeConfirm(key, prompt string) bool {
	if s.isConfirmArmed(key) {
		delete(s.confirmKeys, key)
		return true
	}
	s.confirmKeys[key] = time.Now().Add(4500 * time.Millisecond)
	s.setToast("warning", prompt, "", false)
	return false
}

func isLocalPortOpen(port int) bool {
	c, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)), 180*time.Millisecond)
	if err != nil {
		return false
	}
	_ = c.Close()
	return true
}
