package enterprise

import (
	"encoding/json"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

func (h *Hub) requireAdminSession(w http.ResponseWriter, r *http.Request) (*Session, string, bool) {
	cfg := h.GetConfig()
	clientIP := ExtractClientIP(r, cfg.TrustedProxyCIDRs)
	if len(cfg.AdminAllowedCIDRs) > 0 && !IPInCIDRs(clientIP, cfg.AdminAllowedCIDRs) {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "admin_ip_denied"})
		return nil, clientIP, false
	}
	sess, ok := h.readSession(r, "admin", h.adminIdleTTL(cfg))
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "admin_auth_required"})
		return nil, clientIP, false
	}
	if err := VerifyCSRF(r, sess.CSRFToken); err != nil {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "csrf_failed"})
		return nil, clientIP, false
	}
	return sess, clientIP, true
}

func (h *Hub) requireUserSession(w http.ResponseWriter, r *http.Request) (*Session, *User, string, bool) {
	cfg := h.GetConfig()
	clientIP := ExtractClientIP(r, cfg.TrustedProxyCIDRs)
	sess, ok := h.readSession(r, "user", userSessionIdleTTL)
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "user_auth_required"})
		return nil, nil, clientIP, false
	}
	if err := VerifyCSRF(r, sess.CSRFToken); err != nil {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "csrf_failed"})
		return nil, nil, clientIP, false
	}
	u, err := h.store.GetUserByID(r.Context(), sess.PrincipalID)
	if err != nil || u.Status != "active" {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "account_suspended"})
		return nil, nil, clientIP, false
	}
	if u.MustChangePassword {
		p := r.URL.Path
		if p != "/enterprise/api/me/password" && !strings.HasPrefix(p, "/enterprise/api/auth/") {
			writeJSON(w, http.StatusForbidden, map[string]any{"error": "password_change_required"})
			return nil, nil, clientIP, false
		}
	}
	return sess, u, clientIP, true
}

func (h *Hub) readSession(r *http.Request, wantType string, idleTTL time.Duration) (*Session, bool) {
	cfg := h.GetConfig()
	isHTTPS := IsRequestHTTPS(r, cfg.TrustedProxyCIDRs)
	c, err := r.Cookie(SessionCookieNameForRole(wantType, isHTTPS))
	if err != nil || strings.TrimSpace(c.Value) == "" {
		return nil, false
	}
	idHash := HashSessionID(c.Value)
	sess, err := h.store.GetSession(r.Context(), idHash)
	if err != nil || sess.PrincipalType != wantType {
		return nil, false
	}
	if sess.UserAgentHash != "" && sess.UserAgentHash != HashUserAgent(r.UserAgent()) {
		return nil, false
	}
	now := time.Now().UTC()
	if now.After(sess.ExpiresAt) || now.Sub(sess.LastSeenAt) > idleTTL {
		_ = h.store.DeleteSession(r.Context(), idHash)
		return nil, false
	}
	if now.Sub(sess.LastSeenAt) >= 60*time.Second {
		h.store.TouchSession(r.Context(), idHash, now)
	}
	return sess, true
}

func (h *Hub) issueBrowserSession(w http.ResponseWriter, r *http.Request, principalType, principalID, username, clientIP string, maxTTL time.Duration) (string, error) {
	rawSID, err := GenerateRandomHex(32)
	if err != nil {
		return "", err
	}
	csrf, err := GenerateRandomHex(24)
	if err != nil {
		return "", err
	}
	now := time.Now().UTC()
	sess := Session{
		IDHash:        HashSessionID(rawSID),
		PrincipalType: principalType,
		PrincipalID:   principalID,
		Username:      username,
		CSRFToken:     csrf,
		IP:            clientIP,
		UserAgentHash: HashUserAgent(r.UserAgent()),
		LastSeenAt:    now,
		ExpiresAt:     now.Add(maxTTL),
		CreatedAt:     now,
	}
	if err := h.store.CreateSession(r.Context(), sess); err != nil {
		return "", err
	}
	cfg := h.GetConfig()
	isHTTPS := IsRequestHTTPS(r, cfg.TrustedProxyCIDRs)
	http.SetCookie(w, &http.Cookie{
		Name:     SessionCookieNameForRole(principalType, isHTTPS),
		Value:    rawSID,
		Path:     "/",
		HttpOnly: true,
		Secure:   isHTTPS,
		SameSite: http.SameSiteStrictMode,
		MaxAge:   int(maxTTL.Seconds()),
	})
	return csrf, nil
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func (h *Hub) prunePending2FA(now time.Time) {
	h.pending2FAMu.Lock()
	if h.pendingAdmin2FA != nil && now.After(h.pendingAdmin2FA.expiresAt) {
		h.pendingAdmin2FA = nil
	}
	h.pending2FAMu.Unlock()

	h.pendingUser2FAMu.Lock()
	for uid, p := range h.pendingUser2FA {
		if p == nil || now.After(p.expiresAt) {
			delete(h.pendingUser2FA, uid)
		}
	}
	h.pendingUser2FAMu.Unlock()
}

// limitedListener caps simultaneous accepted TCP connections to prevent FD exhaustion on Internet-facing hubs.
type limitedListener struct {
	net.Listener
	sem chan struct{}
}

func newLimitedListener(l net.Listener, n int) net.Listener {
	if n <= 0 {
		return l
	}
	return &limitedListener{Listener: l, sem: make(chan struct{}, n)}
}

func (l *limitedListener) Accept() (net.Conn, error) {
	l.sem <- struct{}{}
	c, err := l.Listener.Accept()
	if err != nil {
		<-l.sem
		return nil, err
	}
	return &limitedConn{Conn: c, sem: l.sem}, nil
}

type limitedConn struct {
	net.Conn
	sem  chan struct{}
	once sync.Once
}

func (c *limitedConn) Close() error {
	err := c.Conn.Close()
	c.once.Do(func() { <-c.sem })
	return err
}
