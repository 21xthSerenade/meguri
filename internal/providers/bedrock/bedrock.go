// Package bedrock speaks the AWS Bedrock Converse API with SigV4
// signing (stdlib only, see sigv4.go). The account supplies the AWS
// access key as the API key, the secret access key and region as
// custom headers (x-aws-secret-access-key, x-aws-region; session token
// via x-aws-session-token when one is in play), and the model id is a
// Bedrock model id such as anthropic.claude-sonnet-4-5-20250929-v1:0.
package bedrock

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

// Header names the catalog passes through from the provider row's
// custom headers (Settings > provider detail > Advanced).
const (
	HeaderSecret       = "x-aws-secret-access-key"
	HeaderRegion       = "x-aws-region"
	HeaderSessionToken = "x-aws-session-token"
)

// DefaultRegion is used when no region is configured anywhere.
const DefaultRegion = "us-east-1"

// Config builds a Bedrock client.
type Config struct {
	// BaseURL is the bedrock-runtime root, e.g.
	// https://bedrock-runtime.us-east-1.amazonaws.com. Empty means
	// the default for Region.
	BaseURL string
	// AccessKey is the AWS access key id (the account API key).
	AccessKey string
	// Secret is the AWS secret access key.
	Secret string
	// Region overrides the region (default us-east-1).
	Region string
	// SessionToken is an optional AWS session token.
	SessionToken string
	Models       []providers.ModelInfo
	// HTTP overrides the HTTP client (tests inject httptest clients).
	HTTP *http.Client
}

// Client is the Bedrock Converse backend. It implements
// providers.ChatBackend.
type Client struct {
	runtimeURL   string
	manageURL    string
	accessKey    string
	secret       string
	region       string
	sessionToken string
	models       []providers.ModelInfo
	http         *httpx.Client
	now          func() time.Time // tests pin the clock for SigV4
}

// New builds a Client.
func New(cfg Config) *Client {
	h := cfg.HTTP
	if h == nil {
		h = httpx.DefaultClient()
	}
	region := strings.TrimSpace(cfg.Region)
	if region == "" {
		region = DefaultRegion
	}
	runtime := strings.TrimSuffix(strings.TrimSpace(cfg.BaseURL), "/")
	if runtime == "" {
		runtime = "https://bedrock-runtime." + region + ".amazonaws.com"
	}
	manage := "https://bedrock." + region + ".amazonaws.com"
	if strings.Contains(runtime, "bedrock-runtime.") {
		manage = strings.Replace(runtime, "bedrock-runtime.", "bedrock.", 1)
	} else if strings.TrimSpace(cfg.BaseURL) != "" {
		// A custom (non-AWS) root — a test server, a proxy — serves
		// both the runtime and the management paths.
		manage = runtime
	}
	return &Client{
		runtimeURL:   runtime,
		manageURL:    manage,
		accessKey:    strings.TrimSpace(cfg.AccessKey),
		secret:       strings.TrimSpace(cfg.Secret),
		region:       region,
		sessionToken: strings.TrimSpace(cfg.SessionToken),
		models:       append([]providers.ModelInfo(nil), cfg.Models...),
		http:         &httpx.Client{HTTP: h, Retries: httpx.MaxRetries},
		now:          time.Now,
	}
}

// HasCredential reports whether access key + secret are configured.
func (c *Client) HasCredential() bool { return c.accessKey != "" && c.secret != "" }

// signedHeaders builds the SigV4 headers for a request body and
// returns them (Authorization, X-Amz-Date, X-Amz-Content-Sha256, plus
// X-Amz-Security-Token when a session token is set).
func (c *Client) signedHeaders(ctx context.Context, method, rawURL string, body []byte, service string) (map[string]string, error) {
	if c.accessKey == "" || c.secret == "" {
		return nil, &providers.StatusError{StatusCode: 401, Body: "no AWS access key / secret configured"}
	}
	now := c.now()
	payloadHash := sha256Hex(body)
	amzDate := now.UTC().Format("20060102T150405Z")
	host := hostOf(rawURL)
	headers := map[string]string{
		"host":                 host,
		"x-amz-content-sha256": payloadHash,
		"x-amz-date":           amzDate,
	}
	if c.sessionToken != "" {
		headers["x-amz-security-token"] = c.sessionToken
	}
	auth, err := sign(method, rawURL, headers, payloadHash, c.accessKey, c.secret, c.region, service, now)
	if err != nil {
		return nil, err
	}
	out := map[string]string{
		"Authorization":        auth,
		"X-Amz-Date":           amzDate,
		"X-Amz-Content-Sha256": payloadHash,
		"Content-Type":         "application/json",
	}
	if c.sessionToken != "" {
		out["X-Amz-Security-Token"] = c.sessionToken
	}
	return out, nil
}

func hostOf(rawURL string) string {
	u := rawURL
	if i := strings.Index(u, "://"); i >= 0 {
		u = u[i+3:]
	}
	if i := strings.IndexAny(u, "/?"); i >= 0 {
		u = u[:i]
	}
	return u
}

type converseMessage struct {
	Role    string `json:"role"`
	Content []struct {
		Text string `json:"text"`
	} `json:"content"`
}

type converseBody struct {
	Messages []converseMessage `json:"messages"`
	System   []struct {
		Text string `json:"text"`
	} `json:"system,omitempty"`
	InferenceConfig *struct {
		MaxTokens   *int     `json:"maxTokens,omitempty"`
		Temperature *float64 `json:"temperature,omitempty"`
	} `json:"inferenceConfig,omitempty"`
}

type converseResponse struct {
	Output struct {
		Message struct {
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
		} `json:"message"`
	} `json:"output"`
	Usage struct {
		InputTokens  int `json:"inputTokens"`
		OutputTokens int `json:"outputTokens"`
		TotalTokens  int `json:"totalTokens"`
	} `json:"usage"`
}

func toConverseMessages(in []providers.Message) (msgs []converseMessage, system []struct {
	Text string `json:"text"`
}) {
	for _, m := range in {
		switch m.Role {
		case "system":
			system = append(system, struct {
				Text string `json:"text"`
			}{Text: m.Content})
		case "assistant":
			msgs = append(msgs, converseMessage{Role: "assistant", Content: []struct {
				Text string `json:"text"`
			}{{Text: m.Content}}})
		default:
			msgs = append(msgs, converseMessage{Role: "user", Content: []struct {
				Text string `json:"text"`
			}{{Text: m.Content}}})
		}
	}
	return msgs, system
}

// Chat performs one non-streaming Converse call. Bedrock's Converse
// API does have a toolConfig, but this client does not wire it, so
// a request carrying Tools fails honestly with
// ErrToolsUnsupported instead of silently dropping the tools.
func (c *Client) Chat(ctx context.Context, req providers.ChatRequest) (providers.ChatResponse, error) {
	if len(req.Tools) > 0 {
		return providers.ChatResponse{}, providers.ErrToolsUnsupported
	}
	if strings.TrimSpace(req.Model) == "" {
		return providers.ChatResponse{}, fmt.Errorf("bedrock: a model id is required (e.g. anthropic.claude-sonnet-4-5-20250929-v1:0)")
	}
	msgs, system := toConverseMessages(req.Messages)
	body := converseBody{Messages: msgs, System: system}
	if req.MaxTokens != nil || req.Temperature != nil {
		body.InferenceConfig = &struct {
			MaxTokens   *int     `json:"maxTokens,omitempty"`
			Temperature *float64 `json:"temperature,omitempty"`
		}{MaxTokens: req.MaxTokens, Temperature: req.Temperature}
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return providers.ChatResponse{}, fmt.Errorf("bedrock: encode request: %w", err)
	}
	url := c.runtimeURL + "/model/" + escapeModelID(req.Model) + "/converse"
	headers, err := c.signedHeaders(ctx, http.MethodPost, url, raw, "bedrock-runtime")
	if err != nil {
		return providers.ChatResponse{}, err
	}
	resp, err := c.http.Do(ctx, http.MethodPost, url, headers, raw)
	if err != nil {
		return providers.ChatResponse{}, err
	}
	var out converseResponse
	if err := httpx.DecodeJSON(resp, &out); err != nil {
		return providers.ChatResponse{}, err
	}
	var content strings.Builder
	for _, part := range out.Output.Message.Content {
		content.WriteString(part.Text)
	}
	return providers.ChatResponse{
		Model:    req.Model,
		Content:  content.String(),
		Provider: "bedrock",
		Usage: providers.Usage{
			PromptTokens:     out.Usage.InputTokens,
			CompletionTokens: out.Usage.OutputTokens,
			TotalTokens:      out.Usage.TotalTokens,
		},
	}, nil
}

// ChatStream runs Chat and emits the whole answer as one chunk: the
// Converse streaming API (event-stream) is not implemented, and
// pretending otherwise would be dishonest.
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

type foundationModelsResponse struct {
	ModelSummaries []struct {
		ModelID   string `json:"modelId"`
		ModelName string `json:"modelName"`
	} `json:"modelSummaries"`
}

// DiscoverModels lists foundation models (GET {manage}/foundation-models).
func (c *Client) DiscoverModels(ctx context.Context) ([]providers.ModelInfo, error) {
	url := c.manageURL + "/foundation-models"
	headers, err := c.signedHeaders(ctx, http.MethodGet, url, nil, "bedrock")
	if err != nil {
		return nil, err
	}
	resp, err := c.http.Get(ctx, url, headers)
	if err != nil {
		return nil, err
	}
	var out foundationModelsResponse
	if err := httpx.DecodeJSON(resp, &out); err != nil {
		return nil, err
	}
	known := make(map[string]providers.ModelInfo, len(c.models))
	for _, m := range c.models {
		known[m.ID] = m
	}
	var models []providers.ModelInfo
	for _, s := range out.ModelSummaries {
		id := strings.TrimSpace(s.ModelID)
		if id == "" || strings.Contains(strings.ToLower(id), "embed") {
			continue
		}
		if prev, ok := known[id]; ok {
			models = append(models, prev)
			continue
		}
		models = append(models, providers.ModelInfo{ID: id, Capabilities: []providers.Capability{providers.CapChat}})
	}
	if len(models) == 0 {
		return nil, fmt.Errorf("bedrock: no foundation models returned")
	}
	return models, nil
}

// Test lists foundation models: a cheap authenticated, signed call.
func (c *Client) Test(ctx context.Context) error {
	_, err := c.DiscoverModels(ctx)
	return err
}

// escapeModelID escapes a Bedrock model id for one URL path segment.
// Colons and dots stay readable; nothing else in a model id needs
// escaping for the Converse path.
func escapeModelID(id string) string {
	return strings.ReplaceAll(strings.TrimSpace(id), " ", "%20")
}

// Compile-time check: Client implements providers.ChatBackend.
var _ providers.ChatBackend = (*Client)(nil)
