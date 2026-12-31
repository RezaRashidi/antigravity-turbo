package enterprise

import (
	"context"
	"crypto/tls"
	"errors"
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

	cfgMu         sync.Mutex
	closing       atomic.Bool
	cfgPtr        atomic.Pointer[Config]
	activeStreams atomic.Int64
	isoPool       *IsolatedUpstreamPool

	authMu           sync.Mutex
	pending2FAMu     sync.Mutex
	pendingAdmin2FA  *pendingTOTPSetup
	pendingUser2FAMu sync.Mutex
	pendingUser2FA   map[string]*pendingTOTPSetup

	srvMu     sync.Mutex
	publicSrv *http.Server
	adminSrv  *http.Server
	bgCancel  context.CancelFunc
	bgGroup   *errgroup.Group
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
		pendingUser2FA: make(map[string]*pendingTOTPSetup),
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
	isoPool.SyncRuntimeConfig(cfg)
	isoPool.SetLearnedUAHook(h.persistLearnedUA)
	isoPool.SetAccountsUpdatedHook(qe.SetUpstreamAccounts)
	if initialUp, uErr := store.ListUpstreamAccountsCached(ctx); uErr == nil && len(initialUp) > 0 {
		qe.SetUpstreamAccounts(initialUp)
	}
	if cfg.ProxyMode != "" && cfg.ProxyMode != "direct" {
		pass, _ := store.GetSecret(ctx, secretKeyUpstreamProxyPass)
		if _, pErr := isoPool.ApplyProxy(cfg.ProxyMode, cfg.ProxyHost, cfg.ProxyPort, cfg.ProxyUsername, string(pass)); pErr != nil {
			hubLog.Warn("proxy", "failed to apply saved upstream proxy on startup", map[string]any{"error": pErr.Error()})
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

// Start binds the Enterprise Hub HTTP(S) listener(s) with fail-closed TLS validation, ALPN h2, and bounded TCP slots.
func (h *Hub) Start(ctx context.Context) error {
	cfg := h.GetConfig()
	if err := ValidateBindSafety(cfg); err != nil {
		return err
	}
	var tlsCfg *tls.Config
	if cfg.TLSCertFile != "" && cfg.TLSKeyFile != "" {
		cert, err := tls.LoadX509KeyPair(cfg.TLSCertFile, cfg.TLSKeyFile)
		if err != nil {
			return fmt.Errorf("enterprise.hub load TLS keypair: %w", err)
		}
		tlsCfg = &tls.Config{
			MinVersion:   tls.VersionTLS12,
			Certificates: []tls.Certificate{cert},
			NextProtos:   []string{"h2", "http/1.1"},
			CurvePreferences: []tls.CurveID{
				tls.X25519, tls.CurveP256,
			},
		}
	}

	h.srvMu.Lock()
	defer h.srvMu.Unlock()

	addr := net.JoinHostPort(cfg.BindIP, fmt.Sprintf("%d", cfg.Port))
	rawLn, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("enterprise.hub listen %s: %w", addr, err)
	}
	ln := newLimitedListener(rawLn, maxPublicTCPConnections)
	bgCtx, cancel := context.WithCancel(ctx)
	srv := &http.Server{
		Addr:              addr,
		Handler:           h.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    32 << 10,
		TLSConfig:         tlsCfg,
		BaseContext:       func(net.Listener) context.Context { return bgCtx },
	}
	h.publicSrv = srv
	h.bgCancel = cancel
	g, gCtx := errgroup.WithContext(bgCtx)
	h.bgGroup = g

	g.Go(func() error {
		var sErr error
		if tlsCfg != nil {
			sErr = srv.ServeTLS(ln, "", "")
		} else {
			sErr = srv.Serve(ln)
		}
		if errors.Is(sErr, http.ErrServerClosed) {
			return nil
		}
		return sErr
	})

	if strings.TrimSpace(cfg.AdminBindIP) != "" && cfg.AdminPort > 0 {
		admAddr := net.JoinHostPort(cfg.AdminBindIP, fmt.Sprintf("%d", cfg.AdminPort))
		rawAdmLn, aErr := net.Listen("tcp", admAddr)
		if aErr != nil {
			_ = srv.Close()
			cancel()
			return fmt.Errorf("enterprise.hub admin listen %s: %w", admAddr, aErr)
		}
		admLn := newLimitedListener(rawAdmLn, 128)
		var admTLS *tls.Config
		if tlsCfg != nil {
			admTLS = tlsCfg.Clone()
		}
		admSrv := &http.Server{
			Addr:              admAddr,
			Handler:           h.AdminHandler(),
			ReadHeaderTimeout: 10 * time.Second,
			ReadTimeout:       30 * time.Second,
			WriteTimeout:      60 * time.Second,
			IdleTimeout:       120 * time.Second,
			MaxHeaderBytes:    32 << 10,
			TLSConfig:         admTLS,
			BaseContext:       func(net.Listener) context.Context { return bgCtx },
		}
		h.adminSrv = admSrv
		g.Go(func() error {
			var sErr error
			if admTLS != nil {
				sErr = admSrv.ServeTLS(admLn, "", "")
			} else {
				sErr = admSrv.Serve(admLn)
			}
			if errors.Is(sErr, http.ErrServerClosed) {
				return nil
			}
			return sErr
		})
	}

	g.Go(func() error {
		ticker := time.NewTicker(5 * time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-gCtx.Done():
				return nil
			case <-ticker.C:
				now := time.Now().UTC()
				h.rateLimit.PruneExpired()
				h.userRL.PruneExpired()
				h.bearerRL.PruneExpired()
				h.inviteRL.PruneExpired()
				if h.quota != nil {
					h.quota.PruneIdle(now)
				}
				h.prunePending2FA(now)
				c := h.GetConfig()
				_ = h.store.PruneRetention(gCtx, c.LedgerRetentionDays)
				_ = h.store.CheckpointWAL(gCtx)
				if h.isoPool != nil && waitBackgroundRefreshJitter(gCtx, 45000) {
					h.isoPool.RefreshActiveAccountsBackground(gCtx)
				}
			}
		}
	})
	return nil
}

// Wait blocks until all server listeners and background goroutines exit, returning any fatal server error.
func (h *Hub) Wait() error {
	h.srvMu.Lock()
	g := h.bgGroup
	h.srvMu.Unlock()
	if g == nil {
		return nil
	}
	return g.Wait()
}

// Shutdown cancels active SSE streams, drains HTTP listeners, flushes LedgerBatcher, and closes pools, SQLite, and KeyRing.
func (h *Hub) Shutdown(ctx context.Context) error {
	h.srvMu.Lock()
	pub := h.publicSrv
	adm := h.adminSrv
	cancel := h.bgCancel
	g := h.bgGroup
	h.publicSrv = nil
	h.adminSrv = nil
	h.bgCancel = nil
	h.bgGroup = nil
	h.srvMu.Unlock()

	if h.quota != nil {
		h.quota.CancelAllStreams()
	}
	if cancel != nil {
		cancel()
	}
	if pub != nil {
		_ = pub.Shutdown(ctx)
	}
	if adm != nil {
		_ = adm.Shutdown(ctx)
	}
	if g != nil {
		_ = g.Wait()
	}
	h.stopConfigPersistence()
	if h.isoPool != nil {
		h.isoPool.Close()
	}
	if h.audit != nil {
		h.audit.Close()
	}
	if h.batcher != nil {
		h.batcher.Close()
	}
	var err error
	if h.store != nil {
		err = h.store.Close()
		if h.store.keys != nil {
			h.store.keys.Close()
		}
	}
	if h.hubLog != nil {
		_ = h.hubLog.Close()
	}
	return err
}
