package pricing

import "context"

// RefreshAll syncs every registered source and returns one result per
// provider. One provider's failure does not stop the others.
func (s *Service) RefreshAll(ctx context.Context) []SyncResult {
	out := make([]SyncResult, 0, len(s.sources))
	for id := range s.sources {
		out = append(out, s.Sync(ctx, id))
	}
	return out
}
