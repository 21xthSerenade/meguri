package main

import (
	"context"

	"github.com/21xthSerenade/meguri/internal/app"
	"github.com/21xthSerenade/meguri/internal/db"
	"github.com/21xthSerenade/meguri/internal/observability"
	"github.com/21xthSerenade/meguri/internal/providers"
)

// seedRegistryProviders writes one row per registry provider into the
// providers table. This used to never happen anywhere: the table
// stayed empty on a fresh start, so models.provider_id REFERENCES
// providers(id) rejected every model row, the models table stayed
// empty, and every pricing upsert then failed its own FOREIGN KEY
// check against models(id). Seeding is idempotent (upsert) and runs
// before accounts load and before any model sync, so the FK chain
// providers -> models -> model_pricing holds from the first sync.
func seedRegistryProviders(ctx context.Context, a *app.App, registry *providers.Registry) {
	if a == nil || a.DB == nil || registry == nil {
		return
	}
	seeded := 0
	for _, id := range registry.IDs() {
		p, err := registry.BuildFresh(id, providers.Config{})
		if err != nil {
			continue
		}
		meta := p.Metadata()
		if err := a.DB.UpsertProvider(ctx, db.Provider{
			ID:       meta.ID,
			Name:     meta.Name,
			Tier:     string(meta.Tier),
			AuthKind: string(meta.Auth),
			Enabled:  true,
		}); err != nil {
			a.Logger.Warn("seed provider failed", observability.F("provider", id), observability.F("err", err))
			continue
		}
		seeded++
	}
	a.Logger.Info("providers seeded", observability.F("count", seeded))
}
