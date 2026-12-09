package auth

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/21xthSerenade/meguri/internal/crypto"
	"github.com/21xthSerenade/meguri/internal/db"
)

// PublicUser is the safe view of a local account returned to the UI:
// no password hash, no encrypted seed.
type PublicUser struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Email     string    `json:"email"`
	CreatedAt time.Time `json:"created_at"`
}

func publicUser(u db.LocalUser) PublicUser {
	return PublicUser{ID: u.ID, Name: u.Name, Email: u.Email, CreatedAt: u.CreatedAt}
}

// HasUser reports whether this device has a local account at all.
// With no account the app works fully offline and login is skipped.
func (s *Service) HasUser(ctx context.Context) (bool, error) {
	users, err := s.db.ListLocalUsers(ctx)
	if err != nil {
		return false, err
	}
	return len(users) > 0, nil
}

// firstUser returns the device's (single) local account.
func (s *Service) firstUser(ctx context.Context) (db.LocalUser, error) {
	users, err := s.db.ListLocalUsers(ctx)
	if err != nil {
		return db.LocalUser{}, err
	}
	if len(users) == 0 {
		return db.LocalUser{}, ErrNoAccount
	}
	return users[0], nil
}

// Register creates the device's local account and logs it in. It
// completes immediately: no email verification, no server. It returns
// the new user, the 12-word seed phrase (shown once — the UI must
// display it and let the user copy it), and a fresh session token.
// One account per device (C21): a second register is rejected with
// ErrAccountExists — the data model has no per-user isolation, so a
// second account would share the first account's data.
func (s *Service) Register(ctx context.Context, name, email, password, deviceLabel string) (PublicUser, string, string, error) {
	email = normalizeEmail(email)
	if email == "" || !strings.Contains(email, "@") {
		return PublicUser{}, "", "", errors.New("auth: a valid email is required")
	}
	if err := validPassword(password); err != nil {
		return PublicUser{}, "", "", err
	}
	has, err := s.HasUser(ctx)
	if err != nil {
		return PublicUser{}, "", "", err
	}
	if has {
		return PublicUser{}, "", "", ErrAccountExists
	}
	hash, err := HashPassword(password)
	if err != nil {
		return PublicUser{}, "", "", err
	}
	seed, err := NewSeedPhrase()
	if err != nil {
		return PublicUser{}, "", "", fmt.Errorf("auth: seed phrase: %w", err)
	}
	encSeed, err := crypto.Encrypt(s.deviceKey, []byte(seed))
	if err != nil {
		return PublicUser{}, "", "", fmt.Errorf("auth: encrypt seed phrase: %w", err)
	}
	id, err := randomHex(16)
	if err != nil {
		return PublicUser{}, "", "", err
	}
	user := db.LocalUser{
		ID:                  id,
		Name:                strings.TrimSpace(name),
		Email:               email,
		PasswordHash:        hash,
		SeedPhraseEncrypted: encSeed,
	}
	if err := s.db.CreateLocalUser(ctx, user); err != nil {
		return PublicUser{}, "", "", err
	}
	// The DB stamps created_at at insert time; re-read so the
	// register response shows the real timestamp, not the zero one.
	if stored, err := s.db.GetLocalUserByEmail(ctx, email); err == nil {
		user = stored
	}
	token, err := s.createSession(ctx, user.ID, deviceLabel)
	if err != nil {
		return PublicUser{}, "", "", err
	}
	return publicUser(user), seed, token, nil
}

// Login checks email + password and returns a fresh session token.
// The error is the same for an unknown email and a wrong password.
func (s *Service) Login(ctx context.Context, email, password, deviceLabel string) (PublicUser, string, error) {
	email = normalizeEmail(email)
	if err := s.checkLoginRateLimit(email); err != nil {
		return PublicUser{}, "", err
	}
	_ = s.db.DeleteExpiredAuthSessions(ctx)
	user, err := s.db.GetLocalUserByEmail(ctx, email)
	if err != nil {
		s.recordLoginFailure(email)
		return PublicUser{}, "", ErrInvalidCredentials
	}
	if !VerifyPassword(password, user.PasswordHash) {
		s.recordLoginFailure(email)
		return PublicUser{}, "", ErrInvalidCredentials
	}
	s.resetLoginAttempts(email)
	token, err := s.createSession(ctx, user.ID, deviceLabel)
	if err != nil {
		return PublicUser{}, "", err
	}
	return publicUser(user), token, nil
}

// CreateSessionForUser starts a session for a user id (used after a
// restore creates the account on a fresh device).
func (s *Service) CreateSessionForUser(ctx context.Context, userID, deviceLabel string) (string, error) {
	if _, err := s.db.GetLocalUser(ctx, userID); err != nil {
		return "", fmt.Errorf("auth: unknown user: %w", err)
	}
	return s.createSession(ctx, userID, deviceLabel)
}

// createSession stores a new session and returns its bearer token.
// Only the SHA-256 hash is stored; the token itself is returned once.
func (s *Service) createSession(ctx context.Context, userID, deviceLabel string) (string, error) {
	raw, err := randomHex(32)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256([]byte(raw))
	id, err := randomHex(16)
	if err != nil {
		return "", err
	}
	err = s.db.CreateAuthSession(ctx, db.AuthSession{
		ID:          id,
		UserID:      userID,
		TokenHash:   hex.EncodeToString(sum[:]),
		DeviceLabel: deviceLabel,
		ExpiresAt:   time.Now().Add(SessionTTL),
	})
	if err != nil {
		return "", fmt.Errorf("auth: create session: %w", err)
	}
	return raw, nil
}

// ValidateSession checks a bearer token and returns its user. An
// expired session is deleted. last_seen_at is refreshed at most once
// an hour so a validation does not write on every request.
func (s *Service) ValidateSession(ctx context.Context, token string) (PublicUser, error) {
	if strings.TrimSpace(token) == "" {
		return PublicUser{}, errors.New("auth: no session")
	}
	sum := sha256.Sum256([]byte(token))
	sess, err := s.db.GetAuthSessionByTokenHash(ctx, hex.EncodeToString(sum[:]))
	if err != nil {
		return PublicUser{}, errors.New("auth: invalid session")
	}
	if time.Now().After(sess.ExpiresAt) {
		_ = s.db.DeleteAuthSession(ctx, sess.ID)
		return PublicUser{}, errors.New("auth: session expired — sign in again")
	}
	if time.Since(sess.LastSeenAt) > time.Hour {
		_ = s.db.TouchAuthSession(ctx, sess.ID)
	}
	user, err := s.db.GetLocalUser(ctx, sess.UserID)
	if err != nil {
		return PublicUser{}, errors.New("auth: account not found")
	}
	return publicUser(user), nil
}

// Logout deletes one session (sign out on this device/browser).
func (s *Service) Logout(ctx context.Context, token string) error {
	if strings.TrimSpace(token) == "" {
		return nil
	}
	sum := sha256.Sum256([]byte(token))
	sess, err := s.db.GetAuthSessionByTokenHash(ctx, hex.EncodeToString(sum[:]))
	if err != nil {
		return nil // already gone
	}
	return s.db.DeleteAuthSession(ctx, sess.ID)
}

// PasswordChangeResult is what a password change returns besides an
// error: how many local backup files were re-encrypted under the new
// password (C19), and a warning when some — or all — could not be.
// When no local backup files exist there is nothing to re-encrypt,
// so the warning is returned as before: old backups (exported files
// the user downloaded) still need the old password.
type PasswordChangeResult struct {
	Warning     string `json:"warning,omitempty"`
	Reencrypted int    `json:"reencrypted_backups,omitempty"`
	Failed      int    `json:"reencrypt_failed,omitempty"`
}

// OldBackupsWarning is the warning every password change carries.
const OldBackupsWarning = "Old backups are still encrypted with the old password — keep the old password somewhere safe, or export a new backup with the new password."

// ChangePassword verifies the current password, sets a new one, and
// signs out every other session. It also re-encrypts the local
// backup files (C19): the current password IS the old backup
// password, so the files in <data>/backups/ are decrypted with it
// and rewritten under the new password (fresh salt each). When
// files were re-encrypted the warning clears — the backups open
// with the new password now. When there are no local files the
// warning stays (downloaded copies still need the old password);
// when some files could not be opened the warning says how many.
// The seed phrase is unaffected, it is encrypted with the device
// key, not the password.
func (s *Service) ChangePassword(ctx context.Context, token, currentPassword, newPassword string) (PasswordChangeResult, error) {
	user, err := s.userForSession(ctx, token)
	if err != nil {
		return PasswordChangeResult{}, err
	}
	if !VerifyPassword(currentPassword, user.PasswordHash) {
		return PasswordChangeResult{}, ErrInvalidCredentials
	}
	if err := validPassword(newPassword); err != nil {
		return PasswordChangeResult{}, err
	}
	hash, err := HashPassword(newPassword)
	if err != nil {
		return PasswordChangeResult{}, err
	}
	if err := s.db.UpdateLocalUserPassword(ctx, user.ID, hash, user.SeedPhraseEncrypted); err != nil {
		return PasswordChangeResult{}, fmt.Errorf("auth: change password: %w", err)
	}
	sum := sha256.Sum256([]byte(token))
	if sess, err := s.db.GetAuthSessionByTokenHash(ctx, hex.EncodeToString(sum[:])); err == nil {
		// Keep this session, drop the rest.
		_ = s.db.DeleteAuthSessionsExcept(ctx, user.ID, sess.ID)
	}
	res := PasswordChangeResult{Warning: OldBackupsWarning}
	re, _ := s.ReencryptLocalBackups(ctx, currentPassword, newPassword)
	res.Reencrypted, res.Failed = re.Reencrypted, re.Failed
	switch {
	case re.Reencrypted > 0 && re.Failed == 0:
		// Every local backup now opens with the new password.
		res.Warning = ""
	case re.Failed > 0:
		res.Warning = fmt.Sprintf("Re-encrypted %d backup(s) with the new password, but %d backup(s) could not be opened with the old password and still need it: %s", re.Reencrypted, re.Failed, OldBackupsWarning)
	}
	return res, nil
}

// SeedPhrase returns the stored 12-word phrase after re-authenticating
// with the password. The phrase is decrypted with the device key.
func (s *Service) SeedPhrase(ctx context.Context, token, password string) (string, error) {
	user, err := s.userForSession(ctx, token)
	if err != nil {
		return "", err
	}
	if !VerifyPassword(password, user.PasswordHash) {
		return "", ErrInvalidCredentials
	}
	return s.decryptSeed(user)
}

// RegenerateSeed replaces the stored phrase with a fresh 12 words
// (after password re-auth) and returns the new phrase, shown once.
func (s *Service) RegenerateSeed(ctx context.Context, token, password string) (string, error) {
	user, err := s.userForSession(ctx, token)
	if err != nil {
		return "", err
	}
	if !VerifyPassword(password, user.PasswordHash) {
		return "", ErrInvalidCredentials
	}
	seed, err := NewSeedPhrase()
	if err != nil {
		return "", fmt.Errorf("auth: seed phrase: %w", err)
	}
	enc, err := crypto.Encrypt(s.deviceKey, []byte(seed))
	if err != nil {
		return "", fmt.Errorf("auth: encrypt seed phrase: %w", err)
	}
	if err := s.db.UpdateLocalUserPassword(ctx, user.ID, user.PasswordHash, enc); err != nil {
		return "", fmt.Errorf("auth: store seed phrase: %w", err)
	}
	return seed, nil
}

// RecoverWithSeed resets the password using the 12-word phrase, for
// the "forgot password" flow. The old password is not needed; all
// sessions are deleted so every device signs in again with the new
// password. The old password is also NOT known here, so local
// backups cannot be re-encrypted in this call — the warning stays,
// and the user can re-encrypt later with
// POST /api/v3/auth/backups/reencrypt once they remember the old
// password (the endpoint takes the old password + the current one).
func (s *Service) RecoverWithSeed(ctx context.Context, email, seed, newPassword string) (PasswordChangeResult, error) {
	email = normalizeEmail(email)
	user, err := s.db.GetLocalUserByEmail(ctx, email)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return PasswordChangeResult{}, ErrSeedMismatch
		}
		return PasswordChangeResult{}, err
	}
	stored, err := s.decryptSeed(user)
	if err != nil {
		return PasswordChangeResult{}, ErrSeedMismatch
	}
	if !seedMatches(seed, stored) {
		return PasswordChangeResult{}, ErrSeedMismatch
	}
	if err := validPassword(newPassword); err != nil {
		return PasswordChangeResult{}, err
	}
	hash, err := HashPassword(newPassword)
	if err != nil {
		return PasswordChangeResult{}, err
	}
	if err := s.db.UpdateLocalUserPassword(ctx, user.ID, hash, user.SeedPhraseEncrypted); err != nil {
		return PasswordChangeResult{}, fmt.Errorf("auth: recover password: %w", err)
	}
	_ = s.db.DeleteAuthSessionsForUser(ctx, user.ID)
	return PasswordChangeResult{Warning: OldBackupsWarning}, nil
}

func (s *Service) decryptSeed(user db.LocalUser) (string, error) {
	if len(user.SeedPhraseEncrypted) == 0 {
		return "", errors.New("auth: no seed phrase stored for this account")
	}
	plain, err := crypto.Decrypt(s.deviceKey, user.SeedPhraseEncrypted)
	if err != nil {
		return "", errors.New("auth: cannot decrypt seed phrase")
	}
	return string(plain), nil
}

// userForSession resolves a bearer token to the full stored user row
// (including the password hash) for password checks.
func (s *Service) userForSession(ctx context.Context, token string) (db.LocalUser, error) {
	if strings.TrimSpace(token) == "" {
		return db.LocalUser{}, errors.New("auth: no session")
	}
	sum := sha256.Sum256([]byte(token))
	sess, err := s.db.GetAuthSessionByTokenHash(ctx, hex.EncodeToString(sum[:]))
	if err != nil {
		return db.LocalUser{}, errors.New("auth: invalid session")
	}
	if time.Now().After(sess.ExpiresAt) {
		_ = s.db.DeleteAuthSession(ctx, sess.ID)
		return db.LocalUser{}, errors.New("auth: session expired — sign in again")
	}
	return s.db.GetLocalUser(ctx, sess.UserID)
}
