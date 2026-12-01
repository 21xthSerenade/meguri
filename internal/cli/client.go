// Package cli is Meguri's terminal interface: the chooser menu and the
// Terminal Chat REPL.
//
// It is only a client of the local Meguri server. It never talks to an
// upstream provider and never reads an API key — routing, failover, key
// rotation and token counting all stay in the server. The CLI only uses
// two endpoints that already exist: POST /v1/chat/completions (streaming)
// and GET /v1/models, plus GET /api/usage for the /usage command.
package cli

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/21xthSerenade/meguri/internal/provider"
)

// Model is one model the server exposes: its id and the provider that
// serves it (from GET /v1/models, field owned_by).
type Model struct {
	ID       string
	Provider string
}

// Usage counts tokens reported by the upstream for one reply.
type Usage struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
	TotalTokens      int `json:"total_tokens"`
}

// ProviderUsage is one provider's counters for a day, as reported by
// GET /api/usage.
type ProviderUsage struct {
	Requests         int `json:"requests"`
	Errors           int `json:"errors"`
	Tokens           int `json:"tokens"`
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
}

// Client talks to a running Meguri server over HTTP.
type Client struct {
	// BaseURL is the server address, e.g. "http://localhost:8080".
	BaseURL string
	HTTP    *http.Client
}

// NewClient builds a Client for baseURL with no overall timeout: chat
// streams can run long, so callers set timeouts on the context instead.
func NewClient(baseURL string) *Client {
	return &Client{BaseURL: strings.TrimRight(baseURL, "/"), HTTP: &http.Client{}}
}

// serverError is the JSON error shape the server returns.
type serverError struct {
	Error struct {
		Message string `json:"message"`
		Type    string `json:"type"`
		Code    string `json:"code"`
	} `json:"error"`
}

// errorFromBody turns a non-2xx response body into an error, preferring
// the server's own message when it is there.
func errorFromBody(status int, body []byte) error {
	var se serverError
	if err := json.Unmarshal(body, &se); err == nil && se.Error.Message != "" {
		return fmt.Errorf("server error: %s", se.Error.Message)
	}
	trimmed := strings.TrimSpace(string(body))
	if len(trimmed) > 200 {
		trimmed = trimmed[:200] + "…"
	}
	if trimmed == "" {
		return fmt.Errorf("server returned HTTP %d", status)
	}
	return fmt.Errorf("server returned HTTP %d: %s", status, trimmed)
}

// Alive reports whether a Meguri server answers at BaseURL. It never
// returns an error — a dead server is a normal state, not a failure.
func (c *Client) Alive(ctx context.Context) bool {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.BaseURL+"/v1/models", nil)
	if err != nil {
		return false
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	return resp.StatusCode == http.StatusOK
}

// Models lists every model the server exposes, in server order.
func (c *Client) Models(ctx context.Context) ([]Model, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.BaseURL+"/v1/models", nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, fmt.Errorf("cannot reach server at %s: %w", c.BaseURL, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, errorFromBody(resp.StatusCode, body)
	}
	var list struct {
		Data []struct {
			ID      string `json:"id"`
			OwnedBy string `json:"owned_by"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &list); err != nil {
		return nil, fmt.Errorf("cannot parse model list: %w", err)
	}
	out := make([]Model, 0, len(list.Data))
	for _, m := range list.Data {
		out = append(out, Model{ID: m.ID, Provider: m.OwnedBy})
	}
	return out, nil
}

// UsageToday returns today's per-provider counters from the server.
func (c *Client) UsageToday(ctx context.Context) (map[string]ProviderUsage, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.BaseURL+"/api/usage?range=today", nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, fmt.Errorf("cannot reach server at %s: %w", c.BaseURL, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, errorFromBody(resp.StatusCode, body)
	}
	var out map[string]ProviderUsage
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, fmt.Errorf("cannot parse usage: %w", err)
	}
	return out, nil
}

// streamChunk is one SSE data line from the chat stream.
type streamChunk struct {
	Model   string `json:"model"`
	Choices []struct {
		Delta struct {
			Content string `json:"content"`
		} `json:"delta"`
		FinishReason *string `json:"finish_reason"`
	} `json:"choices"`
	Usage *Usage `json:"usage"`
}

// ErrStreamInterrupted reports that a stream ended without the server's
// stop chunk, e.g. because the connection dropped mid-reply. Any content
// already delivered is still valid.
var ErrStreamInterrupted = errors.New("stream interrupted")

// ChatStream sends one streaming chat completion and calls onContent for
// every piece of text as it arrives. It returns the usage the server
// reported, the concrete model that served the reply, and whether the
// stream finished cleanly (false means it was interrupted — the caller
// should still keep the content it got).
func (c *Client) ChatStream(ctx context.Context, model string, messages []provider.Message, onContent func(string)) (Usage, string, bool, error) {
	payload, err := json.Marshal(map[string]any{
		"model":    model,
		"messages": messages,
		"stream":   true,
	})
	if err != nil {
		return Usage{}, "", false, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.BaseURL+"/v1/chat/completions", bytes.NewReader(payload))
	if err != nil {
		return Usage{}, "", false, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")

	resp, err := c.HTTP.Do(req)
	if err != nil {
		return Usage{}, "", false, fmt.Errorf("cannot reach server at %s: %w", c.BaseURL, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return Usage{}, "", false, errorFromBody(resp.StatusCode, body)
	}

	var usage Usage
	concreteModel := model
	finished := false
	reader := bufio.NewReader(resp.Body)
	for {
		line, err := reader.ReadString('\n')
		line = strings.TrimRight(line, "\r\n")
		if strings.HasPrefix(line, "data:") {
			data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
			if data == "[DONE]" {
				break
			}
			var chunk streamChunk
			if err := json.Unmarshal([]byte(data), &chunk); err != nil {
				continue // skip a malformed chunk, keep the stream alive
			}
			if chunk.Model != "" {
				concreteModel = chunk.Model
			}
			if chunk.Usage != nil {
				usage = *chunk.Usage
			}
			for _, ch := range chunk.Choices {
				if ch.Delta.Content != "" && onContent != nil {
					onContent(ch.Delta.Content)
				}
				if ch.FinishReason != nil && *ch.FinishReason == "stop" {
					finished = true
				}
			}
		}
		if err != nil {
			// EOF or a read error: the stream ended. Without a stop
			// chunk it was interrupted, not finished.
			break
		}
	}
	if !finished {
		return usage, concreteModel, false, ErrStreamInterrupted
	}
	return usage, concreteModel, true, nil
}
