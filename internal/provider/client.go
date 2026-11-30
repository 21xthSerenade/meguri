package provider

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"time"
)

// keyRing holds a provider's API keys and hands them out round-robin, so
// traffic spreads across keys instead of hammering the first one.
type keyRing struct {
	keys    []string
	counter atomic.Uint64
}

func newKeyRing(keys []string) keyRing {
	return keyRing{keys: append([]string(nil), keys...)}
}

func (r *keyRing) next() string {
	n := r.counter.Add(1) - 1
	return r.keys[n%uint64(len(r.keys))]
}

// DefaultClient is the shared HTTP client for upstream calls.
func DefaultClient() *http.Client {
	return &http.Client{Timeout: 120 * time.Second}
}

// postJSON sends payload as JSON to url with the given headers and returns
// the response. The caller must close resp.Body. Non-2xx responses are
// returned as *StatusError with a truncated body.
func postJSON(ctx context.Context, client *http.Client, url string, headers map[string]string, payload any) (*http.Response, error) {
	var body bytes.Buffer
	if err := json.NewEncoder(&body).Encode(payload); err != nil {
		return nil, fmt.Errorf("encode request: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, &body)
	if err != nil {
		return nil, fmt.Errorf("build request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, &StatusError{StatusCode: 0, Body: err.Error()}
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		defer resp.Body.Close()
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return nil, &StatusError{StatusCode: resp.StatusCode, Body: strings.TrimSpace(string(raw))}
	}
	return resp, nil
}

// readSSE reads a server-sent-events body, calling onData for each `data:`
// payload. A payload of "[DONE]" ends the stream. The body is closed by
// this function.
func readSSE(resp *http.Response, onData func([]byte) error) error {
	defer resp.Body.Close()
	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for scanner.Scan() {
		line := scanner.Text()
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if data == "" {
			continue
		}
		if data == "[DONE]" {
			return nil
		}
		if err := onData([]byte(data)); err != nil {
			return err
		}
	}
	if err := scanner.Err(); err != nil {
		return fmt.Errorf("read stream: %w", err)
	}
	return nil
}
