package providers_test

import (
	"testing"

	"github.com/21xthSerenade/meguri/internal/providers"
	_ "github.com/21xthSerenade/meguri/internal/providers/anthropic"
	_ "github.com/21xthSerenade/meguri/internal/providers/antigravity"
	_ "github.com/21xthSerenade/meguri/internal/providers/catalog"
	_ "github.com/21xthSerenade/meguri/internal/providers/claudecode"
	_ "github.com/21xthSerenade/meguri/internal/providers/custom"
	_ "github.com/21xthSerenade/meguri/internal/providers/deepseek"
	_ "github.com/21xthSerenade/meguri/internal/providers/gemini"
	_ "github.com/21xthSerenade/meguri/internal/providers/groq"
	_ "github.com/21xthSerenade/meguri/internal/providers/mistral"
	_ "github.com/21xthSerenade/meguri/internal/providers/muse"
	_ "github.com/21xthSerenade/meguri/internal/providers/openai"
)

func TestDefaultRegistryHasAllProviders(t *testing.T) {
	want := []string{"ai21", "aleph", "amazonq", "anthropic", "antigravity", "anyscale", "aya", "azure", "bedrock", "blackbox", "cerebras", "claudecode", "cloudflare", "codeium", "cody", "cohere", "commandr", "cursor", "custom", "dashscope", "deepinfra", "deepseek", "doubao", "elevenlabs", "ernie", "falcon", "fireworks", "gemini", "gemma", "githubmodels", "glm", "grok", "groq", "huggingface", "hunyuan", "hyperbolic", "jetbrains", "kilo", "kimi", "lepton", "llama", "metaai", "midjourney", "minimax", "mistral", "mixtral", "muse", "novita", "nvidia", "octoai", "ollama", "openai", "openrouter", "perplexity", "phi", "qwen", "replicate", "runway", "sambanova", "solar", "stability", "stepfun", "tabnine", "together", "vertex", "windsurf", "yi"}
	ids := providers.DefaultRegistry().IDs()
	if len(ids) != len(want) {
		t.Fatalf("registry has %d providers, want %d: %v", len(ids), len(want), ids)
	}
	for i, id := range want {
		if ids[i] != id {
			t.Fatalf("registry ids[%d] = %q, want %q (full: %v)", i, ids[i], id, ids)
		}
	}
}

func TestRegistryDuplicateRegisterFails(t *testing.T) {
	r := providers.NewRegistry()
	f := func(cfg providers.Config) (providers.Provider, error) { return nil, nil }
	if err := r.Register("x", f); err != nil {
		t.Fatalf("first register failed: %v", err)
	}
	if err := r.Register("x", f); err == nil {
		t.Fatal("second register of same id succeeded, want error")
	}
}

func TestRegistryBuildUnknownFails(t *testing.T) {
	r := providers.NewRegistry()
	if _, err := r.Build("nope", providers.Config{}); err == nil {
		t.Fatal("Build of unregistered provider succeeded, want error")
	}
}

func TestRegistryBuildAndLookup(t *testing.T) {
	r := providers.DefaultRegistry()
	p, err := r.Build("openai", providers.Config{})
	if err != nil {
		t.Fatalf("Build openai: %v", err)
	}
	if p.ID() != "openai" || p.Name() != "OpenAI" {
		t.Fatalf("built provider = %s/%s, want openai/OpenAI", p.ID(), p.Name())
	}
	if got := r.Lookup("openai"); got != p {
		t.Fatal("Lookup did not return the built instance")
	}
	if p.Health() != providers.HealthNoKeyYet {
		t.Fatalf("Health with no key = %s, want No key yet", p.Health())
	}
}

func TestAntigravityDisabledInRegistry(t *testing.T) {
	p, err := providers.DefaultRegistry().Build("antigravity", providers.Config{})
	if err != nil {
		t.Fatalf("Build antigravity: %v", err)
	}
	if p.Health() != providers.HealthDisabled {
		t.Fatalf("Antigravity health = %s, want Disabled", p.Health())
	}
	if p.Metadata().DisabledReason == "" || p.Metadata().RiskWarning == "" {
		t.Fatal("Antigravity must carry a disabled reason and a risk warning")
	}
}
