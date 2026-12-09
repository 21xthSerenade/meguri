package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/21xthSerenade/meguri/internal/db"
)

func testMCPService(t *testing.T) *Service {
	t.Helper()
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })
	key := make([]byte, 32)
	for i := range key {
		key[i] = byte(i + 1)
	}
	return NewService(database, t.TempDir(), key)
}

// runMCP drives RunMCP over one input buffer and returns the parsed
// responses in order.
func runMCP(t *testing.T, svc *Service, allowWrite bool, lines ...string) []map[string]any {
	t.Helper()
	var in bytes.Buffer
	for _, l := range lines {
		in.WriteString(l + "\n")
	}
	var out bytes.Buffer
	if err := RunMCP(context.Background(), svc, &in, &out, allowWrite); err != nil {
		t.Fatalf("RunMCP: %v", err)
	}
	var resps []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(out.String()), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var r map[string]any
		if err := json.Unmarshal([]byte(line), &r); err != nil {
			t.Fatalf("bad MCP response line %q: %v", line, err)
		}
		resps = append(resps, r)
	}
	return resps
}

func mcpReq(id int, method string, params any) string {
	raw, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params})
	return string(raw)
}

func TestMCPInitializeAndToolsList(t *testing.T) {
	svc := testMCPService(t)
	resps := runMCP(t, svc, false,
		mcpReq(1, "initialize", map[string]any{"protocolVersion": "2024-11-05", "capabilities": map[string]any{}, "clientInfo": map[string]any{"name": "test", "version": "0"}}),
		mcpReq(2, "tools/list", nil),
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		mcpReq(3, "ping", nil),
		mcpReq(4, "nope/method", nil),
	)
	if len(resps) != 4 {
		t.Fatalf("responses = %d, want 4 (notification answers nothing)", len(resps))
	}
	init := resps[0]["result"].(map[string]any)
	if init["protocolVersion"] != mcpProtocolVersion {
		t.Fatalf("protocolVersion = %v", init["protocolVersion"])
	}
	tools := resps[1]["result"].(map[string]any)["tools"].([]any)
	names := []string{}
	for _, tool := range tools {
		names = append(names, tool.(map[string]any)["name"].(string))
	}
	want := []string{"read_file", "write_file", "run_command", "fetch_page"}
	if strings.Join(names, ",") != strings.Join(want, ",") {
		t.Fatalf("tools = %v, want %v", names, want)
	}
	if resps[2]["result"] == nil {
		t.Fatalf("ping got no result: %+v", resps[2])
	}
	if resps[3]["error"] == nil {
		t.Fatalf("unknown method got no error: %+v", resps[3])
	}
}

func TestMCPToolsGateWriteAndRun(t *testing.T) {
	svc := testMCPService(t)
	if err := os.WriteFile(filepath.Join(svc.WorkspaceRoot, "hello.txt"), []byte("hello mcp"), 0o644); err != nil {
		t.Fatal(err)
	}
	call := func(id int, name string, args map[string]any) string {
		return mcpReq(id, "tools/call", map[string]any{"name": name, "arguments": args})
	}
	// Without --allow-write: reads work, writes and commands refuse.
	resps := runMCP(t, svc, false,
		call(1, "read_file", map[string]any{"path": "hello.txt"}),
		call(2, "write_file", map[string]any{"path": "new.txt", "content": "x"}),
		call(3, "run_command", map[string]any{"command": []string{"gofmt", "-l", "hello.txt"}}),
	)
	read := resps[0]["result"].(map[string]any)
	if read["isError"] != false || !strings.Contains(read["content"].([]any)[0].(map[string]any)["text"].(string), "hello mcp") {
		t.Fatalf("read_file result = %+v", read)
	}
	for i, r := range resps[1:] {
		res := r["result"].(map[string]any)
		if res["isError"] != true || !strings.Contains(res["content"].([]any)[0].(map[string]any)["text"].(string), "--allow-write") {
			t.Fatalf("gated tool %d result = %+v, want an --allow-write error", i, res)
		}
	}
	if _, err := os.Stat(filepath.Join(svc.WorkspaceRoot, "new.txt")); err == nil {
		t.Fatal("write_file wrote without permission")
	}

	// With --allow-write: write works, and an allowlisted command runs.
	resps = runMCP(t, svc, true,
		call(1, "write_file", map[string]any{"path": "main.go", "content": "package main\n"}),
		call(2, "run_command", map[string]any{"command": []string{"gofmt", "-l", "main.go"}}),
		call(3, "run_command", map[string]any{"command": []string{"rm", "-rf", "/"}}),
		call(4, "read_file", map[string]any{"path": "../escape.txt"}),
	)
	if resps[0]["result"].(map[string]any)["isError"] != false {
		t.Fatalf("write_file result = %+v", resps[0]["result"])
	}
	if raw, err := os.ReadFile(filepath.Join(svc.WorkspaceRoot, "main.go")); err != nil || string(raw) != "package main\n" {
		t.Fatalf("written file = %q err=%v", raw, err)
	}
	runRes := resps[1]["result"].(map[string]any)
	if runRes["isError"] != false {
		t.Fatalf("gofmt result = %+v", runRes)
	}
	// rm is not allowlisted, and .. escapes the workspace.
	for i, r := range resps[2:] {
		if r["result"].(map[string]any)["isError"] != true {
			t.Fatalf("tool %d result = %+v, want isError", i+2, r["result"])
		}
	}
}

func TestMCPFetchPage(t *testing.T) {
	svc := testMCPService(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("<h1>Docs page</h1><p>Some content.</p>"))
	}))
	defer srv.Close()
	fetchPageAllowPrivate = true
	defer func() { fetchPageAllowPrivate = false }()

	resps := runMCP(t, svc, false,
		mcpReq(1, "tools/call", map[string]any{"name": "fetch_page", "arguments": map[string]any{"url": srv.URL}}),
	)
	res := resps[0]["result"].(map[string]any)
	if res["isError"] != false {
		t.Fatalf("fetch_page result = %+v", res)
	}
	text := res["content"].([]any)[0].(map[string]any)["text"].(string)
	if !strings.Contains(text, "Docs page") || !strings.Contains(text, "Some content.") {
		t.Fatalf("fetch_page text = %q", text)
	}
}
