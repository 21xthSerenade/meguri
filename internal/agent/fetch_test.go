package agent

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestFetchPageExtractsText(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(`<html><head><title>Guide</title><style>.x{display:none}</style><script>var secret = 1;</script></head><body><h1>Hello &amp; welcome</h1><p>Read this guide.</p></body></html>`))
	}))
	defer srv.Close()
	fetchPageAllowPrivate = true
	defer func() { fetchPageAllowPrivate = false }()

	text, err := FetchPage(context.Background(), srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(text, "Hello & welcome") || !strings.Contains(text, "Read this guide.") {
		t.Fatalf("extracted text = %q", text)
	}
	if strings.Contains(text, "secret") || strings.Contains(text, "display:none") {
		t.Fatalf("script/style leaked into text: %q", text)
	}
}

func TestFetchPageBlocksPrivateIP(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("should never be fetched"))
	}))
	defer srv.Close()
	fetchPageAllowPrivate = false

	if _, err := FetchPage(context.Background(), srv.URL); err == nil {
		t.Fatal("loopback fetch was allowed")
	} else if !strings.Contains(err.Error(), "not a public address") {
		t.Fatalf("error = %q, want a private-address refusal", err)
	}
	// A public-looking name that cannot resolve is refused too.
	if _, err := FetchPage(context.Background(), "https://nonexistent.invalid.example/"); err == nil {
		t.Fatal("unresolvable host was allowed")
	}
}

func TestFetchPageCapsAt1MB(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		_, _ = w.Write([]byte(strings.Repeat("x", fetchPageMaxBytes+1)))
	}))
	defer srv.Close()
	fetchPageAllowPrivate = true
	defer func() { fetchPageAllowPrivate = false }()

	if _, err := FetchPage(context.Background(), srv.URL); err == nil {
		t.Fatal("over-1MB page was allowed")
	} else if !strings.Contains(err.Error(), "1 MB") {
		t.Fatalf("error = %q, want the 1 MB cap", err)
	}
}

func TestFetchPageRejectsNonHTTP(t *testing.T) {
	if _, err := FetchPage(context.Background(), "ftp://example.com/file"); err == nil {
		t.Fatal("ftp URL was accepted")
	}
	if _, err := FetchPage(context.Background(), "not a url"); err == nil {
		t.Fatal("bare text was accepted as a URL")
	}
}

func TestPlanForFetchStep(t *testing.T) {
	p := PlanFor(AgentBuildPage, "buatkan halaman dari https://example.com/guide ya")
	if len(p.Steps) == 0 || p.Steps[0].Kind != KindFetch {
		t.Fatalf("first step = %+v, want a fetch step", p.Steps[0])
	}
	if p.Steps[0].Detail != "https://example.com/guide" {
		t.Fatalf("fetch detail = %q", p.Steps[0].Detail)
	}
	if p.Steps[0].TitleKey != "planStepFetchPage" {
		t.Fatalf("fetch title_key = %q", p.Steps[0].TitleKey)
	}
	// No URL: no fetch step.
	p2 := PlanFor(AgentBuildPage, "buatkan halaman login")
	for _, st := range p2.Steps {
		if st.Kind == KindFetch {
			t.Fatalf("plain prompt got a fetch step: %+v", st)
		}
	}
	// A repo URL belongs to the git steps, not the browser tool, and
	// git plans never get a fetch step (gate index stays 4).
	p3 := PlanFor(AgentGitNew, "buat project baru di https://github.com/tester/repo")
	if p3.GateAt != 4 {
		t.Fatalf("git gate = %d, want 4", p3.GateAt)
	}
	for _, st := range p3.Steps {
		if st.Kind == KindFetch {
			t.Fatalf("git plan got a fetch step: %+v", st)
		}
	}
	// A docs URL next to a repo URL still fetches the docs page.
	p4 := PlanFor(AgentGeneric, "kerjakan sesuai https://example.com/spec dan repo https://github.com/tester/repo")
	if len(p4.Steps) == 0 || p4.Steps[0].Kind != KindFetch || p4.Steps[0].Detail != "https://example.com/spec" {
		t.Fatalf("first step = %+v, want fetch of the docs URL", p4.Steps[0])
	}
}

func TestPlanTitlesHaveKeys(t *testing.T) {
	kinds := []string{AgentBuildPage, AgentBuildGame, AgentFixError, AgentEditFile, AgentRunCommand, AgentGeneric, AgentGitNew, AgentGitClonePR}
	for _, kind := range kinds {
		p := PlanFor(kind, "buatkan project catatan di github")
		if p.Title == "" || p.TitleKey == "" {
			t.Fatalf("kind %s: title=%q key=%q", kind, p.Title, p.TitleKey)
		}
		for _, st := range p.Steps {
			if st.Title == "" || st.TitleKey == "" {
				t.Fatalf("kind %s: step title=%q key=%q", kind, st.Title, st.TitleKey)
			}
		}
	}
}
