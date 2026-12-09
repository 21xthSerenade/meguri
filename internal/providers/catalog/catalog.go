// Package catalog registers the 57 providers the Meguri Mobile Mockup
// lists beyond the 10 built-ins in internal/providers/*.
//
// The mockup's 65 providers are the source of truth for the list
// (names, tiers, OAuth vs API-key-only). The 10 built-ins already cover
// 8 of them (gemini, antigravity, openai, muse, groq, deepseek, mistral
// and claudecode, which is the mockup's "Claude"); this package adds the
// other 57, so the registry holds the mockup's 65 plus the pre-existing
// anthropic (API-key Claude, a second auth path the mockup folds into
// one "Claude" tile) and custom (user-defined, not part of the mockup's
// 65 count): 67 IDs in total. See files/v030-providers-progress.md for
// the per-provider table and the honest gaps.
//
// Every entry is one of three kinds:
//
//   - KindOpenAI: a real OpenAI-compatible chat endpoint. Chat, streaming
//     and model discovery (GET {baseURL}/models) run through the shared
//     openaicompat client. The /models endpoints in this file were probed
//     without a key on 2026-12-09: 401/403 means the endpoint exists and
//     asks for auth, 200 means the list is public.
//   - KindStub: registered with correct metadata, but chat is not wired
//     in this slice and Chat/Test/DiscoverModels refuse with a reason:
//     the provider has no public chat API (IDE subscriptions, media
//     APIs, model families with no standalone endpoint, or a wire
//     format the shared client cannot speak: SigV4, Azure deployment
//     paths, Responses API). The reason names the real endpoint or the
//     missing piece, so the next slice knows exactly what to build.
//   - KindDisabled: the service is discontinued (OctoAI, Anyscale
//     Endpoints). Listed for completeness, never used, like Antigravity.
//
// Prices are never invented: PricingURL is set only where the exact
// official pricing page is known; otherwise it stays empty and the
// price stays UNKNOWN. Static model lists are equally honest: only
// model IDs verified against the mockup or the provider's own docs are
// listed, and only as a fallback — the live sync replaces them.
package catalog

import (
	"context"
	"errors"
	"strings"

	"github.com/21xthSerenade/meguri/internal/providers"
	"github.com/21xthSerenade/meguri/internal/providers/openaicompat"
)

// Kind is how far a catalog entry is wired.
type Kind int

const (
	// KindOpenAI is a live OpenAI-compatible chat endpoint.
	KindOpenAI Kind = iota
	// KindStub is registered but chat is not wired; calls refuse
	// with StubReason.
	KindStub
	// KindDisabled is a discontinued service, listed but never used.
	KindDisabled
)

// Entry is one provider in the catalog.
type Entry struct {
	ID   string
	Name string
	Tier providers.Tier
	// Auth is the primary programmatic auth. Providers that also offer
	// OAuth carry the login link in OAuthLoginURL.
	Auth         providers.AuthKind
	Capabilities []providers.Capability
	Description  string
	// PricingURL is the exact official pricing page, or "" when no
	// pricing page is verified (price stays UNKNOWN).
	PricingURL string
	// OAuthLoginURL is the provider's own OAuth login link, "" when
	// the provider is API-key only.
	OAuthLoginURL string
	// OAuthUnofficial is true when the OAuth path is an unofficial
	// subscription login (RiskWarning must then be set).
	OAuthUnofficial bool
	// RiskWarning is shown on the provider detail page when non-empty.
	RiskWarning string
	// BaseURL is the default API root for KindOpenAI. "" means the
	// provider has no single default root (per-deployment or
	// per-account URL); the factory then refuses with a reason that
	// tells the user what to set, until a BaseURL override is given.
	BaseURL string
	// OptionalAuth allows credential-less requests (local servers).
	OptionalAuth bool
	Kind         Kind
	// StubReason is the error Chat/Test/DiscoverModels return for
	// KindStub entries, and for KindOpenAI entries with no usable
	// base URL. It must name the real cause, not a vague failure.
	StubReason string
	// DisabledReason is shown for KindDisabled entries.
	DisabledReason string
	// StaticModels is the honest fallback model list, used only when
	// the live fetch fails. Empty is legal: the sync fills the list.
	StaticModels []providers.ModelInfo
}

// chatModel is a static fallback model with a known context window.
// ctx 0 means the context size is unknown (never guessed).
func chatModel(id string, ctx int) providers.ModelInfo {
	return providers.ModelInfo{
		ID:            id,
		ContextTokens: ctx,
		Capabilities:  []providers.Capability{providers.CapChat},
	}
}

// Entries is the full catalog, in mockup order (live providers first
// in entries_live.go, then stubs, then discontinued).
var Entries []Entry

func init() {
	Entries = append(Entries, liveEntries...)
	Entries = append(Entries, stubEntries...)
	Entries = append(Entries, disabledEntries...)
	for _, e := range Entries {
		e := e
		providers.RegisterBuiltin(e.ID, build(e))
	}
}

// Metadata converts an entry to registry metadata.
func (e Entry) Metadata() providers.Metadata {
	m := providers.Metadata{
		ID:            e.ID,
		Name:          e.Name,
		Tier:          e.Tier,
		Auth:          e.Auth,
		Capabilities:  append([]providers.Capability(nil), e.Capabilities...),
		Description:   e.Description,
		PricingURL:    e.PricingURL,
		OAuthLoginURL: e.OAuthLoginURL,
		RiskWarning:   e.RiskWarning,
	}
	if e.Kind == KindDisabled {
		m.Disabled = true
		m.DisabledReason = e.DisabledReason
	}
	return m
}

// build returns the registry factory for one entry.
func build(e Entry) providers.Factory {
	return func(cfg providers.Config) (providers.Provider, error) {
		var backend providers.ChatBackend
		switch e.Kind {
		case KindDisabled:
			backend = newStubBackend(e.DisabledReason, cfg.APIKey)
		case KindStub:
			backend = newStubBackend(e.StubReason, cfg.APIKey)
		default: // KindOpenAI
			baseURL := strings.TrimSpace(cfg.BaseURL)
			if baseURL == "" {
				baseURL = e.BaseURL
			}
			if baseURL == "" {
				backend = newStubBackend(noBaseURLReason(e), cfg.APIKey)
				break
			}
			var keys []string
			if strings.TrimSpace(cfg.APIKey) != "" {
				keys = []string{cfg.APIKey}
			}
			backend = openaicompat.New(openaicompat.Config{
				Name:         e.ID,
				BaseURL:      baseURL,
				Keys:         keys,
				Models:       e.StaticModels,
				Headers:      cfg.Headers,
				KeyFn:        cfg.TokenFn,
				OptionalAuth: e.OptionalAuth,
			})
		}
		return providers.NewBase(e.Metadata(), e.StaticModels, backend), nil
	}
}

// noBaseURLReason tells the user what endpoint to set for a provider
// with no single default API root.
func noBaseURLReason(e Entry) string {
	return "provider " + e.ID + " has no default API root: set a custom endpoint for this account (" + e.StubReason + ")"
}

// stubBackend is the ChatBackend for providers whose chat path is not
// wired in this slice. Every call refuses with the recorded reason, so
// the provider is listed honestly but never pretends to work.
type stubBackend struct {
	reason string
	hasKey bool
}

func newStubBackend(reason, apiKey string) *stubBackend {
	return &stubBackend{reason: reason, hasKey: strings.TrimSpace(apiKey) != ""}
}

func (s *stubBackend) Chat(ctx context.Context, req providers.ChatRequest) (providers.ChatResponse, error) {
	return providers.ChatResponse{}, errors.New(s.reason)
}

func (s *stubBackend) ChatStream(ctx context.Context, req providers.ChatRequest, fn func(providers.StreamChunk) error) error {
	return errors.New(s.reason)
}

func (s *stubBackend) DiscoverModels(ctx context.Context) ([]providers.ModelInfo, error) {
	return nil, errors.New(s.reason)
}

func (s *stubBackend) Test(ctx context.Context) error {
	return errors.New(s.reason)
}

func (s *stubBackend) HasCredential() bool { return s.hasKey }

// Compile-time check: stubBackend implements the backend contract.
var _ providers.ChatBackend = (*stubBackend)(nil)

// Compile-time check: openaicompat.Client implements the backend.
var _ providers.ChatBackend = (*openaicompat.Client)(nil)
