package enterprise

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/RezaRashidi/antigravity-suite-manager/internal/netprobe"
)

const auditGenesisHash = "0000000000000000000000000000000000000000000000000000000000000000"

// AuditLogger appends tamper-evident hash-chained audit records and dispatches optional
// dial-time SSRF-protected, rate-debounced webhook security alerts asynchronously.
type AuditLogger struct {
	store       *Store
	mu          sync.Mutex
	httpClient  *http.Client
	webhookSem  chan struct{}
	webhookMu   sync.Mutex
	lastWebhook map[string]time.Time
}

// NewAuditLogger constructs an AuditLogger with a dial-time SSRF-hardened non-redirecting HTTP client.
func NewAuditLogger(store *Store) *AuditLogger {
	tr := &http.Transport{
		DialContext:         netprobe.NewSafeDialContext(netprobe.SafeDialOptions{Timeout: 5 * time.Second}),
		MaxIdleConns:        8,
		MaxIdleConnsPerHost: 4,
		IdleConnTimeout:     60 * time.Second,
	}
	return &AuditLogger{
		store: store,
		httpClient: &http.Client{
			Timeout:   5 * time.Second,
			Transport: tr,
			CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
		webhookSem:  make(chan struct{}, 4),
		lastWebhook: make(map[string]time.Time, 16),
	}
}

// Close releases idle HTTP transport connections cleanly on shutdown.
func (a *AuditLogger) Close() {
	if a != nil && a.httpClient != nil {
		a.httpClient.CloseIdleConnections()
	}
}

func computeAuditHash(prevHash, ts, actor, action, target, detailJSON, ip string) string {
	h := sha256.New()
	for _, s := range []string{prevHash, ts, actor, action, target, detailJSON, ip} {
		fmt.Fprintf(h, "%d:%s|", len(s), s)
	}
	return hex.EncodeToString(h.Sum(nil))
}

func computeAuditHashLegacy(prevHash, ts, actor, action, target, detailJSON, ip string) string {
	h := sha256.New()
	for i, s := range []string{prevHash, ts, actor, action, target, detailJSON, ip} {
		if i > 0 {
			h.Write([]byte{'|'})
		}
		h.Write([]byte(s))
	}
	return hex.EncodeToString(h.Sum(nil))
}

// Append writes one hash-chained audit log entry atomically.
func (a *AuditLogger) Append(ctx context.Context, actor, action, targetUser, ip string, detail any) error {
	if a == nil || a.store == nil {
		return nil
	}
	detailStr := "{}"
	if detail != nil {
		if b, err := json.Marshal(detail); err == nil {
			detailStr = string(b)
		}
	}
	ts := time.Now().UTC().Format(time.RFC3339Nano)

	a.mu.Lock()
	defer a.mu.Unlock()

	tx, err := a.store.writerDB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	prevHash := auditGenesisHash
	var last string
	if err := tx.QueryRowContext(ctx, `SELECT entry_hash FROM enterprise_audit_log ORDER BY id DESC LIMIT 1`).Scan(&last); err == nil && last != "" {
		prevHash = last
	} else if anchorHash, gErr := a.store.GetSecret(ctx, secretKeyAuditAnchorHash); gErr == nil && len(anchorHash) > 0 {
		prevHash = string(anchorHash)
		anchorHash.Clear()
	}
	entryHash := computeAuditHash(prevHash, ts, actor, action, targetUser, detailStr, ip)
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO enterprise_audit_log (actor, action, target_user, detail_json, ip, prev_hash, entry_hash, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
	`, actor, action, targetUser, detailStr, ip, prevHash, entryHash, ts); err != nil {
		return err
	}
	return tx.Commit()
}

// ListAuditEntries returns the newest limit audit entries.
func (a *AuditLogger) ListAuditEntries(ctx context.Context, limit int) ([]AuditEntry, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	rows, err := a.store.readerDB.QueryContext(ctx, `
		SELECT id, actor, action, target_user, detail_json, ip, prev_hash, entry_hash, created_at
		FROM enterprise_audit_log ORDER BY id DESC LIMIT ?
	`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]AuditEntry, 0, limit)
	for rows.Next() {
		var e AuditEntry
		var ts string
		if err := rows.Scan(&e.ID, &e.Actor, &e.Action, &e.TargetUser, &e.DetailJSON, &e.IP, &e.PrevHash, &e.EntryHash, &ts); err != nil {
			return nil, err
		}
		e.CreatedAt, _ = time.Parse(time.RFC3339Nano, ts)
		out = append(out, e)
	}
	return out, rows.Err()
}

// VerifyAuditChain validates the cryptographic hash chain from the stored anchor (or genesis) to the latest entry.
func (a *AuditLogger) VerifyAuditChain(ctx context.Context) (verifiedCount int, brokenID int64, err error) {
	expectedPrev := auditGenesisHash
	if anchorHash, gErr := a.store.GetSecret(ctx, secretKeyAuditAnchorHash); gErr == nil && len(anchorHash) > 0 {
		expectedPrev = string(anchorHash)
		anchorHash.Clear()
	}
	rows, err := a.store.readerDB.QueryContext(ctx, `
		SELECT id, actor, action, target_user, detail_json, ip, prev_hash, entry_hash, created_at
		FROM enterprise_audit_log ORDER BY id ASC
	`)
	if err != nil {
		return 0, 0, err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var actor, action, target, detail, ip, prevHash, entryHash, ts string
		if err := rows.Scan(&id, &actor, &action, &target, &detail, &ip, &prevHash, &entryHash, &ts); err != nil {
			return verifiedCount, id, err
		}
		if prevHash != expectedPrev {
			return verifiedCount, id, fmt.Errorf("audit chain broken at id=%d: prev_hash mismatch", id)
		}
		want := computeAuditHash(prevHash, ts, actor, action, target, detail, ip)
		wantLegacy := computeAuditHashLegacy(prevHash, ts, actor, action, target, detail, ip)
		if entryHash != want && entryHash != wantLegacy {
			return verifiedCount, id, fmt.Errorf("audit chain tampered at id=%d: entry_hash mismatch", id)
		}
		expectedPrev = entryHash
		verifiedCount++
	}
	return verifiedCount, 0, rows.Err()
}

// SendSecurityWebhook dispatches a bounded, debounced, dial-time SSRF-validated JSON alert when webhookURL is configured.
func (a *AuditLogger) SendSecurityWebhook(webhookURL, event, summary string) {
	u := strings.TrimSpace(webhookURL)
	if u == "" || a == nil {
		return
	}
	now := time.Now()
	a.webhookMu.Lock()
	if last, ok := a.lastWebhook[event]; ok && now.Sub(last) < 30*time.Second {
		a.webhookMu.Unlock()
		return
	}
	if len(a.lastWebhook) >= 64 {
		clear(a.lastWebhook)
	}
	a.lastWebhook[event] = now
	a.webhookMu.Unlock()

	select {
	case a.webhookSem <- struct{}{}:
	default:
		return
	}
	go func() {
		defer func() { <-a.webhookSem }()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := netprobe.ValidatePublicHTTPSURL(ctx, u); err != nil {
			return
		}
		payload, _ := json.Marshal(map[string]any{
			"text":  fmt.Sprintf("[Antigravity Enterprise Security] %s: %s", event, summary),
			"event": event,
			"ts":    time.Now().UTC().Format(time.RFC3339),
		})
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(payload))
		if err != nil {
			return
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := a.httpClient.Do(req)
		if err == nil && resp != nil {
			_ = resp.Body.Close()
		}
	}()
}

// SanitizeCSVCell neutralizes spreadsheet formula injection (=, +, -, @, |, tab, CR) on CSV exports.
func SanitizeCSVCell(raw string) string {
	s := strings.ReplaceAll(raw, "\r", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	trimmed := strings.TrimLeft(s, " \t")
	if trimmed == "" {
		return s
	}
	switch trimmed[0] {
	case '=', '+', '-', '@', '|':
		return "'" + s
	default:
		if strings.HasPrefix(s, "\t") {
			return "'" + s
		}
		return s
	}
}
