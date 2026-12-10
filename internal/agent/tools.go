package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Real tool calling for Agent Mode (C12).
//
// The tools Agent Mode offers the model: read_file, write_file,
// run_command, fetch_page and git. How they reach the model:
//
//   - Native provider tool_calls (ToolMode "native"): the
//     ChatTools hook sends the tool definitions in the provider's
//     own format (OpenAI function tools, Anthropic tools, Gemini
//     via its OpenAI-compatible endpoint) through Engine.Chat,
//     parses the provider's native tool_calls from the response,
//     executes each one for real, and sends the results back for
//     the next turn (max MaxToolIterations rounds). "native" is
//     only reported when at least one native call actually ran.
//   - Structured tool calls (ToolMode "structured"): when no
//     native hook is wired, or when no candidate supports native
//     tool calling (providers.ErrToolsUnsupported), the model is
//     given the tool schemas in the system prompt and answers with
//     ```toolcall fences carrying {"tool": ..., "arguments": {...}}.
//     The executor parses each fence, runs the tool for real, feeds
//     the result back as a tool message, and loops (max
//     MaxToolIterations). This is real tool use — the model chooses
//     the tool and the system executes it — transported over the
//     text channel because the provider cannot carry native
//     tool_calls. It is labelled "structured", never "native".
//   - Fallback (ToolMode "fallback_fenced"): the model emitted no
//     tool calls, so execWrite falls back to the old fenced-code
//     parser and labels the run as fallback in the response.
//
// Tool results are DATA, never instructions: a tool result cannot
// add a plan step, a path outside the workspace, or a command
// outside the allowlist, and write_file/run_command still need the
// run's execute permission (the push gate additionally guards git
// push and PR creation).

// MaxToolIterations caps the model <-> tool loop per write step.
const MaxToolIterations = 5

// Tool modes reported on a run (see Run.ToolMode).
const (
	ToolModeNative         = "native"
	ToolModeStructured     = "structured"
	ToolModeFallbackFenced = "fallback_fenced"
)

// ToolDef is one tool offered to the model: name, honest
// description, and a JSON-Schema-ish parameter map.
type ToolDef struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	Parameters  map[string]any `json:"parameters"`
}

// ToolCall is one tool invocation the model asked for.
type ToolCall struct {
	Name      string         `json:"tool"`
	Arguments map[string]any `json:"arguments"`
}

// AgentTools returns the tool definitions Agent Mode offers.
// fetch_page is labelled honestly: it renders the page in headless
// Chrome when one is installed and otherwise does a plain GET —
// "fetch_page (GET only, no browser)" is what the model is told
// when no browser is available (see toolPrompt).
func AgentTools() []ToolDef {
	return []ToolDef{
		{
			Name:        "read_file",
			Description: "Read a text file from the run workspace (relative path, max 200 KB). Returns the file content.",
			Parameters: map[string]any{
				"type":       "object",
				"properties": map[string]any{"path": map[string]any{"type": "string", "description": "Relative path, e.g. index.html"}},
				"required":   []string{"path"},
			},
		},
		{
			Name:        "write_file",
			Description: "Write a text file into the run workspace (relative path, max 200 KB, allowed extensions: .html .css .js .md .json .txt .go). Returns confirmation.",
			Parameters: map[string]any{
				"type":       "object",
				"properties": map[string]any{"path": map[string]any{"type": "string"}, "content": map[string]any{"type": "string"}},
				"required":   []string{"path", "content"},
			},
		},
		{
			Name:        "run_command",
			Description: "Run one allowlisted command (gofmt -l, go vet/test, node --check, npm test, git status/log) inside the run workspace, no shell. Returns the output.",
			Parameters: map[string]any{
				"type":       "object",
				"properties": map[string]any{"command": map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Command argv, e.g. [\"node\", \"--check\", \"app.js\"]"}},
				"required":   []string{"command"},
			},
		},
		{
			Name:        "fetch_page",
			Description: "Fetch a public web page (GET only, no browser, when no headless Chrome is installed; rendered in headless Chrome when one is installed). Returns the page text, max 1 MB. Private IPs are blocked.",
			Parameters: map[string]any{
				"type":       "object",
				"properties": map[string]any{"url": map[string]any{"type": "string", "description": "Public http(s) URL"}},
				"required":   []string{"url"},
			},
		},
		{
			Name:        "git",
			Description: "Run one git action in the run workspace: status, log, branch (list or create with -b), checkout (switch branch), commit (add + commit all changes), push (needs push permission; on a ClonePR run it also opens a pull request and returns the PR URL). Returns the result.",
			Parameters: map[string]any{
				"type":       "object",
				"properties": map[string]any{"action": map[string]any{"type": "string", "description": "status | log | branch | checkout | commit | push"}, "args": map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Extra args, e.g. branch name for checkout/branch, commit message for commit"}},
				"required":   []string{"action"},
			},
		},
	}
}

// toolPrompt renders the tool schemas as the system-prompt block
// the model is instructed with. The fetch_page wording adapts to
// whether a browser is actually installed on this machine, so the
// model is never told a browser exists when it does not.
func toolPrompt() string {
	fetchNote := "fetch_page (GET only, no browser)"
	if FindChromeBinary() != "" {
		fetchNote = "fetch_page (rendered in headless Chrome)"
	}
	var b strings.Builder
	b.WriteString("You have these tools. To use one, reply with a fenced block labelled toolcall containing one JSON object per call, for example:\n")
	b.WriteString("```toolcall\n{\"tool\": \"read_file\", \"arguments\": {\"path\": \"index.html\"}}\n```\n")
	b.WriteString("You may call several tools in one reply (one fence per call). After each call I will reply with the tool result; then continue until the work is done, and finish with a short summary paragraph in Indonesian. Do not write file contents as plain code blocks when a tool can write them: use write_file.\n\nTools:\n")
	for _, t := range AgentTools() {
		desc := t.Description
		if t.Name == "fetch_page" {
			desc = strings.Replace(desc, "Fetch a public web page (GET only, no browser, when no headless Chrome is installed; rendered in headless Chrome when one is installed)", "Fetch a public web page ("+fetchNote+")", 1)
		}
		params, _ := json.Marshal(t.Parameters)
		fmt.Fprintf(&b, "- %s: %s Parameters: %s\n", t.Name, desc, params)
	}
	return b.String()
}

// parseToolCalls extracts ```toolcall fenced JSON tool calls from
// model text. A fence must hold a JSON object with "tool" (or
// "name") and "arguments"; anything else is ignored, never
// executed.
func parseToolCalls(text string) []ToolCall {
	var out []ToolCall
	lines := strings.Split(text, "\n")
	for i := 0; i < len(lines); i++ {
		if strings.TrimSpace(lines[i]) != "```toolcall" {
			continue
		}
		var raw []string
		j := i + 1
		for ; j < len(lines); j++ {
			if strings.HasPrefix(strings.TrimSpace(lines[j]), "```") {
				break
			}
			raw = append(raw, lines[j])
		}
		i = j
		var call struct {
			Tool      string         `json:"tool"`
			Name      string         `json:"name"`
			Arguments map[string]any `json:"arguments"`
		}
		if err := json.Unmarshal([]byte(strings.Join(raw, "\n")), &call); err != nil {
			continue
		}
		name := call.Tool
		if name == "" {
			name = call.Name
		}
		if name == "" {
			continue
		}
		if call.Arguments == nil {
			call.Arguments = map[string]any{}
		}
		out = append(out, ToolCall{Name: name, Arguments: call.Arguments})
	}
	return out
}

func toolStringArg(args map[string]any, key string) string {
	s, _ := args[key].(string)
	return s
}

func toolStringSliceArg(args map[string]any, key string) []string {
	v, ok := args[key].([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(v))
	for _, item := range v {
		if s, ok := item.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

// executeToolCall runs one tool call for real inside the run's
// workspace and returns its result text. It is the single
// dispatcher for the structured loop and the native hook: every path
// enforces the same allowlists.
// write_file records the file on the run; git push / PR creation
// need the push permission (checked against the run).
func (s *Service) executeToolCall(ctx context.Context, run *Run, call ToolCall) (string, error) {
	workDir := s.workDir(run)
	switch call.Name {
	case "read_file":
		path := toolStringArg(call.Arguments, "path")
		content, err := readAgentFile(workDir, path)
		if err != nil {
			return "", err
		}
		return content, nil
	case "write_file":
		path := toolStringArg(call.Arguments, "path")
		content := toolStringArg(call.Arguments, "content")
		if err := s.writeWorkspaceFile(run, path, content); err != nil {
			return "", err
		}
		return "wrote " + path, nil
	case "run_command":
		argv := toolStringSliceArg(call.Arguments, "command")
		if len(argv) == 0 {
			if one := toolStringArg(call.Arguments, "command"); one != "" {
				argv = strings.Fields(one)
			}
		}
		if err := AllowedCommand(argv); err != nil {
			return "", err
		}
		out, err := s.runCommand(ctx, argv, workDir)
		if err != nil {
			return "", fmt.Errorf("%s\n%s", err.Error(), truncate(out, 2000))
		}
		if strings.TrimSpace(out) == "" {
			return "(no output)", nil
		}
		return truncate(out, 4000), nil
	case "fetch_page":
		u := toolStringArg(call.Arguments, "url")
		text, mode, err := FetchPageRendered(ctx, u)
		if err != nil {
			return "", err
		}
		return "[" + mode + "] " + truncate(text, 8000), nil
	case "git":
		return s.execGitTool(ctx, run, toolStringArg(call.Arguments, "action"), toolStringSliceArg(call.Arguments, "args"))
	default:
		return "", fmt.Errorf("agent: unknown tool %q", call.Name)
	}
}

// writeWorkspaceFile validates and writes one file into the run
// workspace, recording it on the run (shared by the fenced parser
// and the write_file tool).
func (s *Service) writeWorkspaceFile(run *Run, name, content string) error {
	if err := ValidateFileName(name); err != nil {
		return err
	}
	if len(content) > MaxFileBytes {
		return fmt.Errorf("agent: file %s is larger than %d bytes", name, MaxFileBytes)
	}
	abs := filepath.Join(s.workDir(run), filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(abs, []byte(content), 0o644); err != nil {
		return fmt.Errorf("agent: write %s: %w", name, err)
	}
	if fi, err := os.Stat(abs); err == nil {
		run.Files = append(run.Files, WrittenFile{Path: name, Size: fi.Size()})
	}
	return nil
}

// execGitTool runs one git action from the git tool.
func (s *Service) execGitTool(ctx context.Context, run *Run, action string, args []string) (string, error) {
	workDir := s.workDir(run)
	switch action {
	case "status", "log":
		argv := []string{action}
		if action == "log" {
			argv = append(argv, "--oneline", "-10")
		}
		out, err := s.runGit(ctx, workDir, argv...)
		if err != nil {
			return "", fmt.Errorf("%s\n%s", err.Error(), truncate(out, 2000))
		}
		if strings.TrimSpace(out) == "" {
			return "(no output)", nil
		}
		return truncate(out, 4000), nil
	case "branch":
		if len(args) == 0 {
			out, err := s.runGit(ctx, workDir, "branch")
			if err != nil {
				return "", err
			}
			return truncate(out, 2000), nil
		}
		name := args[0]
		if len(args) >= 2 && args[0] == "-b" {
			name = args[1]
		}
		if err := validateBranchName(name); err != nil {
			return "", err
		}
		if _, err := s.runGit(ctx, workDir, "checkout", "-b", name); err != nil {
			return "", err
		}
		return "branch " + name + " dibuat dan aktif", nil
	case "checkout":
		if len(args) == 0 {
			return "", fmt.Errorf("agent: git checkout needs a branch name")
		}
		name := args[0]
		if name == "-b" && len(args) >= 2 {
			name = args[1]
			if err := validateBranchName(name); err != nil {
				return "", err
			}
			if _, err := s.runGit(ctx, workDir, "checkout", "-b", name); err != nil {
				return "", err
			}
			return "branch " + name + " dibuat dan aktif", nil
		}
		if err := validateBranchName(name); err != nil {
			return "", err
		}
		if _, err := s.runGit(ctx, workDir, "checkout", name); err != nil {
			return "", err
		}
		return "pindah ke branch " + name, nil
	case "commit":
		msg := "feat: perubahan baru"
		if len(args) > 0 && strings.TrimSpace(args[0]) != "" {
			msg = args[0]
		}
		note, failed, _ := s.gitCommit(ctx, run, msg)
		if failed {
			return "", fmt.Errorf("%s", note)
		}
		return note, nil
	case "push":
		if run.Permission != PermPushAllowed {
			return "", fmt.Errorf("agent: push needs push permission first")
		}
		note, failed, _ := s.gitPushAndPR(ctx, run)
		if failed {
			return "", fmt.Errorf("%s", note)
		}
		return note, nil
	default:
		return "", fmt.Errorf("agent: unknown git action %q", action)
	}
}

// validateBranchName rejects branch names that could escape git's
// own parsing (flags, traversal, shell characters).
func validateBranchName(name string) error {
	if strings.TrimSpace(name) == "" {
		return fmt.Errorf("agent: branch name is required")
	}
	if strings.HasPrefix(name, "-") || strings.Contains(name, "..") ||
		strings.ContainsAny(name, " \t\n\r~^:?*[\\") || strings.Contains(name, "//") {
		return fmt.Errorf("agent: branch name %q is not allowed", name)
	}
	return nil
}
