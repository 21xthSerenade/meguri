package pricing

import "context"

// LastKnown returns the last stored price for a model together with
// whether one exists. It is the offline fallback: the stored price is
// used as-is, and its UpdatedAt tells the UI how stale it is. It never
// invents a price.
func (s *Service) LastKnown(ctx context.Context, providerID, modelID string) (Price, bool, error) {
	return s.store.GetPrice(ctx, providerID, modelID)
}
