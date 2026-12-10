package pricing

import (
	"context"
	"database/sql"
	"errors"

	"github.com/21xthSerenade/meguri/internal/db"
)

// SQLiteStore is the pricing.Store backed by the model_pricing table.
// Prices are keyed providerID + ":" + model ID, matching the models
// table key, so the same model ID on two providers never collides.
// A missing row means "no price stored yet" (ok=false), never an
// invented price.
type SQLiteStore struct {
	DB *db.DB
}

// NewSQLiteStore builds a SQLiteStore. DB is required.
func NewSQLiteStore(d *db.DB) (*SQLiteStore, error) {
	if d == nil {
		return nil, errors.New("pricing: db is required")
	}
	return &SQLiteStore{DB: d}, nil
}

func priceKey(providerID, modelID string) string {
	return providerID + ":" + modelID
}

// GetPrice returns the stored live price for one model, if any.
func (s *SQLiteStore) GetPrice(ctx context.Context, providerID, modelID string) (Price, bool, error) {
	row, err := s.DB.GetPricing(ctx, priceKey(providerID, modelID))
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Price{}, false, nil
		}
		return Price{}, false, err
	}
	return Price{
		Input:       row.InputPer1M,
		CachedInput: row.CachedInputPer1M,
		Output:      row.OutputPer1M,
		Known:       true,
		Source:      row.Source,
		UpdatedAt:   row.UpdatedAt,
	}, true, nil
}

// SavePrice stores one live price.
func (s *SQLiteStore) SavePrice(ctx context.Context, providerID, modelID string, p Price) error {
	if !p.Known {
		return errors.New("pricing: refusing to store an unknown price")
	}
	// model_pricing.model_id REFERENCES models(id): a price for a
	// model with no row in the models table fails with FOREIGN KEY
	// constraint failed. That used to happen on every fresh start —
	// model sync never persisted a row for providers whose live
	// fetch fails, while the price source (e.g. OpenRouter's public
	// models API) still returned prices for those models. Ensure a
	// minimal model row first; the next model sync enriches it.
	key := priceKey(providerID, modelID)
	if _, err := s.DB.GetModel(ctx, key); err != nil {
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if err := s.DB.UpsertModel(ctx, db.Model{ID: key, ProviderID: providerID, Name: modelID}); err != nil {
			return err
		}
	}
	return s.DB.UpsertPricing(ctx, db.ModelPricing{
		ModelID:          priceKey(providerID, modelID),
		InputPer1M:       p.Input,
		CachedInputPer1M: p.CachedInput,
		OutputPer1M:      p.Output,
		Currency:         "USD",
		Source:           p.Source,
		UpdatedAt:        p.UpdatedAt,
	})
}

// ListPrices returns the stored prices for one provider's models.
func (s *SQLiteStore) ListPrices(ctx context.Context, providerID string) (map[string]Price, error) {
	models, err := s.DB.ListModels(ctx, providerID, true)
	if err != nil {
		return nil, err
	}
	out := make(map[string]Price, len(models))
	for _, m := range models {
		p, ok, err := s.GetPrice(ctx, providerID, m.Name)
		if err != nil {
			return nil, err
		}
		if ok {
			out[m.Name] = p
		}
	}
	return out, nil
}

// Compile-time check: SQLiteStore implements Store.
var _ Store = (*SQLiteStore)(nil)
