package app

import (
	"context"
	"fmt"

	"github.com/21xthSerenade/meguri/internal/observability"
)

// Shutdown closes the database and marks the App closed. It is safe
// to call more than once; later calls are no-ops. Callers should give
// in-flight work a deadline via ctx, then call Shutdown. (Later
// slices add backup flush and server close here, in this same order:
// stop serving -> flush backup -> close DB.)
func (a *App) Shutdown(ctx context.Context) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed {
		return nil
	}
	a.closed = true
	done := make(chan error, 1)
	go func() {
		var err error
		if a.DB != nil {
			err = a.DB.Close()
		}
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil {
			return fmt.Errorf("app: close database: %w", err)
		}
		a.Logger.Info("meguri stopped", observability.F("version", Version))
		return nil
	case <-ctx.Done():
		return fmt.Errorf("app: shutdown timed out: %w", ctx.Err())
	}
}

// Closed reports whether Shutdown has run.
func (a *App) Closed() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.closed
}
