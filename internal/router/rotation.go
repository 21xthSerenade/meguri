package router

import (
	"encoding/json"
	"fmt"
)

// RRConfig is the persisted per-provider Round Robin configuration
// (B10): on/off, mode, and the explicit account order. It is stored
// in the settings KV as JSON under key "rotation:<provider_id>" and
// loaded on startup, so a restart never resets the mode to
// sequential. An absent config means the default: enabled, sequential,
// accounts in RoundRobinOrder.
type RRConfig struct {
	ProviderID string   `json:"provider_id"`
	Enabled    bool     `json:"enabled"`
	Mode       RRMode   `json:"mode"`
	Order      []string `json:"order"` // account IDs, first tried first
}

// RRConfigKey is the settings-KV key for one provider's RR config.
func RRConfigKey(providerID string) string { return "rotation:" + providerID }

// MarshalRRConfig serializes a config for the settings KV.
func MarshalRRConfig(c RRConfig) (string, error) {
	if c.Mode == "" {
		c.Mode = RRSequential
	}
	raw, err := json.Marshal(c)
	if err != nil {
		return "", fmt.Errorf("router: marshal rotation config: %w", err)
	}
	return string(raw), nil
}

// UnmarshalRRConfig parses a stored config. An empty value means
// "no config stored yet" (default, enabled sequential).
func UnmarshalRRConfig(providerID, raw string) (RRConfig, error) {
	cfg := RRConfig{ProviderID: providerID, Enabled: true, Mode: RRSequential}
	if raw == "" {
		return cfg, nil
	}
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		return RRConfig{}, fmt.Errorf("router: parse rotation config for %q: %w", providerID, err)
	}
	if cfg.ProviderID == "" {
		cfg.ProviderID = providerID
	}
	if cfg.Mode == "" {
		cfg.Mode = RRSequential
	}
	switch cfg.Mode {
	case RRSequential, RRRandom, RRMostQuotaFirst:
	default:
		return RRConfig{}, fmt.Errorf("router: unknown rotation mode %q", cfg.Mode)
	}
	return cfg, nil
}

// DefaultRRConfig returns the default config for a provider.
func DefaultRRConfig(providerID string) RRConfig {
	return RRConfig{ProviderID: providerID, Enabled: true, Mode: RRSequential}
}
