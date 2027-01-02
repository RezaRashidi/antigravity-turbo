package gateway

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/RezaRashidi/antigravity-suite-manager/internal/accounts"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/paths"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/safefs"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/sharegw"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/usage"
	"golang.org/x/net/http2"
	"golang.org/x/net/http2/h2c"
)

// AccessScope enforces a single typed ACL classification across daemon routes.
type AccessScope string

const (
	// ScopePublicHealth allows unauthenticated local health checks.
	ScopePublicHealth AccessScope = "PublicHealth"
	// ScopeLocalAdmin requires a local loopback origin and capability session token.
	ScopeLocalAdmin AccessScope = "LocalAdminOnly"
	// ScopeLocalLS allows local Language Server / WebView requests or authenticated remote gateway calls.
	ScopeLocalLS AccessScope = "LocalLSOnly"
	// ScopeChatGuest permits guest share routes after host/gateway verification.
	ScopeChatGuest AccessScope = "ChatGuest"
)

// DaemonOptions configures the unified Go sidecar server.
type DaemonOptions struct {
	Port           int
	SessionToken   string
	HTTPClient     HTTPDoer
	Pool           *RouterPool
	ShareHandler   http.Handler
	ShareServer    *sharegw.Server
	UsageStore     *usage.Store
	UpstreamOrigin string
	AutoExit       bool
	IdleGrace      time.Duration
	ShutdownFn     func()
	AdminOps       AdminOps
}

// UIEvent mirrors one router UI notification event streamed via /api/multi-account/events.
type UIEvent struct {
	Seq         int64  `json:"seq"`
	TS          int64  `json:"ts"`
	Type        string `json:"type"`
	FromAccount string `json:"fromAccount,omitempty"`
	ToAccount   string `json:"toAccount,omitempty"`
	Reason      string `json:"reason,omitempty"`
	Model       string `json:"model,omitempty"`
	CascadeID   string `json:"cascadeId,omitempty"`
	Message     string `json:"message,omitempty"`
}

// DaemonServer hosts the unified router, provider proxy, and share gateway on loopback.
type DaemonServer struct {
	token              string
	internalGWToken    string
	port               int
	pool               *RouterPool
	shareHandler       http.Handler
	shareSrv           *sharegw.Server
	usageStore         *usage.Store
	devUI              *DevUIService
	upstreamOrigin     string
	upstreamClient     HTTPDoer
	httpMu             sync.Mutex
	cachedClients      map[string]HTTPDoer
	proxyMu            sync.Mutex
	lastProxyState     *proxyProbeSnapshot
	lastEntHealthState *proxyProbeSnapshot
	lastTunSig         string
	lastNetWall        time.Time
	lastStatusReset    time.Time
	lastRecoveryProbe  time.Time
	probeInFlight      bool
	ginHandler         http.Handler
	ginOnce            sync.Once
	server             *http.Server
	accountsLoad       func() accounts.Snapshot

	streamMu       sync.Mutex
	streamSeq      atomic.Uint64
	activeStreams  map[string]activeStreamEntry
	cascadeStreams map[string]map[string]struct{}
	lastCascade    string
	lastCascadeAt  time.Time

	evMu         sync.Mutex
	uiEvents     []UIEvent
	uiNextSeq    atomic.Int64
	uiBridge     *uiBridgeHub
	uiBridgeOnce sync.Once
	autoExit     bool
	idleGrace    time.Duration
	shutdownFn   func()
	hostExitCh   chan struct{}
	adminOps     AdminOps
	defaultAdmin cliAdminOps

	selfUpdateMu      sync.Mutex
	selfUpdateRunning bool
	selfUpdateCache   *selfCheckCacheEntry
	selfCheckInFlight bool
	selfCheckDone     chan struct{}
	restartInFlight   atomic.Bool
	ready             atomic.Bool
	imageRR           atomic.Uint64
	claudeRR          atomic.Uint64
}

// readPersistedSessionToken reuses an existing router_session.json capability token across daemon restarts
// in interactive runs so already-open App/IDE renderer tabs do not receive 403 forbidden_origin_or_token.
func readPersistedSessionToken() string {
	if os.Getenv("ANTIGRAVITY_TEST") == "1" || os.Getenv("AGY_ROTATE_SESSION_TOKEN") == "1" {
		return ""
	}
	sessPath := filepath.Join(paths.ConfigDir(), "router_session.json")
	raw, err := os.ReadFile(sessPath)
	if err != nil {
		return ""
	}
	var obj struct {
		Token string `json:"token"`
	}
	if json.Unmarshal(raw, &obj) != nil {
		return ""
	}
	tok := strings.TrimSpace(obj.Token)
	if len(tok) < 32 || len(tok) > 128 {
		return ""
	}
	for i := 0; i < len(tok); i++ {
		c := tok[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F') || c == '-' || c == '_') {
			return ""
		}
	}
	return tok
}

// NewDaemonServer builds a DaemonServer with default SSRF-guarded HTTPDoer and all ProviderAdapters registered.
func NewDaemonServer(opts DaemonOptions) *DaemonServer {
	tok := strings.TrimSpace(opts.SessionToken)
	if tok == "" {
		tok = readPersistedSessionToken()
	}
	if tok == "" {
		tok = generateHexToken(32)
	}
	gwTok := generateHexToken(32)
	usageStore := opts.UsageStore
	if usageStore == nil {
		usageStore = usage.NewStore()
	}
	shareSrv := opts.ShareServer
	if shareSrv == nil {
		shareSrv = sharegw.NewServer(sharegw.DefaultConfig())
		_ = shareSrv.LoadFromDisk()
	}
	shareHandler := opts.ShareHandler
	if shareHandler == nil {
		shareHandler = shareSrv
	}
	d := &DaemonServer{
		token:           tok,
		internalGWToken: gwTok,
		port:            opts.Port,
		shareHandler:    shareHandler,
		shareSrv:        shareSrv,
		usageStore:      usageStore,
		devUI:           &DevUIService{},
		upstreamOrigin:  opts.UpstreamOrigin,
		upstreamClient:  opts.HTTPClient,
		activeStreams:   map[string]activeStreamEntry{},
		cascadeStreams:  map[string]map[string]struct{}{},
		accountsLoad:    func() accounts.Snapshot { return accounts.GetCachedStore().Snapshot },
		autoExit:        opts.AutoExit,
		idleGrace:       opts.IdleGrace,
		shutdownFn:      opts.ShutdownFn,
		hostExitCh:      make(chan struct{}, 1),
		adminOps:        opts.AdminOps,
	}
	pool := opts.Pool
	if pool == nil {
		client := opts.HTTPClient
		if client == nil {
			client = &dynamicHTTPDoer{fn: func() HTTPDoer { return d.upstreamHTTPClient("", false) }}
		}
		pool = NewRouterPool(
			&OpenAIAdapter{Client: client, Name: "openai"},
			&OpenAIAdapter{Client: client, Name: "codex"},
			&OpenAIAdapter{Client: client, Name: "custom_endpoint"},
			&AnthropicAdapter{Client: client},
			&GeminiBYOKAdapter{Client: client},
		)
	}
	d.pool = pool
	if d.shareSrv != nil {
		d.shareSrv.SetLocalRouter(d.Handler(), d.internalGWToken)
	}
	accounts.SetQuotaUpdatedHook(func(email string) {
		d.EmitUIEvent(UIEvent{Type: "quota_updated", ToAccount: email})
	})
	return d
}

// SessionToken returns the 256-bit capability token protecting local control routes.
func (d *DaemonServer) SessionToken() string { return d.token }

// Port returns the active listening TCP port.
func (d *DaemonServer) Port() int { return d.port }

// SetShareHandler mounts the Share Gateway handler onto the unified route table.
func (d *DaemonServer) SetShareHandler(h http.Handler) { d.shareHandler = h }

// Handler returns the unified Gin HTTP router backed by typed ACL middleware.
func (d *DaemonServer) Handler() http.Handler {
	d.ginOnce.Do(func() {
		d.ginHandler = d.buildGinHandler()
	})
	return d.ginHandler
}

func (d *DaemonServer) persistRouterSessionFile() {
	sessPath := filepath.Join(paths.ConfigDir(), "router_session.json")
	if rawSess, mErr := json.Marshal(map[string]any{
		"token":     d.token,
		"port":      d.port,
		"pid":       os.Getpid(),
		"updatedAt": time.Now().UnixMilli(),
	}); mErr == nil {
		_ = safefs.WriteFileAtomic(sessPath, append(rawSess, '\n'), 0o600)
	}
}

// Start binds to 127.0.0.1:port, writes 0600 router_session.json, and serves until ctx cancellation.
func (d *DaemonServer) Start(ctx context.Context) (string, error) {
	// Pre-write session token + local CA bundle + smart onboarding bridge BEFORE opening the listening socket
	// so Electron/IDE/Server clients probing :41999 never observe a missing token or uninitialized bridge.
	if d.port > 0 {
		d.persistRouterSessionFile()
	}
	_, _ = loadGoogleAPIsBridgeTLSConfig()
	_, _ = accounts.EnsureSmartOnboardingBridge()

	var (
		ln  net.Listener
		err error
	)
	attempts := 1
	if d.port > 0 {
		attempts = 10
	}
	for i := 0; i < attempts; i++ {
		ln, err = net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", d.port))
		if err == nil || ctx.Err() != nil {
			break
		}
		time.Sleep(150 * time.Millisecond)
	}
	if err != nil {
		return "", err
	}
	d.markBootedAfterRestart()
	d.port = ln.Addr().(*net.TCPAddr).Port
	accounts.SetLocalDaemonActive(true)
	d.persistRouterSessionFile()
	muxLn, tlsCfg, tlsErr := wrapDualStackTLSListener(ln)
	if tlsErr == nil {
		ln = muxLn
	}
	d.server = &http.Server{
		Handler:           d.wrapConnectHandler(h2c.NewHandler(d.Handler(), &http2.Server{})),
		TLSConfig:         tlsCfg,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    64 << 10,
	}
	if tlsCfg != nil {
		_ = http2.ConfigureServer(d.server, &http2.Server{})
	}
	d.ready.Store(true)
	go func() {
		<-ctx.Done()
		d.ready.Store(false)
		accounts.SetLocalDaemonActive(false)
		sCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = d.server.Shutdown(sCtx)
	}()
	go func() { _ = d.server.Serve(ln) }()
	go func() {
		if imp, sErr := accounts.SyncNativeAccounts(); sErr == nil && imp > 0 {
			accounts.InvalidateCache()
			d.EmitUIEvent(UIEvent{Type: "accounts_updated", Reason: "native_sync"})
			d.getUIBridge().publish(uiBridgeEvent{Type: "accounts_updated", Provider: "google_oauth"})
		}
		if act, _ := accounts.EnsureSmartOnboardingBridge(); act {
			d.notifyOnboardingBridgeActivated("startup_sync")
		}
		_, _ = accounts.SyncPluginSecretsNamespaces()
	}()
	go d.startBridgeJanitor(ctx)
	go func() {
		if d.isEnterpriseHubActiveForBridge() {
			return
		}
		_ = usage.LivePricingSync(ctx)
	}()
	go d.StartSleepWatchdog(ctx)
	go d.StartCacheJanitor(ctx)
	if d.autoExit {
		go d.StartHostLifecycleWatchdog(ctx)
	}
	return fmt.Sprintf("http://127.0.0.1:%d", d.port), nil
}
