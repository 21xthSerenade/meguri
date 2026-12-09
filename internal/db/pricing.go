package db

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// ModelPricing is the live price of one model (row in model_pricing),
// in currency per 1 million tokens.
type ModelPricing struct {
	ModelID          string
	InputPer1M       float64
	CachedInputPer1M float64
	OutputPer1M      float64
	Currency         string // USD, IDR, JPY, ...
	Source           string // where the price came from (API URL or pricing page)
	UpdatedAt        time.Time
}

// UpsertPricing inserts or replaces the price row for a model.
func (d *DB) UpsertPricing(ctx context.Context, p ModelPricing) error {
	if p.ModelID == "" {
		return errors.New("db: pricing model_id is required")
	}
	if p.InputPer1M < 0 || p.OutputPer1M < 0 || p.CachedInputPer1M < 0 {
		return errors.New("db: prices must be >= 0")
	}
	if p.Currency == "" {
		p.Currency = "USD"
	}
	_, err := d.sql.ExecContext(ctx, `
		INSERT INTO model_pricing (model_id, input_per_1m, cached_input_per_1m, output_per_1m, currency, source, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(model_id) DO UPDATE SET input_per_1m = excluded.input_per_1m,
			cached_input_per_1m = excluded.cached_input_per_1m, output_per_1m = excluded.output_per_1m,
			currency = excluded.currency, source = excluded.source, updated_at = excluded.updated_at`,
		p.ModelID, p.InputPer1M, p.CachedInputPer1M, p.OutputPer1M, p.Currency, p.Source, nowUTC())
	if err != nil {
		return fmt.Errorf("db: upsert pricing for model %q: %w", p.ModelID, err)
	}
	return nil
}

// GetPricing returns the price row for a model, or sql.ErrNoRows.
func (d *DB) GetPricing(ctx context.Context, modelID string) (ModelPricing, error) {
	var p ModelPricing
	var updated string
	err := d.sql.QueryRowContext(ctx, `
		SELECT model_id, input_per_1m, cached_input_per_1m, output_per_1m, currency, source, updated_at
		FROM model_pricing WHERE model_id = ?`, modelID).Scan(
		&p.ModelID, &p.InputPer1M, &p.CachedInputPer1M, &p.OutputPer1M, &p.Currency, &p.Source, &updated)
	if err != nil {
		return ModelPricing{}, fmt.Errorf("db: get pricing for model %q: %w", modelID, err)
	}
	p.UpdatedAt = parseTime(updated)
	return p, nil
}

// DeletePricing removes the price row for a model.
func (d *DB) DeletePricing(ctx context.Context, modelID string) error {
	_, err := d.sql.ExecContext(ctx, `DELETE FROM model_pricing WHERE model_id = ?`, modelID)
	if err != nil {
		return fmt.Errorf("db: delete pricing for model %q: %w", modelID, err)
	}
	return nil
}

// FXRate is one stored currency rate (row in fx_rates), e.g.
// pair "USD_IDR" = 15850 means 1 USD buys 15,850 IDR.
type FXRate struct {
	Pair      string
	Rate      float64
	UpdatedAt time.Time
}

// UpsertFXRate inserts or replaces a currency rate.
func (d *DB) UpsertFXRate(ctx context.Context, r FXRate) error {
	if r.Pair == "" {
		return errors.New("db: fx rate pair is required")
	}
	if r.Rate <= 0 {
		return errors.New("db: fx rate must be > 0")
	}
	_, err := d.sql.ExecContext(ctx, `
		INSERT INTO fx_rates (currency_pair, rate, updated_at) VALUES (?, ?, ?)
		ON CONFLICT(currency_pair) DO UPDATE SET rate = excluded.rate, updated_at = excluded.updated_at`,
		r.Pair, r.Rate, nowUTC())
	if err != nil {
		return fmt.Errorf("db: upsert fx rate %q: %w", r.Pair, err)
	}
	return nil
}

// GetFXRate returns one currency rate, or sql.ErrNoRows.
func (d *DB) GetFXRate(ctx context.Context, pair string) (FXRate, error) {
	var r FXRate
	var updated string
	err := d.sql.QueryRowContext(ctx, `
		SELECT currency_pair, rate, updated_at FROM fx_rates WHERE currency_pair = ?`, pair).Scan(
		&r.Pair, &r.Rate, &updated)
	if err != nil {
		return FXRate{}, fmt.Errorf("db: get fx rate %q: %w", pair, err)
	}
	r.UpdatedAt = parseTime(updated)
	return r, nil
}
