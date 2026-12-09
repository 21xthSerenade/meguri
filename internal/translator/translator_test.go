package translator

import (
	"encoding/json"
	"testing"

	"github.com/21xthSerenade/meguri/internal/providers"
)

func mustParse(t *testing.T, format Format, body string) *Request {
	t.Helper()
	req, err := ParseRequest(format, []byte(body))
	if err != nil {
		t.Fatalf("ParseRequest(%s): %v", format, err)
	}
	return req
}

func TestDetectFormat(t *testing.T) {
	cases := []struct {
		body string
		want Format
	}{
		{`{"model":"x","messages":[{"role":"user","content":"hi"}]}`, FormatOpenAI},
		{`{"model":"x","anthropic_version":"2023-06-01","messages":[{"role":"user","content":"hi"}],"max_tokens":10}`, FormatAnthropic},
		{`{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`, FormatGemini},
		{`{"model":"x","input":"hi"}`, FormatCodex},
	}
	for _, c := range cases {
		got, err := DetectFormat([]byte(c.body))
		if err != nil || got != c.want {
			t.Errorf("DetectFormat(%s) = %v, %v; want %v", c.body, got, err, c.want)
		}
	}
	if _, err := DetectFormat([]byte(`{"foo":1}`)); err == nil {
		t.Error("DetectFormat should fail on a body with no format marker")
	}
}

func TestRoundTripOpenAIAnthropicGeminiCodex(t *testing.T) {
	orig := mustParse(t, FormatOpenAI, `{"model":"m1","messages":[{"role":"system","content":"Be brief."},{"role":"user","content":"Hello"},{"role":"assistant","content":"Hi there"}],"temperature":0.5}`)
	for _, to := range Formats {
		raw, err := RenderRequest(to, orig)
		if err != nil {
			t.Fatalf("RenderRequest(%s): %v", to, err)
		}
		back, err := ParseRequest(to, raw)
		if err != nil {
			t.Fatalf("ParseRequest(%s) after render: %v (body %s)", to, err, raw)
		}
		if back.Model != "m1" || back.System != "Be brief." {
			t.Errorf("round-trip %s: model=%q system=%q", to, back.Model, back.System)
		}
		if len(back.Messages) != 2 || back.Messages[0].Content != "Hello" || back.Messages[1].Content != "Hi there" {
			t.Errorf("round-trip %s: messages=%+v", to, back.Messages)
		}
		if back.Temperature == nil || *back.Temperature != 0.5 {
			t.Errorf("round-trip %s: temperature lost: %+v", to, back.Temperature)
		}
	}
}

func TestTranslateRequest(t *testing.T) {
	anthropic := `{"model":"claude-x","system":"Be brief.","messages":[{"role":"user","content":[{"type":"text","text":"Hello"}]}],"max_tokens":100}`
	raw, err := TranslateRequest(FormatAnthropic, FormatGemini, []byte(anthropic))
	if err != nil {
		t.Fatalf("TranslateRequest: %v", err)
	}
	var gemini map[string]any
	if err := json.Unmarshal(raw, &gemini); err != nil {
		t.Fatalf("translated body is not JSON: %v", err)
	}
	if _, ok := gemini["contents"]; !ok {
		t.Errorf("gemini body has no contents: %s", raw)
	}
	if _, ok := gemini["systemInstruction"]; !ok {
		t.Errorf("gemini body lost the system prompt: %s", raw)
	}
}

func TestRenderResponseAndParseResponse(t *testing.T) {
	usage := providers.Usage{PromptTokens: 10, CompletionTokens: 5, TotalTokens: 15}
	for _, f := range Formats {
		raw, err := RenderResponse(f, "m1", "Hello back", usage)
		if err != nil {
			t.Fatalf("RenderResponse(%s): %v", f, err)
		}
		text, u, err := ParseResponse(f, raw)
		if err != nil {
			t.Fatalf("ParseResponse(%s): %v (body %s)", f, err, raw)
		}
		if text != "Hello back" {
			t.Errorf("format %s: text=%q", f, text)
		}
		if u.TotalTokens != 15 {
			t.Errorf("format %s: usage=%+v", f, u)
		}
	}
}

func TestParseAnthropicContentBlocks(t *testing.T) {
	req := mustParse(t, FormatAnthropic, `{"model":"x","messages":[{"role":"user","content":[{"type":"text","text":"a "},{"type":"text","text":"b"}]}],"max_tokens":10}`)
	if len(req.Messages) != 1 || req.Messages[0].Content != "a b" {
		t.Errorf("content blocks not joined: %+v", req.Messages)
	}
}

func mustJSONStr(t *testing.T, v any) string {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestParseErrors(t *testing.T) {
	for _, c := range []struct {
		format Format
		body   string
	}{
		{FormatOpenAI, `{"model":"x","messages":[]}`},
		{FormatAnthropic, `{"model":"x","messages":[]}`},
		{FormatGemini, `{"contents":[]}`},
		{FormatCodex, `{"model":"x"}`},
		{Format("nope"), `{}`},
	} {
		if _, err := ParseRequest(c.format, []byte(c.body)); err == nil {
			t.Errorf("ParseRequest(%s, %s) should fail", c.format, c.body)
		}
	}
}
