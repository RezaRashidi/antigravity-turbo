package enterprise

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	_ "modernc.org/sqlite" // Pure-Go CGo-free SQLite driver.
)

const (
	secretKeyAuditAnchorID   = "audit_anchor_id"
	secretKeyAuditAnchorHash = "audit_anchor_hash"
)

// OpenStoreOptions controls SQLite initialization behavior for server vs lightweight CLI commands.
type OpenStoreOptions struct {
	ReadOnlyCLI bool
}

// Store encapsulates split SQLite writer/reader pools, KeyRing encryption, and hot-path atomic caches.
type Store struct {
	writerDB      *sql.DB
	readerDB      *sql.DB
	keys          *KeyRing
	dbPath        string
	readOnlyCLI   bool
	upstreamCache atomic.Pointer[[]UpstreamAccountView]
	profileCache  atomic.Pointer[map[string]*QuotaProfile]
}

// OpenStore initializes SQLite WAL with split writer (MaxOpenConns=1) and reader (MaxOpenConns=6) pools.
func OpenStore(ctx context.Context, dbPath string, keys *KeyRing) (*Store, error) {
	return OpenStoreWithOptions(ctx, dbPath, keys, OpenStoreOptions{})
}

// OpenStoreWithOptions opens enterprise.db with absolute cross-platform URI normalization and optional CLI mode.
func OpenStoreWithOptions(ctx context.Context, dbPath string, keys *KeyRing, opts OpenStoreOptions) (*Store, error) {
	if strings.TrimSpace(dbPath) == "" {
		return nil, fmt.Errorf("%w: dbPath is required", ErrInvalidInput)
	}
	if keys == nil {
		return nil, fmt.Errorf("%w: keys keyring is required", ErrInvalidInput)
	}
	absPath, err := filepath.Abs(strings.TrimSpace(dbPath))
	if err != nil {
		return nil, fmt.Errorf("enterprise.store abs path: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(absPath), 0o700); err != nil {
		return nil, fmt.Errorf("enterprise.store mkdir: %w", err)
	}

	if _, err := os.Stat(absPath); errors.Is(err, os.ErrNotExist) {
		f, cErr := os.OpenFile(absPath, os.O_CREATE|os.O_RDWR, 0o600)
		if cErr != nil {
			return nil, fmt.Errorf("enterprise.store create db: %w", cErr)
		}
		_ = f.Close()
	} else if err == nil {
		_ = os.Chmod(absPath, 0o600)
	} else {
		return nil, fmt.Errorf("enterprise.store stat db: %w", err)
	}

	writerDSN := buildSQLiteDSN(absPath, false)
	wDB, err := sql.Open("sqlite", writerDSN)
	if err != nil {
		return nil, fmt.Errorf("enterprise.store open writer: %w", err)
	}
	wDB.SetMaxOpenConns(1)
	wDB.SetMaxIdleConns(1)
	wDB.SetConnMaxLifetime(0)

	if !opts.ReadOnlyCLI {
		if err := applyWriterPragmas(ctx, wDB); err != nil {
			_ = wDB.Close()
			return nil, err
		}
		if err := runMigrations(ctx, wDB); err != nil {
			_ = wDB.Close()
			return nil, err
		}
	}

	readerDSN := buildSQLiteDSN(absPath, true)
	rDB, err := sql.Open("sqlite", readerDSN)
	if err != nil {
		_ = wDB.Close()
		return nil, fmt.Errorf("enterprise.store open reader: %w", err)
	}
	rDB.SetMaxOpenConns(6)
	rDB.SetMaxIdleConns(4)
	rDB.SetConnMaxLifetime(30 * time.Minute)
	lockSQLiteSidecars(absPath)

	return &Store{
		writerDB:    wDB,
		readerDB:    rDB,
		keys:        keys,
		dbPath:      absPath,
		readOnlyCLI: opts.ReadOnlyCLI,
	}, nil
}

func buildSQLiteDSN(absPath string, readOnly bool) string {
	slash := filepath.ToSlash(absPath)
	if !strings.HasPrefix(slash, "/") {
		// Windows drive paths (C:/...) require a leading slash in RFC 8089 file:// URIs.
		slash = "/" + slash
	}
	u := url.URL{Scheme: "file", Path: slash}
	q := url.Values{}
	q.Add("_pragma", "busy_timeout(5000)")
	q.Add("_pragma", "foreign_keys(ON)")
	q.Add("_pragma", "cache_size(-16000)")
	q.Add("_pragma", "temp_store(MEMORY)")
	q.Add("_pragma", "mmap_size(67108864)")
	if readOnly {
		q.Set("mode", "ro")
		q.Add("_pragma", "query_only(ON)")
	} else {
		q.Set("_txlock", "immediate")
		q.Add("_pragma", "journal_mode(WAL)")
		q.Add("_pragma", "synchronous(NORMAL)")
		q.Add("_pragma", "secure_delete(FAST)")
		q.Add("_pragma", "journal_size_limit(67108864)")
	}
	u.RawQuery = q.Encode()
	return u.String()
}

func applyWriterPragmas(ctx context.Context, db *sql.DB) error {
	pragmas := []string{
		"PRAGMA journal_mode = WAL;",
		"PRAGMA synchronous = NORMAL;",
		"PRAGMA busy_timeout = 5000;",
		"PRAGMA foreign_keys = ON;",
		"PRAGMA secure_delete = FAST;",
		"PRAGMA journal_size_limit = 67108864;",
		"PRAGMA cache_size = -16000;",
		"PRAGMA temp_store = MEMORY;",
		"PRAGMA mmap_size = 67108864;",
	}
	for _, p := range pragmas {
		if _, err := db.ExecContext(ctx, p); err != nil {
			return fmt.Errorf("enterprise.store pragma %q: %w", p, err)
		}
	}
	return nil
}

func lockSQLiteSidecars(dbPath string) {
	for _, suf := range []string{"", "-wal", "-shm"} {
		_ = os.Chmod(dbPath+suf, 0o600)
	}
}

// KeyRing returns the associated KeyRing.
func (s *Store) KeyRing() *KeyRing { return s.keys }

// Close cleanly checkpoints WAL (for server mode) and closes both reader and writer pools.
func (s *Store) Close() error {
	return s.CloseWithOptions(true)
}

// CloseWithOptions closes reader and writer pools; skipTruncateCheckpoint avoids blocking a sibling worker during zero-downtime handoff.
func (s *Store) CloseWithOptions(truncateCheckpoint bool) error {
	var firstErr error
	if s.readerDB != nil {
		if err := s.readerDB.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	if s.writerDB != nil {
		if !s.readOnlyCLI && truncateCheckpoint {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			_, _ = s.writerDB.ExecContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE);")
			cancel()
		}
		if err := s.writerDB.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// CheckpointWAL runs a non-blocking passive WAL checkpoint bounded by journal_size_limit.
func (s *Store) CheckpointWAL(ctx context.Context) error {
	_, err := s.writerDB.ExecContext(ctx, "PRAGMA wal_checkpoint(PASSIVE);")
	lockSQLiteSidecars(s.dbPath)
	return err
}

// PruneRetention deletes old ledger rows, expired sessions, and old audit rows while preserving an integrity anchor.
func (s *Store) PruneRetention(ctx context.Context, retentionDays int) error {
	if retentionDays <= 0 {
		retentionDays = 90
	}
	now := time.Now().UTC()
	cutoff := now.AddDate(0, 0, -retentionDays).Format(time.RFC3339)
	auditDays := retentionDays
	if auditDays < 90 {
		auditDays = 90
	}
	auditCutoff := now.AddDate(0, 0, -auditDays).Format(time.RFC3339)

	tx, err := s.writerDB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `DELETE FROM enterprise_usage_ledger WHERE created_at < ?`, cutoff); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM enterprise_user_activity_log WHERE created_at < ?`, cutoff); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM enterprise_sessions WHERE expires_at < ?`, now.Format(time.RFC3339)); err != nil {
		return err
	}

	// Prune aged audit entries atomically while anchoring the last pruned entry_hash so VerifyAuditChain stays valid.
	var anchorID int64
	var anchorHash string
	err = tx.QueryRowContext(ctx, `
		SELECT id, entry_hash FROM enterprise_audit_log
		WHERE created_at < ? ORDER BY id DESC LIMIT 1
	`, auditCutoff).Scan(&anchorID, &anchorHash)
	if err == nil && anchorID > 0 && anchorHash != "" {
		if _, dErr := tx.ExecContext(ctx, `DELETE FROM enterprise_audit_log WHERE id <= ?`, anchorID); dErr != nil {
			return dErr
		}
		nowS := now.Format(time.RFC3339)
		if idEnc, eErr := s.keys.Encrypt(DomainUpstreamEnc, []byte(fmt.Sprintf("%d", anchorID))); eErr == nil {
			_, _ = tx.ExecContext(ctx, `
				INSERT INTO enterprise_secrets (key, value_enc, updated_at) VALUES (?, ?, ?)
				ON CONFLICT(key) DO UPDATE SET value_enc = excluded.value_enc, updated_at = excluded.updated_at
			`, secretKeyAuditAnchorID, idEnc, nowS)
		}
		if hashEnc, eErr := s.keys.Encrypt(DomainUpstreamEnc, []byte(anchorHash)); eErr == nil {
			_, _ = tx.ExecContext(ctx, `
				INSERT INTO enterprise_secrets (key, value_enc, updated_at) VALUES (?, ?, ?)
				ON CONFLICT(key) DO UPDATE SET value_enc = excluded.value_enc, updated_at = excluded.updated_at
			`, secretKeyAuditAnchorHash, hashEnc, nowS)
		}
	}
	return tx.Commit()
}

// GetConfig loads enterprise_config or returns DefaultConfig when not initialized yet.
func (s *Store) GetConfig(ctx context.Context) (Config, error) {
	cfg := DefaultConfig()
	var cfgJSON, passHash, totpEnc, recJSON, upd string
	var lastStep int64
	err := s.readerDB.QueryRowContext(ctx, `
		SELECT config_json, admin_pass_hash, admin_totp_secret_enc, admin_last_totp_step, admin_recovery_hashes_json, updated_at
		FROM enterprise_config WHERE id = 1
	`).Scan(&cfgJSON, &passHash, &totpEnc, &lastStep, &recJSON, &upd)
	if errors.Is(err, sql.ErrNoRows) {
		return cfg, nil
	}
	if err != nil {
		return cfg, fmt.Errorf("enterprise.store get_config: %w", err)
	}
	if err := json.Unmarshal([]byte(cfgJSON), &cfg); err != nil {
		return cfg, fmt.Errorf("enterprise.store decode_config: %w", err)
	}
	cfg.AdminPassHash = passHash
	cfg.AdminTOTPSecretEnc = totpEnc
	cfg.AdminTOTPEnabled = strings.TrimSpace(totpEnc) != ""
	cfg.AdminLastTOTPStep = lastStep
	_ = json.Unmarshal([]byte(recJSON), &cfg.AdminRecoveryHashes)
	if t, tErr := time.Parse(time.RFC3339, upd); tErr == nil {
		cfg.UpdatedAt = t
	}
	if cfg.Port <= 0 {
		cfg.Port = DefaultPort
	}
	if strings.TrimSpace(cfg.BindIP) == "" {
		cfg.BindIP = DefaultBindIP
	}
	if cfg.Baseline.DefaultModelQuotas == nil {
		cfg.Baseline.DefaultModelQuotas = map[string]ModelQuotaRule{}
	}
	if strings.TrimSpace(cfg.ProxyMode) == "" {
		cfg.ProxyMode = "direct"
	}
	if strings.TrimSpace(cfg.LogLevel) == "" {
		cfg.LogLevel = "info"
	}
	if cfg.MaxStreamsPerUpstream <= 0 {
		cfg.MaxStreamsPerUpstream = defaultMaxStreamsPerUpstream
	}
	return cfg, nil
}

// SetSecret encrypts and stores a named server secret (or deletes it when raw is empty).
func (s *Store) SetSecret(ctx context.Context, key, raw string) error {
	k := strings.TrimSpace(key)
	if k == "" {
		return ErrInvalidInput
	}
	if raw == "" {
		_, err := s.writerDB.ExecContext(ctx, `DELETE FROM enterprise_secrets WHERE key = ?`, k)
		return err
	}
	b := []byte(raw)
	defer clear(b)
	enc, err := s.keys.Encrypt(DomainUpstreamEnc, b)
	if err != nil {
		return fmt.Errorf("encrypt secret %s: %w", k, err)
	}
	_, err = s.writerDB.ExecContext(ctx, `
		INSERT INTO enterprise_secrets (key, value_enc, updated_at) VALUES (?, ?, ?)
		ON CONFLICT(key) DO UPDATE SET value_enc = excluded.value_enc, updated_at = excluded.updated_at
	`, k, enc, time.Now().UTC().Format(time.RFC3339))
	return err
}

// GetSecret retrieves and decrypts a named server secret as zeroable SecretBytes (callers MUST Clear()).
func (s *Store) GetSecret(ctx context.Context, key string) (SecretBytes, error) {
	var enc string
	err := s.readerDB.QueryRowContext(ctx, `SELECT value_enc FROM enterprise_secrets WHERE key = ?`, strings.TrimSpace(key)).Scan(&enc)
	if errors.Is(err, sql.ErrNoRows) || strings.TrimSpace(enc) == "" {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return s.keys.Decrypt(DomainUpstreamEnc, enc)
}

func validateCIDRList(entries []string) error {
	for _, raw := range entries {
		e := strings.TrimSpace(raw)
		if e == "" {
			continue
		}
		if strings.Contains(e, "/") {
			if _, _, err := net.ParseCIDR(e); err != nil {
				return fmt.Errorf("%w: invalid CIDR %q", ErrInvalidInput, e)
			}
		} else if net.ParseIP(e) == nil {
			return fmt.Errorf("%w: invalid IP %q", ErrInvalidInput, e)
		}
	}
	return nil
}

// SaveConfig validates CIDR allowlists and persists enterprise_config atomically.
func (s *Store) SaveConfig(ctx context.Context, cfg Config) error {
	if err := validateCIDRList(cfg.TrustedProxyCIDRs); err != nil {
		return err
	}
	if err := validateCIDRList(cfg.AdminAllowedCIDRs); err != nil {
		return err
	}
	now := time.Now().UTC()
	cfg.UpdatedAt = now
	if cfg.Baseline.DefaultModelQuotas == nil {
		cfg.Baseline.DefaultModelQuotas = map[string]ModelQuotaRule{}
	}
	cfgBytes, err := json.Marshal(cfg)
	if err != nil {
		return fmt.Errorf("enterprise.store encode_config: %w", err)
	}
	recBytes, err := json.Marshal(cfg.AdminRecoveryHashes)
	if err != nil {
		recBytes = []byte("[]")
	}
	_, err = s.writerDB.ExecContext(ctx, `
		INSERT INTO enterprise_config (id, config_json, admin_pass_hash, admin_totp_secret_enc, admin_last_totp_step, admin_recovery_hashes_json, updated_at)
		VALUES (1, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			config_json = excluded.config_json,
			admin_pass_hash = excluded.admin_pass_hash,
			admin_totp_secret_enc = excluded.admin_totp_secret_enc,
			admin_last_totp_step = excluded.admin_last_totp_step,
			admin_recovery_hashes_json = excluded.admin_recovery_hashes_json,
			updated_at = excluded.updated_at
	`, string(cfgBytes), cfg.AdminPassHash, cfg.AdminTOTPSecretEnc, cfg.AdminLastTOTPStep, string(recBytes), now.Format(time.RFC3339))
	if err != nil {
		return fmt.Errorf("enterprise.store save_config: %w", err)
	}
	return nil
}

// UpdateAdminLastTOTPStep atomically advances the replay-protection step and reports whether this caller won the step.
func (s *Store) UpdateAdminLastTOTPStep(ctx context.Context, step int64) (bool, error) {
	res, err := s.writerDB.ExecContext(ctx, `UPDATE enterprise_config SET admin_last_totp_step = ? WHERE id = 1 AND admin_last_totp_step < ?`, step, step)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n == 1, nil
}
