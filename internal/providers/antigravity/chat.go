package antigravity

import (
	"context"

	"github.com/21xthSerenade/meguri/internal/providers"
)

// Chat always refuses: Antigravity is disabled by default (see
// provider.go). There is no working proxy path in this slice.
func (p *Provider) Chat(ctx context.Context, req providers.ChatRequest) (providers.ChatResponse, error) {
	return providers.ChatResponse{}, ErrDisabled
}

// ChatStream always refuses: Antigravity is disabled by default.
func (p *Provider) ChatStream(ctx context.Context, req providers.ChatRequest, fn func(providers.StreamChunk) error) error {
	return ErrDisabled
}
