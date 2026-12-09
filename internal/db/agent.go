package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// AgentRun is one Agent Mode run (row in agent_runs). PlanJSON,
// StepsJSON and FilesJSON are JSON arrays; this package only moves
// the bytes, internal/agent owns their shape.
type AgentRun struct {
	ID            string
	ChatID        string
	Kind          string
	Title         string
	Prompt        string
	Model         string
	GitHost       string
	AutoActivated bool
	Suspicious    bool
	Status        string
	Permission    string
	PlanJSON      string
	StepsJSON     string
	FilesJSON     string
	Result        string
	Error         string
	CreatedAt     time.Time
	UpdatedAt     time.Time
}

// CreateAgentRun inserts a run. ID and Kind are required.
func (d *DB) CreateAgentRun(ctx context.Context, r AgentRun) error {
	if r.ID == "" || r.Kind == "" {
		return errors.New("db: agent run id and kind are required")
	}
	now := nowUTC()
	_, err := d.sql.ExecContext(ctx, `
		INSERT INTO agent_runs (id, chat_id, kind, title, prompt, model, git_host,
			auto_activated, suspicious, status, permission, plan_json, steps_json,
			files_json, result, error, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		r.ID, r.ChatID, r.Kind, r.Title, r.Prompt, r.Model, r.GitHost,
		boolToInt(r.AutoActivated), boolToInt(r.Suspicious), r.Status, r.Permission,
		r.PlanJSON, r.StepsJSON, r.FilesJSON, r.Result, r.Error, now, now)
	if err != nil {
		return fmt.Errorf("db: create agent run %q: %w", r.ID, err)
	}
	return nil
}

// GetAgentRun returns one run by id.
func (d *DB) GetAgentRun(ctx context.Context, id string) (AgentRun, error) {
	var r AgentRun
	var auto, susp int
	var created, updated string
	err := d.sql.QueryRowContext(ctx, `
		SELECT id, chat_id, kind, title, prompt, model, git_host,
			auto_activated, suspicious, status, permission, plan_json, steps_json,
			files_json, result, error, created_at, updated_at
		FROM agent_runs WHERE id = ?`, id).Scan(
		&r.ID, &r.ChatID, &r.Kind, &r.Title, &r.Prompt, &r.Model, &r.GitHost,
		&auto, &susp, &r.Status, &r.Permission, &r.PlanJSON, &r.StepsJSON,
		&r.FilesJSON, &r.Result, &r.Error, &created, &updated)
	r.CreatedAt, r.UpdatedAt = parseTime(created), parseTime(updated)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return r, fmt.Errorf("db: agent run %q not found", id)
		}
		return r, fmt.Errorf("db: get agent run %q: %w", id, err)
	}
	r.AutoActivated = auto != 0
	r.Suspicious = susp != 0
	return r, nil
}

// ListAgentRuns returns runs newest first (limit <= 0 means 50).
func (d *DB) ListAgentRuns(ctx context.Context, limit int) ([]AgentRun, error) {
	if limit <= 0 {
		limit = 50
	}
	rows, err := d.sql.QueryContext(ctx, `
		SELECT id, chat_id, kind, title, prompt, model, git_host,
			auto_activated, suspicious, status, permission, plan_json, steps_json,
			files_json, result, error, created_at, updated_at
		FROM agent_runs ORDER BY created_at DESC, id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, fmt.Errorf("db: list agent runs: %w", err)
	}
	defer rows.Close()
	var out []AgentRun
	for rows.Next() {
		var r AgentRun
		var auto, susp int
		var created, updated string
		if err := rows.Scan(&r.ID, &r.ChatID, &r.Kind, &r.Title, &r.Prompt, &r.Model,
			&r.GitHost, &auto, &susp, &r.Status, &r.Permission, &r.PlanJSON,
			&r.StepsJSON, &r.FilesJSON, &r.Result, &r.Error, &created,
			&updated); err != nil {
			return nil, fmt.Errorf("db: scan agent run: %w", err)
		}
		r.CreatedAt, r.UpdatedAt = parseTime(created), parseTime(updated)
		r.AutoActivated = auto != 0
		r.Suspicious = susp != 0
		out = append(out, r)
	}
	return out, rows.Err()
}

// UpdateAgentRun persists the mutable run fields (status, permission,
// steps, files, result, error) after an execute/permission decision.
func (d *DB) UpdateAgentRun(ctx context.Context, r AgentRun) error {
	if r.ID == "" {
		return errors.New("db: agent run id is required")
	}
	_, err := d.sql.ExecContext(ctx, `
		UPDATE agent_runs SET status = ?, permission = ?, steps_json = ?,
			files_json = ?, result = ?, error = ?, updated_at = ?
		WHERE id = ?`,
		r.Status, r.Permission, r.StepsJSON, r.FilesJSON, r.Result, r.Error,
		nowUTC(), r.ID)
	if err != nil {
		return fmt.Errorf("db: update agent run %q: %w", r.ID, err)
	}
	return nil
}

// GitIntegration is one connected Git host (row in git_integrations).
// TokenEncrypted is AES-256-GCM ciphertext under the device key; this
// package never decrypts it.
type GitIntegration struct {
	Host           string
	AccountName    string
	AuthKind       string // pat | oauth_token
	TokenEncrypted []byte
	BaseURL        string
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

// UpsertGitIntegration inserts or replaces one host's integration
// (one row per host: reconnecting replaces the stored token).
func (d *DB) UpsertGitIntegration(ctx context.Context, g GitIntegration) error {
	if g.Host == "" || len(g.TokenEncrypted) == 0 {
		return errors.New("db: git integration host and token are required")
	}
	now := nowUTC()
	_, err := d.sql.ExecContext(ctx, `
		INSERT INTO git_integrations (host, account_name, auth_kind, token_encrypted, base_url, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(host) DO UPDATE SET account_name = excluded.account_name,
			auth_kind = excluded.auth_kind, token_encrypted = excluded.token_encrypted,
			base_url = excluded.base_url, updated_at = excluded.updated_at`,
		g.Host, g.AccountName, g.AuthKind, g.TokenEncrypted, g.BaseURL, now, now)
	if err != nil {
		return fmt.Errorf("db: upsert git integration %q: %w", g.Host, err)
	}
	return nil
}

// GetGitIntegration returns one host's integration, token included
// (callers must decrypt it with the device key and never return it).
func (d *DB) GetGitIntegration(ctx context.Context, host string) (GitIntegration, error) {
	var g GitIntegration
	var created, updated string
	err := d.sql.QueryRowContext(ctx, `
		SELECT host, account_name, auth_kind, token_encrypted, base_url, created_at, updated_at
		FROM git_integrations WHERE host = ?`, host).Scan(
		&g.Host, &g.AccountName, &g.AuthKind, &g.TokenEncrypted, &g.BaseURL,
		&created, &updated)
	g.CreatedAt, g.UpdatedAt = parseTime(created), parseTime(updated)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return g, fmt.Errorf("db: git integration %q not found", host)
		}
		return g, fmt.Errorf("db: get git integration %q: %w", host, err)
	}
	return g, nil
}

// ListGitIntegrations returns every connected host.
func (d *DB) ListGitIntegrations(ctx context.Context) ([]GitIntegration, error) {
	rows, err := d.sql.QueryContext(ctx, `
		SELECT host, account_name, auth_kind, token_encrypted, base_url, created_at, updated_at
		FROM git_integrations ORDER BY host`)
	if err != nil {
		return nil, fmt.Errorf("db: list git integrations: %w", err)
	}
	defer rows.Close()
	var out []GitIntegration
	for rows.Next() {
		var g GitIntegration
		var created, updated string
		if err := rows.Scan(&g.Host, &g.AccountName, &g.AuthKind, &g.TokenEncrypted,
			&g.BaseURL, &created, &updated); err != nil {
			return nil, fmt.Errorf("db: scan git integration: %w", err)
		}
		g.CreatedAt, g.UpdatedAt = parseTime(created), parseTime(updated)
		out = append(out, g)
	}
	return out, rows.Err()
}

// DeleteGitIntegration disconnects one host (the row, and with it the
// stored token, is gone; Agent Mode can no longer use that host).
func (d *DB) DeleteGitIntegration(ctx context.Context, host string) error {
	_, err := d.sql.ExecContext(ctx, `DELETE FROM git_integrations WHERE host = ?`, host)
	if err != nil {
		return fmt.Errorf("db: delete git integration %q: %w", host, err)
	}
	return nil
}
