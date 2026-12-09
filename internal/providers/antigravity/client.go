package antigravity

import (
	"context"

	"github.com/21xthSerenade/meguri/internal/providers"
)

// stubBackend is a providers.ChatBackend that always refuses. It exists
// so Antigravity can be registered and displayed without any working
// proxy path to Google's Cloud Code Assist API.
type stubBackend struct{}

func newStubBackend() *stubBackend { return &stubBackend{} }

// HasCredential is false: no Antigravity account can be connected in
// this slice.
func (s *stubBackend) HasCredential() bool { return false }

// Chat always refuses.
func (s *stubBackend) Chat(ctx context.Context, req providers.ChatRequest) (providers.ChatResponse, error) {
	return providers.ChatResponse{}, ErrDisabled
}

// ChatStream always refuses.
func (s *stubBackend) ChatStream(ctx context.Context, req providers.ChatRequest, fn func(providers.StreamChunk) error) error {
	return ErrDisabled
}

// DiscoverModels always refuses.
func (s *stubBackend) DiscoverModels(ctx context.Context) ([]providers.ModelInfo, error) {
	return nil, ErrDisabled
}

// Test always refuses.
func (s *stubBackend) Test(ctx context.Context) error { return ErrDisabled }

// Compile-time check: stubBackend implements providers.ChatBackend.
var _ providers.ChatBackend = (*stubBackend)(nil)
