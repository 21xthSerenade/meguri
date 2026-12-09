package auth

import (
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"

	"github.com/21xthSerenade/meguri/internal/crypto"
)

// PasswordHashFormat is the stored password format:
// pbkdf2-sha256$<iterations>$<base64url salt>$<base64url hash>.
// PBKDF2-HMAC-SHA256 at 600_000 iterations (OWASP 2023), implemented
// in internal/crypto so this package stays stdlib + repo code.
const passwordHashFormat = "pbkdf2-sha256"

// HashPassword hashes a password for storage. The salt is fresh and
// random per password.
func HashPassword(password string) (string, error) {
	if err := validPassword(password); err != nil {
		return "", err
	}
	salt, err := crypto.GenerateSalt(16)
	if err != nil {
		return "", fmt.Errorf("auth: password salt: %w", err)
	}
	key, err := crypto.DeriveKey([]byte(password), salt, crypto.DefaultIterations)
	if err != nil {
		return "", fmt.Errorf("auth: derive password key: %w", err)
	}
	return fmt.Sprintf("%s$%d$%s$%s", passwordHashFormat, crypto.DefaultIterations,
		base64.RawURLEncoding.EncodeToString(salt),
		base64.RawURLEncoding.EncodeToString(key)), nil
}

// VerifyPassword checks a password against a stored hash. A malformed
// stored hash never verifies; the comparison is constant-time.
func VerifyPassword(password, stored string) bool {
	if password == "" || stored == "" {
		return false
	}
	parts := strings.Split(stored, "$")
	if len(parts) != 4 || parts[0] != passwordHashFormat {
		return false
	}
	var iterations int
	if _, err := fmt.Sscanf(parts[1], "%d", &iterations); err != nil || iterations <= 0 {
		return false
	}
	salt, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return false
	}
	want, err := base64.RawURLEncoding.DecodeString(parts[3])
	if err != nil {
		return false
	}
	got, err := crypto.DeriveKey([]byte(password), salt, iterations)
	if err != nil {
		return false
	}
	return subtle.ConstantTimeCompare(got, want) == 1
}

// ErrSeedMismatch is returned when a recovery seed phrase does not
// match the stored one.
var ErrSeedMismatch = errors.New("auth: seed phrase does not match this account")
