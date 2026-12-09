package accounts

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/21xthSerenade/meguri/internal/crypto"
	"github.com/21xthSerenade/meguri/internal/db"
	"github.com/21xthSerenade/meguri/internal/providers"
)

type fakeBackend struct{ hasKey bool }

func (f *fakeBackend) Chat(ctx context.Context, req providers.ChatRequest) (providers.ChatResponse, error) {
	return providers.ChatResponse{Model: req.Model, Content: "hi"}, nil
}
func (f *fakeBackend) ChatStream(ctx context.Context, req providers.ChatRequest, fn func(providers.StreamChunk) error) error {
	return fn(providers.StreamChunk{Content: "hi", Done: true})
}
func (f *fakeBackend) DiscoverModels(ctx context.Context) ([]providers.ModelInfo, error) {
	return []providers.ModelInfo{{ID: "fake-1"}}, nil
}
func (f *fakeBackend) Test(ctx context.Context) error { return nil }
func (f *fakeBackend) HasCredential() bool            { return f.hasKey }

func testRegistry(t *testing.T) *providers.Registry {
	t.Helper()
	reg := providers.NewRegistry()
	err := reg.Register("fake", func(cfg providers.Config) (providers.Provider, error) {
		meta := providers.Metadata{ID: "fake", Name: "Fake", Tier: providers.TierFree, Auth: providers.AuthAPIKey}
		return providers.NewBase(meta, []providers.ModelInfo{{ID: "fake-1"}}, &fakeBackend{hasKey: cfg.APIKey != ""}), nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return reg
}

func TestServiceAddLoadAndModelSwitch(t *testing.T) {
	ctx := context.Background()
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	key := make([]byte, crypto.DeviceKeySize)
	for i := range key {
		key[i] = byte(i)
	}
	svc, err := New(database, testRegistry(t), key)
	if err != nil {
		t.Fatal(err)
	}

	acct, err := svc.Add(ctx, db.ProviderAccount{ID: "a1", ProviderID: "fake", Name: "Test", Email: "t@example.com"}, "sk-test-key")
	if err != nil {
		t.Fatalf("Add: %v", err)
	}
	if acct.Provider == nil {
		t.Fatal("provider instance is nil after Add")
	}
	if acct.Provider.Health() != providers.HealthNotConnected {
		t.Fatalf("health = %v, want Not connected (no call made yet)", acct.Provider.Health())
	}
	// The stored key must be encrypted, never plaintext.
	row, err := database.GetAccount(ctx, "a1")
	if err != nil {
		t.Fatal(err)
	}
	if string(row.APIKeyEncrypted) == "sk-test-key" {
		t.Fatal("api key stored in plaintext")
	}

	// Reload from scratch: provider rebuilds from the encrypted key.
	svc2, err := New(database, testRegistry(t), key)
	if err != nil {
		t.Fatal(err)
	}
	if err := svc2.Load(ctx); err != nil {
		t.Fatalf("Load: %v", err)
	}
	reloaded := svc2.Get("a1")
	if reloaded == nil || reloaded.Provider == nil {
		t.Fatal("reloaded account or provider is nil")
	}
	if reloaded.Provider.Health() != providers.HealthNotConnected {
		t.Fatalf("reloaded health = %v", reloaded.Provider.Health())
	}

	// Per-model switch persists across reload.
	if err := svc2.SetModelEnabled(ctx, "a1", "fake-1", false); err != nil {
		t.Fatalf("SetModelEnabled: %v", err)
	}
	if svc2.Get("a1").ModelEnabled("fake-1") {
		t.Fatal("model should be disabled")
	}
	svc3, _ := New(database, testRegistry(t), key)
	if err := svc3.Load(ctx); err != nil {
		t.Fatal(err)
	}
	if svc3.Get("a1").ModelEnabled("fake-1") {
		t.Fatal("disabled model did not persist across reload")
	}
	if err := svc3.SetModelEnabled(ctx, "a1", "fake-1", true); err != nil {
		t.Fatal(err)
	}
	if !svc3.Get("a1").ModelEnabled("fake-1") {
		t.Fatal("model should be enabled again")
	}

	// Disabled accounts never serve.
	if err := svc3.SetEnabled(ctx, "a1", false); err != nil {
		t.Fatal(err)
	}
	if len(svc3.Enabled()) != 0 {
		t.Fatal("disabled account still in Enabled()")
	}

	// OAuth account: token stored encrypted, TokenFn returns it.
	oauth, err := svc3.AddOAuth(ctx, db.ProviderAccount{ID: "a2", ProviderID: "fake", Name: "OAuth"}, "access-123", "refresh-456", time.Now().Add(time.Hour))
	if err != nil {
		t.Fatalf("AddOAuth: %v", err)
	}
	if oauth.Provider == nil {
		t.Fatal("oauth provider is nil")
	}
	tok, err := database.GetOAuthToken(ctx, "a2")
	if err != nil {
		t.Fatal(err)
	}
	if string(tok.AccessTokenEncrypted) == "access-123" {
		t.Fatal("oauth token stored in plaintext")
	}

	if err := svc3.Remove(ctx, "a1"); err != nil {
		t.Fatal(err)
	}
	if svc3.Get("a1") != nil {
		t.Fatal("removed account still present")
	}
}

func TestServiceRejectsBadKey(t *testing.T) {
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	if _, err := New(database, testRegistry(t), []byte("short")); err == nil {
		t.Fatal("expected error for short device key, got nil")
	}
}

func TestServiceCustomEndpointWiring(t *testing.T) {
	ctx := context.Background()
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	key := make([]byte, crypto.DeviceKeySize)

	// Provider that requires an endpoint (like the real custom provider).
	reg := providers.NewRegistry()
	err = reg.Register("ep", func(cfg providers.Config) (providers.Provider, error) {
		if cfg.BaseURL == "" {
			return nil, errors.New("endpoint is required")
		}
		meta := providers.Metadata{ID: "ep", Name: "EP", Tier: providers.TierFree, Auth: providers.AuthAPIKey}
		return providers.NewBase(meta, []providers.ModelInfo{{ID: "ep-1"}}, &fakeBackend{hasKey: true}), nil
	})
	if err != nil {
		t.Fatal(err)
	}
	svc, err := New(database, reg, key)
	if err != nil {
		t.Fatal(err)
	}
	// Without an endpoint the account cannot build (kept, with BuildErr).
	acct, err := svc.Add(ctx, db.ProviderAccount{ID: "e1", ProviderID: "ep", Name: "EP"}, "sk-x")
	if err != nil {
		t.Fatalf("Add: %v", err)
	}
	if acct.Provider != nil || acct.BuildErr == nil {
		t.Fatal("expected unbuilt account with BuildErr and no endpoint")
	}
	// After storing the endpoint, a reload builds it.
	if err := svc.SetProviderEndpoint(ctx, "ep", "http://127.0.0.1:11434/v1"); err != nil {
		t.Fatalf("SetProviderEndpoint: %v", err)
	}
	if err := svc.Load(ctx); err != nil {
		t.Fatal(err)
	}
	reloaded := svc.Get("e1")
	if reloaded == nil || reloaded.Provider == nil || reloaded.BuildErr != nil {
		t.Fatalf("reloaded = %+v", reloaded)
	}
}
