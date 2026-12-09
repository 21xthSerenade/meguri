package auth

import (
	"crypto/subtle"
	"strings"

	"github.com/tyler-smith/go-bip39"
)

// NewSeedPhrase generates a fresh 12-word BIP39 mnemonic (128-bit
// entropy). The words come from the standard English BIP39 wordlist;
// the phrase is shown to the user once at register time and stored
// encrypted with the device key — never in plaintext, never logged.
func NewSeedPhrase() (string, error) {
	entropy, err := bip39.NewEntropy(128)
	if err != nil {
		return "", err
	}
	return bip39.NewMnemonic(entropy)
}

// NormalizeSeedPhrase lowercases the phrase, collapses whitespace and
// drops empty words, so "Word  WORD" and pastes with newlines still
// match the stored phrase.
func NormalizeSeedPhrase(phrase string) string {
	words := strings.Fields(strings.ToLower(strings.TrimSpace(phrase)))
	return strings.Join(words, " ")
}

// ValidSeedPhrase reports whether a phrase is a well-formed 12-word
// BIP39 mnemonic (right words, right checksum).
func ValidSeedPhrase(phrase string) bool {
	normalized := NormalizeSeedPhrase(phrase)
	if len(strings.Fields(normalized)) != 12 {
		return false
	}
	return bip39.IsMnemonicValid(normalized)
}

// seedMatches compares a user-supplied phrase with the stored one in
// constant time (after normalizing both sides).
func seedMatches(supplied, stored string) bool {
	a := NormalizeSeedPhrase(supplied)
	b := NormalizeSeedPhrase(stored)
	if len(a) != len(b) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}
