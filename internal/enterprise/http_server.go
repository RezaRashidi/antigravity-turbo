package enterprise

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/sync/errgroup"
)

const (
	defaultAdminSessionIdleHours = 168 // 7 days idle
	defaultAdminSessionMaxDays   = 30  // 30 days max
	userSessionIdleTTL           = 12 * time.Hour
	userSessionMaxTTL            = 7 * 24 * time.Hour
	pendingTOTPTL                = 10 * time.Minute
	maxPublicTCPConnections      = 512
)

type pendingTOTPSetup struct {
	secretEnc   string
	recHashes   []string
	sessionHash string
	expiresAt   time.Time
}

// HubOptions configures NewHub with injected dependencies (zero global mutable state).
type HubOptions struct {
	DataDir     string
	DBPath      string
	KeyPath     string
	Upstream    UpstreamProvider
	Logger      *slog.Logger
	ReadOnlyCLI bool
}

// Hub is the self-contained Antigravity Enterprise Hub service instance.
type Hub struct {
	store      *Store
	tokens     *TokenStore
	batcher    *LedgerBatcher
	quota      *QuotaEngine
	boost      *BoostEngine
	audit      *AuditLogger
	activity   *UserActivityTracker
	upstream   UpstreamProvider
	rateLimit  *MultiRateLimiter // admin auth & step-up
	userRL     *MultiRateLimiter // user login & portal password/2FA
	bearerRL   *MultiRateLimiter // bearer token auth (isolated from admin/user logins)
	inviteRL   *MultiRateLimiter // single-use invite redemption
	countTokRL *FixedWindowLimiter
	metaRL     *FixedWindowLimiter
	bodySem    chan struct{}
	countSem   chan struct{}
	modelCache *ModelCatalogCache
	logger     *slog.Logger
	hubLog     *HubLogger
	dataDir    string

	cfgMu         sync.Mutex
	closing       atomic.Bool
	draining      atomic.Bool
	cfgPtr        atomic.Pointer[Config]
	activeStreams atomic.Int64
	isoPool       *IsolatedUpstreamPool
	liveHub       *liveStreamHub

	authMu           sync.Mutex
	pending2FAMu     sync.Mutex
	pendingAdmin2FA  *pendingTOTPSetup
	pendingUser2FAMu sync.Mutex
	pendingUser2FA   map[string]*pendingTOTPSetup

	srvMu          sync.Mutex
	publicSrv      *http.Server
	adminSrv       *http.Server
	publicLn       net.Listener
	adminLn        net.Listener
	bgTasksCancel  context.CancelFunc
	reqBaseCancel  context.CancelFunc
	bgGroup        *errgroup.Group
	reloadMu       sync.RWMutex
	reloadFn       ReloadTriggerFn
	zeroDowntimeOK bool

	updateMu         sync.Mutex
	updateRunning    bool
	updateCheckCache *entUpdateCheckCache

	netLabMu      sync.Mutex
	netLabRunning bool
	netLabStage   string
	netLabStep    int
	netLabTotal   int
	netLabCancel  context.CancelFunc
	netLabLast    *entNetLabLastResult
}

// NewHub initializes Store, KeyRing, LedgerBatcher, QuotaEngine, BoostEngine, and IsolatedUpstreamPool.
func NewHub(ctx context.Context, opts HubOptions) (*Hub, error) {
	dataDir := strings.TrimSpace(opts.DataDir)
	if dataDir == "" {
		home, _ := os.UserHomeDir()
		// Strictly isolated from desktop ~/.config/antigravity so host Antigravity accounts never mix with Enterprise Hub.
		dataDir = filepath.Join(home, ".config", "antigravity-enterprise")
	}
	dbPath := opts.DBPath
	if dbPath == "" {
		dbPath = filepath.Join(dataDir, "enterprise.db")
	}
	keyPath := opts.KeyPath
	if keyPath == "" {
		keyPath = filepath.Join(dataDir, "enterprise.key")
	}
	kr, err := NewKeyRing(keyPath)
	if err != nil {
		return nil, err
	}
	store, err := OpenStoreWithOptions(ctx, dbPath, kr, OpenStoreOptions{ReadOnlyCLI: opts.ReadOnlyCLI})
	if err != nil {
		kr.Close()
		return nil, err
	}
	cfg, err := store.GetConfig(ctx)
	if err != nil {
		_ = store.Close()
		kr.Close()
		return nil, err
	}
	audit := NewAuditLogger(store)
	logger := opts.Logger
	if logger == nil {
		logger = slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))
	}

	h := &Hub{
		store:          store,
		tokens:         NewTokenStore(store),
		audit:          audit,
		activity:       NewUserActivityTracker(store),
		rateLimit:      NewMultiRateLimiter(),
		userRL:         NewMultiRateLimiter(),
		bearerRL:       NewMultiRateLimiter(),
		inviteRL:       NewMultiRateLimiter(),
		countTokRL:     NewFixedWindowLimiter(30, time.Minute),
		metaRL:         NewFixedWindowLimiter(60, time.Minute),
		bodySem:        make(chan struct{}, 16),
		countSem:       make(chan struct{}, 8),
		modelCache:     NewModelCatalogCache(60 * time.Second),
		logger:         logger,
		dataDir:        dataDir,
		pendingUser2FA: make(map[string]*pendingTOTPSetup),
		liveHub:        newLiveStreamHub(),
	}
	h.cfgPtr.Store(&cfg)

	if opts.ReadOnlyCLI {
		return h, nil
	}

	hubLog := NewHubLogger(dataDir, cfg.LogLevel)
	batcher := NewLedgerBatcher(store)
	batcher.SetLogger(hubLog)
	qe, err := NewQuotaEngine(ctx, store, batcher)
	if err != nil {
		batcher.Close()
		_ = hubLog.Close()
		_ = store.Close()
		kr.Close()
		return nil, err
	}
	isoPool := NewIsolatedUpstreamPool(store, hubLog)
	isoPool.SetDataDir(dataDir)
	isoPool.SyncRuntimeConfig(cfg)
	isoPool.SetLearnedUAHook(h.persistLearnedUA)
	isoPool.SetAccountsUpdatedHook(qe.SetUpstreamAccounts)
	isoPool.SetQuotaResetDetectedHook(h.handleUpstreamQuotaReset)
	qe.SetLiveChangeHook(h.liveHub.Notify)
	if initialUp, uErr := store.ListUpstreamAccountsCached(ctx); uErr == nil && len(initialUp) > 0 {
		qe.SetUpstreamAccounts(initialUp)
	}
	if (cfg.ProxyMode != "" && cfg.ProxyMode != "direct") || cfg.ResilientNetwork || cfg.NetworkTuning != nil {
		pass, _ := store.GetSecret(ctx, secretKeyUpstreamProxyPass)
		if _, pErr := isoPool.ApplyProxyWithTuning(cfg.ProxyMode, cfg.ProxyHost, cfg.ProxyPort, cfg.ProxyUsername, string(pass), cfg.ResilientNetwork, cfg.NetworkTuning); pErr != nil {
			hubLog.Warn("proxy", "failed to apply saved upstream proxy/tuning on startup", map[string]any{"error": pErr.Error()})
		}
		pass.Clear()
	}
	upstream := opts.Upstream
	if upstream == nil {
		upstream = isoPool
	}
	h.batcher = batcher
	h.quota = qe
	h.boost = NewBoostEngine(store, qe, audit)
	h.upstream = upstream
	h.isoPool = isoPool
	h.hubLog = hubLog
	hubLog.Info("system", "enterprise hub initialized", map[string]any{"data_dir": dataDir, "proxy": isoPool.ProxySummary(), "log_level": hubLog.GetLevel()})
	return h, nil
}

// GetConfig returns a snapshot copy of the current Hub Config atomically.
func (h *Hub) GetConfig() Config {
	if p := h.cfgPtr.Load(); p != nil {
		return *p
	}
	return DefaultConfig()
}

func (h *Hub) adminIdleTTL(cfg Config) time.Duration {
	hrs := cfg.AdminSessionIdleHours
	if hrs <= 0 {
		hrs = defaultAdminSessionIdleHours
	}
	if hrs > 720 {
		hrs = 720
	}
	return time.Duration(hrs) * time.Hour
}

func (h *Hub) adminMaxTTL(cfg Config) time.Duration {
	days := cfg.AdminSessionMaxDays
	if days <= 0 {
		days = defaultAdminSessionMaxDays
	}
	if days > 90 {
		days = 90
	}
	return time.Duration(days) * 24 * time.Hour
}

// Store returns the underlying Store (used by CLI setup/key-rotation tools).
func (h *Hub) Store() *Store { return h.store }

// Tokens returns the TokenStore.
func (h *Hub) Tokens() *TokenStore { return h.tokens }

// Quota returns the QuotaEngine.
func (h *Hub) Quota() *QuotaEngine { return h.quota }

// Audit returns the AuditLogger.
func (h *Hub) Audit() *AuditLogger { return h.audit }

// SaveConfig validates, persists, and atomically swaps the live Hub Config.
func (h *Hub) SaveConfig(ctx context.Context, cfg Config) error {
	h.cfgMu.Lock()
	defer h.cfgMu.Unlock()
	if cur := h.cfgPtr.Load(); cur != nil && cfg.LearnedClientUA == "" && cur.LearnedClientUA != "" {
		cfg.LearnedClientUA = cur.LearnedClientUA
	}
	if err := h.store.SaveConfig(ctx, cfg); err != nil {
		return err
	}
	cp := cfg
	h.cfgPtr.Store(&cp)
	if h.isoPool != nil {
		h.isoPool.SyncRuntimeConfig(cp)
	}
	return nil
}

// RotateMasterKey installs a new 32-byte master key as the active version and re-encrypts all DB secrets atomically.
func (h *Hub) RotateMasterKey(ctx context.Context, newKey []byte) (int, int, error) {
	ver, err := h.store.keys.RotateKey(newKey)
	if err != nil {
		return 0, 0, err
	}
	count, err := h.store.ReencryptAllSecrets(ctx)
	if err != nil {
		return ver, 0, err
	}
	_ = h.audit.Append(ctx, "local-cli", "master_key_rotated", fmt.Sprintf("v%d", ver), "local-cli", map[string]any{"reencrypted": count})
	return ver, count, nil
}

// SetupAdmin initializes or resets the admin password (min 16 chars) and prepares mandatory TOTP 2FA.
func (h *Hub) SetupAdmin(ctx context.Context, username, password, orgName string) (totpSecret, otpURI string, recoveryCodes []string, err error) {
	uname, err := ValidateUsername(username)
	if err != nil {
		return "", "", nil, err
	}
	if len(password) < 16 {
		return "", "", nil, fmt.Errorf("%w: admin password must be at least 16 characters", ErrInvalidInput)
	}
	hash, err := h.store.keys.HashPassword(password)
	if err != nil {
		return "", "", nil, err
	}
	sec, err := GenerateTOTPSecret()
	if err != nil {
		return "", "", nil, err
	}
	encSec, err := h.store.keys.Encrypt(DomainTOTPEnc, []byte(sec))
	if err != nil {
		return "", "", nil, err
	}
	recCodes, err := GenerateRecoveryCodes(8)
	if err != nil {
		return "", "", nil, err
	}
	recHashes := make([]string, 0, len(recCodes))
	for _, c := range recCodes {
		rh, hErr := h.store.keys.HashRecoveryCode(c)
		if hErr != nil {
			return "", "", nil, hErr
		}
		recHashes = append(recHashes, rh)
	}
	cfg := h.GetConfig()
	if strings.TrimSpace(orgName) != "" {
		cfg.OrgName = strings.TrimSpace(orgName)
	}
	cfg.AdminUsername = uname
	cfg.AdminPassHash = hash
	cfg.AdminTOTPSecretEnc = encSec
	cfg.AdminTOTPEnabled = true
	cfg.AdminLastTOTPStep = 0
	cfg.AdminRecoveryHashes = recHashes
	cfg.AdminMustSetup2FA = false
	cfg.Enabled = true
	if err := h.SaveConfig(ctx, cfg); err != nil {
		return "", "", nil, err
	}
	_ = h.store.DeletePrincipalSessions(ctx, "admin", "admin")
	_ = h.audit.Append(ctx, uname, "admin_setup", uname, "local-cli", map[string]any{"org": cfg.OrgName, "totp": true})
	return sec, BuildOTPAuthURI(cfg.OrgName, uname, sec), recCodes, nil
}

// DataDir returns the isolated Enterprise Hub data directory.
func (h *Hub) DataDir() string { return h.dataDir }

// IsDraining reports whether this Hub worker is gracefully draining in-flight requests after handoff.
func (h *Hub) IsDraining() bool { return h.draining.Load() }

// SetReloadHandler registers the supervisor reload callback and zero-downtime capability flag.
func (h *Hub) SetReloadHandler(fn ReloadTriggerFn, zeroDowntime bool) {
	h.reloadMu.Lock()
	h.reloadFn = fn
	h.zeroDowntimeOK = zeroDowntime
	h.reloadMu.Unlock()
}

// ZeroDowntimeCapable reports whether this process is managed by a socket-inheriting zero-downtime supervisor.
func (h *Hub) ZeroDowntimeCapable() bool {
	h.reloadMu.RLock()
	defer h.reloadMu.RUnlock()
	return h.zeroDowntimeOK && h.reloadFn != nil
}
