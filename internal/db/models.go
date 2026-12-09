package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// Model is one synced model (row in models). Capabilities is a JSON
// array of capability names ("chat", "image", ...), stored as text.
type Model struct {
	ID           string
	ProviderID   string
	Name         string
	DisplayName  string
	ContextSize  int
	IsFree       bool
	Deprecated   bool
	Capabilities []string
	UpdatedAt    time.Time
}

func (m Model) capabilitiesJSON() string {
	if len(m.Capabilities) == 0 {
		return "[]"
	}
	raw, err := json.Marshal(m.Capabilities)
	if err != nil {
		return "[]"
	}
	return string(raw)
}

func parseCapabilities(raw string) []string {
	if raw == "" {
		return nil
	}
	var out []string
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return nil
	}
	return out
}

// UpsertModel inserts a model or updates it when the provider already
// lists that name (models are keyed by provider + name).
func (d *DB) UpsertModel(ctx context.Context, m Model) error {
	if m.ID == "" || m.ProviderID == "" || m.Name == "" {
		return errors.New("db: model id, provider_id and name are required")
	}
	_, err := d.sql.ExecContext(ctx, `
		INSERT INTO models (id, provider_id, name, display_name, context_size, is_free, deprecated, capabilities, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(provider_id, name) DO UPDATE SET display_name = excluded.display_name,
			context_size = excluded.context_size, is_free = excluded.is_free,
			deprecated = excluded.deprecated, capabilities = excluded.capabilities,
			updated_at = excluded.updated_at`,
		m.ID, m.ProviderID, m.Name, m.DisplayName, m.ContextSize, boolToInt(m.IsFree), boolToInt(m.Deprecated), m.capabilitiesJSON(), nowUTC())
	if err != nil {
		return fmt.Errorf("db: upsert model %q: %w", m.Name, err)
	}
	return nil
}

// GetModel returns one model by id, or sql.ErrNoRows.
func (d *DB) GetModel(ctx context.Context, id string) (Model, error) {
	var m Model
	var isFree, deprecated int
	var caps, updated string
	err := d.sql.QueryRowContext(ctx, `
		SELECT id, provider_id, name, display_name, context_size, is_free, deprecated, capabilities, updated_at
		FROM models WHERE id = ?`, id).Scan(
		&m.ID, &m.ProviderID, &m.Name, &m.DisplayName, &m.ContextSize, &isFree, &deprecated, &caps, &updated)
	if err != nil {
		return Model{}, fmt.Errorf("db: get model %q: %w", id, err)
	}
	m.IsFree = isFree != 0
	m.Deprecated = deprecated != 0
	m.Capabilities = parseCapabilities(caps)
	m.UpdatedAt = parseTime(updated)
	return m, nil
}

// ListModels returns all models for a provider, ordered by name.
// includeDeprecated=false hides models marked deprecated.
func (d *DB) ListModels(ctx context.Context, providerID string, includeDeprecated bool) ([]Model, error) {
	q := `
		SELECT id, provider_id, name, display_name, context_size, is_free, deprecated, capabilities, updated_at
		FROM models WHERE provider_id = ?`
	if !includeDeprecated {
		q += ` AND deprecated = 0`
	}
	q += ` ORDER BY name`
	rows, err := d.sql.QueryContext(ctx, q, providerID)
	if err != nil {
		return nil, fmt.Errorf("db: list models: %w", err)
	}
	defer rows.Close()
	out := []Model{}
	for rows.Next() {
		var m Model
		var isFree, deprecated int
		var caps, updated string
		if err := rows.Scan(&m.ID, &m.ProviderID, &m.Name, &m.DisplayName, &m.ContextSize, &isFree, &deprecated, &caps, &updated); err != nil {
			return nil, fmt.Errorf("db: scan model: %w", err)
		}
		m.IsFree = isFree != 0
		m.Deprecated = deprecated != 0
		m.Capabilities = parseCapabilities(caps)
		m.UpdatedAt = parseTime(updated)
		out = append(out, m)
	}
	return out, rows.Err()
}

// DeleteModel removes a model. Its pricing row must be deleted first
// (foreign keys are enforced).
func (d *DB) DeleteModel(ctx context.Context, id string) error {
	res, err := d.sql.ExecContext(ctx, `DELETE FROM models WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("db: delete model %q: %w", id, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("db: delete model %q: %w", id, err)
	}
	if n == 0 {
		return sql.ErrNoRows
	}
	return nil
}
