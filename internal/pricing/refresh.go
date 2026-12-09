package pricing

import "context"

// Refresh is the manual "Refresh Harga" action from the provider detail
// and Budget pages. It is Sync under a user-facing name.
func (s *Service) Refresh(ctx context.Context, providerID string) SyncResult {
	return s.Sync(ctx, providerID)
}

// RefreshAll syncs every registered source and returns one result per
// provider. One provider's failure does not stop the others.
func (s *Service) RefreshAll(ctx context.Context) []SyncResult {
	out := make([]SyncResult, 0, len(s.sources))
	for id := range s.sources {
		out = append(out, s.Sync(ctx, id))
	}
	return out
}
