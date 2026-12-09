// LoadOrCreateDeviceKey returns the 32-byte key that encrypts API keys
// and OAuth tokens at rest in SQLite (GOAL.md: keys encrypted at rest).
// The key lives in a single file with mode 0600 next to the database; it
// is generated once with crypto/rand and never logged, never printed,
// never stored in the database itself. If the file exists it must hold
// exactly 32 bytes, otherwise startup fails loudly instead of silently
// re-keying (which would make every stored credential undecryptable).
package crypto

import (
	"crypto/rand"
	"fmt"
	"os"
	"path/filepath"
)

// DeviceKeySize is the AES-256 key length in bytes.
const DeviceKeySize = 32

// LoadOrCreateDeviceKey reads the device key from path, creating it
// (parent dirs included, file mode 0600) when it does not exist yet.
func LoadOrCreateDeviceKey(path string) ([]byte, error) {
	if path == "" {
		return nil, fmt.Errorf("crypto: device key path is empty")
	}
	raw, err := os.ReadFile(path)
	if err == nil {
		if len(raw) != DeviceKeySize {
			return nil, fmt.Errorf("crypto: device key %s has %d bytes, want %d", path, len(raw), DeviceKeySize)
		}
		return raw, nil
	}
	if !os.IsNotExist(err) {
		return nil, fmt.Errorf("crypto: read device key: %w", err)
	}
	key := make([]byte, DeviceKeySize)
	if _, err := rand.Read(key); err != nil {
		return nil, fmt.Errorf("crypto: generate device key: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("crypto: create device key dir: %w", err)
	}
	if err := os.WriteFile(path, key, 0o600); err != nil {
		return nil, fmt.Errorf("crypto: write device key: %w", err)
	}
	return key, nil
}
