// Package replicate speaks the Replicate predictions API: create a
// prediction for a model (POST /v1/models/{owner}/{name}/predictions,
// which always runs the model's latest version — no version hash to
// track), then poll GET /v1/predictions/{id} until it succeeds. The
// model id is "owner/name", e.g. meta/meta-llama-3-70b-instruct.
// There is no /v1/models list endpoint, so DiscoverModels returns the
// static list.
package replicate

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/21xthSerenade/meguri/internal/providers"
	"github.com/21xthSerenade/meguri/internal/providers/httpx"
)

// BaseURL is the Replicate API root.
const BaseURL = "https://api.replicate.com/v1"

// Config builds a Replicate client.
type Config struct {
	APIKey string
	Models []providers.ModelInfo
	// BaseURL overrides BaseURL (tests point it at a fake server).
	BaseURL string
	// HTTP overrides the HTTP client (tests inject httptest clients).
	HTTP *http.Client
	// PollInterval overrides the 2s prediction poll (tests use ms).
	PollInterval time.Duration
	// PollTimeout caps how long one prediction is waited for.
	PollTimeout time.Duration
}

// Client is the Replicate chat backend. It implements
// providers.ChatBackend.
type Client struct {
	baseURL      string
	apiKey       string
	models       []providers.ModelInfo
	http         *httpx.Client
	pollInterval time.Duration
	pollTimeout  time.Duration
}

// New builds a Client.
func New(cfg Config) *Client {
	h := cfg.HTTP
	if h == nil {
		h = httpx.DefaultClient()
	}
	base := strings.TrimSuffix(strings.TrimSpace(cfg.BaseURL), "/")
	if base == "" {
		base = BaseURL
	}
	interval := cfg.PollInterval
	if interval <= 0 {
		interval = 2 * time.Second
	}
	timeout := cfg.PollTimeout
	if timeout <= 0 {
		timeout = 4 * time.Minute
	}
	return &Client{
		baseURL:      base,
		apiKey:       strings.TrimSpace(cfg.APIKey),
		models:       append([]providers.ModelInfo(nil), cfg.Models...),
		http:         &httpx.Client{HTTP: h, Retries: 0}, // no retries: a prediction create is not idempotent-safe to blindly repeat
		pollInterval: interval,
		pollTimeout:  timeout,
	}
}

// HasCredential reports whether an API key is configured.
func (c *Client) HasCredential() bool { return c.apiKey != "" }

func (c *Client) authHeaders() (map[string]string, error) {
	if c.apiKey == "" {
		return nil, &providers.StatusError{StatusCode: 401, Body: "no Replicate API key configured"}
	}
	return map[string]string{"Authorization": "Bearer " + c.apiKey}, nil
}

// splitModel splits "owner/name" into its parts.
func splitModel(id string) (owner, name string, err error) {
	parts := strings.SplitN(strings.TrimSpace(id), "/", 2)
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return "", "", fmt.Errorf("replicate: model id must be \"owner/name\" (e.g. meta/meta-llama-3-70b-instruct), got %q", id)
	}
	return parts[0], parts[1], nil
}

// buildPrompt renders the conversation as a plain-text transcript
// for the model's prompt input; system messages become the
// system_prompt input.
func buildPrompt(msgs []providers.Message) (prompt, system string) {
	var sys []string
	var lines []string
	for _, m := range msgs {
		switch m.Role {
		case "system":
			sys = append(sys, m.Content)
		case "assistant":
			lines = append(lines, "Assistant: "+m.Content)
		default:
			lines = append(lines, "User: "+m.Content)
		}
	}
	return strings.Join(lines, "\n"), strings.Join(sys, "\n")
}

type prediction struct {
	ID     string `json:"id"`
	Status string `json:"status"`
	Output any    `json:"output"`
	Error  any    `json:"error"`
	URLs   struct {
		Get string `json:"get"`
	} `json:"urls"`
}

func joinOutput(out any) string {
	switch v := out.(type) {
	case nil:
		return ""
	case string:
		return v
	case []any:
		var parts []string
		for _, item := range v {
			if s, ok := item.(string); ok {
				parts = append(parts, s)
			}
		}
		return strings.Join(parts, "")
	default:
		raw, _ := json.Marshal(v)
		return string(raw)
	}
}

// Chat creates a prediction and polls until it finishes.
// Replicate's predictions API has no native chat tool-calling
// format, so a request carrying Tools fails honestly with
// ErrToolsUnsupported instead of silently dropping the tools.
func (c *Client) Chat(ctx context.Context, req providers.ChatRequest) (providers.ChatResponse, error) {
	if len(req.Tools) > 0 {
		return providers.ChatResponse{}, providers.ErrToolsUnsupported
	}
	owner, name, err := splitModel(req.Model)
	if err != nil {
		return providers.ChatResponse{}, err
	}
	headers, err := c.authHeaders()
	if err != nil {
		return providers.ChatResponse{}, err
	}
	prompt, system := buildPrompt(req.Messages)
	input := map[string]any{"prompt": prompt}
	if system != "" {
		input["system_prompt"] = system
	}
	// Prefer: wait asks the API to hold the create call up to 60s
	// before returning a still-running prediction; the poll below
	// covers the rest.
	headers["Prefer"] = "wait=60"
	resp, err := c.http.PostJSON(ctx, c.baseURL+"/models/"+owner+"/"+name+"/predictions", headers, map[string]any{"input": input})
	if err != nil {
		return providers.ChatResponse{}, err
	}
	var pred prediction
	if err := httpx.DecodeJSON(resp, &pred); err != nil {
		return providers.ChatResponse{}, err
	}
	final, err := c.poll(ctx, pred)
	if err != nil {
		return providers.ChatResponse{}, err
	}
	return providers.ChatResponse{
		Model:    req.Model,
		Content:  joinOutput(final.Output),
		Provider: "replicate",
	}, nil
}

// poll waits for a prediction to finish, then returns it.
func (c *Client) poll(ctx context.Context, pred prediction) (prediction, error) {
	if pred.Status == "succeeded" {
		return pred, nil
	}
	if pred.Status == "failed" || pred.Status == "canceled" {
		return pred, fmt.Errorf("replicate: prediction %s: %v", pred.Status, pred.Error)
	}
	if pred.ID == "" {
		return pred, fmt.Errorf("replicate: prediction has no id")
	}
	headers, err := c.authHeaders()
	if err != nil {
		return pred, err
	}
	deadline := time.Now().Add(c.pollTimeout)
	for {
		if time.Now().After(deadline) {
			return pred, fmt.Errorf("replicate: prediction %s did not finish in %s", pred.ID, c.pollTimeout)
		}
		select {
		case <-ctx.Done():
			return pred, ctx.Err()
		case <-time.After(c.pollInterval):
		}
		resp, err := c.http.Get(ctx, c.baseURL+"/predictions/"+pred.ID, headers)
		if err != nil {
			return pred, err
		}
		var cur prediction
		if err := httpx.DecodeJSON(resp, &cur); err != nil {
			return pred, err
		}
		pred = cur
		switch pred.Status {
		case "succeeded":
			return pred, nil
		case "failed", "canceled":
			return pred, fmt.Errorf("replicate: prediction %s: %v", pred.Status, pred.Error)
		}
	}
}

// ChatStream runs Chat and emits the whole answer as one chunk:
// Replicate predictions are async (poll), not SSE, so there is no
// true stream to forward.
func (c *Client) ChatStream(ctx context.Context, req providers.ChatRequest, fn func(providers.StreamChunk) error) error {
	resp, err := c.Chat(ctx, req)
	if err != nil {
		return err
	}
	if err := fn(providers.StreamChunk{Content: resp.Content, Model: resp.Model}); err != nil {
		return err
	}
	return fn(providers.StreamChunk{Done: true, Model: resp.Model})
}

// DiscoverModels returns the static list: Replicate has no model
// list endpoint (GET /v1/models is not a Replicate API).
func (c *Client) DiscoverModels(ctx context.Context) ([]providers.ModelInfo, error) {
	if len(c.models) == 0 {
		return nil, fmt.Errorf("replicate: no static model list configured")
	}
	return append([]providers.ModelInfo(nil), c.models...), nil
}

// Test fetches the first static model's page: a cheap authenticated
// call (GET /v1/models/{owner}/{name}).
func (c *Client) Test(ctx context.Context) error {
	if len(c.models) == 0 {
		return fmt.Errorf("replicate: no static model list configured")
	}
	owner, name, err := splitModel(c.models[0].ID)
	if err != nil {
		return err
	}
	headers, err := c.authHeaders()
	if err != nil {
		return err
	}
	resp, err := c.http.Get(ctx, c.baseURL+"/models/"+owner+"/"+name, headers)
	if err != nil {
		return err
	}
	_ = resp.Body.Close()
	return nil
}

// Compile-time check: Client implements providers.ChatBackend.
var _ providers.ChatBackend = (*Client)(nil)
