package custom

import (
	"context"

	"github.com/21xthSerenade/meguri/internal/providers"
)

// Chat performs one non-streaming chat completion against the custom
// endpoint. The model must be named: custom providers have no default.
func (p *Provider) Chat(ctx context.Context, req providers.ChatRequest) (providers.ChatResponse, error) {
	return p.Base.Chat(ctx, req)
}

// ChatStream performs a streaming chat completion against the custom
// endpoint.
func (p *Provider) ChatStream(ctx context.Context, req providers.ChatRequest, fn func(providers.StreamChunk) error) error {
	return p.Base.ChatStream(ctx, req, fn)
}
