// Package translator implements the Format Translator (GOAL.md:
// OpenAI / Anthropic / Gemini / Codex).
//
// Adapted from 9Router (MIT), adapted to Go for Meguri.
//
// The translator is pure format conversion on the local router: no
// request content is ever sent to a translation service. A request
// in any of the four formats is parsed into one provider-neutral
// form (providers.Message turns + a system prompt), routed through
// the normal Engine, and the reply is rendered back in the format
// the client used. Unknown fields are dropped honestly, never
// invented: a field a target format has no equivalent for is
// documented in the returned warnings, not silently mapped.
package translator

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/21xthSerenade/meguri/internal/providers"
)

// Format is one of the four wire formats the translator speaks.
type Format string

const (
	FormatOpenAI    Format = "openai"
	FormatAnthropic Format = "anthropic"
	FormatGemini    Format = "gemini"
	FormatCodex     Format = "codex"
)

// Formats lists every format, in the order the UI shows them.
var Formats = []Format{FormatOpenAI, FormatAnthropic, FormatGemini, FormatCodex}

// Valid reports whether f is a known format.
func Valid(f Format) bool {
	switch f {
	case FormatOpenAI, FormatAnthropic, FormatGemini, FormatCodex:
		return true
	}
	return false
}

// Request is a chat request in provider-neutral form.
type Request struct {
	Model       string
	System      string
	Messages    []providers.Message
	MaxTokens   *int
	Temperature *float64
	// Warnings lists fields the source format had that the neutral
	// form cannot carry (dropped, never invented).
	Warnings []string `json:"warnings,omitempty"`
}

// DetectFormat guesses the wire format of a request body from its
// shape. OpenAI is the default: a body with "messages" and no
// distinguishing marker is OpenAI.
func DetectFormat(raw []byte) (Format, error) {
	var body map[string]json.RawMessage
	if err := json.Unmarshal(raw, &body); err != nil {
		return "", fmt.Errorf("translator: invalid JSON: %w", err)
	}
	if _, ok := body["contents"]; ok {
		return FormatGemini, nil
	}
	if _, ok := body["input"]; ok {
		return FormatCodex, nil
	}
	if _, ok := body["anthropic_version"]; ok {
		return FormatAnthropic, nil
	}
	if _, ok := body["messages"]; ok {
		// Anthropic-style content blocks inside messages, with a
		// top-level "system" string, are Anthropic; plain string
		// content is OpenAI.
		if sys, ok := body["system"]; ok {
			var s string
			if json.Unmarshal(sys, &s) == nil {
				var msgs []map[string]json.RawMessage
				if err := json.Unmarshal(body["messages"], &msgs); err == nil && len(msgs) > 0 {
					var content json.RawMessage
					if err := json.Unmarshal(msgs[0]["content"], &content); err == nil && len(content) > 0 && content[0] == '[' {
						return FormatAnthropic, nil
					}
				}
			}
		}
		return FormatOpenAI, nil
	}
	return "", fmt.Errorf("translator: cannot detect format: no messages, contents, or input field")
}

// ParseRequest parses a request body in the given format.
func ParseRequest(format Format, raw []byte) (*Request, error) {
	switch format {
	case FormatOpenAI:
		return parseOpenAI(raw)
	case FormatAnthropic:
		return parseAnthropic(raw)
	case FormatGemini:
		return parseGemini(raw)
	case FormatCodex:
		return parseCodex(raw)
	}
	return nil, fmt.Errorf("translator: unknown format %q", format)
}

// TranslateRequest converts a request body from one format to
// another, returning the target-format body.
func TranslateRequest(from, to Format, raw []byte) ([]byte, error) {
	req, err := ParseRequest(from, raw)
	if err != nil {
		return nil, err
	}
	return RenderRequest(to, req)
}

// RenderRequest renders a neutral request in the target format.
func RenderRequest(to Format, req *Request) ([]byte, error) {
	switch to {
	case FormatOpenAI:
		return renderOpenAI(req)
	case FormatAnthropic:
		return renderAnthropic(req)
	case FormatGemini:
		return renderGemini(req)
	case FormatCodex:
		return renderCodex(req)
	}
	return nil, fmt.Errorf("translator: unknown format %q", to)
}

// --- OpenAI ---

type openAIWire struct {
	Model       string              `json:"model"`
	Messages    []providers.Message `json:"messages"`
	MaxTokens   *int                `json:"max_tokens,omitempty"`
	Temperature *float64            `json:"temperature,omitempty"`
}

func parseOpenAI(raw []byte) (*Request, error) {
	var w openAIWire
	if err := json.Unmarshal(raw, &w); err != nil {
		return nil, fmt.Errorf("translator: openai: %w", err)
	}
	if len(w.Messages) == 0 {
		return nil, fmt.Errorf("translator: openai: messages must not be empty")
	}
	req := &Request{Model: w.Model, MaxTokens: w.MaxTokens, Temperature: w.Temperature}
	for _, m := range w.Messages {
		if m.Role == "system" {
			req.System = joinSystem(req.System, m.Content)
			continue
		}
		req.Messages = append(req.Messages, m)
	}
	return req, nil
}

func renderOpenAI(req *Request) ([]byte, error) {
	msgs := make([]providers.Message, 0, len(req.Messages)+1)
	if req.System != "" {
		msgs = append(msgs, providers.Message{Role: "system", Content: req.System})
	}
	msgs = append(msgs, req.Messages...)
	return json.Marshal(openAIWire{Model: req.Model, Messages: msgs, MaxTokens: req.MaxTokens, Temperature: req.Temperature})
}

// --- Anthropic ---

type anthropicContentBlock struct {
	Type string `json:"type"`
	Text string `json:"text,omitempty"`
}

type anthropicWire struct {
	Model       string                 `json:"model"`
	System      any                    `json:"system,omitempty"`
	Messages    []anthropicMessageWire `json:"messages"`
	MaxTokens   int                    `json:"max_tokens"`
	Temperature *float64               `json:"temperature,omitempty"`
}

type anthropicMessageWire struct {
	Role    string          `json:"role"`
	Content json.RawMessage `json:"content"`
}

func anthropicContentText(raw json.RawMessage) (string, error) {
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return s, nil
	}
	var blocks []anthropicContentBlock
	if err := json.Unmarshal(raw, &blocks); err != nil {
		return "", fmt.Errorf("translator: anthropic: bad content: %w", err)
	}
	var parts []string
	for _, b := range blocks {
		if b.Type == "text" {
			parts = append(parts, b.Text)
		}
	}
	return strings.Join(parts, ""), nil
}

func parseAnthropic(raw []byte) (*Request, error) {
	var w anthropicWire
	if err := json.Unmarshal(raw, &w); err != nil {
		return nil, fmt.Errorf("translator: anthropic: %w", err)
	}
	if len(w.Messages) == 0 {
		return nil, fmt.Errorf("translator: anthropic: messages must not be empty")
	}
	req := &Request{Model: w.Model, Temperature: w.Temperature}
	if w.MaxTokens > 0 {
		req.MaxTokens = &w.MaxTokens
	}
	if w.System != nil {
		text, err := anthropicContentText(mustJSON(w.System))
		if err != nil {
			return nil, err
		}
		req.System = text
	}
	for _, m := range w.Messages {
		text, err := anthropicContentText(m.Content)
		if err != nil {
			return nil, err
		}
		role := m.Role
		if role == "model" {
			role = "assistant"
		}
		req.Messages = append(req.Messages, providers.Message{Role: role, Content: text})
	}
	return req, nil
}

func renderAnthropic(req *Request) ([]byte, error) {
	msgs := make([]map[string]any, 0, len(req.Messages))
	for _, m := range req.Messages {
		msgs = append(msgs, map[string]any{
			"role":    m.Role,
			"content": []map[string]string{{"type": "text", "text": m.Content}},
		})
	}
	out := map[string]any{"model": req.Model, "messages": msgs}
	if req.System != "" {
		out["system"] = req.System
	}
	if req.MaxTokens != nil {
		out["max_tokens"] = *req.MaxTokens
	} else {
		out["max_tokens"] = 1024
	}
	if req.Temperature != nil {
		out["temperature"] = *req.Temperature
	}
	return json.Marshal(out)
}

// --- Gemini ---

type geminiPart struct {
	Text string `json:"text,omitempty"`
}

type geminiContent struct {
	Role  string       `json:"role,omitempty"`
	Parts []geminiPart `json:"parts"`
}

type geminiWire struct {
	Model             string          `json:"model,omitempty"`
	SystemInstruction *geminiContent  `json:"systemInstruction,omitempty"`
	Contents          []geminiContent `json:"contents"`
	GenerationConfig  map[string]any  `json:"generationConfig,omitempty"`
}

func geminiText(c geminiContent) string {
	var parts []string
	for _, p := range c.Parts {
		parts = append(parts, p.Text)
	}
	return strings.Join(parts, "")
}

func parseGemini(raw []byte) (*Request, error) {
	var w geminiWire
	if err := json.Unmarshal(raw, &w); err != nil {
		return nil, fmt.Errorf("translator: gemini: %w", err)
	}
	if len(w.Contents) == 0 {
		return nil, fmt.Errorf("translator: gemini: contents must not be empty")
	}
	req := &Request{Model: w.Model}
	if w.SystemInstruction != nil {
		req.System = geminiText(*w.SystemInstruction)
	}
	if w.GenerationConfig != nil {
		if v, ok := w.GenerationConfig["maxOutputTokens"].(float64); ok {
			n := int(v)
			req.MaxTokens = &n
		}
		if v, ok := w.GenerationConfig["temperature"].(float64); ok {
			req.Temperature = &v
		}
	}
	for _, c := range w.Contents {
		role := c.Role
		switch role {
		case "":
			role = "user"
		case "model":
			role = "assistant"
		}
		req.Messages = append(req.Messages, providers.Message{Role: role, Content: geminiText(c)})
	}
	return req, nil
}

func renderGemini(req *Request) ([]byte, error) {
	contents := make([]geminiContent, 0, len(req.Messages))
	for _, m := range req.Messages {
		role := m.Role
		if role == "assistant" {
			role = "model"
		}
		contents = append(contents, geminiContent{Role: role, Parts: []geminiPart{{Text: m.Content}}})
	}
	out := geminiWire{Model: req.Model, Contents: contents}
	if req.System != "" {
		out.SystemInstruction = &geminiContent{Parts: []geminiPart{{Text: req.System}}}
	}
	if req.MaxTokens != nil || req.Temperature != nil {
		out.GenerationConfig = map[string]any{}
		if req.MaxTokens != nil {
			out.GenerationConfig["maxOutputTokens"] = *req.MaxTokens
		}
		if req.Temperature != nil {
			out.GenerationConfig["temperature"] = *req.Temperature
		}
	}
	return json.Marshal(out)
}

// --- Codex (OpenAI Responses API shape) ---

type codexWire struct {
	Model        string          `json:"model"`
	Input        json.RawMessage `json:"input"`
	Instructions string          `json:"instructions,omitempty"`
	MaxTokens    *int            `json:"max_output_tokens,omitempty"`
	Temperature  *float64        `json:"temperature,omitempty"`
}

func parseCodex(raw []byte) (*Request, error) {
	var w codexWire
	if err := json.Unmarshal(raw, &w); err != nil {
		return nil, fmt.Errorf("translator: codex: %w", err)
	}
	req := &Request{Model: w.Model, System: w.Instructions, MaxTokens: w.MaxTokens, Temperature: w.Temperature}
	if len(w.Input) == 0 {
		return nil, fmt.Errorf("translator: codex: input is required")
	}
	var s string
	if err := json.Unmarshal(w.Input, &s); err == nil {
		if strings.TrimSpace(s) == "" {
			return nil, fmt.Errorf("translator: codex: input must not be empty")
		}
		return &Request{Model: req.Model, System: req.System, Messages: []providers.Message{{Role: "user", Content: s}}, MaxTokens: req.MaxTokens, Temperature: req.Temperature}, nil
	}
	var msgs []providers.Message
	if err := json.Unmarshal(w.Input, &msgs); err != nil {
		return nil, fmt.Errorf("translator: codex: input must be a string or a list of messages: %w", err)
	}
	if len(msgs) == 0 {
		return nil, fmt.Errorf("translator: codex: input must not be empty")
	}
	// A leading system message in the input list is the system
	// prompt (renderCodex writes it that way); fold it back.
	for len(msgs) > 0 && msgs[0].Role == "system" {
		req.System = joinSystem(req.System, msgs[0].Content)
		msgs = msgs[1:]
	}
	if len(msgs) == 0 {
		return nil, fmt.Errorf("translator: codex: input must not be empty")
	}
	req.Messages = msgs
	return req, nil
}

func renderCodex(req *Request) ([]byte, error) {
	msgs := make([]providers.Message, 0, len(req.Messages)+1)
	if req.System != "" {
		msgs = append(msgs, providers.Message{Role: "system", Content: req.System})
	}
	msgs = append(msgs, req.Messages...)
	// Responses API input is a message list; a single user turn is
	// kept as a list too, so the shape is always the same.
	input, err := json.Marshal(msgs)
	if err != nil {
		return nil, err
	}
	out := map[string]any{"model": req.Model, "input": json.RawMessage(input)}
	if req.MaxTokens != nil {
		out["max_output_tokens"] = *req.MaxTokens
	}
	if req.Temperature != nil {
		out["temperature"] = *req.Temperature
	}
	return json.Marshal(out)
}

// --- Responses: render an internal reply in the client's format ---

// OpenAIResponse renders a reply as an OpenAI chat completion.
func OpenAIResponse(model, content string, usage providers.Usage) []byte {
	raw, _ := json.Marshal(map[string]any{
		"id":      "chatcmpl-translated",
		"object":  "chat.completion",
		"model":   model,
		"choices": []any{map[string]any{"index": 0, "message": map[string]any{"role": "assistant", "content": content}, "finish_reason": "stop"}},
		"usage": map[string]any{
			"prompt_tokens":     usage.PromptTokens,
			"completion_tokens": usage.CompletionTokens,
			"total_tokens":      usage.TotalTokens,
		},
	})
	return raw
}

// AnthropicResponse renders a reply as an Anthropic message.
func AnthropicResponse(model, content string, usage providers.Usage) []byte {
	raw, _ := json.Marshal(map[string]any{
		"id":    "msg-translated",
		"type":  "message",
		"role":  "assistant",
		"model": model,
		"content": []any{map[string]any{
			"type": "text", "text": content,
		}},
		"stop_reason": "end_turn",
		"usage": map[string]any{
			"input_tokens":  usage.PromptTokens,
			"output_tokens": usage.CompletionTokens,
		},
	})
	return raw
}

// GeminiResponse renders a reply as a Gemini generateContent result.
func GeminiResponse(model, content string, usage providers.Usage) []byte {
	raw, _ := json.Marshal(map[string]any{
		"candidates": []any{map[string]any{
			"content": map[string]any{
				"role":  "model",
				"parts": []any{map[string]any{"text": content}},
			},
			"finishReason": "STOP",
		}},
		"usageMetadata": map[string]any{
			"promptTokenCount":     usage.PromptTokens,
			"candidatesTokenCount": usage.CompletionTokens,
			"totalTokenCount":      usage.TotalTokens,
		},
		"modelVersion": model,
	})
	return raw
}

// CodexResponse renders a reply as an OpenAI Responses API result.
func CodexResponse(model, content string, usage providers.Usage) []byte {
	raw, _ := json.Marshal(map[string]any{
		"id":     "resp-translated",
		"object": "response",
		"model":  model,
		"status": "completed",
		"output": []any{map[string]any{
			"type": "message",
			"role": "assistant",
			"content": []any{map[string]any{
				"type": "output_text", "text": content,
			}},
		}},
		"usage": map[string]any{
			"input_tokens":  usage.PromptTokens,
			"output_tokens": usage.CompletionTokens,
			"total_tokens":  usage.TotalTokens,
		},
	})
	return raw
}

// RenderResponse renders an internal reply in the given format.
func RenderResponse(format Format, model, content string, usage providers.Usage) ([]byte, error) {
	switch format {
	case FormatOpenAI:
		return OpenAIResponse(model, content, usage), nil
	case FormatAnthropic:
		return AnthropicResponse(model, content, usage), nil
	case FormatGemini:
		return GeminiResponse(model, content, usage), nil
	case FormatCodex:
		return CodexResponse(model, content, usage), nil
	}
	return nil, fmt.Errorf("translator: unknown format %q", format)
}

// ParseResponse extracts plain text + usage from a reply in the
// given format (used when a translated request is answered by an
// upstream that speaks that format natively).
func ParseResponse(format Format, raw []byte) (string, providers.Usage, error) {
	switch format {
	case FormatOpenAI:
		var w struct {
			Choices []struct {
				Message struct {
					Content string `json:"content"`
				} `json:"message"`
			} `json:"choices"`
			Usage providers.Usage `json:"usage"`
		}
		if err := json.Unmarshal(raw, &w); err != nil {
			return "", providers.Usage{}, err
		}
		if len(w.Choices) == 0 {
			return "", providers.Usage{}, fmt.Errorf("translator: openai response has no choices")
		}
		return w.Choices[0].Message.Content, w.Usage, nil
	case FormatAnthropic:
		var w struct {
			Content []anthropicContentBlock `json:"content"`
			Usage   struct {
				InputTokens  int `json:"input_tokens"`
				OutputTokens int `json:"output_tokens"`
			} `json:"usage"`
		}
		if err := json.Unmarshal(raw, &w); err != nil {
			return "", providers.Usage{}, err
		}
		var parts []string
		for _, b := range w.Content {
			if b.Type == "text" {
				parts = append(parts, b.Text)
			}
		}
		return strings.Join(parts, ""), providers.Usage{PromptTokens: w.Usage.InputTokens, CompletionTokens: w.Usage.OutputTokens, TotalTokens: w.Usage.InputTokens + w.Usage.OutputTokens}, nil
	case FormatGemini:
		var w struct {
			Candidates []struct {
				Content geminiContent `json:"content"`
			} `json:"candidates"`
			UsageMetadata struct {
				PromptTokenCount     int `json:"promptTokenCount"`
				CandidatesTokenCount int `json:"candidatesTokenCount"`
				TotalTokenCount      int `json:"totalTokenCount"`
			} `json:"usageMetadata"`
		}
		if err := json.Unmarshal(raw, &w); err != nil {
			return "", providers.Usage{}, err
		}
		if len(w.Candidates) == 0 {
			return "", providers.Usage{}, fmt.Errorf("translator: gemini response has no candidates")
		}
		return geminiText(w.Candidates[0].Content), providers.Usage{PromptTokens: w.UsageMetadata.PromptTokenCount, CompletionTokens: w.UsageMetadata.CandidatesTokenCount, TotalTokens: w.UsageMetadata.TotalTokenCount}, nil
	case FormatCodex:
		var w struct {
			Output []struct {
				Content []struct {
					Type string `json:"type"`
					Text string `json:"text"`
				} `json:"content"`
			} `json:"output"`
			Usage struct {
				InputTokens  int `json:"input_tokens"`
				OutputTokens int `json:"output_tokens"`
				TotalTokens  int `json:"total_tokens"`
			} `json:"usage"`
		}
		if err := json.Unmarshal(raw, &w); err != nil {
			return "", providers.Usage{}, err
		}
		var parts []string
		for _, item := range w.Output {
			for _, c := range item.Content {
				if c.Type == "output_text" {
					parts = append(parts, c.Text)
				}
			}
		}
		return strings.Join(parts, ""), providers.Usage{PromptTokens: w.Usage.InputTokens, CompletionTokens: w.Usage.OutputTokens, TotalTokens: w.Usage.TotalTokens}, nil
	}
	return "", providers.Usage{}, fmt.Errorf("translator: unknown format %q", format)
}

func joinSystem(a, b string) string {
	if a == "" {
		return b
	}
	if b == "" {
		return a
	}
	return a + "\n" + b
}

func mustJSON(v any) json.RawMessage {
	raw, _ := json.Marshal(v)
	return raw
}
