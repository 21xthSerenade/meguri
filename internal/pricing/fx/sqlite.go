package fx

import (
	"context"
	"database/sql"
	"errors"

	"github.com/21xthSerenade/meguri/internal/db"
)

// SQLiteStore is the fx.Store backed by the fx_rates table, rows
// "USD_IDR" and "USD_JPY". A missing row means "no rate stored yet".
type SQLiteStore struct {
	DB *db.DB
}

// NewSQLiteStore builds a SQLiteStore. DB is required.
func NewSQLiteStore(d *db.DB) (*SQLiteStore, error) {
	if d == nil {
		return nil, errors.New("fx: db is required")
	}
	return &SQLiteStore{DB: d}, nil
}

// GetRate returns the last stored live rate, if both pairs are stored.
func (s *SQLiteStore) GetRate(ctx context.Context) (Rate, bool, error) {
	idr, err := s.DB.GetFXRate(ctx, "USD_IDR")
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Rate{}, false, nil
		}
		return Rate{}, false, err
	}
	jpy, err := s.DB.GetFXRate(ctx, "USD_JPY")
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Rate{}, false, nil
		}
		return Rate{}, false, err
	}
	fetched := idr.UpdatedAt
	if jpy.UpdatedAt.After(fetched) {
		fetched = jpy.UpdatedAt
	}
	return Rate{
		USDIDR:    idr.Rate,
		USDJPY:    jpy.Rate,
		FetchedAt: fetched,
		Stale:     false,
		Source:    "sqlite",
	}, true, nil
}

// SaveRate stores both pairs of a live rate.
func (s *SQLiteStore) SaveRate(ctx context.Context, r Rate) error {
	if r.USDIDR <= 0 || r.USDJPY <= 0 {
		return errors.New("fx: refusing to store a non-positive rate")
	}
	if err := s.DB.UpsertFXRate(ctx, db.FXRate{Pair: "USD_IDR", Rate: r.USDIDR}); err != nil {
		return err
	}
	return s.DB.UpsertFXRate(ctx, db.FXRate{Pair: "USD_JPY", Rate: r.USDJPY})
}

// Compile-time check: SQLiteStore implements Store.
var _ Store = (*SQLiteStore)(nil)
