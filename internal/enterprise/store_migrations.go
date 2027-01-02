package enterprise

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
)

func runMigrations(ctx context.Context, db *sql.DB) error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS enterprise_config (
			id INTEGER PRIMARY KEY CHECK (id = 1),
			config_json TEXT NOT NULL,
			admin_pass_hash TEXT NOT NULL DEFAULT '',
			admin_totp_secret_enc TEXT NOT NULL DEFAULT '',
			admin_last_totp_step INTEGER NOT NULL DEFAULT 0,
			admin_recovery_hashes_json TEXT NOT NULL DEFAULT '[]',
			updated_at TEXT NOT NULL
		);`,
		`CREATE TABLE IF NOT EXISTS enterprise_users (
			id TEXT PRIMARY KEY,
			username TEXT NOT NULL UNIQUE,
			display_name TEXT NOT NULL,
			password_hash TEXT NOT NULL,
			totp_secret_enc TEXT NOT NULL DEFAULT '',
			totp_enabled INTEGER NOT NULL DEFAULT 0,
			last_totp_step INTEGER NOT NULL DEFAULT 0,
			must_change_password INTEGER NOT NULL DEFAULT 0,
			status TEXT NOT NULL DEFAULT 'active',
			use_baseline INTEGER NOT NULL DEFAULT 1,
			priority REAL NOT NULL DEFAULT 1.0,
			can_use_reserve INTEGER NOT NULL DEFAULT 0,
			allowed_cidrs_json TEXT NOT NULL DEFAULT '[]',
			quota_override_json TEXT NOT NULL DEFAULT '{}',
			allowed_models_json TEXT NOT NULL DEFAULT '[]',
			model_quotas_json TEXT NOT NULL DEFAULT '{}',
			max_concurrent_streams INTEGER NOT NULL DEFAULT 0,
			max_active_tokens INTEGER NOT NULL DEFAULT 5,
			notes TEXT NOT NULL DEFAULT '',
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL
		);`,
		`CREATE TABLE IF NOT EXISTS enterprise_tokens (
			id TEXT PRIMARY KEY,
			user_id TEXT NOT NULL REFERENCES enterprise_users(id) ON DELETE CASCADE,
			label TEXT NOT NULL,
			token_prefix TEXT NOT NULL,
			token_hash TEXT NOT NULL UNIQUE,
			scope TEXT NOT NULL DEFAULT 'client_api',
			expires_at TEXT,
			revoked_at TEXT,
			last_used_at TEXT,
			last_ip TEXT NOT NULL DEFAULT '',
			last_subnet24 TEXT NOT NULL DEFAULT '',
			device_info TEXT NOT NULL DEFAULT '',
			created_at TEXT NOT NULL
		);`,
		`CREATE TABLE IF NOT EXISTS enterprise_quota_adjustments (
			id TEXT PRIMARY KEY,
			user_id TEXT NOT NULL REFERENCES enterprise_users(id) ON DELETE CASCADE,
			family TEXT NOT NULL DEFAULT 'all',
			window TEXT NOT NULL,
			model_id TEXT NOT NULL DEFAULT '',
			delta_tokens INTEGER NOT NULL DEFAULT 0,
			kind TEXT NOT NULL,
			reason TEXT NOT NULL DEFAULT '',
			expires_at TEXT,
			revoked_at TEXT,
			created_by TEXT NOT NULL DEFAULT 'admin',
			created_at TEXT NOT NULL
		);`,
		`CREATE TABLE IF NOT EXISTS enterprise_usage_ledger (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			user_id TEXT NOT NULL REFERENCES enterprise_users(id) ON DELETE CASCADE,
			token_id TEXT NOT NULL DEFAULT '',
			model_id TEXT NOT NULL,
			family TEXT NOT NULL,
			input_tokens INTEGER NOT NULL DEFAULT 0,
			cache_read_tokens INTEGER NOT NULL DEFAULT 0,
			output_tokens INTEGER NOT NULL DEFAULT 0,
			thoughts_tokens INTEGER NOT NULL DEFAULT 0,
			effective_tokens INTEGER NOT NULL DEFAULT 0,
			cost_usd_display REAL NOT NULL DEFAULT 0,
			upstream_account TEXT NOT NULL DEFAULT '',
			status_code INTEGER NOT NULL DEFAULT 200,
			created_at TEXT NOT NULL
		);`,
		`CREATE TABLE IF NOT EXISTS enterprise_sessions (
			id_hash TEXT PRIMARY KEY,
			principal_type TEXT NOT NULL,
			principal_id TEXT NOT NULL,
			username TEXT NOT NULL,
			csrf_token TEXT NOT NULL,
			ip TEXT NOT NULL DEFAULT '',
			user_agent_hash TEXT NOT NULL DEFAULT '',
			last_seen_at TEXT NOT NULL,
			expires_at TEXT NOT NULL,
			created_at TEXT NOT NULL
		);`,
		`CREATE TABLE IF NOT EXISTS enterprise_audit_log (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			actor TEXT NOT NULL,
			action TEXT NOT NULL,
			target_user TEXT NOT NULL DEFAULT '',
			detail_json TEXT NOT NULL DEFAULT '{}',
			ip TEXT NOT NULL DEFAULT '',
			prev_hash TEXT NOT NULL,
			entry_hash TEXT NOT NULL,
			created_at TEXT NOT NULL
		);`,
		`CREATE TABLE IF NOT EXISTS enterprise_upstream_accounts (
			id TEXT PRIMARY KEY,
			email TEXT NOT NULL UNIQUE,
			label TEXT NOT NULL DEFAULT '',
			tier TEXT NOT NULL DEFAULT '',
			plan TEXT NOT NULL DEFAULT '',
			project_id TEXT NOT NULL DEFAULT '',
			client_id TEXT NOT NULL DEFAULT '',
			auth_method TEXT NOT NULL DEFAULT '',
			access_token_enc TEXT NOT NULL DEFAULT '',
			refresh_token_enc TEXT NOT NULL DEFAULT '',
			token_expiry TEXT NOT NULL DEFAULT '',
			enabled INTEGER NOT NULL DEFAULT 1,
			priority INTEGER NOT NULL DEFAULT 100,
			license_status TEXT NOT NULL DEFAULT 'ok',
			license_message TEXT NOT NULL DEFAULT '',
			quotas_json TEXT NOT NULL DEFAULT '[]',
			models_json TEXT NOT NULL DEFAULT '[]',
			last_refresh_at TEXT,
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL
		);`,
		`CREATE TABLE IF NOT EXISTS enterprise_secrets (
			key TEXT PRIMARY KEY,
			value_enc TEXT NOT NULL DEFAULT '',
			updated_at TEXT NOT NULL
		);`,
		`CREATE TABLE IF NOT EXISTS enterprise_quota_profiles (
			id TEXT PRIMARY KEY,
			name TEXT NOT NULL UNIQUE,
			description TEXT NOT NULL DEFAULT '',
			is_default INTEGER NOT NULL DEFAULT 0,
			limit_5h_tokens INTEGER NOT NULL DEFAULT 0,
			limit_weekly_tokens INTEGER NOT NULL DEFAULT 0,
			max_concurrent_streams INTEGER NOT NULL DEFAULT 2,
			max_output_tokens_cap INTEGER NOT NULL DEFAULT 16384,
			allowed_models_json TEXT NOT NULL DEFAULT '["*"]',
			model_quotas_json TEXT NOT NULL DEFAULT '{}',
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL
		);`,
		`CREATE TABLE IF NOT EXISTS enterprise_invites (
			id TEXT PRIMARY KEY,
			user_id TEXT NOT NULL REFERENCES enterprise_users(id) ON DELETE CASCADE,
			code_prefix TEXT NOT NULL,
			code_hash TEXT NOT NULL UNIQUE,
			label TEXT NOT NULL DEFAULT 'invite',
			token_ttl_days INTEGER NOT NULL DEFAULT 90,
			expires_at TEXT NOT NULL,
			consumed_at TEXT,
			consumed_ip TEXT NOT NULL DEFAULT '',
			consumed_device TEXT NOT NULL DEFAULT '',
			issued_token_id TEXT NOT NULL DEFAULT '',
			revoked_at TEXT,
			created_by TEXT NOT NULL DEFAULT 'admin',
			created_at TEXT NOT NULL
		);`,
		`CREATE TABLE IF NOT EXISTS enterprise_upstream_quota_snapshots (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			account_id TEXT NOT NULL,
			email TEXT NOT NULL DEFAULT '',
			family TEXT NOT NULL,
			window TEXT NOT NULL,
			remaining_frac REAL NOT NULL,
			reset_at TEXT NOT NULL DEFAULT '',
			sum_input_tokens INTEGER NOT NULL DEFAULT 0,
			sum_cached_tokens INTEGER NOT NULL DEFAULT 0,
			sum_uncached_tokens INTEGER NOT NULL DEFAULT 0,
			sum_output_tokens INTEGER NOT NULL DEFAULT 0,
			sum_thoughts_tokens INTEGER NOT NULL DEFAULT 0,
			sum_effective_tokens INTEGER NOT NULL DEFAULT 0,
			request_count INTEGER NOT NULL DEFAULT 0,
			model_mix_json TEXT NOT NULL DEFAULT '{}',
			recorded_at TEXT NOT NULL
		);`,
		`CREATE TABLE IF NOT EXISTS enterprise_user_activity_log (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			user_id TEXT NOT NULL DEFAULT '',
			username TEXT NOT NULL DEFAULT '',
			event_type TEXT NOT NULL,
			status TEXT NOT NULL DEFAULT 'ok',
			reason TEXT NOT NULL DEFAULT '',
			ip TEXT NOT NULL DEFAULT '',
			device_info TEXT NOT NULL DEFAULT '',
			token_prefix TEXT NOT NULL DEFAULT '',
			user_agent TEXT NOT NULL DEFAULT '',
			detail_json TEXT NOT NULL DEFAULT '{}',
			created_at TEXT NOT NULL
		);`,
		`CREATE INDEX IF NOT EXISTS idx_tokens_hash ON enterprise_tokens(token_hash);`,
		`CREATE INDEX IF NOT EXISTS idx_tokens_user ON enterprise_tokens(user_id);`,
		`CREATE INDEX IF NOT EXISTS idx_invites_hash ON enterprise_invites(code_hash);`,
		`CREATE INDEX IF NOT EXISTS idx_invites_user ON enterprise_invites(user_id, created_at DESC);`,
		`CREATE INDEX IF NOT EXISTS idx_upsnap_acc_fam ON enterprise_upstream_quota_snapshots(account_id, family, window, recorded_at DESC);`,
		`CREATE INDEX IF NOT EXISTS idx_ledger_user_time ON enterprise_usage_ledger(user_id, created_at DESC, model_id, effective_tokens);`,
		`CREATE INDEX IF NOT EXISTS idx_ledger_user_id ON enterprise_usage_ledger(user_id, id DESC);`,
		`CREATE INDEX IF NOT EXISTS idx_ledger_time ON enterprise_usage_ledger(created_at DESC);`,
		`CREATE INDEX IF NOT EXISTS idx_ledger_model_time ON enterprise_usage_ledger(model_id, created_at DESC);`,
		`CREATE INDEX IF NOT EXISTS idx_ledger_upstream_time ON enterprise_usage_ledger(upstream_account, created_at DESC);`,
		`CREATE INDEX IF NOT EXISTS idx_adj_user_win ON enterprise_quota_adjustments(user_id, window, expires_at, revoked_at);`,
		`CREATE INDEX IF NOT EXISTS idx_sessions_exp ON enterprise_sessions(expires_at);`,
		`CREATE INDEX IF NOT EXISTS idx_audit_time ON enterprise_audit_log(created_at DESC);`,
		`CREATE INDEX IF NOT EXISTS idx_uact_time ON enterprise_user_activity_log(created_at DESC);`,
		`CREATE INDEX IF NOT EXISTS idx_uact_user_time ON enterprise_user_activity_log(user_id, created_at DESC);`,
		`CREATE INDEX IF NOT EXISTS idx_uact_status_time ON enterprise_user_activity_log(status, created_at DESC);`,
		`CREATE INDEX IF NOT EXISTS idx_uact_event_time ON enterprise_user_activity_log(event_type, created_at DESC);`,
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("enterprise.store migrate begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	for _, stmt := range stmts {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("enterprise.store migrate exec: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	// Idempotent additive column migrations for existing databases.
	addCols := []string{
		`ALTER TABLE enterprise_users ADD COLUMN quota_profile_id TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE enterprise_users ADD COLUMN anchor_upstream_id TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE enterprise_quota_profiles ADD COLUMN counting_mode TEXT NOT NULL DEFAULT 'cache90'`,
		`ALTER TABLE enterprise_quota_profiles ADD COLUMN family_pools_json TEXT NOT NULL DEFAULT '{}'`,
		`ALTER TABLE enterprise_quota_profiles ADD COLUMN group_rules_json TEXT NOT NULL DEFAULT '{}'`,
		`ALTER TABLE enterprise_upstream_accounts ADD COLUMN catalog_json TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE enterprise_upstream_accounts ADD COLUMN cooldown_until TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE enterprise_usage_ledger ADD COLUMN uncached_input_tokens INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE enterprise_usage_ledger ADD COLUMN cache_creation_tokens INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE enterprise_usage_ledger ADD COLUMN cache_hit_pct REAL NOT NULL DEFAULT 0`,
		`ALTER TABLE enterprise_usage_ledger ADD COLUMN cache_status TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE enterprise_usage_ledger ADD COLUMN cache_savings_usd REAL NOT NULL DEFAULT 0`,
		`ALTER TABLE enterprise_usage_ledger ADD COLUMN ttft_ms INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE enterprise_usage_ledger ADD COLUMN duration_ms INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE enterprise_usage_ledger ADD COLUMN tok_per_sec REAL NOT NULL DEFAULT 0`,
		`ALTER TABLE enterprise_usage_ledger ADD COLUMN cascade_hash TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE enterprise_usage_ledger ADD COLUMN aborted INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE enterprise_usage_ledger ADD COLUMN client_ip TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE enterprise_usage_ledger ADD COLUMN upstream_account_id TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE enterprise_usage_ledger ADD COLUMN upstream_5h_rem_pct REAL NOT NULL DEFAULT -1`,
		`ALTER TABLE enterprise_usage_ledger ADD COLUMN upstream_week_rem_pct REAL NOT NULL DEFAULT -1`,
		`ALTER TABLE enterprise_usage_ledger ADD COLUMN decode_tok_per_sec REAL NOT NULL DEFAULT 0`,
		`ALTER TABLE enterprise_usage_ledger ADD COLUMN concurrent_at_start INTEGER NOT NULL DEFAULT 0`,
	}
	for _, q := range addCols {
		_, _ = db.ExecContext(ctx, q)
	}
	migrateUsageSpeedTelemetry(ctx, db)
	return nil
}

// ReencryptAllSecrets re-seals all AES-GCM encrypted columns under the KeyRing's active key version atomically.
func (s *Store) ReencryptAllSecrets(ctx context.Context) (int, error) {
	tx, err := s.writerDB.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	updated := 0

	reencrypt := func(domain, enc string) (string, bool, error) {
		if strings.TrimSpace(enc) == "" {
			return "", false, nil
		}
		pt, err := s.keys.Decrypt(domain, enc)
		if err != nil {
			return "", false, err
		}
		defer pt.Clear()
		next, err := s.keys.Encrypt(domain, pt)
		if err != nil {
			return "", false, err
		}
		return next, true, nil
	}

	var admTOTP string
	if err := tx.QueryRowContext(ctx, `SELECT admin_totp_secret_enc FROM enterprise_config WHERE id = 1`).Scan(&admTOTP); err == nil && admTOTP != "" {
		next, ok, err := reencrypt(DomainTOTPEnc, admTOTP)
		if err != nil {
			return 0, err
		}
		if ok {
			if _, err := tx.ExecContext(ctx, `UPDATE enterprise_config SET admin_totp_secret_enc = ? WHERE id = 1`, next); err != nil {
				return 0, err
			}
			updated++
		}
	}

	type kv struct{ k, v, v2 string }
	var userRows []kv
	if rows, err := tx.QueryContext(ctx, `SELECT id, totp_secret_enc FROM enterprise_users WHERE totp_secret_enc != ''`); err == nil {
		for rows.Next() {
			var r kv
			if rows.Scan(&r.k, &r.v) == nil {
				userRows = append(userRows, r)
			}
		}
		_ = rows.Close()
	}
	for _, r := range userRows {
		next, ok, err := reencrypt(DomainTOTPEnc, r.v)
		if err != nil {
			return 0, err
		}
		if ok {
			if _, err := tx.ExecContext(ctx, `UPDATE enterprise_users SET totp_secret_enc = ? WHERE id = ?`, next, r.k); err != nil {
				return 0, err
			}
			updated++
		}
	}

	var upRows []kv
	if rows, err := tx.QueryContext(ctx, `SELECT id, access_token_enc, refresh_token_enc FROM enterprise_upstream_accounts`); err == nil {
		for rows.Next() {
			var r kv
			if rows.Scan(&r.k, &r.v, &r.v2) == nil {
				upRows = append(upRows, r)
			}
		}
		_ = rows.Close()
	}
	for _, r := range upRows {
		n1, ok1, err := reencrypt(DomainUpstreamEnc, r.v)
		if err != nil {
			return 0, err
		}
		n2, ok2, err := reencrypt(DomainUpstreamEnc, r.v2)
		if err != nil {
			return 0, err
		}
		if ok1 || ok2 {
			if !ok1 {
				n1 = r.v
			}
			if !ok2 {
				n2 = r.v2
			}
			if _, err := tx.ExecContext(ctx, `UPDATE enterprise_upstream_accounts SET access_token_enc = ?, refresh_token_enc = ? WHERE id = ?`, n1, n2, r.k); err != nil {
				return 0, err
			}
			updated++
		}
	}

	var secRows []kv
	if rows, err := tx.QueryContext(ctx, `SELECT key, value_enc FROM enterprise_secrets WHERE value_enc != ''`); err == nil {
		for rows.Next() {
			var r kv
			if rows.Scan(&r.k, &r.v) == nil {
				secRows = append(secRows, r)
			}
		}
		_ = rows.Close()
	}
	for _, r := range secRows {
		next, ok, err := reencrypt(DomainUpstreamEnc, r.v)
		if err != nil {
			return 0, err
		}
		if ok {
			if _, err := tx.ExecContext(ctx, `UPDATE enterprise_secrets SET value_enc = ? WHERE key = ?`, next, r.k); err != nil {
				return 0, err
			}
			updated++
		}
	}

	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return updated, nil
}
