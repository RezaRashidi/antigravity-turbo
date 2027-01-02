package enterprise

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"time"

	"github.com/RezaRashidi/antigravity-suite-manager/internal/redact"
)

const (
	activityReconnectIdleGap   = 30 * time.Minute
	activityFailureDebounce    = 15 * time.Second
	activityAuthFailDebounce   = 60 * time.Second
	activityQuotaDenyDebounce  = 5 * time.Minute
	activityMaxTrackedConns    = 4096
	activityMaxDebounceEntries = 4096
)

// UserActivityEntry represents one persisted user auth, invite, connection, or quota event.
type UserActivityEntry struct {
	ID          int64     `json:"id"`
	UserID      string    `json:"user_id"`
	Username    string    `json:"username"`
	EventType   string    `json:"event_type"`
	Status      string    `json:"status"` // "ok", "warn", "error"
	Reason      string    `json:"reason"`
	IP          string    `json:"ip"`
	DeviceInfo  string    `json:"device_info"`
	TokenPrefix string    `json:"token_prefix"`
	UserAgent   string    `json:"user_agent"`
	DetailJSON  string    `json:"detail_json"`
	CreatedAt   time.Time `json:"created_at"`
}

// UserActivityInput specifies fields to record into enterprise_user_activity_log.
type UserActivityInput struct {
	UserID      string
	Username    string
	EventType   string
	Status      string
	Reason      string
	IP          string
	DeviceInfo  string
	TokenPrefix string
	UserAgent   string
	Detail      any
}

type connActivityState struct {
	lastIP   string
	lastSeen time.Time
}

// UserActivityTracker records high-signal user auth, invite, connection, and quota events
// with O(1) in-memory debouncing so steady traffic and retry storms never flood SQLite.
type UserActivityTracker struct {
	store      *Store
	mu         sync.Mutex
	lastConn   map[string]connActivityState
	lastDebKey map[string]time.Time
}

// NewUserActivityTracker creates a UserActivityTracker backed by Store.
func NewUserActivityTracker(store *Store) *UserActivityTracker {
	return &UserActivityTracker{
		store:      store,
		lastConn:   make(map[string]connActivityState, 64),
		lastDebKey: make(map[string]time.Time, 64),
	}
}

func truncateActivityField(s string, maxLen int) string {
	s = strings.TrimSpace(redact.Text(s))
	if len(s) > maxLen {
		return s[:maxLen]
	}
	return s
}

// safeTokenPrefix extracts a non-sensitive prefix from a raw bearer/invite string for failure diagnostics.
func safeTokenPrefix(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if len(s) > 14 {
		return s[:14] + "..."
	}
	if len(s) > 6 {
		return s[:6] + "..."
	}
	return "short"
}

// Record persists one sanitized user activity event immediately.
func (t *UserActivityTracker) Record(ctx context.Context, in UserActivityInput) {
	if t == nil || t.store == nil || t.store.writerDB == nil {
		return
	}
	if strings.TrimSpace(in.EventType) == "" {
		return
	}
	st := strings.ToLower(strings.TrimSpace(in.Status))
	if st != "ok" && st != "warn" && st != "error" {
		st = "ok"
	}
	detail := "{}"
	if in.Detail != nil {
		if b, err := json.Marshal(in.Detail); err == nil {
			detail = truncateActivityField(string(b), 1024)
		}
	}
	nowS := time.Now().UTC().Format(time.RFC3339Nano)
	_, _ = t.store.writerDB.ExecContext(ctx, `
		INSERT INTO enterprise_user_activity_log (
			user_id, username, event_type, status, reason, ip, device_info, token_prefix, user_agent, detail_json, created_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`,
		truncateActivityField(in.UserID, 64),
		truncateActivityField(in.Username, 96),
		truncateActivityField(in.EventType, 64),
		st,
		truncateActivityField(in.Reason, 96),
		truncateActivityField(in.IP, 64),
		truncateActivityField(in.DeviceInfo, 128),
		truncateActivityField(in.TokenPrefix, 32),
		truncateActivityField(in.UserAgent, 160),
		detail,
		nowS,
	)
}

// RecordDebounced records an event at most once per cooldown window for the given key.
func (t *UserActivityTracker) RecordDebounced(ctx context.Context, key string, cooldown time.Duration, in UserActivityInput) {
	if t == nil || t.store == nil {
		return
	}
	now := time.Now().UTC()
	t.mu.Lock()
	if prev, ok := t.lastDebKey[key]; ok && now.Sub(prev) < cooldown {
		t.mu.Unlock()
		return
	}
	if len(t.lastDebKey) >= activityMaxDebounceEntries {
		for k, ts := range t.lastDebKey {
			if now.Sub(ts) > 10*time.Minute {
				delete(t.lastDebKey, k)
			}
		}
	}
	t.lastDebKey[key] = now
	t.mu.Unlock()
	t.Record(ctx, in)
}

// TrackClientConnection records a client_connected event ONLY on first sight after boot,
// reconnect after >=30m idle, or client IP change — avoiding DB writes on steady traffic.
func (t *UserActivityTracker) TrackClientConnection(ctx context.Context, user *User, tok *Token, clientIP, userAgent string) {
	if t == nil || user == nil || tok == nil {
		return
	}
	now := time.Now().UTC()
	var reason string
	var detail map[string]any

	t.mu.Lock()
	prev, seen := t.lastConn[tok.ID]
	if !seen {
		reason = "session_start"
		detail = map[string]any{"label": tok.Label}
	} else if clientIP != "" && prev.lastIP != "" && prev.lastIP != clientIP {
		reason = "ip_changed"
		detail = map[string]any{"old_ip": prev.lastIP, "new_ip": clientIP, "label": tok.Label}
	} else if now.Sub(prev.lastSeen) >= activityReconnectIdleGap {
		reason = "reconnected"
		detail = map[string]any{"idle_minutes": int(now.Sub(prev.lastSeen).Minutes()), "label": tok.Label}
	}
	if len(t.lastConn) >= activityMaxTrackedConns && !seen {
		for k, v := range t.lastConn {
			if now.Sub(v.lastSeen) > 2*time.Hour {
				delete(t.lastConn, k)
			}
		}
	}
	t.lastConn[tok.ID] = connActivityState{lastIP: clientIP, lastSeen: now}
	t.mu.Unlock()

	if reason == "" {
		return
	}
	t.Record(ctx, UserActivityInput{
		UserID:      user.ID,
		Username:    user.Username,
		EventType:   "client_connected",
		Status:      "ok",
		Reason:      reason,
		IP:          clientIP,
		DeviceInfo:  tok.DeviceInfo,
		TokenPrefix: tok.TokenPrefix,
		UserAgent:   userAgent,
		Detail:      detail,
	})
}

// Prune evicts stale in-memory debounce and connection-tracking entries.
func (t *UserActivityTracker) Prune(now time.Time) {
	if t == nil {
		return
	}
	t.mu.Lock()
	for k, ts := range t.lastDebKey {
		if now.Sub(ts) > 15*time.Minute {
			delete(t.lastDebKey, k)
		}
	}
	for k, st := range t.lastConn {
		if now.Sub(st.lastSeen) > 6*time.Hour {
			delete(t.lastConn, k)
		}
	}
	t.mu.Unlock()
}
