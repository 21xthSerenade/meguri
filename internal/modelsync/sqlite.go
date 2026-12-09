package modelsync

import (
	"context"
	"errors"
	"time"

	"github.com/21xthSerenade/meguri/internal/db"
	"github.com/21xthSerenade/meguri/internal/providers"
)

// SQLiteStore is the modelsync.Store backed by the models table. It is
// the store the app wires in; the in-memory store stays for tests.
// Model rows are keyed providerID + ":" + model name so the same model
// ID on two providers never collides.
type SQLiteStore struct {
	DB *db.DB
}

// NewSQLiteStore builds a SQLiteStore. DB is required.
func NewSQLiteStore(d *db.DB) (*SQLiteStore, error) {
	if d == nil {
		return nil, errors.New("modelsync: db is required")
	}
	return &SQLiteStore{DB: d}, nil
}

// GetModels returns the last synced list for a provider, if any.
func (s *SQLiteStore) GetModels(ctx context.Context, providerID string) (CachedList, bool, error) {
	rows, err := s.DB.ListModels(ctx, providerID, true)
	if err != nil {
		return CachedList{}, false, err
	}
	if len(rows) == 0 {
		return CachedList{}, false, nil
	}
	out := CachedList{FetchedAt: time.Time{}}
	for _, r := range rows {
		out.Models = append(out.Models, dbModelToInfo(r))
		if r.UpdatedAt.After(out.FetchedAt) {
			out.FetchedAt = r.UpdatedAt
		}
	}
	return out, true, nil
}

// SaveModels replaces the provider's stored list with list: models
// that disappeared are deleted, the rest are upserted.
func (s *SQLiteStore) SaveModels(ctx context.Context, providerID string, list CachedList) error {
	existing, err := s.DB.ListModels(ctx, providerID, true)
	if err != nil {
		return err
	}
	keep := make(map[string]bool, len(list.Models))
	for _, m := range list.Models {
		keep[m.ID] = true
	}
	for _, r := range existing {
		if !keep[r.Name] {
			if err := s.DB.DeleteModel(ctx, r.ID); err != nil {
				return err
			}
		}
	}
	for _, m := range list.Models {
		if err := s.DB.UpsertModel(ctx, db.Model{
			ID:           providerID + ":" + m.ID,
			ProviderID:   providerID,
			Name:         m.ID,
			DisplayName:  m.DisplayName,
			ContextSize:  m.ContextTokens,
			IsFree:       m.Free,
			Deprecated:   m.Deprecated,
			Capabilities: capsToStrings(m.Capabilities),
		}); err != nil {
			return err
		}
	}
	return nil
}

func dbModelToInfo(r db.Model) providers.ModelInfo {
	return providers.ModelInfo{
		ID:            r.Name,
		DisplayName:   r.DisplayName,
		ContextTokens: r.ContextSize,
		Free:          r.IsFree,
		Capabilities:  stringsToCaps(r.Capabilities),
		Deprecated:    r.Deprecated,
	}
}

func capsToStrings(caps []providers.Capability) []string {
	out := make([]string, 0, len(caps))
	for _, c := range caps {
		out = append(out, string(c))
	}
	return out
}

func stringsToCaps(raw []string) []providers.Capability {
	out := make([]providers.Capability, 0, len(raw))
	for _, c := range raw {
		out = append(out, providers.Capability(c))
	}
	return out
}

// Compile-time check: SQLiteStore implements Store.
var _ Store = (*SQLiteStore)(nil)
