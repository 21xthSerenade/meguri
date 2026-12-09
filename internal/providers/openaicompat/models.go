package openaicompat

import (
	"context"
	"fmt"
	"strings"

	"github.com/21xthSerenade/meguri/internal/providers"
	"github.com/21xthSerenade/meguri/internal/providers/httpx"
)

// modelsResponse is the {"data": [{"id": ...}]} shape every major
// provider answers GET /v1/models (or /models) with.
type modelsResponse struct {
	Data []struct {
		ID string `json:"id"`
	} `json:"data"`
}

// nonChatHints mark model IDs that are a different modality than text
// chat. Narrow on purpose: an unknown model is kept, so new chat models
// show up without a code change. Mirrors internal/provider/discovery.go.
var nonChatHints = []string{
	"whisper", "tts", "transcribe", "embedding", "image", "banana",
	"realtime", "audio", "moderation", "-live",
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

// DiscoverModels asks the upstream for its current model list
// (GET {baseURL}/models). It does not change the client's list; the
// caller decides what to do with it.
func (c *Client) DiscoverModels(ctx context.Context) ([]providers.ModelInfo, error) {
	headers, err := c.authHeaders(ctx)
	if err != nil {
		c.setErr(err)
		return nil, err
	}
	resp, err := c.http.Get(ctx, c.baseURL+"/models", headers)
	if err != nil {
		c.setErr(err)
		return nil, err
	}
	var out modelsResponse
	if err := httpx.DecodeJSON(resp, &out); err != nil {
		c.setErr(err)
		return nil, err
	}
	known := make(map[string]providers.ModelInfo, len(c.models))
	for _, m := range c.Models() {
		known[m.ID] = m
	}
	var models []providers.ModelInfo
	for _, m := range out.Data {
		id := strings.TrimSpace(m.ID)
		if id == "" || isNonChatModel(id) {
			continue
		}
		if prev, ok := known[id]; ok {
			models = append(models, prev)
			continue
		}
		models = append(models, providers.ModelInfo{
			ID: id, Capabilities: []providers.Capability{providers.CapChat},
		})
	}
	if len(models) == 0 {
		err := fmt.Errorf("provider %s returned no usable models", c.name)
		c.setErr(err)
		return nil, err
	}
	c.setErr(nil)
	return models, nil
}
