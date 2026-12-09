package api

import (
	"bytes"
	"context"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/21xthSerenade/meguri/internal/db"
)

func TestChatsCRUD(t *testing.T) {
	srv, _ := testServer(t)

	// Create.
	rec := doReq(t, srv, "127.0.0.1:1", "POST", "/api/v3/chats",
		`{"id":"chat-1","title":"First","model":"m1"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create status = %d: %s", rec.Code, rec.Body.String())
	}
	created := decodeBody(t, rec)
	if created["id"] != "chat-1" || created["title"] != "First" || created["model"] != "m1" {
		t.Fatalf("created = %v", created)
	}

	// Incognito is never persisted.
	rec = doReq(t, srv, "127.0.0.1:1", "POST", "/api/v3/chats",
		`{"id":"chat-inc","incognito":true}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("incognito create status = %d, want 400: %s", rec.Code, rec.Body.String())
	}

	// List.
	rec = doReq(t, srv, "127.0.0.1:1", "GET", "/api/v3/chats", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("list status = %d", rec.Code)
	}
	list := decodeBody(t, rec)
	if len(list["chats"].([]any)) != 1 {
		t.Fatalf("chats = %v", list["chats"])
	}

	// Get + 404.
	rec = doReq(t, srv, "127.0.0.1:1", "GET", "/api/v3/chats/chat-1", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("get status = %d", rec.Code)
	}
	rec = doReq(t, srv, "127.0.0.1:1", "GET", "/api/v3/chats/nope", "")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("get missing status = %d, want 404", rec.Code)
	}

	// Patch title + agent mode.
	rec = doReq(t, srv, "127.0.0.1:1", "PATCH", "/api/v3/chats/chat-1",
		`{"title":"Renamed","agent_mode":"off"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("patch status = %d: %s", rec.Code, rec.Body.String())
	}
	if patched := decodeBody(t, rec); patched["title"] != "Renamed" || patched["agent_mode"] != "off" {
		t.Fatalf("patched = %v", patched)
	}
	rec = doReq(t, srv, "127.0.0.1:1", "PATCH", "/api/v3/chats/chat-1",
		`{"agent_mode":"bogus"}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("bad agent_mode status = %d, want 400", rec.Code)
	}

	// Messages: post user + assistant, list in order, pin one.
	rec = doReq(t, srv, "127.0.0.1:1", "POST", "/api/v3/chats/chat-1/messages",
		`{"role":"user","content":"hello"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("post message status = %d: %s", rec.Code, rec.Body.String())
	}
	userMsg := decodeBody(t, rec)
	rec = doReq(t, srv, "127.0.0.1:1", "POST", "/api/v3/chats/chat-1/messages",
		`{"role":"assistant","content":"hi there","provider":"fake","account_id":"a1","model":"m1"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("post assistant status = %d: %s", rec.Code, rec.Body.String())
	}
	asstMsg := decodeBody(t, rec)
	rec = doReq(t, srv, "127.0.0.1:1", "POST", "/api/v3/chats/chat-1/messages",
		`{"role":"bogus","content":"x"}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("bad role status = %d, want 400", rec.Code)
	}
	rec = doReq(t, srv, "127.0.0.1:1", "GET", "/api/v3/chats/chat-1/messages", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("list messages status = %d", rec.Code)
	}
	msgs := decodeBody(t, rec)["messages"].([]any)
	if len(msgs) != 2 {
		t.Fatalf("messages = %d, want 2", len(msgs))
	}
	if msgs[0].(map[string]any)["content"] != "hello" || msgs[1].(map[string]any)["content"] != "hi there" {
		t.Fatalf("messages = %v", msgs)
	}
	// The first user message auto-titled the chat — but the chat
	// already had a title, so it stays "Renamed".
	rec = doReq(t, srv, "127.0.0.1:1", "GET", "/api/v3/chats/chat-1", "")
	if decodeBody(t, rec)["title"] != "Renamed" {
		t.Fatalf("title changed after messages: %s", rec.Body.String())
	}
	// Pin the assistant message.
	rec = doReq(t, srv, "127.0.0.1:1", "PATCH",
		"/api/v3/chats/chat-1/messages/"+asstMsg["id"].(string), `{"pinned":true}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("pin status = %d: %s", rec.Code, rec.Body.String())
	}
	if !decodeBody(t, rec)["pinned"].(bool) {
		t.Fatal("pinned should be true")
	}
	// Pin in the wrong chat is a 404, not a cross-chat pin.
	rec = doReq(t, srv, "127.0.0.1:1", "PATCH",
		"/api/v3/chats/other/messages/"+asstMsg["id"].(string), `{"pinned":false}`)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("cross-chat pin status = %d, want 404", rec.Code)
	}
	_ = userMsg

	// Delete.
	rec = doReq(t, srv, "127.0.0.1:1", "DELETE", "/api/v3/chats/chat-1", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("delete status = %d", rec.Code)
	}
	rec = doReq(t, srv, "127.0.0.1:1", "GET", "/api/v3/chats/chat-1", "")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("get deleted status = %d, want 404", rec.Code)
	}
	rec = doReq(t, srv, "127.0.0.1:1", "DELETE", "/api/v3/chats/chat-1", "")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("delete missing status = %d, want 404", rec.Code)
	}
}

// TestChatPersistenceAcrossRestart proves chats + messages live in
// the SQLite file: close the database, reopen it on a new server,
// and the history is still there.
func TestChatPersistenceAcrossRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "meguri.db")
	database, err := db.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	srv, _ := testServerOnDB(t, database)
	rec := doReq(t, srv, "127.0.0.1:1", "POST", "/api/v3/chats",
		`{"id":"chat-restart","title":"Keep me"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create status = %d: %s", rec.Code, rec.Body.String())
	}
	rec = doReq(t, srv, "127.0.0.1:1", "POST", "/api/v3/chats/chat-restart/messages",
		`{"role":"user","content":"remember this"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("post message status = %d: %s", rec.Code, rec.Body.String())
	}
	if err := database.Close(); err != nil {
		t.Fatal(err)
	}

	database2, err := db.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database2.Close() })
	srv2, _ := testServerOnDB(t, database2)
	rec = doReq(t, srv2, "127.0.0.1:1", "GET", "/api/v3/chats/chat-restart", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("get after restart status = %d: %s", rec.Code, rec.Body.String())
	}
	if decodeBody(t, rec)["title"] != "Keep me" {
		t.Fatalf("title after restart = %v", decodeBody(t, rec))
	}
	rec = doReq(t, srv2, "127.0.0.1:1", "GET", "/api/v3/chats/chat-restart/messages", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("messages after restart status = %d", rec.Code)
	}
	msgs := decodeBody(t, rec)["messages"].([]any)
	if len(msgs) != 1 || msgs[0].(map[string]any)["content"] != "remember this" {
		t.Fatalf("messages after restart = %v", msgs)
	}
}

// TestChatCompletionsPersists turns: a /v1 call with chat_id stores
// the user turn and the assistant turn, and the stored user message
// keeps the original text (not the attachment-augmented request).
func TestChatCompletionsPersists(t *testing.T) {
	srv, _ := testServer(t)
	rec := doReq(t, srv, "127.0.0.1:1", "POST", "/api/v3/chats", `{"id":"chat-1"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create status = %d", rec.Code)
	}
	rec = doReq(t, srv, "127.0.0.1:1", "POST", "/v1/chat/completions",
		`{"model":"m1","chat_id":"chat-1","messages":[{"role":"user","content":"hi"}]}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("chat status = %d: %s", rec.Code, rec.Body.String())
	}
	rec = doReq(t, srv, "127.0.0.1:1", "GET", "/api/v3/chats/chat-1/messages", "")
	msgs := decodeBody(t, rec)["messages"].([]any)
	if len(msgs) != 2 {
		t.Fatalf("messages = %d, want 2: %v", len(msgs), msgs)
	}
	if msgs[0].(map[string]any)["role"] != "user" || msgs[0].(map[string]any)["content"] != "hi" {
		t.Fatalf("user message = %v", msgs[0])
	}
	asst := msgs[1].(map[string]any)
	if asst["role"] != "assistant" || asst["content"] != "ok from m1" || asst["provider"] != "fake" || asst["account_id"] != "a1" {
		t.Fatalf("assistant message = %v", asst)
	}
	// The first user message auto-titled the chat.
	rec = doReq(t, srv, "127.0.0.1:1", "GET", "/api/v3/chats/chat-1", "")
	if decodeBody(t, rec)["title"] != "hi" {
		t.Fatalf("auto-title = %v", decodeBody(t, rec)["title"])
	}
}

// TestChatCompletionsStreamPersists: the streamed answer is persisted
// after the stream ends (the engine's stream Result has no content,
// so the handler accumulates the chunks it flushed).
func TestChatCompletionsStreamPersists(t *testing.T) {
	srv, _ := testServer(t)
	rec := doReq(t, srv, "127.0.0.1:1", "POST", "/api/v3/chats", `{"id":"chat-1"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create status = %d", rec.Code)
	}
	rec = doReq(t, srv, "127.0.0.1:1", "POST", "/v1/chat/completions",
		`{"model":"m1","stream":true,"chat_id":"chat-1","messages":[{"role":"user","content":"hi"}]}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("stream status = %d: %s", rec.Code, rec.Body.String())
	}
	rec = doReq(t, srv, "127.0.0.1:1", "GET", "/api/v3/chats/chat-1/messages", "")
	msgs := decodeBody(t, rec)["messages"].([]any)
	if len(msgs) != 2 {
		t.Fatalf("messages = %d, want 2: %v", len(msgs), msgs)
	}
	if msgs[1].(map[string]any)["content"] != "hello world" {
		t.Fatalf("streamed assistant message = %v", msgs[1])
	}
}

func TestCompareFanOut(t *testing.T) {
	srv, svc := testServer(t)
	if _, err := svc.Add(context.Background(), db.ProviderAccount{ID: "a2", ProviderID: "fake2", Name: "Second"}, "sk-test2"); err != nil {
		t.Fatal(err)
	}
	rec := doReq(t, srv, "127.0.0.1:1", "POST", "/api/v3/compare",
		`{"prompt":"hi","models":["m1","m2"]}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("compare status = %d: %s", rec.Code, rec.Body.String())
	}
	results := decodeBody(t, rec)["results"].([]any)
	if len(results) != 2 {
		t.Fatalf("results = %d, want 2", len(results))
	}
	r0 := results[0].(map[string]any)
	r1 := results[1].(map[string]any)
	if r0["model"] != "m1" || r0["content"] != "ok from m1" || r0["provider"] != "fake" || r0["account_id"] != "a1" {
		t.Fatalf("result 0 = %v", r0)
	}
	if r1["model"] != "m2" || r1["content"] != "ok from m2" || r1["provider"] != "fake2" || r1["account_id"] != "a2" {
		t.Fatalf("result 1 = %v", r1)
	}
	if _, hasErr := r0["error"]; hasErr {
		t.Fatalf("result 0 has unexpected error: %v", r0)
	}
	if r0["latency_ms"] == nil {
		t.Fatal("latency_ms missing")
	}
}

// TestCompareFailureIsPerColumn: an unservable model reports its
// error in its own column while the other column still answers.
func TestCompareFailureIsPerColumn(t *testing.T) {
	srv, _ := testServer(t)
	rec := doReq(t, srv, "127.0.0.1:1", "POST", "/api/v3/compare",
		`{"prompt":"hi","models":["m1","nope"]}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("compare status = %d: %s", rec.Code, rec.Body.String())
	}
	results := decodeBody(t, rec)["results"].([]any)
	if len(results) != 2 {
		t.Fatalf("results = %d, want 2", len(results))
	}
	if results[0].(map[string]any)["content"] != "ok from m1" {
		t.Fatalf("result 0 = %v", results[0])
	}
	if results[1].(map[string]any)["error"] == nil || results[1].(map[string]any)["error"] == "" {
		t.Fatalf("result 1 = %v, want an error in its column", results[1])
	}
	if results[1].(map[string]any)["content"] != "" {
		t.Fatalf("failed column has content: %v", results[1])
	}
}

func TestCompareValidation(t *testing.T) {
	srv, _ := testServer(t)
	cases := []struct {
		name string
		body string
	}{
		{"one model", `{"prompt":"hi","models":["m1"]}`},
		{"four models", `{"prompt":"hi","models":["m1","m2","m1","m2"]}`},
		{"duplicate", `{"prompt":"hi","models":["m1","m1"]}`},
		{"alias", `{"prompt":"hi","models":["auto","m1"]}`},
		{"empty prompt", `{"prompt":"  ","models":["m1","m2"]}`},
		{"unknown chat", `{"prompt":"hi","models":["m1","m2"],"chat_id":"nope"}`},
	}
	for _, tc := range cases {
		rec := doReq(t, srv, "127.0.0.1:1", "POST", "/api/v3/compare", tc.body)
		if rec.Code != http.StatusBadRequest && rec.Code != http.StatusNotFound {
			t.Errorf("%s: status = %d, want 400/404: %s", tc.name, rec.Code, rec.Body.String())
		}
	}
	// The "unknown chat" case must be the 404; the rest 400.
	rec := doReq(t, srv, "127.0.0.1:1", "POST", "/api/v3/compare",
		`{"prompt":"hi","models":["m1","m2"],"chat_id":"nope"}`)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("unknown chat status = %d, want 404", rec.Code)
	}
}

// doMultipart builds a multipart upload request for one file field.
func doMultipart(t *testing.T, srv *Server, path, fieldName, filename, mime string, data []byte) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	part, err := w.CreateFormFile(fieldName, filename)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := part.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, path, &buf)
	req.RemoteAddr = "127.0.0.1:1"
	req.Header.Set("Content-Type", w.FormDataContentType())
	_ = mime
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	return rec
}

func TestAttachmentUpload(t *testing.T) {
	srv, _ := testServer(t)
	rec := doReq(t, srv, "127.0.0.1:1", "POST", "/api/v3/chats", `{"id":"chat-1"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create status = %d", rec.Code)
	}

	// Text file: extracted inline.
	rec = doMultipart(t, srv, "/api/v3/chats/chat-1/attachments", "file", "notes.txt", "text/plain", []byte("hello\nworld"))
	if rec.Code != http.StatusCreated {
		t.Fatalf("upload text status = %d: %s", rec.Code, rec.Body.String())
	}
	att := decodeBody(t, rec)
	if att["filename"] != "notes.txt" || att["text_extract"] != "hello\nworld" {
		t.Fatalf("attachment = %v", att)
	}
	textAttID := att["id"].(string)

	// Image: no text extract, but the send path gets a data URI part.
	png := []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A, 0x00, 0x00, 0x00, 0x0D}
	rec = doMultipart(t, srv, "/api/v3/chats/chat-1/attachments", "file", "shot.png", "image/png", png)
	if rec.Code != http.StatusCreated {
		t.Fatalf("upload image status = %d: %s", rec.Code, rec.Body.String())
	}
	imgAtt := decodeBody(t, rec)
	if imgAtt["text_extract"] != "" {
		t.Fatalf("image text_extract = %v, want empty", imgAtt["text_extract"])
	}
	imgAttID := imgAtt["id"].(string)

	// PDF: best-effort extraction from a plain (uncompressed) stream.
	pdf := []byte("%PDF-1.4\n1 0 obj\n<< /Length 44 >>\nstream\nBT (Quarterly report)Tj ET\nendstream\nendobj\n%%EOF\n")
	rec = doMultipart(t, srv, "/api/v3/chats/chat-1/attachments", "file", "report.pdf", "application/pdf", pdf)
	if rec.Code != http.StatusCreated {
		t.Fatalf("upload pdf status = %d: %s", rec.Code, rec.Body.String())
	}
	if decodeBody(t, rec)["text_extract"] != "Quarterly report" {
		t.Fatalf("pdf text_extract = %v", decodeBody(t, rec))
	}

	// Rejected: an executable is not an image, PDF or text file.
	rec = doMultipart(t, srv, "/api/v3/chats/chat-1/attachments", "file", "evil.exe", "application/octet-stream", []byte("MZ"))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("exe upload status = %d, want 400: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "unsupported_file_type") {
		t.Fatalf("exe body = %s", rec.Body.String())
	}

	// Rejected: missing chat.
	rec = doMultipart(t, srv, "/api/v3/chats/nope/attachments", "file", "a.txt", "text/plain", []byte("x"))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("missing chat upload status = %d, want 404", rec.Code)
	}

	// The send path: text context + image part reach the model, and
	// the stored user message keeps the original text.
	rec = doReq(t, srv, "127.0.0.1:1", "POST", "/v1/chat/completions",
		`{"model":"m1","chat_id":"chat-1","attachment_ids":["`+textAttID+`","`+imgAttID+`"],"messages":[{"role":"user","content":"read these"}]}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("chat with attachments status = %d: %s", rec.Code, rec.Body.String())
	}
	sent := testFakeBackends["fake"].lastMessages
	if len(sent) != 1 {
		t.Fatalf("sent messages = %d, want 1", len(sent))
	}
	if !strings.Contains(sent[0].Content, "hello\nworld") || !strings.Contains(sent[0].Content, "[Image attached: shot.png]") {
		t.Fatalf("upstream content = %q, want text extract + image note", sent[0].Content)
	}
	if len(sent[0].Parts) != 2 || sent[0].Parts[1].Type != "image_url" ||
		!strings.HasPrefix(sent[0].Parts[1].ImageURL, "data:image/png;base64,") {
		t.Fatalf("upstream parts = %+v, want text + image_url", sent[0].Parts)
	}
	rec = doReq(t, srv, "127.0.0.1:1", "GET", "/api/v3/chats/chat-1/messages", "")
	msgs := decodeBody(t, rec)["messages"].([]any)
	if len(msgs) != 2 {
		t.Fatalf("messages = %d, want 2", len(msgs))
	}
	user := msgs[0].(map[string]any)
	if user["content"] != "read these" {
		t.Fatalf("stored user content = %q, want the original text", user["content"])
	}
	atts := user["attachments"].([]any)
	if len(atts) != 2 {
		t.Fatalf("stored attachment ids = %v", atts)
	}
	if atts[0].(map[string]any)["id"] != textAttID || atts[1].(map[string]any)["id"] != imgAttID {
		t.Fatalf("stored attachment ids = %v", atts)
	}
	if atts[0].(map[string]any)["filename"] != "notes.txt" || atts[1].(map[string]any)["filename"] != "shot.png" {
		t.Fatalf("stored attachment filenames = %v", atts)
	}

	// attachment_ids without chat_id is a 400.
	rec = doReq(t, srv, "127.0.0.1:1", "POST", "/v1/chat/completions",
		`{"model":"m1","attachment_ids":["`+textAttID+`"],"messages":[{"role":"user","content":"x"}]}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("attachments without chat status = %d, want 400", rec.Code)
	}
}

func TestAttachmentUploadTooLarge(t *testing.T) {
	srv, _ := testServer(t)
	rec := doReq(t, srv, "127.0.0.1:1", "POST", "/api/v3/chats", `{"id":"chat-1"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create status = %d", rec.Code)
	}
	big := make([]byte, 10<<20+1)
	for i := range big {
		big[i] = 'a'
	}
	rec = doMultipart(t, srv, "/api/v3/chats/chat-1/attachments", "file", "big.txt", "text/plain", big)
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("over-cap upload status = %d, want 413: %s", rec.Code, rec.Body.String())
	}
}

func TestAttachmentDeleteEndpoint(t *testing.T) {
	srv, _ := testServer(t)
	rec := doReq(t, srv, "127.0.0.1:1", "POST", "/api/v3/chats", `{"id":"chat-1"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create status = %d", rec.Code)
	}
	rec = doMultipart(t, srv, "/api/v3/chats/chat-1/attachments", "file", "note.txt", "text/plain", []byte("hello"))
	if rec.Code != http.StatusCreated {
		t.Fatalf("upload status = %d: %s", rec.Code, rec.Body.String())
	}
	attID := decodeBody(t, rec)["id"].(string)
	// Link it to a message, then delete it per-item (C33).
	rec = doReq(t, srv, "127.0.0.1:1", "POST", "/api/v3/chats/chat-1/messages",
		`{"role":"user","content":"hi","attachments":["`+attID+`"]}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("message status = %d: %s", rec.Code, rec.Body.String())
	}
	rec = doReq(t, srv, "127.0.0.1:1", "DELETE", "/api/v3/attachments/"+attID, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("delete status = %d: %s", rec.Code, rec.Body.String())
	}
	if body := decodeBody(t, rec); body["deleted"] != true || body["filename"] != "note.txt" {
		t.Fatalf("delete body = %v", body)
	}
	// Second delete is a 404.
	rec = doReq(t, srv, "127.0.0.1:1", "DELETE", "/api/v3/attachments/"+attID, "")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("second delete status = %d, want 404", rec.Code)
	}
	// The message no longer references the deleted attachment.
	rec = doReq(t, srv, "127.0.0.1:1", "GET", "/api/v3/chats/chat-1/messages", "")
	msgs := decodeBody(t, rec)["messages"].([]any)
	if len(msgs) != 1 {
		t.Fatalf("messages = %d, want 1", len(msgs))
	}
	if atts := msgs[0].(map[string]any)["attachments"].([]any); len(atts) != 0 {
		t.Fatalf("message attachments after delete = %v, want empty", atts)
	}
	// Deleting a missing id is a 404, not a 500.
	rec = doReq(t, srv, "127.0.0.1:1", "DELETE", "/api/v3/attachments/att_nope", "")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("delete missing status = %d, want 404", rec.Code)
	}
}

func TestMessageWithMissingAttachmentShowsNotTransferred(t *testing.T) {
	srv, _ := testServer(t)
	rec := doReq(t, srv, "127.0.0.1:1", "POST", "/api/v3/chats", `{"id":"chat-1"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create status = %d", rec.Code)
	}
	// A message referencing an attachment id that has no row/file
	// (e.g. its file did not travel in a backup) must show a clear
	// marker, never silently drop the attachment (C25).
	rec = doReq(t, srv, "127.0.0.1:1", "POST", "/api/v3/chats/chat-1/messages",
		`{"role":"user","content":"where is my file?","attachments":["att_missing"]}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("message status = %d: %s", rec.Code, rec.Body.String())
	}
	rec = doReq(t, srv, "127.0.0.1:1", "GET", "/api/v3/chats/chat-1/messages", "")
	msgs := decodeBody(t, rec)["messages"].([]any)
	if len(msgs) != 1 {
		t.Fatalf("messages = %d, want 1", len(msgs))
	}
	atts := msgs[0].(map[string]any)["attachments"].([]any)
	if len(atts) != 1 {
		t.Fatalf("attachments = %v, want the 1 missing id kept as a marker", atts)
	}
	marker := atts[0].(map[string]any)
	if marker["id"] != "att_missing" || marker["not_transferred"] != true {
		t.Fatalf("marker = %v, want id + not_transferred=true", marker)
	}
	if !strings.Contains(marker["note"].(string), "not transferred") {
		t.Fatalf("marker note = %q, want a 'not transferred' note", marker["note"])
	}
}
