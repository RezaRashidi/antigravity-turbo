package enterprise

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/RezaRashidi/antigravity-suite-manager/internal/accounts"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/dnsresolve"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/egress"
	"github.com/tidwall/gjson"
	"golang.org/x/sync/singleflight"
)

const (
	cloudCodeDailyOrigin   = "https://daily-cloudcode-pa.googleapis.com"
	aiCodeDefaultOrigin    = "https://aicode.googleapis.com"
	googleOAuthAuthURL     = "https://accounts.google.com/o/oauth2/v2/auth"
	googleOAuthTokenURL    = "https://oauth2.googleapis.com/token"
	googleOAuthUserInfoURL = "https://www.googleapis.com/oauth2/v2/userinfo"
	enterpriseOAuthRedir   = "http://127.0.0.1:49876/callback"
)

type pendingOAuthFlow struct {
	sessionID string
	state     string
	creds     []accounts.GoogleOAuthCred
	expiresAt time.Time
}

type stickyEntry struct {
	accountID string
	lastSeen  time.Time
}

type cachedAccessTok struct {
	token  SecretBytes
	expiry time.Time
}

// IsolatedUpstreamPool implements UpstreamProvider backed EXCLUSIVELY by enterprise_upstream_accounts
// inside enterprise.db — never reading or interfering with desktop ~/.config/antigravity/accounts/.
type IsolatedUpstreamPool struct {
	store        *Store
	hubLog       *HubLogger
	dataDir      string
	clientMu     sync.RWMutex
	httpClient   *http.Client
	dnsResolver  *dnsresolve.Resolver
	proxySummary string
	resilientNet bool
	netTuning    *egress.NetworkTuning
	sf           singleflight.Group
	rrCounter    atomic.Uint64
	lastTraffic  atomic.Int64

	cooldownMu    sync.Mutex
	cooldownUntil map[string]time.Time // keyed by accountID (account-wide 401/403) or accountID+":"+family (429)

	stickyMu      sync.Mutex
	stickyAccount map[string]stickyEntry

	tokCacheMu sync.RWMutex
	tokCache   map[string]*cachedAccessTok

	oauthMu    sync.Mutex
	oauthFlows map[string]*pendingOAuthFlow

	catalogMu  sync.RWMutex
	catalogRaw []byte
	catalogAt  time.Time

	expMu      sync.RWMutex
	expListRaw []byte
	expListAt  time.Time
	expCfgRaw  []byte
	expCfgAt   time.Time
	pluginsRaw []byte
	pluginsAt  time.Time
	bwgRaw     []byte
	bwgAt      time.Time

	cloudCodeOriginOverride string
	aiCodeOriginOverride    string

	uaMu        sync.RWMutex
	uaOverride  string
	uaLearned   string
	onLearnedUA func(ua string)

	slotMu            sync.Mutex
	maxStreamsPerAcct int
	acctInFlight      map[string]int
	slotNotify        chan struct{}
	slotWaitOverride  time.Duration

	onAccountsUpdated    func([]UpstreamAccountView)
	onQuotaResetDetected func(ctx context.Context, accountID, email string, resets []DetectedQuotaReset)
}

// NewIsolatedUpstreamPool creates a self-contained CloudCode upstream pool bound to Store.
func NewIsolatedUpstreamPool(store *Store, hubLog *HubLogger) *IsolatedUpstreamPool {
	cli, summary, _ := buildUpstreamHTTPClient("direct", "", 0, "", "", 300*time.Second)
	return &IsolatedUpstreamPool{
		store:             store,
		hubLog:            hubLog,
		httpClient:        cli,
		proxySummary:      summary,
		cooldownUntil:     map[string]time.Time{},
		stickyAccount:     map[string]stickyEntry{},
		tokCache:          map[string]*cachedAccessTok{},
		oauthFlows:        map[string]*pendingOAuthFlow{},
		maxStreamsPerAcct: defaultMaxStreamsPerUpstream,
		acctInFlight:      map[string]int{},
	}
}

// SetAccountsUpdatedHook registers a callback invoked after upstream telemetry refreshes (used to sync QuotaEngine reset anchors).
func (p *IsolatedUpstreamPool) SetAccountsUpdatedHook(fn func([]UpstreamAccountView)) {
	if p != nil {
		p.onAccountsUpdated = fn
	}
}

// SetQuotaResetDetectedHook registers a callback invoked when upstream telemetry detects a per-family quota refill/reset.
func (p *IsolatedUpstreamPool) SetQuotaResetDetectedHook(fn func(ctx context.Context, accountID, email string, resets []DetectedQuotaReset)) {
	if p != nil {
		p.onQuotaResetDetected = fn
	}
}

// InvalidateCatalogCache drops the in-memory raw catalog cache after upstream refreshes/updates.
func (p *IsolatedUpstreamPool) InvalidateCatalogCache() {
	if p == nil {
		return
	}
	p.catalogMu.Lock()
	p.catalogRaw = nil
	p.catalogAt = time.Time{}
	p.catalogMu.Unlock()
	p.expMu.Lock()
	p.expListRaw = nil
	p.expListAt = time.Time{}
	p.expCfgRaw = nil
	p.expCfgAt = time.Time{}
	p.pluginsRaw = nil
	p.pluginsAt = time.Time{}
	p.bwgRaw = nil
	p.bwgAt = time.Time{}
	p.expMu.Unlock()
}

// Close releases idle upstream HTTP connections and zeroes cached access tokens in memory.
func (p *IsolatedUpstreamPool) Close() {
	if p == nil {
		return
	}
	p.clientMu.Lock()
	cli := p.httpClient
	res := p.dnsResolver
	p.dnsResolver = nil
	p.clientMu.Unlock()
	if cli != nil {
		cli.CloseIdleConnections()
	}
	if res != nil {
		_ = res.Close()
	}
	p.tokCacheMu.Lock()
	for id, ent := range p.tokCache {
		if ent != nil {
			ent.token.Clear()
		}
		delete(p.tokCache, id)
	}
	p.tokCacheMu.Unlock()
}

// InvalidateAccountCache clears cached tokens and cooldowns for one upstream account after deletion/update.
func (p *IsolatedUpstreamPool) InvalidateAccountCache(accountID string) {
	p.tokCacheMu.Lock()
	if ent, ok := p.tokCache[accountID]; ok && ent != nil {
		ent.token.Clear()
	}
	delete(p.tokCache, accountID)
	p.tokCacheMu.Unlock()

	p.cooldownMu.Lock()
	for k := range p.cooldownUntil {
		if k == accountID || strings.HasPrefix(k, accountID+":") {
			delete(p.cooldownUntil, k)
		}
	}
	p.cooldownMu.Unlock()
}

func (p *IsolatedUpstreamPool) getCachedAccessToken(ctx context.Context, acctID string, force bool) (string, error) {
	if !force {
		p.tokCacheMu.RLock()
		ent := p.tokCache[acctID]
		if ent != nil && len(ent.token) > 0 && !ent.expiry.IsZero() && time.Until(ent.expiry) > 3*time.Minute {
			tok := string(ent.token)
			p.tokCacheMu.RUnlock()
			return tok, nil
		}
		p.tokCacheMu.RUnlock()

		// Hot-path DB load decrypts ONLY access_token_enc (skips refresh_token_enc decrypt).
		if pt, exp, err := p.store.GetUpstreamAccessOnlyByID(ctx, acctID); err == nil && len(pt) > 0 && !exp.IsZero() && time.Until(exp) > 3*time.Minute {
			tok := string(pt)
			p.putCachedAccessToken(acctID, pt, exp)
			return tok, nil
		} else if len(pt) > 0 {
			pt.Clear()
		}
	}

	// Slow path: singleflight refresh detached from caller cancellation, re-checking cache inside sf.Do.
	failedTok := ""
	if force {
		p.tokCacheMu.RLock()
		if ent := p.tokCache[acctID]; ent != nil && len(ent.token) > 0 {
			failedTok = string(ent.token)
		}
		p.tokCacheMu.RUnlock()
	}

	v, err, _ := p.sf.Do("refresh:"+acctID, func() (any, error) {
		p.tokCacheMu.RLock()
		if ent := p.tokCache[acctID]; ent != nil && len(ent.token) > 0 && !ent.expiry.IsZero() && time.Until(ent.expiry) > 3*time.Minute {
			cur := string(ent.token)
			if !force || cur != failedTok {
				p.tokCacheMu.RUnlock()
				return cur, nil
			}
		}
		p.tokCacheMu.RUnlock()

		opCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
		defer cancel()

		sec, sErr := p.store.GetUpstreamSecretByID(opCtx, acctID)
		if sErr != nil {
			return "", sErr
		}
		defer sec.Clear()

		if len(sec.AccessToken) > 0 && !sec.TokenExpiry.IsZero() && time.Until(sec.TokenExpiry) > 3*time.Minute {
			cur := string(sec.AccessToken)
			if !force || cur != failedTok {
				cp := make(SecretBytes, len(sec.AccessToken))
				copy(cp, sec.AccessToken)
				p.putCachedAccessToken(acctID, cp, sec.TokenExpiry)
				return cur, nil
			}
		}
		if len(sec.RefreshToken) == 0 {
			if len(sec.AccessToken) > 0 && !force {
				return string(sec.AccessToken), nil
			}
			return "", fmt.Errorf("missing refresh token")
		}

		creds, _ := p.discoverOAuthCreds(opCtx, sec.View.ClientID)
		if len(creds) == 0 {
			p.setCooldown(acctID, "", 60*time.Second)
			return "", fmt.Errorf("no Google OAuth client credentials configured (set in Admin UI -> Upstream Pool, enterprise oauth-config, or ANTIGRAVITY_GOOGLE_CLIENT_ID/SECRET)")
		}
		triedPair := map[string]bool{}
		rejectedCID := map[string]bool{}
		for _, c := range creds {
			pairKey := c.ClientID + "\x00" + c.ClientSecret
			if triedPair[pairKey] || rejectedCID[c.ClientID] {
				continue
			}
			triedPair[pairKey] = true
			form := url.Values{
				"client_id":     {c.ClientID},
				"client_secret": {c.ClientSecret},
				"refresh_token": {string(sec.RefreshToken)},
				"grant_type":    {"refresh_token"},
			}
			req, _ := http.NewRequestWithContext(opCtx, http.MethodPost, googleOAuthTokenURL, strings.NewReader(form.Encode()))
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			req.Header.Set("User-Agent", p.EffectiveUserAgent())
			resp, rErr := p.client().Do(req)
			if rErr != nil {
				p.hubLog.Error("oauth", "upstream OAuth token refresh failed", map[string]any{"account": sec.View.Email, "proxy": p.ProxySummary(), "error": rErr.Error()})
				return "", rErr
			}
			raw, _ := io.ReadAll(io.LimitReader(resp.Body, 512<<10))
			_ = resp.Body.Close()
			tok := strings.TrimSpace(gjson.GetBytes(raw, "access_token").String())
			if tok != "" {
				expIn := gjson.GetBytes(raw, "expires_in").Int()
				if expIn <= 0 {
					expIn = 3500
				}
				expAt := time.Now().UTC().Add(time.Duration(expIn) * time.Second)
				_ = p.store.UpdateUpstreamTokens(opCtx, sec.View.ID, tok, c.ClientID, expAt)
				p.AutoSeedOAuthCreds(opCtx, c)
				cp := SecretBytes([]byte(tok))
				p.putCachedAccessToken(acctID, cp, expAt)
				return tok, nil
			}
			oauthErr := strings.ToLower(strings.TrimSpace(gjson.GetBytes(raw, "error").String()))
			if oauthErr == "invalid_grant" {
				cdUntil := time.Now().Add(24 * time.Hour)
				p.setCooldown(acctID, "", 24*time.Hour)
				_ = p.store.DisableUpstreamAccountWithStatus(opCtx, acctID, "auth_failed", "OAuth refresh token revoked (invalid_grant)", cdUntil)
				return "", fmt.Errorf("oauth refresh token revoked (invalid_grant)")
			}
			if oauthErr == "unauthorized_client" {
				rejectedCID[c.ClientID] = true
			}
		}
		p.setCooldown(acctID, "", 60*time.Second)
		return "", fmt.Errorf("failed to refresh Google OAuth token")
	})
	if err != nil {
		return "", err
	}
	return v.(string), nil
}

func (p *IsolatedUpstreamPool) putCachedAccessToken(acctID string, pt SecretBytes, exp time.Time) {
	p.tokCacheMu.Lock()
	if prev, ok := p.tokCache[acctID]; ok && prev != nil {
		prev.token.Clear()
	}
	p.tokCache[acctID] = &cachedAccessTok{token: pt, expiry: exp}
	p.tokCacheMu.Unlock()
}

func (p *IsolatedUpstreamPool) setCooldown(acctID, family string, d time.Duration) {
	key := acctID
	if family != "" {
		key = acctID + ":" + family
	}
	until := time.Now().Add(d)
	p.cooldownMu.Lock()
	p.cooldownUntil[key] = until
	p.cooldownMu.Unlock()
}

func (p *IsolatedUpstreamPool) activeCooldown(acctID, family string, now time.Time) (time.Time, bool) {
	p.cooldownMu.Lock()
	defer p.cooldownMu.Unlock()
	var best time.Time
	for _, k := range []string{acctID, acctID + ":" + family} {
		if k == acctID+":" {
			continue
		}
		if until, ok := p.cooldownUntil[k]; ok {
			if now.Before(until) {
				if until.After(best) {
					best = until
				}
			} else {
				delete(p.cooldownUntil, k)
			}
		}
	}
	return best, !best.IsZero()
}

func (p *IsolatedUpstreamPool) activeOrderedAccounts(ctx context.Context, preferred []string, mode string) ([]UpstreamAccountView, error) {
	all, err := p.store.ListUpstreamAccountsCached(ctx)
	if err != nil {
		return nil, err
	}
	prefSet := map[string]bool{}
	for _, s := range preferred {
		if low := strings.ToLower(strings.TrimSpace(s)); low != "" {
			prefSet[low] = true
		}
	}
	out := make([]UpstreamAccountView, 0, len(all))
	for _, a := range all {
		if !a.Enabled || isRestrictedUpstreamLicenseStatus(a.LicenseStatus) {
			continue
		}
		if len(prefSet) > 0 && !prefSet[strings.ToLower(a.Email)] && !prefSet[a.ID] {
			continue
		}
		out = append(out, a)
	}
	if len(out) > 1 && mode == "pool_distribute" {
		off := int(p.rrCounter.Add(1)-1) % len(out)
		rotated := make([]UpstreamAccountView, 0, len(out))
		rotated = append(rotated, out[off:]...)
		rotated = append(rotated, out[:off]...)
		return rotated, nil
	}
	return out, nil
}
