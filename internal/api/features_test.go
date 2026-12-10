package api

import (
	"net/http"
	"strings"
	"testing"

	"github.com/21xthSerenade/meguri/internal/proxy"
)

func TestTranslatorSettingsAndTranslate(t *testing.T) {
	srv, _ := testServer(t)
	rec := doReq(t, srv, "127.0.0.1:1", "GET", "/api/v3/translator/settings", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET translator settings = %d: %s", rec.Code, rec.Body.String())
	}
	body := decodeBody(t, rec)
	// Mockup default: automatic translator ON, OpenAI -> Claude.
	if body["auto"] != true || body["from"] != "openai" || body["to"] != "anthropic" {
		t.Errorf("translator should default to auto=true openai->anthropic: %v", body)
	}
	rec = doReq(t, srv, "127.0.0.1:1", "POST", "/api/v3/translator/settings", `{"auto":true,"from":"anthropic","to":"openai"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST translator settings = %d: %s", rec.Code, rec.Body.String())
	}
	rec = doReq(t, srv, "127.0.0.1:1", "GET", "/api/v3/translator/settings", "")
	if body := decodeBody(t, rec); body["auto"] != true || body["from"] != "anthropic" {
		t.Errorf("settings not persisted: %v", body)
	}
	// Translate an Anthropic request to OpenAI.
	rec = doReq(t, srv, "127.0.0.1:1", "POST", "/api/v3/translator/translate",
		`{"from":"anthropic","to":"openai","body":{"model":"m1","system":"Be brief.","messages":[{"role":"user","content":[{"type":"text","text":"Hello"}]}],"max_tokens":50}}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("translate = %d: %s", rec.Code, rec.Body.String())
	}
	out := decodeBody(t, rec)
	translated, ok := out["body"].(map[string]any)
	if !ok {
		t.Fatalf("translated body missing: %v", out)
	}
	msgs, _ := translated["messages"].([]any)
	if len(msgs) != 2 {
		t.Errorf("translated openai body should have system+user messages, got %v", translated)
	}
	// Bad format is a 400, not a crash.
	rec = doReq(t, srv, "127.0.0.1:1", "POST", "/api/v3/translator/translate",
		`{"from":"nope","to":"openai","body":{}}`)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("bad format should be 400, got %d", rec.Code)
	}
}

func TestAnthropicAndGeminiEndpoints(t *testing.T) {
	srv, _ := testServer(t)
	// Anthropic Messages shape, model "auto" resolves to the fake provider.
	rec := doReq(t, srv, "127.0.0.1:1", "POST", "/v1/messages",
		`{"model":"auto","messages":[{"role":"user","content":"hello"}],"max_tokens":10}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /v1/messages = %d: %s", rec.Code, rec.Body.String())
	}
	body := decodeBody(t, rec)
	if body["type"] != "message" {
		t.Errorf("anthropic response should be type=message: %v", body)
	}
	content, _ := body["content"].([]any)
	if len(content) != 1 {
		t.Fatalf("anthropic content missing: %v", body)
	}
	// Gemini shape.
	rec = doReq(t, srv, "127.0.0.1:1", "POST", "/v1beta/models/auto:generateContent",
		`{"contents":[{"role":"user","parts":[{"text":"hello"}]}]}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST gemini generateContent = %d: %s", rec.Code, rec.Body.String())
	}
	body = decodeBody(t, rec)
	if _, ok := body["candidates"]; !ok {
		t.Errorf("gemini response should have candidates: %v", body)
	}
	// The fake backend must have received the translated messages.
	be := testFakeBackends["fake"]
	if be == nil || len(be.lastMessages) == 0 {
		t.Fatal("fake backend received no messages")
	}
	if be.lastMessages[len(be.lastMessages)-1].Content != "hello" {
		t.Errorf("translated message content wrong: %+v", be.lastMessages)
	}
}

func TestAutoTranslatorOnChatCompletions(t *testing.T) {
	srv, _ := testServer(t)
	// Auto is ON by default (mockup default), so turn it off first:
	// with auto off, a Gemini body to /v1/chat/completions is an
	// invalid OpenAI request.
	doReq(t, srv, "127.0.0.1:1", "POST", "/api/v3/translator/settings", `{"auto":false,"from":"openai","to":"anthropic"}`)
	rec := doReq(t, srv, "127.0.0.1:1", "POST", "/v1/chat/completions",
		`{"contents":[{"role":"user","parts":[{"text":"hello"}]}]}`)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("auto off: gemini body to chat/completions should be 400, got %d", rec.Code)
	}
	// Turn auto on: the same body is translated and answered in
	// Gemini shape.
	doReq(t, srv, "127.0.0.1:1", "POST", "/api/v3/translator/settings", `{"auto":true,"from":"gemini","to":"openai"}`)
	rec = doReq(t, srv, "127.0.0.1:1", "POST", "/v1/chat/completions",
		`{"contents":[{"role":"user","parts":[{"text":"hello"}]}]}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("auto on: gemini body = %d: %s", rec.Code, rec.Body.String())
	}
	if body := decodeBody(t, rec); body["candidates"] == nil {
		t.Errorf("auto-translated reply should be gemini-shaped: %v", body)
	}
	// OpenAI bodies still work with auto on.
	rec = doReq(t, srv, "127.0.0.1:1", "POST", "/v1/chat/completions",
		`{"model":"auto","messages":[{"role":"user","content":"hello"}]}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("openai body with auto on = %d: %s", rec.Code, rec.Body.String())
	}
}

func TestTokenSaverSettingsAndHook(t *testing.T) {
	srv, _ := testServer(t)
	rec := doReq(t, srv, "127.0.0.1:1", "GET", "/api/v3/tokensaver", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET tokensaver = %d: %s", rec.Code, rec.Body.String())
	}
	if body := decodeBody(t, rec); body["rtk_enabled"] != false {
		t.Errorf("rtk should default off: %v", body)
	}
	// Enable Caveman level 5 and send a chat: the meguri meta must
	// report the token saver as applied.
	doReq(t, srv, "127.0.0.1:1", "POST", "/api/v3/tokensaver", `{"rtk_enabled":false,"caveman_enabled":true,"caveman_level":5}`)
	rec = doReq(t, srv, "127.0.0.1:1", "POST", "/v1/chat/completions",
		`{"model":"auto","messages":[{"role":"user","content":"hello"}]}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("chat with caveman = %d: %s", rec.Code, rec.Body.String())
	}
	body := decodeBody(t, rec)
	meguri, _ := body["meguri"].(map[string]any)
	ts, _ := meguri["tokensaver"].(map[string]any)
	if ts == nil || ts["caveman_applied"] != true {
		t.Errorf("meguri meta should report caveman applied: %v", body)
	}
	// The fake backend must have received the caveman system prompt.
	be := testFakeBackends["fake"]
	if len(be.lastMessages) == 0 || be.lastMessages[0].Role != "system" || !strings.Contains(be.lastMessages[0].Content, "Minimal answers") {
		t.Errorf("caveman prompt not sent upstream: %+v", be.lastMessages)
	}
	// Level clamps: 99 becomes 5.
	rec = doReq(t, srv, "127.0.0.1:1", "POST", "/api/v3/tokensaver", `{"caveman_enabled":true,"caveman_level":99}`)
	body = decodeBody(t, rec)
	if body["caveman_level"] != float64(5) {
		t.Errorf("level should clamp to 5, got %v", body)
	}
}

func TestProxyAndTunnelAndUpdates(t *testing.T) {
	srv, _ := testServer(t)
	srv.SetProxy(proxy.NewService(proxy.DefaultConfig()))
	rec := doReq(t, srv, "127.0.0.1:1", "GET", "/api/v3/proxy", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET proxy = %d: %s", rec.Code, rec.Body.String())
	}
	body := decodeBody(t, rec)
	if body["enabled"] != false {
		t.Errorf("proxy should default off: %v", body)
	}
	mitm, _ := body["mitm"].(map[string]any)
	if mitm == nil || mitm["available"] != true || mitm["enabled"] != false {
		t.Errorf("mitm must be reported available and off by default: %v", body)
	}
	// SOCKS5 is rejected.
	rec = doReq(t, srv, "127.0.0.1:1", "POST", "/api/v3/proxy",
		`{"enabled":true,"mode":"sequential","pools":[{"name":"s","url":"socks5://127.0.0.1:1080","enabled":true}]}`)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("socks5 proxy should be 400, got %d: %s", rec.Code, rec.Body.String())
	}
	// A valid http proxy config persists.
	rec = doReq(t, srv, "127.0.0.1:1", "POST", "/api/v3/proxy",
		`{"enabled":true,"mode":"sequential","pools":[{"name":"p1","url":"http://127.0.0.1:18080","enabled":true}]}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST proxy = %d: %s", rec.Code, rec.Body.String())
	}
	rec = doReq(t, srv, "127.0.0.1:1", "GET", "/api/v3/proxy", "")
	if body := decodeBody(t, rec); body["enabled"] != true {
		t.Errorf("proxy config not persisted: %v", body)
	}
	// Tunnel: GET is honest, POST is 501.
	rec = doReq(t, srv, "127.0.0.1:1", "GET", "/api/v3/tunnel", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET tunnel = %d: %s", rec.Code, rec.Body.String())
	}
	if body := decodeBody(t, rec); body["available"] != false {
		t.Errorf("tunnel must be unavailable: %v", body)
	}
	rec = doReq(t, srv, "127.0.0.1:1", "POST", "/api/v3/tunnel", `{}`)
	if rec.Code != http.StatusNotImplemented {
		t.Errorf("POST tunnel should be 501, got %d", rec.Code)
	}
	// Updates: the endpoint must answer (offline it reports an
	// error field instead of failing the request).
	rec = doReq(t, srv, "127.0.0.1:1", "GET", "/api/v3/updates", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET updates = %d: %s", rec.Code, rec.Body.String())
	}
	body = decodeBody(t, rec)
	if body["current"] == nil || body["current"] == "" {
		t.Errorf("updates should report the current version: %v", body)
	}
}
