// Package crypto encrypts secrets at rest (API keys, OAuth tokens) with
// AES-256-GCM and derives encryption keys from user passwords with
// PBKDF2-HMAC-SHA256. Standard library only; no external dependencies.
//
// Secrets are never logged by this package. Callers must not log the
// plaintext, the key, or the ciphertext either: ciphertext is opaque
// bytes, but logging it still leaks that a secret exists and its length.
package crypto

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
)

// KeySize is the only accepted key length: AES-256.
const KeySize = 32

// NonceSize is the GCM nonce length.
const NonceSize = 12

// DefaultIterations is the PBKDF2 iteration count used when callers do
// not pick their own. 600_000 matches the OWASP 2023 recommendation
// for PBKDF2-HMAC-SHA256.
const DefaultIterations = 600_000

// Encrypt encrypts plaintext with AES-256-GCM under key. The output is
// nonce || ciphertext, with a fresh random nonce per call, so encrypting
// the same plaintext twice gives different bytes. key must be 32 bytes.
func Encrypt(key, plaintext []byte) ([]byte, error) {
	aead, err := newAEAD(key)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, NonceSize)
	if _, err := rand.Read(nonce); err != nil {
		return nil, fmt.Errorf("crypto: random nonce: %w", err)
	}
	// Seal appends the ciphertext (with auth tag) to nonce, giving the
	// nonce || ciphertext layout Decrypt expects.
	return aead.Seal(nonce, nonce, plaintext, nil), nil
}

// Decrypt reverses Encrypt. It fails on a wrong key, tampered bytes, a
// truncated value, or a bad key length. The error never reveals which
// check failed in a way that helps an attacker; callers should treat
// any error as "cannot decrypt".
func Decrypt(key, ciphertext []byte) ([]byte, error) {
	aead, err := newAEAD(key)
	if err != nil {
		return nil, err
	}
	if len(ciphertext) < NonceSize {
		return nil, errors.New("crypto: ciphertext too short")
	}
	nonce, ct := ciphertext[:NonceSize], ciphertext[NonceSize:]
	pt, err := aead.Open(nil, nonce, ct, nil)
	if err != nil {
		return nil, errors.New("crypto: decryption failed (wrong key or tampered data)")
	}
	return pt, nil
}

func newAEAD(key []byte) (cipher.AEAD, error) {
	if len(key) != KeySize {
		return nil, fmt.Errorf("crypto: key must be %d bytes, got %d", KeySize, len(key))
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("crypto: aes: %w", err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("crypto: gcm: %w", err)
	}
	return aead, nil
}

// DeriveKey derives a 32-byte key from password and salt with
// PBKDF2-HMAC-SHA256 (RFC 2898), implemented on the standard library so
// the package needs no golang.org/x/crypto dependency. iterations must
// be positive; use DefaultIterations unless a caller has a measured
// reason to differ. The salt must be random per password (see
// GenerateSalt) and stored alongside the ciphertext.
func DeriveKey(password, salt []byte, iterations int) ([]byte, error) {
	if len(password) == 0 {
		return nil, errors.New("crypto: password is empty")
	}
	if len(salt) == 0 {
		return nil, errors.New("crypto: salt is empty")
	}
	if iterations <= 0 {
		return nil, errors.New("crypto: iterations must be > 0")
	}
	return pbkdf2SHA256(password, salt, iterations, KeySize), nil
}

// GenerateSalt returns n random bytes for use as a PBKDF2 salt.
func GenerateSalt(n int) ([]byte, error) {
	if n <= 0 {
		return nil, errors.New("crypto: salt length must be > 0")
	}
	salt := make([]byte, n)
	if _, err := rand.Read(salt); err != nil {
		return nil, fmt.Errorf("crypto: random salt: %w", err)
	}
	return salt, nil
}

// pbkdf2SHA256 is PBKDF2 with HMAC-SHA256 as the PRF. It exists here
// instead of importing golang.org/x/crypto/pbkdf2 so this package stays
// stdlib-only.
func pbkdf2SHA256(password, salt []byte, iterations, keyLen int) []byte {
	hashLen := sha256.Size
	numBlocks := (keyLen + hashLen - 1) / hashLen
	out := make([]byte, 0, numBlocks*hashLen)
	for block := 1; block <= numBlocks; block++ {
		// U1 = PRF(password, salt || INT32_BE(block))
		mac := hmac.New(sha256.New, password)
		mac.Write(salt)
		var blockNum [4]byte
		binary.BigEndian.PutUint32(blockNum[:], uint32(block))
		mac.Write(blockNum[:])
		u := mac.Sum(nil)
		t := append([]byte(nil), u...)
		// U2..Uc, XORed into T.
		for i := 1; i < iterations; i++ {
			mac = hmac.New(sha256.New, password)
			mac.Write(u)
			u = mac.Sum(nil)
			for j := range t {
				t[j] ^= u[j]
			}
		}
		out = append(out, t...)
	}
	return out[:keyLen]
}
