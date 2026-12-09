package claudecode

import (
	"context"

	"github.com/21xthSerenade/meguri/internal/providers"
)

// Chat performs one non-streaming chat completion, defaulting to
// DefaultModel when the request names no model.
func (p *Provider) Chat(ctx context.Context, req providers.ChatRequest) (providers.ChatResponse, error) {
	if req.Model == "" {
		req.Model = DefaultModel
	}
	return p.Base.Chat(ctx, req)
}

// ChatStream performs a streaming chat completion, defaulting to
// DefaultModel when the request names no model.
func (p *Provider) ChatStream(ctx context.Context, req providers.ChatRequest, fn func(providers.StreamChunk) error) error {
	if req.Model == "" {
		req.Model = DefaultModel
	}
	return p.Base.ChatStream(ctx, req, fn)
}
