// Package db repositories for local auth: sessions and device-pairing
// tokens (migration 0007). This file only moves rows; token generation,
// hashing and the burn/regenerate rules live in internal/auth.
package db

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// AuthSession is one logged-in session (row in auth_sessions). Only the
// SHA-256 hash of the bearer token is stored, never the token itself.
type AuthSession struct {
	ID          string
	UserID      string
	TokenHash   string
	DeviceLabel string
	CreatedAt   time.Time
	ExpiresAt   time.Time
	LastSeenAt  time.Time
}

// CreateAuthSession inserts a session. ID, UserID and TokenHash are
// required; ExpiresAt must be set by the caller.
func (d *DB) CreateAuthSession(ctx context.Context, s AuthSession) error {
	if s.ID == "" || s.UserID == "" || s.TokenHash == "" {
		return errors.New("db: auth session id, user_id and token_hash are required")
	}
	if s.ExpiresAt.IsZero() {
		return errors.New("db: auth session expires_at is required")
	}
	now := nowUTC()
	_, err := d.sql.ExecContext(ctx, `
		INSERT INTO auth_sessions (id, user_id, token_hash, device_label, created_at, expires_at, last_seen_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)`,
		s.ID, s.UserID, s.TokenHash, s.DeviceLabel, now, formatTime(s.ExpiresAt), now)
	if err != nil {
		return fmt.Errorf("db: create auth session: %w", err)
	}
	return nil
}

// GetAuthSessionByTokenHash returns a session by its token hash, or
// sql.ErrNoRows.
func (d *DB) GetAuthSessionByTokenHash(ctx context.Context, tokenHash string) (AuthSession, error) {
	var s AuthSession
	var created, expires, lastSeen string
	err := d.sql.QueryRowContext(ctx, `
		SELECT id, user_id, token_hash, device_label, created_at, expires_at, last_seen_at
		FROM auth_sessions WHERE token_hash = ?`, tokenHash).Scan(
		&s.ID, &s.UserID, &s.TokenHash, &s.DeviceLabel, &created, &expires, &lastSeen)
	if err != nil {
		return AuthSession{}, fmt.Errorf("db: get auth session: %w", err)
	}
	s.CreatedAt, s.ExpiresAt, s.LastSeenAt = parseTime(created), parseTime(expires), parseTime(lastSeen)
	return s, nil
}

// TouchAuthSession updates last_seen_at (best-effort activity stamp).
func (d *DB) TouchAuthSession(ctx context.Context, id string) error {
	_, err := d.sql.ExecContext(ctx,
		`UPDATE auth_sessions SET last_seen_at = ? WHERE id = ?`, nowUTC(), id)
	if err != nil {
		return fmt.Errorf("db: touch auth session: %w", err)
	}
	return nil
}

// DeleteAuthSession removes one session (logout on one device).
func (d *DB) DeleteAuthSession(ctx context.Context, id string) error {
	_, err := d.sql.ExecContext(ctx, `DELETE FROM auth_sessions WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("db: delete auth session: %w", err)
	}
	return nil
}

// DeleteAuthSessionsForUser removes every session of a user (logout
// everywhere, e.g. after a password change via seed recovery).
func (d *DB) DeleteAuthSessionsForUser(ctx context.Context, userID string) error {
	_, err := d.sql.ExecContext(ctx, `DELETE FROM auth_sessions WHERE user_id = ?`, userID)
	if err != nil {
		return fmt.Errorf("db: delete auth sessions for user: %w", err)
	}
	return nil
}

// DeleteAuthSessionsExceptUser removes every session of a user except
// one (password change: the current session stays, the rest are
// signed out).
func (d *DB) DeleteAuthSessionsExcept(ctx context.Context, userID, keepSessionID string) error {
	_, err := d.sql.ExecContext(ctx, `DELETE FROM auth_sessions WHERE user_id = ? AND id != ?`, userID, keepSessionID)
	if err != nil {
		return fmt.Errorf("db: delete auth sessions except: %w", err)
	}
	return nil
}

// DeleteExpiredAuthSessions removes sessions past their expiry. It is
// best-effort cleanup, called on login attempts.
func (d *DB) DeleteExpiredAuthSessions(ctx context.Context) error {
	_, err := d.sql.ExecContext(ctx, `DELETE FROM auth_sessions WHERE expires_at < ?`, nowUTC())
	if err != nil {
		return fmt.Errorf("db: delete expired auth sessions: %w", err)
	}
	return nil
}

// AuthPairToken is one device-pairing token (row in auth_pair_tokens).
// The 6-digit code is stored only as its SHA-256 hash; the random token
// string is the QR payload identity and the snapshot encryption key
// material (see internal/auth). used_at is empty until redeemed.
type AuthPairToken struct {
	ID        string
	UserID    string
	CodeHash  string
	Token     string
	CreatedAt time.Time
	ExpiresAt time.Time
	UsedAt    time.Time // zero = not used yet
}

// CreateAuthPairToken inserts a pairing token. ID, UserID, CodeHash and
// Token are required; ExpiresAt must be set by the caller.
func (d *DB) CreateAuthPairToken(ctx context.Context, t AuthPairToken) error {
	if t.ID == "" || t.UserID == "" || t.CodeHash == "" || t.Token == "" {
		return errors.New("db: pair token id, user_id, code_hash and token are required")
	}
	if t.ExpiresAt.IsZero() {
		return errors.New("db: pair token expires_at is required")
	}
	_, err := d.sql.ExecContext(ctx, `
		INSERT INTO auth_pair_tokens (id, user_id, code_hash, token, created_at, expires_at, used_at)
		VALUES (?, ?, ?, ?, ?, ?, '')`,
		t.ID, t.UserID, t.CodeHash, t.Token, nowUTC(), formatTime(t.ExpiresAt))
	if err != nil {
		return fmt.Errorf("db: create pair token: %w", err)
	}
	return nil
}

// ListActivePairTokens returns the user's pairing tokens that are not
// used yet and not expired, oldest first. There is normally at most
// one: generation burns the previous active token first.
func (d *DB) ListActivePairTokens(ctx context.Context, userID string) ([]AuthPairToken, error) {
	rows, err := d.sql.QueryContext(ctx, `
		SELECT id, user_id, code_hash, token, created_at, expires_at, used_at
		FROM auth_pair_tokens WHERE user_id = ? AND used_at = '' AND expires_at >= ?
		ORDER BY created_at`, userID, nowUTC())
	if err != nil {
		return nil, fmt.Errorf("db: list active pair tokens: %w", err)
	}
	defer rows.Close()
	out := []AuthPairToken{}
	for rows.Next() {
		var t AuthPairToken
		var created, expires, used string
		if err := rows.Scan(&t.ID, &t.UserID, &t.CodeHash, &t.Token, &created, &expires, &used); err != nil {
			return nil, fmt.Errorf("db: scan pair token: %w", err)
		}
		t.CreatedAt, t.ExpiresAt, t.UsedAt = parseTime(created), parseTime(expires), parseTime(used)
		out = append(out, t)
	}
	return out, rows.Err()
}

// ListAllActivePairTokens returns every unused, unexpired pairing token
// on this device (the redeem endpoint runs before login, so it cannot
// know the user yet; the device is single-user, so this is at most one
// row in practice).
func (d *DB) ListAllActivePairTokens(ctx context.Context) ([]AuthPairToken, error) {
	rows, err := d.sql.QueryContext(ctx, `
		SELECT id, user_id, code_hash, token, created_at, expires_at, used_at
		FROM auth_pair_tokens WHERE used_at = '' AND expires_at >= ?
		ORDER BY created_at`, nowUTC())
	if err != nil {
		return nil, fmt.Errorf("db: list all active pair tokens: %w", err)
	}
	defer rows.Close()
	out := []AuthPairToken{}
	for rows.Next() {
		var t AuthPairToken
		var created, expires, used string
		if err := rows.Scan(&t.ID, &t.UserID, &t.CodeHash, &t.Token, &created, &expires, &used); err != nil {
			return nil, fmt.Errorf("db: scan pair token: %w", err)
		}
		t.CreatedAt, t.ExpiresAt, t.UsedAt = parseTime(created), parseTime(expires), parseTime(used)
		out = append(out, t)
	}
	return out, rows.Err()
}

// ListExpiredPairTokens returns the user's pairing tokens that
// expired unused. PairStatus uses this to tell "a token existed and
// died" (auto-regenerate a fresh one, C18) apart from "the user never
// generated one" (stay inactive — Generate is manual-only).
func (d *DB) ListExpiredPairTokens(ctx context.Context, userID string) ([]AuthPairToken, error) {
	rows, err := d.sql.QueryContext(ctx, `
		SELECT id, user_id, code_hash, token, created_at, expires_at, used_at
		FROM auth_pair_tokens WHERE user_id = ? AND used_at = '' AND expires_at < ?
		ORDER BY created_at`, userID, nowUTC())
	if err != nil {
		return nil, fmt.Errorf("db: list expired pair tokens: %w", err)
	}
	defer rows.Close()
	out := []AuthPairToken{}
	for rows.Next() {
		var t AuthPairToken
		var created, expires, used string
		if err := rows.Scan(&t.ID, &t.UserID, &t.CodeHash, &t.Token, &created, &expires, &used); err != nil {
			return nil, fmt.Errorf("db: scan pair token: %w", err)
		}
		t.CreatedAt, t.ExpiresAt, t.UsedAt = parseTime(created), parseTime(expires), parseTime(used)
		out = append(out, t)
	}
	return out, rows.Err()
}

// DeleteAuthPairToken removes one pairing token (burn / single use).
func (d *DB) DeleteAuthPairToken(ctx context.Context, id string) error {
	_, err := d.sql.ExecContext(ctx, `DELETE FROM auth_pair_tokens WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("db: delete pair token: %w", err)
	}
	return nil
}

// DeleteActivePairTokensForUser burns every unused token of a user
// (generation replaces the old token; a wrong code burns it).
func (d *DB) DeleteActivePairTokensForUser(ctx context.Context, userID string) error {
	_, err := d.sql.ExecContext(ctx,
		`DELETE FROM auth_pair_tokens WHERE user_id = ? AND used_at = ''`, userID)
	if err != nil {
		return fmt.Errorf("db: delete active pair tokens for user: %w", err)
	}
	return nil
}

// DeleteExpiredPairTokens removes used-or-expired pairing tokens.
// Best-effort cleanup, called on generation and status checks.
func (d *DB) DeleteExpiredPairTokens(ctx context.Context) error {
	_, err := d.sql.ExecContext(ctx,
		`DELETE FROM auth_pair_tokens WHERE used_at != '' OR expires_at < ?`, nowUTC())
	if err != nil {
		return fmt.Errorf("db: delete expired pair tokens: %w", err)
	}
	return nil
}

func formatTime(t time.Time) string {
	return t.UTC().Format(time.RFC3339)
}
