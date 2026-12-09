package modelsync

import (
	"context"

	"github.com/21xthSerenade/meguri/internal/providers"
)

// ProviderLike is the part of a provider model sync needs.
type ProviderLike interface {
	ID() string
	DiscoverModels(ctx context.Context) ([]providers.ModelInfo, error)
}

// Fetch asks the provider for its current model list.
func Fetch(ctx context.Context, p ProviderLike) ([]providers.ModelInfo, error) {
	return p.DiscoverModels(ctx)
}
