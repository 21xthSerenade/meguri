// Sync persistence (C24 incremental sync): long-lived sync
// credentials, peer records, delta ("since") queries, and
// timestamp-preserving restores.
//
// The delta queries are the "incremental" half: every synced table is
// read with updated_at / created_at > since, so a periodic sync only
// moves rows that changed. The Restore* methods are the conflict half:
// unlike Create*/Update* (which stamp nowUTC), they keep the row's
// original timestamps, so last-write-wins compares the real edit time
// on both devices instead of the receipt time — stamping now here
// would make every applied row look newer than it is and ping-pong it
// back on the next sync.
package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// SyncCredential is one long-lived sync credential issued by this
// device (row in sync_credentials). SecretEncrypted is the 32-byte
// sync secret encrypted with this device's device key; the secret
// itself is never stored or returned in plaintext.
type SyncCredential struct {
	ID              string
	UserID          string
	DeviceLabel     string
	SecretEncrypted []byte
	CreatedAt       time.Time
	LastUsedAt      time.Time
	RevokedAt       time.Time
}

// CreateSyncCredential inserts a credential row.
func (d *DB) CreateSyncCredential(ctx context.Context, c SyncCredential) error {
	if c.ID == "" || c.UserID == "" || len(c.SecretEncrypted) == 0 {
		return errors.New("db: sync credential id, user_id and secret are required")
	}
	_, err := d.sql.ExecContext(ctx, `
		INSERT INTO sync_credentials (id, user_id, device_label, secret_encrypted, created_at, last_used_at, revoked_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)`,
		c.ID, c.UserID, c.DeviceLabel, c.SecretEncrypted, nowUTC(), "", "")
	if err != nil {
		return fmt.Errorf("db: create sync credential %q: %w", c.ID, err)
	}
	return nil
}

// GetSyncCredential returns one credential by id, or sql.ErrNoRows.
func (d *DB) GetSyncCredential(ctx context.Context, id string) (SyncCredential, error) {
	var c SyncCredential
	var created, lastUsed, revoked string
	err := d.sql.QueryRowContext(ctx, `
		SELECT id, user_id, device_label, secret_encrypted, created_at, last_used_at, revoked_at
		FROM sync_credentials WHERE id = ?`, id).Scan(
		&c.ID, &c.UserID, &c.DeviceLabel, &c.SecretEncrypted, &created, &lastUsed, &revoked)
	if err != nil {
		return SyncCredential{}, fmt.Errorf("db: get sync credential %q: %w", id, err)
	}
	c.CreatedAt, c.LastUsedAt, c.RevokedAt = parseTime(created), parseTime(lastUsed), parseTime(revoked)
	return c, nil
}

// ListSyncCredentials returns every credential for a user, newest first.
func (d *DB) ListSyncCredentials(ctx context.Context, userID string) ([]SyncCredential, error) {
	rows, err := d.sql.QueryContext(ctx, `
		SELECT id, user_id, device_label, secret_encrypted, created_at, last_used_at, revoked_at
		FROM sync_credentials WHERE user_id = ? ORDER BY created_at DESC, rowid DESC`, userID)
	if err != nil {
		return nil, fmt.Errorf("db: list sync credentials: %w", err)
	}
	defer rows.Close()
	out := []SyncCredential{}
	for rows.Next() {
		var c SyncCredential
		var created, lastUsed, revoked string
		if err := rows.Scan(&c.ID, &c.UserID, &c.DeviceLabel, &c.SecretEncrypted, &created, &lastUsed, &revoked); err != nil {
			return nil, fmt.Errorf("db: scan sync credential: %w", err)
		}
		c.CreatedAt, c.LastUsedAt, c.RevokedAt = parseTime(created), parseTime(lastUsed), parseTime(revoked)
		out = append(out, c)
	}
	return out, rows.Err()
}

// TouchSyncCredential records a successful authenticated use.
func (d *DB) TouchSyncCredential(ctx context.Context, id string) error {
	_, err := d.sql.ExecContext(ctx, `UPDATE sync_credentials SET last_used_at = ? WHERE id = ?`, nowUTC(), id)
	if err != nil {
		return fmt.Errorf("db: touch sync credential %q: %w", id, err)
	}
	return nil
}

// RevokeSyncCredential marks a credential revoked. It returns
// sql.ErrNoRows when the id does not exist.
func (d *DB) RevokeSyncCredential(ctx context.Context, id string) error {
	res, err := d.sql.ExecContext(ctx, `UPDATE sync_credentials SET revoked_at = ? WHERE id = ? AND revoked_at = ''`, nowUTC(), id)
	if err != nil {
		return fmt.Errorf("db: revoke sync credential %q: %w", id, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("db: revoke sync credential %q: %w", id, err)
	}
	if n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// SyncPeer is one peer this device syncs with (row in sync_peers):
// the origin to call, the credential to present, and the pull/push
// watermarks. SecretEncrypted is the credential secret encrypted
// with this device's device key.
type SyncPeer struct {
	CredentialID    string
	UserID          string
	Origin          string
	DeviceLabel     string
	SecretEncrypted []byte
	CreatedAt       time.Time
	LastPullAt      time.Time
	LastPushAt      time.Time
	LastSyncAt      time.Time
	LastError       string
}

// UpsertSyncPeer inserts or replaces a peer row (one row per
// credential id; re-pairing with the same credential refreshes it).
func (d *DB) UpsertSyncPeer(ctx context.Context, p SyncPeer) error {
	if p.CredentialID == "" || p.UserID == "" || p.Origin == "" || len(p.SecretEncrypted) == 0 {
		return errors.New("db: sync peer credential_id, user_id, origin and secret are required")
	}
	_, err := d.sql.ExecContext(ctx, `
		INSERT INTO sync_peers (credential_id, user_id, origin, device_label, secret_encrypted, created_at, last_pull_at, last_push_at, last_sync_at, last_error)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(credential_id) DO UPDATE SET user_id = excluded.user_id, origin = excluded.origin,
			device_label = excluded.device_label, secret_encrypted = excluded.secret_encrypted`,
		p.CredentialID, p.UserID, p.Origin, p.DeviceLabel, p.SecretEncrypted,
		nowUTC(), formatTimeOrEmpty(p.LastPullAt), formatTimeOrEmpty(p.LastPushAt),
		formatTimeOrEmpty(p.LastSyncAt), p.LastError)
	if err != nil {
		return fmt.Errorf("db: upsert sync peer %q: %w", p.CredentialID, err)
	}
	return nil
}

// GetSyncPeer returns one peer by credential id, or sql.ErrNoRows.
func (d *DB) GetSyncPeer(ctx context.Context, credentialID string) (SyncPeer, error) {
	var p SyncPeer
	var created, lastPull, lastPush, lastSync string
	err := d.sql.QueryRowContext(ctx, `
		SELECT credential_id, user_id, origin, device_label, secret_encrypted, created_at, last_pull_at, last_push_at, last_sync_at, last_error
		FROM sync_peers WHERE credential_id = ?`, credentialID).Scan(
		&p.CredentialID, &p.UserID, &p.Origin, &p.DeviceLabel, &p.SecretEncrypted,
		&created, &lastPull, &lastPush, &lastSync, &p.LastError)
	if err != nil {
		return SyncPeer{}, fmt.Errorf("db: get sync peer %q: %w", credentialID, err)
	}
	p.CreatedAt = parseTime(created)
	p.LastPullAt, p.LastPushAt, p.LastSyncAt = parseTime(lastPull), parseTime(lastPush), parseTime(lastSync)
	return p, nil
}

// ListSyncPeers returns every peer this device syncs with.
func (d *DB) ListSyncPeers(ctx context.Context) ([]SyncPeer, error) {
	rows, err := d.sql.QueryContext(ctx, `
		SELECT credential_id, user_id, origin, device_label, secret_encrypted, created_at, last_pull_at, last_push_at, last_sync_at, last_error
		FROM sync_peers ORDER BY created_at, rowid`)
	if err != nil {
		return nil, fmt.Errorf("db: list sync peers: %w", err)
	}
	defer rows.Close()
	out := []SyncPeer{}
	for rows.Next() {
		var p SyncPeer
		var created, lastPull, lastPush, lastSync string
		if err := rows.Scan(&p.CredentialID, &p.UserID, &p.Origin, &p.DeviceLabel, &p.SecretEncrypted,
			&created, &lastPull, &lastPush, &lastSync, &p.LastError); err != nil {
			return nil, fmt.Errorf("db: scan sync peer: %w", err)
		}
		p.CreatedAt = parseTime(created)
		p.LastPullAt, p.LastPushAt, p.LastSyncAt = parseTime(lastPull), parseTime(lastPush), parseTime(lastSync)
		out = append(out, p)
	}
	return out, rows.Err()
}

// UpdateSyncPeerProgress records watermarks / last error after a
// sync attempt. Empty times leave the stored value untouched when
// the caller passes the zero time through formatTimeOrEmpty... no:
// this method always writes all four fields, so callers pass the
// current stored values for fields they do not want to change.
func (d *DB) UpdateSyncPeerProgress(ctx context.Context, credentialID string, lastPull, lastPush, lastSync time.Time, lastError string) error {
	res, err := d.sql.ExecContext(ctx, `
		UPDATE sync_peers SET last_pull_at = ?, last_push_at = ?, last_sync_at = ?, last_error = ?
		WHERE credential_id = ?`,
		formatTimeOrEmpty(lastPull), formatTimeOrEmpty(lastPush), formatTimeOrEmpty(lastSync), lastError, credentialID)
	if err != nil {
		return fmt.Errorf("db: update sync peer %q: %w", credentialID, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("db: update sync peer %q: %w", credentialID, err)
	}
	if n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// DeleteSyncPeer forgets a peer (the credential on the other device
// stays valid until revoked there; forgetting only stops this device
// from calling it).
func (d *DB) DeleteSyncPeer(ctx context.Context, credentialID string) error {
	res, err := d.sql.ExecContext(ctx, `DELETE FROM sync_peers WHERE credential_id = ?`, credentialID)
	if err != nil {
		return fmt.Errorf("db: delete sync peer %q: %w", credentialID, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("db: delete sync peer %q: %w", credentialID, err)
	}
	if n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

func formatTimeOrEmpty(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

// sinceStr turns a watermark into the SQL comparison value: "" means
// "everything" (updated_at > ” is true for every stored timestamp).
func sinceStr(since time.Time) string {
	if since.IsZero() {
		return ""
	}
	return since.UTC().Format(time.RFC3339)
}

// SettingDelta is one settings row with its edit time, for delta sync.
type SettingDelta struct {
	Key       string
	Value     string
	UpdatedAt string
}

// GetSettingRow returns a setting's value + updated_at.
func (d *DB) GetSettingRow(ctx context.Context, key string) (value, updatedAt string, found bool, err error) {
	err = d.sql.QueryRowContext(ctx, `SELECT value, updated_at FROM settings WHERE key = ?`, key).Scan(&value, &updatedAt)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return "", "", false, nil
		}
		return "", "", false, fmt.Errorf("db: get setting %q: %w", key, err)
	}
	return value, updatedAt, true, nil
}

// ListSettingsSince returns settings changed after since.
func (d *DB) ListSettingsSince(ctx context.Context, since time.Time) ([]SettingDelta, error) {
	rows, err := d.sql.QueryContext(ctx, `SELECT key, value, updated_at FROM settings WHERE updated_at > ? ORDER BY key`, sinceStr(since))
	if err != nil {
		return nil, fmt.Errorf("db: list settings since: %w", err)
	}
	defer rows.Close()
	out := []SettingDelta{}
	for rows.Next() {
		var s SettingDelta
		if err := rows.Scan(&s.Key, &s.Value, &s.UpdatedAt); err != nil {
			return nil, fmt.Errorf("db: scan setting: %w", err)
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// ListProvidersSince returns providers changed after since.
func (d *DB) ListProvidersSince(ctx context.Context, since time.Time) ([]Provider, error) {
	rows, err := d.sql.QueryContext(ctx, `
		SELECT id, name, tier, auth_kind, base_url, custom_endpoint, custom_headers, enabled, thinking_level, created_at, updated_at
		FROM providers WHERE updated_at > ? ORDER BY id`, sinceStr(since))
	if err != nil {
		return nil, fmt.Errorf("db: list providers since: %w", err)
	}
	defer rows.Close()
	out := []Provider{}
	for rows.Next() {
		var p Provider
		var enabled int
		var created, updated string
		if err := rows.Scan(&p.ID, &p.Name, &p.Tier, &p.AuthKind, &p.BaseURL, &p.CustomEndpoint, &p.CustomHeaders, &enabled, &p.ThinkingLevel, &created, &updated); err != nil {
			return nil, fmt.Errorf("db: scan provider: %w", err)
		}
		p.Enabled = enabled != 0
		p.CreatedAt, p.UpdatedAt = parseTime(created), parseTime(updated)
		out = append(out, p)
	}
	return out, rows.Err()
}

// ListAccountsSince returns provider accounts changed after since.
func (d *DB) ListAccountsSince(ctx context.Context, since time.Time) ([]ProviderAccount, error) {
	rows, err := d.sql.QueryContext(ctx, `
		SELECT id, provider_id, name, email, nickname, auth_kind, api_key_encrypted, enabled, round_robin_order, default_model, thinking_level, manual_quota_limit, manual_quota_reset, created_at, updated_at
		FROM provider_accounts WHERE updated_at > ? ORDER BY id`, sinceStr(since))
	if err != nil {
		return nil, fmt.Errorf("db: list accounts since: %w", err)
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

// ListTokensSince returns OAuth tokens changed after since.
func (d *DB) ListTokensSince(ctx context.Context, since time.Time) ([]OAuthToken, error) {
	rows, err := d.sql.QueryContext(ctx, `
		SELECT id, account_id, provider_id, access_token_encrypted, refresh_token_encrypted, expires_at, token_type, scope, created_at, updated_at
		FROM oauth_tokens WHERE updated_at > ? ORDER BY account_id`, sinceStr(since))
	if err != nil {
		return nil, fmt.Errorf("db: list oauth tokens since: %w", err)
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

// ListBudgetsSince returns budgets changed after since.
func (d *DB) ListBudgetsSince(ctx context.Context, since time.Time) ([]Budget, error) {
	rows, err := d.sql.QueryContext(ctx, `
		SELECT id, name, scope, provider_id, amount, currency, period, created_at, updated_at
		FROM budgets WHERE updated_at > ? ORDER BY id`, sinceStr(since))
	if err != nil {
		return nil, fmt.Errorf("db: list budgets since: %w", err)
	}
	defer rows.Close()
	out := []Budget{}
	for rows.Next() {
		var b Budget
		var created, updated string
		if err := rows.Scan(&b.ID, &b.Name, &b.Scope, &b.ProviderID, &b.Amount, &b.Currency, &b.Period, &created, &updated); err != nil {
			return nil, fmt.Errorf("db: scan budget: %w", err)
		}
		b.CreatedAt, b.UpdatedAt = parseTime(created), parseTime(updated)
		out = append(out, b)
	}
	return out, rows.Err()
}

// ListMemoryRowsSince returns memory rows changed after since.
func (d *DB) ListMemoryRowsSince(ctx context.Context, since time.Time) ([]MemoryRow, error) {
	rows, err := d.sql.QueryContext(ctx, `
		SELECT id, kind, content, source, source_detail, importance, pinned, status, last_accessed_at, created_at, updated_at
		FROM memories WHERE updated_at > ? ORDER BY created_at`, sinceStr(since))
	if err != nil {
		return nil, fmt.Errorf("db: list memories since: %w", err)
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

// ListChatsSince returns chats changed after since.
func (d *DB) ListChatsSince(ctx context.Context, since time.Time) ([]Chat, error) {
	rows, err := d.sql.QueryContext(ctx, `
		SELECT id, title, folder, model, agent_mode, incognito, created_at, updated_at
		FROM chats WHERE updated_at > ? ORDER BY updated_at, rowid`, sinceStr(since))
	if err != nil {
		return nil, fmt.Errorf("db: list chats since: %w", err)
	}
	defer rows.Close()
	out := []Chat{}
	for rows.Next() {
		var c Chat
		var incognito int
		var created, updated string
		if err := rows.Scan(&c.ID, &c.Title, &c.Folder, &c.Model, &c.AgentMode, &incognito, &created, &updated); err != nil {
			return nil, fmt.Errorf("db: scan chat: %w", err)
		}
		c.Incognito = incognito != 0
		c.CreatedAt, c.UpdatedAt = parseTime(created), parseTime(updated)
		out = append(out, c)
	}
	return out, rows.Err()
}

// ListMessagesSince returns messages created after since, oldest first.
// Messages are append-only (no updated_at), so created_at is the delta key.
func (d *DB) ListMessagesSince(ctx context.Context, since time.Time) ([]ChatMessage, error) {
	rows, err := d.sql.QueryContext(ctx, `
		SELECT id, chat_id, role, content, provider, account_id, model, attachments, pinned, prompt_tokens, completion_tokens, total_tokens, quota_percent, created_at
		FROM messages WHERE created_at > ? ORDER BY created_at, rowid`, sinceStr(since))
	if err != nil {
		return nil, fmt.Errorf("db: list messages since: %w", err)
	}
	defer rows.Close()
	out := []ChatMessage{}
	for rows.Next() {
		var m ChatMessage
		var pinned int
		var attJSON, created string
		if err := rows.Scan(&m.ID, &m.ChatID, &m.Role, &m.Content, &m.Provider, &m.AccountID, &m.Model, &attJSON, &pinned, &m.PromptTokens, &m.CompletionTokens, &m.TotalTokens, &m.QuotaPercent, &created); err != nil {
			return nil, fmt.Errorf("db: scan message: %w", err)
		}
		m.Pinned = pinned != 0
		m.CreatedAt = parseTime(created)
		if attJSON != "" {
			if err := json.Unmarshal([]byte(attJSON), &m.Attachments); err != nil {
				return nil, fmt.Errorf("db: unmarshal message attachments: %w", err)
			}
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// ListAttachmentsSince returns attachments created after since.
func (d *DB) ListAttachmentsSince(ctx context.Context, since time.Time) ([]Attachment, error) {
	rows, err := d.sql.QueryContext(ctx, `
		SELECT id, chat_id, message_id, filename, mime, size, path, text_extract, created_at
		FROM attachments WHERE created_at > ? ORDER BY created_at, rowid`, sinceStr(since))
	if err != nil {
		return nil, fmt.Errorf("db: list attachments since: %w", err)
	}
	defer rows.Close()
	out := []Attachment{}
	for rows.Next() {
		var a Attachment
		var created string
		if err := rows.Scan(&a.ID, &a.ChatID, &a.MessageID, &a.Filename, &a.MIME, &a.Size, &a.Path, &a.TextExtract, &created); err != nil {
			return nil, fmt.Errorf("db: scan attachment: %w", err)
		}
		a.CreatedAt = parseTime(created)
		out = append(out, a)
	}
	return out, rows.Err()
}

// ListQuotaSnapshotsSince returns quota snapshots recorded after since
// (created_at is the only clock on that table).
func (d *DB) ListQuotaSnapshotsSince(ctx context.Context, since time.Time) ([]QuotaSnapshot, error) {
	rows, err := d.sql.QueryContext(ctx, `
		SELECT account_id, used_tokens, limit_tokens, percent, resets_at, created_at
		FROM quota_snapshots WHERE created_at > ? ORDER BY account_id`, sinceStr(since))
	if err != nil {
		return nil, fmt.Errorf("db: list quota snapshots since: %w", err)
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

// GetMemoryRow returns one memory row by id, or sql.ErrNoRows.
func (d *DB) GetMemoryRow(ctx context.Context, id string) (MemoryRow, error) {
	var m MemoryRow
	var pinned int
	err := d.sql.QueryRowContext(ctx, `
		SELECT id, kind, content, source, source_detail, importance, pinned, status, last_accessed_at, created_at, updated_at
		FROM memories WHERE id = ?`, id).Scan(
		&m.ID, &m.Kind, &m.Content, &m.Source, &m.SourceDetail, &m.Importance, &pinned, &m.Status, &m.LastAccessedAt, &m.CreatedAt, &m.UpdatedAt)
	if err != nil {
		return MemoryRow{}, fmt.Errorf("db: get memory row %q: %w", id, err)
	}
	m.Pinned = pinned != 0
	return m, nil
}

// --- timestamp-preserving restores (delta apply) ---

func formatRowTime(t time.Time) string {
	if t.IsZero() {
		return nowUTC()
	}
	return t.UTC().Format(time.RFC3339)
}

// RestoreProvider inserts or replaces a provider keeping its original
// created_at / updated_at.
func (d *DB) RestoreProvider(ctx context.Context, p Provider) error {
	if p.ID == "" || p.Name == "" {
		return errors.New("db: provider id and name are required")
	}
	_, err := d.sql.ExecContext(ctx, `
		INSERT INTO providers (id, name, tier, auth_kind, base_url, custom_endpoint, custom_headers, enabled, thinking_level, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET name = excluded.name, tier = excluded.tier, auth_kind = excluded.auth_kind,
			base_url = excluded.base_url, custom_endpoint = excluded.custom_endpoint, custom_headers = excluded.custom_headers,
			enabled = excluded.enabled, thinking_level = excluded.thinking_level,
			created_at = excluded.created_at, updated_at = excluded.updated_at`,
		p.ID, p.Name, p.Tier, p.AuthKind, p.BaseURL, p.CustomEndpoint, p.CustomHeaders, boolToInt(p.Enabled), p.ThinkingLevel,
		formatRowTime(p.CreatedAt), formatRowTime(p.UpdatedAt))
	if err != nil {
		return fmt.Errorf("db: restore provider %q: %w", p.ID, err)
	}
	return nil
}

// RestoreAccount inserts or replaces a provider account keeping its
// original created_at / updated_at.
func (d *DB) RestoreAccount(ctx context.Context, a ProviderAccount) error {
	if a.ID == "" || a.ProviderID == "" {
		return errors.New("db: account id and provider_id are required")
	}
	_, err := d.sql.ExecContext(ctx, `
		INSERT INTO provider_accounts (id, provider_id, name, email, nickname, auth_kind, api_key_encrypted, enabled, round_robin_order, default_model, thinking_level, manual_quota_limit, manual_quota_reset, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET provider_id = excluded.provider_id, name = excluded.name, email = excluded.email,
			nickname = excluded.nickname, auth_kind = excluded.auth_kind, api_key_encrypted = excluded.api_key_encrypted,
			enabled = excluded.enabled, round_robin_order = excluded.round_robin_order, default_model = excluded.default_model,
			thinking_level = excluded.thinking_level, manual_quota_limit = excluded.manual_quota_limit,
			manual_quota_reset = excluded.manual_quota_reset,
			created_at = excluded.created_at, updated_at = excluded.updated_at`,
		a.ID, a.ProviderID, a.Name, a.Email, a.Nickname, a.AuthKind, a.APIKeyEncrypted, boolToInt(a.Enabled), a.RoundRobinOrder,
		a.DefaultModel, a.ThinkingLevel, a.ManualQuotaLimit, a.ManualQuotaReset,
		formatRowTime(a.CreatedAt), formatRowTime(a.UpdatedAt))
	if err != nil {
		return fmt.Errorf("db: restore account %q: %w", a.ID, err)
	}
	return nil
}

// RestoreBudget inserts or replaces a budget keeping its original
// created_at / updated_at.
func (d *DB) RestoreBudget(ctx context.Context, b Budget) error {
	if b.ID == "" {
		return errors.New("db: budget id is required")
	}
	_, err := d.sql.ExecContext(ctx, `
		INSERT INTO budgets (id, name, scope, provider_id, amount, currency, period, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET name = excluded.name, scope = excluded.scope, provider_id = excluded.provider_id,
			amount = excluded.amount, currency = excluded.currency, period = excluded.period,
			created_at = excluded.created_at, updated_at = excluded.updated_at`,
		b.ID, b.Name, b.Scope, b.ProviderID, b.Amount, b.Currency, b.Period,
		formatRowTime(b.CreatedAt), formatRowTime(b.UpdatedAt))
	if err != nil {
		return fmt.Errorf("db: restore budget %q: %w", b.ID, err)
	}
	return nil
}

// RestoreChatRow inserts or replaces a chat keeping its original
// created_at / updated_at (unlike UpdateChat, which stamps now).
func (d *DB) RestoreChatRow(ctx context.Context, c Chat) error {
	if c.ID == "" {
		return errors.New("db: chat id is required")
	}
	if c.AgentMode == "" {
		c.AgentMode = "auto"
	}
	_, err := d.sql.ExecContext(ctx, `
		INSERT INTO chats (id, title, folder, model, agent_mode, system_prompt, template_name, incognito, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET title = excluded.title, folder = excluded.folder, model = excluded.model,
			agent_mode = excluded.agent_mode, system_prompt = excluded.system_prompt,
			template_name = excluded.template_name, incognito = excluded.incognito,
			created_at = excluded.created_at, updated_at = excluded.updated_at`,
		c.ID, c.Title, c.Folder, c.Model, c.AgentMode, c.SystemPrompt, c.TemplateName,
		boolToInt(c.Incognito),
		formatRowTime(c.CreatedAt), formatRowTime(c.UpdatedAt))
	if err != nil {
		return fmt.Errorf("db: restore chat %q: %w", c.ID, err)
	}
	return nil
}

// RestoreSetting inserts or replaces a setting keeping its original
// updated_at.
func (d *DB) RestoreSetting(ctx context.Context, key, value, updatedAt string) error {
	if key == "" {
		return errors.New("db: setting key is required")
	}
	if updatedAt == "" {
		updatedAt = nowUTC()
	}
	_, err := d.sql.ExecContext(ctx, `
		INSERT INTO settings (key, value, updated_at) VALUES (?, ?, ?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at`,
		key, value, updatedAt)
	if err != nil {
		return fmt.Errorf("db: restore setting %q: %w", key, err)
	}
	return nil
}

// RestoreLocalUser inserts or replaces a local user keeping its
// original created_at / updated_at.
func (d *DB) RestoreLocalUser(ctx context.Context, u LocalUser) error {
	if u.ID == "" || u.Email == "" || u.PasswordHash == "" {
		return errors.New("db: local user id, email and password_hash are required")
	}
	_, err := d.sql.ExecContext(ctx, `
		INSERT INTO local_users (id, name, email, password_hash, seed_phrase_encrypted, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET name = excluded.name, email = excluded.email,
			password_hash = excluded.password_hash, seed_phrase_encrypted = excluded.seed_phrase_encrypted,
			created_at = excluded.created_at, updated_at = excluded.updated_at`,
		u.ID, u.Name, u.Email, u.PasswordHash, u.SeedPhraseEncrypted,
		formatRowTime(u.CreatedAt), formatRowTime(u.UpdatedAt))
	if err != nil {
		return fmt.Errorf("db: restore local user %q: %w", u.Email, err)
	}
	return nil
}

// RestoreOAuthToken inserts or replaces a token pair keeping its
// original created_at / updated_at.
func (d *DB) RestoreOAuthToken(ctx context.Context, t OAuthToken) error {
	if t.AccountID == "" || t.ProviderID == "" {
		return errors.New("db: oauth token account_id and provider_id are required")
	}
	if t.ID == "" {
		t.ID = t.AccountID
	}
	expires := ""
	if !t.ExpiresAt.IsZero() {
		expires = t.ExpiresAt.UTC().Format(time.RFC3339)
	}
	_, err := d.sql.ExecContext(ctx, `
		INSERT INTO oauth_tokens (id, account_id, provider_id, access_token_encrypted, refresh_token_encrypted, expires_at, token_type, scope, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET access_token_encrypted = excluded.access_token_encrypted,
			refresh_token_encrypted = excluded.refresh_token_encrypted, expires_at = excluded.expires_at,
			token_type = excluded.token_type, scope = excluded.scope,
			created_at = excluded.created_at, updated_at = excluded.updated_at`,
		t.ID, t.AccountID, t.ProviderID, t.AccessTokenEncrypted, t.RefreshTokenEncrypted, expires, t.TokenType, t.Scope,
		formatRowTime(t.CreatedAt), formatRowTime(t.UpdatedAt))
	if err != nil {
		return fmt.Errorf("db: restore oauth token for account %q: %w", t.AccountID, err)
	}
	return nil
}

// RestoreQuotaSnapshot inserts or replaces a quota snapshot keeping
// its original created_at (unlike UpsertQuotaSnapshot, which stamps
// now on every write — that would make an applied quota row look
// brand new and ping-pong it back on the next sync).
func (d *DB) RestoreQuotaSnapshot(ctx context.Context, s QuotaSnapshot) error {
	if s.AccountID == "" {
		return errors.New("db: quota snapshot account_id is required")
	}
	if s.LimitTokens < 0 || s.UsedTokens < 0 {
		return errors.New("db: quota tokens must be >= 0")
	}
	resets := ""
	if !s.ResetsAt.IsZero() {
		resets = s.ResetsAt.UTC().Format(time.RFC3339)
	}
	_, err := d.sql.ExecContext(ctx, `
		INSERT INTO quota_snapshots (account_id, used_tokens, limit_tokens, percent, resets_at, created_at)
		VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT(account_id) DO UPDATE SET used_tokens = excluded.used_tokens,
			limit_tokens = excluded.limit_tokens, percent = excluded.percent,
			resets_at = excluded.resets_at, created_at = excluded.created_at`,
		s.AccountID, s.UsedTokens, s.LimitTokens, s.Percent, resets, formatRowTime(s.CreatedAt))
	if err != nil {
		return fmt.Errorf("db: restore quota snapshot for account %q: %w", s.AccountID, err)
	}
	return nil
}
