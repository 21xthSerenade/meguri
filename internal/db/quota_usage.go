package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// UsageEvent is one finished request (row in usage_events): real token
// counts, latency, and success/failure, per account and model.
type UsageEvent struct {
	ID               int64
	AccountID        string
	ProviderID       string
	Model            string
	PromptTokens     int
	CompletionTokens int
	TotalTokens      int
	LatencyMs        int64
	Success          bool
	Error            string
	CreatedAt        time.Time
}

// RecordUsage inserts one usage event and returns its id.
func (d *DB) RecordUsage(ctx context.Context, e UsageEvent) (int64, error) {
	if e.ProviderID == "" || e.Model == "" {
		return 0, errors.New("db: usage event provider_id and model are required")
	}
	if e.TotalTokens <= 0 {
		e.TotalTokens = e.PromptTokens + e.CompletionTokens
	}
	res, err := d.sql.ExecContext(ctx, `
		INSERT INTO usage_events (account_id, provider_id, model, prompt_tokens, completion_tokens, total_tokens, latency_ms, success, error, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		e.AccountID, e.ProviderID, e.Model, e.PromptTokens, e.CompletionTokens, e.TotalTokens, e.LatencyMs, boolToInt(e.Success), e.Error, nowUTC())
	if err != nil {
		return 0, fmt.Errorf("db: record usage: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, fmt.Errorf("db: record usage id: %w", err)
	}
	return id, nil
}

// UsageSince returns usage events for an account since t, newest last.
// An empty accountID returns events for all accounts.
func (d *DB) UsageSince(ctx context.Context, accountID string, since time.Time) ([]UsageEvent, error) {
	return d.queryUsage(ctx, accountID, since)
}

// queryUsage is the shared implementation behind UsageSince.
func (d *DB) queryUsage(ctx context.Context, accountID string, since time.Time) ([]UsageEvent, error) {
	q := `
		SELECT id, account_id, provider_id, model, prompt_tokens, completion_tokens, total_tokens, latency_ms, success, error, created_at
		FROM usage_events WHERE created_at >= ?`
	args := []any{since.UTC().Format(time.RFC3339)}
	if accountID != "" {
		q += ` AND account_id = ?`
		args = append(args, accountID)
	}
	q += ` ORDER BY id`
	rs, err := d.sql.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("db: list usage: %w", err)
	}
	defer rs.Close()
	out := []UsageEvent{}
	for rs.Next() {
		var e UsageEvent
		var success int
		var created string
		if err := rs.Scan(&e.ID, &e.AccountID, &e.ProviderID, &e.Model, &e.PromptTokens, &e.CompletionTokens, &e.TotalTokens, &e.LatencyMs, &success, &e.Error, &created); err != nil {
			return nil, fmt.Errorf("db: scan usage: %w", err)
		}
		e.Success = success != 0
		e.CreatedAt = parseTime(created)
		out = append(out, e)
	}
	return out, rs.Err()
}

// RecentUsage returns the most recent usage events, newest first,
// optionally filtered by account and/or provider (B06: Recent
// activity). limit <= 0 means 100.
func (d *DB) RecentUsage(ctx context.Context, accountID, providerID string, limit int) ([]UsageEvent, error) {
	if limit <= 0 {
		limit = 100
	}
	q := `
		SELECT id, account_id, provider_id, model, prompt_tokens, completion_tokens, total_tokens, latency_ms, success, error, created_at
		FROM usage_events WHERE 1 = 1`
	args := []any{}
	if accountID != "" {
		q += ` AND account_id = ?`
		args = append(args, accountID)
	}
	if providerID != "" {
		q += ` AND provider_id = ?`
		args = append(args, providerID)
	}
	q += ` ORDER BY id DESC LIMIT ?`
	args = append(args, limit)
	rs, err := d.sql.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("db: recent usage: %w", err)
	}
	defer rs.Close()
	out := []UsageEvent{}
	for rs.Next() {
		var e UsageEvent
		var success int
		var created string
		if err := rs.Scan(&e.ID, &e.AccountID, &e.ProviderID, &e.Model, &e.PromptTokens, &e.CompletionTokens, &e.TotalTokens, &e.LatencyMs, &success, &e.Error, &created); err != nil {
			return nil, fmt.Errorf("db: scan usage: %w", err)
		}
		e.Success = success != 0
		e.CreatedAt = parseTime(created)
		out = append(out, e)
	}
	return out, rs.Err()
}

// LastUsed returns when an account last made a request, or the zero
// time when it never has (B06: last-used per account).
func (d *DB) LastUsed(ctx context.Context, accountID string) (time.Time, error) {
	var created string
	err := d.sql.QueryRowContext(ctx,
		`SELECT created_at FROM usage_events WHERE account_id = ? ORDER BY id DESC LIMIT 1`, accountID).Scan(&created)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return time.Time{}, nil
		}
		return time.Time{}, fmt.Errorf("db: last used for %q: %w", accountID, err)
	}
	return parseTime(created), nil
}

// RestoreUsageEvent inserts one usage_events row exactly as stored
// (backup restore), keeping the original created_at — unlike
// RecordUsage, which stamps now. usage_events has no stable id in a
// snapshot, so the insert is guarded by a natural key (account,
// provider, model, created_at, total tokens): restoring the same
// snapshot twice does not double-count the day's usage.
func (d *DB) RestoreUsageEvent(ctx context.Context, e UsageEvent) error {
	if e.ProviderID == "" || e.Model == "" {
		return errors.New("db: usage event provider_id and model are required")
	}
	if e.TotalTokens <= 0 {
		e.TotalTokens = e.PromptTokens + e.CompletionTokens
	}
	created := e.CreatedAt.UTC().Format(time.RFC3339)
	if e.CreatedAt.IsZero() {
		created = nowUTC()
	}
	_, err := d.sql.ExecContext(ctx, `
		INSERT INTO usage_events (account_id, provider_id, model, prompt_tokens, completion_tokens, total_tokens, latency_ms, success, error, created_at)
		SELECT ?, ?, ?, ?, ?, ?, ?, ?, ?, ?
		WHERE NOT EXISTS (
			SELECT 1 FROM usage_events
			WHERE account_id = ? AND provider_id = ? AND model = ? AND created_at = ? AND total_tokens = ?)`,
		e.AccountID, e.ProviderID, e.Model, e.PromptTokens, e.CompletionTokens, e.TotalTokens, e.LatencyMs, boolToInt(e.Success), e.Error, created,
		e.AccountID, e.ProviderID, e.Model, created, e.TotalTokens)
	if err != nil {
		return fmt.Errorf("db: restore usage: %w", err)
	}
	return nil
}

// QuotaSnapshot is the latest known quota state for one account
// (row in quota_snapshots).
type QuotaSnapshot struct {
	AccountID   string
	UsedTokens  int
	LimitTokens int
	Percent     float64 // 0-100
	ResetsAt    time.Time
	CreatedAt   time.Time
}

// UpsertQuotaSnapshot inserts or replaces the snapshot for an account.
func (d *DB) UpsertQuotaSnapshot(ctx context.Context, s QuotaSnapshot) error {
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
		s.AccountID, s.UsedTokens, s.LimitTokens, s.Percent, resets, nowUTC())
	if err != nil {
		return fmt.Errorf("db: upsert quota snapshot for account %q: %w", s.AccountID, err)
	}
	return nil
}

// GetQuotaSnapshot returns the snapshot for an account, or sql.ErrNoRows.
func (d *DB) GetQuotaSnapshot(ctx context.Context, accountID string) (QuotaSnapshot, error) {
	var s QuotaSnapshot
	var resets, created string
	err := d.sql.QueryRowContext(ctx, `
		SELECT account_id, used_tokens, limit_tokens, percent, resets_at, created_at
		FROM quota_snapshots WHERE account_id = ?`, accountID).Scan(
		&s.AccountID, &s.UsedTokens, &s.LimitTokens, &s.Percent, &resets, &created)
	if err != nil {
		return QuotaSnapshot{}, fmt.Errorf("db: get quota snapshot for account %q: %w", accountID, err)
	}
	s.ResetsAt = parseTime(resets)
	s.CreatedAt = parseTime(created)
	return s, nil
}
