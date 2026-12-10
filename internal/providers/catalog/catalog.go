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
// Every entry is one of these kinds:
//
//   - KindOpenAI: a real OpenAI-compatible chat endpoint. Chat, streaming
//     and model discovery (GET {baseURL}/models) run through the shared
//     openaicompat client. The /models endpoints in this file were probed
//     without a key on 2026-12-09: 401/403 means the endpoint exists and
//     asks for auth, 200 means the list is public. Model families
//     (phi, gemma, mixtral, commandr, aya, falcon, solar) are live
//     KindOpenAI entries whose BaseURL is the Hugging Face router
//     (https://router.huggingface.co/v1) — chat genuinely works through
//     a real endpoint, and the description keeps saying "served by
//     Hugging Face".
//   - KindAzure / KindBedrock / KindVertex / KindReplicate: a real
//     public API with its own wire format, implemented in its own
//     backend package (deployment paths + api-version, SigV4 +
//     Converse, Gemini generateContent, async predictions).
//   - KindMedia: a media-only provider with a real public API
//     (Stability image, ElevenLabs speech, Runway video). Chat refuses
//     with a media-only message; the /v1 image/audio/video endpoints
//     call the media backend.
//   - KindNoAPI: registered with correct metadata, but the provider
//     has NO public API Meguri can call (IDE subscriptions, the Meta
//     AI app, Midjourney, Aleph Alpha whose endpoint shape could not
//     be confirmed by probing). Chat/Test/DiscoverModels refuse with
//     the recorded reason. Never faked as live.
//   - KindDisabled: the service is discontinued (OctoAI, Anyscale
//     Endpoints, Yi — 410 Gone on the 2026-12-09 probe). Listed for
//     completeness, never used, like Antigravity.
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
	"github.com/21xthSerenade/meguri/internal/providers/azure"
	"github.com/21xthSerenade/meguri/internal/providers/bedrock"
	"github.com/21xthSerenade/meguri/internal/providers/elevenlabs"
	"github.com/21xthSerenade/meguri/internal/providers/openaicompat"
	"github.com/21xthSerenade/meguri/internal/providers/perplexity"
	"github.com/21xthSerenade/meguri/internal/providers/replicate"
	"github.com/21xthSerenade/meguri/internal/providers/runway"
	"github.com/21xthSerenade/meguri/internal/providers/stability"
	"github.com/21xthSerenade/meguri/internal/providers/vertex"
)

// Kind is how far a catalog entry is wired.
type Kind int

const (
	// KindOpenAI is a live OpenAI-compatible chat endpoint.
	KindOpenAI Kind = iota
	// KindAzure is a live Azure OpenAI deployment (own backend).
	KindAzure
	// KindBedrock is a live AWS Bedrock Converse client (own backend).
	KindBedrock
	// KindVertex is a live Google Vertex AI client (own backend).
	KindVertex
	// KindReplicate is a live Replicate predictions client (own backend).
	KindReplicate
	// KindMedia is a live media-only provider (image/audio/video).
	KindMedia
	// KindNoAPI is registered but has no public API to call; calls
	// refuse with StubReason.
	KindNoAPI
	// KindDisabled is a discontinued service, listed but never used.
	KindDisabled
)

// ExtraIDs are registry IDs that are NOT mockup tiles: anthropic is a
// second Claude auth path the mockup folds into one "Claude" tile,
// and custom is user-defined. The dashboard counts 65 mockup
// providers and 67 registry IDs; see MockupIDs.
var ExtraIDs = []string{"anthropic", "custom"}

// MockupCount is the number of providers in the Meguri Mobile Mockup.
const MockupCount = 65

// IsExtraID reports whether id is a registry id outside the mockup.
func IsExtraID(id string) bool {
	for _, extra := range ExtraIDs {
		if id == extra {
			return true
		}
	}
	return false
}

// MockupIDs returns ids minus the ExtraIDs, in registry order.
func MockupIDs(ids []string) []string {
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		if !IsExtraID(id) {
			out = append(out, id)
		}
	}
	return out
}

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
	// KindNoAPI entries, and for KindOpenAI/KindAzure/KindVertex
	// entries with no usable base URL. It must name the real cause,
	// not a vague failure.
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
// in entries_live.go, then cloud + media, then no-API, then
// discontinued).
var Entries []Entry

func init() {
	Entries = append(Entries, liveEntries...)
	Entries = append(Entries, cloudEntries...)
	Entries = append(Entries, mediaEntries...)
	Entries = append(Entries, noAPIEntries...)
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
		case KindNoAPI:
			backend = newStubBackend(e.StubReason, cfg.APIKey)
		case KindAzure:
			baseURL := strings.TrimSpace(cfg.BaseURL)
			if baseURL == "" {
				backend = newStubBackend(e.StubReason, cfg.APIKey)
				break
			}
			backend = azure.New(azure.Config{
				BaseURL: baseURL, APIKey: cfg.APIKey,
				TokenFn: cfg.TokenFn, Models: e.StaticModels,
			})
		case KindBedrock:
			backend = bedrock.New(bedrock.Config{
				BaseURL:      cfg.BaseURL,
				AccessKey:    cfg.APIKey,
				Secret:       headerValue(cfg.Headers, bedrock.HeaderSecret),
				Region:       headerValue(cfg.Headers, bedrock.HeaderRegion),
				SessionToken: headerValue(cfg.Headers, bedrock.HeaderSessionToken),
				Models:       e.StaticModels,
			})
		case KindVertex:
			baseURL := strings.TrimSpace(cfg.BaseURL)
			if baseURL == "" {
				backend = newStubBackend(e.StubReason, cfg.APIKey)
				break
			}
			backend = vertex.New(vertex.Config{
				BaseURL: baseURL, APIKey: cfg.APIKey,
				TokenFn: cfg.TokenFn, Models: e.StaticModels,
			})
		case KindReplicate:
			backend = replicate.New(replicate.Config{
				APIKey: cfg.APIKey, Models: e.StaticModels,
			})
		case KindMedia:
			backend = mediaBackend(e, cfg)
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
			oc := openaicompat.New(openaicompat.Config{
				Name:         e.ID,
				BaseURL:      baseURL,
				Keys:         keys,
				Models:       e.StaticModels,
				Headers:      cfg.Headers,
				KeyFn:        cfg.TokenFn,
				OptionalAuth: e.OptionalAuth,
			})
			if e.ID == "perplexity" {
				// Perplexity's Search API lives at the API root, not
				// under /v1: wrap the chat client so /v1/search has
				// a real backend (CapSearch) instead of a 501.
				backend = perplexity.New(perplexity.Config{
					Chat: oc, APIKey: cfg.APIKey, TokenFn: cfg.TokenFn,
				})
			} else {
				backend = oc
			}
		}
		return providers.NewBase(e.Metadata(), e.StaticModels, backend), nil
	}
}

// mediaBackend builds the media client for a KindMedia entry.
func mediaBackend(e Entry, cfg providers.Config) providers.ChatBackend {
	switch e.ID {
	case "stability":
		return stability.New(stability.Config{APIKey: cfg.APIKey, Models: e.StaticModels})
	case "elevenlabs":
		return elevenlabs.New(elevenlabs.Config{APIKey: cfg.APIKey, Models: e.StaticModels})
	case "runway":
		return runway.New(runway.Config{APIKey: cfg.APIKey, Models: e.StaticModels})
	default:
		return newStubBackend(e.StubReason, cfg.APIKey)
	}
}

// headerValue looks up a custom header case-insensitively: the
// provider row stores custom headers as free-form JSON, so the key
// may be written X-AWS-Region or x-aws-region.
func headerValue(headers map[string]string, name string) string {
	for k, v := range headers {
		if strings.EqualFold(k, name) {
			return v
		}
	}
	return ""
}

// noBaseURLReason tells the user what endpoint to set for a provider
// with no single default API root.
func noBaseURLReason(e Entry) string {
	return "provider " + e.ID + " has no default API root: set a custom endpoint for this account (" + e.StubReason + ")"
}

// stubBackend is the ChatBackend for providers with no callable API
// (KindNoAPI / KindDisabled) and for live providers missing the
// endpoint they need. Every call refuses with the recorded reason,
// so the provider is listed honestly but never pretends to work.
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
