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

	"gopkg.in/yaml.v3"
)

// SupportedVersion is the only config format version v0.1.0 understands.
const SupportedVersion = 1

// Provider types understood by Meguri.
const (
	TypeOpenAI    = "openai"
	TypeGemini    = "gemini"
	TypeGroq      = "groq"
	TypeAnthropic = "anthropic"
)

// Config is the whole meguri.yaml file.
type Config struct {
	Version   int              `yaml:"version"`
	Listen    string           `yaml:"listen"`
	Providers []ProviderConfig `yaml:"providers"`
	Router    RouterConfig     `yaml:"router"`
}

// ProviderConfig is one upstream AI provider: its API keys and the models
// Meguri may route to through it.
type ProviderConfig struct {
	Name    string   `yaml:"name"`
	Type    string   `yaml:"type"`
	BaseURL string   `yaml:"base_url"`
	Keys    []string `yaml:"keys"`
	Models  []string `yaml:"models"`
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
		case TypeOpenAI, TypeGemini, TypeGroq, TypeAnthropic:
		default:
			return fmt.Errorf("providers[%d] (%s): unknown type %q", i, p.Name, p.Type)
		}
		if len(p.Keys) == 0 {
			return fmt.Errorf("providers[%d] (%s): at least one key is required", i, p.Name)
		}
		for _, k := range p.Keys {
			if strings.TrimSpace(k) == "" {
				return fmt.Errorf("providers[%d] (%s): empty key", i, p.Name)
			}
		}
		if len(p.Models) == 0 {
			return fmt.Errorf("providers[%d] (%s): at least one model is required", i, p.Name)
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
