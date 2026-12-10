package openaicompat

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/21xthSerenade/meguri/internal/providers"
	"github.com/21xthSerenade/meguri/internal/providers/httpx"
)

// wireTool is one native function tool in the OpenAI wire format.
type wireTool struct {
	Type     string `json:"type"`
	Function struct {
		Name        string         `json:"name"`
		Description string         `json:"description,omitempty"`
		Parameters  map[string]any `json:"parameters,omitempty"`
	} `json:"function"`
}

// wireTools converts Meguri tool definitions to the OpenAI wire
// format (function tools, tool_choice "auto").
func wireTools(tools []providers.ToolDef) ([]wireTool, string) {
	if len(tools) == 0 {
		return nil, ""
	}
	out := make([]wireTool, 0, len(tools))
	for _, t := range tools {
		var wt wireTool
		wt.Type = "function"
		wt.Function.Name = t.Name
		wt.Function.Description = t.Description
		wt.Function.Parameters = t.Parameters
		out = append(out, wt)
	}
	return out, "auto"
}

// chatBody is the wire format for POST /chat/completions.
type chatBody struct {
	Model       string              `json:"model"`
	Messages    []providers.Message `json:"messages"`
	Temperature *float64            `json:"temperature,omitempty"`
	MaxTokens   *int                `json:"max_tokens,omitempty"`
	Stream      bool                `json:"stream"`
	// ReasoningEffort carries the Thinking level (B05) for providers
	// whose chat-completions API accepts it (OpenAI and compatible
	// routers). Omitted when unset; providers that reject the field
	// surface their own error honestly.
	ReasoningEffort string `json:"reasoning_effort,omitempty"`
	// Tools carries the native function tools (OpenAI format);
	// ToolChoice "auto" lets the model decide whether to call one.
	Tools      []wireTool `json:"tools,omitempty"`
	ToolChoice string     `json:"tool_choice,omitempty"`
}

// chatToolCall is one native tool call in a response message.
type chatToolCall struct {
	ID       string `json:"id"`
	Type     string `json:"type"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

// chatResponse is the wire format of a non-streaming completion.
type chatResponse struct {
	Model   string `json:"model"`
	Choices []struct {
		Message struct {
			Content   string         `json:"content"`
			ToolCalls []chatToolCall `json:"tool_calls,omitempty"`
		} `json:"message"`
	} `json:"choices"`
	Usage struct {
		PromptTokens        int `json:"prompt_tokens"`
		CompletionTokens    int `json:"completion_tokens"`
		TotalTokens         int `json:"total_tokens"`
		PromptTokensDetails *struct {
			CachedTokens int `json:"cached_tokens"`
		} `json:"prompt_tokens_details,omitempty"`
	} `json:"usage"`
}

// streamChunk is one SSE data payload of a streaming completion.
type streamChunk struct {
	Model   string `json:"model"`
	Choices []struct {
		Delta struct {
			Content string `json:"content"`
		} `json:"delta"`
		FinishReason *string `json:"finish_reason"`
	} `json:"choices"`
	Usage *struct {
		PromptTokens     int `json:"prompt_tokens"`
		CompletionTokens int `json:"completion_tokens"`
		TotalTokens      int `json:"total_tokens"`
	} `json:"usage,omitempty"`
}

// Chat performs one non-streaming chat completion. With
// req.Tools set, the tools are sent natively (OpenAI function
// tools) and the model's tool_calls come back in
// ChatResponse.ToolCalls.
func (c *Client) Chat(ctx context.Context, req providers.ChatRequest) (providers.ChatResponse, error) {
	tools, toolChoice := wireTools(req.Tools)
	body := chatBody{
		Model: req.Model, Messages: req.Messages,
		Temperature: req.Temperature, MaxTokens: req.MaxTokens, Stream: false,
		ReasoningEffort: req.ThinkingLevel,
		Tools:           tools, ToolChoice: toolChoice,
	}
	headers, err := c.authHeaders(ctx)
	if err != nil {
		return providers.ChatResponse{}, err
	}
	resp, err := c.http.PostJSON(ctx, c.baseURL+"/chat/completions", headers, body)
	if err != nil {
		c.setErr(err)
		return providers.ChatResponse{}, err
	}
	var out chatResponse
	if err := httpx.DecodeJSON(resp, &out); err != nil {
		c.setErr(err)
		return providers.ChatResponse{}, err
	}
	content := ""
	var toolCalls []providers.ToolCall
	if len(out.Choices) > 0 {
		content = out.Choices[0].Message.Content
		for i, tc := range out.Choices[0].Message.ToolCalls {
			id := tc.ID
			if id == "" {
				// A tool call without an id cannot be answered:
				// synthesize a stable one instead of dropping it.
				id = fmt.Sprintf("call_%d", i)
			}
			toolCalls = append(toolCalls, providers.ToolCall{ID: id, Name: tc.Function.Name, Arguments: tc.Function.Arguments})
		}
	}
	cached := 0
	if out.Usage.PromptTokensDetails != nil {
		cached = out.Usage.PromptTokensDetails.CachedTokens
	}
	c.setErr(nil)
	return providers.ChatResponse{
		Model:     out.Model,
		Content:   content,
		ToolCalls: toolCalls,
		Provider:  c.name,
		Usage: providers.Usage{
			PromptTokens:       out.Usage.PromptTokens,
			CompletionTokens:   out.Usage.CompletionTokens,
			TotalTokens:        out.Usage.TotalTokens,
			CachedPromptTokens: cached,
		},
	}, nil
}

// ChatStream performs a streaming chat completion, calling fn per chunk.
// Native tool calling is not supported on the streaming path:
// streaming tool_call deltas would need per-call argument
// accumulation, and Agent Mode (the only tools caller) uses the
// non-streaming Chat loop instead. A streaming request that
// carries Tools fails honestly with ErrToolsUnsupported.
func (c *Client) ChatStream(ctx context.Context, req providers.ChatRequest, fn func(providers.StreamChunk) error) error {
	if len(req.Tools) > 0 {
		return providers.ErrToolsUnsupported
	}
	body := chatBody{
		Model: req.Model, Messages: req.Messages,
		Temperature: req.Temperature, MaxTokens: req.MaxTokens, Stream: true,
		ReasoningEffort: req.ThinkingLevel,
	}
	headers, err := c.authHeaders(ctx)
	if err != nil {
		return err
	}
	resp, err := c.http.PostJSON(ctx, c.baseURL+"/chat/completions", headers, body)
	if err != nil {
		c.setErr(err)
		return err
	}
	err = httpx.ReadSSE(resp, func(data []byte) error {
		var chunk streamChunk
		if err := json.Unmarshal(data, &chunk); err != nil {
			return fmt.Errorf("decode stream chunk: %w", err)
		}
		sc := providers.StreamChunk{Model: chunk.Model}
		if len(chunk.Choices) > 0 {
			sc.Content = chunk.Choices[0].Delta.Content
			if chunk.Choices[0].FinishReason != nil {
				sc.Done = true
			}
		}
		if chunk.Usage != nil {
			sc.Usage = &providers.Usage{
				PromptTokens:     chunk.Usage.PromptTokens,
				CompletionTokens: chunk.Usage.CompletionTokens,
				TotalTokens:      chunk.Usage.TotalTokens,
			}
		}
		return fn(sc)
	})
	c.setErr(err)
	return err
}

// Compile-time check: Client implements providers.ChatBackend.
var _ providers.ChatBackend = (*Client)(nil)
