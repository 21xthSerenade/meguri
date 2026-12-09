package providers

import (
	"context"
	"fmt"
	"sort"
	"sync"
)

// Factory builds a provider from its runtime config. Config carries the
// credential; an empty API key is legal (the provider then reports
// HealthNoKeyYet until an account is connected).
type Factory func(cfg Config) (Provider, error)

// Config is the runtime configuration for one provider instance.
type Config struct {
	// APIKey is the provider API key, empty when not connected yet.
	APIKey string
	// BaseURL overrides the provider's default API root (custom
	// endpoints, local servers). Empty means the default.
	BaseURL string
	// Headers are extra headers sent on every request.
	Headers map[string]string
	// TokenFn supplies a fresh OAuth access token per request, when
	// the provider authenticates with OAuth instead of an API key.
	TokenFn func(ctx context.Context) (string, error)
}

// Registry holds every installed provider, addressable by ID.
type Registry struct {
	mu        sync.RWMutex
	factories map[string]Factory
	instances map[string]Provider
}

// NewRegistry returns an empty registry.
func NewRegistry() *Registry {
	return &Registry{
		factories: make(map[string]Factory),
		instances: make(map[string]Provider),
	}
}

// Register installs a provider factory under id. Registering the same
// id twice is an error; it means two folders claim one provider.
func (r *Registry) Register(id string, f Factory) error {
	if id == "" {
		return fmt.Errorf("register provider: empty id")
	}
	if f == nil {
		return fmt.Errorf("register provider %s: nil factory", id)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.factories[id]; ok {
		return fmt.Errorf("register provider %s: already registered", id)
	}
	r.factories[id] = f
	return nil
}

// MustRegister is Register for init-time use; it panics on error so a
// duplicate registration fails fast at startup, not silently at runtime.
func (r *Registry) MustRegister(id string, f Factory) {
	if err := r.Register(id, f); err != nil {
		panic(err)
	}
}

// Build constructs (and memoises) the provider for id with cfg. A second
// Build for the same id returns the existing instance.
func (r *Registry) Build(id string, cfg Config) (Provider, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if p, ok := r.instances[id]; ok {
		return p, nil
	}
	f, ok := r.factories[id]
	if !ok {
		return nil, fmt.Errorf("provider %q is not registered", id)
	}
	p, err := f(cfg)
	if err != nil {
		return nil, err
	}
	r.instances[id] = p
	return p, nil
}

// BuildFresh constructs a NEW provider instance for id with cfg, without
// memoising it. Build memoises one instance per provider ID, which is
// right for a single-account provider but wrong for multi-account use:
// two OpenAI accounts with different keys need two instances. The
// accounts service uses BuildFresh so every account gets its own
// provider (own key, own round-robin state, own health).
func (r *Registry) BuildFresh(id string, cfg Config) (Provider, error) {
	r.mu.RLock()
	f, ok := r.factories[id]
	r.mu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("provider %q is not registered", id)
	}
	return f(cfg)
}

// Lookup returns the built instance for id, or nil when it has not been
// built yet. It never builds: use Build for that.
func (r *Registry) Lookup(id string) Provider {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.instances[id]
}

// IDs lists the registered provider IDs in alphabetical order.
func (r *Registry) IDs() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	ids := make([]string, 0, len(r.factories))
	for id := range r.factories {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

// List returns the built instances, sorted by ID.
func (r *Registry) List() []Provider {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]Provider, 0, len(r.instances))
	for _, p := range r.instances {
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID() < out[j].ID() })
	return out
}

// defaultRegistry is the global registry. Provider sub-packages
// register themselves into it from init(), so this package never
// imports them (which would be an import cycle).
var defaultRegistry = NewRegistry()

// RegisterBuiltin installs a provider factory into the default
// registry. Called from provider sub-packages' init().
func RegisterBuiltin(id string, f Factory) {
	defaultRegistry.MustRegister(id, f)
}

// DefaultRegistry returns a registry with every built-in provider
// registered (but not built: no credentials yet). Callers Build the
// providers they need with real Config.
func DefaultRegistry() *Registry {
	return defaultRegistry
}
