// Package stability speaks the Stability AI image-generation API
// (https://api.stability.ai/v1): text-to-image with a named engine.
// It is media-only: Chat refuses and points at the image endpoint.
package stability

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/21xthSerenade/meguri/internal/providers"
	"github.com/21xthSerenade/meguri/internal/providers/httpx"
)

// BaseURL is the Stability AI API root.
const BaseURL = "https://api.stability.ai"

// DefaultEngine is the engine used when the request names none.
const DefaultEngine = "stable-diffusion-xl-1024-v1-0"

// Config builds a Stability client.
type Config struct {
	APIKey string
	Models []providers.ModelInfo
	// BaseURL overrides BaseURL (tests point it at a fake server).
	BaseURL string
	// HTTP overrides the HTTP client (tests inject httptest clients).
	HTTP *http.Client
}

// Client is the Stability image backend. It implements
// providers.ChatBackend (refusing chat) and providers.ImageBackend.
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

const mediaOnly = "Stability AI is image generation only: use POST /v1/images/generations, not chat"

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
		return nil, &providers.StatusError{StatusCode: 401, Body: "no Stability API key configured"}
	}
	return map[string]string{"Authorization": "Bearer " + c.apiKey}, nil
}

type textToImageBody struct {
	TextPrompts []struct {
		Text   string  `json:"text"`
		Weight float64 `json:"weight"`
	} `json:"text_prompts"`
	CfgScale float64 `json:"cfg_scale"`
	Height   int     `json:"height"`
	Width    int     `json:"width"`
	Samples  int     `json:"samples"`
	Steps    int     `json:"steps"`
}

type textToImageResponse struct {
	Artifacts []struct {
		Base64       string `json:"base64"`
		FinishReason string `json:"finishReason"`
		Seed         uint64 `json:"seed"`
	} `json:"artifacts"`
}

// parseSize splits "1024x1024" into width/height; "" means the SDXL
// default 1024x1024.
func parseSize(size string) (width, height int, err error) {
	width, height = 1024, 1024
	size = strings.TrimSpace(size)
	if size == "" {
		return width, height, nil
	}
	parts := strings.SplitN(size, "x", 2)
	if len(parts) != 2 {
		return 0, 0, fmt.Errorf("stability: bad size %q, want WIDTHxHEIGHT", size)
	}
	w, err := strconv.Atoi(parts[0])
	if err != nil {
		return 0, 0, fmt.Errorf("stability: bad size %q: %w", size, err)
	}
	h, err := strconv.Atoi(parts[1])
	if err != nil {
		return 0, 0, fmt.Errorf("stability: bad size %q: %w", size, err)
	}
	return w, h, nil
}

// GenerateImage calls text-to-image for one engine.
func (c *Client) GenerateImage(ctx context.Context, req providers.ImageRequest) (providers.ImageResponse, error) {
	if strings.TrimSpace(req.Prompt) == "" {
		return providers.ImageResponse{}, fmt.Errorf("stability: prompt is required")
	}
	engine := strings.TrimSpace(req.Model)
	if engine == "" {
		engine = DefaultEngine
	}
	width, height, err := parseSize(req.Size)
	if err != nil {
		return providers.ImageResponse{}, err
	}
	n := req.N
	if n <= 0 {
		n = 1
	}
	headers, err := c.authHeaders()
	if err != nil {
		return providers.ImageResponse{}, err
	}
	body := textToImageBody{CfgScale: 7, Height: height, Width: width, Samples: n, Steps: 30}
	body.TextPrompts = append(body.TextPrompts, struct {
		Text   string  `json:"text"`
		Weight float64 `json:"weight"`
	}{Text: req.Prompt, Weight: 1})
	resp, err := c.http.PostJSON(ctx, c.baseURL+"/v1/generation/"+engine+"/text-to-image", headers, body)
	if err != nil {
		return providers.ImageResponse{}, err
	}
	var out textToImageResponse
	if err := httpx.DecodeJSON(resp, &out); err != nil {
		return providers.ImageResponse{}, err
	}
	var images []providers.ImageData
	for _, a := range out.Artifacts {
		if a.FinishReason != "" && a.FinishReason != "SUCCESS" {
			continue
		}
		if a.Base64 == "" {
			continue
		}
		images = append(images, providers.ImageData{B64: a.Base64})
	}
	if len(images) == 0 {
		return providers.ImageResponse{}, fmt.Errorf("stability: no image returned")
	}
	return providers.ImageResponse{Images: images}, nil
}

type enginesResponse struct {
	Engines []struct {
		ID   string `json:"id"`
		Name string `json:"name"`
		Type string `json:"type"`
	} `json:"engines"`
}

// DiscoverModels lists the engines (GET /v1/engines/list).
func (c *Client) DiscoverModels(ctx context.Context) ([]providers.ModelInfo, error) {
	headers, err := c.authHeaders()
	if err != nil {
		return nil, err
	}
	resp, err := c.http.Get(ctx, c.baseURL+"/v1/engines/list", headers)
	if err != nil {
		return nil, err
	}
	var out enginesResponse
	if err := httpx.DecodeJSON(resp, &out); err != nil {
		return nil, err
	}
	var models []providers.ModelInfo
	for _, e := range out.Engines {
		id := strings.TrimSpace(e.ID)
		if id == "" || e.Type != "PICTURE" {
			continue
		}
		models = append(models, providers.ModelInfo{
			ID: id, DisplayName: e.Name,
			Capabilities: []providers.Capability{providers.CapImage},
		})
	}
	if len(models) == 0 {
		return nil, fmt.Errorf("stability: no image engines returned")
	}
	return models, nil
}

// Test lists engines: a cheap authenticated call.
func (c *Client) Test(ctx context.Context) error {
	_, err := c.DiscoverModels(ctx)
	return err
}

// Compile-time checks: Client implements ChatBackend + ImageBackend.
var (
	_ providers.ChatBackend  = (*Client)(nil)
	_ providers.ImageBackend = (*Client)(nil)
)
