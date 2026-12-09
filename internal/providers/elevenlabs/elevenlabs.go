// Package elevenlabs speaks the ElevenLabs text-to-speech API
// (https://api.elevenlabs.io/v1): POST /v1/text-to-speech/{voice_id}
// returns audio bytes. It is media-only: Chat refuses and points at
// the audio endpoint. Note the models list is a bare JSON array, not
// the {"data": [...]} shape the shared OpenAI-compatible client
// parses — that is why this provider has its own client.
package elevenlabs

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/21xthSerenade/meguri/internal/providers"
	"github.com/21xthSerenade/meguri/internal/providers/httpx"
)

// BaseURL is the ElevenLabs API root.
const BaseURL = "https://api.elevenlabs.io"

// DefaultModel is the multilingual voice model used when the request
// names none.
const DefaultModel = "eleven_multilingual_v2"

// DefaultVoice is the public "Rachel" voice, used when the request
// names no voice.
const DefaultVoice = "21m00Tcm4TlvDq8ikWAM"

// Config builds an ElevenLabs client.
type Config struct {
	APIKey string
	Models []providers.ModelInfo
	// BaseURL overrides BaseURL (tests point it at a fake server).
	BaseURL string
	// HTTP overrides the HTTP client (tests inject httptest clients).
	HTTP *http.Client
}

// Client is the ElevenLabs speech backend. It implements
// providers.ChatBackend (refusing chat) and providers.SpeechBackend.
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

const mediaOnly = "ElevenLabs is text-to-speech only: use POST /v1/audio/speech, not chat"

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
		return nil, &providers.StatusError{StatusCode: 401, Body: "no ElevenLabs API key configured"}
	}
	return map[string]string{"xi-api-key": c.apiKey}, nil
}

type ttsBody struct {
	Text    string `json:"text"`
	ModelID string `json:"model_id"`
}

// TextToSpeech synthesizes speech and returns the audio bytes.
func (c *Client) TextToSpeech(ctx context.Context, req providers.SpeechRequest) (providers.SpeechResponse, error) {
	if strings.TrimSpace(req.Input) == "" {
		return providers.SpeechResponse{}, fmt.Errorf("elevenlabs: input text is required")
	}
	model := strings.TrimSpace(req.Model)
	if model == "" {
		model = DefaultModel
	}
	voice := strings.TrimSpace(req.Voice)
	if voice == "" {
		voice = DefaultVoice
	}
	format := strings.ToLower(strings.TrimSpace(req.Format))
	if format == "" {
		format = "mp3"
	}
	headers, err := c.authHeaders()
	if err != nil {
		return providers.SpeechResponse{}, err
	}
	url := c.baseURL + "/v1/text-to-speech/" + voice + "?output_format=" + format + "_44100_128"
	resp, err := c.http.PostJSON(ctx, url, headers, ttsBody{Text: req.Input, ModelID: model})
	if err != nil {
		return providers.SpeechResponse{}, err
	}
	defer resp.Body.Close()
	audio, err := io.ReadAll(io.LimitReader(resp.Body, 64*1024*1024))
	if err != nil {
		return providers.SpeechResponse{}, fmt.Errorf("elevenlabs: read audio: %w", err)
	}
	if len(audio) == 0 {
		return providers.SpeechResponse{}, fmt.Errorf("elevenlabs: no audio returned")
	}
	ct := resp.Header.Get("Content-Type")
	if ct == "" {
		ct = "audio/mpeg"
	}
	return providers.SpeechResponse{Audio: audio, ContentType: ct}, nil
}

type modelRow struct {
	ModelID string `json:"model_id"`
	Name    string `json:"name"`
}

// DiscoverModels parses the bare-array /v1/models list.
func (c *Client) DiscoverModels(ctx context.Context) ([]providers.ModelInfo, error) {
	headers, err := c.authHeaders()
	if err != nil {
		return nil, err
	}
	resp, err := c.http.Get(ctx, c.baseURL+"/v1/models", headers)
	if err != nil {
		return nil, err
	}
	var rows []modelRow
	if err := httpx.DecodeJSON(resp, &rows); err != nil {
		return nil, err
	}
	var models []providers.ModelInfo
	for _, row := range rows {
		id := strings.TrimSpace(row.ModelID)
		if id == "" {
			continue
		}
		models = append(models, providers.ModelInfo{
			ID: id, DisplayName: row.Name,
			Capabilities: []providers.Capability{providers.CapAudio},
		})
	}
	if len(models) == 0 {
		return nil, fmt.Errorf("elevenlabs: no models returned")
	}
	return models, nil
}

// Test lists models: a cheap authenticated call.
func (c *Client) Test(ctx context.Context) error {
	_, err := c.DiscoverModels(ctx)
	return err
}

// Compile-time checks: Client implements ChatBackend + SpeechBackend.
var (
	_ providers.ChatBackend   = (*Client)(nil)
	_ providers.SpeechBackend = (*Client)(nil)
)
