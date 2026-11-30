package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
)

// anthropicVersion is the API version header Anthropic requires.
const anthropicVersion = "2023-06-01"

// anthropicProvider speaks Anthropic's Messages API and translates it to and
// from Meguri's provider-neutral format. Unlike OpenAI, Groq and Gemini,
// Anthropic does not offer an OpenAI-compatible endpoint, so this file owns
// the whole translation.
type anthropicProvider struct {
	name    string
	baseURL string
	mu      sync.RWMutex
	models  []string
	keys    keyRing
	client  *http.Client
}

// NewAnthropic builds the Anthropic provider. An empty baseURL falls back
// to the public Anthropic API root.
func NewAnthropic(name, baseURL string, keys, models []string) *anthropicProvider {
	if strings.TrimSpace(baseURL) == "" {
		baseURL = "https://api.anthropic.com"
	}
	return &anthropicProvider{
		name:    name,
		baseURL: strings.TrimSuffix(baseURL, "/"),
		models:  append([]string(nil), models...),
		keys:    newKeyRing(keys),
		client:  DefaultClient(),
	}
}

func (p *anthropicProvider) Name() string { return p.name }

// Models lists the model IDs this provider currently serves. The list is
// replaced whenever discovery runs, so it is read under a lock.
func (p *anthropicProvider) Models() []string {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return append([]string(nil), p.models...)
}

// SetModels replaces the model list, e.g. with freshly discovered models.
func (p *anthropicProvider) SetModels(models []string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.models = append([]string(nil), models...)
}

// DiscoverModels asks Anthropic for its current model list
// (GET {baseURL}/v1/models) and returns the chat models it serves. It does
// not change the provider's list — the caller decides what to do with it.
func (p *anthropicProvider) DiscoverModels(ctx context.Context) ([]string, error) {
	return fetchModelList(ctx, p.client, p.baseURL+"/v1/models", p.headers(p.keys.next()))
}

// anthropicMessage is one turn in Anthropic's wire format.
type anthropicMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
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

// splitSystem pulls "system" messages out of the conversation: Anthropic
// wants them as a top-level field, not as a message role.
func splitSystem(msgs []Message) (system string, rest []anthropicMessage) {
	var sys []string
	for _, m := range msgs {
		if m.Role == "system" {
			sys = append(sys, m.Content)
			continue
		}
		rest = append(rest, anthropicMessage{Role: m.Role, Content: m.Content})
	}
	return strings.Join(sys, "\n"), rest
}

func (p *anthropicProvider) body(req ChatRequest) anthropicRequest {
	maxTokens := 1024
	if req.MaxTokens != nil {
		maxTokens = *req.MaxTokens
	}
	system, rest := splitSystem(req.Messages)
	return anthropicRequest{
		Model:       req.Model,
		MaxTokens:   maxTokens,
		Messages:    rest,
		System:      system,
		Temperature: req.Temperature,
		Stream:      req.Stream,
	}
}

func (p *anthropicProvider) headers(key string) map[string]string {
	return map[string]string{
		"x-api-key":         key,
		"anthropic-version": anthropicVersion,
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
func (p *anthropicProvider) Chat(ctx context.Context, req ChatRequest) (ChatResponse, error) {
	body := p.body(req)
	body.Stream = false
	resp, err := postJSON(ctx, p.client, p.baseURL+"/v1/messages", p.headers(p.keys.next()), body)
	if err != nil {
		return ChatResponse{}, err
	}
	defer resp.Body.Close()
	var out anthropicResponse
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return ChatResponse{}, fmt.Errorf("decode response: %w", err)
	}
	var text strings.Builder
	for _, block := range out.Content {
		if block.Type == "text" {
			text.WriteString(block.Text)
		}
	}
	return ChatResponse{
		Model:   out.Model,
		Content: text.String(),
		Usage: Usage{
			PromptTokens:     out.Usage.InputTokens,
			CompletionTokens: out.Usage.OutputTokens,
			TotalTokens:      out.Usage.InputTokens + out.Usage.OutputTokens,
		},
		Provider: p.name,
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

// ChatStream performs a streaming chat completion, calling fn per chunk.
func (p *anthropicProvider) ChatStream(ctx context.Context, req ChatRequest, fn func(StreamChunk) error) error {
	body := p.body(req)
	body.Stream = true
	resp, err := postJSON(ctx, p.client, p.baseURL+"/v1/messages", p.headers(p.keys.next()), body)
	if err != nil {
		return err
	}
	return readSSE(resp, func(data []byte) error {
		var ev anthropicStreamEvent
		if err := json.Unmarshal(data, &ev); err != nil {
			return fmt.Errorf("decode stream event: %w", err)
		}
		switch ev.Type {
		case "content_block_delta":
			if ev.Delta.Type == "text_delta" && ev.Delta.Text != "" {
				return fn(StreamChunk{Content: ev.Delta.Text})
			}
		case "message_delta":
			if ev.Usage != nil {
				return fn(StreamChunk{Usage: &Usage{
					PromptTokens:     ev.Usage.InputTokens,
					CompletionTokens: ev.Usage.OutputTokens,
					TotalTokens:      ev.Usage.InputTokens + ev.Usage.OutputTokens,
				}})
			}
		case "message_stop":
			return fn(StreamChunk{Done: true})
		}
		return nil
	})
}
