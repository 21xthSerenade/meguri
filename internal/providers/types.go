// Package providers is the v0.3.0 provider registry.
//
// It replaces (but does not remove) the v0.2.1 internal/provider package:
// the old package stays intact for the v0.2.1 CLI/server, while this
// package is the registry the revamp builds on — one folder per provider,
// a shared OpenAI-compatible client, honest health states, and an
// explicit live-pricing source per provider. Prices are never invented:
// where no official pricing API exists the price is UNKNOWN.
package providers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"
)

// Tier is the cost tier a provider belongs to. It drives the Smart
// 3-tier fallback (Subscription -> Cheap -> Free) and the budget cap.
type Tier string

const (
	TierFree         Tier = "FREE"
	TierCheap        Tier = "Cheap"
	TierSubscription Tier = "Subscription"
	TierPaid         Tier = "Paid"
)

// AuthKind is how an account connects to a provider.
type AuthKind string

const (
	AuthAPIKey AuthKind = "api_key"
	AuthOAuth  AuthKind = "oauth"
	AuthCookie AuthKind = "cookie"
	AuthLocal  AuthKind = "local"
	AuthNone   AuthKind = "none"
)

// Capability is one service kind a provider (or a model) can do.
// Adapted from 9Router (MIT), adapted to Go for Meguri.
type Capability string

const (
	CapChat      Capability = "chat"
	CapEmbedding Capability = "embedding"
	CapImage     Capability = "image"
	CapAudio     Capability = "audio"
	CapVideo     Capability = "video"
	CapSearch    Capability = "search"
	CapFetch     Capability = "fetch"
)

// ModelInfo describes one model served by a provider.
type ModelInfo struct {
	ID          string
	DisplayName string
	// ContextTokens is the context window in tokens, 0 when unknown.
	ContextTokens int
	// Free is true when the model costs nothing to use.
	Free bool
	// FreeKnown is false when nobody has said whether the model is
	// free or paid yet (B15): a new model the static list does not
	// know defaults to Free UNKNOWN, not Free=false. Callers must
	// not present an unknown model as paid; the dashboard shows it
	// as "free: unknown" until the static list or a price source
	// says otherwise.
	FreeKnown    bool
	Capabilities []Capability
	// Deprecated is true when the provider removed the model (or the
	// sync marked it so); it stays listed so existing chats can show
	// it, but it is never picked for new chats.
	Deprecated bool
	// Contributor is true for discounted variants whose outputs may be
	// used for training (Muse contributor models). Never a default.
	Contributor bool
	Description string
}

// ContentPart is one block of a multi-part message: plain text or an
// image (OpenAI image_url shape). Backends that understand images
// send the image parts natively (OpenAI-compatible wire, Anthropic
// image blocks, Gemini inline_data); backends that do not send only
// Content, which always carries the text plus a "[Image attached:
// name]" line, so the image is never silently dropped.
type ContentPart struct {
	// Type is "text" or "image_url".
	Type string `json:"type"`
	// Text is set for text parts.
	Text string `json:"text,omitempty"`
	// ImageURL is the data URI (data:<mime>;base64,...) for image parts.
	ImageURL string `json:"-"`
	// Filename is the attached file's name, for the text fallback line.
	Filename string `json:"-"`
}

// Message is one turn of a chat conversation.
type Message struct {
	Role    string `json:"role"`
	Content string `json:"content"`
	// Parts, when non-empty, is the multi-part form of this message:
	// Content stays the plain-text form for backends and history that
	// only understand text. Parts[0] is always the text part holding
	// Content when Parts is set.
	Parts []ContentPart `json:"-"`
	// ToolCalls, on an assistant message, is the native tool calls
	// the model made in this turn (OpenAI tool_calls, Anthropic
	// tool_use blocks). Empty for plain text turns.
	ToolCalls []ToolCall `json:"-"`
	// ToolCallID, on a "tool" role message, is the id of the tool
	// call this message answers (OpenAI tool_call_id, Anthropic
	// tool_use_id). Empty otherwise.
	ToolCallID string `json:"-"`
}

// ToolDef is one tool offered to a model for native tool calling:
// name, honest description, and a JSON-Schema-ish parameter map.
// Backends translate it to their own wire format (OpenAI function
// tools, Anthropic tools with input_schema); a backend that has no
// native format returns ErrToolsUnsupported instead of inventing
// one.
type ToolDef struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	Parameters  map[string]any `json:"parameters"`
}

// ToolCall is one native tool invocation a model asked for.
// Arguments is the raw JSON object text of the call's arguments
// ("" means {}); Args parses it into a map.
type ToolCall struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

// Args parses the call's raw JSON arguments into a map; an empty
// or unparsable Arguments yields an empty map, never nil.
func (c ToolCall) Args() map[string]any {
	out := map[string]any{}
	if strings.TrimSpace(c.Arguments) == "" {
		return out
	}
	_ = json.Unmarshal([]byte(c.Arguments), &out)
	if out == nil {
		out = map[string]any{}
	}
	return out
}

// MarshalJSON serializes a tool call in the OpenAI wire shape
// (id/type/function), which is also the shape Meguri's own message
// JSON uses so a round-trip keeps the call intact.
func (c ToolCall) MarshalJSON() ([]byte, error) {
	type fn struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	}
	type wire struct {
		ID       string `json:"id"`
		Type     string `json:"type"`
		Function fn     `json:"function"`
	}
	args := c.Arguments
	if strings.TrimSpace(args) == "" {
		args = "{}"
	}
	return json.Marshal(wire{ID: c.ID, Type: "function", Function: fn{Name: c.Name, Arguments: args}})
}

// UnmarshalJSON parses a tool call from the OpenAI wire shape.
// Arguments may arrive as a JSON string (the usual wire form) or
// as an already-decoded object; both are kept as raw JSON text.
func (c *ToolCall) UnmarshalJSON(data []byte) error {
	var wire struct {
		ID       string `json:"id"`
		Function struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		} `json:"function"`
	}
	if err := json.Unmarshal(data, &wire); err != nil {
		return err
	}
	c.ID = wire.ID
	c.Name = wire.Function.Name
	raw := strings.TrimSpace(string(wire.Function.Arguments))
	if raw == "" || raw == "null" {
		c.Arguments = "{}"
		return nil
	}
	if strings.HasPrefix(raw, `"`) {
		var s string
		if err := json.Unmarshal(wire.Function.Arguments, &s); err == nil {
			raw = s
		}
	}
	c.Arguments = raw
	return nil
}

// ErrToolsUnsupported is returned by a backend's Chat when the
// request carries Tools and the backend has no native tool-calling
// format. Callers (the router, Agent Mode) treat it as "try the
// next candidate / fall back to the structured loop", never as a
// model failure — and never claim the provider did native tool
// calling when it did not.
var ErrToolsUnsupported = errors.New("providers: this provider does not support native tool calling")

// IsToolsUnsupported reports whether err (or anything it wraps) is
// ErrToolsUnsupported.
func IsToolsUnsupported(err error) bool {
	return errors.Is(err, ErrToolsUnsupported)
}

// wirePart is the OpenAI content-block shape a multi-part message
// serializes to.
type wirePart struct {
	Type     string `json:"type"`
	Text     string `json:"text,omitempty"`
	ImageURL *struct {
		URL string `json:"url"`
	} `json:"image_url,omitempty"`
}

// MarshalJSON serializes a message with parts as an OpenAI content
// array (text + image_url blocks); a plain message stays the
// {"role","content"} string shape every backend already speaks.
// Native tool calls ride along: an assistant message carries
// "tool_calls", a "tool" role message carries "tool_call_id".
func (m Message) MarshalJSON() ([]byte, error) {
	type messageJSON struct {
		Role       string     `json:"role"`
		Content    any        `json:"content"`
		ToolCalls  []ToolCall `json:"tool_calls,omitempty"`
		ToolCallID string     `json:"tool_call_id,omitempty"`
	}
	if len(m.Parts) == 0 {
		return json.Marshal(messageJSON{Role: m.Role, Content: m.Content, ToolCalls: m.ToolCalls, ToolCallID: m.ToolCallID})
	}
	parts := make([]wirePart, 0, len(m.Parts))
	for _, p := range m.Parts {
		wp := wirePart{Type: p.Type, Text: p.Text}
		if p.Type == "image_url" && p.ImageURL != "" {
			wp.ImageURL = &struct {
				URL string `json:"url"`
			}{URL: p.ImageURL}
		}
		parts = append(parts, wp)
	}
	return json.Marshal(messageJSON{Role: m.Role, Content: parts, ToolCalls: m.ToolCalls, ToolCallID: m.ToolCallID})
}

// ChatRequest is Meguri's internal, provider-neutral chat request.
type ChatRequest struct {
	Model       string
	Messages    []Message
	Temperature *float64
	MaxTokens   *int
	Stream      bool
	// Tools, when non-empty, asks the backend to offer these tools
	// to the model in the provider's native tool-calling format and
	// to report the model's tool calls back in ChatResponse.
	// Backends without a native format return
	// ErrToolsUnsupported; the router then tries the next
	// candidate and Agent Mode falls back to the structured loop.
	Tools []ToolDef
	// ThinkingLevel is the Thinking level for this request: "low",
	// "medium", "high", or "" (unset). It is passed through only to
	// providers that support it (B05): the OpenAI-compatible client
	// sends it as reasoning_effort; Anthropic/Gemini/native backends
	// that have no equivalent wire field ignore it honestly instead
	// of inventing a mapping.
	ThinkingLevel string
}

// Usage counts tokens reported by the upstream, when it reports any.
type Usage struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
	TotalTokens      int `json:"total_tokens"`
	// CachedPromptTokens is the part of the prompt served from cache
	// (billed at the cached-input price when the provider reports it).
	CachedPromptTokens int `json:"cached_prompt_tokens,omitempty"`
}

// ChatResponse is Meguri's internal, provider-neutral chat response.
type ChatResponse struct {
	Model    string
	Content  string
	Usage    Usage
	Provider string // ID of the upstream that served this response
	// ToolCalls is the model's native tool calls in this turn, in
	// order; empty when the model answered with plain text.
	ToolCalls []ToolCall
}

// StreamChunk is one piece of a streaming response.
type StreamChunk struct {
	Content string
	Done    bool
	Usage   *Usage
	Model   string
}

// StatusError is an upstream failure carrying an HTTP status code so the
// router can decide whether another provider is worth trying. StatusCode
// 0 means the request never reached the upstream (network error).
// Mirrors internal/provider.StatusError so the two packages agree on
// retry semantics without importing each other.
type StatusError struct {
	StatusCode int
	Body       string
}

func (e *StatusError) Error() string {
	if e.StatusCode == 0 {
		return fmt.Sprintf("upstream error: %s", e.Body)
	}
	return fmt.Sprintf("upstream error: HTTP %d: %s", e.StatusCode, e.Body)
}

// Retryable reports whether the failure is worth retrying on another
// provider/key: auth errors (401/403), rate limits (429), server errors
// (5xx) and network errors. Other 4xx errors fail fast.
func (e *StatusError) Retryable() bool {
	return e.StatusCode == http.StatusUnauthorized ||
		e.StatusCode == http.StatusForbidden ||
		e.StatusCode == http.StatusTooManyRequests ||
		(e.StatusCode >= 500 && e.StatusCode <= 599) ||
		e.StatusCode == 0
}

// IsRetryable reports whether err is a retryable upstream failure.
func IsRetryable(err error) bool {
	var se *StatusError
	if ok := errors.As(err, &se); ok {
		return se.Retryable()
	}
	return false
}

// StatusCodeOf extracts the HTTP status code from err, or 0.
func StatusCodeOf(err error) int {
	var se *StatusError
	if ok := errors.As(err, &se); ok {
		return se.StatusCode
	}
	return 0
}

// HealthStatus is the honest connection state shown in Settings.
// It never claims a provider is Ready without a successful check.
type HealthStatus string

const (
	HealthReady        HealthStatus = "Ready"
	HealthNoKeyYet     HealthStatus = "No key yet"
	HealthKeyRejected  HealthStatus = "Key rejected"
	HealthNotConnected HealthStatus = "Not connected"
	HealthDisabled     HealthStatus = "Disabled"
)

// Health is one provider's connection state at a point in time.
type Health struct {
	Status    HealthStatus
	Detail    string
	CheckedAt time.Time
}

// QuotaSnapshot is what a provider reports about an account's quota, if
// it reports anything at all. Known=false means the provider exposes no
// quota endpoint and Meguri tracks usage locally instead.
type QuotaSnapshot struct {
	Known     bool
	Used      int64
	Limit     int64
	ResetAt   string // RFC3339, empty when the provider does not report one
	Provider  string
	AccountID string
}

// Metadata is the static registration data for one provider.
type Metadata struct {
	ID           string
	Name         string
	Tier         Tier
	Auth         AuthKind
	Capabilities []Capability
	Description  string
	// PricingURL is the official pricing page (or pricing API) for this
	// provider. Empty only when no official source is known; the price
	// is then UNKNOWN, never invented.
	PricingURL string
	// PricingAPI is true when PricingURL is a machine-readable pricing
	// API rather than a human pricing page.
	PricingAPI bool
	// OAuthLoginURL is the provider's own OAuth login link, empty when
	// the provider is API-key only.
	OAuthLoginURL string
	// Disabled, when true, means the provider is listed but never
	// used (Antigravity: unofficial, ToS risk). DisabledReason is
	// shown as the warning badge.
	Disabled       bool
	DisabledReason string
	// RiskWarning is shown on the provider detail page when non-empty.
	RiskWarning string
}

// ChatBackend is the wire-level chat implementation a provider plugs
// into Base: OpenAI-compatible providers use openaicompat.Client,
// Anthropic-family providers use their own translator.
type ChatBackend interface {
	Chat(ctx context.Context, req ChatRequest) (ChatResponse, error)
	ChatStream(ctx context.Context, req ChatRequest, fn func(StreamChunk) error) error
	// DiscoverModels asks the upstream for its current model list.
	DiscoverModels(ctx context.Context) ([]ModelInfo, error)
	// Test performs a cheap authenticated call (usually GET /models).
	Test(ctx context.Context) error
	// HasCredential reports whether any credential is configured.
	HasCredential() bool
}

// --- Media backends (v0.3.0 Gap 1) ---
//
// Providers that are media-only (Stability, ElevenLabs, Runway)
// implement one of these alongside ChatBackend. Their Chat refuses
// with a "media-only" message; the /v1 image/audio/video endpoints
// call the media method instead. A backend implements only the
// capability it actually has.

// ImageRequest is one image-generation request.
type ImageRequest struct {
	Prompt string
	Model  string // engine/model id; "" means the provider default
	Size   string // e.g. "1024x1024"; "" means the provider default
	N      int    // images; 0 or 1 means one
}

// ImageData is one generated image.
type ImageData struct {
	B64           string `json:"b64_json,omitempty"`
	URL           string `json:"url,omitempty"`
	RevisedPrompt string `json:"revised_prompt,omitempty"`
}

// ImageResponse is the generated images.
type ImageResponse struct {
	Images []ImageData
}

// ImageBackend generates images.
type ImageBackend interface {
	GenerateImage(ctx context.Context, req ImageRequest) (ImageResponse, error)
}

// SpeechRequest is one text-to-speech request.
type SpeechRequest struct {
	Input  string
	Model  string // voice model id; "" means the provider default
	Voice  string // voice id; "" means the provider default voice
	Format string // "mp3", "wav", ...; "" means mp3
}

// SpeechResponse is the synthesized audio bytes.
type SpeechResponse struct {
	Audio       []byte
	ContentType string
}

// SpeechBackend synthesizes speech.
type SpeechBackend interface {
	TextToSpeech(ctx context.Context, req SpeechRequest) (SpeechResponse, error)
}

// VideoRequest is one video-generation request.
type VideoRequest struct {
	Prompt   string
	Model    string // "" means the provider default
	ImageB64 string // optional first-frame image (base64 PNG/JPEG, no data URI prefix)
	Duration int    // seconds; 0 means the provider default
}

// VideoResponse is one video task state.
type VideoResponse struct {
	TaskID   string `json:"id"`
	Status   string `json:"status"` // queued | processing | succeeded | failed
	VideoURL string `json:"video_url,omitempty"`
}

// VideoBackend generates video asynchronously: GenerateVideo starts
// the task, VideoStatus polls it.
type VideoBackend interface {
	GenerateVideo(ctx context.Context, req VideoRequest) (VideoResponse, error)
	VideoStatus(ctx context.Context, taskID string) (VideoResponse, error)
}

// Base is the shared Provider implementation: metadata + static model
// list + a ChatBackend. One-provider folders stay thin: they build a
// Base with their metadata, static fallback models and backend.
type Base struct {
	meta    Metadata
	backend ChatBackend
	mu      sync.RWMutex
	models  []ModelInfo
	// lastErr remembers the last Test/Chat failure for Health().
	lastErr error
	// lastOK is true after any successful upstream call.
	lastOK bool
}

// NewBase builds a provider from metadata, a static fallback model list
// and a backend. models is copied.
func NewBase(meta Metadata, models []ModelInfo, backend ChatBackend) *Base {
	return &Base{meta: meta, models: append([]ModelInfo(nil), models...), backend: backend}
}

// ID returns the provider's registry ID (e.g. "openai").
func (b *Base) ID() string { return b.meta.ID }

// Name returns the provider's display name.
func (b *Base) Name() string { return b.meta.Name }

// Tier returns the provider's cost tier.
func (b *Base) Tier() Tier { return b.meta.Tier }

// Auth returns how accounts connect to this provider.
func (b *Base) Auth() AuthKind { return b.meta.Auth }

// Capabilities returns the service kinds this provider offers.
func (b *Base) Capabilities() []Capability {
	return append([]Capability(nil), b.meta.Capabilities...)
}

// Metadata returns the static registration data.
func (b *Base) Metadata() Metadata { return b.meta }

// Models lists the model infos this provider currently serves.
// Disabled models are not filtered here; the caller decides.
func (b *Base) Models() []ModelInfo {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return append([]ModelInfo(nil), b.models...)
}

// ModelIDs lists just the model IDs.
func (b *Base) ModelIDs() []string {
	ms := b.Models()
	ids := make([]string, 0, len(ms))
	for _, m := range ms {
		if !m.Deprecated {
			ids = append(ids, m.ID)
		}
	}
	return ids
}

// SetModels replaces the model list, e.g. with freshly synced models.
func (b *Base) SetModels(models []ModelInfo) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.models = append([]ModelInfo(nil), models...)
}

// HasCredential reports whether any credential is configured for this
// provider (API key, OAuth token function, or a backend that needs
// none). Model sync uses it to skip providers that cannot possibly
// answer a live discovery call instead of firing a doomed request.
func (b *Base) HasCredential() bool { return b.backend.HasCredential() }

// DiscoverModels asks the upstream for its current model list. It does
// not change the provider's list; the caller (modelsync) decides.
func (b *Base) DiscoverModels(ctx context.Context) ([]ModelInfo, error) {
	if b.meta.Disabled {
		return nil, errors.New("provider " + b.meta.ID + " is disabled: " + b.meta.DisabledReason)
	}
	return b.backend.DiscoverModels(ctx)
}

// Chat performs one non-streaming chat completion.
func (b *Base) Chat(ctx context.Context, req ChatRequest) (ChatResponse, error) {
	if b.meta.Disabled {
		return ChatResponse{}, errors.New("provider " + b.meta.ID + " is disabled: " + b.meta.DisabledReason)
	}
	resp, err := b.backend.Chat(ctx, req)
	b.record(err)
	if err == nil {
		resp.Provider = b.meta.ID
	}
	return resp, err
}

// ChatStream performs a streaming chat completion.
func (b *Base) ChatStream(ctx context.Context, req ChatRequest, fn func(StreamChunk) error) error {
	if b.meta.Disabled {
		return errors.New("provider " + b.meta.ID + " is disabled: " + b.meta.DisabledReason)
	}
	err := b.backend.ChatStream(ctx, req, fn)
	b.record(err)
	return err
}

// Test checks the connection with a cheap authenticated call.
func (b *Base) Test(ctx context.Context) error {
	if b.meta.Disabled {
		return errors.New("provider " + b.meta.ID + " is disabled: " + b.meta.DisabledReason)
	}
	err := b.backend.Test(ctx)
	b.record(err)
	return err
}

// Quota reports the provider's own quota view when it has one. The
// default Base has none: callers fall back to local usage tracking in
// internal/quota.
func (b *Base) Quota(ctx context.Context) (QuotaSnapshot, error) {
	return QuotaSnapshot{Provider: b.meta.ID, Known: false}, nil
}

// ImageBackend returns the media image backend when this provider
// has one (Stability AI); the second value is false otherwise.
func (b *Base) ImageBackend() (ImageBackend, bool) {
	ib, ok := b.backend.(ImageBackend)
	return ib, ok
}

// SpeechBackend returns the media speech backend when this provider
// has one (ElevenLabs); the second value is false otherwise.
func (b *Base) SpeechBackend() (SpeechBackend, bool) {
	sb, ok := b.backend.(SpeechBackend)
	return sb, ok
}

// VideoBackend returns the media video backend when this provider
// has one (Runway); the second value is false otherwise.
func (b *Base) VideoBackend() (VideoBackend, bool) {
	vb, ok := b.backend.(VideoBackend)
	return vb, ok
}

// EmbeddingRequest is one POST /v1/embeddings request.
type EmbeddingRequest struct {
	Input  string // single text input; use Inputs for a batch
	Inputs []string
	Model  string // "" means the provider default embedding model
}

// EmbeddingResponse is the OpenAI-shaped embeddings answer.
type EmbeddingResponse struct {
	Model string
	Data  []struct {
		Embedding []float64 `json:"embedding"`
		Index     int       `json:"index"`
	} `json:"data"`
	Usage Usage
}

// EmbeddingBackend is implemented by backends that can embed text
// (OpenAI-compatible providers: POST {base}/embeddings).
type EmbeddingBackend interface {
	Embed(ctx context.Context, req EmbeddingRequest) (EmbeddingResponse, error)
}

// TranscriptionRequest is one POST /v1/audio/transcriptions request.
type TranscriptionRequest struct {
	Audio    []byte // raw audio bytes
	Filename string // e.g. "audio.mp3"; "" defaults to "audio.wav"
	Model    string // "" means the provider default STT model
	Language string // BCP-47, "" means auto-detect
}

// TranscriptionResponse is the transcribed text.
type TranscriptionResponse struct {
	Text string
}

// TranscriptionBackend is implemented by backends that can transcribe
// audio (OpenAI-compatible providers: multipart POST
// {base}/audio/transcriptions).
type TranscriptionBackend interface {
	Transcribe(ctx context.Context, req TranscriptionRequest) (TranscriptionResponse, error)
}

// EmbeddingBackend returns the embedding backend when this provider
// has one (OpenAI-compatible providers); false otherwise.
func (b *Base) EmbeddingBackend() (EmbeddingBackend, bool) {
	eb, ok := b.backend.(EmbeddingBackend)
	return eb, ok
}

// --- Search backend (v0.3.1) ---
//
// Only Perplexity offers a real search backend: its Search API
// (POST {root}/search) returns ranked web results with no generated
// answer. Antigravity also claims CapSearch in its metadata, but it
// is disabled (unofficial proxying, ToS risk) and has no backend, so
// /v1/search answers an honest per-provider error for it instead of
// pretending to search.

// SearchRequest is one POST /v1/search request.
type SearchRequest struct {
	Query string
	// MaxResults caps the results; 0 means the provider default (10).
	// Perplexity allows 1-20 (1-50 for people search); larger values
	// are clamped by the backend, never rejected.
	MaxResults int
	// SearchType is "" (web), "fast" or "people". Other values are
	// rejected by the /v1/search handler before the backend is called.
	SearchType string
}

// SearchResult is one ranked web result.
type SearchResult struct {
	Title       string `json:"title"`
	URL         string `json:"url"`
	Snippet     string `json:"snippet"`
	Date        string `json:"date,omitempty"`
	LastUpdated string `json:"last_updated,omitempty"`
}

// SearchResponse is the ranked results for a query.
type SearchResponse struct {
	// ID is the upstream request id, "" when the backend has none.
	ID      string
	Results []SearchResult
}

// SearchBackend is implemented by backends that can search the web
// (Perplexity Search API: POST {root}/search).
type SearchBackend interface {
	Search(ctx context.Context, req SearchRequest) (SearchResponse, error)
}

// SearchBackend returns the search backend when this provider has
// one (Perplexity); false otherwise.
func (b *Base) SearchBackend() (SearchBackend, bool) {
	sb, ok := b.backend.(SearchBackend)
	return sb, ok
}

// TranscriptionBackend returns the transcription backend when this
// provider has one (OpenAI-compatible providers); false otherwise.
func (b *Base) TranscriptionBackend() (TranscriptionBackend, bool) {
	tb, ok := b.backend.(TranscriptionBackend)
	return tb, ok
}

// Health reports the honest connection state: Disabled, No key yet,
// Key rejected (last error was 401/403), Not connected (other failure),
// or Ready (a call succeeded).
func (b *Base) Health() HealthStatus {
	if b.meta.Disabled {
		return HealthDisabled
	}
	if !b.backend.HasCredential() {
		return HealthNoKeyYet
	}
	if b.lastOK {
		return HealthReady
	}
	if b.lastErr != nil {
		if StatusCodeOf(b.lastErr) == http.StatusUnauthorized ||
			StatusCodeOf(b.lastErr) == http.StatusForbidden {
			return HealthKeyRejected
		}
		return HealthNotConnected
	}
	return HealthNotConnected
}

func (b *Base) record(err error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if err == nil {
		b.lastOK = true
		b.lastErr = nil
		return
	}
	b.lastErr = err
}

// Provider is the contract every upstream implements in v0.3.0. It
// extends the v0.2.1 interface (Name/Models/Chat/ChatStream) with
// registry metadata, Test, Quota and Health.
type Provider interface {
	ID() string
	Name() string
	Tier() Tier
	Auth() AuthKind
	Capabilities() []Capability
	Metadata() Metadata
	Models() []ModelInfo
	ModelIDs() []string
	SetModels(models []ModelInfo)
	DiscoverModels(ctx context.Context) ([]ModelInfo, error)
	Chat(ctx context.Context, req ChatRequest) (ChatResponse, error)
	ChatStream(ctx context.Context, req ChatRequest, fn func(StreamChunk) error) error
	Test(ctx context.Context) error
	Quota(ctx context.Context) (QuotaSnapshot, error)
	Health() HealthStatus
}

// Compile-time check: Base implements Provider.
var _ Provider = (*Base)(nil)
