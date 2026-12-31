package enterprise

import (
	"context"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"os"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Masterminds/semver/v3"
	"github.com/tidwall/gjson"
)

const (
	defaultMaxStreamsPerUpstream = 16
	defaultSlotWaitTimeout       = 5 * time.Second
)

var (
	reClientAgyUA      = regexp.MustCompile(`(?i)\bantigravity/(\d+\.\d+\.\d+)\b[^)]*\bcl=(\d{6,})\b`)
	reQuotaResetTSJSON = regexp.MustCompile(`"(?:quotaResetTimeStamp|resetTime)"\s*:\s*"([^"]+)"`)
)

func parseAntigravityClientVersionCL(ua string) (*semver.Version, string, uint64, bool) {
	m := reClientAgyUA.FindStringSubmatch(strings.TrimSpace(ua))
	if len(m) != 3 {
		return nil, "", 0, false
	}
	sv, err := semver.NewVersion(m[1])
	if err != nil {
		return nil, "", 0, false
	}
	cl, err := strconv.ParseUint(m[2], 10, 64)
	if err != nil || cl == 0 {
		return nil, "", 0, false
	}
	return sv, m[1], cl, true
}

func formatServerEnterpriseUA(verStr string, cl uint64) string {
	osType := runtime.GOOS
	if osType == "win32" {
		osType = "windows"
	}
	return fmt.Sprintf("antigravity/%s (aidev_client; os_type=%s; arch=%s; cl=%d)", verStr, osType, runtime.GOARCH, cl)
}

func isHigherUAVersion(candVer *semver.Version, candCL uint64, curUA string) bool {
	if candVer == nil || candCL == 0 {
		return false
	}
	curVer, _, curCL, ok := parseAntigravityClientVersionCL(curUA)
	if !ok {
		return true
	}
	if candVer.GreaterThan(curVer) {
		return true
	}
	return candVer.Equal(curVer) && candCL > curCL
}

// EffectiveUserAgent returns the single consistent global User-Agent emitted by Enterprise Hub
// for all users and upstream calls (priority: env/admin override -> latest learned global version -> AuthenticUserAgent).
func (p *IsolatedUpstreamPool) EffectiveUserAgent() string {
	if envUA := strings.TrimSpace(os.Getenv("ANTIGRAVITY_ENTERPRISE_UA")); envUA != "" {
		return envUA
	}
	if p != nil {
		p.uaMu.RLock()
		ov := p.uaOverride
		learned := p.uaLearned
		p.uaMu.RUnlock()
		if ov != "" {
			return ov
		}
		if learned != "" {
			return learned
		}
	}
	return canonicalEnterpriseUA()
}

// SyncRuntimeConfig updates pool-level User-Agent override/learned state and per-upstream stream cap.
func (p *IsolatedUpstreamPool) SyncRuntimeConfig(cfg Config) {
	if p == nil {
		return
	}
	maxS := cfg.MaxStreamsPerUpstream
	if maxS <= 0 {
		maxS = defaultMaxStreamsPerUpstream
	}
	p.slotMu.Lock()
	p.maxStreamsPerAcct = maxS
	p.slotMu.Unlock()

	p.uaMu.Lock()
	p.uaOverride = strings.TrimSpace(cfg.UpstreamUserAgent)
	if learned := strings.TrimSpace(cfg.LearnedClientUA); learned != "" {
		if sv, verStr, cl, ok := parseAntigravityClientVersionCL(learned); ok {
			base := p.uaLearned
			if base == "" {
				base = canonicalEnterpriseUA()
			}
			if isHigherUAVersion(sv, cl, base) {
				p.uaLearned = formatServerEnterpriseUA(verStr, cl)
			}
		}
	}
	p.uaMu.Unlock()
}

// SetLearnedUAHook registers a persistence callback invoked when the global server User-Agent advances.
func (p *IsolatedUpstreamPool) SetLearnedUAHook(fn func(ua string)) {
	if p == nil {
		return
	}
	p.uaMu.Lock()
	p.onLearnedUA = fn
	p.uaMu.Unlock()
}

// ObserveClientUserAgent monotonically advances the single global server User-Agent when an
// authenticated Antigravity client reports a strictly newer semver/CL, while keeping the server's
// own fixed OS and architecture so all users share one uniform upstream identity.
func (p *IsolatedUpstreamPool) ObserveClientUserAgent(clientUA string) bool {
	if p == nil || strings.TrimSpace(clientUA) == "" {
		return false
	}
	sv, verStr, cl, ok := parseAntigravityClientVersionCL(clientUA)
	if !ok {
		return false
	}
	p.uaMu.Lock()
	if p.uaOverride != "" || strings.TrimSpace(os.Getenv("ANTIGRAVITY_ENTERPRISE_UA")) != "" {
		p.uaMu.Unlock()
		return false
	}
	cur := p.uaLearned
	if cur == "" {
		cur = canonicalEnterpriseUA()
	}
	if !isHigherUAVersion(sv, cl, cur) {
		p.uaMu.Unlock()
		return false
	}
	nextUA := formatServerEnterpriseUA(verStr, cl)
	p.uaLearned = nextUA
	hook := p.onLearnedUA
	p.uaMu.Unlock()

	if hook != nil {
		go hook(nextUA)
	}
	return true
}

func (p *IsolatedUpstreamPool) maxStreamsPerUpstream() int {
	p.slotMu.Lock()
	lim := p.maxStreamsPerAcct
	p.slotMu.Unlock()
	if lim <= 0 {
		return defaultMaxStreamsPerUpstream
	}
	return lim
}

func (p *IsolatedUpstreamPool) tryAcquireUpstreamSlot(acctID string) (func(), bool) {
	p.slotMu.Lock()
	lim := p.maxStreamsPerAcct
	if lim <= 0 {
		lim = defaultMaxStreamsPerUpstream
	}
	if p.acctInFlight == nil {
		p.acctInFlight = map[string]int{}
	}
	if p.acctInFlight[acctID] >= lim {
		p.slotMu.Unlock()
		return nil, false
	}
	p.acctInFlight[acctID]++
	p.slotMu.Unlock()

	var once sync.Once
	return func() {
		once.Do(func() {
			p.slotMu.Lock()
			if p.acctInFlight[acctID] > 1 {
				p.acctInFlight[acctID]--
			} else {
				delete(p.acctInFlight, acctID)
			}
			if p.slotNotify != nil {
				close(p.slotNotify)
				p.slotNotify = nil
			}
			p.slotMu.Unlock()
		})
	}, true
}

func (p *IsolatedUpstreamPool) acquireUpstreamSlot(ctx context.Context, acctID string, wait time.Duration) (func(), bool) {
	if rel, ok := p.tryAcquireUpstreamSlot(acctID); ok {
		return rel, true
	}
	if wait <= 0 {
		return nil, false
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	for {
		p.slotMu.Lock()
		lim := p.maxStreamsPerAcct
		if lim <= 0 {
			lim = defaultMaxStreamsPerUpstream
		}
		if p.acctInFlight == nil {
			p.acctInFlight = map[string]int{}
		}
		if p.acctInFlight[acctID] < lim {
			p.acctInFlight[acctID]++
			p.slotMu.Unlock()
			var once sync.Once
			return func() {
				once.Do(func() {
					p.slotMu.Lock()
					if p.acctInFlight[acctID] > 1 {
						p.acctInFlight[acctID]--
					} else {
						delete(p.acctInFlight, acctID)
					}
					if p.slotNotify != nil {
						close(p.slotNotify)
						p.slotNotify = nil
					}
					p.slotMu.Unlock()
				})
			}, true
		}
		if p.slotNotify == nil {
			p.slotNotify = make(chan struct{})
		}
		ch := p.slotNotify
		p.slotMu.Unlock()

		select {
		case <-ch:
		case <-timer.C:
			return nil, false
		case <-ctx.Done():
			return nil, false
		}
	}
}

type slotReleaseReadCloser struct {
	io.ReadCloser
	release func()
}

func (s *slotReleaseReadCloser) Close() error {
	var err error
	if s.ReadCloser != nil {
		err = s.ReadCloser.Close()
	}
	if s.release != nil {
		s.release()
	}
	return err
}

// isRestrictedUpstreamLicenseStatus reports hard account-level blocks that should exclude an account
// from routing until resolved. Transient geo/proxy "google_blocked" errors use short cooldowns instead.
func isRestrictedUpstreamLicenseStatus(status string) bool {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "tos_violation", "verify_required", "auth_failed", "no_license":
		return true
	default:
		return false
	}
}

func (p *IsolatedUpstreamPool) clearCooldown(acctID string) {
	if p == nil || acctID == "" {
		return
	}
	p.cooldownMu.Lock()
	for k := range p.cooldownUntil {
		if k == acctID || strings.HasPrefix(k, acctID+":") {
			delete(p.cooldownUntil, k)
		}
	}
	p.cooldownMu.Unlock()
}

func modelCooldownScope(fam, modelID string) string {
	m := strings.ToLower(strings.TrimSpace(modelID))
	if m != "" {
		return "model:" + m
	}
	return fam
}

func classifyEnterpriseLCARestriction(raw []byte) (reason, msg string) {
	tiers := gjson.GetBytes(raw, "ineligibleTiers")
	if !tiers.Exists() {
		tiers = gjson.GetBytes(raw, "ineligible_tiers")
	}
	if !tiers.IsArray() {
		return "", ""
	}
	var verifyMsg, noLicMsg string
	for _, it := range tiers.Array() {
		rc := strings.ToUpper(strings.TrimSpace(it.Get("reasonCode").String()))
		if rc == "" {
			rc = strings.ToUpper(strings.TrimSpace(it.Get("reason_code").String()))
		}
		rm := strings.TrimSpace(it.Get("reasonMessage").String())
		if rm == "" {
			rm = strings.TrimSpace(it.Get("reason_message").String())
		}
		if rm == "" {
			rm = strings.TrimSpace(it.Get("validationErrorMessage").String())
		}
		switch {
		case strings.Contains(rc, "TOS_VIOLATION") || strings.Contains(rc, "TERMS_OF_SERVICE") || strings.Contains(rc, "ACCOUNT_DISABLED") || strings.Contains(rc, "SUSPENDED"):
			if rm == "" {
				rm = "Account disabled due to Terms of Service violation."
			}
			return "tos_violation", rm
		case rc == "VALIDATION_REQUIRED":
			verifyMsg = rm
			if verifyMsg == "" {
				verifyMsg = "Account verification required."
			}
		case rc == "SUBSCRIPTION_REQUIRED" || rc == "NO_LICENSE":
			noLicMsg = rm
		}
	}
	if verifyMsg != "" {
		return "verify_required", verifyMsg
	}
	if noLicMsg != "" {
		return "no_license", noLicMsg
	}
	return "", ""
}

// parseRetryCooldownFromResponse extracts genuine Google rate-limit reset delays from Retry-After,
// quotaResetTimeStamp/resetTime, or retryDelay, bounded safely so burst 429s never lock out healthy
// models for hours on single-account Enterprise Hubs.
func parseRetryCooldownFromResponse(hdr http.Header, body []byte, hasRemainingQuota bool, fallback time.Duration) time.Duration {
	maxCD := 30 * time.Minute
	if hasRemainingQuota {
		maxCD = 2 * time.Minute
	}
	clamp := func(d time.Duration) time.Duration {
		if d < 5*time.Second {
			return 5 * time.Second
		}
		if d > maxCD {
			return maxCD
		}
		return d
	}
	if hdr != nil {
		if ra := strings.TrimSpace(hdr.Get("Retry-After")); ra != "" {
			if secs, err := strconv.Atoi(ra); err == nil && secs > 0 {
				return clamp(time.Duration(secs) * time.Second)
			}
			if ts, err := http.ParseTime(ra); err == nil {
				if d := time.Until(ts); d > 0 {
					return clamp(d)
				}
			}
		}
	}
	if m := reQuotaResetTSJSON.FindSubmatch(body); len(m) == 2 {
		if ts, err := time.Parse(time.RFC3339, strings.TrimSpace(string(m[1]))); err == nil {
			if d := time.Until(ts); d > 0 {
				return clamp(d)
			}
		}
	}
	if m := retryDelayRe.FindSubmatch(body); len(m) == 2 {
		if secs, err := strconv.ParseFloat(string(m[1]), 64); err == nil && secs > 0 {
			return clamp(time.Duration(secs*1000) * time.Millisecond)
		}
	}
	return clamp(fallback)
}

func isValidAdminUserAgentOverride(ua string) bool {
	if ua == "" {
		return true
	}
	if len(ua) > 256 {
		return false
	}
	for i := 0; i < len(ua); i++ {
		if ua[i] < 0x20 || ua[i] > 0x7e {
			return false
		}
	}
	return true
}

func (h *Hub) stopConfigPersistence() {
	if h == nil {
		return
	}
	if h.isoPool != nil {
		h.isoPool.SetLearnedUAHook(nil)
	}
	h.closing.Store(true)
	h.cfgMu.Lock()
	h.cfgMu.Unlock()
}

func (h *Hub) persistLearnedUA(ua string) {
	if h == nil || strings.TrimSpace(ua) == "" || h.closing.Load() {
		return
	}
	h.cfgMu.Lock()
	defer h.cfgMu.Unlock()
	if h.closing.Load() {
		return
	}
	cfg := h.GetConfig()
	if cfg.LearnedClientUA == ua || cfg.UpstreamUserAgent != "" {
		return
	}
	cfg.LearnedClientUA = ua
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := h.store.SaveConfig(ctx, cfg); err == nil {
		cp := cfg
		h.cfgPtr.Store(&cp)
	}
}

func waitBackgroundRefreshJitter(ctx context.Context, maxMillis int) bool {
	if os.Getenv("ANTIGRAVITY_TEST") == "1" || maxMillis <= 0 {
		return true
	}
	d := time.Duration(rand.IntN(maxMillis+1)) * time.Millisecond
	if d <= 0 {
		return true
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}
