package agent

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// MCP server (Gap 6): a minimal stdio JSON-RPC 2.0 server
// (`meguri mcp`) exposing the agent tools — read_file, write_file,
// run_command, fetch_page — to MCP clients (e.g. Claude Desktop,
// editor agents). It speaks newline-delimited JSON-RPC on stdin /
// stdout and nothing else; logs go to stderr, never stdout, so the
// protocol stream stays clean.
//
// NOTE (v0.3.0 deviation D5.1): this MCP server was added in Gap 6
// and is optional / outside the v0.3.0 spec as approved — it is
// kept as-is pending Arief's decision on whether Meguri should
// ship an MCP server at all. Do not expand it (no new tools, no
// new transports) until that decision lands.
//
// Permission gate: the same gate Agent Mode uses. Reads and page
// fetches always run (fetch_page still blocks private IPs; reads
// stay inside the agent workspace). Writes and commands need
// allowWrite — granted explicitly by the user at launch
// (`meguri mcp --allow-write`) — without it, write_file and
// run_command answer with a tool error telling the user how to
// enable them. Nothing here bypasses AllowedCommand,
// ValidateFileName, or the workspace confinement.

const mcpProtocolVersion = "2024-11-05"
const mcpServerVersion = "0.3.0"

// mcpTool is one tool in tools/list.
type mcpTool struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
}

var mcpTools = []mcpTool{
	{
		Name:        "read_file",
		Description: "Read a text file from the Meguri agent workspace (relative path, max 1 MB).",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"path": map[string]any{"type": "string", "description": "Path relative to the agent workspace, e.g. index.html"},
			},
			"required": []string{"path"},
		},
	},
	{
		Name:        "write_file",
		Description: "Write a text file into the Meguri agent workspace (relative path, max 200 KB). Needs --allow-write.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"path":    map[string]any{"type": "string", "description": "Path relative to the agent workspace, e.g. index.html"},
				"content": map[string]any{"type": "string", "description": "File contents"},
			},
			"required": []string{"path", "content"},
		},
	},
	{
		Name:        "run_command",
		Description: "Run one allowlisted command (gofmt -l, go vet/test, node --check, npm test, git status/log/clone/init/add/commit/push) inside the agent workspace, no shell. Needs --allow-write.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"command": map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Command argv, e.g. [\"gofmt\", \"-l\", \"main.go\"]"},
			},
			"required": []string{"command"},
		},
	},
	{
		Name:        "fetch_page",
		Description: "Fetch a public web page: rendered in headless Chrome when one is installed, otherwise HTTP GET text extraction (GET only, no browser), 1 MB cap. Private IPs are blocked.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"url": map[string]any{"type": "string", "description": "Public http(s) URL"},
			},
			"required": []string{"url"},
		},
	},
}

type mcpRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}

type mcpResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *mcpError       `json:"error,omitempty"`
}

type mcpError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// RunMCP serves the MCP server until stdin closes (EOF). It returns
// nil on a clean EOF; a context cancellation stops it the same way.
func RunMCP(ctx context.Context, svc *Service, stdin io.Reader, stdout io.Writer, allowWrite bool) error {
	if svc == nil {
		return fmt.Errorf("agent: mcp needs an agent service")
	}
	w := bufio.NewWriter(stdout)
	defer w.Flush()
	scanner := bufio.NewScanner(stdin)
	scanner.Buffer(make([]byte, 64*1024), 1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		resp := handleMCPRequest(ctx, svc, line, allowWrite)
		if resp == nil {
			continue // notification: no reply
		}
		raw, err := json.Marshal(resp)
		if err != nil {
			return fmt.Errorf("agent: mcp encode response: %w", err)
		}
		if _, err := w.Write(append(raw, '\n')); err != nil {
			return fmt.Errorf("agent: mcp write response: %w", err)
		}
		if err := w.Flush(); err != nil {
			return fmt.Errorf("agent: mcp flush: %w", err)
		}
	}
	if err := scanner.Err(); err != nil {
		return fmt.Errorf("agent: mcp read stdin: %w", err)
	}
	return nil
}

func handleMCPRequest(ctx context.Context, svc *Service, line string, allowWrite bool) *mcpResponse {
	var req mcpRequest
	if err := json.Unmarshal([]byte(line), &req); err != nil {
		return &mcpResponse{JSONRPC: "2.0", ID: json.RawMessage("null"),
			Error: &mcpError{Code: -32700, Message: "parse error"}}
	}
	// A notification has no id: answer nothing.
	isNotification := len(req.ID) == 0 || string(req.ID) == "null"
	if req.JSONRPC != "2.0" || req.Method == "" {
		if isNotification {
			return nil
		}
		return &mcpResponse{JSONRPC: "2.0", ID: req.ID,
			Error: &mcpError{Code: -32600, Message: "invalid request"}}
	}
	result, rpcErr := dispatchMCP(ctx, svc, req.Method, req.Params, allowWrite)
	if isNotification {
		return nil
	}
	resp := &mcpResponse{JSONRPC: "2.0", ID: req.ID}
	if rpcErr != nil {
		resp.Error = rpcErr
	} else {
		resp.Result = result
	}
	return resp
}

func dispatchMCP(ctx context.Context, svc *Service, method string, params json.RawMessage, allowWrite bool) (any, *mcpError) {
	switch method {
	case "initialize":
		return map[string]any{
			"protocolVersion": mcpProtocolVersion,
			"capabilities":    map[string]any{"tools": map[string]any{}},
			"serverInfo":      map[string]any{"name": "meguri", "version": mcpServerVersion},
		}, nil
	case "ping":
		return map[string]any{}, nil
	case "tools/list":
		return map[string]any{"tools": mcpTools}, nil
	case "tools/call":
		return callMCPTool(ctx, svc, params, allowWrite)
	default:
		return nil, &mcpError{Code: -32601, Message: "method not found: " + method}
	}
}

type mcpCallParams struct {
	Name      string         `json:"name"`
	Arguments map[string]any `json:"arguments"`
}

func callMCPTool(ctx context.Context, svc *Service, params json.RawMessage, allowWrite bool) (any, *mcpError) {
	var p mcpCallParams
	if err := json.Unmarshal(params, &p); err != nil {
		return nil, &mcpError{Code: -32602, Message: "invalid params"}
	}
	text, isErr := runMCPTool(ctx, svc, p.Name, p.Arguments, allowWrite)
	return map[string]any{
		"content": []any{map[string]any{"type": "text", "text": text}},
		"isError": isErr,
	}, nil
}

// runMCPTool runs one tool and returns (text, isError). Tool
// failures are reported as isError results, not JSON-RPC errors,
// per the MCP convention.
func runMCPTool(ctx context.Context, svc *Service, name string, args map[string]any, allowWrite bool) (string, bool) {
	switch name {
	case "read_file":
		path, _ := args["path"].(string)
		abs, err := mcpResolvePath(svc.WorkspaceRoot, path)
		if err != nil {
			return "error: " + err.Error(), true
		}
		raw, err := os.ReadFile(abs)
		if err != nil {
			return "error: cannot read " + path + ": " + err.Error(), true
		}
		if len(raw) > fetchPageMaxBytes {
			return "error: file is larger than 1 MB", true
		}
		return string(raw), false
	case "write_file":
		if !allowWrite {
			return "error: write_file needs permission — start the server with `meguri mcp --allow-write`", true
		}
		path, _ := args["path"].(string)
		content, _ := args["content"].(string)
		if err := ValidateFileName(path); err != nil {
			return "error: " + err.Error(), true
		}
		if len(content) > MaxFileBytes {
			return fmt.Sprintf("error: file is larger than %d bytes", MaxFileBytes), true
		}
		abs, err := mcpResolvePath(svc.WorkspaceRoot, path)
		if err != nil {
			return "error: " + err.Error(), true
		}
		if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
			return "error: " + err.Error(), true
		}
		if err := os.WriteFile(abs, []byte(content), 0o644); err != nil {
			return "error: " + err.Error(), true
		}
		return "wrote " + path, false
	case "run_command":
		if !allowWrite {
			return "error: run_command needs permission — start the server with `meguri mcp --allow-write`", true
		}
		argv, err := mcpArgv(args["command"])
		if err != nil {
			return "error: " + err.Error(), true
		}
		if err := AllowedCommand(argv); err != nil {
			return "error: " + err.Error(), true
		}
		out, err := svc.runCommand(ctx, argv, svc.WorkspaceRoot)
		if err != nil {
			return "error: " + err.Error() + "\n" + truncate(out, 2000), true
		}
		if strings.TrimSpace(out) == "" {
			return "(no output)", false
		}
		return truncate(out, 4000), false
	case "fetch_page":
		u, _ := args["url"].(string)
		text, mode, err := FetchPageRendered(ctx, u)
		if err != nil {
			return "error: " + err.Error(), true
		}
		return "[" + mode + "] " + text, false
	default:
		return "error: unknown tool " + name, true
	}
}

// mcpArgv accepts the command as an argv array, or as one string
// split on whitespace (no shell, no quoting).
func mcpArgv(v any) ([]string, error) {
	switch c := v.(type) {
	case []any:
		out := make([]string, 0, len(c))
		for _, item := range c {
			s, ok := item.(string)
			if !ok {
				return nil, fmt.Errorf("command must be an array of strings")
			}
			out = append(out, s)
		}
		if len(out) == 0 {
			return nil, fmt.Errorf("command is empty")
		}
		return out, nil
	case string:
		argv := strings.Fields(c)
		if len(argv) == 0 {
			return nil, fmt.Errorf("command is empty")
		}
		return argv, nil
	default:
		return nil, fmt.Errorf("command must be an array of strings")
	}
}

// mcpResolvePath confines a relative path to the workspace root.
func mcpResolvePath(root, rel string) (string, error) {
	if strings.TrimSpace(rel) == "" {
		return "", fmt.Errorf("path is required")
	}
	if err := ValidateFileName(rel); err != nil {
		return "", err
	}
	abs := filepath.Join(root, filepath.FromSlash(rel))
	if !strings.HasPrefix(abs, root+string(filepath.Separator)) && abs != root {
		return "", fmt.Errorf("path escapes the workspace")
	}
	return abs, nil
}
