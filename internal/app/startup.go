package app

import (
	"context"
	"fmt"

	"github.com/21xthSerenade/meguri/internal/observability"
)

// Start confirms the assembled App is ready: the DB answers and the
// schema version is known. Startup order, owned by New in app.go, is
// config validation -> data dirs -> DB open (migrations run inside
// Open) -> done. Start is the health gate before the server begins
// serving; it must not start the server on a half-built App.
func (a *App) Start(ctx context.Context) error {
	if a.DB == nil {
		return fmt.Errorf("app: no database (App not built with New?)")
	}
	if err := a.DB.Ping(ctx); err != nil {
		return fmt.Errorf("app: database ping: %w", err)
	}
	v, err := a.DB.SchemaVersion(ctx)
	if err != nil {
		return fmt.Errorf("app: schema version: %w", err)
	}
	a.Logger.Info("meguri ready", observability.F("version", Version), observability.F("schema_version", v))
	return nil
}
