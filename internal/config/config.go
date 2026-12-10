// Package config reads and validates Meguri's single YAML config file.
//
// The config format is versioned: the `version` field must match
// SupportedVersion. When the format changes in a later release, old files
// keep loading or fail with a clear error instead of silently breaking.
package config

import (
	"fmt"
	"os"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// SupportedVersion is the only config format version v0.1.0 understands.
const SupportedVersion = 1

// DefaultDiscoverRefresh is how often a provider's model list is
// re-fetched when discover is on and no discover_refresh is set.
const DefaultDiscoverRefresh = 6 * time.Hour

// Provider types understood by Meguri.
const (
	TypeOpenAI     = "openai"
	TypeGemini     = "gemini"
	TypeGroq       = "groq"
	TypeAnthropic  = "anthropic"
	TypeClaudeCode = "claude-code"
)

// Config is the whole meguri.yaml file.
type Config struct {
	Version   int              `yaml:"version"`
	Listen    string           `yaml:"listen"`
	Providers []ProviderConfig `yaml:"providers"`
	Router    RouterConfig     `yaml:"router"`
	// TokenPools groups models that share one daily token limit. Providers
	// never report remaining quota through their chat APIs, so limits are
	// config-only by design: the user fills in their own plan's per-model
	// (or shared) limits and Meguri counts usage locally against them.
	TokenPools []TokenPoolConfig `yaml:"token_pools"`
	// Prices is an optional per-model price table for the dashboard's
	// estimated cost: USD per 1 million tokens, split into input and
	// output. A model with no entry has no estimated cost (the dashboard
	// shows "—" instead of guessing). The numbers are the user's own
	// reading of each provider's pricing page, not a live lookup.
	Prices map[string]PriceConfig `yaml:"prices"`
}

// PriceConfig is one model's price in USD per 1 million tokens.
type PriceConfig struct {
	Input  float64 `yaml:"input"`
	Output float64 `yaml:"output"`
}

// Provider kinds understood by Meguri. "oauth" providers are built in
// v0.2.1 (Claude Code and Gemini via OAuth); "free-tier" is accepted in
// the config so the shape is ready, but nothing in the code acts on it
// yet.
const (
	KindAPIKey   = "api-key"
	KindOAuth    = "oauth"
	KindFreeTier = "free-tier"
)

// TokenPoolConfig is one shared daily token budget: Limit tokens per day
// across every model listed in Models. A model belongs to at most one
// pool; models in no pool are tracked for usage but have no limit (and
// therefore no remaining bar).
type TokenPoolConfig struct {
	Name   string   `yaml:"name"`
	Limit  int      `yaml:"limit"`
	Models []string `yaml:"models"`
}

// ProviderConfig is one upstream AI provider: its API keys and the models
// Meguri may route to through it.
//
// Models can come from two places. A static Models list is always allowed.
// When Discover is true, Meguri instead asks the provider for its current
// model list at startup (and again every DiscoverRefresh) and uses that;
// the static list is then only a fallback for when the fetch fails.
type ProviderConfig struct {
	Name    string   `yaml:"name"`
	Type    string   `yaml:"type"`
	BaseURL string   `yaml:"base_url"`
	Keys    []string `yaml:"keys"`
	Models  []string `yaml:"models"`
	// Kind groups the provider on the dashboard ("api-key", "oauth" or
	// "free-tier"). Empty means "api-key".
	Kind string `yaml:"kind"`
	// Discover fetches the model list from the provider instead of
	// relying on the static Models list.
	Discover bool `yaml:"discover"`
	// DiscoverRefresh is how often the model list is re-fetched, e.g.
	// "6h". Empty means the 6h default; "0" means fetch once at startup
	// and never again.
	DiscoverRefresh string `yaml:"discover_refresh"`
	// OAuthClientID is the OAuth client id for this provider's login
	// flow (Gemini: the Google Cloud OAuth client id the user registers;
	// empty means OAuth is unavailable for this provider). Claude Code
	// needs none — it reuses Claude Code's public client id.
	OAuthClientID string `yaml:"oauth_client_id"`
	// OAuthClientSecret is the matching client secret (Gemini
	// Desktop-app clients have one; it is sent on the token
	// exchange and refresh alongside PKCE). Optional: the flow
	// still works without it for public clients. The dashboard
	// setup (Add Account > OAuth) stores the same value encrypted
	// in SQLite and wins when the yaml value is empty.
	OAuthClientSecret string `yaml:"oauth_client_secret"`
}

// RefreshInterval parses DiscoverRefresh: the default (6h) when empty,
// 0 when disabled, or the configured duration.
func (p ProviderConfig) RefreshInterval() (time.Duration, error) {
	if strings.TrimSpace(p.DiscoverRefresh) == "" {
		return DefaultDiscoverRefresh, nil
	}
	d, err := time.ParseDuration(p.DiscoverRefresh)
	if err != nil {
		return 0, fmt.Errorf("invalid discover_refresh %q: %w", p.DiscoverRefresh, err)
	}
	return d, nil
}

// RouterConfig controls selection order and model aliases.
type RouterConfig struct {
	// Order is the provider try-order used by the "auto" alias and as the
	// default fallback chain.
	Order []string `yaml:"order"`
	// Aliases maps a friendly model name (e.g. "auto", "fast") to an
	// ordered list of provider names to try.
	Aliases map[string][]string `yaml:"aliases"`
}

// Load reads path, parses it as YAML and validates the result.
func Load(path string) (*Config, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read config %s: %w", path, err)
	}
	var cfg Config
	if err := yaml.Unmarshal(raw, &cfg); err != nil {
		return nil, fmt.Errorf("parse config %s: %w", path, err)
	}
	if err := cfg.Validate(); err != nil {
		return nil, fmt.Errorf("invalid config %s: %w", path, err)
	}
	return &cfg, nil
}

// Save writes cfg back to path in YAML form (used by the dashboard when
// keys are added or removed).
func (c *Config) Save(path string) error {
	raw, err := yaml.Marshal(c)
	if err != nil {
		return fmt.Errorf("encode config: %w", err)
	}
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		return fmt.Errorf("write config %s: %w", path, err)
	}
	return nil
}

// Validate checks the config for structural errors. It also fills defaults
// (listen address) so callers can rely on them being set.
func (c *Config) Validate() error {
	if c.Version != SupportedVersion {
		return fmt.Errorf("unsupported config version %d (want %d)", c.Version, SupportedVersion)
	}
	if strings.TrimSpace(c.Listen) == "" {
		c.Listen = ":8080"
	}
	if len(c.Providers) == 0 {
		return fmt.Errorf("at least one provider is required")
	}
	seen := make(map[string]bool, len(c.Providers))
	for i, p := range c.Providers {
		if strings.TrimSpace(p.Name) == "" {
			return fmt.Errorf("providers[%d]: name is required", i)
		}
		if seen[p.Name] {
			return fmt.Errorf("providers[%d]: duplicate provider name %q", i, p.Name)
		}
		seen[p.Name] = true
		switch p.Type {
		case TypeOpenAI, TypeGemini, TypeGroq, TypeAnthropic, TypeClaudeCode:
		default:
			return fmt.Errorf("providers[%d] (%s): unknown type %q", i, p.Name, p.Type)
		}
		if strings.TrimSpace(p.Kind) == "" {
			c.Providers[i].Kind = KindAPIKey
		}
		switch c.Providers[i].Kind {
		case KindAPIKey, KindOAuth, KindFreeTier:
		default:
			return fmt.Errorf("providers[%d] (%s): unknown kind %q", i, p.Name, p.Kind)
		}
		// A provider with no keys is valid: it is dormant (not built
		// into the router) until a key is added or an OAuth connection
		// is made. A blank string inside the key list is still an error.
		for _, k := range p.Keys {
			if strings.TrimSpace(k) == "" {
				return fmt.Errorf("providers[%d] (%s): empty key", i, p.Name)
			}
		}
		// OAuth providers supply their own model list (Claude Code's
		// static cc/ list, Gemini's discovery), so they need neither
		// static models nor discover: true. A keyless provider needs
		// neither either: it is dormant until a key is added, so
		// there is nothing to serve yet. Only a provider WITH keys
		// must say which models it serves.
		if len(p.Models) == 0 && !p.Discover && c.Providers[i].Kind != KindOAuth && len(p.Keys) > 0 {
			return fmt.Errorf("providers[%d] (%s): at least one model is required (or set discover: true)", i, p.Name)
		}
		if _, err := p.RefreshInterval(); err != nil {
			return fmt.Errorf("providers[%d] (%s): %w", i, p.Name, err)
		}
		if d, err := p.RefreshInterval(); err == nil && d != 0 && d < time.Minute {
			return fmt.Errorf("providers[%d] (%s): discover_refresh must be 0 or at least 1m", i, p.Name)
		}
	}
	for _, name := range c.Router.Order {
		if !seen[name] {
			return fmt.Errorf("router.order: unknown provider %q", name)
		}
	}
	for alias, names := range c.Router.Aliases {
		if len(names) == 0 {
			return fmt.Errorf("router.aliases[%q]: at least one provider is required", alias)
		}
		for _, name := range names {
			if !seen[name] {
				return fmt.Errorf("router.aliases[%q]: unknown provider %q", alias, name)
			}
		}
	}
	for name, price := range c.Prices {
		if price.Input < 0 || price.Output < 0 {
			return fmt.Errorf("prices[%q]: prices must be >= 0", name)
		}
	}
	poolSeen := make(map[string]bool)
	modelPools := make(map[string]string)
	for i, pool := range c.TokenPools {
		if strings.TrimSpace(pool.Name) == "" {
			return fmt.Errorf("token_pools[%d]: name is required", i)
		}
		if poolSeen[pool.Name] {
			return fmt.Errorf("token_pools[%d]: duplicate pool name %q", i, pool.Name)
		}
		poolSeen[pool.Name] = true
		if pool.Limit <= 0 {
			return fmt.Errorf("token_pools[%d] (%s): limit must be > 0 tokens per day", i, pool.Name)
		}
		if len(pool.Models) == 0 {
			return fmt.Errorf("token_pools[%d] (%s): at least one model is required", i, pool.Name)
		}
		for _, m := range pool.Models {
			if strings.TrimSpace(m) == "" {
				return fmt.Errorf("token_pools[%d] (%s): empty model", i, pool.Name)
			}
			if prev, ok := modelPools[m]; ok {
				return fmt.Errorf("token_pools[%d] (%s): model %q is already in pool %q (a model belongs to at most one pool)", i, pool.Name, m, prev)
			}
			modelPools[m] = pool.Name
		}
	}
	return nil
}

// PriceForModel returns the configured price for a model, or false
// when the model has no price entry (the dashboard then shows no
// estimated cost instead of guessing one).
func (c *Config) PriceForModel(model string) (PriceConfig, bool) {
	p, ok := c.Prices[model]
	return p, ok
}

// PoolForModel returns the token pool a model belongs to, or nil when the
// model has no configured limit.
func (c *Config) PoolForModel(model string) *TokenPoolConfig {
	for i := range c.TokenPools {
		for _, m := range c.TokenPools[i].Models {
			if m == model {
				return &c.TokenPools[i]
			}
		}
	}
	return nil
}

// ProviderByName returns the config of the named provider, or nil.
func (c *Config) ProviderByName(name string) *ProviderConfig {
	for i := range c.Providers {
		if c.Providers[i].Name == name {
			return &c.Providers[i]
		}
	}
	return nil
}
