package config

import (
	"os"
	"path/filepath"
	"testing"
)

const validYAML = `version: 1
listen: ":8080"
providers:
  - name: groq
    type: groq
    base_url: https://api.groq.com/openai/v1
    keys: [gsk-test]
    models: [llama-3.3-70b-versatile]
router:
  order: [groq]
  aliases:
    auto: [groq]
`

func writeTemp(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "meguri.yaml")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestLoadValid(t *testing.T) {
	cfg, err := Load(writeTemp(t, validYAML))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Version != 1 || cfg.Listen != ":8080" {
		t.Fatalf("unexpected config: %+v", cfg)
	}
	if len(cfg.Providers) != 1 || cfg.Providers[0].Name != "groq" {
		t.Fatalf("unexpected providers: %+v", cfg.Providers)
	}
}

func TestLoadDefaultsListen(t *testing.T) {
	yaml := "version: 1\nproviders:\n  - name: groq\n    type: groq\n    keys: [k]\n    models: [m]\nrouter:\n  order: [groq]\n"
	cfg, err := Load(writeTemp(t, yaml))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Listen != ":8080" {
		t.Fatalf("want default listen :8080, got %q", cfg.Listen)
	}
}

func TestLoadRejects(t *testing.T) {
	cases := map[string]string{
		"bad version":  "version: 99\nproviders:\n  - name: a\n    type: groq\n    keys: [k]\n    models: [m]\n",
		"no providers": "version: 1\nproviders: []\n",
		"unknown type": "version: 1\nproviders:\n  - name: a\n    type: wat\n    keys: [k]\n    models: [m]\n",
		"dup name":     "version: 1\nproviders:\n  - name: a\n    type: groq\n    keys: [k]\n    models: [m]\n  - name: a\n    type: groq\n    keys: [k]\n    models: [m]\n",
		"no keys":      "version: 1\nproviders:\n  - name: a\n    type: groq\n    keys: []\n    models: [m]\n",
		"bad order":    "version: 1\nproviders:\n  - name: a\n    type: groq\n    keys: [k]\n    models: [m]\nrouter:\n  order: [nope]\n",
		"bad alias":    "version: 1\nproviders:\n  - name: a\n    type: groq\n    keys: [k]\n    models: [m]\nrouter:\n  aliases:\n    auto: [nope]\n",
	}
	for name, yaml := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := Load(writeTemp(t, yaml)); err == nil {
				t.Fatalf("expected Load to fail")
			}
		})
	}
}

func TestLoadMissingFile(t *testing.T) {
	if _, err := Load(filepath.Join(t.TempDir(), "nope.yaml")); err == nil {
		t.Fatalf("expected Load to fail on missing file")
	}
}
