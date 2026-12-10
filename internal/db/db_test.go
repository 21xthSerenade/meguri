package db_test

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/21xthSerenade/meguri/internal/db"
)

func TestMigrationsRunAndAreIdempotent(t *testing.T) {
	d, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()

	v, err := d.SchemaVersion(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if v != 15 {
		t.Fatalf("schema version = %d, want 15", v)
	}
	// Re-running migrations must be a no-op and must not lose data.
	if err := d.Migrate(context.Background()); err != nil {
		t.Fatalf("second Migrate: %v", err)
	}
	if err := d.CreateProvider(context.Background(), db.Provider{ID: "openai", Name: "OpenAI", Tier: "paid", AuthKind: "api_key", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	if err := d.Migrate(context.Background()); err != nil {
		t.Fatalf("third Migrate: %v", err)
	}
	got, err := d.GetProvider(context.Background(), "openai")
	if err != nil {
		t.Fatal(err)
	}
	if got.Name != "OpenAI" {
		t.Fatalf("provider lost across re-migration: %+v", got)
	}
	v2, err := d.SchemaVersion(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if v2 != 15 {
		t.Fatalf("schema version after re-run = %d, want 15", v2)
	}
}

func TestOpenCreatesFileAndDirs(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", "meguri.db")
	d, err := db.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("db file missing: %v", err)
	}
	if err := d.Ping(context.Background()); err != nil {
		t.Fatal(err)
	}
	// Reopen: data survives.
	if err := d.CreateProvider(context.Background(), db.Provider{ID: "groq", Name: "Groq", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	if err := d.Close(); err != nil {
		t.Fatal(err)
	}
	d2, err := db.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer d2.Close()
	if _, err := d2.GetProvider(context.Background(), "groq"); err != nil {
		t.Fatalf("provider lost across reopen: %v", err)
	}
}

func TestOpenRejectsEmptyPath(t *testing.T) {
	if _, err := db.Open(""); err == nil {
		t.Fatal("empty path must fail")
	}
}

func TestProviderCRUD(t *testing.T) {
	ctx := context.Background()
	d, _ := db.OpenMemory()
	defer d.Close()

	if err := d.CreateProvider(ctx, db.Provider{ID: "openai", Name: "OpenAI", Tier: "paid", AuthKind: "api_key", BaseURL: "https://api.openai.com/v1", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	// Duplicate id must fail.
	if err := d.CreateProvider(ctx, db.Provider{ID: "openai", Name: "Dup"}); err == nil {
		t.Fatal("duplicate provider id must fail")
	}
	got, err := d.GetProvider(ctx, "openai")
	if err != nil {
		t.Fatal(err)
	}
	if got.BaseURL != "https://api.openai.com/v1" || !got.Enabled {
		t.Fatalf("unexpected provider: %+v", got)
	}
	if _, err := d.GetProvider(ctx, "missing"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("missing provider: got %v, want ErrNoRows", err)
	}
	got.Name = "OpenAI Inc"
	if err := d.UpdateProvider(ctx, got); err != nil {
		t.Fatal(err)
	}
	if got, err := d.GetProvider(ctx, "openai"); err != nil || got.Name != "OpenAI Inc" {
		t.Fatalf("update not visible: %+v %v", got, err)
	}
	if err := d.UpdateProvider(ctx, db.Provider{ID: "missing", Name: "x"}); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("update missing: got %v, want ErrNoRows", err)
	}
	list, err := d.ListProviders(ctx)
	if err != nil || len(list) != 1 {
		t.Fatalf("list = %d, err %v", len(list), err)
	}
	if err := d.DeleteProvider(ctx, "openai"); err != nil {
		t.Fatal(err)
	}
	if err := d.DeleteProvider(ctx, "openai"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("delete missing: got %v, want ErrNoRows", err)
	}
}

func TestAccountAndOAuthToken(t *testing.T) {
	ctx := context.Background()
	d, _ := db.OpenMemory()
	defer d.Close()

	if err := d.CreateProvider(ctx, db.Provider{ID: "gemini", Name: "Gemini", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	// Account for an unknown provider must fail (foreign keys on).
	if err := d.CreateAccount(ctx, db.ProviderAccount{ID: "a1", ProviderID: "nope"}); err == nil {
		t.Fatal("account with unknown provider must fail")
	}
	acct := db.ProviderAccount{ID: "a1", ProviderID: "gemini", Name: "Arief", Email: "a@example.com", AuthKind: "oauth", Enabled: true, RoundRobinOrder: 2}
	if err := d.CreateAccount(ctx, acct); err != nil {
		t.Fatal(err)
	}
	got, err := d.GetAccount(ctx, "a1")
	if err != nil {
		t.Fatal(err)
	}
	if got.Email != "a@example.com" || got.RoundRobinOrder != 2 {
		t.Fatalf("unexpected account: %+v", got)
	}
	// OAuth token round trip (bytes are opaque here; crypto lives in internal/crypto).
	tok := db.OAuthToken{AccountID: "a1", ProviderID: "gemini", AccessTokenEncrypted: []byte{1, 2, 3}, RefreshTokenEncrypted: []byte{4, 5}, TokenType: "Bearer", Scope: "openid", ExpiresAt: time.Now().Add(time.Hour)}
	if err := d.UpsertOAuthToken(ctx, tok); err != nil {
		t.Fatal(err)
	}
	tok2, err := d.GetOAuthToken(ctx, "a1")
	if err != nil {
		t.Fatal(err)
	}
	if string(tok2.AccessTokenEncrypted) != string([]byte{1, 2, 3}) {
		t.Fatalf("token bytes changed: %v", tok2.AccessTokenEncrypted)
	}
	// Upsert replaces.
	tok.AccessTokenEncrypted = []byte{9}
	if err := d.UpsertOAuthToken(ctx, tok); err != nil {
		t.Fatal(err)
	}
	tok2, _ = d.GetOAuthToken(ctx, "a1")
	if string(tok2.AccessTokenEncrypted) != string([]byte{9}) {
		t.Fatal("upsert did not replace the token")
	}
	if err := d.DeleteOAuthToken(ctx, "a1"); err != nil {
		t.Fatal(err)
	}
	if _, err := d.GetOAuthToken(ctx, "a1"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("deleted token still readable: %v", err)
	}
	// Deleting the provider while an account exists must fail.
	if err := d.DeleteProvider(ctx, "gemini"); err == nil {
		t.Fatal("deleting a provider with accounts must fail")
	}
	if err := d.DeleteAccount(ctx, "a1"); err != nil {
		t.Fatal(err)
	}
	if err := d.DeleteProvider(ctx, "gemini"); err != nil {
		t.Fatal(err)
	}
}

func TestModelUpsertAndList(t *testing.T) {
	ctx := context.Background()
	d, _ := db.OpenMemory()
	defer d.Close()
	_ = d.CreateProvider(ctx, db.Provider{ID: "openai", Name: "OpenAI", Enabled: true})

	m := db.Model{ID: "m1", ProviderID: "openai", Name: "gpt-4o", ContextSize: 128000, Capabilities: []string{"chat", "image"}}
	if err := d.UpsertModel(ctx, m); err != nil {
		t.Fatal(err)
	}
	// Same provider+name with a new id updates in place.
	m.ID = "m2"
	m.ContextSize = 200000
	if err := d.UpsertModel(ctx, m); err != nil {
		t.Fatal(err)
	}
	list, err := d.ListModels(ctx, "openai", false)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].ContextSize != 200000 {
		t.Fatalf("upsert should update, not duplicate: %+v", list)
	}
	if len(list[0].Capabilities) != 2 || list[0].Capabilities[0] != "chat" {
		t.Fatalf("capabilities lost: %v", list[0].Capabilities)
	}
	// Deprecated models are hidden by default.
	dep := db.Model{ID: "m3", ProviderID: "openai", Name: "gpt-3.5", Deprecated: true}
	if err := d.UpsertModel(ctx, dep); err != nil {
		t.Fatal(err)
	}
	list, _ = d.ListModels(ctx, "openai", false)
	if len(list) != 1 {
		t.Fatalf("deprecated model leaked: %d", len(list))
	}
	list, _ = d.ListModels(ctx, "openai", true)
	if len(list) != 2 {
		t.Fatalf("includeDeprecated should show 2, got %d", len(list))
	}
}

func TestPricingAndFX(t *testing.T) {
	ctx := context.Background()
	d, _ := db.OpenMemory()
	defer d.Close()
	_ = d.CreateProvider(ctx, db.Provider{ID: "openai", Name: "OpenAI", Enabled: true})
	_ = d.UpsertModel(ctx, db.Model{ID: "m1", ProviderID: "openai", Name: "gpt-4o"})

	if err := d.UpsertPricing(ctx, db.ModelPricing{ModelID: "m1", InputPer1M: 2.5, OutputPer1M: 10, Currency: "USD", Source: "https://openai.com/api/pricing/"}); err != nil {
		t.Fatal(err)
	}
	p, err := d.GetPricing(ctx, "m1")
	if err != nil {
		t.Fatal(err)
	}
	if p.InputPer1M != 2.5 || p.OutputPer1M != 10 || p.Source != "https://openai.com/api/pricing/" {
		t.Fatalf("unexpected pricing: %+v", p)
	}
	if err := d.UpsertPricing(ctx, db.ModelPricing{ModelID: "m1", InputPer1M: -1, OutputPer1M: 0}); err == nil {
		t.Fatal("negative price must fail")
	}
	if err := d.UpsertFXRate(ctx, db.FXRate{Pair: "USD_IDR", Rate: 15850}); err != nil {
		t.Fatal(err)
	}
	r, err := d.GetFXRate(ctx, "USD_IDR")
	if err != nil || r.Rate != 15850 {
		t.Fatalf("fx rate: %+v %v", r, err)
	}
	if err := d.UpsertFXRate(ctx, db.FXRate{Pair: "USD_IDR", Rate: 0}); err == nil {
		t.Fatal("zero fx rate must fail")
	}
	if _, err := d.GetFXRate(ctx, "USD_EUR"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("missing fx rate: %v", err)
	}
}

func TestUsageAndQuota(t *testing.T) {
	ctx := context.Background()
	d, _ := db.OpenMemory()
	defer d.Close()

	id, err := d.RecordUsage(ctx, db.UsageEvent{AccountID: "a1", ProviderID: "openai", Model: "gpt-4o", PromptTokens: 100, CompletionTokens: 50, LatencyMs: 120, Success: true})
	if err != nil {
		t.Fatal(err)
	}
	if id <= 0 {
		t.Fatalf("usage id = %d", id)
	}
	if _, err := d.RecordUsage(ctx, db.UsageEvent{ProviderID: "", Model: "gpt-4o"}); err == nil {
		t.Fatal("usage without provider must fail")
	}
	events, err := d.UsageSince(ctx, "a1", time.Now().Add(-time.Hour))
	if err != nil || len(events) != 1 {
		t.Fatalf("usage since: %d events, err %v", len(events), err)
	}
	if events[0].TotalTokens != 150 {
		t.Fatalf("total tokens = %d, want 150 (prompt+completion)", events[0].TotalTokens)
	}
	if err := d.UpsertQuotaSnapshot(ctx, db.QuotaSnapshot{AccountID: "a1", UsedTokens: 150, LimitTokens: 1000, Percent: 15, ResetsAt: time.Now().Add(24 * time.Hour)}); err != nil {
		t.Fatal(err)
	}
	s, err := d.GetQuotaSnapshot(ctx, "a1")
	if err != nil || s.Percent != 15 || s.LimitTokens != 1000 {
		t.Fatalf("quota snapshot: %+v %v", s, err)
	}
	if err := d.UpsertQuotaSnapshot(ctx, db.QuotaSnapshot{AccountID: "a1", UsedTokens: -1}); err == nil {
		t.Fatal("negative quota must fail")
	}
}

func TestBudgetCRUD(t *testing.T) {
	ctx := context.Background()
	d, _ := db.OpenMemory()
	defer d.Close()

	if err := d.CreateBudget(ctx, db.Budget{ID: "b1", Name: "Monthly", Scope: "monthly", Amount: 100, Currency: "USD"}); err != nil {
		t.Fatal(err)
	}
	if err := d.CreateBudget(ctx, db.Budget{ID: "b2", Amount: 0}); err == nil {
		t.Fatal("zero budget must fail")
	}
	b, err := d.GetBudget(ctx, "b1")
	if err != nil || b.Amount != 100 {
		t.Fatalf("budget: %+v %v", b, err)
	}
	b.Amount = 150
	if err := d.UpdateBudget(ctx, b); err != nil {
		t.Fatal(err)
	}
	list, err := d.ListBudgets(ctx)
	if err != nil || len(list) != 1 || list[0].Amount != 150 {
		t.Fatalf("list budgets: %+v %v", list, err)
	}
	if err := d.DeleteBudget(ctx, "b1"); err != nil {
		t.Fatal(err)
	}
	if _, err := d.GetBudget(ctx, "b1"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("deleted budget readable: %v", err)
	}
}

func TestSettingsAndLocalUsers(t *testing.T) {
	ctx := context.Background()
	d, _ := db.OpenMemory()
	defer d.Close()

	if _, found, err := d.GetSetting(ctx, "theme"); err != nil || found {
		t.Fatalf("missing setting: found=%v err=%v", found, err)
	}
	if err := d.SetSetting(ctx, "theme", "sakura"); err != nil {
		t.Fatal(err)
	}
	v, found, err := d.GetSetting(ctx, "theme")
	if err != nil || !found || v != "sakura" {
		t.Fatalf("setting: %q found=%v err=%v", v, found, err)
	}
	if err := d.SetSetting(ctx, "theme", "yozakura"); err != nil {
		t.Fatal(err)
	}
	v, _, _ = d.GetSetting(ctx, "theme")
	if v != "yozakura" {
		t.Fatalf("setting upsert failed: %q", v)
	}
	if err := d.DeleteSetting(ctx, "theme"); err != nil {
		t.Fatal(err)
	}
	if _, found, _ := d.GetSetting(ctx, "theme"); found {
		t.Fatal("deleted setting still found")
	}

	u := db.LocalUser{ID: "u1", Name: "Arief", Email: "a@example.com", PasswordHash: "argon2:hash", SeedPhraseEncrypted: []byte{7, 8}}
	if err := d.CreateLocalUser(ctx, u); err != nil {
		t.Fatal(err)
	}
	if err := d.CreateLocalUser(ctx, db.LocalUser{ID: "u2", Email: "a@example.com", PasswordHash: "x"}); err == nil {
		t.Fatal("duplicate email must fail")
	}
	got, err := d.GetLocalUserByEmail(ctx, "a@example.com")
	if err != nil || got.Name != "Arief" {
		t.Fatalf("local user: %+v %v", got, err)
	}
	if err := d.UpdateLocalUserPassword(ctx, "u1", "argon2:newhash", []byte{9}); err != nil {
		t.Fatal(err)
	}
	got, _ = d.GetLocalUser(ctx, "u1")
	if got.PasswordHash != "argon2:newhash" {
		t.Fatalf("password hash not updated: %q", got.PasswordHash)
	}
	if err := d.DeleteLocalUser(ctx, "u1"); err != nil {
		t.Fatal(err)
	}
	if _, err := d.GetLocalUser(ctx, "u1"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("deleted user readable: %v", err)
	}
}
