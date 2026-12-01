package cli

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const testConfigYAML = `version: 1
listen: :8080
providers:
  - name: groq
    type: groq
    keys: ["placeholder-key"]
    models: ["openai/gpt-oss-120b"]
  - name: gemini
    type: gemini
    keys: ["placeholder-key"]
    models: ["gemini-3.8-flash"]
router:
  order: [groq, gemini]
  aliases:
    auto: [groq, gemini]
    fast: [groq]
`

func writeTestConfig(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "meguri.yaml")
	if err := os.WriteFile(path, []byte(testConfigYAML), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	return path
}

func TestLoadChatConfig(t *testing.T) {
	// Missing file: the error tells the user how to create one.
	if _, err := loadChatConfig(filepath.Join(t.TempDir(), "nope.yaml"), ""); err == nil {
		t.Fatal("expected error for missing config")
	} else if !strings.Contains(err.Error(), "copy configs/meguri.example.yaml") {
		t.Errorf("error = %q, want the copy hint", err)
	}

	path := writeTestConfig(t)
	cfg, err := loadChatConfig(path, "")
	if err != nil {
		t.Fatalf("loadChatConfig: %v", err)
	}
	if cfg.Listen != ":8080" {
		t.Errorf("Listen = %q, want :8080", cfg.Listen)
	}
	cfg, err = loadChatConfig(path, ":9090")
	if err != nil {
		t.Fatalf("loadChatConfig with override: %v", err)
	}
	if cfg.Listen != ":9090" {
		t.Errorf("Listen = %q, want :9090 (override)", cfg.Listen)
	}
}

func TestDefaultModel(t *testing.T) {
	cfg := testConfig()
	if got := DefaultModel(cfg, nil); got != "auto" {
		t.Errorf("DefaultModel with auto alias = %q, want auto", got)
	}
	noAuto := testConfig()
	delete(noAuto.Router.Aliases, "auto")
	if got := DefaultModel(noAuto, nil); got != "fast" {
		t.Errorf("DefaultModel without auto = %q, want fast", got)
	}
	noAliases := testConfig()
	noAliases.Router.Aliases = nil
	models := []Model{{ID: "openai/gpt-oss-120b", Provider: "groq"}}
	if got := DefaultModel(noAliases, models); got != "openai/gpt-oss-120b" {
		t.Errorf("DefaultModel without aliases = %q, want first model", got)
	}
	if got := DefaultModel(noAliases, nil); got != "" {
		t.Errorf("DefaultModel with nothing = %q, want empty", got)
	}
}

func TestValidateModel(t *testing.T) {
	srv := fakeServer(t)
	defer srv.Close()
	cfg := testConfig()
	client := NewClient(srv.URL)
	ctx := context.Background()

	if got, err := validateModel(ctx, cfg, client, "auto"); err != nil || got != "auto" {
		t.Errorf("validateModel(auto) = (%q, %v)", got, err)
	}
	if got, err := validateModel(ctx, cfg, client, "gemini-3.8-flash"); err != nil || got != "gemini-3.8-flash" {
		t.Errorf("validateModel(concrete) = (%q, %v)", got, err)
	}
	if got, err := validateModel(ctx, cfg, client, "AUTO"); err != nil || got != "auto" {
		t.Errorf("validateModel(AUTO) = (%q, %v), want case-insensitive alias", got, err)
	}
	if _, err := validateModel(ctx, cfg, client, "nosuchmodel"); err == nil {
		t.Fatal("validateModel(nosuchmodel) succeeded, want error")
	} else if !strings.Contains(err.Error(), "unknown model") {
		t.Errorf("error = %q, want 'unknown model'", err)
	}
	if _, err := validateModel(ctx, cfg, client, "gpt"); err == nil {
		t.Fatal("validateModel(gpt) succeeded, want error")
	} else if !strings.Contains(err.Error(), "Did you mean") {
		t.Errorf("error = %q, want a suggestion", err)
	}
}

func TestUsageSummary(t *testing.T) {
	srv := fakeServer(t)
	defer srv.Close()
	cfg, err := loadChatConfig(writeTestConfig(t), "")
	if err != nil {
		t.Fatalf("loadChatConfig: %v", err)
	}
	got := usageSummary(context.Background(), cfg, NewClient(srv.URL))
	// fakeServer reports groq: 1 request, 15 tokens.
	want := " Providers: 2 · Requests today: 1 · Tokens today: 15"
	if got != want {
		t.Errorf("usageSummary = %q, want %q", got, want)
	}
	// A dead server still yields a line (zeroes), never an error.
	got = usageSummary(context.Background(), cfg, NewClient("http://127.0.0.1:1"))
	want = " Providers: 2 · Requests today: 0 · Tokens today: 0"
	if got != want {
		t.Errorf("usageSummary(dead) = %q, want %q", got, want)
	}
}

func TestRunOneShot(t *testing.T) {
	srv := fakeServer(t)
	defer srv.Close()

	// Capture stdout: runOneShot prints the streamed reply there.
	old := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe: %v", err)
	}
	os.Stdout = w
	code := runOneShot(context.Background(), NewClient(srv.URL), "auto", "Hello")
	w.Close()
	os.Stdout = old
	raw, err := io.ReadAll(r)
	if err != nil {
		t.Fatalf("read pipe: %v", err)
	}
	if code != 0 {
		t.Errorf("runOneShot exit code = %d, want 0", code)
	}
	if got := string(raw); !strings.Contains(got, "Hi there!") {
		t.Errorf("one-shot output = %q, want the streamed reply", got)
	}
}
