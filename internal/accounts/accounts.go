// Package accounts is the v0.3.0 account layer: one connected account per
// provider login (API key, OAuth, or cookie). It loads accounts from
// SQLite, builds one provider instance per account (own key, own
// round-robin state, own health), and owns the per-model on/off switches.
//
// API keys and OAuth tokens are encrypted at rest with AES-256-GCM
// (internal/crypto) using the device key; this package never logs a
// credential and never returns a plaintext key to callers.
package accounts

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"sync"
	"time"

	"github.com/21xthSerenade/meguri/internal/crypto"
	"github.com/21xthSerenade/meguri/internal/db"
	"github.com/21xthSerenade/meguri/internal/providers"
)

// Account is one connected account: the stored row plus its live provider
// instance and its per-model switches.
type Account struct {
	db.ProviderAccount
	// Provider is the live instance built for this account's credential.
	// Nil when the account could not be built (bad credential, unknown
	// provider); the account is still listed so the UI can show it.
	Provider providers.Provider
	// BuildErr is the build failure, if any.
	BuildErr error
	// DisabledModels is the set of model IDs switched off for this
	// account (Settings > provider detail > Available Models).
	DisabledModels map[string]bool
}

// DisplayName returns the nickname when set, else name, else email.
func (a *Account) DisplayName() string {
	if a.Nickname != "" {
		return a.Nickname
	}
	if a.Name != "" {
		return a.Name
	}
	return a.Email
}

// ModelEnabled reports whether model is switched on for this account.
func (a *Account) ModelEnabled(modelID string) bool {
	return !a.DisabledModels[modelID]
}

// Service owns the account set in memory, backed by SQLite.
type Service struct {
	database *db.DB
	registry *providers.Registry
	key      []byte // device key for AES-256-GCM

	mu       sync.RWMutex
	accounts map[string]*Account // by account ID
}

// New builds a Service. key must be 32 bytes (see
// crypto.LoadOrCreateDeviceKey); it is not stored anywhere else.
func New(database *db.DB, registry *providers.Registry, key []byte) (*Service, error) {
	if database == nil {
		return nil, errors.New("accounts: db is required")
	}
	if registry == nil {
		return nil, errors.New("accounts: registry is required")
	}
	if len(key) != crypto.DeviceKeySize {
		return nil, fmt.Errorf("accounts: device key must be %d bytes", crypto.DeviceKeySize)
	}
	return &Service{
		database: database,
		registry: registry,
		key:      key,
		accounts: make(map[string]*Account),
	}, nil
}

// Load reads every stored account from SQLite and builds its provider
// instance. Accounts that fail to build are kept (with BuildErr) so the
// UI can show them and the user can fix or disconnect them. Load is
// safe to call again: it replaces the in-memory set.
func (s *Service) Load(ctx context.Context) error {
	loaded := make(map[string]*Account)
	for _, providerID := range s.registry.IDs() {
		rows, err := s.database.ListAccounts(ctx, providerID)
		if err != nil {
			return fmt.Errorf("accounts: list %s: %w", providerID, err)
		}
		for _, row := range rows {
			acct := &Account{ProviderAccount: row, DisabledModels: map[string]bool{}}
			acct.Provider, acct.BuildErr = s.build(ctx, row)
			s.loadDisabledModels(ctx, acct)
			loaded[row.ID] = acct
		}
	}
	s.mu.Lock()
	s.accounts = loaded
	s.mu.Unlock()
	return nil
}

// All returns every loaded account, sorted by provider then
// RoundRobinOrder.
func (s *Service) All() []*Account {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]*Account, 0, len(s.accounts))
	for _, a := range s.accounts {
		out = append(out, a)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].ProviderID != out[j].ProviderID {
			return out[i].ProviderID < out[j].ProviderID
		}
		if out[i].RoundRobinOrder != out[j].RoundRobinOrder {
			return out[i].RoundRobinOrder < out[j].RoundRobinOrder
		}
		// Tiebreak by ID: Round Robin rotation must be deterministic
		// even when two accounts share the same order number.
		return out[i].ID < out[j].ID
	})
	return out
}

// Enabled returns the accounts that are switched on and built
// successfully. Disabled accounts and build failures never serve chats.
func (s *Service) Enabled() []*Account {
	var out []*Account
	for _, a := range s.All() {
		if a.Enabled && a.Provider != nil {
			out = append(out, a)
		}
	}
	return out
}

// ForProvider returns the loaded accounts of one provider (enabled and
// disabled), in RoundRobinOrder.
func (s *Service) ForProvider(providerID string) []*Account {
	var out []*Account
	for _, a := range s.All() {
		if a.ProviderID == providerID {
			out = append(out, a)
		}
	}
	return out
}

// Get returns one account by ID, or nil.
func (s *Service) Get(id string) *Account {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.accounts[id]
}

// ensureProviderRow makes sure the providers table has a row for
// providerID (provider_accounts references it). A throwaway instance
// built with an empty config supplies the static metadata; an existing
// row is left untouched.
func (s *Service) ensureProviderRow(ctx context.Context, providerID string) error {
	if _, err := s.database.GetProvider(ctx, providerID); err == nil {
		return nil
	}
	inst, err := s.registry.BuildFresh(providerID, providers.Config{})
	if err != nil {
		// Some providers cannot be probed without an endpoint (the
		// custom provider requires one). Create a minimal row so the
		// foreign key is satisfied; the real metadata is filled in
		// once the provider builds (or stays minimal for custom).
		return s.database.CreateProvider(ctx, db.Provider{
			ID:       providerID,
			Name:     providerID,
			AuthKind: string(providers.AuthAPIKey),
			Enabled:  true,
		})
	}
	meta := inst.Metadata()
	return s.database.CreateProvider(ctx, db.Provider{
		ID:       meta.ID,
		Name:     meta.Name,
		Tier:     string(meta.Tier),
		AuthKind: string(meta.Auth),
		Enabled:  true,
	})
}

// Add stores a new API-key account (key encrypted at rest) and builds
// its provider. plaintextKey is used only for this call.
func (s *Service) Add(ctx context.Context, row db.ProviderAccount, plaintextKey string) (*Account, error) {
	if row.ID == "" || row.ProviderID == "" {
		return nil, errors.New("accounts: account id and provider_id are required")
	}
	if plaintextKey == "" {
		return nil, errors.New("accounts: api key is required")
	}
	enc, err := crypto.Encrypt(s.key, []byte(plaintextKey))
	if err != nil {
		return nil, fmt.Errorf("accounts: encrypt key: %w", err)
	}
	row.APIKeyEncrypted = enc
	row.AuthKind = string(providers.AuthAPIKey)
	row.Enabled = true
	if err := s.ensureProviderRow(ctx, row.ProviderID); err != nil {
		return nil, err
	}
	if err := s.database.CreateAccount(ctx, row); err != nil {
		return nil, err
	}
	acct := &Account{ProviderAccount: row, DisabledModels: map[string]bool{}}
	acct.Provider, acct.BuildErr = s.build(ctx, row)
	s.mu.Lock()
	s.accounts[row.ID] = acct
	s.mu.Unlock()
	return acct, nil
}

// AddOAuth stores a new OAuth account (tokens encrypted at rest) and
// builds its provider with a TokenFn that reads the stored access
// token. Automatic token refresh is NOT wired in the Core slice: when
// the stored access token is expired the provider call fails with a
// clear "re-login required" error and the auth slice adds refresh.
func (s *Service) AddOAuth(ctx context.Context, row db.ProviderAccount, accessToken, refreshToken string, expiresAt time.Time) (*Account, error) {
	if row.ID == "" || row.ProviderID == "" {
		return nil, errors.New("accounts: account id and provider_id are required")
	}
	if accessToken == "" {
		return nil, errors.New("accounts: oauth access token is required")
	}
	encAccess, err := crypto.Encrypt(s.key, []byte(accessToken))
	if err != nil {
		return nil, fmt.Errorf("accounts: encrypt access token: %w", err)
	}
	var encRefresh []byte
	if refreshToken != "" {
		encRefresh, err = crypto.Encrypt(s.key, []byte(refreshToken))
		if err != nil {
			return nil, fmt.Errorf("accounts: encrypt refresh token: %w", err)
		}
	}
	row.APIKeyEncrypted = nil
	row.AuthKind = string(providers.AuthOAuth)
	row.Enabled = true
	if err := s.ensureProviderRow(ctx, row.ProviderID); err != nil {
		return nil, err
	}
	if err := s.database.CreateAccount(ctx, row); err != nil {
		return nil, err
	}
	tok := db.OAuthToken{
		AccountID:             row.ID,
		ProviderID:            row.ProviderID,
		AccessTokenEncrypted:  encAccess,
		RefreshTokenEncrypted: encRefresh,
		ExpiresAt:             expiresAt,
		TokenType:             "Bearer",
	}
	if err := s.database.UpsertOAuthToken(ctx, tok); err != nil {
		return nil, err
	}
	acct := &Account{ProviderAccount: row, DisabledModels: map[string]bool{}}
	acct.Provider, acct.BuildErr = s.build(ctx, row)
	s.mu.Lock()
	s.accounts[row.ID] = acct
	s.mu.Unlock()
	return acct, nil
}

// Remove deletes an account and its OAuth token, and drops it from the
// in-memory set.
func (s *Service) Remove(ctx context.Context, id string) error {
	if err := s.database.DeleteOAuthToken(ctx, id); err != nil {
		return err
	}
	if err := s.database.DeleteAccount(ctx, id); err != nil {
		return err
	}
	s.mu.Lock()
	delete(s.accounts, id)
	s.mu.Unlock()
	return nil
}

// SetEnabled switches an account on/off and persists it.
func (s *Service) SetEnabled(ctx context.Context, id string, enabled bool) error {
	acct := s.Get(id)
	if acct == nil {
		return fmt.Errorf("accounts: unknown account %q", id)
	}
	acct.Enabled = enabled
	return s.database.UpdateAccount(ctx, acct.ProviderAccount)
}

// SetModelEnabled switches one model on/off for one account and
// persists the disabled set in the settings KV
// (key "models:disabled:<accountID>", JSON list of model IDs).
func (s *Service) SetModelEnabled(ctx context.Context, accountID, modelID string, enabled bool) error {
	acct := s.Get(accountID)
	if acct == nil {
		return fmt.Errorf("accounts: unknown account %q", accountID)
	}
	s.mu.Lock()
	if enabled {
		delete(acct.DisabledModels, modelID)
	} else {
		acct.DisabledModels[modelID] = true
	}
	disabled := make([]string, 0, len(acct.DisabledModels))
	for m := range acct.DisabledModels {
		disabled = append(disabled, m)
	}
	s.mu.Unlock()
	sort.Strings(disabled)
	raw, err := json.Marshal(disabled)
	if err != nil {
		return err
	}
	return s.database.SetSetting(ctx, "models:disabled:"+accountID, string(raw))
}

func (s *Service) loadDisabledModels(ctx context.Context, acct *Account) {
	raw, found, err := s.database.GetSetting(ctx, "models:disabled:"+acct.ID)
	if err != nil || !found || raw == "" {
		return
	}
	var disabled []string
	if err := json.Unmarshal([]byte(raw), &disabled); err != nil {
		return
	}
	for _, m := range disabled {
		acct.DisabledModels[m] = true
	}
}

// SetProviderEndpoint stores the base URL (custom endpoint) for a
// provider, e.g. a local Ollama/LM Studio server. The next build of
// any account on that provider uses it.
func (s *Service) SetProviderEndpoint(ctx context.Context, providerID, baseURL string) error {
	if err := s.ensureProviderRow(ctx, providerID); err != nil {
		return err
	}
	row, err := s.database.GetProvider(ctx, providerID)
	if err != nil {
		return err
	}
	row.BaseURL = baseURL
	return s.database.UpdateProvider(ctx, row)
}

// build constructs the provider instance for one stored account.
// API-key accounts decrypt the key; OAuth accounts get a TokenFn that
// reads the stored access token on every call. The provider row's
// stored base URL / custom headers (custom providers) are passed
// through as the endpoint.
func (s *Service) build(ctx context.Context, row db.ProviderAccount) (providers.Provider, error) {
	cfg := providers.Config{}
	if provRow, err := s.database.GetProvider(ctx, row.ProviderID); err == nil {
		if provRow.BaseURL != "" {
			cfg.BaseURL = provRow.BaseURL
		} else if provRow.CustomEndpoint != "" {
			cfg.BaseURL = provRow.CustomEndpoint
		}
		if provRow.CustomHeaders != "" && provRow.CustomHeaders != "{}" {
			var headers map[string]string
			if err := json.Unmarshal([]byte(provRow.CustomHeaders), &headers); err == nil {
				cfg.Headers = headers
			}
		}
	}
	switch row.AuthKind {
	case string(providers.AuthAPIKey):
		if len(row.APIKeyEncrypted) == 0 {
			return nil, errors.New("account has no stored api key")
		}
		plain, err := crypto.Decrypt(s.key, row.APIKeyEncrypted)
		if err != nil {
			return nil, fmt.Errorf("decrypt api key: %w", err)
		}
		cfg.APIKey = string(plain)
	case string(providers.AuthOAuth):
		cfg.TokenFn = s.tokenFn(row.ID)
	case string(providers.AuthCookie):
		return nil, errors.New("cookie auth is not wired in the Core slice")
	default:
		// Local / none providers (custom endpoint without a key).
		if len(row.APIKeyEncrypted) > 0 {
			plain, err := crypto.Decrypt(s.key, row.APIKeyEncrypted)
			if err != nil {
				return nil, fmt.Errorf("decrypt api key: %w", err)
			}
			cfg.APIKey = string(plain)
		}
	}
	return s.registry.BuildFresh(row.ProviderID, cfg)
}

// tokenFn returns a TokenFn that reads the account's stored OAuth access
// token fresh on every call. Expired tokens fail loudly with a
// re-login message; auto-refresh lands in the auth slice.
func (s *Service) tokenFn(accountID string) func(ctx context.Context) (string, error) {
	return func(ctx context.Context) (string, error) {
		tok, err := s.database.GetOAuthToken(ctx, accountID)
		if err != nil {
			return "", fmt.Errorf("oauth token for %s: %w", accountID, err)
		}
		if !tok.ExpiresAt.IsZero() && time.Now().After(tok.ExpiresAt.Add(-5*time.Minute)) {
			return "", fmt.Errorf("oauth token for account %s is expired; please log in again (automatic refresh is not wired yet)", accountID)
		}
		plain, err := crypto.Decrypt(s.key, tok.AccessTokenEncrypted)
		if err != nil {
			return "", fmt.Errorf("decrypt oauth token: %w", err)
		}
		return string(plain), nil
	}
}
