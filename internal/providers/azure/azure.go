// Package azure speaks the Azure OpenAI Service wire format: the
// OpenAI chat-completions shape, but under a deployment-scoped path
// (https://{resource}.openai.azure.com/openai/deployments/{deployment})
// with an api-version query parameter and an api-key header instead of
// a Bearer token. The account's custom endpoint IS the deployment URL;
// without it the client refuses and tells the user what to set.
package azure

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/21xthSerenade/meguri/internal/providers"
	"github.com/21xthSerenade/meguri/internal/providers/httpx"
)

// DefaultAPIVersion is the Azure OpenAI api-version this client uses.
const DefaultAPIVersion = "2024-10-21"

// Config builds an Azure OpenAI client.
type Config struct {
	// BaseURL is the deployment URL, e.g.
	// https://{resource}.openai.azure.com/openai/deployments/{deployment}.
	BaseURL string
	// APIKey is the Azure API key (sent as the api-key header).
	APIKey string
	// TokenFn, when set, supplies an Entra ID access token instead
	// (sent as a Bearer token); it takes precedence over APIKey.
	TokenFn func(ctx context.Context) (string, error)
	Models  []providers.ModelInfo
	// APIVersion overrides DefaultAPIVersion.
	APIVersion string
	// HTTP overrides the HTTP client (tests inject httptest clients).
	HTTP *http.Client
}

// Client is the Azure OpenAI chat backend. It implements
// providers.ChatBackend.
type Client struct {
	baseURL    string
	apiKey     string
	tokenFn    func(ctx context.Context) (string, error)
	apiVersion string
	models     []providers.ModelInfo
	http       *httpx.Client
}

// New builds a Client. An empty BaseURL is left empty; callers check
// it before chatting (the catalog refuses with the setup hint).
func New(cfg Config) *Client {
	h := cfg.HTTP
	if h == nil {
		h = httpx.DefaultClient()
	}
	ver := cfg.APIVersion
	if ver == "" {
		ver = DefaultAPIVersion
	}
	return &Client{
		baseURL:    strings.TrimSuffix(strings.TrimSpace(cfg.BaseURL), "/"),
		apiKey:     strings.TrimSpace(cfg.APIKey),
		tokenFn:    cfg.TokenFn,
		apiVersion: ver,
		models:     append([]providers.ModelInfo(nil), cfg.Models...),
		http:       &httpx.Client{HTTP: h, Retries: httpx.MaxRetries},
	}
}

// HasCredential reports whether any credential is configured.
func (c *Client) HasCredential() bool { return c.tokenFn != nil || c.apiKey != "" }

func (c *Client) authHeaders(ctx context.Context) (map[string]string, error) {
	h := map[string]string{}
	if c.tokenFn != nil {
		tok, err := c.tokenFn(ctx)
		if err != nil {
			return nil, err
		}
		if strings.TrimSpace(tok) != "" {
			h["Authorization"] = "Bearer " + tok
		}
		return h, nil
	}
	if c.apiKey == "" {
		return nil, &providers.StatusError{StatusCode: 401, Body: "no Azure API key configured"}
	}
	h["api-key"] = c.apiKey
	return h, nil
}

func (c *Client) requireBaseURL() error {
	if c.baseURL == "" {
		return fmt.Errorf("Azure OpenAI needs a deployment endpoint: set the endpoint to https://{resource}.openai.azure.com/openai/deployments/{deployment}")
	}
	return nil
}

func (c *Client) chatURL(stream bool) string {
	return c.baseURL + "/chat/completions?api-version=" + c.apiVersion
}

// resourceRoot strips a trailing /openai/deployments/{deployment}
// (or /openai/deployments) from the deployment URL, giving the
// resource root the deployments list lives under.
func (c *Client) resourceRoot() string {
	u := c.baseURL
	if i := strings.Index(u, "/openai/deployments"); i >= 0 {
		return u[:i]
	}
	return u
}

type chatBody struct {
	Model       string              `json:"model"`
	Messages    []providers.Message `json:"messages"`
	Temperature *float64            `json:"temperature,omitempty"`
	MaxTokens   *int                `json:"max_tokens,omitempty"`
	Stream      bool                `json:"stream"`
	// Tools carries the native function tools: Azure OpenAI speaks
	// the same chat-completions wire format as OpenAI.
	Tools      []wireTool `json:"tools,omitempty"`
	ToolChoice string     `json:"tool_choice,omitempty"`
}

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

type chatResponse struct {
	Model   string `json:"model"`
	Choices []struct {
		Message struct {
			Content   string `json:"content"`
			ToolCalls []struct {
				ID       string `json:"id"`
				Type     string `json:"type"`
				Function struct {
					Name      string `json:"name"`
					Arguments string `json:"arguments"`
				} `json:"function"`
			} `json:"tool_calls,omitempty"`
		} `json:"message"`
	} `json:"choices"`
	Usage struct {
		PromptTokens     int `json:"prompt_tokens"`
		CompletionTokens int `json:"completion_tokens"`
		TotalTokens      int `json:"total_tokens"`
	} `json:"usage"`
}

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

// Chat performs one non-streaming chat completion. The model name is
// the deployment name; the request model field is sent as-is.
// With req.Tools set, the tools are sent natively (Azure OpenAI
// speaks the same chat-completions wire format as OpenAI) and the
// model's tool_calls come back in ChatResponse.ToolCalls.
func (c *Client) Chat(ctx context.Context, req providers.ChatRequest) (providers.ChatResponse, error) {
	if err := c.requireBaseURL(); err != nil {
		return providers.ChatResponse{}, err
	}
	headers, err := c.authHeaders(ctx)
	if err != nil {
		return providers.ChatResponse{}, err
	}
	tools, toolChoice := wireTools(req.Tools)
	body := chatBody{Model: req.Model, Messages: req.Messages, Temperature: req.Temperature, MaxTokens: req.MaxTokens, Tools: tools, ToolChoice: toolChoice}
	resp, err := c.http.PostJSON(ctx, c.chatURL(false), headers, body)
	if err != nil {
		return providers.ChatResponse{}, err
	}
	var out chatResponse
	if err := httpx.DecodeJSON(resp, &out); err != nil {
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
	return providers.ChatResponse{
		Model:     out.Model,
		Content:   content,
		ToolCalls: toolCalls,
		Provider:  "azure",
		Usage: providers.Usage{
			PromptTokens:     out.Usage.PromptTokens,
			CompletionTokens: out.Usage.CompletionTokens,
			TotalTokens:      out.Usage.TotalTokens,
		},
	}, nil
}

// ChatStream performs a streaming chat completion.
func (c *Client) ChatStream(ctx context.Context, req providers.ChatRequest, fn func(providers.StreamChunk) error) error {
	if len(req.Tools) > 0 {
		return providers.ErrToolsUnsupported
	}
	if err := c.requireBaseURL(); err != nil {
		return err
	}
	headers, err := c.authHeaders(ctx)
	if err != nil {
		return err
	}
	body := chatBody{Model: req.Model, Messages: req.Messages, Temperature: req.Temperature, MaxTokens: req.MaxTokens, Stream: true}
	resp, err := c.http.PostJSON(ctx, c.chatURL(true), headers, body)
	if err != nil {
		return err
	}
	return httpx.ReadSSE(resp, func(data []byte) error {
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
}

type deploymentsResponse struct {
	Data []struct {
		ID    string `json:"id"`
		Model string `json:"model"`
	} `json:"data"`
}

// DiscoverModels lists the resource's deployments (GET
// {resourceRoot}/openai/deployments?api-version=...). The deployment
// id is the model name to chat with.
func (c *Client) DiscoverModels(ctx context.Context) ([]providers.ModelInfo, error) {
	if err := c.requireBaseURL(); err != nil {
		return nil, err
	}
	headers, err := c.authHeaders(ctx)
	if err != nil {
		return nil, err
	}
	url := c.resourceRoot() + "/openai/deployments?api-version=" + c.apiVersion
	resp, err := c.http.Get(ctx, url, headers)
	if err != nil {
		return nil, err
	}
	var out deploymentsResponse
	if err := httpx.DecodeJSON(resp, &out); err != nil {
		return nil, err
	}
	known := make(map[string]providers.ModelInfo, len(c.models))
	for _, m := range c.models {
		known[m.ID] = m
	}
	var models []providers.ModelInfo
	for _, d := range out.Data {
		id := strings.TrimSpace(d.ID)
		if id == "" {
			continue
		}
		if prev, ok := known[id]; ok {
			models = append(models, prev)
			continue
		}
		models = append(models, providers.ModelInfo{ID: id, Capabilities: []providers.Capability{providers.CapChat}})
	}
	if len(models) == 0 {
		return nil, fmt.Errorf("azure: no deployments found on this resource")
	}
	return models, nil
}

// Test lists deployments: a cheap authenticated call.
func (c *Client) Test(ctx context.Context) error {
	_, err := c.DiscoverModels(ctx)
	return err
}

// Compile-time check: Client implements providers.ChatBackend.
var _ providers.ChatBackend = (*Client)(nil)
