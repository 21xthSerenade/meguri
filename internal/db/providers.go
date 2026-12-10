package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// boolToInt stores a bool in an INTEGER column (SQLite has no bool).
func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// parseTime parses an RFC3339 timestamp stored by the schema. A stored
// empty string parses to the zero time.
func parseTime(s string) time.Time {
	if s == "" {
		return time.Time{}
	}
	t, _ := time.Parse(time.RFC3339, s)
	return t
}

// Provider is one installed provider (row in providers).
type Provider struct {
	ID             string
	Name           string
	Tier           string // free | cheap | subscription | paid
	AuthKind       string // api_key | oauth | cookie | local | none
	BaseURL        string
	CustomEndpoint string
	CustomHeaders  string // JSON object, "{}" when none
	Enabled        bool
	// ThinkingLevel is the provider-level Thinking level (B05):
	// low|medium|high|"" (unset). Per-account level wins.
	ThinkingLevel string
	CreatedAt     time.Time
	UpdatedAt     time.Time
}

// CreateProvider inserts a provider. ID and Name are required.
func (d *DB) CreateProvider(ctx context.Context, p Provider) error {
	if p.ID == "" || p.Name == "" {
		return errors.New("db: provider id and name are required")
	}
	now := nowUTC()
	_, err := d.sql.ExecContext(ctx, `
		INSERT INTO providers (id, name, tier, auth_kind, base_url, custom_endpoint, custom_headers, enabled, thinking_level, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		p.ID, p.Name, p.Tier, p.AuthKind, p.BaseURL, p.CustomEndpoint, p.CustomHeaders, boolToInt(p.Enabled), p.ThinkingLevel, now, now)
	if err != nil {
		return fmt.Errorf("db: create provider %q: %w", p.ID, err)
	}
	return nil
}

// UpsertProvider inserts a provider row or refreshes the stored
// registration (name/tier/auth/base URL/enabled) when it already
// exists. Startup seeds every registry provider through this so the
// providers table is never empty: models.model_id REFERENCES
// models(id) and models.provider_id REFERENCES providers(id), so
// without a provider row no model row — and therefore no price row —
// can ever be stored (FOREIGN KEY constraint failed on a fresh DB).
func (d *DB) UpsertProvider(ctx context.Context, p Provider) error {
	if p.ID == "" || p.Name == "" {
		return errors.New("db: provider id and name are required")
	}
	if p.CustomHeaders == "" {
		p.CustomHeaders = "{}"
	}
	now := nowUTC()
	_, err := d.sql.ExecContext(ctx, `
		INSERT INTO providers (id, name, tier, auth_kind, base_url, custom_endpoint, custom_headers, enabled, thinking_level, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET name = excluded.name,
			tier = excluded.tier, auth_kind = excluded.auth_kind,
			base_url = excluded.base_url, enabled = excluded.enabled,
			updated_at = excluded.updated_at`,
		p.ID, p.Name, p.Tier, p.AuthKind, p.BaseURL, p.CustomEndpoint, p.CustomHeaders, boolToInt(p.Enabled), p.ThinkingLevel, now, now)
	if err != nil {
		return fmt.Errorf("db: upsert provider %q: %w", p.ID, err)
	}
	return nil
}

// GetProvider returns one provider by id, or sql.ErrNoRows.
func (d *DB) GetProvider(ctx context.Context, id string) (Provider, error) {
	var p Provider
	var enabled int
	var created, updated string
	err := d.sql.QueryRowContext(ctx, `
		SELECT id, name, tier, auth_kind, base_url, custom_endpoint, custom_headers, enabled, thinking_level, created_at, updated_at
		FROM providers WHERE id = ?`, id).Scan(
		&p.ID, &p.Name, &p.Tier, &p.AuthKind, &p.BaseURL, &p.CustomEndpoint, &p.CustomHeaders, &enabled, &p.ThinkingLevel, &created, &updated)
	if err != nil {
		return Provider{}, fmt.Errorf("db: get provider %q: %w", id, err)
	}
	p.Enabled = enabled != 0
	p.CreatedAt, p.UpdatedAt = parseTime(created), parseTime(updated)
	return p, nil
}

// ListProviders returns all providers ordered by name.
func (d *DB) ListProviders(ctx context.Context) ([]Provider, error) {
	rows, err := d.sql.QueryContext(ctx, `
		SELECT id, name, tier, auth_kind, base_url, custom_endpoint, custom_headers, enabled, thinking_level, created_at, updated_at
		FROM providers ORDER BY name`)
	if err != nil {
		return nil, fmt.Errorf("db: list providers: %w", err)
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

// UpdateProvider overwrites a provider's mutable fields.
func (d *DB) UpdateProvider(ctx context.Context, p Provider) error {
	res, err := d.sql.ExecContext(ctx, `
		UPDATE providers SET name = ?, tier = ?, auth_kind = ?, base_url = ?, custom_endpoint = ?,
			custom_headers = ?, enabled = ?, thinking_level = ?, updated_at = ? WHERE id = ?`,
		p.Name, p.Tier, p.AuthKind, p.BaseURL, p.CustomEndpoint, p.CustomHeaders, boolToInt(p.Enabled), p.ThinkingLevel, nowUTC(), p.ID)
	if err != nil {
		return fmt.Errorf("db: update provider %q: %w", p.ID, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("db: update provider %q: %w", p.ID, err)
	}
	if n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// DeleteProvider removes a provider. Accounts referencing it must be
// deleted first (foreign keys are enforced).
func (d *DB) DeleteProvider(ctx context.Context, id string) error {
	res, err := d.sql.ExecContext(ctx, `DELETE FROM providers WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("db: delete provider %q: %w", id, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("db: delete provider %q: %w", id, err)
	}
	if n == 0 {
		return sql.ErrNoRows
	}
	return nil
}
