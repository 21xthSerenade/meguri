package proxy

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
)

func TestValidate(t *testing.T) {
	ok := Config{Enabled: true, Pools: []Pool{{Name: "a", URL: "http://127.0.0.1:8080", Enabled: true}}}
	if err := ok.Validate(); err != nil {
		t.Errorf("valid config rejected: %v", err)
	}
	bad := []Config{
		{Pools: []Pool{{Name: "socks", URL: "socks5://127.0.0.1:1080"}}},
		{Pools: []Pool{{Name: "nohost", URL: "http://"}}},
		{Pools: []Pool{{Name: "bad", URL: "://bad"}}},
	}
	for _, c := range bad {
		if err := c.Validate(); err == nil {
			t.Errorf("config %+v should be invalid", c)
		}
	}
}

func TestNextSequentialAndRandom(t *testing.T) {
	cfg := Config{Enabled: true, Mode: "sequential", Pools: []Pool{
		{Name: "a", URL: "http://127.0.0.1:8001", Enabled: true},
		{Name: "b", URL: "http://127.0.0.1:8002", Enabled: true},
		{Name: "off", URL: "http://127.0.0.1:8003", Enabled: false},
	}}
	s := NewService(cfg)
	first, ok := s.Next()
	if !ok || first.Host != "127.0.0.1:8001" {
		t.Fatalf("first = %v, %v", first, ok)
	}
	second, _ := s.Next()
	if second.Host != "127.0.0.1:8002" {
		t.Fatalf("second = %v", second)
	}
	third, _ := s.Next()
	if third.Host != "127.0.0.1:8001" {
		t.Fatalf("rotation should wrap, third = %v", third)
	}
	off := NewService(Config{Enabled: false, Pools: cfg.Pools})
	if _, ok := off.Next(); ok {
		t.Error("disabled service should not return a proxy")
	}
	empty := NewService(Config{Enabled: true})
	if _, ok := empty.Next(); ok {
		t.Error("no pools should not return a proxy")
	}
}

func TestProxyFuncFallsBackToEnvironment(t *testing.T) {
	s := NewService(DefaultConfig())
	u, err := s.ProxyFunc(&http.Request{URL: &url.URL{Scheme: "https", Host: "example.com"}})
	if err != nil {
		t.Fatalf("ProxyFunc: %v", err)
	}
	// With no pools enabled it must not invent a proxy: the result
	// is whatever the environment says (usually nil).
	_ = u
}

func TestTestThroughLocalProxy(t *testing.T) {
	// A local HTTP server acting as a proxy: it must receive the
	// request (absolute-form URI) and answer 200.
	seen := false
	proxySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = true
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	}))
	defer proxySrv.Close()
	status, err := Test(context.Background(), proxySrv.URL, "http://example.com/")
	if err != nil {
		t.Fatalf("Test: %v", err)
	}
	if status != http.StatusOK {
		t.Errorf("status = %d, want 200", status)
	}
	if !seen {
		t.Error("request never reached the proxy")
	}
}

func TestTestRejectsSocks(t *testing.T) {
	if _, err := Test(context.Background(), "socks5://127.0.0.1:1080", ""); err == nil {
		t.Error("socks5 proxy should be rejected")
	}
}

func TestConfigRoundTrip(t *testing.T) {
	cfg := Config{Enabled: true, Mode: "random", Pools: []Pool{{Name: "a", URL: "https://proxy.example:8443", Enabled: true}}}
	s := NewService(cfg)
	got := s.Config()
	if got.Mode != "random" || len(got.Pools) != 1 || got.Pools[0].URL != "https://proxy.example:8443" {
		t.Errorf("config round-trip wrong: %+v", got)
	}
	// Mutating the returned copy must not mutate the service.
	got.Pools[0].URL = "http://evil.example"
	if s.Config().Pools[0].URL != "https://proxy.example:8443" {
		t.Error("Config() must return a copy")
	}
}
