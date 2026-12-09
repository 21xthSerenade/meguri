// Package runway speaks the Runway video-generation API
// (https://api.runwayml.com/v1): start a task (text_to_video, or
// image_to_video when a first frame is supplied), then poll
// GET /v1/tasks/{id} until it succeeds. It is media-only: Chat
// refuses and points at the video endpoint. The API requires the
// X-Runway-Version header on every call.
package runway

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"github.com/21xthSerenade/meguri/internal/providers"
	"github.com/21xthSerenade/meguri/internal/providers/httpx"
)

// BaseURL is the Runway API root.
const BaseURL = "https://api.runwayml.com"

// APIVersion is the Runway API version header value.
const APIVersion = "2024-11-06"

// DefaultModel is the model used when the request names none.
const DefaultModel = "gen4_turbo"

// Config builds a Runway client.
type Config struct {
	APIKey string
	Models []providers.ModelInfo
	// BaseURL overrides BaseURL (tests point it at a fake server).
	BaseURL string
	// HTTP overrides the HTTP client (tests inject httptest clients).
	HTTP *http.Client
}

// Client is the Runway video backend. It implements
// providers.ChatBackend (refusing chat) and providers.VideoBackend.
type Client struct {
	baseURL string
	apiKey  string
	models  []providers.ModelInfo
	http    *httpx.Client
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
	return &Client{
		baseURL: base,
		apiKey:  strings.TrimSpace(cfg.APIKey),
		models:  append([]providers.ModelInfo(nil), cfg.Models...),
		http:    &httpx.Client{HTTP: h, Retries: httpx.MaxRetries},
	}
}

// HasCredential reports whether an API key is configured.
func (c *Client) HasCredential() bool { return c.apiKey != "" }

const mediaOnly = "Runway is video generation only: use POST /v1/videos, not chat"

// Chat refuses: this provider has no chat.
func (c *Client) Chat(ctx context.Context, req providers.ChatRequest) (providers.ChatResponse, error) {
	return providers.ChatResponse{}, fmt.Errorf("%s", mediaOnly)
}

// ChatStream refuses: this provider has no chat.
func (c *Client) ChatStream(ctx context.Context, req providers.ChatRequest, fn func(providers.StreamChunk) error) error {
	return fmt.Errorf("%s", mediaOnly)
}

func (c *Client) authHeaders() (map[string]string, error) {
	if c.apiKey == "" {
		return nil, &providers.StatusError{StatusCode: 401, Body: "no Runway API key configured"}
	}
	return map[string]string{
		"Authorization":    "Bearer " + c.apiKey,
		"X-Runway-Version": APIVersion,
	}, nil
}

type taskResponse struct {
	ID      string   `json:"id"`
	Status  string   `json:"status"`
	Output  []string `json:"output"`
	Failure string   `json:"failure"`
}

// GenerateVideo starts a video task: image_to_video when a first
// frame is supplied, text_to_video otherwise.
func (c *Client) GenerateVideo(ctx context.Context, req providers.VideoRequest) (providers.VideoResponse, error) {
	if strings.TrimSpace(req.Prompt) == "" {
		return providers.VideoResponse{}, fmt.Errorf("runway: prompt is required")
	}
	model := strings.TrimSpace(req.Model)
	if model == "" {
		model = DefaultModel
	}
	duration := req.Duration
	if duration <= 0 {
		duration = 5
	}
	headers, err := c.authHeaders()
	if err != nil {
		return providers.VideoResponse{}, err
	}
	var path string
	var body map[string]any
	if strings.TrimSpace(req.ImageB64) != "" {
		path = "/v1/image_to_video"
		body = map[string]any{
			"model":       model,
			"promptText":  req.Prompt,
			"promptImage": "data:image/png;base64," + strings.TrimSpace(req.ImageB64),
			"duration":    duration,
			"ratio":       "1280:720",
		}
	} else {
		path = "/v1/text_to_video"
		body = map[string]any{
			"model":      model,
			"promptText": req.Prompt,
			"duration":   duration,
			"ratio":      "1280:720",
		}
	}
	resp, err := c.http.PostJSON(ctx, c.baseURL+path, headers, body)
	if err != nil {
		return providers.VideoResponse{}, err
	}
	var out taskResponse
	if err := httpx.DecodeJSON(resp, &out); err != nil {
		return providers.VideoResponse{}, err
	}
	if out.ID == "" {
		return providers.VideoResponse{}, fmt.Errorf("runway: no task id returned")
	}
	return providers.VideoResponse{TaskID: out.ID, Status: mapStatus(out.Status)}, nil
}

// VideoStatus polls one task.
func (c *Client) VideoStatus(ctx context.Context, taskID string) (providers.VideoResponse, error) {
	if strings.TrimSpace(taskID) == "" {
		return providers.VideoResponse{}, fmt.Errorf("runway: task id is required")
	}
	headers, err := c.authHeaders()
	if err != nil {
		return providers.VideoResponse{}, err
	}
	resp, err := c.http.Get(ctx, c.baseURL+"/v1/tasks/"+strings.TrimSpace(taskID), headers)
	if err != nil {
		return providers.VideoResponse{}, err
	}
	var out taskResponse
	if err := httpx.DecodeJSON(resp, &out); err != nil {
		return providers.VideoResponse{}, err
	}
	res := providers.VideoResponse{TaskID: out.ID, Status: mapStatus(out.Status)}
	if res.Status == "succeeded" && len(out.Output) > 0 {
		res.VideoURL = out.Output[0]
	}
	if res.Status == "failed" && out.Failure != "" {
		return res, fmt.Errorf("runway: task failed: %s", out.Failure)
	}
	return res, nil
}

// mapStatus normalizes Runway's task status words to Meguri's.
func mapStatus(s string) string {
	switch strings.ToUpper(strings.TrimSpace(s)) {
	case "SUCCEEDED":
		return "succeeded"
	case "FAILED":
		return "failed"
	case "CANCELLED":
		return "failed"
	case "PENDING":
		return "queued"
	case "RUNNING", "THROTTLED":
		return "processing"
	case "":
		return "processing"
	default:
		return strings.ToLower(s)
	}
}

// StaticModels is the fallback model list: Runway has no models list
// endpoint (GET /v1/models is a 404), so the list is static.
var StaticModels = []providers.ModelInfo{
	{ID: "gen4_turbo", DisplayName: "Gen-4 Turbo", Capabilities: []providers.Capability{providers.CapVideo}},
	{ID: "gen3a_turbo", DisplayName: "Gen-3 Alpha Turbo", Capabilities: []providers.Capability{providers.CapVideo}},
}

// DiscoverModels returns the static list (Runway has no list endpoint).
func (c *Client) DiscoverModels(ctx context.Context) ([]providers.ModelInfo, error) {
	if len(c.models) > 0 {
		return append([]providers.ModelInfo(nil), c.models...), nil
	}
	return append([]providers.ModelInfo(nil), StaticModels...), nil
}

// Test polls a task id that cannot exist: a valid key answers 404
// (the task is unknown), an invalid key answers 401. Either way the
// call proves whether the key is accepted.
func (c *Client) Test(ctx context.Context) error {
	_, err := c.VideoStatus(ctx, "meguri-test-probe")
	if err == nil {
		return nil
	}
	if providers.StatusCodeOf(err) == http.StatusNotFound {
		return nil
	}
	return err
}

// Compile-time checks: Client implements ChatBackend + VideoBackend.
var (
	_ providers.ChatBackend  = (*Client)(nil)
	_ providers.VideoBackend = (*Client)(nil)
)
