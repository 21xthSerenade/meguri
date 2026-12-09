package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// ProviderAccount is one connected account on a provider
// (row in provider_accounts). The API key is stored encrypted
// (see internal/crypto); this package only moves the bytes.
type ProviderAccount struct {
	ID              string
	ProviderID      string
	Name            string
	Email           string
	Nickname        string
	AuthKind        string // api_key | oauth | cookie
	APIKeyEncrypted []byte // nil when the account uses OAuth
	Enabled         bool
	RoundRobinOrder int
	// DefaultModel is the per-account default model (B04). Empty
	// means "use the provider's first chat model".
	DefaultModel string
	// ThinkingLevel is low|medium|high|"" (B05). Empty means unset.
	ThinkingLevel string
	// ManualQuotaLimit is a user-entered token limit for providers
	// with no quota API (B12). 0 means no manual limit.
	ManualQuotaLimit int64
	// ManualQuotaReset is the RFC3339 reset time for the manual
	// limit, "" when unknown.
	ManualQuotaReset string
	CreatedAt        time.Time
	UpdatedAt        time.Time
}

// CreateAccount inserts an account. ID and ProviderID are required.
func (d *DB) CreateAccount(ctx context.Context, a ProviderAccount) error {
	if a.ID == "" || a.ProviderID == "" {
		return errors.New("db: account id and provider_id are required")
	}
	now := nowUTC()
	_, err := d.sql.ExecContext(ctx, `
		INSERT INTO provider_accounts (id, provider_id, name, email, nickname, auth_kind, api_key_encrypted, enabled, round_robin_order, default_model, thinking_level, manual_quota_limit, manual_quota_reset, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		a.ID, a.ProviderID, a.Name, a.Email, a.Nickname, a.AuthKind, a.APIKeyEncrypted, boolToInt(a.Enabled), a.RoundRobinOrder, a.DefaultModel, a.ThinkingLevel, a.ManualQuotaLimit, a.ManualQuotaReset, now, now)
	if err != nil {
		return fmt.Errorf("db: create account %q: %w", a.ID, err)
	}
	return nil
}

// GetAccount returns one account by id, or sql.ErrNoRows.
func (d *DB) GetAccount(ctx context.Context, id string) (ProviderAccount, error) {
	var a ProviderAccount
	var enabled int
	var created, updated string
	err := d.sql.QueryRowContext(ctx, `
		SELECT id, provider_id, name, email, nickname, auth_kind, api_key_encrypted, enabled, round_robin_order, default_model, thinking_level, manual_quota_limit, manual_quota_reset, created_at, updated_at
		FROM provider_accounts WHERE id = ?`, id).Scan(
		&a.ID, &a.ProviderID, &a.Name, &a.Email, &a.Nickname, &a.AuthKind, &a.APIKeyEncrypted, &enabled, &a.RoundRobinOrder, &a.DefaultModel, &a.ThinkingLevel, &a.ManualQuotaLimit, &a.ManualQuotaReset, &created, &updated)
	if err != nil {
		return ProviderAccount{}, fmt.Errorf("db: get account %q: %w", id, err)
	}
	a.Enabled = enabled != 0
	a.CreatedAt, a.UpdatedAt = parseTime(created), parseTime(updated)
	return a, nil
}

// ListAccounts returns all accounts for a provider, in round-robin order.
func (d *DB) ListAccounts(ctx context.Context, providerID string) ([]ProviderAccount, error) {
	rows, err := d.sql.QueryContext(ctx, `
		SELECT id, provider_id, name, email, nickname, auth_kind, api_key_encrypted, enabled, round_robin_order, default_model, thinking_level, manual_quota_limit, manual_quota_reset, created_at, updated_at
		FROM provider_accounts WHERE provider_id = ? ORDER BY round_robin_order, id`, providerID)
	if err != nil {
		return nil, fmt.Errorf("db: list accounts: %w", err)
	}
	defer rows.Close()
	out := []ProviderAccount{}
	for rows.Next() {
		var a ProviderAccount
		var enabled int
		var created, updated string
		if err := rows.Scan(&a.ID, &a.ProviderID, &a.Name, &a.Email, &a.Nickname, &a.AuthKind, &a.APIKeyEncrypted, &enabled, &a.RoundRobinOrder, &a.DefaultModel, &a.ThinkingLevel, &a.ManualQuotaLimit, &a.ManualQuotaReset, &created, &updated); err != nil {
			return nil, fmt.Errorf("db: scan account: %w", err)
		}
		a.Enabled = enabled != 0
		a.CreatedAt, a.UpdatedAt = parseTime(created), parseTime(updated)
		out = append(out, a)
	}
	return out, rows.Err()
}

// UpdateAccount overwrites an account's mutable fields.
func (d *DB) UpdateAccount(ctx context.Context, a ProviderAccount) error {
	res, err := d.sql.ExecContext(ctx, `
		UPDATE provider_accounts SET provider_id = ?, name = ?, email = ?, nickname = ?, auth_kind = ?,
			api_key_encrypted = ?, enabled = ?, round_robin_order = ?, default_model = ?, thinking_level = ?,
			manual_quota_limit = ?, manual_quota_reset = ?, updated_at = ? WHERE id = ?`,
		a.ProviderID, a.Name, a.Email, a.Nickname, a.AuthKind, a.APIKeyEncrypted, boolToInt(a.Enabled), a.RoundRobinOrder, a.DefaultModel, a.ThinkingLevel, a.ManualQuotaLimit, a.ManualQuotaReset, nowUTC(), a.ID)
	if err != nil {
		return fmt.Errorf("db: update account %q: %w", a.ID, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("db: update account %q: %w", a.ID, err)
	}
	if n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// DeleteAccount removes an account. Its OAuth tokens must be deleted
// first (foreign keys are enforced).
func (d *DB) DeleteAccount(ctx context.Context, id string) error {
	res, err := d.sql.ExecContext(ctx, `DELETE FROM provider_accounts WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("db: delete account %q: %w", id, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("db: delete account %q: %w", id, err)
	}
	if n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// OAuthToken is one stored OAuth token pair (row in oauth_tokens).
// Both tokens are stored encrypted; this package only moves the bytes.
type OAuthToken struct {
	ID                    string
	AccountID             string
	ProviderID            string
	AccessTokenEncrypted  []byte
	RefreshTokenEncrypted []byte
	ExpiresAt             time.Time
	TokenType             string
	Scope                 string
	CreatedAt             time.Time
	UpdatedAt             time.Time
}

// UpsertOAuthToken inserts or replaces the token row for an account
// (one token pair per account: the id is the account id).
func (d *DB) UpsertOAuthToken(ctx context.Context, t OAuthToken) error {
	if t.AccountID == "" || t.ProviderID == "" {
		return errors.New("db: oauth token account_id and provider_id are required")
	}
	if t.ID == "" {
		t.ID = t.AccountID
	}
	now := nowUTC()
	expires := ""
	if !t.ExpiresAt.IsZero() {
		expires = t.ExpiresAt.UTC().Format(time.RFC3339)
	}
	_, err := d.sql.ExecContext(ctx, `
		INSERT INTO oauth_tokens (id, account_id, provider_id, access_token_encrypted, refresh_token_encrypted, expires_at, token_type, scope, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET access_token_encrypted = excluded.access_token_encrypted,
			refresh_token_encrypted = excluded.refresh_token_encrypted, expires_at = excluded.expires_at,
			token_type = excluded.token_type, scope = excluded.scope, updated_at = excluded.updated_at`,
		t.ID, t.AccountID, t.ProviderID, t.AccessTokenEncrypted, t.RefreshTokenEncrypted, expires, t.TokenType, t.Scope, now, now)
	if err != nil {
		return fmt.Errorf("db: upsert oauth token for account %q: %w", t.AccountID, err)
	}
	return nil
}

// GetOAuthToken returns the token pair for an account, or sql.ErrNoRows.
func (d *DB) GetOAuthToken(ctx context.Context, accountID string) (OAuthToken, error) {
	var t OAuthToken
	var expires string
	var created, updated string
	err := d.sql.QueryRowContext(ctx, `
		SELECT id, account_id, provider_id, access_token_encrypted, refresh_token_encrypted, expires_at, token_type, scope, created_at, updated_at
		FROM oauth_tokens WHERE account_id = ?`, accountID).Scan(
		&t.ID, &t.AccountID, &t.ProviderID, &t.AccessTokenEncrypted, &t.RefreshTokenEncrypted, &expires, &t.TokenType, &t.Scope, &created, &updated)
	if err != nil {
		return OAuthToken{}, fmt.Errorf("db: get oauth token for account %q: %w", accountID, err)
	}
	t.ExpiresAt = parseTime(expires)
	t.CreatedAt, t.UpdatedAt = parseTime(created), parseTime(updated)
	return t, nil
}

// DeleteOAuthToken removes the token pair for an account.
func (d *DB) DeleteOAuthToken(ctx context.Context, accountID string) error {
	_, err := d.sql.ExecContext(ctx, `DELETE FROM oauth_tokens WHERE account_id = ?`, accountID)
	if err != nil {
		return fmt.Errorf("db: delete oauth token for account %q: %w", accountID, err)
	}
	return nil
}
