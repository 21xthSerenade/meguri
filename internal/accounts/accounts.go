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
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/21xthSerenade/meguri/internal/crypto"
	"github.com/21xthSerenade/meguri/internal/db"
	"github.com/21xthSerenade/meguri/internal/oauth"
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

// ErrReauthRequired is returned by the OAuth token function when the
// stored access token is expired and cannot be refreshed: the
// provider has no refresh token on file, no automatic refresh is
// configured for it, or the provider rejected the refresh (revoked
// grant). Callers surface the message as-is: it tells the user, in
// plain language, to log in again instead of failing with a cryptic
// upstream 401.
var ErrReauthRequired = errors.New("oauth token expired and automatic refresh is not available for this provider; please log in again")

// Service owns the account set in memory, backed by SQLite.
type Service struct {
	database *db.DB
	registry *providers.Registry
	key      []byte // device key for AES-256-GCM

	mu       sync.RWMutex
	accounts map[string]*Account // by account ID

	// refresher builds the token client used to refresh one provider's
	// OAuth tokens (nil = no provider supports auto-refresh yet; every
	// expired token then reports ErrReauthRequired). Set with
	// SetRefresher at startup; serve3 wires Claude Code + Gemini.
	refresherMu sync.Mutex
	refresher   func(ctx context.Context, providerID string) (*oauth.TokenClient, error)
	// refreshMu serializes refreshes per account: concurrent chat
	// requests on an expired token must refresh once, not N times.
	refreshMu  sync.Mutex
	refreshing map[string]*sync.Mutex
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
		database:   database,
		registry:   registry,
		key:        key,
		accounts:   make(map[string]*Account),
		refreshing: make(map[string]*sync.Mutex),
	}, nil
}

// SetRefresher installs the function that builds a provider's token
// client for OAuth refresh. A nil refresher (the default) means no
// provider refreshes automatically and every expired token reports
// ErrReauthRequired. The function is called with the registry
// provider id (e.g. "claudecode", "gemini") and must return an error for
// providers without a known token endpoint.
func (s *Service) SetRefresher(fn func(ctx context.Context, providerID string) (*oauth.TokenClient, error)) {
	s.refresherMu.Lock()
	defer s.refresherMu.Unlock()
	s.refresher = fn
}

// OAuthClientConfig is a BYO OAuth client for one provider (Gemini,
// GitHub Models): the client id the user registered with the
// provider, plus its client secret when the provider issued one.
// The id is public (it goes in authorize URLs); the secret is
// encrypted at rest with the device key and is never returned by
// GetOAuthClientConfig — callers that need it for a token exchange
// use OAuthClientSecret.
type OAuthClientConfig struct {
	ClientID     string
	ClientSecret string // plaintext, only ever held in memory
	Configured   bool
}

// BYOAuthProviders are the providers whose OAuth login needs a
// bring-your-own client id (no usable public client exists for the
// API lane Meguri calls): Gemini (generativelanguage lane) and
// GitHub Models (GitHub OAuth App).
var BYOAuthProviders = map[string]bool{"gemini": true, "githubmodels": true}

// oauthClientSettingKeys are the settings-KV keys for a provider's
// BYO OAuth client. The secret value is base64(AES-256-GCM
// ciphertext); the id is stored in the clear (public).
func oauthClientSettingKeys(providerID string) (idKey, secretKey string) {
	return "oauth:" + providerID + ":client_id", "oauth:" + providerID + ":client_secret"
}

// SetOAuthClientConfig stores a BYO OAuth client for a provider,
// from the dashboard (Add Account > OAuth > setup) instead of
// meguri.yaml. An empty secret clears a previously stored one.
func (s *Service) SetOAuthClientConfig(ctx context.Context, providerID, clientID, clientSecret string) error {
	providerID = strings.TrimSpace(providerID)
	clientID = strings.TrimSpace(clientID)
	if !BYOAuthProviders[providerID] {
		return fmt.Errorf("accounts: provider %q does not take a bring-your-own OAuth client", providerID)
	}
	if clientID == "" {
		return errors.New("accounts: oauth client id is required")
	}
	idKey, secretKey := oauthClientSettingKeys(providerID)
	if err := s.database.SetSetting(ctx, idKey, clientID); err != nil {
		return fmt.Errorf("accounts: store oauth client id: %w", err)
	}
	if strings.TrimSpace(clientSecret) == "" {
		_ = s.database.DeleteSetting(ctx, secretKey)
		return nil
	}
	enc, err := crypto.Encrypt(s.key, []byte(clientSecret))
	if err != nil {
		return fmt.Errorf("accounts: encrypt oauth client secret: %w", err)
	}
	if err := s.database.SetSetting(ctx, secretKey, base64.StdEncoding.EncodeToString(enc)); err != nil {
		return fmt.Errorf("accounts: store oauth client secret: %w", err)
	}
	return nil
}

// GetOAuthClientConfig reads a BYO OAuth client id (from the
// dashboard setup or, equivalently, what serve3 loaded from
// meguri.yaml into the API layer). Configured is false when no id
// is stored. The secret is never returned here; use
// OAuthClientSecret when a token exchange needs it.
func (s *Service) GetOAuthClientConfig(ctx context.Context, providerID string) (OAuthClientConfig, error) {
	idKey, _ := oauthClientSettingKeys(strings.TrimSpace(providerID))
	id, found, err := s.database.GetSetting(ctx, idKey)
	if err != nil {
		return OAuthClientConfig{}, fmt.Errorf("accounts: read oauth client id: %w", err)
	}
	if !found || strings.TrimSpace(id) == "" {
		return OAuthClientConfig{}, nil
	}
	return OAuthClientConfig{ClientID: id, Configured: true}, nil
}

// OAuthClientSecret decrypts a stored BYO OAuth client secret.
// It returns ("", nil) when no secret was stored (public clients
// exchange with PKCE alone).
func (s *Service) OAuthClientSecret(ctx context.Context, providerID string) (string, error) {
	_, secretKey := oauthClientSettingKeys(strings.TrimSpace(providerID))
	raw, found, err := s.database.GetSetting(ctx, secretKey)
	if err != nil {
		return "", fmt.Errorf("accounts: read oauth client secret: %w", err)
	}
	if !found || strings.TrimSpace(raw) == "" {
		return "", nil
	}
	enc, err := base64.StdEncoding.DecodeString(raw)
	if err != nil {
		return "", fmt.Errorf("accounts: decode oauth client secret: %w", err)
	}
	plain, err := crypto.Decrypt(s.key, enc)
	if err != nil {
		return "", fmt.Errorf("accounts: decrypt oauth client secret: %w", err)
	}
	return string(plain), nil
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
// B08: the custom provider (Ollama / LM Studio / own server) may be
// added WITHOUT an API key: a keyless local endpoint is its main use
// case, and the shared client already allows credential-less requests
// (OptionalAuth). Such an account is stored with AuthKind "none".
func (s *Service) Add(ctx context.Context, row db.ProviderAccount, plaintextKey string) (*Account, error) {
	if row.ID == "" || row.ProviderID == "" {
		return nil, errors.New("accounts: account id and provider_id are required")
	}
	if plaintextKey == "" && row.ProviderID != "custom" {
		return nil, errors.New("accounts: api key is required")
	}
	if plaintextKey == "" {
		// Keyless custom account.
		row.APIKeyEncrypted = nil
		row.AuthKind = "none"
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
// token. Expired tokens are refreshed automatically where the provider
// supports it (see tokenFn); where it does not, the provider call
// fails with ErrReauthRequired and its honest "log in again" message.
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

// ValidThinkingLevels are the Thinking levels (B05).
var ValidThinkingLevels = map[string]bool{"": true, "low": true, "medium": true, "high": true}

// ValidateThinkingLevel reports whether level is a legal Thinking level.
func ValidateThinkingLevel(level string) bool { return ValidThinkingLevels[level] }

// SetNickname renames an account (B03: edit nickname).
func (s *Service) SetNickname(ctx context.Context, id, nickname string) error {
	acct := s.Get(id)
	if acct == nil {
		return fmt.Errorf("accounts: unknown account %q", id)
	}
	acct.Nickname = nickname
	return s.database.UpdateAccount(ctx, acct.ProviderAccount)
}

// SetDefaultModel stores the per-account default model (B04). Empty
// clears it (back to the provider's first chat model). The model must
// be one the account's provider lists, when the provider is built.
func (s *Service) SetDefaultModel(ctx context.Context, id, model string) error {
	acct := s.Get(id)
	if acct == nil {
		return fmt.Errorf("accounts: unknown account %q", id)
	}
	if model != "" && acct.Provider != nil {
		found := false
		for _, m := range acct.Provider.Models() {
			if m.ID == model {
				found = true
				break
			}
		}
		if !found {
			return fmt.Errorf("accounts: model %q is not offered by provider %q", model, acct.ProviderID)
		}
	}
	acct.DefaultModel = model
	return s.database.UpdateAccount(ctx, acct.ProviderAccount)
}

// SetThinkingLevel stores the per-account Thinking level (B05).
func (s *Service) SetThinkingLevel(ctx context.Context, id, level string) error {
	if !ValidateThinkingLevel(level) {
		return fmt.Errorf("accounts: thinking level %q must be low, medium, high or empty", level)
	}
	acct := s.Get(id)
	if acct == nil {
		return fmt.Errorf("accounts: unknown account %q", id)
	}
	acct.ThinkingLevel = level
	return s.database.UpdateAccount(ctx, acct.ProviderAccount)
}

// SetManualQuota stores a user-entered token limit for an account
// (B12: providers with no quota API). limit <= 0 clears it. resetAt
// is the RFC3339 reset time, "" when unknown.
func (s *Service) SetManualQuota(ctx context.Context, id string, limit int64, resetAt string) error {
	if limit < 0 {
		return fmt.Errorf("accounts: manual quota limit must be >= 0")
	}
	acct := s.Get(id)
	if acct == nil {
		return fmt.Errorf("accounts: unknown account %q", id)
	}
	acct.ManualQuotaLimit = limit
	acct.ManualQuotaReset = resetAt
	return s.database.UpdateAccount(ctx, acct.ProviderAccount)
}

// ThinkingFor returns the Thinking level that applies to an account:
// the per-account level first, then the provider-level level (B05).
// Empty means unset (no Thinking sent upstream).
func (s *Service) ThinkingFor(ctx context.Context, accountID string) string {
	acct := s.Get(accountID)
	if acct == nil {
		return ""
	}
	if acct.ThinkingLevel != "" {
		return acct.ThinkingLevel
	}
	if row, err := s.database.GetProvider(ctx, acct.ProviderID); err == nil {
		return row.ThinkingLevel
	}
	return ""
}

// SetProviderAdvanced saves the provider Advanced settings (B05):
// custom endpoint, custom headers and the provider-level Thinking
// level. Empty endpoint/headers clear them. The next build of any
// account on this provider uses the new endpoint/headers.
func (s *Service) SetProviderAdvanced(ctx context.Context, providerID, endpoint string, headers map[string]string, thinking string) error {
	if !ValidateThinkingLevel(thinking) {
		return fmt.Errorf("accounts: thinking level %q must be low, medium, high or empty", thinking)
	}
	if err := s.ensureProviderRow(ctx, providerID); err != nil {
		return err
	}
	row, err := s.database.GetProvider(ctx, providerID)
	if err != nil {
		return err
	}
	row.CustomEndpoint = endpoint
	if endpoint != "" {
		row.BaseURL = endpoint
	}
	raw := "{}"
	if len(headers) > 0 {
		b, err := json.Marshal(headers)
		if err != nil {
			return err
		}
		raw = string(b)
	}
	row.CustomHeaders = raw
	row.ThinkingLevel = thinking
	return s.database.UpdateProvider(ctx, row)
}

// SetProviderDisabled implements Advanced > Disable All (B05): it
// switches the provider row off AND every account on it off, so
// nothing on that provider can serve. Re-enabling the provider via
// SetProviderDisabled(false) restores the provider row only;
// accounts stay off until individually re-enabled, so Disable All
// can never silently re-enable an account the user switched off.
func (s *Service) SetProviderDisabled(ctx context.Context, providerID string, disabled bool) error {
	if err := s.ensureProviderRow(ctx, providerID); err != nil {
		return err
	}
	row, err := s.database.GetProvider(ctx, providerID)
	if err != nil {
		return err
	}
	row.Enabled = !disabled
	if err := s.database.UpdateProvider(ctx, row); err != nil {
		return err
	}
	if disabled {
		for _, a := range s.ForProvider(providerID) {
			if a.Enabled {
				a.Enabled = false
				_ = s.database.UpdateAccount(ctx, a.ProviderAccount)
			}
		}
	}
	return nil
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
// token fresh on every call. A token inside its 5-minute early-refresh
// window is refreshed automatically when the provider supports it
// (refresh token on file + a refresher configured for the provider):
// the new tokens are stored and the fresh access token is returned.
// When refresh is impossible — no refresh token, no refresher for the
// provider, or the provider rejects the refresh — it returns
// ErrReauthRequired, an honest "log in again" instead of a bare 401.
// Refreshes for one account are serialized, and the stored token is
// re-read under the lock, so concurrent requests refresh once.
func (s *Service) tokenFn(accountID string) func(ctx context.Context) (string, error) {
	return func(ctx context.Context) (string, error) {
		tok, err := s.database.GetOAuthToken(ctx, accountID)
		if err != nil {
			return "", fmt.Errorf("oauth token for %s: %w", accountID, err)
		}
		if tok.ExpiresAt.IsZero() || time.Now().Before(tok.ExpiresAt.Add(-5*time.Minute)) {
			plain, err := crypto.Decrypt(s.key, tok.AccessTokenEncrypted)
			if err != nil {
				return "", fmt.Errorf("decrypt oauth token: %w", err)
			}
			return string(plain), nil
		}
		return s.refreshToken(ctx, accountID)
	}
}

// refreshToken swaps a stored refresh token for a new access token and
// persists the result. The caller (tokenFn) already established the
// token is expired or about to be.
func (s *Service) refreshToken(ctx context.Context, accountID string) (string, error) {
	mu := s.refreshLockFor(accountID)
	mu.Lock()
	defer mu.Unlock()

	// Re-read under the lock: another request may have refreshed
	// while this one waited.
	tok, err := s.database.GetOAuthToken(ctx, accountID)
	if err != nil {
		return "", fmt.Errorf("oauth token for %s: %w", accountID, err)
	}
	if tok.ExpiresAt.IsZero() || time.Now().Before(tok.ExpiresAt.Add(-5*time.Minute)) {
		plain, err := crypto.Decrypt(s.key, tok.AccessTokenEncrypted)
		if err != nil {
			return "", fmt.Errorf("decrypt oauth token: %w", err)
		}
		return string(plain), nil
	}
	if len(tok.RefreshTokenEncrypted) == 0 {
		return "", fmt.Errorf("account %s: %w (this login never issued a refresh token)", accountID, ErrReauthRequired)
	}
	s.refresherMu.Lock()
	refresher := s.refresher
	s.refresherMu.Unlock()
	if refresher == nil {
		return "", fmt.Errorf("account %s: %w", accountID, ErrReauthRequired)
	}
	client, err := refresher(ctx, tok.ProviderID)
	if err != nil {
		return "", fmt.Errorf("account %s: %w (%s)", accountID, ErrReauthRequired, err)
	}
	refreshToken, err := crypto.Decrypt(s.key, tok.RefreshTokenEncrypted)
	if err != nil {
		return "", fmt.Errorf("decrypt oauth refresh token: %w", err)
	}
	resp, err := client.Refresh(ctx, string(refreshToken))
	if err != nil {
		if oauth.IsInvalidGrant(err) {
			return "", fmt.Errorf("account %s: %w (the provider rejected the refresh token — it was revoked or expired)", accountID, ErrReauthRequired)
		}
		return "", fmt.Errorf("oauth refresh for account %s: %w", accountID, err)
	}
	encAccess, err := crypto.Encrypt(s.key, []byte(resp.AccessToken))
	if err != nil {
		return "", fmt.Errorf("accounts: encrypt refreshed access token: %w", err)
	}
	newTok := tok
	newTok.AccessTokenEncrypted = encAccess
	if resp.RefreshToken != "" {
		encRefresh, err := crypto.Encrypt(s.key, []byte(resp.RefreshToken))
		if err != nil {
			return "", fmt.Errorf("accounts: encrypt refreshed refresh token: %w", err)
		}
		newTok.RefreshTokenEncrypted = encRefresh
	}
	expiresIn := resp.ExpiresIn
	if expiresIn <= 0 {
		expiresIn = 3600
	}
	newTok.ExpiresAt = time.Now().Add(time.Duration(expiresIn) * time.Second)
	if err := s.database.UpsertOAuthToken(ctx, newTok); err != nil {
		return "", fmt.Errorf("accounts: store refreshed token: %w", err)
	}
	return resp.AccessToken, nil
}

// refreshLockFor returns the per-account mutex used to serialize
// refreshes (created on first use).
func (s *Service) refreshLockFor(accountID string) *sync.Mutex {
	s.refreshMu.Lock()
	defer s.refreshMu.Unlock()
	mu, ok := s.refreshing[accountID]
	if !ok {
		mu = &sync.Mutex{}
		s.refreshing[accountID] = mu
	}
	return mu
}

// APIKey returns the decrypted API key for an API-key account, for
// callers that must talk to the provider's own quota/usage endpoint
// on the account's behalf (B12 live quota fetch). The plaintext is
// used only for that call and is never logged or returned to the API.
// OAuth and keyless accounts have no API key: ErrNoAPIKey.
var ErrNoAPIKey = errors.New("accounts: account has no api key")

// APIKeyFor returns the decrypted API key for one account.
func (s *Service) APIKeyFor(ctx context.Context, id string) (string, error) {
	acct := s.Get(id)
	if acct == nil {
		return "", fmt.Errorf("accounts: unknown account %q", id)
	}
	if len(acct.APIKeyEncrypted) == 0 {
		return "", ErrNoAPIKey
	}
	plain, err := crypto.Decrypt(s.key, acct.APIKeyEncrypted)
	if err != nil {
		return "", fmt.Errorf("decrypt api key: %w", err)
	}
	return string(plain), nil
}

// ProviderRow returns the stored provider row (endpoint, headers,
// Thinking level, enabled flag) for a provider id.
func (s *Service) ProviderRow(ctx context.Context, providerID string) (db.Provider, error) {
	return s.database.GetProvider(ctx, providerID)
}
