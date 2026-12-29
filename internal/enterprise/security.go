package enterprise

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

const (
	// StrictZeroUnsafeCSP blocks inline scripts, eval, external origins, framing, and base-uri hijacking.
	StrictZeroUnsafeCSP = "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self' data:; font-src 'self'; connect-src 'self'; form-action 'self'; frame-ancestors 'none'; base-uri 'none'"

	maxJSONDepth          = 64
	maxRateLimiterEntries = 8192
)

// ExtractClientIP resolves the true client IP by walking X-Forwarded-For right-to-left ONLY when
// r.RemoteAddr belongs to trustedProxyCIDRs. Untrusted callers cannot spoof X-Forwarded-For.
func ExtractClientIP(r *http.Request, trustedProxyCIDRs []string) string {
	remoteIP := normalizeIP(r.RemoteAddr)
	if remoteIP == "" {
		return ""
	}
	if len(trustedProxyCIDRs) == 0 || !IPInCIDRs(remoteIP, trustedProxyCIDRs) {
		return remoteIP
	}
	xff := strings.TrimSpace(r.Header.Get("X-Forwarded-For"))
	if xff == "" {
		if xri := normalizeIP(r.Header.Get("X-Real-IP")); xri != "" {
			return xri
		}
		return remoteIP
	}
	parts := strings.Split(xff, ",")
	for i := len(parts) - 1; i >= 0; i-- {
		cand := normalizeIP(parts[i])
		if cand == "" {
			continue
		}
		if !IPInCIDRs(cand, trustedProxyCIDRs) {
			return cand
		}
	}
	return remoteIP
}

// IsRequestHTTPS reports whether the request arrived over TLS directly or via a trusted reverse proxy.
func IsRequestHTTPS(r *http.Request, trustedProxyCIDRs []string) bool {
	if r.TLS != nil {
		return true
	}
	remoteIP := normalizeIP(r.RemoteAddr)
	if remoteIP != "" && IPInCIDRs(remoteIP, trustedProxyCIDRs) {
		if strings.EqualFold(strings.TrimSpace(r.Header.Get("X-Forwarded-Proto")), "https") {
			return true
		}
	}
	return false
}

func normalizeIP(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if host, _, err := net.SplitHostPort(s); err == nil && host != "" {
		s = host
	}
	s = strings.Trim(s, "[]")
	if idx := strings.IndexByte(s, '%'); idx > 0 {
		s = s[:idx]
	}
	ip := net.ParseIP(s)
	if ip == nil {
		return ""
	}
	if v4 := ip.To4(); v4 != nil {
		return v4.String()
	}
	return ip.String()
}

// IPInCIDRs checks whether ipStr matches any IP or CIDR in cidrs.
func IPInCIDRs(ipStr string, cidrs []string) bool {
	ip := net.ParseIP(normalizeIP(ipStr))
	if ip == nil {
		return false
	}
	for _, entry := range cidrs {
		e := strings.TrimSpace(entry)
		if e == "" {
			continue
		}
		if !strings.Contains(e, "/") {
			if target := net.ParseIP(e); target != nil && target.Equal(ip) {
				return true
			}
			continue
		}
		_, cidrNet, err := net.ParseCIDR(e)
		if err == nil && cidrNet.Contains(ip) {
			return true
		}
	}
	return false
}

// IsRFC1918OrLoopback returns true strictly for loopback or RFC1918/ULA private addresses.
func IsRFC1918OrLoopback(ipStr string) bool {
	ip := net.ParseIP(normalizeIP(ipStr))
	if ip == nil {
		return false
	}
	return ip.IsLoopback() || ip.IsPrivate()
}

// ValidateBindSafety enforces fail-closed TLS rules for both public BindIP and optional AdminBindIP.
func ValidateBindSafety(cfg Config) error {
	hasTLS := strings.TrimSpace(cfg.TLSCertFile) != "" && strings.TrimSpace(cfg.TLSKeyFile) != ""
	if err := validateOneBindIP(cfg.BindIP, hasTLS, cfg.AllowInsecureHTTPLAN); err != nil {
		return err
	}
	if strings.TrimSpace(cfg.AdminBindIP) != "" && cfg.AdminPort > 0 {
		if err := validateOneBindIP(cfg.AdminBindIP, hasTLS, cfg.AllowInsecureHTTPLAN); err != nil {
			return err
		}
	}
	return nil
}

func validateOneBindIP(bindIP string, hasTLS, allowLANHTTP bool) error {
	trimmed := strings.TrimSpace(bindIP)
	ip := net.ParseIP(trimmed)
	isLoopback := strings.EqualFold(trimmed, "localhost") || (ip != nil && ip.IsLoopback())
	if isLoopback || hasTLS {
		return nil
	}
	if allowLANHTTP {
		// Allow plain HTTP only on RFC1918 private interface IPs or unspecified wildcard (enforced per-request in middleware).
		if ip == nil || ip.IsPrivate() || ip.IsUnspecified() {
			return nil
		}
		return fmt.Errorf("%w: refusing AllowInsecureHTTPLAN on public interface IP %s", ErrForbidden, trimmed)
	}
	return fmt.Errorf("%w: refusing to bind %s without native TLS (use 127.0.0.1 behind Nginx TLS or configure tls_cert_file/tls_key_file)", ErrForbidden, trimmed)
}

// HasSuspiciousPath rejects raw path traversal, double-encoding, backslashes, or control characters.
func HasSuspiciousPath(rawPath string) bool {
	if rawPath == "" {
		return true
	}
	low := strings.ToLower(rawPath)
	if strings.Contains(low, "..") || strings.Contains(low, "%2e") || strings.Contains(low, "%2f") || strings.Contains(low, "%5c") || strings.Contains(low, "\\") {
		return true
	}
	for i := 0; i < len(rawPath); i++ {
		if rawPath[i] < 0x20 || rawPath[i] == 0x7f {
			return true
		}
	}
	return false
}

// WriteSecurityHeaders attaches hardened OWASP response headers including zero-unsafe CSP.
func WriteSecurityHeaders(w http.ResponseWriter, isHTTPS bool) {
	h := w.Header()
	h.Set("Content-Security-Policy", StrictZeroUnsafeCSP)
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Cache-Control", "no-store")
	h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
	h.Set("Cross-Origin-Opener-Policy", "same-origin")
	h.Set("Cross-Origin-Resource-Policy", "same-origin")
	if isHTTPS {
		h.Set("Strict-Transport-Security", "max-age=63072000; includeSubDomains")
	}
}

// RateLimitIPKey normalizes an IP for rate-limit bucketing: IPv4 stays /32, IPv6 is bucketed to /64
// so a single IPv6 /64 allocation cannot exhaust rate-limiter slots with 8,192 /128 addresses.
func RateLimitIPKey(rawIP string) string {
	ip := net.ParseIP(strings.TrimSpace(rawIP))
	if ip == nil {
		return strings.TrimSpace(rawIP)
	}
	if v4 := ip.To4(); v4 != nil {
		return v4.String()
	}
	ip16 := ip.To16()
	if ip16 == nil {
		return strings.TrimSpace(rawIP)
	}
	masked := make(net.IP, net.IPv6len)
	copy(masked[:8], ip16[:8])
	return masked.String() + "/64"
}

// FixedWindowLimiter enforces bounded per-key request-per-window quotas (e.g. countTokens or catalog reads).
type FixedWindowLimiter struct {
	mu      sync.Mutex
	entries map[string]struct {
		count int
		reset time.Time
	}
	limit  int
	window time.Duration
	nowFn  func() time.Time
}

// NewFixedWindowLimiter constructs a bounded fixed-window request limiter.
func NewFixedWindowLimiter(limit int, window time.Duration) *FixedWindowLimiter {
	return &FixedWindowLimiter{
		entries: make(map[string]struct {
			count int
			reset time.Time
		}, 64),
		limit:  limit,
		window: window,
		nowFn:  time.Now,
	}
}

// Allow checks and consumes 1 token for key, returning (allowed, retryAfter).
func (l *FixedWindowLimiter) Allow(key string) (bool, time.Duration) {
	if l == nil || l.limit <= 0 {
		return true, 0
	}
	now := l.nowFn()
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.entries) >= 4096 {
		for k, v := range l.entries {
			if now.After(v.reset) {
				delete(l.entries, k)
			}
		}
		if len(l.entries) >= 4096 {
			return false, l.window
		}
	}
	e, ok := l.entries[key]
	if !ok || now.After(e.reset) {
		e.count = 1
		e.reset = now.Add(l.window)
		l.entries[key] = e
		return true, 0
	}
	if e.count >= l.limit {
		return false, time.Until(e.reset)
	}
	e.count++
	l.entries[key] = e
	return true, 0
}

// SessionCookieName returns the standard user/legacy session cookie name for HTTPS (__Host-) or LAN HTTP.
func SessionCookieName(isHTTPS bool) string {
	return SessionCookieNameForRole("user", isHTTPS)
}

// SessionCookieNameForRole returns isolated cookie names so user portal logins never clobber admin sessions.
func SessionCookieNameForRole(role string, isHTTPS bool) string {
	if role == "admin" {
		if isHTTPS {
			return "__Host-agy_ent_admin_sid"
		}
		return "agy_ent_admin_sid"
	}
	if isHTTPS {
		return "__Host-agy_ent_sid"
	}
	return "agy_ent_sid"
}

// HashSessionID returns the hex SHA-256 hash of a raw session cookie token.
func HashSessionID(raw string) string {
	sum := sha256.Sum256([]byte("agy-ent-sid-v1:" + raw))
	return hex.EncodeToString(sum[:])
}

// HashUserAgent returns a short SHA-256 fingerprint of User-Agent for session binding telemetry.
func HashUserAgent(ua string) string {
	sum := sha256.Sum256([]byte("agy-ent-ua-v1:" + strings.TrimSpace(ua)))
	return hex.EncodeToString(sum[:12])
}

// VerifySameOrigin blocks cross-site browser POSTs on login/logout endpoints without requiring a pre-existing CSRF token.
func VerifySameOrigin(r *http.Request) error {
	if sfs := strings.TrimSpace(r.Header.Get("Sec-Fetch-Site")); sfs != "" && !strings.EqualFold(sfs, "same-origin") && !strings.EqualFold(sfs, "none") {
		return fmt.Errorf("%w: cross-site Sec-Fetch-Site=%q", ErrForbidden, sfs)
	}
	if origin := strings.TrimSpace(r.Header.Get("Origin")); origin != "" {
		if strings.EqualFold(origin, "null") || strings.TrimSpace(r.Host) == "" {
			return fmt.Errorf("%w: invalid Origin=%q", ErrForbidden, origin)
		}
		u, err := url.Parse(origin)
		if err != nil || u.Host == "" || !strings.EqualFold(u.Host, r.Host) {
			return fmt.Errorf("%w: Origin host mismatch", ErrForbidden)
		}
	}
	return nil
}

// VerifyCSRF enforces triple CSRF defense: Origin/Sec-Fetch-Site same-origin match + constant-time X-CSRF-Token.
func VerifyCSRF(r *http.Request, expectedToken string) error {
	if r.Method == http.MethodGet || r.Method == http.MethodHead || r.Method == http.MethodOptions {
		return nil
	}
	if err := VerifySameOrigin(r); err != nil {
		return err
	}
	got := strings.TrimSpace(r.Header.Get("X-CSRF-Token"))
	if expectedToken == "" || len(got) != len(expectedToken) || subtle.ConstantTimeCompare([]byte(got), []byte(expectedToken)) != 1 {
		return fmt.Errorf("%w: invalid CSRF token", ErrForbidden)
	}
	return nil
}

type authLockBucket struct {
	fails       int
	windowEnd   time.Time
	lockUntil   time.Time
	lockStrikes int
}

// MultiRateLimiter tracks brute-force failures per IP and (IP+user) with strict fail-closed saturation handling.
type MultiRateLimiter struct {
	mu       sync.Mutex
	buckets  map[string]*authLockBucket
	maxFails int
	window   time.Duration
	baseLock time.Duration
	nowFn    func() time.Time
}

// NewMultiRateLimiter constructs a bounded brute-force rate limiter (5 fails / 5m -> 15m..60m lockout).
func NewMultiRateLimiter() *MultiRateLimiter {
	return &MultiRateLimiter{
		buckets:  make(map[string]*authLockBucket, 64),
		maxFails: 5,
		window:   5 * time.Minute,
		baseLock: 15 * time.Minute,
		nowFn:    time.Now,
	}
}

// CheckAllowed returns (true, 0) if none of the keys are locked, or (false, retryAfter) if locked or saturated.
func (rl *MultiRateLimiter) CheckAllowed(keys ...string) (bool, time.Duration) {
	now := rl.nowFn()
	rl.mu.Lock()
	defer rl.mu.Unlock()
	var maxRem time.Duration
	hasKnown := false
	for _, k := range keys {
		if k == "" {
			continue
		}
		if b, ok := rl.buckets[k]; ok {
			hasKnown = true
			if now.Before(b.lockUntil) {
				if rem := b.lockUntil.Sub(now); rem > maxRem {
					maxRem = rem
				}
			}
		}
	}
	if maxRem > 0 {
		return false, maxRem
	}
	// Fail closed under active table-fill flood if every single slot is actively locked.
	if !hasKnown && len(rl.buckets) >= maxRateLimiterEntries {
		rl.evictExpiredLocked(now)
		if len(rl.buckets) >= maxRateLimiterEntries && !rl.hasUnlockedLocked(now) {
			return false, rl.baseLock
		}
	}
	return true, 0
}

// RecordFailure increments failure counts for keys and returns true if a new lockout just triggered.
func (rl *MultiRateLimiter) RecordFailure(keys ...string) bool {
	now := rl.nowFn()
	rl.mu.Lock()
	defer rl.mu.Unlock()
	if len(rl.buckets) >= maxRateLimiterEntries {
		rl.evictExpiredLocked(now)
	}
	lockedNow := false
	for _, k := range keys {
		if k == "" {
			continue
		}
		b, ok := rl.buckets[k]
		if !ok {
			if len(rl.buckets) >= maxRateLimiterEntries {
				if !rl.evictOldestUnlockedLocked(now) {
					// All 8192 entries are actively locked; CheckAllowed fails closed for unknown keys.
					continue
				}
			}
			b = &authLockBucket{windowEnd: now.Add(rl.window)}
			rl.buckets[k] = b
		}
		if now.After(b.windowEnd) {
			b.fails = 0
			b.windowEnd = now.Add(rl.window)
		}
		b.fails++
		if b.fails >= rl.maxFails {
			b.lockStrikes++
			mult := 1 << min(b.lockStrikes-1, 2) // 1x (15m), 2x (30m), 4x (60m)
			b.lockUntil = now.Add(rl.baseLock * time.Duration(mult))
			b.fails = 0
			lockedNow = true
		}
	}
	return lockedNow
}

// Reset clears failure buckets on successful authentication.
func (rl *MultiRateLimiter) Reset(keys ...string) {
	rl.mu.Lock()
	defer rl.mu.Unlock()
	for _, k := range keys {
		delete(rl.buckets, k)
	}
}

// PruneExpired cleans up expired buckets periodically without dropping active lockouts.
func (rl *MultiRateLimiter) PruneExpired() {
	now := rl.nowFn()
	rl.mu.Lock()
	defer rl.mu.Unlock()
	rl.evictExpiredLocked(now)
}

func (rl *MultiRateLimiter) evictExpiredLocked(now time.Time) {
	for k, b := range rl.buckets {
		if now.After(b.lockUntil) && now.After(b.windowEnd) {
			delete(rl.buckets, k)
		}
	}
}

func (rl *MultiRateLimiter) hasUnlockedLocked(now time.Time) bool {
	for _, b := range rl.buckets {
		if now.After(b.lockUntil) {
			return true
		}
	}
	return false
}

func (rl *MultiRateLimiter) evictOldestUnlockedLocked(now time.Time) bool {
	var oldestKey string
	var oldestEnd time.Time
	for k, b := range rl.buckets {
		if !now.After(b.lockUntil) {
			continue
		}
		if oldestKey == "" || b.windowEnd.Before(oldestEnd) {
			oldestKey = k
			oldestEnd = b.windowEnd
		}
	}
	if oldestKey == "" {
		return false
	}
	delete(rl.buckets, oldestKey)
	return true
}
