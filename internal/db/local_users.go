package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// LocalUser is a local Meguri account (row in local_users). The
// password is stored as a hash, never plaintext; the seed phrase is
// stored encrypted (see internal/crypto).
type LocalUser struct {
	ID                  string
	Name                string
	Email               string
	PasswordHash        string
	SeedPhraseEncrypted []byte
	CreatedAt           time.Time
	UpdatedAt           time.Time
}

// CreateLocalUser inserts a local user. ID, Email and PasswordHash are
// required; Email must be unique.
func (d *DB) CreateLocalUser(ctx context.Context, u LocalUser) error {
	if u.ID == "" || u.Email == "" || u.PasswordHash == "" {
		return errors.New("db: local user id, email and password_hash are required")
	}
	now := nowUTC()
	_, err := d.sql.ExecContext(ctx, `
		INSERT INTO local_users (id, name, email, password_hash, seed_phrase_encrypted, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)`,
		u.ID, u.Name, u.Email, u.PasswordHash, u.SeedPhraseEncrypted, now, now)
	if err != nil {
		return fmt.Errorf("db: create local user %q: %w", u.Email, err)
	}
	return nil
}

// GetLocalUserByEmail returns a local user by email, or sql.ErrNoRows.
func (d *DB) GetLocalUserByEmail(ctx context.Context, email string) (LocalUser, error) {
	var u LocalUser
	var created, updated string
	err := d.sql.QueryRowContext(ctx, `
		SELECT id, name, email, password_hash, seed_phrase_encrypted, created_at, updated_at
		FROM local_users WHERE email = ?`, email).Scan(
		&u.ID, &u.Name, &u.Email, &u.PasswordHash, &u.SeedPhraseEncrypted, &created, &updated)
	if err != nil {
		return LocalUser{}, fmt.Errorf("db: get local user %q: %w", email, err)
	}
	u.CreatedAt, u.UpdatedAt = parseTime(created), parseTime(updated)
	return u, nil
}

// GetLocalUser returns a local user by id, or sql.ErrNoRows.
func (d *DB) GetLocalUser(ctx context.Context, id string) (LocalUser, error) {
	var u LocalUser
	var created, updated string
	err := d.sql.QueryRowContext(ctx, `
		SELECT id, name, email, password_hash, seed_phrase_encrypted, created_at, updated_at
		FROM local_users WHERE id = ?`, id).Scan(
		&u.ID, &u.Name, &u.Email, &u.PasswordHash, &u.SeedPhraseEncrypted, &created, &updated)
	if err != nil {
		return LocalUser{}, fmt.Errorf("db: get local user %q: %w", id, err)
	}
	u.CreatedAt, u.UpdatedAt = parseTime(created), parseTime(updated)
	return u, nil
}

// UpdateLocalUserPassword replaces a user's password hash (and, when
// provided, the encrypted seed phrase).
func (d *DB) UpdateLocalUserPassword(ctx context.Context, id, passwordHash string, seedPhraseEncrypted []byte) error {
	if passwordHash == "" {
		return errors.New("db: password_hash is required")
	}
	res, err := d.sql.ExecContext(ctx, `
		UPDATE local_users SET password_hash = ?, seed_phrase_encrypted = ?, updated_at = ? WHERE id = ?`,
		passwordHash, seedPhraseEncrypted, nowUTC(), id)
	if err != nil {
		return fmt.Errorf("db: update local user %q: %w", id, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("db: update local user %q: %w", id, err)
	}
	if n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// DeleteLocalUser removes a local user.
func (d *DB) DeleteLocalUser(ctx context.Context, id string) error {
	res, err := d.sql.ExecContext(ctx, `DELETE FROM local_users WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("db: delete local user %q: %w", id, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("db: delete local user %q: %w", id, err)
	}
	if n == 0 {
		return sql.ErrNoRows
	}
	return nil
}
