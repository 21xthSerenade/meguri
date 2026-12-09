package modelsync

import "github.com/21xthSerenade/meguri/internal/providers"

// Diff describes what changed between the cached list and a fresh fetch.
type Diff struct {
	// Added are models in the fresh list that were not cached.
	Added []providers.ModelInfo
	// Removed are models that were cached but are gone upstream.
	Removed []providers.ModelInfo
	// Kept are models present in both.
	Kept []providers.ModelInfo
}

// DiffModels compares the cached list against a fresh fetch by model ID.
func DiffModels(old, fresh []providers.ModelInfo) Diff {
	oldByID := make(map[string]providers.ModelInfo, len(old))
	for _, m := range old {
		oldByID[m.ID] = m
	}
	freshByID := make(map[string]providers.ModelInfo, len(fresh))
	for _, m := range fresh {
		freshByID[m.ID] = m
	}
	var d Diff
	for _, m := range fresh {
		if _, ok := oldByID[m.ID]; ok {
			d.Kept = append(d.Kept, m)
		} else {
			d.Added = append(d.Added, m)
		}
	}
	for _, m := range old {
		if _, ok := freshByID[m.ID]; !ok {
			// Removed upstream: keep it listed, marked Deprecated.
			m.Deprecated = true
			d.Removed = append(d.Removed, m)
		}
	}
	return d
}

// Apply returns the list to store after a sync: the fresh list plus
// removed models kept with Deprecated=true, so existing chats can still
// show them but new chats never pick them.
func (d Diff) Apply() []providers.ModelInfo {
	out := append([]providers.ModelInfo(nil), d.Kept...)
	out = append(out, d.Added...)
	out = append(out, d.Removed...)
	return out
}
