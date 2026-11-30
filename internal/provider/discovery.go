package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
)

// fetchModelList asks an upstream for the models it serves and returns
// their IDs. url is the provider's list-models endpoint (e.g.
// https://api.openai.com/v1/models or https://api.anthropic.com/v1/models)
// and headers carry that provider's auth. Every major provider answers
// with the same shape: {"data": [{"id": "..."}, ...]}.
//
// Meguri only routes text chat, so IDs that are clearly another modality
// (audio, images, embeddings, realtime voice) are dropped — see
// nonChatHints. The filter is deliberately narrow: a model Meguri has
// never heard of is kept, so new chat models show up without a code
// change; only IDs that name a different kind of model are removed.
func fetchModelList(ctx context.Context, client *http.Client, url string, headers map[string]string) ([]string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, fmt.Errorf("build request: %w", err)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, &StatusError{StatusCode: 0, Body: err.Error()}
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return nil, &StatusError{StatusCode: resp.StatusCode, Body: strings.TrimSpace(string(raw))}
	}
	var out struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, fmt.Errorf("decode model list: %w", err)
	}
	var models []string
	for _, m := range out.Data {
		id := strings.TrimSpace(m.ID)
		if id == "" || isNonChatModel(id) {
			continue
		}
		models = append(models, id)
	}
	if len(models) == 0 {
		return nil, fmt.Errorf("provider returned no usable models")
	}
	return models, nil
}

// nonChatHints are substrings that mark a model ID as a different modality
// than text chat. "guard" is deliberately NOT here: Groq's
// openai/gpt-oss-safeguard-20b is a chat model and contains it.
var nonChatHints = []string{
	"whisper",    // speech-to-text
	"tts",        // text-to-speech
	"transcribe", // speech-to-text
	"embedding",  // embeddings
	"image",      // image generation/editing
	"banana",     // Gemini image models ("nano banana")
	"realtime",   // realtime voice
	"audio",      // native audio models
	"moderation", // content moderation
	"-live",      // Live API voice models
}

func isNonChatModel(id string) bool {
	lower := strings.ToLower(id)
	for _, hint := range nonChatHints {
		if strings.Contains(lower, hint) {
			return true
		}
	}
	return false
}
