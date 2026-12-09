package app_test

import (
	"bytes"
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/21xthSerenade/meguri/internal/app"
	"github.com/21xthSerenade/meguri/internal/config"
)

func testConfig() *config.Config {
	return &config.Config{
		Version: 1,
		Listen:  ":8080",
		Providers: []config.ProviderConfig{
			{Name: "openai", Type: config.TypeOpenAI, Kind: config.KindAPIKey, Keys: []string{"k"}, Models: []string{"gpt-4o"}},
		},
	}
}

func TestVersion(t *testing.T) {
	if app.Version != "v0.3.0-dev" {
		t.Fatalf("Version = %q, want v0.3.0-dev", app.Version)
	}
	if app.PrevVersion != "v0.2.1" {
		t.Fatalf("PrevVersion = %q, want v0.2.1", app.PrevVersion)
	}
}

func TestNewStartShutdownMemory(t *testing.T) {
	var buf bytes.Buffer
	paths := config.PathsForDir(t.TempDir())
	a, err := app.New(app.Options{Config: testConfig(), Paths: paths, DBPath: ":memory:", LoggerOut: &buf})
	if err != nil {
		t.Fatal(err)
	}
	if a.DB == nil || a.Logger == nil || a.Metrics == nil {
		t.Fatal("App fields must not be nil")
	}
	if err := a.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if !bytes.Contains(buf.Bytes(), []byte("v0.3.0-dev")) {
		t.Fatalf("startup log must mention the version: %s", buf.String())
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := a.Shutdown(ctx); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}
	if !a.Closed() {
		t.Fatal("Closed must be true after Shutdown")
	}
	// Second shutdown is a no-op.
	if err := a.Shutdown(ctx); err != nil {
		t.Fatalf("second Shutdown: %v", err)
	}
	// The DB is closed: ping must fail.
	if err := a.DB.Ping(context.Background()); err == nil {
		t.Fatal("ping after shutdown must fail")
	}
}

func TestNewFileDB(t *testing.T) {
	dir := t.TempDir()
	paths := config.PathsForDir(filepath.Join(dir, "meguri"))
	a, err := app.New(app.Options{Config: testConfig(), Paths: paths, LoggerOut: &bytes.Buffer{}})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = a.Shutdown(ctx)
	}()
	if err := a.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	v, err := a.DB.SchemaVersion(context.Background())
	if err != nil || v != 5 {
		t.Fatalf("schema version = %d, err %v", v, err)
	}
}

func TestNewRejectsInvalidConfig(t *testing.T) {
	paths := config.PathsForDir(t.TempDir())
	bad := testConfig()
	bad.Listen = "not-an-address"
	if _, err := app.New(app.Options{Config: bad, Paths: paths, DBPath: ":memory:"}); err == nil {
		t.Fatal("invalid config must fail startup")
	}
	if _, err := app.New(app.Options{Config: nil, Paths: paths, DBPath: ":memory:"}); err == nil {
		t.Fatal("nil config must fail startup")
	}
	if _, err := app.New(app.Options{Config: testConfig(), Paths: config.Paths{}, DBPath: ":memory:"}); err == nil {
		t.Fatal("empty paths must fail startup")
	}
}
