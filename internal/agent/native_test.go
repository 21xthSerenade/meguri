package agent

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/21xthSerenade/meguri/internal/providers"
)

// --- C12: native provider tool calling ---

// TestNativeToolLoopWritesViaTool proves the native path: the
// ChatTools hook drives a real write_file call and the run is
// labelled "native" (not "structured").
func TestNativeToolLoopWritesViaTool(t *testing.T) {
	ctx := context.Background()
	svc := testService(t)
	called := 0
	svc.ChatTools = func(ctx context.Context, model string, messages []providers.Message, tools []ToolDef, execute func(ToolCall) (string, error), onText func(string) error) (ChatResult, error) {
		// The hook must receive the tools as a parameter, not as
		// text pasted into the system prompt.
		if len(tools) != len(AgentTools()) {
			t.Errorf("hook got %d tools, want %d", len(tools), len(AgentTools()))
		}
		for _, m := range messages {
			if strings.Contains(m.Content, "```toolcall") {
				t.Errorf("native hook messages must not carry the structured toolcall prompt: %q", m.Content)
			}
		}
		called++
		if called == 1 {
			result, err := execute(ToolCall{Name: "write_file", Arguments: map[string]any{"path": "index.html", "content": "<h1>native</h1>\n"}})
			if err != nil {
				t.Fatalf("execute write_file: %v", err)
			}
			if !strings.Contains(result, "wrote index.html") {
				t.Fatalf("execute result = %q", result)
			}
		}
		if err := onText("Selesai, file sudah ditulis.\n"); err != nil {
			return ChatResult{}, err
		}
		return ChatResult{Usage: Usage{PromptTokens: 10, CompletionTokens: 5, TotalTokens: 15}}, nil
	}
	run, _, err := svc.CreateRun(ctx, "buatkan website hello", "auto", "chat-1", "auto")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Permission(ctx, run.ID, true, "execute"); err != nil {
		t.Fatal(err)
	}
	done, err := svc.Execute(ctx, run.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	if done.Status != StatusCompleted {
		t.Fatalf("status = %s, error %q", done.Status, done.Error)
	}
	if done.ToolMode != ToolModeNative {
		t.Fatalf("tool_mode = %q, want native", done.ToolMode)
	}
	if done.ToolCalls != 1 {
		t.Fatalf("tool_calls = %d, want 1", done.ToolCalls)
	}
	raw, err := os.ReadFile(filepath.Join(svc.workDir(done), "index.html"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "<h1>native</h1>") {
		t.Fatalf("index.html = %q, want the native-tool-written content", raw)
	}
	if !strings.Contains(done.Result, "native") {
		t.Fatalf("result %q does not label the native mode", done.Result)
	}
}

// TestNativeToolLoopNoCallIsNotNative proves a native-hook run in
// which the model calls no tool is NOT labelled "native": the
// fenced fallback labels it "fallback_fenced" honestly.
func TestNativeToolLoopNoCallIsNotNative(t *testing.T) {
	ctx := context.Background()
	svc := testService(t)
	svc.ChatTools = func(ctx context.Context, model string, messages []providers.Message, tools []ToolDef, execute func(ToolCall) (string, error), onText func(string) error) (ChatResult, error) {
		if err := onText("```index.html\n<h1>fenced</h1>\n```\nSelesai.\n"); err != nil {
			return ChatResult{}, err
		}
		return ChatResult{}, nil
	}
	run, _, err := svc.CreateRun(ctx, "buatkan website hello", "auto", "chat-1", "auto")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Permission(ctx, run.ID, true, "execute"); err != nil {
		t.Fatal(err)
	}
	done, err := svc.Execute(ctx, run.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	if done.ToolMode != ToolModeFallbackFenced {
		t.Fatalf("tool_mode = %q, want fallback_fenced (no native call ran)", done.ToolMode)
	}
}

// TestNativeUnsupportedFallsBackToStructured proves the honest
// per-provider fallback: when the native hook fails with
// ErrToolsUnsupported (no candidate supports native tools), the
// run falls back to the structured loop and is labelled
// "structured" or "fallback_fenced" — never "native".
func TestNativeUnsupportedFallsBackToStructured(t *testing.T) {
	ctx := context.Background()
	svc := testService(t)
	svc.ChatTools = func(ctx context.Context, model string, messages []providers.Message, tools []ToolDef, execute func(ToolCall) (string, error), onText func(string) error) (ChatResult, error) {
		return ChatResult{}, providers.ErrToolsUnsupported
	}
	calls := 0
	svc.ChatStream = func(ctx context.Context, model string, messages []providers.Message, onText func(string) error) (ChatResult, error) {
		calls++
		var text string
		if calls == 1 {
			text = "Saya tulis dulu filenya:\n```toolcall\n{\"tool\": \"write_file\", \"arguments\": {\"path\": \"index.html\", \"content\": \"<h1>structured fallback</h1>\\n\"}}\n```\n"
		} else {
			text = "Selesai.\n"
		}
		if err := onText(text); err != nil {
			return ChatResult{}, err
		}
		return ChatResult{}, nil
	}
	run, _, err := svc.CreateRun(ctx, "buatkan website hello", "auto", "chat-1", "auto")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Permission(ctx, run.ID, true, "execute"); err != nil {
		t.Fatal(err)
	}
	done, err := svc.Execute(ctx, run.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	if done.Status != StatusCompleted {
		t.Fatalf("status = %s, error %q", done.Status, done.Error)
	}
	if done.ToolMode != ToolModeStructured {
		t.Fatalf("tool_mode = %q, want structured", done.ToolMode)
	}
	raw, err := os.ReadFile(filepath.Join(svc.workDir(done), "index.html"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "structured fallback") {
		t.Fatalf("index.html = %q, want the structured-fallback content", raw)
	}
}

// TestNativeOtherErrorFailsHonestly proves a native-hook failure
// that is NOT ErrToolsUnsupported fails the step honestly instead
// of silently falling back to the structured loop.
func TestNativeOtherErrorFailsHonestly(t *testing.T) {
	ctx := context.Background()
	svc := testService(t)
	svc.ChatTools = func(ctx context.Context, model string, messages []providers.Message, tools []ToolDef, execute func(ToolCall) (string, error), onText func(string) error) (ChatResult, error) {
		return ChatResult{}, context.DeadlineExceeded
	}
	svc.ChatStream = fakeDraft("```index.html\n<h1>must not run</h1>\n```\n")
	run, _, err := svc.CreateRun(ctx, "buatkan website hello", "auto", "chat-1", "auto")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Permission(ctx, run.ID, true, "execute"); err != nil {
		t.Fatal(err)
	}
	_, err = svc.Execute(ctx, run.ID, nil)
	if err == nil {
		t.Fatal("native hook failure must fail the run, not fall back silently")
	}
}
