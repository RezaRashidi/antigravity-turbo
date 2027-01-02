package enterprise

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"time"
)

// GenerateInviteCode generates a 256-bit CSPRNG single-use invite code with the agy_inv_ prefix.
func GenerateInviteCode() (raw, prefix string, err error) {
	b := make([]byte, 32)
	if _, err = rand.Read(b); err != nil {
		return "", "", err
	}
	raw = InvitePrefix + base64.RawURLEncoding.EncodeToString(b)
	prefix = raw[:len(InvitePrefix)+6]
	return raw, prefix, nil
}

// CreateInvite creates a single-use 24-hour invite link code for userID and optionally revokes previous pending invites.
func (s *Store) CreateInvite(ctx context.Context, userID, label, createdBy string, tokenTTLDays int, revokePrev bool) (rawCode string, inv *Invite, err error) {
	u, err := s.GetUserByID(ctx, userID)
	if err != nil {
		return "", nil, err
	}
	if u.Status != "active" {
		return "", nil, ErrUserSuspended
	}
	rawCode, prefix, err := GenerateInviteCode()
	if err != nil {
		return "", nil, err
	}
	codeHash, err := s.keys.HMACToken(rawCode)
	if err != nil {
		return "", nil, err
	}
	idHex, err := GenerateRandomHex(10)
	if err != nil {
		return "", nil, err
	}
	lbl := strings.TrimSpace(label)
	if lbl == "" {
		lbl = "invite-24h"
	}
	if len(lbl) > 64 {
		lbl = lbl[:64]
	}
	if tokenTTLDays <= 0 {
		tokenTTLDays = 90
	}
	now := time.Now().UTC()
	exp := now.Add(DefaultInviteTTL)
	nowS := now.Format(time.RFC3339)
	expS := exp.Format(time.RFC3339)

	tx, err := s.writerDB.BeginTx(ctx, nil)
	if err != nil {
		return "", nil, err
	}
	defer func() { _ = tx.Rollback() }()
	if revokePrev {
		_, _ = tx.ExecContext(ctx, `
			UPDATE enterprise_invites SET revoked_at = ?
			WHERE user_id = ? AND consumed_at IS NULL AND revoked_at IS NULL
		`, nowS, userID)
	}
	inv = &Invite{
		ID:           "inv_" + idHex,
		UserID:       userID,
		Username:     u.Username,
		CodePrefix:   prefix,
		CodeHash:     codeHash,
		Label:        lbl,
		TokenTTLDays: tokenTTLDays,
		ExpiresAt:    exp,
		CreatedBy:    createdBy,
		CreatedAt:    now,
		Status:       "pending",
	}
	_, err = tx.ExecContext(ctx, `
		INSERT INTO enterprise_invites (
			id, user_id, code_prefix, code_hash, label, token_ttl_days, expires_at, created_by, created_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, inv.ID, inv.UserID, inv.CodePrefix, inv.CodeHash, inv.Label, inv.TokenTTLDays, expS, inv.CreatedBy, nowS)
	if err != nil {
		return "", nil, fmt.Errorf("enterprise.invites create: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return "", nil, err
	}
	return rawCode, inv, nil
}

// ListUserInvites returns recent invites for a user with computed status (pending/used/expired/revoked).
func (s *Store) ListUserInvites(ctx context.Context, userID string) ([]*Invite, error) {
	rows, err := s.readerDB.QueryContext(ctx, `
		SELECT i.id, i.user_id, u.username, i.code_prefix, i.label, i.token_ttl_days, i.expires_at,
		       i.consumed_at, i.consumed_ip, i.consumed_device, i.issued_token_id, i.revoked_at, i.created_by, i.created_at
		FROM enterprise_invites i
		JOIN enterprise_users u ON u.id = i.user_id
		WHERE i.user_id = ?
		ORDER BY i.created_at DESC
		LIMIT 50
	`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	now := time.Now().UTC()
	out := make([]*Invite, 0, 8)
	for rows.Next() {
		var inv Invite
		var expS, creS string
		var consNS, revNS sql.NullString
		if err := rows.Scan(
			&inv.ID, &inv.UserID, &inv.Username, &inv.CodePrefix, &inv.Label, &inv.TokenTTLDays, &expS,
			&consNS, &inv.ConsumedIP, &inv.ConsumedDevice, &inv.IssuedTokenID, &revNS, &inv.CreatedBy, &creS,
		); err != nil {
			continue
		}
		inv.ExpiresAt, _ = time.Parse(time.RFC3339, expS)
		inv.CreatedAt, _ = time.Parse(time.RFC3339, creS)
		if consNS.Valid && consNS.String != "" {
			t, _ := time.Parse(time.RFC3339, consNS.String)
			inv.ConsumedAt = &t
		}
		if revNS.Valid && revNS.String != "" {
			t, _ := time.Parse(time.RFC3339, revNS.String)
			inv.RevokedAt = &t
		}
		switch {
		case inv.ConsumedAt != nil:
			inv.Status = "used"
		case inv.RevokedAt != nil:
			inv.Status = "revoked"
		case now.After(inv.ExpiresAt):
			inv.Status = "expired"
		default:
			inv.Status = "pending"
		}
		out = append(out, &inv)
	}
	return out, rows.Err()
}

// RevokeInvite revokes an unconsumed invite by ID.
func (s *Store) RevokeInvite(ctx context.Context, inviteID string) error {
	nowS := time.Now().UTC().Format(time.RFC3339)
	res, err := s.writerDB.ExecContext(ctx, `
		UPDATE enterprise_invites SET revoked_at = ?
		WHERE id = ? AND consumed_at IS NULL AND revoked_at IS NULL
	`, nowS, inviteID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// RedeemInviteAtomic atomically consumes a single-use 24h invite code (at most 1 winner under concurrency)
// and distinguishes expired, already-used, revoked, and invalid codes cleanly.
func (s *Store) RedeemInviteAtomic(ctx context.Context, rawCode, clientIP, deviceInfo string) (*Invite, error) {
	clean := strings.TrimSpace(rawCode)
	if !strings.HasPrefix(clean, InvitePrefix) || len(clean) < len(InvitePrefix)+32 {
		return nil, ErrInvalidToken
	}
	codeHash, err := s.keys.HMACToken(clean)
	if err != nil {
		return nil, ErrInvalidToken
	}
	dev := strings.TrimSpace(deviceInfo)
	if len(dev) > 120 {
		dev = dev[:120]
	}
	now := time.Now().UTC()
	nowS := now.Format(time.RFC3339)

	tx, err := s.writerDB.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	var inv Invite
	var expS, creS string
	var consNS, revNS sql.NullString
	err = tx.QueryRowContext(ctx, `
		SELECT id, user_id, code_prefix, label, token_ttl_days, expires_at, consumed_at, revoked_at, created_by, created_at
		FROM enterprise_invites WHERE code_hash = ?
	`, codeHash).Scan(&inv.ID, &inv.UserID, &inv.CodePrefix, &inv.Label, &inv.TokenTTLDays, &expS, &consNS, &revNS, &inv.CreatedBy, &creS)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrInvalidToken
		}
		return nil, err
	}
	inv.ExpiresAt, _ = time.Parse(time.RFC3339, expS)
	inv.CreatedAt, _ = time.Parse(time.RFC3339, creS)
	if consNS.Valid && consNS.String != "" {
		return &inv, ErrInviteUsed
	}
	if revNS.Valid && revNS.String != "" {
		return &inv, ErrInviteRevoked
	}
	if now.After(inv.ExpiresAt) {
		return &inv, ErrInviteExpired
	}

	res, err := tx.ExecContext(ctx, `
		UPDATE enterprise_invites
		SET consumed_at = ?, consumed_ip = ?, consumed_device = ?
		WHERE id = ? AND consumed_at IS NULL AND revoked_at IS NULL AND expires_at > ?
	`, nowS, clientIP, dev, inv.ID, nowS)
	if err != nil {
		return nil, err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return nil, ErrInviteUsed
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	inv.ConsumedAt = &now
	inv.ConsumedIP = clientIP
	inv.ConsumedDevice = dev
	inv.Status = "used"
	return &inv, nil
}

// SetInviteIssuedToken records the bearer token ID issued from a redeemed invite.
func (s *Store) SetInviteIssuedToken(ctx context.Context, inviteID, tokenID string) {
	_, _ = s.writerDB.ExecContext(ctx, `UPDATE enterprise_invites SET issued_token_id = ? WHERE id = ?`, tokenID, inviteID)
}
