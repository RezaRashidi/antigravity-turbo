package enterprise

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// UpstreamAccountView is the sanitized view of one server-managed upstream Google Ultra/Pro account.
// Raw OAuth access/refresh tokens are NEVER included in this struct.
type UpstreamAccountView struct {
	ID             string            `json:"id"`
	Email          string            `json:"email"`
	Label          string            `json:"label"`
	Tier           string            `json:"tier"`
	Plan           string            `json:"plan"`
	ProjectID      string            `json:"project_id"`
	ClientID       string            `json:"client_id"`
	AuthMethod     string            `json:"auth_method"`
	Enabled        bool              `json:"enabled"`
	Priority       int               `json:"priority"`
	LicenseStatus  string            `json:"license_status"`
	LicenseMessage string            `json:"license_message"`
	CooldownUntil  *time.Time        `json:"cooldown_until,omitempty"`
	Quotas         []QuotaBucketView `json:"quotas"`
	Models         []string          `json:"models"`
	ModelCount     int               `json:"model_count"`
	LastRefreshAt  *time.Time        `json:"last_refresh_at,omitempty"`
	CreatedAt      time.Time         `json:"created_at"`
	UpdatedAt      time.Time         `json:"updated_at"`
}

// UpstreamAccountSecret holds decrypted OAuth tokens strictly in memory for outbound Google calls.
type UpstreamAccountSecret struct {
	View         UpstreamAccountView
	AccessToken  SecretBytes
	RefreshToken SecretBytes
	TokenExpiry  time.Time
}

// Clear zeroes decrypted OAuth token bytes in memory.
func (u *UpstreamAccountSecret) Clear() {
	if u == nil {
		return
	}
	u.AccessToken.Clear()
	u.RefreshToken.Clear()
}

// UpsertUpstreamInput carries parameters for adding or updating an isolated upstream account.
type UpsertUpstreamInput struct {
	Email        string
	Label        string
	Tier         string
	Plan         string
	ProjectID    string
	ClientID     string
	AuthMethod   string
	AccessToken  string
	RefreshToken string
	TokenExpiry  time.Time
	Enabled      bool
	Priority     int
}

// UpsertUpstreamAccount encrypts tokens with HKDF(DomainUpstreamEnc) AES-256-GCM and stores the account in enterprise.db.
func (s *Store) UpsertUpstreamAccount(ctx context.Context, in UpsertUpstreamInput) (*UpstreamAccountView, error) {
	email := strings.ToLower(strings.TrimSpace(in.Email))
	if email == "" || !strings.Contains(email, "@") {
		return nil, fmt.Errorf("%w: valid Google account email required", ErrInvalidInput)
	}
	if strings.TrimSpace(in.AccessToken) == "" && strings.TrimSpace(in.RefreshToken) == "" {
		return nil, fmt.Errorf("%w: access_token or refresh_token required", ErrInvalidInput)
	}
	var accEnc, refEnc string
	var err error
	if strings.TrimSpace(in.AccessToken) != "" {
		accEnc, err = s.keys.Encrypt(DomainUpstreamEnc, []byte(strings.TrimSpace(in.AccessToken)))
		if err != nil {
			return nil, fmt.Errorf("enterprise.upstream encrypt access: %w", err)
		}
	}
	if strings.TrimSpace(in.RefreshToken) != "" {
		refEnc, err = s.keys.Encrypt(DomainUpstreamEnc, []byte(strings.TrimSpace(in.RefreshToken)))
		if err != nil {
			return nil, fmt.Errorf("enterprise.upstream encrypt refresh: %w", err)
		}
	}
	idHex, err := GenerateRandomHex(10)
	if err != nil {
		return nil, err
	}
	id := "up_" + idHex
	now := time.Now().UTC()
	nowS := now.Format(time.RFC3339)
	expS := ""
	if !in.TokenExpiry.IsZero() {
		expS = in.TokenExpiry.UTC().Format(time.RFC3339)
	}
	lbl := strings.TrimSpace(in.Label)
	if lbl == "" {
		lbl = email
	}
	if in.Priority <= 0 {
		in.Priority = 100
	}

	_, err = s.writerDB.ExecContext(ctx, `
		INSERT INTO enterprise_upstream_accounts (
			id, email, label, tier, plan, project_id, client_id, auth_method,
			access_token_enc, refresh_token_enc, token_expiry, enabled, priority,
			license_status, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'ok', ?, ?)
		ON CONFLICT(email) DO UPDATE SET
			label = CASE WHEN excluded.label != '' THEN excluded.label ELSE enterprise_upstream_accounts.label END,
			project_id = CASE WHEN excluded.project_id != '' THEN excluded.project_id ELSE enterprise_upstream_accounts.project_id END,
			client_id = CASE WHEN excluded.client_id != '' THEN excluded.client_id ELSE enterprise_upstream_accounts.client_id END,
			auth_method = CASE WHEN excluded.auth_method != '' THEN excluded.auth_method ELSE enterprise_upstream_accounts.auth_method END,
			access_token_enc = CASE WHEN excluded.access_token_enc != '' THEN excluded.access_token_enc ELSE enterprise_upstream_accounts.access_token_enc END,
			refresh_token_enc = CASE WHEN excluded.refresh_token_enc != '' THEN excluded.refresh_token_enc ELSE enterprise_upstream_accounts.refresh_token_enc END,
			token_expiry = CASE WHEN excluded.token_expiry != '' THEN excluded.token_expiry ELSE enterprise_upstream_accounts.token_expiry END,
			enabled = excluded.enabled,
			license_status = CASE WHEN excluded.enabled = 1 THEN 'ok' ELSE enterprise_upstream_accounts.license_status END,
			license_message = CASE WHEN excluded.enabled = 1 THEN '' ELSE enterprise_upstream_accounts.license_message END,
			cooldown_until = CASE WHEN excluded.enabled = 1 THEN '' ELSE enterprise_upstream_accounts.cooldown_until END,
			updated_at = excluded.updated_at
	`, id, email, lbl, strings.TrimSpace(in.Tier), strings.TrimSpace(in.Plan), strings.TrimSpace(in.ProjectID),
		strings.TrimSpace(in.ClientID), strings.TrimSpace(in.AuthMethod), accEnc, refEnc, expS,
		boolToInt(in.Enabled), in.Priority, nowS, nowS)
	if err != nil {
		return nil, fmt.Errorf("enterprise.upstream upsert: %w", err)
	}
	s.InvalidateUpstreamCache()
	return s.GetUpstreamAccountByEmail(ctx, email)
}

// InvalidateUpstreamCache clears the in-memory upstream account view snapshot.
func (s *Store) InvalidateUpstreamCache() {
	s.upstreamCache.Store(nil)
}

// ListUpstreamAccountsCached returns the cached sanitized upstream account views (0 SQLite queries on hit).
func (s *Store) ListUpstreamAccountsCached(ctx context.Context) ([]UpstreamAccountView, error) {
	if ptr := s.upstreamCache.Load(); ptr != nil {
		return *ptr, nil
	}
	list, err := s.ListUpstreamAccounts(ctx)
	if err != nil {
		return nil, err
	}
	cp := append([]UpstreamAccountView(nil), list...)
	s.upstreamCache.Store(&cp)
	return cp, nil
}

// GetUpstreamAccessOnlyByID fetches only the encrypted access token & expiry (skipping refresh_token decrypt on hot path).
func (s *Store) GetUpstreamAccessOnlyByID(ctx context.Context, id string) (SecretBytes, time.Time, error) {
	var accEnc, expS string
	err := s.readerDB.QueryRowContext(ctx, `SELECT access_token_enc, token_expiry FROM enterprise_upstream_accounts WHERE id = ?`, id).Scan(&accEnc, &expS)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, time.Time{}, ErrNotFound
		}
		return nil, time.Time{}, err
	}
	var pt SecretBytes
	if accEnc != "" {
		pt, err = s.keys.Decrypt(DomainUpstreamEnc, accEnc)
		if err != nil {
			return nil, time.Time{}, err
		}
	}
	var exp time.Time
	if expS != "" {
		exp, _ = time.Parse(time.RFC3339, expS)
	}
	return pt, exp, nil
}

func scanUpstreamView(row interface{ Scan(dest ...any) error }) (*UpstreamAccountView, string, string, string, error) {
	var v UpstreamAccountView
	var enabled int
	var accEnc, refEnc, expS, qJSON, mJSON, creS, updS, cdS string
	var lastNS sql.NullString
	err := row.Scan(
		&v.ID, &v.Email, &v.Label, &v.Tier, &v.Plan, &v.ProjectID, &v.ClientID, &v.AuthMethod,
		&accEnc, &refEnc, &expS, &enabled, &v.Priority, &v.LicenseStatus, &v.LicenseMessage,
		&cdS, &qJSON, &mJSON, &lastNS, &creS, &updS,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, "", "", "", ErrNotFound
		}
		return nil, "", "", "", err
	}
	v.Enabled = enabled != 0
	if cdS = strings.TrimSpace(cdS); cdS != "" {
		if t, tErr := time.Parse(time.RFC3339, cdS); tErr == nil {
			v.CooldownUntil = &t
		}
	}
	_ = json.Unmarshal([]byte(qJSON), &v.Quotas)
	_ = json.Unmarshal([]byte(mJSON), &v.Models)
	if v.Quotas == nil {
		v.Quotas = []QuotaBucketView{}
	}
	if v.Models == nil {
		v.Models = []string{}
	}
	v.ModelCount = len(v.Models)
	if lastNS.Valid && lastNS.String != "" {
		if t, err := time.Parse(time.RFC3339, lastNS.String); err == nil {
			v.LastRefreshAt = &t
		}
	}
	v.CreatedAt, _ = time.Parse(time.RFC3339, creS)
	v.UpdatedAt, _ = time.Parse(time.RFC3339, updS)
	return &v, accEnc, refEnc, expS, nil
}

const upstreamSelectCols = `
	id, email, label, tier, plan, project_id, client_id, auth_method,
	access_token_enc, refresh_token_enc, token_expiry, enabled, priority,
	license_status, license_message, cooldown_until, quotas_json, models_json, last_refresh_at, created_at, updated_at
`

// GetUpstreamAccountByEmail fetches one sanitized upstream account view.
func (s *Store) GetUpstreamAccountByEmail(ctx context.Context, email string) (*UpstreamAccountView, error) {
	row := s.readerDB.QueryRowContext(ctx, `SELECT `+upstreamSelectCols+` FROM enterprise_upstream_accounts WHERE email = ?`, strings.ToLower(strings.TrimSpace(email)))
	v, _, _, _, err := scanUpstreamView(row)
	return v, err
}

// GetUpstreamSecretByID fetches and decrypts OAuth credentials for one server upstream account.
func (s *Store) GetUpstreamSecretByID(ctx context.Context, id string) (*UpstreamAccountSecret, error) {
	row := s.readerDB.QueryRowContext(ctx, `SELECT `+upstreamSelectCols+` FROM enterprise_upstream_accounts WHERE id = ?`, id)
	v, accEnc, refEnc, expS, err := scanUpstreamView(row)
	if err != nil {
		return nil, err
	}
	sec := &UpstreamAccountSecret{View: *v}
	if accEnc != "" {
		if pt, dErr := s.keys.Decrypt(DomainUpstreamEnc, accEnc); dErr == nil {
			sec.AccessToken = pt
		}
	}
	if refEnc != "" {
		if pt, dErr := s.keys.Decrypt(DomainUpstreamEnc, refEnc); dErr == nil {
			sec.RefreshToken = pt
		}
	}
	if expS != "" {
		sec.TokenExpiry, _ = time.Parse(time.RFC3339, expS)
	}
	return sec, nil
}

// ListUpstreamAccounts returns all sanitized upstream accounts ordered by priority then email.
func (s *Store) ListUpstreamAccounts(ctx context.Context) ([]UpstreamAccountView, error) {
	rows, err := s.readerDB.QueryContext(ctx, `SELECT `+upstreamSelectCols+` FROM enterprise_upstream_accounts ORDER BY priority ASC, email ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]UpstreamAccountView, 0, 8)
	for rows.Next() {
		v, _, _, _, err := scanUpstreamView(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *v)
	}
	return out, rows.Err()
}

// UpdateUpstreamAccountMeta updates mutable display/enabled/priority fields.
func (s *Store) UpdateUpstreamAccountMeta(ctx context.Context, id string, label *string, enabled *bool, priority *int) error {
	nowS := time.Now().UTC().Format(time.RFC3339)
	if label != nil {
		if _, err := s.writerDB.ExecContext(ctx, `UPDATE enterprise_upstream_accounts SET label = ?, updated_at = ? WHERE id = ?`, strings.TrimSpace(*label), nowS, id); err != nil {
			return err
		}
	}
	if enabled != nil {
		if *enabled {
			if _, err := s.writerDB.ExecContext(ctx, `
				UPDATE enterprise_upstream_accounts
				SET enabled = 1, cooldown_until = '',
				    license_status = CASE WHEN license_status IN ('tos_violation','verify_required','auth_failed','no_license') THEN 'ok' ELSE license_status END,
				    license_message = CASE WHEN license_status IN ('tos_violation','verify_required','auth_failed','no_license') THEN '' ELSE license_message END,
				    updated_at = ?
				WHERE id = ?
			`, nowS, id); err != nil {
				return err
			}
		} else {
			if _, err := s.writerDB.ExecContext(ctx, `UPDATE enterprise_upstream_accounts SET enabled = 0, updated_at = ? WHERE id = ?`, nowS, id); err != nil {
				return err
			}
		}
	}
	if priority != nil && *priority > 0 {
		if _, err := s.writerDB.ExecContext(ctx, `UPDATE enterprise_upstream_accounts SET priority = ?, updated_at = ? WHERE id = ?`, *priority, nowS, id); err != nil {
			return err
		}
	}
	s.InvalidateUpstreamCache()
	return nil
}

// UpdateUpstreamTokens persists a freshly refreshed encrypted access token and expiry.
func (s *Store) UpdateUpstreamTokens(ctx context.Context, id, accessToken, clientID string, expiry time.Time) error {
	accEnc, err := s.keys.Encrypt(DomainUpstreamEnc, []byte(accessToken))
	if err != nil {
		return err
	}
	nowS := time.Now().UTC().Format(time.RFC3339)
	_, err = s.writerDB.ExecContext(ctx, `
		UPDATE enterprise_upstream_accounts
		SET access_token_enc = ?, client_id = CASE WHEN ? != '' THEN ? ELSE client_id END, token_expiry = ?, updated_at = ?
		WHERE id = ?
	`, accEnc, clientID, clientID, expiry.UTC().Format(time.RFC3339), nowS, id)
	if err == nil {
		s.InvalidateUpstreamCache()
	}
	return err
}

// SetUpstreamCooldown persists an account-wide cooldown deadline in SQLite so restarts never wipe quarantine.
func (s *Store) SetUpstreamCooldown(ctx context.Context, id string, until time.Time) error {
	cdS := ""
	if !until.IsZero() {
		cdS = until.UTC().Format(time.RFC3339)
	}
	nowS := time.Now().UTC().Format(time.RFC3339)
	_, err := s.writerDB.ExecContext(ctx, `UPDATE enterprise_upstream_accounts SET cooldown_until = ?, updated_at = ? WHERE id = ?`, cdS, nowS, id)
	if err == nil {
		s.InvalidateUpstreamCache()
	}
	return err
}

// DisableUpstreamAccountWithStatus auto-disables a quarantined upstream account (e.g. tos_violation/invalid_grant)
// and persists its restriction status and cooldown deadline atomically.
func (s *Store) DisableUpstreamAccountWithStatus(ctx context.Context, id, status, msg string, until time.Time) error {
	cdS := ""
	if !until.IsZero() {
		cdS = until.UTC().Format(time.RFC3339)
	}
	nowS := time.Now().UTC().Format(time.RFC3339)
	_, err := s.writerDB.ExecContext(ctx, `
		UPDATE enterprise_upstream_accounts
		SET enabled = 0, license_status = ?, license_message = ?, cooldown_until = ?, updated_at = ?
		WHERE id = ?
	`, status, msg, cdS, nowS, id)
	if err == nil {
		s.InvalidateUpstreamCache()
	}
	return err
}

// UpdateUpstreamTelemetry persists refreshed tier, plan, project, health, quotas, and models.
func (s *Store) UpdateUpstreamTelemetry(ctx context.Context, id, tier, plan, projectID, status, msg string, quotas []QuotaBucketView, models []string) error {
	nowS := time.Now().UTC().Format(time.RFC3339)
	qB, _ := json.Marshal(quotas)
	mB, _ := json.Marshal(models)
	_, err := s.writerDB.ExecContext(ctx, `
		UPDATE enterprise_upstream_accounts SET
			tier = CASE WHEN ? != '' THEN ? ELSE tier END,
			plan = CASE WHEN ? != '' THEN ? ELSE plan END,
			project_id = CASE WHEN ? != '' THEN ? ELSE project_id END,
			license_status = ?, license_message = ?,
			cooldown_until = CASE WHEN ? = 'ok' THEN '' ELSE cooldown_until END,
			quotas_json = ?, models_json = ?,
			last_refresh_at = ?, updated_at = ?
		WHERE id = ?
	`, tier, tier, plan, plan, projectID, projectID, status, msg, status, string(qB), string(mB), nowS, nowS, id)
	if err == nil {
		s.InvalidateUpstreamCache()
	}
	return err
}

// DeleteUpstreamAccount removes an upstream Google account from the isolated server pool.
func (s *Store) DeleteUpstreamAccount(ctx context.Context, id string) error {
	res, err := s.writerDB.ExecContext(ctx, `DELETE FROM enterprise_upstream_accounts WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	s.InvalidateUpstreamCache()
	return nil
}

// UpdateUpstreamCatalog stores the authentic raw /v1internal:fetchAvailableModels JSON for an upstream account.
func (s *Store) UpdateUpstreamCatalog(ctx context.Context, id string, catalogJSON []byte) error {
	if len(catalogJSON) == 0 {
		return nil
	}
	_, err := s.writerDB.ExecContext(ctx, `UPDATE enterprise_upstream_accounts SET catalog_json = ?, updated_at = ? WHERE id = ?`,
		string(catalogJSON), time.Now().UTC().Format(time.RFC3339), id)
	return err
}

// GetFirstHealthyCatalog returns the stored raw Google fetchAvailableModels JSON from the first enabled account.
func (s *Store) GetFirstHealthyCatalog(ctx context.Context, preferred []string) ([]byte, error) {
	rows, err := s.readerDB.QueryContext(ctx, `
		SELECT id, email, catalog_json FROM enterprise_upstream_accounts
		WHERE enabled = 1 AND catalog_json != ''
		ORDER BY priority ASC, created_at ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	prefSet := map[string]bool{}
	for _, p := range preferred {
		if low := strings.ToLower(strings.TrimSpace(p)); low != "" {
			prefSet[low] = true
		}
	}
	var fallback []byte
	for rows.Next() {
		var id, em, cat string
		if err := rows.Scan(&id, &em, &cat); err != nil {
			continue
		}
		if len(prefSet) == 0 || prefSet[strings.ToLower(em)] || prefSet[id] {
			return []byte(cat), nil
		}
		if len(fallback) == 0 {
			fallback = []byte(cat)
		}
	}
	return fallback, nil
}
