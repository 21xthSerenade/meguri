package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPathsForDir(t *testing.T) {
	p := PathsForDir("/data/meguri")
	if p.DBPath != filepath.Join("/data/meguri", "meguri.db") {
		t.Fatalf("DBPath = %q", p.DBPath)
	}
	if p.ConfigPath != filepath.Join("/data/meguri", "meguri.yaml") {
		t.Fatalf("ConfigPath = %q", p.ConfigPath)
	}
	if p.BackupsDir != filepath.Join("/data/meguri", "backups") {
		t.Fatalf("BackupsDir = %q", p.BackupsDir)
	}
	if p.LogsDir != filepath.Join("/data/meguri", "logs") {
		t.Fatalf("LogsDir = %q", p.LogsDir)
	}
}

func TestDefaultPathsAreAbsolute(t *testing.T) {
	p, err := DefaultPaths()
	if err != nil {
		t.Fatal(err)
	}
	if err := p.ValidatePaths(); err != nil {
		t.Fatalf("default paths invalid: %v", err)
	}
	if !filepath.IsAbs(p.DBPath) || !filepath.IsAbs(p.ConfigPath) {
		t.Fatalf("paths must be absolute: %+v", p)
	}
}

func TestPathsValidateRejectsBad(t *testing.T) {
	if err := (Paths{}).ValidatePaths(); err == nil {
		t.Fatal("empty paths must fail")
	}
	if err := PathsForDir("relative/dir").ValidatePaths(); err == nil {
		t.Fatal("relative data dir must fail")
	}
}

func TestPathsEnsureDirs(t *testing.T) {
	dir := t.TempDir()
	p := PathsForDir(filepath.Join(dir, "meguri"))
	if err := p.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{p.DataDir, p.BackupsDir, p.LogsDir} {
		if st, err := os.Stat(d); err != nil || !st.IsDir() {
			t.Fatalf("directory %s missing: %v", d, err)
		}
	}
}

func TestValidateListen(t *testing.T) {
	for _, ok := range []string{":8080", "127.0.0.1:8080", "localhost:8080"} {
		if err := ValidateListen(ok); err != nil {
			t.Fatalf("ValidateListen(%q) = %v, want nil", ok, err)
		}
	}
	for _, bad := range []string{"", "8080", ":abc", "example.invalid:8080", ": "} {
		if err := ValidateListen(bad); err == nil {
			t.Fatalf("ValidateListen(%q) = nil, want error", bad)
		}
	}
}

func TestValidateConfigRejectsInvalid(t *testing.T) {
	if err := ValidateConfig(nil); err == nil {
		t.Fatal("nil config must fail")
	}
	cfg := &Config{Version: 1, Listen: ":8080", Providers: []ProviderConfig{
		{Name: "openai", Type: TypeOpenAI, Kind: KindAPIKey, Keys: []string{"k"}, Models: []string{"gpt-4o"}},
	}}
	if err := ValidateConfig(cfg); err != nil {
		t.Fatalf("valid config rejected: %v", err)
	}
	bad := &Config{Version: 1, Listen: "not-an-address", Providers: []ProviderConfig{
		{Name: "openai", Type: TypeOpenAI, Kind: KindAPIKey, Keys: []string{"k"}, Models: []string{"gpt-4o"}},
	}}
	if err := ValidateConfig(bad); err == nil {
		t.Fatal("bad listen address must fail")
	}
	empty := &Config{Version: 1, Listen: ":8080"}
	if err := ValidateConfig(empty); err == nil {
		t.Fatal("config with no providers must fail")
	}
}
