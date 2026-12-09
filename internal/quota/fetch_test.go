package quota

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

// B12: live quota fetch — OpenRouter's auth/key endpoint reports USD
// credits, so the result must be Units "usd-cents" with the balance
// in cents, never a token limit.
func TestFetchLiveOpenRouterCredits(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer sk-or-test" {
			t.Errorf("Authorization = %q, want Bearer sk-or-test", r.Header.Get("Authorization"))
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":{"usage":1.5,"limit":10}}`))
	}))
	defer srv.Close()
	live, err := fetchOpenRouter(context.Background(), srv.URL, "sk-or-test", srv.Client())
	if err != nil {
		t.Fatalf("fetchOpenRouter: %v", err)
	}
	if live.Units != "usd-cents" || live.Used != 150 || live.Limit != 1000 || !live.LimitKnown {
		t.Fatalf("live = %+v, want usd-cents used 150 / limit 1000", live)
	}
}

func TestFetchLiveUnknownProvider(t *testing.T) {
	if _, err := FetchLive(context.Background(), "gemini", "k", nil); err == nil {
		t.Fatal("FetchLive gemini: want ErrNoQuotaEndpoint")
	} else if !contains(err.Error(), "no public quota endpoint") {
		t.Fatalf("FetchLive gemini err = %v, want no-public-quota-endpoint", err)
	}
}

func contains(s, sub string) bool {
	return len(s) >= len(sub) && (func() bool {
		for i := 0; i <= len(s)-len(sub); i++ {
			if s[i:i+len(sub)] == sub {
				return true
			}
		}
		return false
	})()
}
