package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/21xthSerenade/meguri/internal/config"
)

func testConfig() *config.Config {
	return &config.Config{
		Version: 1,
		Listen:  ":8080",
		Router: config.RouterConfig{
			Order: []string{"groq", "gemini"},
			Aliases: map[string][]string{
				"auto":  {"groq", "gemini"},
				"fast":  {"groq"},
				"smart": {"gemini"},
			},
		},
		Prices: map[string]config.PriceConfig{
			"openai/gpt-oss-120b": {Input: 1.0, Output: 2.0},
			"gemini-3.8-flash":    {Input: 1.0, Output: 2.0},
		},
	}
}

// fakeServer answers like a Meguri server: a fixed model list and a
// streaming chat that replies "Hi there!" with 10 prompt + 5 completion
// tokens, served by the requested model.
func fakeServer(t *testing.T) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/models":
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"object":"list","data":[
				{"id":"openai/gpt-oss-120b","object":"model","owned_by":"groq"},
				{"id":"openai/gpt-oss-20b","object":"model","owned_by":"groq"},
				{"id":"gemini-3.8-flash","object":"model","owned_by":"gemini"}]}`)
		case "/v1/chat/completions":
			var body struct {
				Model string `json:"model"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			model := body.Model
			if model == "auto" {
				model = "openai/gpt-oss-120b" // alias resolution, like the router
			}
			w.Header().Set("Content-Type", "text/event-stream")
			flusher := w.(http.Flusher)
			for _, piece := range []string{"Hi ", "there!"} {
				fmt.Fprintf(w, "data: {\"model\":%q,\"choices\":[{\"delta\":{\"content\":%q},\"finish_reason\":null}]}\n\n", model, piece)
				flusher.Flush()
			}
			fmt.Fprintf(w, "data: {\"model\":%q,\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":10,\"completion_tokens\":5,\"total_tokens\":15}}\n\n", model)
			flusher.Flush()
			fmt.Fprint(w, "data: [DONE]\n\n")
			flusher.Flush()
		case "/api/usage":
			fmt.Fprint(w, `{"groq":{"requests":1,"errors":0,"tokens":15,"prompt_tokens":10,"completion_tokens":5}}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
}

func runREPL(t *testing.T, srv *httptest.Server, input string) string {
	t.Helper()
	r := &REPL{
		Client:  NewClient(srv.URL),
		Config:  testConfig(),
		History: NewHistory(filepath.Join(t.TempDir(), "chats.jsonl")),
		In:      NewKeyReader(bytes.NewBufferString(input)),
		Out:     &bytes.Buffer{},
		Model:   "auto",
		Session: NewSessionID(time.Now()),
	}
	if err := r.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}
	return r.Out.(*bytes.Buffer).String()
}

func TestParseCommand(t *testing.T) {
	cases := []struct {
		in   string
		name string
		arg  string
		ok   bool
	}{
		{"/model", "model", "", true},
		{"/model gemini-3.8-flash", "model", "gemini-3.8-flash", true},
		{"/reset", "reset", "", true},
		{"/", "", "", false},
		{"hello", "", "", false},
		{"  /help  ", "help", "", true},
		{"/model  auto  ", "model", "auto", true},
	}
	for _, c := range cases {
		name, arg, ok := ParseCommand(c.in)
		if name != c.name || arg != c.arg || ok != c.ok {
			t.Errorf("ParseCommand(%q) = (%q, %q, %v), want (%q, %q, %v)",
				c.in, name, arg, ok, c.name, c.arg, c.ok)
		}
	}
}

func TestFormatCost(t *testing.T) {
	cases := map[float64]string{
		0:         "$0",
		0.00005:   "$0.00005",
		0.000061:  "$0.000061",
		0.00002:   "$0.00002",
		1.5:       "$1.5",
		0.0000045: "$0.000005", // 6 decimals, rounded
	}
	for in, want := range cases {
		if got := FormatCost(in); got != want {
			t.Errorf("FormatCost(%v) = %q, want %q", in, got, want)
		}
	}
}

func TestFormatFooter(t *testing.T) {
	// Wide: right-aligned totals.
	got := FormatFooter(150, 0.00005, true, 80)
	if !strings.HasPrefix(got, "Meguri Chat") || !strings.HasSuffix(got, "150 tokens · est. $0.00005") {
		t.Errorf("wide footer = %q", got)
	}
	if len(got) != 80 {
		t.Errorf("wide footer len = %d, want 80", len(got))
	}
	// No price: tokens only.
	got = FormatFooter(150, 0, false, 80)
	if !strings.HasSuffix(got, "150 tokens") || strings.Contains(got, "est.") {
		t.Errorf("unpriced footer = %q", got)
	}
	// Narrow/unknown width: single line.
	got = FormatFooter(150, 0.00005, true, 0)
	if got != "Meguri Chat · 150 tokens · est. $0.00005" {
		t.Errorf("narrow footer = %q", got)
	}
}

func TestOrderedAliases(t *testing.T) {
	got := orderedAliases(map[string][]string{
		"zeta":  {"groq"},
		"auto":  {"groq"},
		"smart": {"gemini"},
		"fast":  {"groq"},
		"alpha": {"gemini"},
	})
	want := []string{"auto", "fast", "smart", "alpha", "zeta"}
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("got %v, want %v", got, want)
		}
	}
}

func TestREPLBasicFlow(t *testing.T) {
	srv := fakeServer(t)
	defer srv.Close()
	out := runREPL(t, srv, "Hello\n/exit\n")
	if !strings.Contains(out, "Hi there!") {
		t.Errorf("reply missing from output:\n%s", stripANSI(out))
	}
	// 10 prompt + 5 completion tokens at $1/$2 per 1M = $0.00002.
	if !strings.Contains(out, "15 tokens · est. $0.00002") {
		t.Errorf("footer missing from output:\n%s", stripANSI(out))
	}
	if !strings.Contains(out, "meguri › ") {
		t.Errorf("assistant prefix missing:\n%s", stripANSI(out))
	}
}

func TestREPLModelCommand(t *testing.T) {
	srv := fakeServer(t)
	defer srv.Close()
	// /model opens the list; Down once lands on Fast; Enter selects it.
	out := runREPL(t, srv, "/model\r\x1b[B\r/exit\r")
	if !strings.Contains(out, "Model: fast") {
		t.Errorf("model change missing from output:\n%s", stripANSI(out))
	}
}

func TestREPLModelArg(t *testing.T) {
	srv := fakeServer(t)
	defer srv.Close()
	out := runREPL(t, srv, "/model gemini-3.8-flash\nHello\n/exit\n")
	if !strings.Contains(out, "Model: gemini-3.8-flash") {
		t.Errorf("model set missing:\n%s", stripANSI(out))
	}
}

func TestREPLUnknownModel(t *testing.T) {
	srv := fakeServer(t)
	defer srv.Close()
	out := runREPL(t, srv, "/model nosuchmodel\n/exit\n")
	if !strings.Contains(out, "Unknown model: nosuchmodel") {
		t.Errorf("unknown-model error missing:\n%s", stripANSI(out))
	}
	if !strings.Contains(out, "Type /model to see available models.") {
		t.Errorf("hint missing:\n%s", stripANSI(out))
	}
}

func TestREPLReset(t *testing.T) {
	srv := fakeServer(t)
	defer srv.Close()
	out := runREPL(t, srv, "Hello\n/reset\n/exit\n")
	if !strings.Contains(out, "Started a new chat.") {
		t.Errorf("reset confirmation missing:\n%s", stripANSI(out))
	}
	if !strings.Contains(out, "0 tokens") {
		t.Errorf("footer did not reset to 0 tokens:\n%s", stripANSI(out))
	}
}

func TestREPLUnknownCommand(t *testing.T) {
	srv := fakeServer(t)
	defer srv.Close()
	out := runREPL(t, srv, "/nope\n/exit\n")
	if !strings.Contains(out, "Unknown command: /nope") {
		t.Errorf("unknown-command error missing:\n%s", stripANSI(out))
	}
}

func TestREPLUsage(t *testing.T) {
	srv := fakeServer(t)
	defer srv.Close()
	out := runREPL(t, srv, "/usage\n/exit\n")
	if !strings.Contains(out, "groq") || !strings.Contains(out, "15 tokens") {
		t.Errorf("usage output missing:\n%s", stripANSI(out))
	}
}

// stripANSI removes escape sequences so assertions read the visible text.
func stripANSI(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == 0x1b {
			// Skip until a final byte (@-~).
			i++
			if i < len(s) && s[i] == '[' {
				for i++; i < len(s); i++ {
					if s[i] >= '@' && s[i] <= '~' {
						break
					}
				}
			}
			continue
		}
		b.WriteByte(s[i])
	}
	return b.String()
}
