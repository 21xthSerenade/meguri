// Package auth is Meguri's local account system (Auth/Sync slice,
// v0.3.0): register/login with a password hashed in SQLite, a 12-word
// seed phrase for recovery, sessions, manual device-pairing tokens
// (QR + 6-digit code, one token, 5 minutes, single use), and encrypted
// backup/restore.
//
// There is no central server and no email verification: register
// completes immediately, the account lives in the local SQLite file,
// and the password hash never leaves the device except inside an
// encrypted backup snapshot the user exports themselves. Login is
// optional: with no local account the app works fully offline, and
// the dashboard API stays open; once an account exists the dashboard
// API requires a session (see internal/api). The OpenAI-compatible
// /v1 API stays localhost-only either way — loopback is its auth.
//
// One local account per device: Meguri is a single-user localhost app,
// and a second account on the same device would only confuse which
// data belongs to whom. The error message says so.
package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/21xthSerenade/meguri/internal/crypto"
	"github.com/21xthSerenade/meguri/internal/db"
)

// SessionTTL is how long a login session lasts (30 days, like a
// long-lived local login; logout deletes it immediately).
const SessionTTL = 30 * 24 * time.Hour

// PairTTL is the lifetime of a generated pairing token: 5 minutes,
// with a countdown in Settings > Account & Sync.
const PairTTL = 5 * time.Minute

// CookieName is the session cookie.
const CookieName = "meguri_session"

// ErrNoAccount is returned when the device has no local account yet.
var ErrNoAccount = errors.New("auth: no local account on this device")

// ErrInvalidCredentials is returned for a wrong email/password (one
// message for both, so login does not reveal which accounts exist).
var ErrInvalidCredentials = errors.New("auth: wrong email or password")

// ErrAccountExists is returned when registering while an account
// already exists on this device.
var ErrAccountExists = errors.New("auth: an account already exists on this device — sign in instead")

// ErrNoActiveToken is returned by RedeemPair when no pairing token is
// active on the old device.
var ErrNoActiveToken = errors.New("auth: no active token — on the old device, open Settings > Account & Sync and tap Create token first")

// ErrWrongCode is returned by RedeemPair when the code does not match:
// the old token was burned and a fresh one was generated on the old
// device, so the user must read the new code there.
var ErrWrongCode = errors.New("auth: wrong code — the old token was voided and a new token was created on the old device; check the latest code in Settings > Account & Sync there, then try again")

// ErrWrongAccount is returned by RedeemPair when the optional email
// does not match the account the token belongs to. The token is NOT
// burned: a mistyped email is not a wrong code.
var ErrWrongAccount = errors.New("auth: the email does not match the account this token belongs to")

// Service owns local auth state. DB is the SQLite store; deviceKey
// encrypts seed phrases and re-encrypts backup secrets on import.
type Service struct {
	db        *db.DB
	deviceKey []byte

	mu       sync.Mutex
	attempts map[string]*attemptWindow // login rate limiting, per email
}

type attemptWindow struct {
	count     int
	windowEnd time.Time
}

// New builds a Service. deviceKey must be 32 bytes (the device key
// from crypto.LoadOrCreateDeviceKey).
func New(database *db.DB, deviceKey []byte) (*Service, error) {
	if database == nil {
		return nil, errors.New("auth: db is required")
	}
	if len(deviceKey) != crypto.DeviceKeySize {
		return nil, fmt.Errorf("auth: device key must be %d bytes", crypto.DeviceKeySize)
	}
	return &Service{db: database, deviceKey: deviceKey, attempts: map[string]*attemptWindow{}}, nil
}

// DB exposes the store for handlers that need it (backup timestamps).
func (s *Service) DB() *db.DB { return s.db }

// --- small helpers ---

func randomHex(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("auth: random: %w", err)
	}
	return hex.EncodeToString(b), nil
}

func sha256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func normalizeEmail(email string) string {
	return strings.ToLower(strings.TrimSpace(email))
}

// validPassword enforces the only password rule: at least 8
// characters. Meguri is localhost-only; the rule stops accidental
// one-character passwords, not a determined attacker.
func validPassword(password string) error {
	if len([]rune(password)) < 8 {
		return errors.New("auth: password must be at least 8 characters")
	}
	return nil
}

// checkLoginRateLimit allows 5 failed logins per email per 15 minutes.
// It returns an error when the window is exhausted; recordLoginFailure
// advances the counter. Success resets the window.
func (s *Service) checkLoginRateLimit(email string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	w, ok := s.attempts[email]
	if !ok || now.After(w.windowEnd) {
		s.attempts[email] = &attemptWindow{count: 0, windowEnd: now.Add(15 * time.Minute)}
		return nil
	}
	if w.count >= 5 {
		return fmt.Errorf("auth: too many failed logins for this email — try again in %s", time.Until(w.windowEnd).Round(time.Minute))
	}
	return nil
}

func (s *Service) recordLoginFailure(email string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	w, ok := s.attempts[email]
	if !ok || now.After(w.windowEnd) {
		s.attempts[email] = &attemptWindow{count: 1, windowEnd: now.Add(15 * time.Minute)}
		return
	}
	w.count++
}

func (s *Service) resetLoginAttempts(email string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.attempts, email)
}
