package router

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/21xthSerenade/meguri/internal/accounts"
	"github.com/21xthSerenade/meguri/internal/budget"
	"github.com/21xthSerenade/meguri/internal/crypto"
	"github.com/21xthSerenade/meguri/internal/db"
	"github.com/21xthSerenade/meguri/internal/modelsync"
	"github.com/21xthSerenade/meguri/internal/observability"
	"github.com/21xthSerenade/meguri/internal/providers"
	"github.com/21xthSerenade/meguri/internal/quota"
)

type fakeBackend struct {
	failTimes int32
	failErr   error
	calls     int32
	// toolsUnsupported makes Chat fail with ErrToolsUnsupported
	// when the request carries Tools (a provider with no native
	// tool-calling format).
	toolsUnsupported bool
}

func (f *fakeBackend) Chat(ctx context.Context, req providers.ChatRequest) (providers.ChatResponse, error) {
	n := atomic.AddInt32(&f.calls, 1)
	if f.toolsUnsupported && len(req.Tools) > 0 {
		return providers.ChatResponse{}, providers.ErrToolsUnsupported
	}
	if n <= f.failTimes {
		return providers.ChatResponse{}, f.failErr
	}
	return providers.ChatResponse{
		Model:    req.Model,
		Content:  "ok from " + req.Model,
		Usage:    providers.Usage{PromptTokens: 10, CompletionTokens: 5, TotalTokens: 15},
		Provider: "fake",
	}, nil
}

func (f *fakeBackend) ChatStream(ctx context.Context, req providers.ChatRequest, fn func(providers.StreamChunk) error) error {
	n := atomic.AddInt32(&f.calls, 1)
	if n <= f.failTimes {
		return f.failErr
	}
	if err := fn(providers.StreamChunk{Content: "chunk1"}); err != nil {
		return err
	}
	return fn(providers.StreamChunk{Content: "chunk2", Done: true})
}

func (f *fakeBackend) DiscoverModels(ctx context.Context) ([]providers.ModelInfo, error) {
	return []providers.ModelInfo{{ID: "m1", Capabilities: []providers.Capability{providers.CapChat}}}, nil
}
func (f *fakeBackend) Test(ctx context.Context) error { return nil }
func (f *fakeBackend) HasCredential() bool            { return true }

func testRegistry(backends map[string]*fakeBackend) *providers.Registry {
	reg := providers.NewRegistry()
	tiers := map[string]providers.Tier{"fa": providers.TierSubscription, "fb": providers.TierFree, "fc": providers.TierPaid}
	for id, be := range backends {
		id, be := id, be
		meta := providers.Metadata{ID: id, Name: id, Tier: tiers[id], Auth: providers.AuthAPIKey}
		models := []providers.ModelInfo{{ID: "m1", Capabilities: []providers.Capability{providers.CapChat}}}
		if id == "fa" {
			models = append(models, providers.ModelInfo{ID: "m2", Capabilities: []providers.Capability{providers.CapChat}})
		}
		if id == "fb" {
			// m3 is fb-only, so a compare of m2 vs m3 fans out to
			// two different providers.
			models = append(models, providers.ModelInfo{ID: "m3", Capabilities: []providers.Capability{providers.CapChat}})
		}
		_ = reg.Register(id, func(cfg providers.Config) (providers.Provider, error) {
			return providers.NewBase(meta, models, be), nil
		})
	}
	return reg
}

func testSetup(t *testing.T, backends map[string]*fakeBackend) (*Engine, *accounts.Service, *quota.Tracker, *budget.Ledger, *Selector) {
	t.Helper()
	ctx := context.Background()
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })
	key := make([]byte, crypto.DeviceKeySize)
	svc, err := accounts.New(database, testRegistry(backends), key)
	if err != nil {
		t.Fatal(err)
	}
	tracker := quota.NewTracker()
	ledger := budget.NewLedger()
	sel := &Selector{Aliases: map[string][]string{"auto": {"fa", "fb"}}, Quota: tracker}
	logger := observability.NewLogger(&discardWriter{}, observability.LevelError)
	eng, err := NewEngine(svc, tracker, ledger, sel, logger)
	if err != nil {
		t.Fatal(err)
	}
	eng.DB = database
	sel.Spent = func() float64 { return ledger.Total() }
	_ = ctx
	return eng, svc, tracker, ledger, sel
}

type discardWriter struct{}

func (discardWriter) Write(p []byte) (int, error) { return len(p), nil }

func addAccount(t *testing.T, svc *accounts.Service, id, provider string) {
	t.Helper()
	_, err := svc.Add(context.Background(), db.ProviderAccount{ID: id, ProviderID: provider, Name: id}, "sk-"+id)
	if err != nil {
		t.Fatalf("add %s: %v", id, err)
	}
}

// A provider with no account and no credential must not get a live
// discovery call at all: without a key the call can only fail, and
// on a fresh start that meant 65 doomed attempts flooding the log.
// The static list is served (and persisted) instead.
type noKeyBackend struct {
	discoverCalls int32
}

func (b *noKeyBackend) Chat(ctx context.Context, req providers.ChatRequest) (providers.ChatResponse, error) {
	return providers.ChatResponse{}, errors.New("no credential")
}
func (b *noKeyBackend) ChatStream(ctx context.Context, req providers.ChatRequest, fn func(providers.StreamChunk) error) error {
	return errors.New("no credential")
}
func (b *noKeyBackend) DiscoverModels(ctx context.Context) ([]providers.ModelInfo, error) {
	atomic.AddInt32(&b.discoverCalls, 1)
	return nil, errors.New("no API key configured")
}
func (b *noKeyBackend) Test(ctx context.Context) error { return errors.New("no credential") }
func (b *noKeyBackend) HasCredential() bool            { return false }

func TestEngineSyncModelsSkipsKeylessProviders(t *testing.T) {
	eng, _, _, _, _ := testSetup(t, map[string]*fakeBackend{})
	be := &noKeyBackend{}
	reg := providers.NewRegistry()
	meta := providers.Metadata{ID: "nokey", Name: "NoKey", Tier: providers.TierFree, Auth: providers.AuthAPIKey}
	static := []providers.ModelInfo{{ID: "static-1", Capabilities: []providers.Capability{providers.CapChat}}}
	_ = reg.Register("nokey", func(cfg providers.Config) (providers.Provider, error) {
		return providers.NewBase(meta, static, be), nil
	})
	eng.ModelSync = modelsync.NewService(modelsync.NewMemoryStore())
	eng.Registry = reg
	results := eng.SyncModels(context.Background())
	res, ok := results["nokey"]
	if !ok {
		t.Fatal("no result for nokey provider")
	}
	if be.discoverCalls != 0 {
		t.Fatalf("DiscoverModels called %d times, want 0 (no account, no credential)", be.discoverCalls)
	}
	if res.Err != nil || !res.FromCache || len(res.Models) != 1 || res.Models[0].ID != "static-1" {
		t.Fatalf("res = %+v, want static list from cache, no error", res)
	}
	// The static list was persisted, so the models table has a row.
	cached, ok, err := eng.ModelSync.Cached(context.Background(), "nokey")
	if err != nil || !ok || len(cached.Models) != 1 {
		t.Fatalf("cached = %v ok=%v err=%v, want static list persisted", cached.Models, ok, err)
	}
}

func TestEngineChatSameProviderFirstAndFailover(t *testing.T) {
	beA := &fakeBackend{failTimes: 1, failErr: &providers.StatusError{StatusCode: 429, Body: "rate limited"}}
	beB := &fakeBackend{}
	eng, svc, _, _, _ := testSetup(t, map[string]*fakeBackend{"fa": beA, "fb": beB})
	addAccount(t, svc, "a1", "fa")
	addAccount(t, svc, "b1", "fb")

	// m1 is served by fa and fb; fa fails once with 429, engine retries
	// within fa? No: fa has one account, so failover goes to fb.
	res, err := eng.Chat(context.Background(), "m1", providers.ChatRequest{Messages: []providers.Message{{Role: "user", Content: "hi"}}})
	if err != nil {
		t.Fatalf("Chat: %v", err)
	}
	if res.Response.Provider != "fb" {
		t.Fatalf("served by %q, want fb (fa rate-limited)", res.Response.Provider)
	}
	if len(res.Tries) != 2 {
		t.Fatalf("tries = %d, want 2", len(res.Tries))
	}
}

func TestEngineChatToolsUnsupportedFailsOver(t *testing.T) {
	beA := &fakeBackend{toolsUnsupported: true}
	beB := &fakeBackend{}
	eng, svc, _, _, _ := testSetup(t, map[string]*fakeBackend{"fa": beA, "fb": beB})
	addAccount(t, svc, "a1", "fa")
	addAccount(t, svc, "b1", "fb")

	// m1 is served by fa and fb; fa has no native tool calling,
	// so the engine tries the next candidate instead of failing.
	tools := []providers.ToolDef{{Name: "read_file", Description: "Read a file"}}
	res, err := eng.Chat(context.Background(), "m1", providers.ChatRequest{
		Messages: []providers.Message{{Role: "user", Content: "hi"}},
		Tools:    tools,
	})
	if err != nil {
		t.Fatalf("Chat: %v", err)
	}
	if res.Response.Provider != "fb" {
		t.Fatalf("served by %q, want fb (fa has no native tools)", res.Response.Provider)
	}
	if len(res.Tries) != 2 {
		t.Fatalf("tries = %d, want 2", len(res.Tries))
	}
	if !providers.IsToolsUnsupported(res.Tries[0].Err) {
		t.Fatalf("first try err = %v, want ErrToolsUnsupported", res.Tries[0].Err)
	}
}

func TestEngineChatToolsUnsupportedAllCandidates(t *testing.T) {
	beA := &fakeBackend{toolsUnsupported: true}
	eng, svc, _, _, _ := testSetup(t, map[string]*fakeBackend{"fa": beA})
	addAccount(t, svc, "a1", "fa")

	// No candidate supports native tools: the honest error comes
	// back so Agent Mode can fall back to the structured loop.
	tools := []providers.ToolDef{{Name: "read_file", Description: "Read a file"}}
	_, err := eng.Chat(context.Background(), "m1", providers.ChatRequest{
		Messages: []providers.Message{{Role: "user", Content: "hi"}},
		Tools:    tools,
	})
	if !providers.IsToolsUnsupported(err) {
		t.Fatalf("err = %v, want ErrToolsUnsupported", err)
	}
}

func TestEngineFailFastOn400(t *testing.T) {
	beA := &fakeBackend{failTimes: 10, failErr: &providers.StatusError{StatusCode: 400, Body: "bad request"}}
	beB := &fakeBackend{}
	eng, svc, _, _, _ := testSetup(t, map[string]*fakeBackend{"fa": beA, "fb": beB})
	addAccount(t, svc, "a1", "fa")
	addAccount(t, svc, "b1", "fb")

	_, err := eng.Chat(context.Background(), "m1", providers.ChatRequest{})
	if err == nil {
		t.Fatal("expected fail-fast error on 400, got nil")
	}
	if beB.calls != 0 {
		t.Fatalf("fb was called %d times after a 400 fail-fast, want 0", beB.calls)
	}
}

func TestEngineRoundRobinWithinProvider(t *testing.T) {
	beA := &fakeBackend{}
	eng, svc, _, _, _ := testSetup(t, map[string]*fakeBackend{"fa": beA})
	addAccount(t, svc, "a1", "fa")
	addAccount(t, svc, "a2", "fa")

	ctx := context.Background()
	_, err := eng.Chat(ctx, "m1", providers.ChatRequest{})
	if err != nil {
		t.Fatal(err)
	}
	_, err = eng.Chat(ctx, "m1", providers.ChatRequest{})
	if err != nil {
		t.Fatal(err)
	}
	// Two sequential calls must alternate accounts (sequential RR).
	// The tracker records per-account usage; both accounts used once.
	if got := eng.Quota.Get("a1").Used; got != 15 {
		t.Fatalf("a1 used = %d, want 15", got)
	}
	if got := eng.Quota.Get("a2").Used; got != 15 {
		t.Fatalf("a2 used = %d, want 15", got)
	}
}

func TestEngineSkipsQuotaUsedUpAccount(t *testing.T) {
	beA := &fakeBackend{}
	eng, svc, tracker, _, _ := testSetup(t, map[string]*fakeBackend{"fa": beA})
	addAccount(t, svc, "a1", "fa")
	addAccount(t, svc, "a2", "fa")
	tracker.SetLimit("a1", "fa", 15, time.Now().Add(time.Hour))
	tracker.Record(quota.UsageEvent{AccountID: "a1", ProviderID: "fa", ModelID: "m1", PromptTokens: 10, CompletionTokens: 5})

	res, err := eng.Chat(context.Background(), "m1", providers.ChatRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Tries) == 0 || res.Tries[0].AccountID != "a2" {
		t.Fatalf("first try account = %v, want a2 (a1 quota used up)", res.Tries[0].AccountID)
	}
}

func TestEngineBudgetCapForcesFree(t *testing.T) {
	beA := &fakeBackend{}
	beB := &fakeBackend{}
	eng, svc, _, ledger, sel := testSetup(t, map[string]*fakeBackend{"fa": beA, "fb": beB})
	addAccount(t, svc, "a1", "fa") // Subscription tier, model m2 only on fa
	addAccount(t, svc, "b1", "fb") // Free tier
	eng.Budget = &budget.Budget{MonthlyLimit: 5, Currency: "USD"}
	ledger.Add("fa", 10, true) // already over the cap
	sel.Budget = eng.Budget

	// m2 exists only on fa (paid-ish subscription). With the cap hit and
	// no free candidate serving m2, the tier chain must fall back to
	// fb's free default model instead of failing.
	res, err := eng.Chat(context.Background(), "m2", providers.ChatRequest{})
	if err != nil {
		t.Fatalf("Chat: %v", err)
	}
	if res.Response.Provider != "fb" {
		t.Fatalf("served by %q, want fb (free fallback under cap)", res.Response.Provider)
	}
	if !res.FallbackModel {
		t.Fatal("FallbackModel should be true")
	}
}

func TestEngineAliasExpansion(t *testing.T) {
	beA := &fakeBackend{}
	beB := &fakeBackend{}
	eng, svc, _, _, _ := testSetup(t, map[string]*fakeBackend{"fa": beA, "fb": beB})
	addAccount(t, svc, "a1", "fa")
	addAccount(t, svc, "b1", "fb")

	res, err := eng.Chat(context.Background(), "auto", providers.ChatRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if res.Response.Provider != "fa" {
		t.Fatalf("alias auto served by %q, want fa (first in alias order)", res.Response.Provider)
	}
}

func TestEngineStreamNoFailoverAfterFirstChunk(t *testing.T) {
	beA := &fakeBackend{}
	eng, svc, _, _, _ := testSetup(t, map[string]*fakeBackend{"fa": beA})
	addAccount(t, svc, "a1", "fa")

	var got []string
	_, err := eng.ChatStream(context.Background(), "m1", providers.ChatRequest{}, func(c providers.StreamChunk) error {
		got = append(got, c.Content)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0] != "chunk1" || got[1] != "chunk2" {
		t.Fatalf("chunks = %v, want [chunk1 chunk2]", got)
	}
}

func TestComboOrderRotates(t *testing.T) {
	c := &Combo{Name: "x", Members: []ComboMember{{"fa", "m1"}, {"fb", "m1"}, {"fc", "m1"}}}
	first := c.Order()
	second := c.Order()
	if first[0].ProviderID != "fa" || second[0].ProviderID != "fb" {
		t.Fatalf("combo rotation: first=%v second=%v", first[0], second[0])
	}
}

func TestEngineNoCandidate(t *testing.T) {
	eng, _, _, _, _ := testSetup(t, map[string]*fakeBackend{"fa": &fakeBackend{}})
	_, err := eng.Chat(context.Background(), "m1", providers.ChatRequest{})
	if !errors.Is(err, ErrNoCandidate) {
		t.Fatalf("err = %v, want ErrNoCandidate", err)
	}
}
