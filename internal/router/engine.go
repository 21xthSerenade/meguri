package router

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"sync"
	"time"

	"github.com/21xthSerenade/meguri/internal/accounts"
	"github.com/21xthSerenade/meguri/internal/budget"
	"github.com/21xthSerenade/meguri/internal/db"
	"github.com/21xthSerenade/meguri/internal/modelsync"
	"github.com/21xthSerenade/meguri/internal/observability"
	"github.com/21xthSerenade/meguri/internal/pricing"
	"github.com/21xthSerenade/meguri/internal/pricing/fx"
	"github.com/21xthSerenade/meguri/internal/providers"
	"github.com/21xthSerenade/meguri/internal/quota"
)

// ErrNoCandidate is returned when nothing can serve a request: no
// enabled accounts, all quotas used up, or the budget cap is hit with
// no free model available.
var ErrNoCandidate = errors.New("router: no account can serve this request")

// Try is one attempt against one (account, model) candidate.
type Try struct {
	ProviderID string
	AccountID  string
	Model      string
	Latency    time.Duration
	Usage      providers.Usage
	Err        error
}

// Result is a finished chat: the upstream response, every try made, and
// the in-chat quota warning (empty below 80% usage).
type Result struct {
	Response providers.ChatResponse
	Tries    []Try
	// Warning is the in-chat quota label, e.g. at 80%/90% usage of the
	// serving account (GOAL.md: warning label above the AI reply).
	Warning string
	// FallbackModel is true when the reply came from a different model
	// than requested (tier-chain fallback).
	FallbackModel bool
}

// Engine is the v0.3.0 router: it resolves a model to candidates via
// the Selector, tries them in order with failover, and records every
// outcome from real upstream usage.
type Engine struct {
	Accounts  *accounts.Service
	Quota     *quota.Tracker
	Ledger    *budget.Ledger
	Budget    *budget.Budget // monthly cap, nil = no cap
	Pricing   *pricing.Service
	ModelSync *modelsync.Service
	FX        *fx.Service
	Selector  *Selector
	Logger    *observability.Logger
	Metrics   *observability.Metrics
	DB        *db.DB // usage_events persistence; nil disables it
	// Registry is the provider registry, used by AllModels and by
	// SyncModels for providers with no account yet (B07/B15). Nil
	// means "accounts only" (the old behaviour).
	Registry *providers.Registry
}

// NewEngine builds an Engine. accounts, quota, ledger, selector and
// logger are required; pricing/modelsync/fx/db are optional (nil means
// that recording step is skipped, never faked).
func NewEngine(accts *accounts.Service, q *quota.Tracker, ledger *budget.Ledger, sel *Selector, logger *observability.Logger) (*Engine, error) {
	if accts == nil {
		return nil, errors.New("router: accounts service is required")
	}
	if q == nil {
		return nil, errors.New("router: quota tracker is required")
	}
	if ledger == nil {
		return nil, errors.New("router: budget ledger is required")
	}
	if sel == nil {
		return nil, errors.New("router: selector is required")
	}
	if logger == nil {
		return nil, errors.New("router: logger is required")
	}
	return &Engine{
		Accounts: accts,
		Quota:    q,
		Ledger:   ledger,
		Selector: sel,
		Logger:   logger,
		Metrics:  observability.NewMetrics(),
	}, nil
}

// CompareTimeout is the shared deadline for a whole comparison:
// every model column shares this budget, so one slow model cannot
// stretch the request past it.
const CompareTimeout = 120 * time.Second

// CompareResult is one model's column in a comparison. Error is set
// when this model failed; it never fails the whole comparison.
type CompareResult struct {
	Model     string
	Provider  string
	AccountID string
	Content   string
	Usage     providers.Usage
	LatencyMs int64
	Error     string
}

// Compare fans one prompt out to several models concurrently (one
// goroutine per model, shared timeout) and returns one result per
// model, in request order. Each model goes through the normal engine
// with exact resolution only (no alias, no tier-chain fallback): a
// column is never silently answered by another model. A model with
// no candidate, or whose candidates all fail, reports its error in
// its own column.
func (e *Engine) Compare(ctx context.Context, models []string, req providers.ChatRequest) []CompareResult {
	ctx, cancel := context.WithTimeout(ctx, CompareTimeout)
	defer cancel()
	out := make([]CompareResult, len(models))
	var wg sync.WaitGroup
	for i, model := range models {
		wg.Add(1)
		go func(i int, model string) {
			defer wg.Done()
			start := time.Now()
			res := CompareResult{Model: model}
			candidates := e.Selector.ResolveExact(model, e.Accounts.Enabled())
			if len(candidates) == 0 {
				res.Error = ErrNoCandidate.Error()
				res.LatencyMs = time.Since(start).Milliseconds()
				out[i] = res
				return
			}
			callReq := req
			callReq.Model = model
			callReq.Stream = false
			r, err := e.run(ctx, candidates, callReq, nil)
			res.LatencyMs = time.Since(start).Milliseconds()
			if err != nil {
				res.Error = err.Error()
				out[i] = res
				return
			}
			res.Content = r.Response.Content
			res.Usage = r.Response.Usage
			res.Provider = r.Response.Provider
			if len(r.Tries) > 0 {
				res.AccountID = r.Tries[len(r.Tries)-1].AccountID
			}
			out[i] = res
		}(i, model)
	}
	wg.Wait()
	return out
}

// Chat runs one non-streaming chat completion through the router.
func (e *Engine) Chat(ctx context.Context, model string, req providers.ChatRequest) (Result, error) {
	candidates := e.Selector.Resolve(model, e.Accounts.Enabled())
	if len(candidates) == 0 {
		return Result{}, ErrNoCandidate
	}
	return e.run(ctx, candidates, req, nil)
}

// ChatStream runs a streaming chat completion. Failover only happens
// before the first chunk: once text has flowed to the caller, a later
// upstream failure ends the stream instead of switching models mid-reply.
func (e *Engine) ChatStream(ctx context.Context, model string, req providers.ChatRequest, fn func(providers.StreamChunk) error) (Result, error) {
	candidates := e.Selector.Resolve(model, e.Accounts.Enabled())
	if len(candidates) == 0 {
		return Result{}, ErrNoCandidate
	}
	return e.run(ctx, candidates, req, fn)
}

// ChatCombo runs a chat through a Smart Combo's member chain.
func (e *Engine) ChatCombo(ctx context.Context, combo *Combo, req providers.ChatRequest) (Result, error) {
	if combo == nil || len(combo.Members) == 0 {
		return Result{}, errors.New("router: empty combo")
	}
	var candidates []Candidate
	for _, m := range combo.Order() {
		for _, a := range e.Accounts.ForProvider(m.ProviderID) {
			if !a.Enabled || a.Provider == nil {
				continue
			}
			if !a.ModelEnabled(m.Model) || e.Selector.quotaUsedUp(a.ID) {
				continue
			}
			candidates = append(candidates, Candidate{Account: a, Model: m.Model, Fallback: true})
		}
	}
	if len(candidates) == 0 {
		return Result{}, ErrNoCandidate
	}
	return e.run(ctx, candidates, req, nil)
}

func (e *Engine) run(ctx context.Context, candidates []Candidate, req providers.ChatRequest, streamFn func(providers.StreamChunk) error) (Result, error) {
	var result Result
	streaming := streamFn != nil
	for _, cand := range candidates {
		prov := cand.Account.Provider
		callReq := req
		callReq.Model = cand.Model
		callReq.Stream = streaming
		// Thinking level (B05): per-account first, then the
		// provider-level level. Only backends that support it use
		// it (OpenAI-compatible sends reasoning_effort); the rest
		// ignore it honestly.
		if lvl := e.Accounts.ThinkingFor(ctx, cand.Account.ID); lvl != "" {
			callReq.ThinkingLevel = lvl
		}
		start := time.Now()
		var resp providers.ChatResponse
		var err error
		if streaming {
			gotChunk := false
			var lastUsage providers.Usage
			wrapped := func(c providers.StreamChunk) error {
				gotChunk = true
				if c.Usage != nil {
					lastUsage = *c.Usage
				}
				return streamFn(c)
			}
			err = prov.ChatStream(ctx, callReq, wrapped)
			try := Try{ProviderID: prov.ID(), AccountID: cand.Account.ID, Model: cand.Model, Latency: time.Since(start), Usage: lastUsage, Err: err}
			result.Tries = append(result.Tries, try)
			if err == nil {
				resp = providers.ChatResponse{Model: cand.Model, Provider: prov.ID(), Usage: lastUsage}
				e.recordSuccess(ctx, cand, try)
				result.Response = resp
				result.FallbackModel = cand.Fallback
				return result, nil
			}
			e.recordFailure(ctx, cand, try.Latency, err)
			// Streaming: never fail over after the first chunk.
			if gotChunk {
				return result, fmt.Errorf("router: %s failed mid-stream: %w", prov.ID(), err)
			}
			if !providers.IsRetryable(err) {
				return result, fmt.Errorf("router: %s: %w", prov.ID(), err)
			}
			continue
		}
		resp, err = prov.Chat(ctx, callReq)
		try := Try{ProviderID: prov.ID(), AccountID: cand.Account.ID, Model: cand.Model, Latency: time.Since(start), Usage: resp.Usage, Err: err}
		result.Tries = append(result.Tries, try)
		if err == nil {
			e.recordSuccess(ctx, cand, try)
			result.Response = resp
			result.FallbackModel = cand.Fallback
			return result, nil
		}
		// A provider that cannot do native tool calling is not a
		// failure of the request: try the next candidate, which
		// may support tools. The last such error is returned when
		// no candidate supports tools (and Agent Mode then falls
		// back to the structured loop, labelled honestly). No
		// failure usage event is recorded for a capability miss.
		if providers.IsToolsUnsupported(err) {
			continue
		}
		e.recordFailure(ctx, cand, try.Latency, err)
		if !providers.IsRetryable(err) {
			return result, fmt.Errorf("router: %s: %w", prov.ID(), err)
		}
	}
	// Every candidate failed with a retryable error.
	last := result.Tries[len(result.Tries)-1]
	return result, fmt.Errorf("router: all %d candidates failed, last %s: %w", len(candidates), last.ProviderID, last.Err)
}

// recordSuccess records a finished request from REAL upstream usage:
// quota tracker, SQLite usage_events, budget ledger (real tokens x
// live price; unknown price stays unknown, never $0), metrics, and the
// in-chat quota warning.
func (e *Engine) recordSuccess(ctx context.Context, cand Candidate, t Try) {
	e.Quota.Record(quota.UsageEvent{
		AccountID:        cand.Account.ID,
		ProviderID:       cand.Account.ProviderID,
		ModelID:          cand.Model,
		PromptTokens:     t.Usage.PromptTokens,
		CompletionTokens: t.Usage.CompletionTokens,
	})
	if e.DB != nil {
		_, err := e.DB.RecordUsage(ctx, db.UsageEvent{
			AccountID:        cand.Account.ID,
			ProviderID:       cand.Account.ProviderID,
			Model:            cand.Model,
			PromptTokens:     t.Usage.PromptTokens,
			CompletionTokens: t.Usage.CompletionTokens,
			TotalTokens:      t.Usage.TotalTokens,
			LatencyMs:        t.Latency.Milliseconds(),
			Success:          true,
		})
		if err != nil {
			e.Logger.Warn("record usage event failed", observability.F("err", err))
		}
	}
	if e.Pricing != nil {
		price, err := e.Pricing.PriceOf(ctx, cand.Account.ProviderID, cand.Model)
		if err == nil {
			cost, known := budget.CostOf(t.Usage, price)
			e.Ledger.Add(cand.Account.ProviderID, cost, known)
		} else {
			e.Ledger.Add(cand.Account.ProviderID, 0, false)
		}
	}
	if e.Metrics != nil {
		e.Metrics.RecordRequest(cand.Account.ProviderID, t.Latency, nil)
	}
}

func (e *Engine) recordFailure(ctx context.Context, cand Candidate, latency time.Duration, err error) {
	if err == nil {
		return
	}
	if e.DB != nil {
		_, dbErr := e.DB.RecordUsage(ctx, db.UsageEvent{
			AccountID:  cand.Account.ID,
			ProviderID: cand.Account.ProviderID,
			Model:      cand.Model,
			LatencyMs:  latency.Milliseconds(),
			Success:    false,
			Error:      err.Error(),
		})
		if dbErr != nil {
			e.Logger.Warn("record failed usage event failed", observability.F("err", dbErr))
		}
	}
	if e.Metrics != nil {
		e.Metrics.RecordRequest(cand.Account.ProviderID, latency, err)
	}
}

// WarningFor returns the in-chat quota warning for an account after a
// request (empty below 80% usage).
func (e *Engine) WarningFor(accountID string) string {
	return e.Quota.Get(accountID).WarningMessage()
}

// HydrateQuota loads today's usage events from SQLite into the tracker
// so a restart does not reset the day's counts.
func (e *Engine) HydrateQuota(ctx context.Context) error {
	if e.DB == nil {
		return nil
	}
	now := time.Now()
	dayStart := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	for _, a := range e.Accounts.All() {
		events, err := e.DB.UsageSince(ctx, a.ID, dayStart)
		if err != nil {
			return fmt.Errorf("router: hydrate quota for %s: %w", a.ID, err)
		}
		for _, ev := range events {
			if !ev.Success {
				continue
			}
			e.Quota.Record(quota.UsageEvent{
				AccountID:        ev.AccountID,
				ProviderID:       ev.ProviderID,
				ModelID:          ev.Model,
				PromptTokens:     ev.PromptTokens,
				CompletionTokens: ev.CompletionTokens,
				At:               ev.CreatedAt,
			})
		}
	}
	return nil
}

// ListedModel is one model as shown in GET /v1/models and the dashboard.
type ListedModel struct {
	ProviderID   string
	ProviderName string
	Tier         providers.Tier
	Model        providers.ModelInfo
	// Enabled is true when at least one account has this model switched on.
	Enabled bool
}

// Models lists every model from every enabled account's provider,
// deduplicated by provider+model.
func (e *Engine) Models() []ListedModel {
	seen := make(map[string]bool)
	var out []ListedModel
	for _, a := range e.Accounts.Enabled() {
		for _, m := range a.Provider.Models() {
			key := a.ProviderID + "\x00" + m.ID
			if seen[key] {
				continue
			}
			seen[key] = true
			out = append(out, ListedModel{
				ProviderID:   a.ProviderID,
				ProviderName: a.Provider.Name(),
				Tier:         a.Provider.Tier(),
				Model:        m,
				Enabled:      a.ModelEnabled(m.ID),
			})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].ProviderID != out[j].ProviderID {
			return out[i].ProviderID < out[j].ProviderID
		}
		return out[i].Model.ID < out[j].Model.ID
	})
	return out
}

// AllModels lists every model from every provider in the registry,
// not just providers with an enabled account (B07): a provider with
// no account yet still shows its static fallback list (and its last
// synced cached list when one exists), with Enabled=false, so the
// model grid is never empty for a provider the user has not
// connected yet. Per-account toggles are reported per account via
// the accounts API; here Enabled is true when at least one enabled
// account has the model switched on.
func (e *Engine) AllModels(ctx context.Context) []ListedModel {
	out := e.Models()
	if e.Registry == nil {
		return out
	}
	seen := make(map[string]bool, len(out))
	for _, m := range out {
		seen[m.ProviderID+"\x00"+m.Model.ID] = true
	}
	for _, providerID := range e.Registry.IDs() {
		p, err := e.Registry.BuildFresh(providerID, providers.Config{})
		if err != nil {
			continue
		}
		models := p.Models()
		if e.ModelSync != nil {
			if cached, ok, err := e.ModelSync.Cached(ctx, providerID); err == nil && ok && len(cached.Models) > 0 {
				models = cached.Models
			}
		}
		for _, m := range models {
			key := providerID + "\x00" + m.ID
			if seen[key] {
				continue
			}
			seen[key] = true
			out = append(out, ListedModel{
				ProviderID:   providerID,
				ProviderName: p.Name(),
				Tier:         p.Tier(),
				Model:        m,
				Enabled:      false,
			})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].ProviderID != out[j].ProviderID {
			return out[i].ProviderID < out[j].ProviderID
		}
		return out[i].Model.ID < out[j].Model.ID
	})
	return out
}

// SyncModels refreshes every provider's model list from its own API
// (modelsync) and applies the result to ALL instances of that provider
// (every account shares the provider's list). Providers with no
// enabled account are synced too (B15): from their registry static
// list, so their model grid fills in even before an account is
// connected; the synced list lands in the modelsync cache, which
// AllModels reads.
func (e *Engine) SyncModels(ctx context.Context) map[string]modelsync.Result {
	results := make(map[string]modelsync.Result)
	if e.ModelSync == nil {
		return results
	}
	byProvider := make(map[string][]*accounts.Account)
	for _, a := range e.Accounts.Enabled() {
		byProvider[a.ProviderID] = append(byProvider[a.ProviderID], a)
	}
	for providerID, group := range byProvider {
		res := e.ModelSync.Sync(ctx, group[0].Provider, group[0].Provider.Models())
		for _, a := range group {
			a.Provider.SetModels(res.Models)
		}
		results[providerID] = res
		if res.Err != nil {
			e.Logger.Debug("model sync failed, using cached list", observability.F("provider", providerID), observability.F("err", res.Err))
		}
		if res.SaveErr != nil {
			e.Logger.Warn("model sync list could not be saved", observability.F("provider", providerID), observability.F("err", res.SaveErr))
		}
	}
	if e.Registry != nil {
		for _, providerID := range e.Registry.IDs() {
			if _, ok := byProvider[providerID]; ok {
				continue
			}
			p, err := e.Registry.BuildFresh(providerID, providers.Config{})
			if err != nil {
				continue
			}
			// No account for this provider: do not fire a live
			// discovery call that cannot succeed. A disabled
			// provider (Antigravity) and one with no credential
			// (every API-key provider before an account is added,
			// every no-public-API provider) would only return
			// "no API key configured" / "no public chat API" and
			// log another failure. Serve the cached/static list
			// instead — persisted, so the models table has rows —
			// and save the network for providers that can answer.
			// Local providers (Ollama) need no credential, so
			// they still attempt a live fetch.
			if p.Metadata().Disabled {
				results[providerID] = e.ModelSync.SyncStatic(ctx, providerID, p.Models())
				continue
			}
			if hc, ok := any(p).(interface{ HasCredential() bool }); ok && !hc.HasCredential() && p.Metadata().Auth != providers.AuthLocal {
				results[providerID] = e.ModelSync.SyncStatic(ctx, providerID, p.Models())
				continue
			}
			res := e.ModelSync.Sync(ctx, p, p.Models())
			results[providerID] = res
			if res.Err != nil {
				e.Logger.Debug("model sync failed, using cached list", observability.F("provider", providerID), observability.F("err", res.Err))
			}
			if res.SaveErr != nil {
				e.Logger.Warn("model sync list could not be saved", observability.F("provider", providerID), observability.F("err", res.SaveErr))
			}
		}
	}
	return results
}

// RefreshPrices re-fetches live prices for every provider. Prices stay
// UNKNOWN when a provider has no machine-readable pricing source.
func (e *Engine) RefreshPrices(ctx context.Context) []pricing.SyncResult {
	if e.Pricing == nil {
		return nil
	}
	return e.Pricing.RefreshAll(ctx)
}
