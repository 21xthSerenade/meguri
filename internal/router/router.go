// Package router decides which upstream provider handles a request.
//
// It only talks to providers through the provider.Provider interface, so it
// never knows (or cares) how any provider speaks to its API. Adding a
// provider never touches this package.
package router

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/21xthSerenade/meguri/internal/provider"
)

// ErrUnknownModel is returned when no provider serves the requested model.
var ErrUnknownModel = errors.New("unknown model")

// Attempt is one try against one upstream, reported to whoever observes the
// router (the store keeps them for the dashboard).
type Attempt struct {
	Time       time.Time
	Provider   string
	Model      string
	Status     string // "ok" or "error"
	StatusCode int
	LatencyMs  int64
	Error      string
}

// Router holds the providers, the try-order and the model aliases.
type Router struct {
	providers map[string]provider.Provider
	order     []string
	aliases   map[string][]string

	// OnAttempt is called after every upstream try. May be nil.
	OnAttempt func(Attempt)
}

// New builds a Router. order is the default provider try-order; aliases maps
// friendly model names (e.g. "auto") to an ordered provider list.
func New(providers []provider.Provider, order []string, aliases map[string][]string) *Router {
	byName := make(map[string]provider.Provider, len(providers))
	for _, p := range providers {
		byName[p.Name()] = p
	}
	return &Router{providers: byName, order: order, aliases: aliases}
}

// ModelInfo is one model as listed by GET /v1/models.
type ModelInfo struct {
	ID       string
	Provider string
}

// Models lists every model of every provider, in router order.
func (r *Router) Models() []ModelInfo {
	var out []ModelInfo
	for _, name := range r.order {
		p, ok := r.providers[name]
		if !ok {
			continue
		}
		for _, m := range p.Models() {
			out = append(out, ModelInfo{ID: m, Provider: name})
		}
	}
	// Providers not in the order list still get listed, after the ordered ones.
	for name, p := range r.providers {
		if contains(r.order, name) {
			continue
		}
		for _, m := range p.Models() {
			out = append(out, ModelInfo{ID: m, Provider: name})
		}
	}
	return out
}

// target is one provider plus the concrete model id to send it.
// Aliases never reach an upstream: they are resolved to a real model
// before any request is made.
type target struct {
	p     provider.Provider
	model string
}

// resolve turns a requested model name into the ordered list of targets
// to try. Aliases expand to their provider list, each mapped to that
// provider's first configured model; a concrete model id expands to the
// providers that serve it (in router order); anything else is an error so
// a typo fails fast instead of burning a request.
func (r *Router) resolve(model string) ([]target, error) {
	if names, ok := r.aliases[model]; ok {
		var out []target
		for _, p := range r.lookup(names) {
			ms := p.Models()
			if len(ms) == 0 {
				continue
			}
			out = append(out, target{p: p, model: ms[0]})
		}
		if len(out) == 0 {
			return nil, fmt.Errorf("%w %q (alias has no provider with a configured model)", ErrUnknownModel, model)
		}
		return out, nil
	}
	var out []target
	for _, name := range r.order {
		p, ok := r.providers[name]
		if !ok || !contains(p.Models(), model) {
			continue
		}
		out = append(out, target{p: p, model: model})
	}
	if len(out) == 0 {
		// Fall back to providers outside the order list too.
		for _, p := range r.providers {
			if contains(p.Models(), model) {
				out = append(out, target{p: p, model: model})
			}
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("%w %q (no provider serves it; check aliases and config)", ErrUnknownModel, model)
	}
	return out, nil
}

// Provider returns the provider with this name, if one is built.
// Dormant providers (no keys, no connection) are absent.
func (r *Router) Provider(name string) (provider.Provider, bool) {
	p, ok := r.providers[name]
	return p, ok
}

// DiscoveryErrors returns the last discovery failure per provider, for
// providers that remember one. A provider with no failure (or none that
// reports) is absent from the map.
func (r *Router) DiscoveryErrors() map[string]error {
	out := make(map[string]error)
	for name, p := range r.providers {
		if rep, ok := p.(provider.DiscoveryReporter); ok {
			if err := rep.LastDiscoveryError(); err != nil {
				out[name] = err
			}
		}
	}
	return out
}

func (r *Router) lookup(names []string) []provider.Provider {
	var out []provider.Provider
	for _, name := range names {
		if p, ok := r.providers[name]; ok {
			out = append(out, p)
		}
	}
	return out
}

func (r *Router) report(a Attempt) {
	if r.OnAttempt != nil {
		r.OnAttempt(a)
	}
}

// Chat runs one non-streaming completion, failing over to the next provider
// on retryable errors (401/403 auth, 429, 5xx, network). Non-retryable
// errors (e.g. a bad request) fail immediately.
func (r *Router) Chat(ctx context.Context, model string, req provider.ChatRequest) (provider.ChatResponse, error) {
	targets, err := r.resolve(model)
	if err != nil {
		return provider.ChatResponse{}, err
	}
	var lastErr error
	for _, t := range targets {
		start := time.Now()
		req.Model = t.model
		resp, err := t.p.Chat(ctx, req)
		latency := time.Since(start).Milliseconds()
		if err == nil {
			r.report(Attempt{Time: start, Provider: t.p.Name(), Model: t.model, Status: "ok", LatencyMs: latency})
			return resp, nil
		}
		lastErr = err
		r.report(Attempt{Time: start, Provider: t.p.Name(), Model: t.model, Status: "error", StatusCode: provider.StatusCodeOf(err), LatencyMs: latency, Error: err.Error()})
		if !provider.IsRetryable(err) {
			return provider.ChatResponse{}, err
		}
	}
	return provider.ChatResponse{}, fmt.Errorf("all providers failed for model %q: %w", model, lastErr)
}

// ChatStream runs one streaming completion with the same failover rules as
// Chat. Once the first chunk has been delivered, failover is no longer
// possible and later errors are returned to the caller. On success it
// returns the name of the provider that served the request.
func (r *Router) ChatStream(ctx context.Context, model string, req provider.ChatRequest, fn func(provider.StreamChunk) error) (string, error) {
	targets, err := r.resolve(model)
	if err != nil {
		return "", err
	}
	var lastErr error
	for _, t := range targets {
		start := time.Now()
		streamed := false
		req.Model = t.model
		err := t.p.ChatStream(ctx, req, func(chunk provider.StreamChunk) error {
			streamed = true
			chunk.Model = t.model
			return fn(chunk)
		})
		latency := time.Since(start).Milliseconds()
		if err == nil {
			r.report(Attempt{Time: start, Provider: t.p.Name(), Model: t.model, Status: "ok", LatencyMs: latency})
			return t.p.Name(), nil
		}
		lastErr = err
		r.report(Attempt{Time: start, Provider: t.p.Name(), Model: t.model, Status: "error", StatusCode: provider.StatusCodeOf(err), LatencyMs: latency, Error: err.Error()})
		if streamed || !provider.IsRetryable(err) {
			return "", err
		}
	}
	return "", fmt.Errorf("all providers failed for model %q: %w", model, lastErr)
}

func contains(list []string, want string) bool {
	for _, s := range list {
		if s == want {
			return true
		}
	}
	return false
}
