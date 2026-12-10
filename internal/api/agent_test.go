package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/21xthSerenade/meguri/internal/agent"
	"github.com/21xthSerenade/meguri/internal/crypto"
	"github.com/21xthSerenade/meguri/internal/db"
	"github.com/21xthSerenade/meguri/internal/providers"
)

func testAgentServer(t *testing.T) *Server {
	t.Helper()
	srv, _ := testServer(t)
	// The agent service gets its own in-memory DB here: testServer's
	// App is an empty struct (DB nil), and the agent endpoints only
	// touch the agent service's DB.
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })
	key := make([]byte, crypto.DeviceKeySize)
	svc := agent.NewService(database, t.TempDir(), key)
	// Fake model draft for the structured/fenced path: one HTML
	// file, so a run can complete without any upstream account
	// when the native adapter is unwired (ChatTools == nil).
	// By default SetAgent wires the real native adapter
	// (ChatTools), which takes precedence over this draft and
	// drives the fake upstream's native tool_calls instead.
	svc.ChatStream = func(ctx context.Context, model string, messages []providers.Message, onText func(string) error) (agent.ChatResult, error) {
		if err := onText("```index.html\n<h1>hello agent</h1>\n```\nSelesai.\n"); err != nil {
			return agent.ChatResult{}, err
		}
		return agent.ChatResult{}, nil
	}
	srv.SetAgent(svc)
	return srv
}

func agentDo(t *testing.T, srv *Server, method, path, body string) (int, map[string]any) {
	t.Helper()
	rec := doReq(t, srv, "127.0.0.1:1234", method, path, body)
	var parsed map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &parsed)
	return rec.Code, parsed
}

func TestAgentDetect(t *testing.T) {
	srv := testAgentServer(t)
	code, body := agentDo(t, srv, "POST", "/api/v3/agent/detect", `{"prompt":"buatkan mockup landing page","agent_mode":"auto"}`)
	if code != http.StatusOK {
		t.Fatalf("status = %d, body %v", code, body)
	}
	if body["agent"] != true || body["kind"] != "build_page" || body["auto"] != true {
		t.Fatalf("detection = %v", body)
	}
	code, body = agentDo(t, srv, "POST", "/api/v3/agent/detect", `{"prompt":"apa kabar?","agent_mode":"auto"}`)
	if code != http.StatusOK || body["agent"] != false {
		t.Fatalf("plain chat detection = %v (code %d)", body, code)
	}
}

// TestAgentRunNativeToolCalling is the end-to-end native path:
// the real agentChatTools adapter (wired by SetAgent) drives the
// fake upstream's native tool_calls through Engine.Chat, executes
// write_file for real, feeds the result back, and the run is
// labelled "native".
func TestAgentRunNativeToolCalling(t *testing.T) {
	srv := testAgentServer(t)
	// testAgentServer sets a fake ChatStream, but ChatTools is
	// nil, so SetAgent wired the real native adapter: the run
	// must go through it, not through the fake draft.
	code, body := agentDo(t, srv, "POST", "/api/v3/agent/runs", `{"prompt":"buatkan website hello","model":"auto","chat_id":"chat-1","agent_mode":"auto"}`)
	if code != http.StatusCreated {
		t.Fatalf("create status = %d, body %v", code, body)
	}
	id, _ := body["id"].(string)
	code, body = agentDo(t, srv, "POST", "/api/v3/agent/runs/"+id+"/permission", `{"allow":true,"scope":"execute"}`)
	if code != http.StatusOK || body["status"] != "approved" {
		t.Fatalf("permission = %d %v", code, body)
	}
	rec := doReq(t, srv, "127.0.0.1:1234", "POST", "/api/v3/agent/runs/"+id+"/execute", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("execute SSE status = %d: %s", rec.Code, rec.Body.String())
	}
	sse := rec.Body.String()
	for _, want := range []string{`"type":"file"`, `"type":"done"`, "index.html"} {
		if !strings.Contains(sse, want) {
			t.Fatalf("SSE missing %s:\n%s", want, sse)
		}
	}
	code, body = agentDo(t, srv, "GET", "/api/v3/agent/runs/"+id, "")
	if code != http.StatusOK || body["status"] != "completed" {
		t.Fatalf("get run = %d %v", code, body)
	}
	if body["tool_mode"] != "native" {
		t.Fatalf("tool_mode = %v, want native", body["tool_mode"])
	}
	if body["tool_calls"] != float64(1) {
		t.Fatalf("tool_calls = %v, want 1", body["tool_calls"])
	}
	if !strings.Contains(body["result"].(string), "native") {
		t.Fatalf("result %q does not label the native mode", body["result"])
	}
	rec = doReq(t, srv, "127.0.0.1:1234", "GET", "/api/v3/agent/runs/"+id+"/preview?path=index.html", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "native e2e") {
		t.Fatalf("preview = %d %q, want the native-tool-written file", rec.Code, rec.Body.String())
	}
	// The second Engine.Chat round carried the tool result back
	// to the model as a tool message answering call_1.
	be := testFakeBackends["fake"]
	foundTool := false
	for _, m := range be.lastMessages {
		if m.Role == "tool" && m.ToolCallID == "call_1" && strings.Contains(m.Content, "wrote index.html") {
			foundTool = true
		}
		if m.Role == "assistant" && len(m.ToolCalls) == 1 && m.ToolCalls[0].Name == "write_file" {
			// The assistant turn that made the call rode along.
		}
	}
	if !foundTool {
		t.Fatalf("last model messages = %+v, want a tool message answering call_1", be.lastMessages)
	}
}

func TestAgentRunFullFlow(t *testing.T) {
	srv := testAgentServer(t)
	// This flow test covers the structured/fenced path: unwire
	// the native adapter so the fake ChatStream draft drives the
	// run (the native path has its own test below).
	srv.Agent.ChatTools = nil
	// 1. Create run: plan, awaiting permission, nothing executed.
	code, body := agentDo(t, srv, "POST", "/api/v3/agent/runs", `{"prompt":"buatkan website hello","model":"auto","chat_id":"chat-1","agent_mode":"auto"}`)
	if code != http.StatusCreated {
		t.Fatalf("create status = %d, body %v", code, body)
	}
	id, _ := body["id"].(string)
	if id == "" {
		t.Fatalf("no run id: %v", body)
	}
	if body["status"] != "awaiting_permission" {
		t.Fatalf("status = %v, want awaiting_permission", body["status"])
	}
	if body["auto_activated"] != true {
		t.Fatalf("auto_activated = %v, want true", body["auto_activated"])
	}
	steps, _ := body["steps"].([]any)
	if len(steps) != 4 {
		t.Fatalf("steps = %d, want 4", len(steps))
	}
	// 2. Execute without permission must fail.
	rec := doReq(t, srv, "127.0.0.1:1234", "POST", "/api/v3/agent/runs/"+id+"/execute", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("execute SSE status = %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), `"type": "error"`) && !strings.Contains(rec.Body.String(), `"type":"error"`) {
		t.Fatalf("execute without permission must emit an error event: %s", rec.Body.String())
	}
	// 3. Permission, then execute over SSE: file + done events.
	code, body = agentDo(t, srv, "POST", "/api/v3/agent/runs/"+id+"/permission", `{"allow":true,"scope":"execute"}`)
	if code != http.StatusOK || body["status"] != "approved" {
		t.Fatalf("permission = %d %v", code, body)
	}
	rec = doReq(t, srv, "127.0.0.1:1234", "POST", "/api/v3/agent/runs/"+id+"/execute", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("execute SSE status = %d: %s", rec.Code, rec.Body.String())
	}
	sse := rec.Body.String()
	for _, want := range []string{`"type":"file"`, `"type":"done"`, "index.html"} {
		if !strings.Contains(sse, want) {
			t.Fatalf("SSE missing %s:\n%s", want, sse)
		}
	}
	// 4. Run is completed; preview serves the written file.
	code, body = agentDo(t, srv, "GET", "/api/v3/agent/runs/"+id, "")
	if code != http.StatusOK || body["status"] != "completed" {
		t.Fatalf("get run = %d %v", code, body)
	}
	files, _ := body["files"].([]any)
	if len(files) != 1 {
		t.Fatalf("files = %v, want 1", files)
	}
	rec = doReq(t, srv, "127.0.0.1:1234", "GET", "/api/v3/agent/runs/"+id+"/preview?path=index.html", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "hello agent") {
		t.Fatalf("preview = %d %q", rec.Code, rec.Body.String())
	}
	rec = doReq(t, srv, "127.0.0.1:1234", "GET", "/api/v3/agent/runs/"+id+"/preview?path=../secret.txt", "")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("traversal preview status = %d, want 404", rec.Code)
	}
}

func TestAgentRunDeniedWritesNothing(t *testing.T) {
	srv := testAgentServer(t)
	_, body := agentDo(t, srv, "POST", "/api/v3/agent/runs", `{"prompt":"buatkan website","agent_mode":"auto"}`)
	id, _ := body["id"].(string)
	code, body := agentDo(t, srv, "POST", "/api/v3/agent/runs/"+id+"/permission", `{"allow":false,"scope":"execute"}`)
	if code != http.StatusOK || body["status"] != "denied" {
		t.Fatalf("deny = %d %v", code, body)
	}
	rec := doReq(t, srv, "127.0.0.1:1234", "POST", "/api/v3/agent/runs/"+id+"/execute", "")
	if !strings.Contains(rec.Body.String(), "error") {
		t.Fatalf("execute after deny must error: %s", rec.Body.String())
	}
}

func TestAgentCreateRejectsPlainChat(t *testing.T) {
	srv := testAgentServer(t)
	code, body := agentDo(t, srv, "POST", "/api/v3/agent/runs", `{"prompt":"apa kabar?","agent_mode":"auto"}`)
	if code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400: %v", code, body)
	}
	if _, ok := body["detection"]; !ok {
		t.Fatalf("400 must carry the detection: %v", body)
	}
}

func TestAgentIntegrationsCRUD(t *testing.T) {
	srv := testAgentServer(t)
	// List: all five hosts, none connected.
	code, body := agentDo(t, srv, "GET", "/api/v3/agent/integrations", "")
	if code != http.StatusOK {
		t.Fatalf("list status = %d", code)
	}
	hosts, _ := body["hosts"].([]any)
	if len(hosts) != 5 {
		t.Fatalf("hosts = %d, want 5", len(hosts))
	}
	// Connect GitHub with a PAT; the token must never come back.
	code, body = agentDo(t, srv, "POST", "/api/v3/agent/integrations", `{"host":"github","account_name":"tester","auth_kind":"pat","token":"ghp_secret123"}`)
	if code != http.StatusCreated {
		t.Fatalf("connect status = %d %v", code, body)
	}
	if body["account_name"] != "tester" || body["connected"] != true {
		t.Fatalf("connect = %v", body)
	}
	raw, _ := json.Marshal(body)
	if strings.Contains(string(raw), "ghp_secret123") {
		t.Fatal("token leaked in connect response")
	}
	code, body = agentDo(t, srv, "GET", "/api/v3/agent/integrations", "")
	raw, _ = json.Marshal(body)
	if strings.Contains(string(raw), "ghp_secret123") {
		t.Fatal("token leaked in list response")
	}
	if body["count"] != float64(1) {
		t.Fatalf("count = %v, want 1", body["count"])
	}
	// Unknown host is rejected.
	code, _ = agentDo(t, srv, "POST", "/api/v3/agent/integrations", `{"host":"sourceforge","token":"x"}`)
	if code != http.StatusBadRequest {
		t.Fatalf("unknown host status = %d, want 400", code)
	}
	// Disconnect.
	code, body = agentDo(t, srv, "DELETE", "/api/v3/agent/integrations/github", "")
	if code != http.StatusOK || body["connected"] != false {
		t.Fatalf("disconnect = %d %v", code, body)
	}
	code, body = agentDo(t, srv, "GET", "/api/v3/agent/integrations", "")
	if body["count"] != float64(0) {
		t.Fatalf("count after disconnect = %v, want 0", body["count"])
	}
}

func TestAgentEndpointsNeedAgentService(t *testing.T) {
	srv, _ := testServer(t) // no SetAgent: agent is not wired
	// Detect is stateless classification, so it works unwired; run
	// creation needs the service and must fail honestly.
	code, _ := agentDo(t, srv, "POST", "/api/v3/agent/runs", `{"prompt":"buatkan website"}`)
	if code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503 when agent is not wired", code)
	}
}

// --- C17: /v1 chat auto-detects Agent Mode ---

func TestV1ChatDetectsAgentMode(t *testing.T) {
	srv := testAgentServer(t)
	code, body := agentDo(t, srv, "POST", "/v1/chat/completions", `{"model":"auto","messages":[{"role":"user","content":"buatkan mockup landing page"}]}`)
	if code != http.StatusOK {
		t.Fatalf("status = %d, body %v", code, body)
	}
	meguri, _ := body["meguri"].(map[string]any)
	if meguri == nil {
		t.Fatalf("no meguri metadata in /v1 response: %v", body)
	}
	det, _ := meguri["agent"].(map[string]any)
	if det == nil {
		t.Fatalf("no agent detection in meguri metadata: %v", meguri)
	}
	if det["agent"] != true || det["kind"] != "build_page" {
		t.Fatalf("detection = %v, want agent=true kind=build_page", det)
	}
	// Plain chat is not agent intent.
	code, body = agentDo(t, srv, "POST", "/v1/chat/completions", `{"model":"auto","messages":[{"role":"user","content":"apa kabar hari ini?"}]}`)
	if code != http.StatusOK {
		t.Fatalf("plain status = %d, body %v", code, body)
	}
	meguri, _ = body["meguri"].(map[string]any)
	det, _ = meguri["agent"].(map[string]any)
	if det["agent"] != false {
		t.Fatalf("plain chat detection = %v, want agent=false", det)
	}
}

func TestV1ResponsesDetectsAgentMode(t *testing.T) {
	srv := testAgentServer(t)
	code, body := agentDo(t, srv, "POST", "/v1/responses", `{"model":"auto","input":"buatkan game ular"}`)
	if code != http.StatusOK {
		t.Fatalf("status = %d, body %v", code, body)
	}
	meguri, _ := body["meguri"].(map[string]any)
	det, _ := meguri["agent"].(map[string]any)
	if det == nil || det["agent"] != true || det["kind"] != "build_game" {
		t.Fatalf("detection = %v, want agent=true kind=build_game", det)
	}
}

// --- C16 (API surface): the run JSON carries usage + tool mode ---

func TestAgentRunJSONCarriesUsageAndToolMode(t *testing.T) {
	srv := testAgentServer(t)
	code, body := agentDo(t, srv, "POST", "/api/v3/agent/runs", `{"prompt":"buatkan website hello","model":"auto","chat_id":"chat-1","agent_mode":"auto"}`)
	if code != http.StatusCreated {
		t.Fatalf("create status = %d, body %v", code, body)
	}
	id, _ := body["id"].(string)
	if _, ok := body["usage"]; !ok {
		t.Fatalf("run JSON has no usage field: %v", body)
	}
	if _, ok := body["tool_mode"]; !ok {
		t.Fatalf("run JSON has no tool_mode field: %v", body)
	}
	if _, ok := body["pull_request_url"]; !ok {
		t.Fatalf("run JSON has no pull_request_url field: %v", body)
	}
	usage, _ := body["usage"].(map[string]any)
	if usage["total_tokens"] != float64(0) {
		t.Fatalf("fresh run usage = %v, want zero tokens (never estimated)", usage)
	}
	_ = id
}
