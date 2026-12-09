// Backup helpers: whole-table reads/writes used by the Auth/Sync slice
// to build and apply an encrypted backup snapshot (see internal/auth).
// These move rows only; encryption and the snapshot format live there.
package db

import (
	"context"
	"fmt"
)

// ListAllAccounts returns every stored provider account, any provider.
func (d *DB) ListAllAccounts(ctx context.Context) ([]ProviderAccount, error) {
	rows, err := d.sql.QueryContext(ctx, `
		SELECT id, provider_id, name, email, nickname, auth_kind, api_key_encrypted, enabled, round_robin_order, created_at, updated_at
		FROM provider_accounts ORDER BY provider_id, round_robin_order, id`)
	if err != nil {
		return nil, fmt.Errorf("db: list all accounts: %w", err)
	}
	defer rows.Close()
	out := []ProviderAccount{}
	for rows.Next() {
		var a ProviderAccount
		var enabled int
		var created, updated string
		if err := rows.Scan(&a.ID, &a.ProviderID, &a.Name, &a.Email, &a.Nickname, &a.AuthKind, &a.APIKeyEncrypted, &enabled, &a.RoundRobinOrder, &created, &updated); err != nil {
			return nil, fmt.Errorf("db: scan account: %w", err)
		}
		a.Enabled = enabled != 0
		a.CreatedAt, a.UpdatedAt = parseTime(created), parseTime(updated)
		out = append(out, a)
	}
	return out, rows.Err()
}

// ListAllOAuthTokens returns every stored OAuth token pair.
func (d *DB) ListAllOAuthTokens(ctx context.Context) ([]OAuthToken, error) {
	rows, err := d.sql.QueryContext(ctx, `
		SELECT id, account_id, provider_id, access_token_encrypted, refresh_token_encrypted, expires_at, token_type, scope, created_at, updated_at
		FROM oauth_tokens ORDER BY account_id`)
	if err != nil {
		return nil, fmt.Errorf("db: list all oauth tokens: %w", err)
	}
	defer rows.Close()
	out := []OAuthToken{}
	for rows.Next() {
		var t OAuthToken
		var expires, created, updated string
		if err := rows.Scan(&t.ID, &t.AccountID, &t.ProviderID, &t.AccessTokenEncrypted, &t.RefreshTokenEncrypted, &expires, &t.TokenType, &t.Scope, &created, &updated); err != nil {
			return nil, fmt.Errorf("db: scan oauth token: %w", err)
		}
		t.ExpiresAt = parseTime(expires)
		t.CreatedAt, t.UpdatedAt = parseTime(created), parseTime(updated)
		out = append(out, t)
	}
	return out, rows.Err()
}

// Setting is one row of the settings KV table.
type Setting struct {
	Key   string
	Value string
}

// ListAllSettings returns every settings row.
func (d *DB) ListAllSettings(ctx context.Context) ([]Setting, error) {
	rows, err := d.sql.QueryContext(ctx, `SELECT key, value FROM settings ORDER BY key`)
	if err != nil {
		return nil, fmt.Errorf("db: list all settings: %w", err)
	}
	defer rows.Close()
	out := []Setting{}
	for rows.Next() {
		var s Setting
		if err := rows.Scan(&s.Key, &s.Value); err != nil {
			return nil, fmt.Errorf("db: scan setting: %w", err)
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// ListQuotaSnapshots returns every stored quota snapshot (one row per
// account): restores keep today's quota counters instead of
// restarting them at zero. The raw usage_events log is backed up too
// (last 90 days, see internal/auth), so a restore keeps the history
// the daily counters are computed from.
func (d *DB) ListQuotaSnapshots(ctx context.Context) ([]QuotaSnapshot, error) {
	rows, err := d.sql.QueryContext(ctx, `
		SELECT account_id, used_tokens, limit_tokens, percent, resets_at, created_at
		FROM quota_snapshots ORDER BY account_id`)
	if err != nil {
		return nil, fmt.Errorf("db: list quota snapshots: %w", err)
	}
	defer rows.Close()
	out := []QuotaSnapshot{}
	for rows.Next() {
		var s QuotaSnapshot
		var resets, created string
		if err := rows.Scan(&s.AccountID, &s.UsedTokens, &s.LimitTokens, &s.Percent, &resets, &created); err != nil {
			return nil, fmt.Errorf("db: scan quota snapshot: %w", err)
		}
		s.ResetsAt = parseTime(resets)
		s.CreatedAt = parseTime(created)
		out = append(out, s)
	}
	return out, rows.Err()
}

// MemoryRow is one row of the memories table, for backup/restore.
// (The memory service owns the domain logic; this is only the row.)
type MemoryRow struct {
	ID             string
	Kind           string
	Content        string
	Source         string
	SourceDetail   string
	Importance     float64
	Pinned         bool
	Status         string
	LastAccessedAt string
	CreatedAt      string
	UpdatedAt      string
}

// ListMemoryRows returns every memory row.
func (d *DB) ListMemoryRows(ctx context.Context) ([]MemoryRow, error) {
	rows, err := d.sql.QueryContext(ctx, `
		SELECT id, kind, content, source, source_detail, importance, pinned, status, last_accessed_at, created_at, updated_at
		FROM memories ORDER BY created_at`)
	if err != nil {
		return nil, fmt.Errorf("db: list memory rows: %w", err)
	}
	defer rows.Close()
	out := []MemoryRow{}
	for rows.Next() {
		var m MemoryRow
		var pinned int
		if err := rows.Scan(&m.ID, &m.Kind, &m.Content, &m.Source, &m.SourceDetail, &m.Importance, &pinned, &m.Status, &m.LastAccessedAt, &m.CreatedAt, &m.UpdatedAt); err != nil {
			return nil, fmt.Errorf("db: scan memory row: %w", err)
		}
		m.Pinned = pinned != 0
		out = append(out, m)
	}
	return out, rows.Err()
}

// UpsertMemoryRow inserts or replaces one memory row (restore is
// last-write-wins per row id; nothing is ever deleted by a restore).
func (d *DB) UpsertMemoryRow(ctx context.Context, m MemoryRow) error {
	if m.ID == "" {
		return fmt.Errorf("db: memory row id is required")
	}
	_, err := d.sql.ExecContext(ctx, `
		INSERT INTO memories (id, kind, content, source, source_detail, importance, pinned, status, last_accessed_at, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET kind = excluded.kind, content = excluded.content,
			source = excluded.source, source_detail = excluded.source_detail,
			importance = excluded.importance, pinned = excluded.pinned,
			status = excluded.status, last_accessed_at = excluded.last_accessed_at,
			created_at = excluded.created_at, updated_at = excluded.updated_at`,
		m.ID, m.Kind, m.Content, m.Source, m.SourceDetail, m.Importance, boolToInt(m.Pinned), m.Status, m.LastAccessedAt, m.CreatedAt, m.UpdatedAt)
	if err != nil {
		return fmt.Errorf("db: upsert memory row %q: %w", m.ID, err)
	}
	return nil
}

// ListLocalUsers returns every local user (single-user in practice;
// the list form keeps the backup honest about how many accounts it
// carries).
func (d *DB) ListLocalUsers(ctx context.Context) ([]LocalUser, error) {
	rows, err := d.sql.QueryContext(ctx, `
		SELECT id, name, email, password_hash, seed_phrase_encrypted, created_at, updated_at
		FROM local_users ORDER BY created_at`)
	if err != nil {
		return nil, fmt.Errorf("db: list local users: %w", err)
	}
	defer rows.Close()
	out := []LocalUser{}
	for rows.Next() {
		var u LocalUser
		var created, updated string
		if err := rows.Scan(&u.ID, &u.Name, &u.Email, &u.PasswordHash, &u.SeedPhraseEncrypted, &created, &updated); err != nil {
			return nil, fmt.Errorf("db: scan local user: %w", err)
		}
		u.CreatedAt, u.UpdatedAt = parseTime(created), parseTime(updated)
		out = append(out, u)
	}
	return out, rows.Err()
}
