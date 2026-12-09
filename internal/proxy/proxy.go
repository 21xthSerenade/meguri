// Package proxy implements Proxy Pools (GOAL.md, adapted from
// 9Router (MIT), adapted to Go for Meguri).
//
// A pool is a list of ordinary HTTP(S) proxies the user supplies
// themselves. When enabled, upstream requests are sent through the
// next pool entry (sequential or random rotation), so a
// region-restricted provider sees a different egress IP per
// request. The feature is OFF by default and carries a Risk Notice
// in the UI: a third-party proxy can see destination addresses and
// request metadata, and providers may treat rapidly changing IPs as
// suspicious activity.
//
// Honest limits, stated here and in the UI:
//   - Only http:// and https:// proxies are supported. SOCKS5 is
//     rejected with a clear error (no SOCKS dialer is vendored).
//   - Rotation is per upstream request, via the shared httpx
//     transport. A proxy that is down fails that request like any
//     other network error; the router then fails over to the next
//     provider as usual. There is no per-pool health check or
//     automatic pool removal.
//   - Meguri ships no proxies. The user must supply their own.
package proxy

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand"
	"net/http"
	"net/url"
	"sync"
	"time"

	"github.com/21xthSerenade/meguri/internal/db"
)

// Pool is one user-supplied proxy.
type Pool struct {
	Name    string `json:"name"`
	URL     string `json:"url"`
	Enabled bool   `json:"enabled"`
}

// Config is the persisted Proxy Pools configuration.
type Config struct {
	Enabled bool   `json:"enabled"`
	Mode    string `json:"mode"` // "sequential" or "random"
	Pools   []Pool `json:"pools"`
}

// DefaultConfig is OFF with no pools.
func DefaultConfig() Config { return Config{Enabled: false, Mode: "sequential", Pools: []Pool{}} }

func (c Config) normalized() Config {
	if c.Mode != "random" {
		c.Mode = "sequential"
	}
	return c
}

// EnabledPools returns the enabled pools in config order.
func (c Config) EnabledPools() []Pool {
	var out []Pool
	for _, p := range c.Pools {
		if p.Enabled {
			out = append(out, p)
		}
	}
	return out
}

// Validate checks every pool URL: http/https only, host required.
func (c Config) Validate() error {
	for _, p := range c.Pools {
		u, err := url.Parse(p.URL)
		if err != nil {
			return fmt.Errorf("proxy %q: invalid URL: %w", p.Name, err)
		}
		if u.Scheme != "http" && u.Scheme != "https" {
			return fmt.Errorf("proxy %q: only http:// and https:// proxies are supported, got %q", p.Name, u.Scheme)
		}
		if u.Host == "" {
			return fmt.Errorf("proxy %q: URL has no host", p.Name)
		}
	}
	return nil
}

const settingKey = "proxy:config"

// Load reads the config from the SQLite settings KV.
func Load(ctx context.Context, d *db.DB) Config {
	cfg := DefaultConfig()
	if d == nil {
		return cfg
	}
	raw, found, err := d.GetSetting(ctx, settingKey)
	if err != nil || !found || raw == "" {
		return cfg
	}
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		return DefaultConfig()
	}
	return cfg.normalized()
}

// Save persists the config (validated first).
func Save(ctx context.Context, d *db.DB, cfg Config) error {
	if d == nil {
		return fmt.Errorf("proxy: no database")
	}
	cfg = cfg.normalized()
	if err := cfg.Validate(); err != nil {
		return err
	}
	raw, err := json.Marshal(cfg)
	if err != nil {
		return err
	}
	return d.SetSetting(ctx, settingKey, string(raw))
}

// Service holds the live config and rotates through enabled pools.
type Service struct {
	mu   sync.Mutex
	cfg  Config
	idx  int
	rand *rand.Rand
}

// NewService builds a Service from a config.
func NewService(cfg Config) *Service {
	return &Service{cfg: cfg.normalized(), rand: rand.New(rand.NewSource(1))}
}

// Update replaces the live config (validated by the caller).
func (s *Service) Update(cfg Config) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cfg = cfg.normalized()
	s.idx = 0
}

// Config returns a copy of the live config.
func (s *Service) Config() Config {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := s.cfg
	out.Pools = append([]Pool(nil), s.cfg.Pools...)
	return out
}

// Next returns the next enabled pool URL, rotating per call.
// ok is false when the feature is off or no pool is enabled.
func (s *Service) Next() (*url.URL, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.cfg.Enabled {
		return nil, false
	}
	pools := s.cfg.EnabledPools()
	if len(pools) == 0 {
		return nil, false
	}
	var p Pool
	if s.cfg.Mode == "random" {
		p = pools[s.rand.Intn(len(pools))]
	} else {
		p = pools[s.idx%len(pools)]
		s.idx++
	}
	u, err := url.Parse(p.URL)
	if err != nil {
		return nil, false
	}
	return u, true
}

// ProxyFunc is an http.Transport Proxy func that rotates pools.
func (s *Service) ProxyFunc(req *http.Request) (*url.URL, error) {
	if u, ok := s.Next(); ok {
		return u, nil
	}
	return http.ProxyFromEnvironment(req)
}

// Test dials target through the given proxy URL and reports the
// HTTP status. It never sends credentials or provider keys: the
// target is a fixed public endpoint.
func Test(ctx context.Context, proxyURL, target string) (int, error) {
	u, err := url.Parse(proxyURL)
	if err != nil {
		return 0, fmt.Errorf("proxy: invalid URL: %w", err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return 0, fmt.Errorf("proxy: only http:// and https:// proxies are supported")
	}
	if target == "" {
		target = "https://api.github.com"
	}
	tr := &http.Transport{Proxy: http.ProxyURL(u)}
	client := &http.Client{Transport: tr, Timeout: 15 * time.Second}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return 0, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	return resp.StatusCode, nil
}
