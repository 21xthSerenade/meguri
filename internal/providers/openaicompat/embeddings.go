package openaicompat

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"

	"github.com/21xthSerenade/meguri/internal/providers"
	"github.com/21xthSerenade/meguri/internal/providers/httpx"
)

// Embed performs POST {base}/embeddings (OpenAI wire format).
// D4.1: /v1/embeddings was a 501 before this; any OpenAI-compatible
// provider account can now serve it.
func (c *Client) Embed(ctx context.Context, req providers.EmbeddingRequest) (providers.EmbeddingResponse, error) {
	inputs := req.Inputs
	if len(inputs) == 0 {
		inputs = []string{req.Input}
	}
	model := req.Model
	if model == "" {
		model = "text-embedding-3-small"
	}
	headers, err := c.authHeaders(ctx)
	if err != nil {
		return providers.EmbeddingResponse{}, err
	}
	body := map[string]any{"model": model, "input": inputs}
	resp, err := c.http.PostJSON(ctx, c.baseURL+"/embeddings", headers, body)
	if err != nil {
		c.setErr(err)
		return providers.EmbeddingResponse{}, err
	}
	var out struct {
		Model string `json:"model"`
		Data  []struct {
			Embedding []float64 `json:"embedding"`
			Index     int       `json:"index"`
		} `json:"data"`
		Usage struct {
			PromptTokens int `json:"prompt_tokens"`
			TotalTokens  int `json:"total_tokens"`
		} `json:"usage"`
	}
	if err := httpx.DecodeJSON(resp, &out); err != nil {
		c.setErr(err)
		return providers.EmbeddingResponse{}, err
	}
	c.setErr(nil)
	return providers.EmbeddingResponse{
		Model: out.Model,
		Data:  out.Data,
		Usage: providers.Usage{PromptTokens: out.Usage.PromptTokens, TotalTokens: out.Usage.TotalTokens},
	}, nil
}

// Transcribe performs multipart POST {base}/audio/transcriptions
// (OpenAI wire format) and returns the transcribed text.
func (c *Client) Transcribe(ctx context.Context, req providers.TranscriptionRequest) (providers.TranscriptionResponse, error) {
	filename := req.Filename
	if filename == "" {
		filename = "audio.wav"
	}
	model := req.Model
	if model == "" {
		model = "whisper-1"
	}
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	part, err := w.CreateFormFile("file", filename)
	if err != nil {
		return providers.TranscriptionResponse{}, err
	}
	if _, err := part.Write(req.Audio); err != nil {
		return providers.TranscriptionResponse{}, err
	}
	if err := w.WriteField("model", model); err != nil {
		return providers.TranscriptionResponse{}, err
	}
	if req.Language != "" {
		if err := w.WriteField("language", req.Language); err != nil {
			return providers.TranscriptionResponse{}, err
		}
	}
	if err := w.Close(); err != nil {
		return providers.TranscriptionResponse{}, err
	}
	headers, err := c.authHeaders(ctx)
	if err != nil {
		return providers.TranscriptionResponse{}, err
	}
	headers["Content-Type"] = w.FormDataContentType()
	resp, err := c.http.Do(ctx, http.MethodPost, c.baseURL+"/audio/transcriptions", headers, buf.Bytes())
	if err != nil {
		c.setErr(err)
		return providers.TranscriptionResponse{}, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return providers.TranscriptionResponse{}, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return providers.TranscriptionResponse{}, fmt.Errorf("transcription upstream %d: %s", resp.StatusCode, string(raw))
	}
	var out struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return providers.TranscriptionResponse{}, fmt.Errorf("decode transcription: %w", err)
	}
	c.setErr(nil)
	return providers.TranscriptionResponse{Text: out.Text}, nil
}
