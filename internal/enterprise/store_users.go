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

// CreateUserInput carries validated parameters for creating a new enterprise user.
type CreateUserInput struct {
	Username           string
	DisplayName        string
	Password           string
	UseBaseline        bool
	QuotaProfileID     string
	AnchorUpstreamID   string
	Priority           float64
	CanUseReserve      bool
	AllowedCIDRs       []string
	QuotaOverride      UserQuotaOverride
	AllowedModels      []string
	ModelQuotas        map[string]ModelQuotaRule
	MaxConcurrent      int
	MaxActiveTokens    int
	MustChangePassword bool
	Notes              string
}

// CreateUser hashes the password with Argon2id and inserts a new enterprise user.
func (s *Store) CreateUser(ctx context.Context, in CreateUserInput) (*User, error) {
	uname, err := ValidateUsername(in.Username)
	if err != nil {
		return nil, err
	}
	if len(in.Password) < 12 {
		return nil, fmt.Errorf("%w: password must be at least 12 characters", ErrInvalidInput)
	}
	if len(in.Notes) > 512 {
		return nil, fmt.Errorf("%w: notes must be <= 512 characters", ErrInvalidInput)
	}
	disp := strings.TrimSpace(in.DisplayName)
	if disp == "" {
		disp = uname
	}
	if len(disp) > 80 {
		disp = disp[:80]
	}
	hash, err := s.keys.HashPassword(in.Password)
	if err != nil {
		return nil, fmt.Errorf("enterprise.users hash: %w", err)
	}
	uid, err := GenerateRandomHex(12)
	if err != nil {
		return nil, err
	}
	uid = "usr_" + uid
	if in.Priority <= 0 {
		in.Priority = 1.0
	}
	if in.MaxConcurrent <= 0 {
		in.MaxConcurrent = 2
	}
	if in.MaxActiveTokens <= 0 {
		in.MaxActiveTokens = 5
	}
	if in.ModelQuotas == nil {
		in.ModelQuotas = map[string]ModelQuotaRule{}
	}
	if in.AllowedModels == nil {
		in.AllowedModels = []string{}
	}
	if in.AllowedCIDRs == nil {
		in.AllowedCIDRs = []string{}
	}
	if err := validateCIDRList(in.AllowedCIDRs); err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	u := &User{
		ID:                 uid,
		Username:           uname,
		DisplayName:        disp,
		PasswordHash:       hash,
		MustChangePassword: in.MustChangePassword,
		Status:             "active",
		UseBaseline:        in.UseBaseline,
		QuotaProfileID:     strings.TrimSpace(in.QuotaProfileID),
		AnchorUpstreamID:   strings.TrimSpace(in.AnchorUpstreamID),
		Priority:           in.Priority,
		CanUseReserve:      in.CanUseReserve,
		AllowedCIDRs:       in.AllowedCIDRs,
		QuotaOverride:      in.QuotaOverride,
		AllowedModels:      in.AllowedModels,
		ModelQuotas:        in.ModelQuotas,
		MaxConcurrent:      in.MaxConcurrent,
		MaxActiveTokens:    in.MaxActiveTokens,
		Notes:              in.Notes,
		CreatedAt:          now,
		UpdatedAt:          now,
	}
	cidrsB, _ := json.Marshal(u.AllowedCIDRs)
	ovB, _ := json.Marshal(u.QuotaOverride)
	modsB, _ := json.Marshal(u.AllowedModels)
	mqB, _ := json.Marshal(u.ModelQuotas)
	_, err = s.writerDB.ExecContext(ctx, `
		INSERT INTO enterprise_users (
			id, username, display_name, password_hash, must_change_password, status,
			use_baseline, quota_profile_id, anchor_upstream_id, priority, can_use_reserve, allowed_cidrs_json, quota_override_json,
			allowed_models_json, model_quotas_json, max_concurrent_streams, max_active_tokens,
			notes, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, u.ID, u.Username, u.DisplayName, u.PasswordHash, boolToInt(u.MustChangePassword), u.Status,
		boolToInt(u.UseBaseline), u.QuotaProfileID, u.AnchorUpstreamID, u.Priority, boolToInt(u.CanUseReserve), string(cidrsB), string(ovB),
		string(modsB), string(mqB), u.MaxConcurrent, u.MaxActiveTokens, u.Notes,
		now.Format(time.RFC3339), now.Format(time.RFC3339))
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "unique") {
			return nil, fmt.Errorf("%w: username %q already exists", ErrConflict, uname)
		}
		return nil, fmt.Errorf("enterprise.users create: %w", err)
	}
	return u, nil
}

func scanUserRow(row interface{ Scan(dest ...any) error }) (*User, error) {
	var u User
	var totpEn, mustChg, useBase, canRes int
	var cidrsJ, ovJ, modsJ, mqJ, createdS, updatedS string
	err := row.Scan(
		&u.ID, &u.Username, &u.DisplayName, &u.PasswordHash, &u.TOTPSecretEnc,
		&totpEn, &u.LastTOTPStep, &mustChg, &u.Status, &useBase, &u.QuotaProfileID, &u.AnchorUpstreamID, &u.Priority,
		&canRes, &cidrsJ, &ovJ, &modsJ, &mqJ, &u.MaxConcurrent, &u.MaxActiveTokens,
		&u.Notes, &createdS, &updatedS,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	u.TOTPEnabled = totpEn != 0
	u.MustChangePassword = mustChg != 0
	u.UseBaseline = useBase != 0
	u.CanUseReserve = canRes != 0
	_ = json.Unmarshal([]byte(cidrsJ), &u.AllowedCIDRs)
	_ = json.Unmarshal([]byte(ovJ), &u.QuotaOverride)
	_ = json.Unmarshal([]byte(modsJ), &u.AllowedModels)
	_ = json.Unmarshal([]byte(mqJ), &u.ModelQuotas)
	if u.ModelQuotas == nil {
		u.ModelQuotas = map[string]ModelQuotaRule{}
	}
	if u.AllowedModels == nil {
		u.AllowedModels = []string{}
	}
	if u.AllowedCIDRs == nil {
		u.AllowedCIDRs = []string{}
	}
	u.CreatedAt, _ = time.Parse(time.RFC3339, createdS)
	u.UpdatedAt, _ = time.Parse(time.RFC3339, updatedS)
	return &u, nil
}

const userSelectCols = `
	id, username, display_name, password_hash, totp_secret_enc,
	totp_enabled, last_totp_step, must_change_password, status, use_baseline, quota_profile_id, anchor_upstream_id, priority,
	can_use_reserve, allowed_cidrs_json, quota_override_json, allowed_models_json,
	model_quotas_json, max_concurrent_streams, max_active_tokens, notes, created_at, updated_at
`

// GetUserByID fetches one enterprise user by ID.
func (s *Store) GetUserByID(ctx context.Context, id string) (*User, error) {
	row := s.readerDB.QueryRowContext(ctx, `SELECT `+userSelectCols+` FROM enterprise_users WHERE id = ?`, id)
	return scanUserRow(row)
}

// GetUserByUsername fetches one enterprise user by normalized username.
func (s *Store) GetUserByUsername(ctx context.Context, username string) (*User, error) {
	u := strings.ToLower(strings.TrimSpace(username))
	row := s.readerDB.QueryRowContext(ctx, `SELECT `+userSelectCols+` FROM enterprise_users WHERE username = ?`, u)
	return scanUserRow(row)
}

// ListUsers returns all enterprise users ordered by username (bounded to 1000).
func (s *Store) ListUsers(ctx context.Context) ([]*User, error) {
	rows, err := s.readerDB.QueryContext(ctx, `SELECT `+userSelectCols+` FROM enterprise_users ORDER BY username ASC LIMIT 1000`)
	if err != nil {
		return nil, fmt.Errorf("enterprise.users list: %w", err)
	}
	defer rows.Close()
	out := make([]*User, 0, 16)
	for rows.Next() {
		u, err := scanUserRow(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

// UpdateUser updates mutable profile, quota override, model ACL, and per-model quota settings.
func (s *Store) UpdateUser(ctx context.Context, u *User) error {
	if u == nil || u.ID == "" {
		return fmt.Errorf("%w: user id required", ErrInvalidInput)
	}
	if len(u.Notes) > 512 {
		return fmt.Errorf("%w: notes must be <= 512 characters", ErrInvalidInput)
	}
	if u.Priority <= 0 {
		u.Priority = 1.0
	}
	if u.MaxConcurrent <= 0 {
		u.MaxConcurrent = 2
	}
	if u.MaxActiveTokens <= 0 {
		u.MaxActiveTokens = 5
	}
	if u.ModelQuotas == nil {
		u.ModelQuotas = map[string]ModelQuotaRule{}
	}
	if err := validateCIDRList(u.AllowedCIDRs); err != nil {
		return err
	}
	now := time.Now().UTC()
	u.UpdatedAt = now
	cidrsB, _ := json.Marshal(u.AllowedCIDRs)
	ovB, _ := json.Marshal(u.QuotaOverride)
	modsB, _ := json.Marshal(u.AllowedModels)
	mqB, _ := json.Marshal(u.ModelQuotas)
	res, err := s.writerDB.ExecContext(ctx, `
		UPDATE enterprise_users SET
			display_name = ?, status = ?, use_baseline = ?, quota_profile_id = ?, anchor_upstream_id = ?, priority = ?, can_use_reserve = ?,
			allowed_cidrs_json = ?, quota_override_json = ?, allowed_models_json = ?,
			model_quotas_json = ?, max_concurrent_streams = ?, max_active_tokens = ?,
			notes = ?, updated_at = ?
		WHERE id = ?
	`, strings.TrimSpace(u.DisplayName), u.Status, boolToInt(u.UseBaseline), strings.TrimSpace(u.QuotaProfileID), strings.TrimSpace(u.AnchorUpstreamID), u.Priority,
		boolToInt(u.CanUseReserve), string(cidrsB), string(ovB), string(modsB), string(mqB),
		u.MaxConcurrent, u.MaxActiveTokens, u.Notes, now.Format(time.RFC3339), u.ID)
	if err != nil {
		return fmt.Errorf("enterprise.users update: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// SetUserPassword updates a user's Argon2id password hash and revokes all active browser sessions.
func (s *Store) SetUserPassword(ctx context.Context, userID, newPassword string, mustChange bool) error {
	if len(newPassword) < 12 {
		return fmt.Errorf("%w: password must be at least 12 characters", ErrInvalidInput)
	}
	hash, err := s.keys.HashPassword(newPassword)
	if err != nil {
		return err
	}
	now := time.Now().UTC().Format(time.RFC3339)
	tx, err := s.writerDB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	res, err := tx.ExecContext(ctx, `
		UPDATE enterprise_users SET password_hash = ?, must_change_password = ?, updated_at = ? WHERE id = ?
	`, hash, boolToInt(mustChange), now, userID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	_, _ = tx.ExecContext(ctx, `DELETE FROM enterprise_sessions WHERE principal_type = 'user' AND principal_id = ?`, userID)
	return tx.Commit()
}

// SetUserTOTP persists an encrypted TOTP secret for a user and invalidates other active user sessions.
func (s *Store) SetUserTOTP(ctx context.Context, userID, encSecret string, enabled bool, keepSessionHash string) error {
	now := time.Now().UTC().Format(time.RFC3339)
	tx, err := s.writerDB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `
		UPDATE enterprise_users SET totp_secret_enc = ?, totp_enabled = ?, last_totp_step = 0, updated_at = ? WHERE id = ?
	`, encSecret, boolToInt(enabled), now, userID); err != nil {
		return err
	}
	if keepSessionHash != "" {
		_, _ = tx.ExecContext(ctx, `DELETE FROM enterprise_sessions WHERE principal_type = 'user' AND principal_id = ? AND id_hash != ?`, userID, keepSessionHash)
	} else {
		_, _ = tx.ExecContext(ctx, `DELETE FROM enterprise_sessions WHERE principal_type = 'user' AND principal_id = ?`, userID)
	}
	return tx.Commit()
}

// UpdateUserLastTOTPStep atomically advances the accepted TOTP 30s step and reports whether this caller won the step.
func (s *Store) UpdateUserLastTOTPStep(ctx context.Context, userID string, step int64) (bool, error) {
	res, err := s.writerDB.ExecContext(ctx, `
		UPDATE enterprise_users SET last_totp_step = ? WHERE id = ? AND last_totp_step < ?
	`, step, userID, step)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n == 1, nil
}

// DeleteUser removes a user and cascades to tokens, adjustments, and ledger entries.
func (s *Store) DeleteUser(ctx context.Context, userID string) error {
	tx, err := s.writerDB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	_, _ = tx.ExecContext(ctx, `DELETE FROM enterprise_sessions WHERE principal_type = 'user' AND principal_id = ?`, userID)
	res, err := tx.ExecContext(ctx, `DELETE FROM enterprise_users WHERE id = ?`, userID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return tx.Commit()
}

// AddQuotaAdjustment inserts a token bonus, surplus boost, reserve grant, or window reset marker.
func (s *Store) AddQuotaAdjustment(ctx context.Context, adj *QuotaAdjustment) error {
	if adj == nil || adj.UserID == "" {
		return fmt.Errorf("%w: user_id required", ErrInvalidInput)
	}
	if adj.ID == "" {
		id, err := GenerateRandomHex(10)
		if err != nil {
			return err
		}
		adj.ID = "adj_" + id
	}
	if adj.Family == "" {
		adj.Family = "all"
	}
	if adj.CreatedAt.IsZero() {
		adj.CreatedAt = time.Now().UTC()
	}
	var expS any
	if adj.ExpiresAt != nil {
		expS = adj.ExpiresAt.UTC().Format(time.RFC3339)
	}
	_, err := s.writerDB.ExecContext(ctx, `
		INSERT INTO enterprise_quota_adjustments (
			id, user_id, family, window, model_id, delta_tokens, kind, reason, expires_at, created_by, created_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, adj.ID, adj.UserID, adj.Family, adj.Window, adj.ModelID, adj.DeltaTokens, adj.Kind, adj.Reason, expS, adj.CreatedBy, adj.CreatedAt.UTC().Format(time.RFC3339Nano))
	return err
}

// ListActiveAdjustments returns non-revoked, non-expired quota adjustments for a user (or all users if userID == "").
func (s *Store) ListActiveAdjustments(ctx context.Context, userID string, now time.Time) ([]QuotaAdjustment, error) {
	nowS := now.UTC().Format(time.RFC3339)
	var rows *sql.Rows
	var err error
	if userID == "" {
		rows, err = s.readerDB.QueryContext(ctx, `
			SELECT id, user_id, family, window, model_id, delta_tokens, kind, reason, expires_at, created_by, created_at
			FROM enterprise_quota_adjustments
			WHERE revoked_at IS NULL AND (expires_at IS NULL OR expires_at > ?)
			ORDER BY created_at ASC
		`, nowS)
	} else {
		rows, err = s.readerDB.QueryContext(ctx, `
			SELECT id, user_id, family, window, model_id, delta_tokens, kind, reason, expires_at, created_by, created_at
			FROM enterprise_quota_adjustments
			WHERE user_id = ? AND revoked_at IS NULL AND (expires_at IS NULL OR expires_at > ?)
			ORDER BY created_at ASC
		`, userID, nowS)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]QuotaAdjustment, 0, 16)
	for rows.Next() {
		var a QuotaAdjustment
		var expNS sql.NullString
		var cS string
		if err := rows.Scan(&a.ID, &a.UserID, &a.Family, &a.Window, &a.ModelID, &a.DeltaTokens, &a.Kind, &a.Reason, &expNS, &a.CreatedBy, &cS); err != nil {
			return nil, err
		}
		if expNS.Valid && expNS.String != "" {
			if t, err := time.Parse(time.RFC3339, expNS.String); err == nil {
				a.ExpiresAt = &t
			}
		}
		if t, pErr := time.Parse(time.RFC3339Nano, cS); pErr == nil {
			a.CreatedAt = t
		} else {
			a.CreatedAt, _ = time.Parse(time.RFC3339, cS)
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// RevokeAdjustmentsByKind marks active adjustments of a given kind (e.g. "surplus_boost") as revoked.
func (s *Store) RevokeAdjustmentsByKind(ctx context.Context, kind, family string) (int64, error) {
	nowS := time.Now().UTC().Format(time.RFC3339)
	var res sql.Result
	var err error
	if family == "" || family == "all" {
		res, err = s.writerDB.ExecContext(ctx, `
			UPDATE enterprise_quota_adjustments SET revoked_at = ?
			WHERE kind = ? AND revoked_at IS NULL
		`, nowS, kind)
	} else {
		res, err = s.writerDB.ExecContext(ctx, `
			UPDATE enterprise_quota_adjustments SET revoked_at = ?
			WHERE kind = ? AND family = ? AND revoked_at IS NULL
		`, nowS, kind, family)
	}
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// CreateSession stores a hashed browser session.
func (s *Store) CreateSession(ctx context.Context, sess Session) error {
	_, err := s.writerDB.ExecContext(ctx, `
		INSERT INTO enterprise_sessions (id_hash, principal_type, principal_id, username, csrf_token, ip, user_agent_hash, last_seen_at, expires_at, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, sess.IDHash, sess.PrincipalType, sess.PrincipalID, sess.Username, sess.CSRFToken, sess.IP, sess.UserAgentHash,
		sess.LastSeenAt.UTC().Format(time.RFC3339), sess.ExpiresAt.UTC().Format(time.RFC3339), sess.CreatedAt.UTC().Format(time.RFC3339))
	return err
}

// GetSession retrieves an unexpired session by its SHA-256 hash.
func (s *Store) GetSession(ctx context.Context, idHash string) (*Session, error) {
	var sess Session
	var lastS, expS, creS string
	err := s.readerDB.QueryRowContext(ctx, `
		SELECT id_hash, principal_type, principal_id, username, csrf_token, ip, user_agent_hash, last_seen_at, expires_at, created_at
		FROM enterprise_sessions WHERE id_hash = ?
	`, idHash).Scan(&sess.IDHash, &sess.PrincipalType, &sess.PrincipalID, &sess.Username, &sess.CSRFToken, &sess.IP, &sess.UserAgentHash, &lastS, &expS, &creS)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	sess.LastSeenAt, _ = time.Parse(time.RFC3339, lastS)
	sess.ExpiresAt, _ = time.Parse(time.RFC3339, expS)
	sess.CreatedAt, _ = time.Parse(time.RFC3339, creS)
	return &sess, nil
}

// TouchSession updates last_seen_at for idle-timeout enforcement.
func (s *Store) TouchSession(ctx context.Context, idHash string, now time.Time) {
	_, _ = s.writerDB.ExecContext(ctx, `UPDATE enterprise_sessions SET last_seen_at = ? WHERE id_hash = ?`, now.UTC().Format(time.RFC3339), idHash)
}

// DeleteSession deletes a single session on logout.
func (s *Store) DeleteSession(ctx context.Context, idHash string) error {
	_, err := s.writerDB.ExecContext(ctx, `DELETE FROM enterprise_sessions WHERE id_hash = ?`, idHash)
	return err
}

// DeletePrincipalSessions revokes all active browser sessions for an admin or user.
func (s *Store) DeletePrincipalSessions(ctx context.Context, principalType, principalID string) error {
	_, err := s.writerDB.ExecContext(ctx, `DELETE FROM enterprise_sessions WHERE principal_type = ? AND principal_id = ?`, principalType, principalID)
	return err
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
