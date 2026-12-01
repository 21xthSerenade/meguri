package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
)

// openAICompatible is a Provider for any upstream that speaks the OpenAI
// chat-completions wire format (OpenAI itself, Groq, Gemini's OpenAI
// endpoint, ...). One struct, one translation — each compatible provider is
// just a different base URL and key set.
type openAICompatible struct {
	name    string
	baseURL string
	mu      sync.RWMutex
	models  []string
	keys    keyRing
	client  *http.Client
	// keyFn, when set, supplies the credential instead of the key ring
	// (used by OAuth providers, whose token refreshes). It may return an
	// error when no usable credential exists.
	keyFn func(context.Context) (string, error)
	// disabled is the set of model ids the user turned off.
	disabled map[string]bool
	// lastDiscErr is the last model-discovery failure (nil after a
	// success), so the dashboard can say why this provider has no
	// models instead of showing an empty list.
	lastDiscErr error
}

// NewOpenAICompatible builds a provider for an OpenAI-compatible upstream.
// baseURL is the API root, e.g. "https://api.openai.com/v1".
func NewOpenAICompatible(name, baseURL string, keys, models []string) *openAICompatible {
	return &openAICompatible{
		name:    name,
		baseURL: strings.TrimSuffix(baseURL, "/"),
		models:  append([]string(nil), models...),
		keys:    newKeyRing(keys),
		client:  DefaultClient(),
	}
}

// NewOpenAI builds the OpenAI provider. An empty baseURL falls back to the
// public OpenAI API root.
func NewOpenAI(name, baseURL string, keys, models []string) *openAICompatible {
	if strings.TrimSpace(baseURL) == "" {
		baseURL = "https://api.openai.com/v1"
	}
	return NewOpenAICompatible(name, baseURL, keys, models)
}

func (p *openAICompatible) Name() string { return p.name }

// Models lists the model IDs this provider currently serves. The list is
// replaced whenever discovery runs, so it is read under a lock. Models
// the user disabled (via OAuth connections) are left out.
func (p *openAICompatible) Models() []string {
	p.mu.RLock()
	defer p.mu.RUnlock()
	if len(p.disabled) == 0 {
		return append([]string(nil), p.models...)
	}
	out := make([]string, 0, len(p.models))
	for _, m := range p.models {
		if !p.disabled[m] {
			out = append(out, m)
		}
	}
	return out
}

// SetDisabled records which models the user turned off; Models leaves
// them out until the list is replaced.
func (p *openAICompatible) SetDisabled(models []string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.disabled = make(map[string]bool, len(models))
	for _, m := range models {
		p.disabled[m] = true
	}
}

// SetModels replaces the model list, e.g. with freshly discovered models.
func (p *openAICompatible) SetModels(models []string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.models = append([]string(nil), models...)
}

// DiscoverModels asks the upstream for its current model list
// (GET {baseURL}/models) and returns the chat models it serves. It does
// not change the provider's list — the caller decides what to do with it.
// The outcome is remembered for LastDiscoveryError.
func (p *openAICompatible) DiscoverModels(ctx context.Context) ([]string, error) {
	key, err := p.nextKey(ctx)
	if err != nil {
		p.setDiscoveryError(err)
		return nil, err
	}
	models, err := fetchModelList(ctx, p.client, p.baseURL+"/models", p.headers(key))
	p.setDiscoveryError(err)
	return models, err
}

// setDiscoveryError remembers the last discovery outcome.
func (p *openAICompatible) setDiscoveryError(err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.lastDiscErr = err
}

// LastDiscoveryError returns the last model-discovery failure, or nil
// when the last fetch succeeded (or none ran yet).
func (p *openAICompatible) LastDiscoveryError() error {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.lastDiscErr
}

// nextKey returns the next API key in round-robin order, or the OAuth
// credential when keyFn is set.
func (p *openAICompatible) nextKey(ctx context.Context) (string, error) {
	if p.keyFn != nil {
		return p.keyFn(ctx)
	}
	return p.keys.next(), nil
}

// openAIChatBody is the wire format for POST /chat/completions.
type openAIChatBody struct {
	Model       string    `json:"model"`
	Messages    []Message `json:"messages"`
	Temperature *float64  `json:"temperature,omitempty"`
	MaxTokens   *int      `json:"max_tokens,omitempty"`
	Stream      bool      `json:"stream"`
}

// openAIChatResponse is the wire format of a non-streaming completion.
type openAIChatResponse struct {
	Model   string `json:"model"`
	Choices []struct {
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
	} `json:"choices"`
	Usage struct {
		PromptTokens     int `json:"prompt_tokens"`
		CompletionTokens int `json:"completion_tokens"`
		TotalTokens      int `json:"total_tokens"`
	} `json:"usage"`
}

// openAIStreamChunk is one SSE data payload of a streaming completion.
type openAIStreamChunk struct {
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

func (p *openAICompatible) body(req ChatRequest) openAIChatBody {
	return openAIChatBody{
		Model:       req.Model,
		Messages:    req.Messages,
		Temperature: req.Temperature,
		MaxTokens:   req.MaxTokens,
		Stream:      req.Stream,
	}
}

func (p *openAICompatible) headers(key string) map[string]string {
	return map[string]string{"Authorization": "Bearer " + key}
}

// Chat performs one non-streaming chat completion.
func (p *openAICompatible) Chat(ctx context.Context, req ChatRequest) (ChatResponse, error) {
	body := p.body(req)
	body.Stream = false
	key, err := p.nextKey(ctx)
	if err != nil {
		return ChatResponse{}, err
	}
	resp, err := postJSON(ctx, p.client, p.baseURL+"/chat/completions", p.headers(key), body)
	if err != nil {
		return ChatResponse{}, err
	}
	defer resp.Body.Close()
	var out openAIChatResponse
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return ChatResponse{}, fmt.Errorf("decode response: %w", err)
	}
	content := ""
	if len(out.Choices) > 0 {
		content = out.Choices[0].Message.Content
	}
	return ChatResponse{
		Model:   out.Model,
		Content: content,
		Usage: Usage{
			PromptTokens:     out.Usage.PromptTokens,
			CompletionTokens: out.Usage.CompletionTokens,
			TotalTokens:      out.Usage.TotalTokens,
		},
		Provider: p.name,
	}, nil
}

// ChatStream performs a streaming chat completion, calling fn per chunk.
func (p *openAICompatible) ChatStream(ctx context.Context, req ChatRequest, fn func(StreamChunk) error) error {
	body := p.body(req)
	body.Stream = true
	key, err := p.nextKey(ctx)
	if err != nil {
		return err
	}
	resp, err := postJSON(ctx, p.client, p.baseURL+"/chat/completions", p.headers(key), body)
	if err != nil {
		return err
	}
	return readSSE(resp, func(data []byte) error {
		var chunk openAIStreamChunk
		if err := json.Unmarshal(data, &chunk); err != nil {
			return fmt.Errorf("decode stream chunk: %w", err)
		}
		sc := StreamChunk{}
		if len(chunk.Choices) > 0 {
			sc.Content = chunk.Choices[0].Delta.Content
			if chunk.Choices[0].FinishReason != nil {
				sc.Done = true
			}
		}
		if chunk.Usage != nil {
			sc.Usage = &Usage{
				PromptTokens:     chunk.Usage.PromptTokens,
				CompletionTokens: chunk.Usage.CompletionTokens,
				TotalTokens:      chunk.Usage.TotalTokens,
			}
		}
		return fn(sc)
	})
}
