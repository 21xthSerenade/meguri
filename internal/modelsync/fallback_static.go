package modelsync

import "github.com/21xthSerenade/meguri/internal/providers"

// Fallback returns a copy of the provider's static model list. It is
// used only when the live fetch fails (offline, bad key, provider
// down) so the app still has models to offer.
func Fallback(static []providers.ModelInfo) []providers.ModelInfo {
	return append([]providers.ModelInfo(nil), static...)
}
