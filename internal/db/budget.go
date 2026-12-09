package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// Budget is a spending cap (row in budgets). Scope "monthly" is the
// whole app; scope "provider" caps one provider (ProviderID set).
type Budget struct {
	ID         string
	Name       string
	Scope      string // monthly | provider
	ProviderID string
	Amount     float64
	Currency   string // USD, IDR, JPY, ...
	Period     string // monthly
	CreatedAt  time.Time
	UpdatedAt  time.Time
}

// CreateBudget inserts a budget. ID and a positive Amount are required.
func (d *DB) CreateBudget(ctx context.Context, b Budget) error {
	if b.ID == "" {
		return errors.New("db: budget id is required")
	}
	if b.Amount <= 0 {
		return errors.New("db: budget amount must be > 0")
	}
	if b.Scope == "" {
		b.Scope = "monthly"
	}
	if b.Currency == "" {
		b.Currency = "USD"
	}
	if b.Period == "" {
		b.Period = "monthly"
	}
	now := nowUTC()
	_, err := d.sql.ExecContext(ctx, `
		INSERT INTO budgets (id, name, scope, provider_id, amount, currency, period, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		b.ID, b.Name, b.Scope, b.ProviderID, b.Amount, b.Currency, b.Period, now, now)
	if err != nil {
		return fmt.Errorf("db: create budget %q: %w", b.ID, err)
	}
	return nil
}

// GetBudget returns one budget by id, or sql.ErrNoRows.
func (d *DB) GetBudget(ctx context.Context, id string) (Budget, error) {
	var b Budget
	var created, updated string
	err := d.sql.QueryRowContext(ctx, `
		SELECT id, name, scope, provider_id, amount, currency, period, created_at, updated_at
		FROM budgets WHERE id = ?`, id).Scan(
		&b.ID, &b.Name, &b.Scope, &b.ProviderID, &b.Amount, &b.Currency, &b.Period, &created, &updated)
	if err != nil {
		return Budget{}, fmt.Errorf("db: get budget %q: %w", id, err)
	}
	b.CreatedAt, b.UpdatedAt = parseTime(created), parseTime(updated)
	return b, nil
}

// ListBudgets returns all budgets ordered by name.
func (d *DB) ListBudgets(ctx context.Context) ([]Budget, error) {
	rows, err := d.sql.QueryContext(ctx, `
		SELECT id, name, scope, provider_id, amount, currency, period, created_at, updated_at
		FROM budgets ORDER BY name`)
	if err != nil {
		return nil, fmt.Errorf("db: list budgets: %w", err)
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

// UpdateBudget overwrites a budget's mutable fields.
func (d *DB) UpdateBudget(ctx context.Context, b Budget) error {
	if b.Amount <= 0 {
		return errors.New("db: budget amount must be > 0")
	}
	res, err := d.sql.ExecContext(ctx, `
		UPDATE budgets SET name = ?, scope = ?, provider_id = ?, amount = ?, currency = ?, period = ?, updated_at = ?
		WHERE id = ?`,
		b.Name, b.Scope, b.ProviderID, b.Amount, b.Currency, b.Period, nowUTC(), b.ID)
	if err != nil {
		return fmt.Errorf("db: update budget %q: %w", b.ID, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("db: update budget %q: %w", b.ID, err)
	}
	if n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// DeleteBudget removes a budget.
func (d *DB) DeleteBudget(ctx context.Context, id string) error {
	res, err := d.sql.ExecContext(ctx, `DELETE FROM budgets WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("db: delete budget %q: %w", id, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("db: delete budget %q: %w", id, err)
	}
	if n == 0 {
		return sql.ErrNoRows
	}
	return nil
}
