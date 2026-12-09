package custom

import (
	"context"

	"github.com/21xthSerenade/meguri/internal/providers"
)

// StaticModels is empty by design: a custom provider's models are
// auto-detected from its own endpoint (GET /models) when it is added.
// There is no fallback list to invent.
var StaticModels = []providers.ModelInfo{}

// DetectModels asks the custom endpoint for its model list. It is the
// auto-detect step run when the provider is added.
func DetectModels(ctx context.Context, p *Provider) ([]providers.ModelInfo, error) {
	return p.DiscoverModels(ctx)
}
