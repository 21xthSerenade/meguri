package httpx_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/21xthSerenade/meguri/internal/providers/httpx"
)

func TestMapErrorClasses(t *testing.T) {
	if got := httpx.IsRetryableStatus(429); !got {
		t.Error("429 should be retryable")
	}
	if got := httpx.IsRetryableStatus(400); got {
		t.Error("400 should not be retryable")
	}
	if got := httpx.IsRetryableStatus(500); !got {
		t.Error("500 should be retryable")
	}
}

func TestClientRetries500ThenSucceeds(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()
	c := httpx.New()
	c.HTTP = srv.Client()
	resp, err := c.Get(context.Background(), srv.URL, nil)
	if err != nil {
		t.Fatalf("Get after retry: %v", err)
	}
	defer resp.Body.Close()
	if calls.Load() != 2 {
		t.Fatalf("calls = %d, want 2 (one retry)", calls.Load())
	}
}

func TestClientDoesNotRetry400(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusBadRequest)
		w.Write([]byte(`bad request`))
	}))
	defer srv.Close()
	c := httpx.New()
	c.HTTP = srv.Client()
	_, err := c.Get(context.Background(), srv.URL, nil)
	if err == nil {
		t.Fatal("400 Get succeeded, want error")
	}
	if calls.Load() != 1 {
		t.Fatalf("calls = %d, want 1 (no retry on 400)", calls.Load())
	}
}

func TestClientDoesNotRetry401(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer srv.Close()
	c := httpx.New()
	c.HTTP = srv.Client()
	_, err := c.Get(context.Background(), srv.URL, nil)
	if err == nil {
		t.Fatal("401 Get succeeded, want error")
	}
	if calls.Load() != 1 {
		t.Fatalf("calls = %d, want 1 (no retry on 401)", calls.Load())
	}
}
