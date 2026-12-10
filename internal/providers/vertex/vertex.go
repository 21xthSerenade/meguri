// Package vertex speaks Google Vertex AI's Gemini API: the
// generateContent shape (contents + systemInstruction +
// generationConfig), addressed by project + location in the URL:
//
//	https://{location}-aiplatform.googleapis.com/v1/projects/{project}/locations/{location}
//
// The account's custom endpoint IS that project/location root. Auth
// is a Google OAuth2 access token (TokenFn, from the OAuth login) or,
// for API-key setups, an x-goog-api-key header.
package vertex

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"github.com/21xthSerenade/meguri/internal/providers"
	"github.com/21xthSerenade/meguri/internal/providers/httpx"
)

// Config builds a Vertex AI client.
type Config struct {
	// BaseURL is the project/location root, e.g.
	// https://us-central1-aiplatform.googleapis.com/v1/projects/my-proj/locations/us-central1.
	BaseURL string
	// APIKey is sent as x-goog-api-key when TokenFn is not set.
	APIKey string
	// TokenFn supplies a Google OAuth2 access token per request.
	TokenFn func(ctx context.Context) (string, error)
	Models  []providers.ModelInfo
	// HTTP overrides the HTTP client (tests inject httptest clients).
	HTTP *http.Client
}

// Client is the Vertex AI chat backend. It implements
// providers.ChatBackend.
type Client struct {
	baseURL string
	apiKey  string
	tokenFn func(ctx context.Context) (string, error)
	models  []providers.ModelInfo
	http    *httpx.Client
}

// New builds a Client.
func New(cfg Config) *Client {
	h := cfg.HTTP
	if h == nil {
		h = httpx.DefaultClient()
	}
	return &Client{
		baseURL: strings.TrimSuffix(strings.TrimSpace(cfg.BaseURL), "/"),
		apiKey:  strings.TrimSpace(cfg.APIKey),
		tokenFn: cfg.TokenFn,
		models:  append([]providers.ModelInfo(nil), cfg.Models...),
		http:    &httpx.Client{HTTP: h, Retries: httpx.MaxRetries},
	}
}

// HasCredential reports whether a token function or an API key is set.
func (c *Client) HasCredential() bool { return c.tokenFn != nil || c.apiKey != "" }

func (c *Client) authHeaders(ctx context.Context) (map[string]string, error) {
	if c.tokenFn != nil {
		tok, err := c.tokenFn(ctx)
		if err != nil {
			return nil, err
		}
		if strings.TrimSpace(tok) == "" {
			return nil, &providers.StatusError{StatusCode: 401, Body: "empty Google access token"}
		}
		return map[string]string{"Authorization": "Bearer " + tok}, nil
	}
	if c.apiKey == "" {
		return nil, &providers.StatusError{StatusCode: 401, Body: "no Google access token or API key configured"}
	}
	return map[string]string{"x-goog-api-key": c.apiKey}, nil
}

func (c *Client) requireBaseURL() error {
	if c.baseURL == "" {
		return fmt.Errorf("Vertex AI needs a project/location endpoint: set the endpoint to https://{location}-aiplatform.googleapis.com/v1/projects/{project}/locations/{location}")
	}
	return nil
}

type geminiPart struct {
	Text string `json:"text,omitempty"`
	// InlineData carries one image part (base64 + mime).
	InlineData *struct {
		MimeType string `json:"mimeType"`
		Data     string `json:"data"`
	} `json:"inlineData,omitempty"`
}

type geminiContent struct {
	Role  string       `json:"role,omitempty"`
	Parts []geminiPart `json:"parts"`
}

type generateBody struct {
	Contents          []geminiContent `json:"contents"`
	SystemInstruction *geminiContent  `json:"systemInstruction,omitempty"`
	GenerationConfig  *struct {
		Temperature     *float64 `json:"temperature,omitempty"`
		MaxOutputTokens *int     `json:"maxOutputTokens,omitempty"`
	} `json:"generationConfig,omitempty"`
}

type generateResponse struct {
	Candidates []struct {
		Content struct {
			Parts []geminiPart `json:"parts"`
		} `json:"content"`
		FinishReason string `json:"finishReason,omitempty"`
	} `json:"candidates"`
	UsageMetadata *struct {
		PromptTokenCount     int `json:"promptTokenCount"`
		CandidatesTokenCount int `json:"candidatesTokenCount"`
		TotalTokenCount      int `json:"totalTokenCount"`
	} `json:"usageMetadata,omitempty"`
}

// toGeminiContents translates OpenAI messages: system becomes the
// systemInstruction, assistant becomes role "model". Image parts
// become inlineData blocks; text stays text blocks.
func toGeminiContents(in []providers.Message) (contents []geminiContent, system *geminiContent) {
	for _, m := range in {
		parts := []geminiPart{{Text: m.Content}}
		if len(m.Parts) > 0 {
			parts = nil
			for _, p := range m.Parts {
				switch p.Type {
				case "image_url":
					mime, data := splitDataURI(p.ImageURL)
					if data == "" {
						continue
					}
					parts = append(parts, geminiPart{InlineData: &struct {
						MimeType string `json:"mimeType"`
						Data     string `json:"data"`
					}{MimeType: mime, Data: data}})
				default:
					if p.Text != "" {
						parts = append(parts, geminiPart{Text: p.Text})
					}
				}
			}
			if len(parts) == 0 {
				parts = []geminiPart{{Text: m.Content}}
			}
		}
		switch m.Role {
		case "system":
			if system == nil {
				system = &geminiContent{Parts: parts}
			} else {
				system.Parts = append(system.Parts, parts...)
			}
		case "assistant":
			contents = append(contents, geminiContent{Role: "model", Parts: parts})
		default:
			contents = append(contents, geminiContent{Role: "user", Parts: parts})
		}
	}
	return contents, system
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

func (c *Client) generateURL(model, action string) string {
	return c.baseURL + "/publishers/google/models/" + model + ":" + action
}

// Chat performs one non-streaming generateContent call. Vertex's
// generateContent API does have function declarations, but this
// client does not wire them, so a request carrying Tools fails
// honestly with ErrToolsUnsupported instead of silently dropping
// the tools.
func (c *Client) Chat(ctx context.Context, req providers.ChatRequest) (providers.ChatResponse, error) {
	if len(req.Tools) > 0 {
		return providers.ChatResponse{}, providers.ErrToolsUnsupported
	}
	if err := c.requireBaseURL(); err != nil {
		return providers.ChatResponse{}, err
	}
	if strings.TrimSpace(req.Model) == "" {
		return providers.ChatResponse{}, fmt.Errorf("vertex: a model id is required (e.g. gemini-2.5-flash)")
	}
	headers, err := c.authHeaders(ctx)
	if err != nil {
		return providers.ChatResponse{}, err
	}
	contents, system := toGeminiContents(req.Messages)
	body := generateBody{Contents: contents, SystemInstruction: system}
	if req.Temperature != nil || req.MaxTokens != nil {
		body.GenerationConfig = &struct {
			Temperature     *float64 `json:"temperature,omitempty"`
			MaxOutputTokens *int     `json:"maxOutputTokens,omitempty"`
		}{Temperature: req.Temperature, MaxOutputTokens: req.MaxTokens}
	}
	resp, err := c.http.PostJSON(ctx, c.generateURL(req.Model, "generateContent"), headers, body)
	if err != nil {
		return providers.ChatResponse{}, err
	}
	var out generateResponse
	if err := httpx.DecodeJSON(resp, &out); err != nil {
		return providers.ChatResponse{}, err
	}
	var content strings.Builder
	if len(out.Candidates) > 0 {
		for _, p := range out.Candidates[0].Content.Parts {
			content.WriteString(p.Text)
		}
	}
	usage := providers.Usage{}
	if out.UsageMetadata != nil {
		usage = providers.Usage{
			PromptTokens:     out.UsageMetadata.PromptTokenCount,
			CompletionTokens: out.UsageMetadata.CandidatesTokenCount,
			TotalTokens:      out.UsageMetadata.TotalTokenCount,
		}
	}
	return providers.ChatResponse{Model: req.Model, Content: content.String(), Provider: "vertex", Usage: usage}, nil
}

// ChatStream runs Chat and emits the whole answer as one chunk: the
// :streamGenerateContent SSE shape is not implemented, and pretending
// otherwise would be dishonest.
func (c *Client) ChatStream(ctx context.Context, req providers.ChatRequest, fn func(providers.StreamChunk) error) error {
	resp, err := c.Chat(ctx, req)
	if err != nil {
		return err
	}
	if err := fn(providers.StreamChunk{Content: resp.Content, Model: resp.Model}); err != nil {
		return err
	}
	return fn(providers.StreamChunk{Done: true, Model: resp.Model, Usage: &resp.Usage})
}

type listModelsResponse struct {
	Models []struct {
		Name        string `json:"name"`
		DisplayName string `json:"displayName"`
	} `json:"models"`
}

// DiscoverModels lists the publisher's models (GET
// {base}/publishers/google/models). The model id is the last path
// segment of the resource name.
func (c *Client) DiscoverModels(ctx context.Context) ([]providers.ModelInfo, error) {
	if err := c.requireBaseURL(); err != nil {
		return nil, err
	}
	headers, err := c.authHeaders(ctx)
	if err != nil {
		return nil, err
	}
	resp, err := c.http.Get(ctx, c.baseURL+"/publishers/google/models", headers)
	if err != nil {
		return nil, err
	}
	var out listModelsResponse
	if err := httpx.DecodeJSON(resp, &out); err != nil {
		return nil, err
	}
	known := make(map[string]providers.ModelInfo, len(c.models))
	for _, m := range c.models {
		known[m.ID] = m
	}
	var models []providers.ModelInfo
	for _, m := range out.Models {
		id := m.Name
		if i := strings.LastIndex(id, "/"); i >= 0 {
			id = id[i+1:]
		}
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		if prev, ok := known[id]; ok {
			models = append(models, prev)
			continue
		}
		models = append(models, providers.ModelInfo{ID: id, DisplayName: m.DisplayName, Capabilities: []providers.Capability{providers.CapChat}})
	}
	if len(models) == 0 {
		return nil, fmt.Errorf("vertex: no models returned for this project/location")
	}
	return models, nil
}

// Test lists models: a cheap authenticated call.
func (c *Client) Test(ctx context.Context) error {
	_, err := c.DiscoverModels(ctx)
	return err
}

// Compile-time check: Client implements providers.ChatBackend.
var _ providers.ChatBackend = (*Client)(nil)
