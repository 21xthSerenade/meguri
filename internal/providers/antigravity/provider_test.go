package antigravity

import (
	"context"
	"testing"

	"github.com/21xthSerenade/meguri/internal/providers"
)

func TestDisabledByDefault(t *testing.T) {
	if !Metadata.Disabled {
		t.Fatal("Antigravity must be disabled by default")
	}
	if Metadata.RiskWarning == "" || Metadata.DisabledReason == "" {
		t.Fatal("Antigravity must carry a risk warning and disabled reason")
	}
	p := New(providers.Config{})
	if p.Health() != providers.HealthDisabled {
		t.Fatalf("health = %s, want Disabled", p.Health())
	}
	if _, err := p.Chat(context.Background(), providers.ChatRequest{Model: "antigravity-gemini-3-pro"}); err == nil {
		t.Fatal("Antigravity Chat succeeded, want disabled error")
	}
	if err := p.Test(context.Background()); err == nil {
		t.Fatal("Antigravity Test succeeded, want disabled error")
	}
	if _, err := p.DiscoverModels(context.Background()); err == nil {
		t.Fatal("Antigravity DiscoverModels succeeded, want disabled error")
	}
	if len(StaticModels) == 0 {
		t.Fatal("Antigravity static list is empty (display-only list required)")
	}
}
