package oauth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sync"
	"time"
)

// Connection is one logged-in account for one provider. Tokens live
// only in this file (data/meguri-oauth.json, mode 0600) and are never
// logged or sent to the browser in full.
type Connection struct {
	Provider     string    `json:"provider"`
	Account      string    `json:"account"`
	AccessToken  string    `json:"access_token"`
	RefreshToken string    `json:"refresh_token"`
	ExpiresAt    time.Time `json:"expires_at"`
	Scopes       []string  `json:"scopes,omitempty"`
	// RefreshError records the last failed refresh (if any): the
	// connection then shows as "Disconnected — sign in again".
	RefreshError string `json:"refresh_error,omitempty"`
}

// Public is the connection with its tokens blanked, for API responses.
func (c Connection) Public() Connection {
	c.AccessToken = ""
	c.RefreshToken = ""
	return c
}

// storeData is the JSON shape of data/meguri-oauth.json.
type storeData struct {
	Connections map[string][]Connection `json:"connections"`
	RoundRobin  map[string]bool         `json:"round_robin"`
	Disabled    map[string][]string     `json:"disabled_models"`
}

// refreshMargin is how early a token is refreshed before it expires.
const refreshMargin = 5 * time.Minute

// Store persists OAuth connections. It is the only place that knows
// the token endpoints and client ids; providers ask it for a usable
// access token and it refreshes behind the scenes.
type Store struct {
	path string
	mu   sync.Mutex
	data storeData
	// counters rotate connections per provider when round-robin is on.
	counters map[string]uint64
	// clients knows how to refresh each provider's tokens.
	clients map[string]*TokenClient
}

// New loads the store from path, or starts empty when the file does not
// exist yet. A corrupt file is an error — the caller logs it and starts
// empty rather than failing startup.
func New(path string) (*Store, error) {
	s := &Store{
		path:     path,
		counters: make(map[string]uint64),
		clients:  make(map[string]*TokenClient),
		data: storeData{
			Connections: make(map[string][]Connection),
			RoundRobin:  make(map[string]bool),
			Disabled:    make(map[string][]string),
		},
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return s, nil
		}
		return nil, fmt.Errorf("read oauth store %s: %w", path, err)
	}
	if len(raw) == 0 {
		return s, nil
	}
	if err := json.Unmarshal(raw, &s.data); err != nil {
		return nil, fmt.Errorf("parse oauth store %s: %w", path, err)
	}
	if s.data.Connections == nil {
		s.data.Connections = make(map[string][]Connection)
	}
	if s.data.RoundRobin == nil {
		s.data.RoundRobin = make(map[string]bool)
	}
	if s.data.Disabled == nil {
		s.data.Disabled = make(map[string][]string)
	}
	return s, nil
}

// Save writes the store back to disk (mode 0600). Callers hold no lock;
// this method takes it.
func (s *Store) Save() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.saveLocked()
}

func (s *Store) saveLocked() error {
	raw, err := json.MarshalIndent(s.data, "", "  ")
	if err != nil {
		return fmt.Errorf("encode oauth store: %w", err)
	}
	if err := os.WriteFile(s.path, raw, 0o600); err != nil {
		return fmt.Errorf("write oauth store %s: %w", s.path, err)
	}
	return nil
}

// SetClient registers how to refresh tokens for a provider.
func (s *Store) SetClient(provider string, tc *TokenClient) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.clients[provider] = tc
}

// Connections returns the provider's connections (copies, tokens
// included — for server-internal use only).
func (s *Store) Connections(provider string) []Connection {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Connection(nil), s.data.Connections[provider]...)
}

// PublicConnections returns the provider's connections with tokens
// blanked, for API responses and the dashboard.
func (s *Store) PublicConnections(provider string) []Connection {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Connection, 0, len(s.data.Connections[provider]))
	for _, c := range s.data.Connections[provider] {
		out = append(out, c.Public())
	}
	return out
}

// HasConnection reports whether the provider has at least one
// connection stored.
func (s *Store) HasConnection(provider string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.data.Connections[provider]) > 0
}

// Add stores a connection (replacing one with the same account name).
func (s *Store) Add(c Connection) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	list := s.data.Connections[c.Provider]
	for i, old := range list {
		if old.Account == c.Account {
			list[i] = c
			s.data.Connections[c.Provider] = list
			return s.saveLocked()
		}
	}
	s.data.Connections[c.Provider] = append(list, c)
	return s.saveLocked()
}

// Remove deletes a connection by account name. It reports whether one
// was actually removed.
func (s *Store) Remove(provider, account string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	list := s.data.Connections[provider]
	for i, c := range list {
		if c.Account == account {
			s.data.Connections[provider] = append(list[:i], list[i+1:]...)
			return true, s.saveLocked()
		}
	}
	return false, nil
}

// SetRoundRobin turns per-connection rotation on or off for a provider.
func (s *Store) SetRoundRobin(provider string, on bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.data.RoundRobin[provider] = on
	return s.saveLocked()
}

// RoundRobin reports whether the provider rotates across connections.
func (s *Store) RoundRobin(provider string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.data.RoundRobin[provider]
}

// SetDisabled records which models of a provider the user turned off.
func (s *Store) SetDisabled(provider string, models []string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.data.Disabled[provider] = append([]string(nil), models...)
	return s.saveLocked()
}

// Disabled returns the provider's disabled model ids.
func (s *Store) Disabled(provider string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.data.Disabled[provider]...)
}

// AccessToken returns a usable access token for the provider,
// refreshing it first when it is about to expire. With round-robin on
// and more than one connection, calls rotate across accounts. The
// mutex is held across the refresh so two concurrent requests cannot
// rotate the same refresh token twice.
func (s *Store) AccessToken(ctx context.Context, provider string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	list := s.data.Connections[provider]
	if len(list) == 0 {
		return "", fmt.Errorf("no %s connection yet — connect your account first", provider)
	}
	idx := 0
	if s.data.RoundRobin[provider] && len(list) > 1 {
		idx = int(s.counters[provider] % uint64(len(list)))
		s.counters[provider]++
	}
	c := list[idx]
	if time.Until(c.ExpiresAt) > refreshMargin {
		return c.AccessToken, nil
	}
	tc := s.clients[provider]
	if tc == nil {
		if time.Now().Before(c.ExpiresAt) {
			return c.AccessToken, nil
		}
		return "", fmt.Errorf("%s connection expired and no token client is configured — sign in again", provider)
	}
	resp, err := tc.Refresh(ctx, c.RefreshToken)
	if err != nil {
		c.RefreshError = err.Error()
		list[idx] = c
		s.data.Connections[provider] = list
		_ = s.saveLocked()
		return "", fmt.Errorf("%s token refresh failed (%v) — sign in again", provider, err)
	}
	c.AccessToken = resp.AccessToken
	if resp.RefreshToken != "" {
		c.RefreshToken = resp.RefreshToken
	}
	if resp.ExpiresIn > 0 {
		c.ExpiresAt = time.Now().Add(time.Duration(resp.ExpiresIn) * time.Second)
	} else {
		c.ExpiresAt = time.Now().Add(24 * time.Hour)
	}
	c.RefreshError = ""
	list[idx] = c
	s.data.Connections[provider] = list
	if err := s.saveLocked(); err != nil {
		return "", err
	}
	return c.AccessToken, nil
}
