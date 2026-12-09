package crypto

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadOrCreateDeviceKey(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "sub", "device.key")

	k1, err := LoadOrCreateDeviceKey(path)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if len(k1) != DeviceKeySize {
		t.Fatalf("key size = %d, want %d", len(k1), DeviceKeySize)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("key file mode = %o, want 0600", info.Mode().Perm())
	}

	// Second load returns the same key.
	k2, err := LoadOrCreateDeviceKey(path)
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	if string(k1) != string(k2) {
		t.Fatal("reloaded key differs from created key")
	}

	// A wrong-size file fails instead of silently re-keying.
	bad := filepath.Join(dir, "bad.key")
	if err := os.WriteFile(bad, []byte("short"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadOrCreateDeviceKey(bad); err == nil {
		t.Fatal("expected error for wrong-size key file, got nil")
	}
	if _, err := LoadOrCreateDeviceKey(""); err == nil {
		t.Fatal("expected error for empty path, got nil")
	}
}
