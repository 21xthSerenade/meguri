package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"strings"
	"sync"
	"time"

	"github.com/21xthSerenade/meguri/internal/crypto"
	"github.com/21xthSerenade/meguri/internal/db"
)

// PairTokenInfo is what the UI shows for an active pairing token: the
// 6-digit code, its expiry, and the QR image URL. The random token
// string itself is never shown: the QR encodes the same 6-digit code,
// one token, two displays.
type PairTokenInfo struct {
	Active      bool      `json:"active"`
	Code        string    `json:"code,omitempty"`
	ExpiresAt   time.Time `json:"expires_at,omitempty"`
	ExpiresIn   int       `json:"expires_in_seconds,omitempty"`
	Regenerated bool      `json:"regenerated,omitempty"`
}

// QRPayload is the exact string the QR code encodes: the same 6-digit
// code the user can type by hand. Scanning it is typing it.
func QRPayload(code string) string {
	return "meguri://pair?code=" + code
}

// pairKey derives the snapshot encryption key from a 6-digit code.
// Both devices know the code (typed or scanned), so both can derive
// it; the code is single-use and 5 minutes old at most, which bounds
// the key's life the same way it bounds the code's.
func pairKey(code string) []byte {
	sum := sha256.Sum256([]byte("meguri-pair-v1:" + code))
	return sum[:]
}

// GeneratePair creates a fresh pairing token for the signed-in user.
// It is MANUAL only: the user taps Generate in Settings > Account &
// Sync. Any previous active token is burned first, so at most one
// token is ever active. Nothing is generated when the page is merely
// opened — the status endpoint only reports (and regenerates an
// EXPIRED token, which is already dead).
func (s *Service) GeneratePair(ctx context.Context, token string) (PairTokenInfo, error) {
	user, err := s.userForSession(ctx, token)
	if err != nil {
		return PairTokenInfo{}, err
	}
	_ = s.db.DeleteExpiredPairTokens(ctx)
	return s.newPairToken(ctx, user.ID)
}

func (s *Service) newPairToken(ctx context.Context, userID string) (PairTokenInfo, error) {
	// Burn any previous active token first: one active token max.
	old, _ := s.db.ListActivePairTokens(ctx, userID)
	if err := s.db.DeleteActivePairTokensForUser(ctx, userID); err != nil {
		return PairTokenInfo{}, err
	}
	for _, t := range old {
		pairCodes.del(t.ID)
	}
	n, err := rand.Int(rand.Reader, big.NewInt(1000000))
	if err != nil {
		return PairTokenInfo{}, fmt.Errorf("auth: pair code: %w", err)
	}
	code := fmt.Sprintf("%06d", n.Int64())
	raw, err := randomHex(32)
	if err != nil {
		return PairTokenInfo{}, err
	}
	id, err := randomHex(16)
	if err != nil {
		return PairTokenInfo{}, err
	}
	expires := time.Now().Add(PairTTL)
	err = s.db.CreateAuthPairToken(ctx, db.AuthPairToken{
		ID:        id,
		UserID:    userID,
		CodeHash:  sha256Hex(code),
		Token:     raw,
		ExpiresAt: expires,
	})
	if err != nil {
		return PairTokenInfo{}, fmt.Errorf("auth: create pair token: %w", err)
	}
	// Remember the plaintext code in memory only, so PairStatus can
	// keep showing it until it expires or is used. The DB holds the
	// hash alone. An encrypted copy also goes to the settings table
	// so a restart inside the 5-minute window keeps the same code.
	pairCodes.set(id, code)
	s.storePairCode(ctx, id, code, expires)
	return PairTokenInfo{
		Active:    true,
		Code:      code,
		ExpiresAt: expires,
		ExpiresIn: int(time.Until(expires).Seconds()),
	}, nil
}

// PairStatus returns the active token for the signed-in user, if any.
// An EXPIRED token is burned and a fresh one is generated
// automatically (C18, GOAL.md: "Setelah 5 menit habis, otomatis
// berubah / generate ulang"), so the Settings page never shows a dead
// code: after 5 minutes the code changes by itself. A token is never
// generated just because the page was opened — only an expired one is
// replaced. When the user never generated a token at all, the status
// stays inactive: Generate is manual-only, exactly as specified.
//
// Restart: the code survives a server restart inside its 5-minute
// window. The plaintext code is kept in memory for display, and a
// device-key-encrypted copy lives in the settings table (see
// storePairCode); after a restart PairStatus reloads it from there,
// so the user keeps seeing the same code + countdown. Only when
// neither memory nor the stored copy knows the code (corrupt or
// missing setting) is a fresh one generated.
func (s *Service) PairStatus(ctx context.Context, token string) (PairTokenInfo, error) {
	user, err := s.userForSession(ctx, token)
	if err != nil {
		return PairTokenInfo{}, err
	}
	// Remember whether a token existed before the expired ones are
	// swept: that is what distinguishes "expired, regenerate" from
	// "never generated, stay inactive".
	expired, _ := s.db.ListExpiredPairTokens(ctx, user.ID)
	_ = s.db.DeleteExpiredPairTokens(ctx)
	active, err := s.db.ListActivePairTokens(ctx, user.ID)
	if err != nil {
		return PairTokenInfo{}, err
	}
	if len(active) == 0 {
		_ = s.clearPairCode(ctx)
		if len(expired) > 0 {
			// The user's token died of old age: generate its
			// replacement automatically, with the new code + countdown.
			info, err := s.newPairToken(ctx, user.ID)
			if err != nil {
				return PairTokenInfo{}, err
			}
			info.Regenerated = true
			return info, nil
		}
		return PairTokenInfo{Active: false}, nil
	}
	// The code itself is not stored, only its hash — but the UI needs
	// to keep showing the code while it is alive. The code is kept in
	// memory for the life of this process (see pairCodes); a server
	// restart invalidates the display, not the token: the user taps
	// Generate again. The status call therefore cannot return the
	// code from the database alone.
	code := s.pairCodeFor(active[0].ID)
	if code == "" {
		// Unknown to this process: reload the encrypted copy from
		// the settings table (restart inside the 5-minute window).
		if stored, ok := s.loadPairCode(ctx, active[0].ID); ok {
			pairCodes.set(active[0].ID, stored)
			code = stored
		}
	}
	if code == "" {
		// No copy anywhere (corrupt or missing setting): burn it
		// and generate a fresh one the user can actually see.
		info, err := s.newPairToken(ctx, user.ID)
		if err != nil {
			return PairTokenInfo{}, err
		}
		info.Regenerated = true
		return info, nil
	}
	return PairTokenInfo{
		Active:    true,
		Code:      code,
		ExpiresAt: active[0].ExpiresAt,
		ExpiresIn: int(time.Until(active[0].ExpiresAt).Seconds()),
	}, nil
}

// pairCodeSetting is the settings key holding the active pairing
// code, encrypted with the device key. One active token max, so one
// key is enough; it is cleared when the token is spent or expires.
// The value is JSON: {"id": token id, "code": base64(device-key
// encrypted 6-digit code), "expires_at": RFC3339}. The settings
// table is included in backup snapshots, but the value is encrypted
// with this device's device key, so another device cannot open it —
// its PairStatus regenerates instead. The code expires in 5 minutes
// at most, which bounds the stored copy's life the same way it
// bounds the token's.
const pairCodeSetting = "auth:pair_code"

type storedPairCode struct {
	ID        string `json:"id"`
	Code      string `json:"code"`
	ExpiresAt string `json:"expires_at"`
}

// storePairCode saves an encrypted copy of the active code. Best
// effort: if the write fails, the in-memory copy still serves this
// process and only a restart loses the code (PairStatus regenerates
// then, as before).
func (s *Service) storePairCode(ctx context.Context, tokenID, code string, expires time.Time) {
	enc, err := crypto.Encrypt(s.deviceKey, []byte(code))
	if err != nil {
		return
	}
	raw, err := json.Marshal(storedPairCode{
		ID:        tokenID,
		Code:      base64.StdEncoding.EncodeToString(enc),
		ExpiresAt: expires.UTC().Format(time.RFC3339),
	})
	if err != nil {
		return
	}
	_ = s.db.SetSetting(ctx, pairCodeSetting, string(raw))
}

// loadPairCode returns the stored code for tokenID, or ("", false)
// when there is no usable stored copy (missing, expired, wrong id,
// or undecryptable). A bad copy is deleted so it cannot shadow a
// fresh token.
func (s *Service) loadPairCode(ctx context.Context, tokenID string) (string, bool) {
	raw, found, err := s.db.GetSetting(ctx, pairCodeSetting)
	if err != nil || !found || strings.TrimSpace(raw) == "" {
		return "", false
	}
	var stored storedPairCode
	if err := json.Unmarshal([]byte(raw), &stored); err != nil {
		_ = s.clearPairCode(ctx)
		return "", false
	}
	expires, _ := time.Parse(time.RFC3339, stored.ExpiresAt)
	if stored.ID != tokenID || !expires.After(time.Now()) {
		_ = s.clearPairCode(ctx)
		return "", false
	}
	enc, err := base64.StdEncoding.DecodeString(stored.Code)
	if err != nil {
		_ = s.clearPairCode(ctx)
		return "", false
	}
	plain, err := crypto.Decrypt(s.deviceKey, enc)
	if err != nil {
		_ = s.clearPairCode(ctx)
		return "", false
	}
	if len(plain) != 6 {
		_ = s.clearPairCode(ctx)
		return "", false
	}
	return string(plain), true
}

// clearPairCode removes the stored copy (token spent or expired).
func (s *Service) clearPairCode(ctx context.Context) error {
	return s.db.DeleteSetting(ctx, pairCodeSetting)
}

// pairCodes keeps the plaintext of live pairing codes in memory only
// (never on disk, never logged). The database holds only the hash, so
// a stolen database file cannot be used to redeem a token.
var pairCodes = newPairCodeStore()

type pairCodeStore struct {
	mu    sync.RWMutex
	codes map[string]string
}

func newPairCodeStore() *pairCodeStore {
	return &pairCodeStore{codes: map[string]string{}}
}

func (s *pairCodeStore) set(id, code string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.codes[id] = code
}

func (s *pairCodeStore) get(id string) string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.codes[id]
}

func (s *pairCodeStore) del(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.codes, id)
}

// pairCodeFor returns the remembered plaintext code for a token id.
func (s *Service) pairCodeFor(tokenID string) string {
	return pairCodes.get(tokenID)
}

// RedeemResult is a successful pairing from the new device's side:
// the account it belongs to, plus the encrypted backup snapshot the
// new device restores (provider accounts, settings, memory). The
// snapshot is encrypted with the key derived from the code, so the
// new device — which typed or scanned that code — can open it.
type RedeemResult struct {
	User     PublicUser `json:"user"`
	Snapshot string     `json:"snapshot"` // base64 nonce||ciphertext, key = pairKey(code)
}

// RedeemPair spends a pairing token: the new device sends the 6-digit
// code (typed or scanned from the QR — same token) and, optionally,
// the account email. Rules, exactly as specified:
//   - empty email works: the code alone is enough;
//   - a matching email confirms the account;
//   - a different email rejects with "wrong account" and does NOT burn
//     the token (a mistyped email is not a wrong code);
//   - a wrong code burns the active token immediately and a fresh one
//     is generated on the old device, so the next attempt must use the
//     new code shown in its Settings;
//   - a correct code works once: the token is deleted right away and
//     can never be reused.
//
// C24: a successful redeem also issues a long-lived sync credential
// for the new device (deviceLabel is its user-agent label, "" when
// unknown) and embeds the grant in the snapshot, encrypted with the
// pair key. The pair code stays single-use; the credential is what
// lets the devices sync incrementally afterwards without re-pairing.
func (s *Service) RedeemPair(ctx context.Context, code, email, deviceLabel string) (RedeemResult, error) {
	code = strings.Map(func(r rune) rune {
		if r == ' ' || r == '-' {
			return -1
		}
		return r
	}, strings.TrimSpace(code))
	if len(code) != 6 {
		return RedeemResult{}, errors.New("auth: code must be 6 digits")
	}
	for _, r := range code {
		if r < '0' || r > '9' {
			return RedeemResult{}, errors.New("auth: code must be 6 digits")
		}
	}
	_ = s.db.DeleteExpiredPairTokens(ctx)
	active, err := s.db.ListAllActivePairTokens(ctx)
	if err != nil {
		return RedeemResult{}, err
	}
	if len(active) == 0 {
		return RedeemResult{}, ErrNoActiveToken
	}
	want := sha256Hex(code)
	var match *db.AuthPairToken
	for i := range active {
		if active[i].CodeHash == want {
			match = &active[i]
			break
		}
	}
	if match == nil {
		// Wrong code: burn the active token and auto-generate a fresh
		// one for the same user, so the owner can read the new code
		// in Settings without tapping anything.
		userID := active[0].UserID
		_ = s.db.DeleteActivePairTokensForUser(ctx, userID)
		if _, err := s.newPairToken(ctx, userID); err == nil {
			// The fresh code is remembered in memory for display.
		}
		return RedeemResult{}, ErrWrongCode
	}
	user, err := s.db.GetLocalUser(ctx, match.UserID)
	if err != nil {
		return RedeemResult{}, errors.New("auth: account for this token no longer exists")
	}
	if email = normalizeEmail(email); email != "" && email != user.Email {
		return RedeemResult{}, ErrWrongAccount
	}
	// Single use: delete the token before building the snapshot, so
	// even a crash mid-redeem cannot leave a reusable code behind.
	pairCodes.del(match.ID)
	_ = s.clearPairCode(ctx)
	if err := s.db.DeleteAuthPairToken(ctx, match.ID); err != nil {
		return RedeemResult{}, err
	}
	// C24: issue the long-lived sync credential for the new device
	// before building the snapshot, so the grant travels inside it.
	grant, err := s.IssueSyncCredential(ctx, user.ID, deviceLabel)
	if err != nil {
		return RedeemResult{}, fmt.Errorf("auth: issue sync credential: %w", err)
	}
	snapshot, err := s.buildSnapshot(ctx, user, pairKey(code), nil, &grant)
	if err != nil {
		return RedeemResult{}, fmt.Errorf("auth: build sync snapshot: %w", err)
	}
	return RedeemResult{User: publicUser(user), Snapshot: snapshot}, nil
}
