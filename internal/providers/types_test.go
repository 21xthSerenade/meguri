package providers_test

import (
	"context"
	"errors"
	"testing"

	"github.com/21xthSerenade/meguri/internal/providers"
)

type stubBackend struct {
	hasCred bool
	chatErr error
}

func (s *stubBackend) HasCredential() bool { return s.hasCred }
func (s *stubBackend) Chat(ctx context.Context, req providers.ChatRequest) (providers.ChatResponse, error) {
	if s.chatErr != nil {
		return providers.ChatResponse{}, s.chatErr
	}
	return providers.ChatResponse{Content: "hi", Usage: providers.Usage{PromptTokens: 3, CompletionTokens: 4, TotalTokens: 7}}, nil
}
func (s *stubBackend) ChatStream(ctx context.Context, req providers.ChatRequest, fn func(providers.StreamChunk) error) error {
	return fn(providers.StreamChunk{Content: "hi", Done: true})
}
func (s *stubBackend) DiscoverModels(ctx context.Context) ([]providers.ModelInfo, error) {
	return []providers.ModelInfo{{ID: "m1"}}, nil
}
func (s *stubBackend) Test(ctx context.Context) error { return s.chatErr }

func TestStatusErrorRetryable(t *testing.T) {
	cases := []struct {
		code int
		want bool
	}{
		{0, true}, {400, false}, {401, true}, {403, true},
		{404, false}, {429, true}, {500, true}, {503, true},
	}
	for _, c := range cases {
		err := &providers.StatusError{StatusCode: c.code, Body: "x"}
		if got := providers.IsRetryable(err); got != c.want {
			t.Errorf("code %d retryable = %v, want %v", c.code, got, c.want)
		}
	}
	if providers.IsRetryable(errors.New("plain")) {
		t.Error("plain error reported retryable, want false")
	}
}

func TestBaseHealthTransitions(t *testing.T) {
	meta := providers.Metadata{ID: "t", Name: "T", Tier: providers.TierFree, Auth: providers.AuthAPIKey}
	b := providers.NewBase(meta, []providers.ModelInfo{{ID: "m1"}}, &stubBackend{hasCred: false})
	if got := b.Health(); got != providers.HealthNoKeyYet {
		t.Fatalf("no credential: health = %s, want No key yet", got)
	}
	b2 := providers.NewBase(meta, nil, &stubBackend{hasCred: true, chatErr: &providers.StatusError{StatusCode: 401, Body: "bad key"}})
	if _, err := b2.Chat(context.Background(), providers.ChatRequest{Model: "m1"}); err == nil {
		t.Fatal("Chat with failing backend succeeded, want error")
	}
	if got := b2.Health(); got != providers.HealthKeyRejected {
		t.Fatalf("401 failure: health = %s, want Key rejected", got)
	}
	b3 := providers.NewBase(meta, nil, &stubBackend{hasCred: true})
	if _, err := b3.Chat(context.Background(), providers.ChatRequest{Model: "m1"}); err != nil {
		t.Fatalf("Chat: %v", err)
	}
	if got := b3.Health(); got != providers.HealthReady {
		t.Fatalf("successful chat: health = %s, want Ready", got)
	}
}

func TestBaseModelIDsSkipsDeprecated(t *testing.T) {
	meta := providers.Metadata{ID: "t", Name: "T"}
	b := providers.NewBase(meta, []providers.ModelInfo{
		{ID: "a"}, {ID: "b", Deprecated: true},
	}, &stubBackend{})
	ids := b.ModelIDs()
	if len(ids) != 1 || ids[0] != "a" {
		t.Fatalf("ModelIDs = %v, want [a]", ids)
	}
}

func TestEvaluateHealth(t *testing.T) {
	if got := providers.EvaluateHealth(true, true, false, nil); got != providers.HealthDisabled {
		t.Errorf("disabled = %s, want Disabled", got)
	}
	if got := providers.EvaluateHealth(false, false, false, nil); got != providers.HealthNoKeyYet {
		t.Errorf("no key = %s, want No key yet", got)
	}
}
