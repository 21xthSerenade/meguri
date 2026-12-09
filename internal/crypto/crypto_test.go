package crypto_test

import (
	"bytes"
	"testing"

	"github.com/21xthSerenade/meguri/internal/crypto"
)

func TestEncryptDecryptRoundTrip(t *testing.T) {
	key := make([]byte, 32)
	for i := range key {
		key[i] = byte(i)
	}
	for _, pt := range [][]byte{
		[]byte("sk-test-api-key-123"),
		[]byte(""),
		[]byte("oauth refresh token with unicode: sakura \u65e5"),
		bytes.Repeat([]byte("a"), 4096),
	} {
		ct, err := crypto.Encrypt(key, pt)
		if err != nil {
			t.Fatalf("Encrypt: %v", err)
		}
		if bytes.Equal(ct, pt) {
			t.Fatalf("ciphertext equals plaintext")
		}
		got, err := crypto.Decrypt(key, ct)
		if err != nil {
			t.Fatalf("Decrypt: %v", err)
		}
		if !bytes.Equal(got, pt) {
			t.Fatalf("round trip mismatch: got %q want %q", got, pt)
		}
	}
}

func TestEncryptIsRandomized(t *testing.T) {
	key := make([]byte, 32)
	pt := []byte("same plaintext")
	a, err := crypto.Encrypt(key, pt)
	if err != nil {
		t.Fatal(err)
	}
	b, err := crypto.Encrypt(key, pt)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(a, b) {
		t.Fatal("two encryptions of the same plaintext must differ (random nonce)")
	}
}

func TestDecryptWrongKeyFails(t *testing.T) {
	key := make([]byte, 32)
	wrong := make([]byte, 32)
	for i := range wrong {
		wrong[i] = 0xff
	}
	ct, err := crypto.Encrypt(key, []byte("secret"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := crypto.Decrypt(wrong, ct); err == nil {
		t.Fatal("Decrypt with the wrong key must fail")
	}
}

func TestDecryptTamperedCiphertextFails(t *testing.T) {
	key := make([]byte, 32)
	ct, err := crypto.Encrypt(key, []byte("secret"))
	if err != nil {
		t.Fatal(err)
	}
	tampered := append([]byte(nil), ct...)
	tampered[len(tampered)-1] ^= 0x01
	if _, err := crypto.Decrypt(key, tampered); err == nil {
		t.Fatal("Decrypt of tampered ciphertext must fail")
	}
	tamperedNonce := append([]byte(nil), ct...)
	tamperedNonce[0] ^= 0x01
	if _, err := crypto.Decrypt(key, tamperedNonce); err == nil {
		t.Fatal("Decrypt with a tampered nonce must fail")
	}
}

func TestDecryptTruncatedFails(t *testing.T) {
	key := make([]byte, 32)
	for _, ct := range [][]byte{nil, {}, {1, 2, 3}} {
		if _, err := crypto.Decrypt(key, ct); err == nil {
			t.Fatalf("Decrypt(%d bytes) must fail", len(ct))
		}
	}
}

func TestEncryptRejectsBadKeyLength(t *testing.T) {
	for _, key := range [][]byte{nil, make([]byte, 16), make([]byte, 24), make([]byte, 31), make([]byte, 33)} {
		if _, err := crypto.Encrypt(key, []byte("x")); err == nil {
			t.Fatalf("Encrypt with %d-byte key must fail", len(key))
		}
		if _, err := crypto.Decrypt(key, []byte("x")); err == nil {
			t.Fatalf("Decrypt with %d-byte key must fail", len(key))
		}
	}
}

func TestDeriveKey(t *testing.T) {
	salt := []byte("fixed-salt-16byte")
	k1, err := crypto.DeriveKey([]byte("correct horse"), salt, 1000)
	if err != nil {
		t.Fatal(err)
	}
	if len(k1) != 32 {
		t.Fatalf("derived key length = %d, want 32", len(k1))
	}
	k2, err := crypto.DeriveKey([]byte("correct horse"), salt, 1000)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(k1, k2) {
		t.Fatal("DeriveKey must be deterministic for the same inputs")
	}
	k3, err := crypto.DeriveKey([]byte("correct horse"), []byte("other-salt-16byt"), 1000)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(k1, k3) {
		t.Fatal("different salt must give a different key")
	}
	k4, err := crypto.DeriveKey([]byte("different password"), salt, 1000)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(k1, k4) {
		t.Fatal("different password must give a different key")
	}
	// Round trip through password-derived key.
	ct, err := crypto.Encrypt(k1, []byte("api-key-value"))
	if err != nil {
		t.Fatal(err)
	}
	got, err := crypto.Decrypt(k1, ct)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "api-key-value" {
		t.Fatalf("got %q", got)
	}
}

func TestDeriveKeyRejectsBadInput(t *testing.T) {
	if _, err := crypto.DeriveKey(nil, []byte("salt"), 1000); err == nil {
		t.Fatal("empty password must fail")
	}
	if _, err := crypto.DeriveKey([]byte("pw"), nil, 1000); err == nil {
		t.Fatal("empty salt must fail")
	}
	if _, err := crypto.DeriveKey([]byte("pw"), []byte("salt"), 0); err == nil {
		t.Fatal("zero iterations must fail")
	}
	if _, err := crypto.DeriveKey([]byte("pw"), []byte("salt"), -5); err == nil {
		t.Fatal("negative iterations must fail")
	}
}

func TestGenerateSalt(t *testing.T) {
	a, err := crypto.GenerateSalt(16)
	if err != nil {
		t.Fatal(err)
	}
	if len(a) != 16 {
		t.Fatalf("salt length = %d, want 16", len(a))
	}
	b, err := crypto.GenerateSalt(16)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(a, b) {
		t.Fatal("two generated salts must differ")
	}
	if _, err := crypto.GenerateSalt(0); err == nil {
		t.Fatal("zero-length salt must fail")
	}
}
