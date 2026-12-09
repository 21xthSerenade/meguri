package anthropic

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/21xthSerenade/meguri/internal/providers"
	"github.com/21xthSerenade/meguri/internal/providers/httpx"
)

// anthropicMessage is one turn in Anthropic's wire format. Content
// is a string for text-only turns, or a block array when the turn
// carries image parts.
type anthropicMessage struct {
	Role    string `json:"role"`
	Content any    `json:"content"`
}

// anthropicRequest is the wire format for POST /v1/messages.
type anthropicRequest struct {
	Model       string             `json:"model"`
	MaxTokens   int                `json:"max_tokens"`
	Messages    []anthropicMessage `json:"messages"`
	System      string             `json:"system,omitempty"`
	Temperature *float64           `json:"temperature,omitempty"`
	Stream      bool               `json:"stream"`
}

// splitSystem pulls "system" messages out: Anthropic wants them as a
// top-level field, not as a message role. Image parts become image
// blocks (base64 source); text stays a text block. A turn with no
// image parts keeps the plain string shape.
func splitSystem(msgs []providers.Message) (string, []anthropicMessage) {
	var sys []string
	var rest []anthropicMessage
	for _, m := range msgs {
		if m.Role == "system" {
			// System turns never carry images in Meguri; their text
			// goes to the top-level field, parts included.
			sys = append(sys, m.Content)
			continue
		}
		if len(m.Parts) == 0 {
			rest = append(rest, anthropicMessage{Role: m.Role, Content: m.Content})
			continue
		}
		blocks := []any{}
		for _, p := range m.Parts {
			switch p.Type {
			case "image_url":
				mime, data := splitDataURI(p.ImageURL)
				if data == "" {
					continue
				}
				blocks = append(blocks, map[string]any{
					"type": "image",
					"source": map[string]any{
						"type": "base64", "media_type": mime, "data": data,
					},
				})
			default:
				if p.Text != "" {
					blocks = append(blocks, map[string]any{"type": "text", "text": p.Text})
				}
			}
		}
		if len(blocks) == 0 {
			blocks = append(blocks, map[string]any{"type": "text", "text": m.Content})
		}
		rest = append(rest, anthropicMessage{Role: m.Role, Content: blocks})
	}
	return strings.Join(sys, "\n"), rest
}

// splitDataURI splits a data:<mime>;base64,<data> URI into its mime
// and base64 payload; ("", "") when it is not a data URI.
func splitDataURI(uri string) (mime, data string) {
	if !strings.HasPrefix(uri, "data:") {
		return "", ""
	}
	rest := strings.TrimPrefix(uri, "data:")
	semi := strings.Index(rest, ";base64,")
	if semi < 0 {
		return "", ""
	}
	return rest[:semi], rest[semi+len(";base64,"):]
}

func (c *Client) body(req providers.ChatRequest) anthropicRequest {
	maxTokens := 1024
	if req.MaxTokens != nil {
		maxTokens = *req.MaxTokens
	}
	system, rest := splitSystem(req.Messages)
	if c.SystemPrefix != "" {
		if system == "" {
			system = c.SystemPrefix
		} else if !strings.HasPrefix(system, c.SystemPrefix) {
			system = c.SystemPrefix + "\n" + system
		}
	}
	return anthropicRequest{
		Model: req.Model, MaxTokens: maxTokens, Messages: rest,
		System: system, Temperature: req.Temperature, Stream: req.Stream,
	}
}

// anthropicResponse is the wire format of a non-streaming message.
type anthropicResponse struct {
	Model   string `json:"model"`
	Content []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"content"`
	Usage struct {
		InputTokens  int `json:"input_tokens"`
		OutputTokens int `json:"output_tokens"`
	} `json:"usage"`
}

// Chat performs one non-streaming chat completion.
func (c *Client) Chat(ctx context.Context, req providers.ChatRequest) (providers.ChatResponse, error) {
	body := c.body(req)
	body.Stream = false
	headers, err := c.authHeaders(ctx)
	if err != nil {
		return providers.ChatResponse{}, err
	}
	resp, err := c.http.PostJSON(ctx, c.baseURL+"/v1/messages", headers, body)
	if err != nil {
		c.setErr(err)
		return providers.ChatResponse{}, err
	}
	var out anthropicResponse
	if err := httpx.DecodeJSON(resp, &out); err != nil {
		c.setErr(err)
		return providers.ChatResponse{}, err
	}
	var text strings.Builder
	for _, block := range out.Content {
		if block.Type == "text" {
			text.WriteString(block.Text)
		}
	}
	c.setErr(nil)
	return providers.ChatResponse{
		Model:    out.Model,
		Content:  text.String(),
		Provider: c.name,
		Usage: providers.Usage{
			PromptTokens:     out.Usage.InputTokens,
			CompletionTokens: out.Usage.OutputTokens,
			TotalTokens:      out.Usage.InputTokens + out.Usage.OutputTokens,
		},
	}, nil
}

// anthropicStreamEvent is one SSE data payload of a streaming message.
type anthropicStreamEvent struct {
	Type  string `json:"type"`
	Delta struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"delta"`
	Usage *struct {
		InputTokens  int `json:"input_tokens"`
		OutputTokens int `json:"output_tokens"`
	} `json:"usage,omitempty"`
}

// ChatStream performs a streaming chat completion.
func (c *Client) ChatStream(ctx context.Context, req providers.ChatRequest, fn func(providers.StreamChunk) error) error {
	body := c.body(req)
	body.Stream = true
	headers, err := c.authHeaders(ctx)
	if err != nil {
		return err
	}
	resp, err := c.http.PostJSON(ctx, c.baseURL+"/v1/messages", headers, body)
	if err != nil {
		c.setErr(err)
		return err
	}
	err = httpx.ReadSSE(resp, func(data []byte) error {
		var ev anthropicStreamEvent
		if err := json.Unmarshal(data, &ev); err != nil {
			return fmt.Errorf("decode stream event: %w", err)
		}
		switch ev.Type {
		case "content_block_delta":
			if ev.Delta.Type == "text_delta" && ev.Delta.Text != "" {
				return fn(providers.StreamChunk{Content: ev.Delta.Text})
			}
		case "message_delta":
			if ev.Usage != nil {
				return fn(providers.StreamChunk{Usage: &providers.Usage{
					PromptTokens:     ev.Usage.InputTokens,
					CompletionTokens: ev.Usage.OutputTokens,
					TotalTokens:      ev.Usage.InputTokens + ev.Usage.OutputTokens,
				}})
			}
		case "message_stop":
			return fn(providers.StreamChunk{Done: true})
		}
		return nil
	})
	c.setErr(err)
	return err
}

// Chat performs one non-streaming chat completion on the Provider,
// defaulting to DefaultModel when the request names no model.
func (p *Provider) Chat(ctx context.Context, req providers.ChatRequest) (providers.ChatResponse, error) {
	if req.Model == "" {
		req.Model = DefaultModel
	}
	return p.Base.Chat(ctx, req)
}

// ChatStream performs a streaming chat completion on the Provider,
// defaulting to DefaultModel when the request names no model.
func (p *Provider) ChatStream(ctx context.Context, req providers.ChatRequest, fn func(providers.StreamChunk) error) error {
	if req.Model == "" {
		req.Model = DefaultModel
	}
	return p.Base.ChatStream(ctx, req, fn)
}
