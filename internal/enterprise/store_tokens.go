package enterprise

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"time"
)

const (
	maxTokenCacheEntries = 2048
	maxSubnetsPerToken   = 16
	anomalyWindow        = 5 * time.Minute
)

type cachedTokenEntry struct {
	user          *User
	token         *Token
	cachedAt      time.Time
	subMu         sync.Mutex
	recentSubnets map[string]time.Time
	lastAlertAt   time.Time
}

// TokenStore manages enterprise bearer tokens with bounded in-memory caching, instant revocation,
// and multi-subnet anomaly detection.
type TokenStore struct {
	store *Store
	mu    sync.RWMutex
	cache map[string]*cachedTokenEntry
}

// NewTokenStore creates a TokenStore backed by Store.
func NewTokenStore(store *Store) *TokenStore {
	return &TokenStore{
		store: store,
		cache: make(map[string]*cachedTokenEntry, 64),
	}
}

// IssueToken creates a new agy_ent_ token for userID, enforcing max_active_tokens and optional TTL.
// The rawToken is returned ONCE and never persisted in plaintext.
func (ts *TokenStore) IssueToken(ctx context.Context, userID, label, deviceInfo string, ttlDays int) (rawToken string, tok *Token, err error) {
	u, err := ts.store.GetUserByID(ctx, userID)
	if err != nil {
		return "", nil, err
	}
	if u.Status != "active" {
		return "", nil, ErrUserSuspended
	}
	rawToken, prefix, err := GenerateBearerToken()
	if err != nil {
		return "", nil, err
	}
	hash, err := ts.store.keys.HMACToken(rawToken)
	if err != nil {
		return "", nil, err
	}
	idHex, err := GenerateRandomHex(10)
	if err != nil {
		return "", nil, err
	}
	lbl := strings.TrimSpace(label)
	if lbl == "" {
		lbl = "default"
	}
	if len(lbl) > 64 {
		lbl = lbl[:64]
	}
	dev := strings.TrimSpace(deviceInfo)
	if len(dev) > 120 {
		dev = dev[:120]
	}
	now := time.Now().UTC()
	nowS := now.Format(time.RFC3339)
	var expPtr *time.Time
	var expSQL any
	if ttlDays > 0 {
		t := now.Add(time.Duration(ttlDays) * 24 * time.Hour)
		expPtr = &t
		expSQL = t.Format(time.RFC3339)
	}
	maxTok := u.MaxActiveTokens
	if maxTok <= 0 {
		maxTok = 5
	}
	tok = &Token{
		ID:          "tok_" + idHex,
		UserID:      userID,
		Username:    u.Username,
		Label:       lbl,
		TokenPrefix: prefix,
		TokenHash:   hash,
		Scope:       TokenScopeClientAPI,
		ExpiresAt:   expPtr,
		DeviceInfo:  dev,
		CreatedAt:   now,
	}
	// Atomic count + insert inside writerDB transaction prevents concurrent IssueToken races past max_active_tokens.
	tx, err := ts.store.writerDB.BeginTx(ctx, nil)
	if err != nil {
		return "", nil, err
	}
	defer func() { _ = tx.Rollback() }()
	var activeCount int
	if err := tx.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM enterprise_tokens
		WHERE user_id = ? AND revoked_at IS NULL AND (expires_at IS NULL OR expires_at > ?)
	`, userID, nowS).Scan(&activeCount); err != nil {
		return "", nil, err
	}
	if activeCount >= maxTok {
		return "", nil, fmt.Errorf("%w: limit %d active tokens", ErrTokenLimitHit, maxTok)
	}
	_, err = tx.ExecContext(ctx, `
		INSERT INTO enterprise_tokens (id, user_id, label, token_prefix, token_hash, scope, expires_at, device_info, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, tok.ID, tok.UserID, tok.Label, tok.TokenPrefix, tok.TokenHash, tok.Scope, expSQL, tok.DeviceInfo, nowS)
	if err != nil {
		return "", nil, fmt.Errorf("enterprise.tokens issue: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return "", nil, err
	}
	return rawToken, tok, nil
}

// ActiveSubnetCount returns how many distinct /24 (or IPv6 /64) subnets used this token within the anomaly window.
func (ts *TokenStore) ActiveSubnetCount(tokenHash string) int {
	ts.mu.RLock()
	ent, ok := ts.cache[tokenHash]
	ts.mu.RUnlock()
	if !ok || ent == nil {
		return 0
	}
	now := time.Now().UTC()
	ent.subMu.Lock()
	defer ent.subMu.Unlock()
	cnt := 0
	for _, t := range ent.recentSubnets {
		if now.Sub(t) <= anomalyWindow {
			cnt++
		}
	}
	return cnt
}

// Authenticate validates a raw agy_ent_ bearer token on the hot path (in-memory cache, zero DB hits on cache hit).
// It also returns anomaly=true when the same token appears from >2 distinct /24 subnets within 5 minutes.
func (ts *TokenStore) Authenticate(ctx context.Context, rawToken, clientIP string) (user *User, tok *Token, anomaly bool, err error) {
	rawToken = strings.TrimSpace(rawToken)
	if !strings.HasPrefix(rawToken, TokenPrefix) || len(rawToken) < len(TokenPrefix)+32 {
		return nil, nil, false, ErrInvalidToken
	}
	hash, err := ts.store.keys.HMACToken(rawToken)
	if err != nil {
		return nil, nil, false, ErrInvalidToken
	}
	now := time.Now().UTC()
	subnet := subnet24Of(clientIP)

	ts.mu.RLock()
	ent, ok := ts.cache[hash]
	ts.mu.RUnlock()

	if ok && time.Since(ent.cachedAt) < 30*time.Second {
		if err := validateTokenAndUser(ent.user, ent.token, now); err != nil {
			return nil, nil, false, err
		}
		anom := recordSubnetOnEntry(ent, subnet, now)
		return ent.user, ent.token, anom, nil
	}

	// Cache miss: load from read-only SQLite pool (never hold mutex across DB I/O).
	loadedTok, err := ts.loadTokenByHash(ctx, hash)
	if err != nil {
		return nil, nil, false, ErrInvalidToken
	}
	loadedUser, err := ts.store.GetUserByID(ctx, loadedTok.UserID)
	if err != nil {
		return nil, nil, false, ErrInvalidToken
	}
	if err := validateTokenAndUser(loadedUser, loadedTok, now); err != nil {
		return nil, nil, false, err
	}

	ts.mu.Lock()
	if len(ts.cache) >= maxTokenCacheEntries {
		// Evict expired/oldest slice deterministically.
		for k, v := range ts.cache {
			if time.Since(v.cachedAt) >= 30*time.Second || len(ts.cache) >= maxTokenCacheEntries {
				delete(ts.cache, k)
				if len(ts.cache) < maxTokenCacheEntries*3/4 {
					break
				}
			}
		}
	}
	prev := ts.cache[hash]
	nextEnt := &cachedTokenEntry{
		user:          loadedUser,
		token:         loadedTok,
		cachedAt:      now,
		recentSubnets: map[string]time.Time{},
	}
	if prev != nil {
		prev.subMu.Lock()
		for k, v := range prev.recentSubnets {
			nextEnt.recentSubnets[k] = v
		}
		nextEnt.lastAlertAt = prev.lastAlertAt
		prev.subMu.Unlock()
	}
	ts.cache[hash] = nextEnt
	ts.mu.Unlock()

	anom := recordSubnetOnEntry(nextEnt, subnet, now)
	return loadedUser, loadedTok, anom, nil
}

func recordSubnetOnEntry(ent *cachedTokenEntry, subnet string, now time.Time) bool {
	if ent == nil || subnet == "" {
		return false
	}
	ent.subMu.Lock()
	defer ent.subMu.Unlock()
	if ent.recentSubnets == nil {
		ent.recentSubnets = map[string]time.Time{}
	}
	for k, t := range ent.recentSubnets {
		if now.Sub(t) > anomalyWindow {
			delete(ent.recentSubnets, k)
		}
	}
	if _, exists := ent.recentSubnets[subnet]; !exists && len(ent.recentSubnets) >= maxSubnetsPerToken {
		var oldestK string
		var oldestT time.Time
		for k, t := range ent.recentSubnets {
			if oldestK == "" || t.Before(oldestT) {
				oldestK, oldestT = k, t
			}
		}
		if oldestK != "" {
			delete(ent.recentSubnets, oldestK)
		}
	}
	ent.recentSubnets[subnet] = now
	if len(ent.recentSubnets) > 2 && now.Sub(ent.lastAlertAt) >= anomalyWindow {
		ent.lastAlertAt = now
		return true
	}
	return false
}

func validateTokenAndUser(u *User, t *Token, now time.Time) error {
	if u == nil || t == nil {
		return ErrInvalidToken
	}
	if t.RevokedAt != nil {
		return ErrInvalidToken
	}
	if t.ExpiresAt != nil && now.After(*t.ExpiresAt) {
		return ErrInvalidToken
	}
	if t.Scope != TokenScopeClientAPI {
		return ErrForbidden
	}
	if u.Status != "active" {
		return ErrUserSuspended
	}
	return nil
}

func (ts *TokenStore) loadTokenByHash(ctx context.Context, hash string) (*Token, error) {
	var t Token
	var expNS, revNS, lastNS sql.NullString
	var creS string
	err := ts.store.readerDB.QueryRowContext(ctx, `
		SELECT id, user_id, label, token_prefix, token_hash, scope, expires_at, revoked_at, last_used_at, last_ip, last_subnet24, device_info, created_at
		FROM enterprise_tokens WHERE token_hash = ?
	`, hash).Scan(&t.ID, &t.UserID, &t.Label, &t.TokenPrefix, &t.TokenHash, &t.Scope, &expNS, &revNS, &lastNS, &t.LastIP, &t.LastSubnet24, &t.DeviceInfo, &creS)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	if expNS.Valid && expNS.String != "" {
		if parsed, err := time.Parse(time.RFC3339, expNS.String); err == nil {
			t.ExpiresAt = &parsed
		}
	}
	if revNS.Valid && revNS.String != "" {
		if parsed, err := time.Parse(time.RFC3339, revNS.String); err == nil {
			t.RevokedAt = &parsed
		}
	}
	if lastNS.Valid && lastNS.String != "" {
		if parsed, err := time.Parse(time.RFC3339, lastNS.String); err == nil {
			t.LastUsedAt = &parsed
		}
	}
	t.CreatedAt, _ = time.Parse(time.RFC3339, creS)
	return &t, nil
}

// RevokeToken marks a single token revoked and purges it immediately from cache.
func (ts *TokenStore) RevokeToken(ctx context.Context, tokenID string) error {
	nowS := time.Now().UTC().Format(time.RFC3339)
	res, err := ts.store.writerDB.ExecContext(ctx, `
		UPDATE enterprise_tokens SET revoked_at = ? WHERE id = ? AND revoked_at IS NULL
	`, nowS, tokenID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	ts.InvalidateTokenID(tokenID)
	return nil
}

// RevokeAllUserTokens revokes all active tokens for userID and purges them from cache.
func (ts *TokenStore) RevokeAllUserTokens(ctx context.Context, userID string) error {
	nowS := time.Now().UTC().Format(time.RFC3339)
	_, err := ts.store.writerDB.ExecContext(ctx, `
		UPDATE enterprise_tokens SET revoked_at = ? WHERE user_id = ? AND revoked_at IS NULL
	`, nowS, userID)
	ts.InvalidateUser(userID)
	return err
}

// RotateToken revokes tokenID and issues a replacement token preserving label and device_info.
func (ts *TokenStore) RotateToken(ctx context.Context, tokenID string, ttlDays int) (string, *Token, error) {
	var userID, label, dev string
	err := ts.store.readerDB.QueryRowContext(ctx, `
		SELECT user_id, label, device_info FROM enterprise_tokens WHERE id = ?
	`, tokenID).Scan(&userID, &label, &dev)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return "", nil, ErrNotFound
		}
		return "", nil, err
	}
	_ = ts.RevokeToken(ctx, tokenID)
	return ts.IssueToken(ctx, userID, label, dev, ttlDays)
}

// ListTokens lists tokens for userID (or all organization tokens when userID == "").
func (ts *TokenStore) ListTokens(ctx context.Context, userID string) ([]Token, error) {
	var rows *sql.Rows
	var err error
	if userID == "" {
		rows, err = ts.store.readerDB.QueryContext(ctx, `
			SELECT t.id, t.user_id, u.username, t.label, t.token_prefix, t.scope, t.expires_at, t.revoked_at, t.last_used_at, t.last_ip, t.last_subnet24, t.device_info, t.created_at
			FROM enterprise_tokens t JOIN enterprise_users u ON u.id = t.user_id
			ORDER BY t.created_at DESC
		`)
	} else {
		rows, err = ts.store.readerDB.QueryContext(ctx, `
			SELECT t.id, t.user_id, u.username, t.label, t.token_prefix, t.scope, t.expires_at, t.revoked_at, t.last_used_at, t.last_ip, t.last_subnet24, t.device_info, t.created_at
			FROM enterprise_tokens t JOIN enterprise_users u ON u.id = t.user_id
			WHERE t.user_id = ?
			ORDER BY t.created_at DESC
		`, userID)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]Token, 0, 16)
	for rows.Next() {
		var t Token
		var expNS, revNS, lastNS sql.NullString
		var creS string
		if err := rows.Scan(&t.ID, &t.UserID, &t.Username, &t.Label, &t.TokenPrefix, &t.Scope, &expNS, &revNS, &lastNS, &t.LastIP, &t.LastSubnet24, &t.DeviceInfo, &creS); err != nil {
			return nil, err
		}
		if expNS.Valid && expNS.String != "" {
			if parsed, err := time.Parse(time.RFC3339, expNS.String); err == nil {
				t.ExpiresAt = &parsed
			}
		}
		if revNS.Valid && revNS.String != "" {
			if parsed, err := time.Parse(time.RFC3339, revNS.String); err == nil {
				t.RevokedAt = &parsed
			}
		}
		if lastNS.Valid && lastNS.String != "" {
			if parsed, err := time.Parse(time.RFC3339, lastNS.String); err == nil {
				t.LastUsedAt = &parsed
			}
		}
		t.CreatedAt, _ = time.Parse(time.RFC3339, creS)
		out = append(out, t)
	}
	return out, rows.Err()
}

// InvalidateUser removes all cached token entries belonging to userID immediately.
func (ts *TokenStore) InvalidateUser(userID string) {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	for h, e := range ts.cache {
		if e.user != nil && e.user.ID == userID {
			delete(ts.cache, h)
		}
	}
}

// InvalidateTokenID removes a specific token ID from the hot cache immediately.
func (ts *TokenStore) InvalidateTokenID(tokenID string) {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	for h, e := range ts.cache {
		if e.token != nil && e.token.ID == tokenID {
			delete(ts.cache, h)
		}
	}
}

func subnet24Of(rawIP string) string {
	ip := net.ParseIP(strings.TrimSpace(rawIP))
	if ip == nil {
		return ""
	}
	if v4 := ip.To4(); v4 != nil {
		return fmt.Sprintf("%d.%d.%d.0/24", v4[0], v4[1], v4[2])
	}
	// IPv6 /48 prefix bucket
	ip16 := ip.To16()
	return fmt.Sprintf("%02x%02x:%02x%02x:%02x%02x::/48", ip16[0], ip16[1], ip16[2], ip16[3], ip16[4], ip16[5])
}
