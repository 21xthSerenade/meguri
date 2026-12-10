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

// RefreshAPIsOnly syncs only sources that can actually yield a price
// (machine-readable APIs and manual/default sources). Human pricing
// pages ("page" kind) are skipped: fetching them can never produce a
// price — the page is a document, not data — so a background round
// that GETs ~40 of them one by one only burns minutes and logs a
// wall of 404/403 warnings on every startup. Page sources are still
// checked on a manual refresh (RefreshAll), where the user asked.
func (s *Service) RefreshAPIsOnly(ctx context.Context) []SyncResult {
	out := make([]SyncResult, 0, len(s.sources))
	for id, src := range s.sources {
		if src.Kind() == "page" {
			continue
		}
		out = append(out, s.Sync(ctx, id))
	}
	return out
}
