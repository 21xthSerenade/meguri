package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/21xthSerenade/meguri/internal/providers"
)

// --- helpers ---

func runGitCmd(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v in %s: %v: %s", args, dir, err, out)
	}
	return string(out)
}

func testGitRepo(t *testing.T, dir string) {
	t.Helper()
	runGitCmd(t, dir, "init")
	runGitCmd(t, dir, "config", "user.name", "Tester")
	runGitCmd(t, dir, "config", "user.email", "tester@example.com")
}

// --- C10: commit / branch steps actually run git ---

func TestPlanGitStepsAreKindGit(t *testing.T) {
	p := PlanFor(AgentGitNew, "buatkan project baru di GitHub")
	for _, st := range p.Steps {
		if st.Title == "Commit" && st.Kind != KindGit {
			t.Fatalf("GitNew Commit step kind = %q, want KindGit", st.Kind)
		}
	}
	p = PlanFor(AgentGitClonePR, "clone repo ini dan buka pull request")
	for _, st := range p.Steps {
		if (st.Title == "Buat branch baru" || st.Title == "Commit perubahan") && st.Kind != KindGit {
			t.Fatalf("ClonePR step %q kind = %q, want KindGit", st.Title, st.Kind)
		}
	}
}

func TestExecGitCommitActuallyCommits(t *testing.T) {
	ctx := context.Background()
	svc := testService(t)
	run := &Run{ID: "run-commit", Kind: AgentGitNew, Prompt: "buatkan project baru di GitHub", GitHost: "github"}
	workDir := svc.runDir(run)
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		t.Fatal(err)
	}
	testGitRepo(t, workDir)
	if err := os.WriteFile(filepath.Join(workDir, "index.html"), []byte("<h1>hi</h1>\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	steps := []StepState{{Step: Step{Title: "Commit", Kind: KindGit}}}
	run.Steps = steps
	note, failed, blocked := svc.execGit(ctx, run, 0)
	if failed || blocked {
		t.Fatalf("execGit commit: note=%q failed=%v blocked=%v", note, failed, blocked)
	}
	log := runGitCmd(t, workDir, "log", "--oneline")
	if !strings.Contains(log, "Initial commit") {
		t.Fatalf("git log = %q, want an Initial commit", log)
	}
	if st := runGitCmd(t, workDir, "status", "--porcelain"); strings.TrimSpace(st) != "" {
		t.Fatalf("working tree not clean after commit: %q", st)
	}
	// Committing again with nothing to change is a pass, not a fake.
	note, failed, _ = svc.execGit(ctx, run, 0)
	if failed || !strings.Contains(note, "tidak ada perubahan") {
		t.Fatalf("second commit: note=%q failed=%v, want a no-change pass", note, failed)
	}
}

func TestExecGitBranchActuallyCreatesBranch(t *testing.T) {
	ctx := context.Background()
	svc := testService(t)
	run := &Run{ID: "run-branch", Kind: AgentGitClonePR, Prompt: "clone repo dan buka pull request", GitHost: "github"}
	workDir := svc.runDir(run)
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		t.Fatal(err)
	}
	testGitRepo(t, workDir)
	if err := os.WriteFile(filepath.Join(workDir, "README.md"), []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// A branch needs a commit to point at: commit first, then branch.
	run.Steps = []StepState{{Step: Step{Title: "Commit perubahan", Kind: KindGit}}}
	if _, failed, _ := svc.execGit(ctx, run, 0); failed {
		t.Fatal("setup commit failed")
	}
	run.Steps = []StepState{{Step: Step{Title: "Buat branch baru", Detail: "git checkout -b fitur/perubahan-baru", Kind: KindGit}}}
	note, failed, blocked := svc.execGit(ctx, run, 0)
	if failed || blocked {
		t.Fatalf("execGit branch: note=%q failed=%v blocked=%v", note, failed, blocked)
	}
	cur := strings.TrimSpace(runGitCmd(t, workDir, "branch", "--show-current"))
	if cur != "fitur/perubahan-baru" {
		t.Fatalf("current branch = %q, want fitur/perubahan-baru", cur)
	}
}

func TestExecGitCommitFailsHonestlyWithoutRepo(t *testing.T) {
	ctx := context.Background()
	svc := testService(t)
	// No repo at all in the workspace: git init inside the commit
	// step creates one, so instead assert the branch step fails
	// honestly when there is no repo to branch from.
	run := &Run{ID: "run-norepo", Kind: AgentGitClonePR, Prompt: "clone repo", GitHost: "github"}
	if err := os.MkdirAll(svc.runDir(run), 0o755); err != nil {
		t.Fatal(err)
	}
	run.Steps = []StepState{{Step: Step{Title: "Buat branch baru", Detail: "git checkout -b fitur/x", Kind: KindGit}}}
	note, failed, _ := svc.execGit(ctx, run, 0)
	if !failed {
		t.Fatalf("branch without a repo must fail, got note %q", note)
	}
}

// --- C11: PR creation + issue reading against a fake GitHub API ---

func fakeGitHubServer(t *testing.T, prPath, prBody string) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer ghp_x" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch {
		case r.Method == http.MethodPost && r.URL.Path == prPath:
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body["title"] == nil || body["head"] == nil || body["base"] == nil {
				t.Errorf("PR body missing fields: %v", body)
			}
			w.WriteHeader(http.StatusCreated)
			_, _ = fmt.Fprint(w, `{"html_url":"https://github.com/tester/repo/pull/1","number":1}`)
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/repos/tester/repo/issues"):
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprint(w, `[{"number":3,"title":"Bug di login","state":"open","html_url":"https://github.com/tester/repo/issues/3","user":{"login":"alice"}},{"number":2,"title":"Tambah dark mode","state":"open","html_url":"https://github.com/tester/repo/issues/2","user":{"login":"bob"}}]`)
		default:
			t.Errorf("unexpected GitHub API call: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
}

func TestCreatePullRequestFakeGitHub(t *testing.T) {
	ctx := context.Background()
	srv := fakeGitHubServer(t, "/repos/tester/repo/pulls", "")
	defer srv.Close()
	prURL, err := CreatePullRequest(ctx, GitHosts["github"], srv.URL, "ghp_x", "tester", "repo", PullRequest{Title: "Fix login", Head: "fitur/login", Base: "main", Body: "x"})
	if err != nil {
		t.Fatal(err)
	}
	if prURL != "https://github.com/tester/repo/pull/1" {
		t.Fatalf("PR url = %q", prURL)
	}
}

func TestListIssuesFakeGitHub(t *testing.T) {
	ctx := context.Background()
	svc := testService(t)
	srv := fakeGitHubServer(t, "/repos/tester/repo/pulls", "")
	defer srv.Close()
	svc.GitAPIBase["github"] = srv.URL
	if _, err := svc.Connect(ctx, "github", "tester", "pat", "ghp_x", ""); err != nil {
		t.Fatal(err)
	}
	issues, err := svc.ListIssues(ctx, "github", "tester", "repo")
	if err != nil {
		t.Fatal(err)
	}
	if len(issues) != 2 || issues[0].Number != 3 || issues[0].Title != "Bug di login" || issues[0].Author != "alice" || issues[0].URL == "" {
		t.Fatalf("issues = %+v", issues)
	}
}

func TestGitPushAndPRReturnsRealPRURL(t *testing.T) {
	ctx := context.Background()
	svc := testService(t)
	srv := fakeGitHubServer(t, "/repos/tester/repo/pulls", "")
	defer srv.Close()
	svc.GitAPIBase["github"] = srv.URL
	if _, err := svc.Connect(ctx, "github", "tester", "pat", "ghp_x", ""); err != nil {
		t.Fatal(err)
	}
	// Local bare repo as the push target, reached through
	// remote.origin.pushurl so the configured remote URL stays
	// the GitHub URL the PR API needs (url.*.insteadOf is
	// stripped by this environment's git wrapper).
	bare := filepath.Join(t.TempDir(), "bare.git")
	runGitCmd(t, t.TempDir(), "init", "--bare", bare)
	run := &Run{ID: "run-pr", Kind: AgentGitClonePR, Prompt: "clone https://github.com/tester/repo dan buka pull request", GitHost: "github", Permission: PermPushAllowed}
	workDir := filepath.Join(svc.runDir(run), "repo")
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		t.Fatal(err)
	}
	testGitRepo(t, workDir)
	runGitCmd(t, workDir, "remote", "add", "origin", "https://github.com/tester/repo.git")
	runGitCmd(t, workDir, "remote", "set-url", "--push", "origin", bare)
	if err := os.WriteFile(filepath.Join(workDir, "fix.txt"), []byte("fix\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Commit, branch, then push+PR (the plan order).
	run.Steps = []StepState{{Step: Step{Title: "Commit perubahan", Kind: KindGit}}}
	if _, failed, _ := svc.execGit(ctx, run, 0); failed {
		t.Fatal("setup commit failed")
	}
	run.Steps = []StepState{{Step: Step{Title: "Buat branch baru", Detail: "git checkout -b fitur/perubahan-baru", Kind: KindGit}}}
	if _, failed, _ := svc.execGit(ctx, run, 0); failed {
		t.Fatal("setup branch failed")
	}
	if err := os.WriteFile(filepath.Join(workDir, "fix2.txt"), []byte("fix2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run.Steps = []StepState{{Step: Step{Title: "Commit perubahan", Kind: KindGit}}}
	if _, failed, _ := svc.execGit(ctx, run, 0); failed {
		t.Fatal("second commit failed")
	}
	run.Steps = []StepState{{Step: Step{Title: "Push branch & buka Pull Request", Kind: KindGit, Irreversible: true}}}
	note, failed, blocked := svc.execGit(ctx, run, 0)
	if failed || blocked {
		t.Fatalf("push+PR: note=%q failed=%v blocked=%v", note, failed, blocked)
	}
	if run.PRURL != "https://github.com/tester/repo/pull/1" {
		t.Fatalf("run.PRURL = %q, note = %q", run.PRURL, note)
	}
	if !strings.Contains(note, "https://github.com/tester/repo/pull/1") {
		t.Fatalf("push note does not carry the PR URL: %q", note)
	}
	// The branch really landed in the bare repo.
	out := runGitCmd(t, bare, "rev-parse", "refs/heads/fitur/perubahan-baru")
	if strings.TrimSpace(out) == "" {
		t.Fatal("branch did not land in the remote")
	}
}

// --- C13: read step returns real file content ---

func TestExecReadReturnsContent(t *testing.T) {
	ctx := context.Background()
	svc := testService(t)
	run := &Run{ID: "run-read", Kind: AgentEditFile, Prompt: "edit file index.html, ubah judulnya"}
	workDir := svc.runDir(run)
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		t.Fatal(err)
	}
	want := "<h1>Judul Lama</h1>\n<p>isi lama</p>\n"
	if err := os.WriteFile(filepath.Join(workDir, "index.html"), []byte(want), 0o644); err != nil {
		t.Fatal(err)
	}
	run.Steps = []StepState{{Step: Step{Title: "Baca file yang sekarang", Kind: KindRead}}}
	note, failed, blocked := svc.execRead(ctx, run, 0)
	if failed || blocked {
		t.Fatalf("execRead: note=%q failed=%v blocked=%v", note, failed, blocked)
	}
	if !strings.Contains(note, "Judul Lama") || !strings.Contains(note, "isi lama") {
		t.Fatalf("read note does not carry the file content: %q", note)
	}
	// The content reaches the model: the write step's messages
	// must contain the file text (via readContext).
	run.Steps[0].Status = StepDone
	run.Steps[0].Note = note
	var seen []providers.Message
	svc.ChatStream = func(ctx context.Context, model string, messages []providers.Message, onText func(string) error) (ChatResult, error) {
		seen = messages
		if err := onText("```index.html\n<h1>Judul Baru</h1>\n```\nSelesai.\n"); err != nil {
			return ChatResult{}, err
		}
		return ChatResult{}, nil
	}
	run.Steps = append(run.Steps, StepState{Step: Step{Title: "Tulis perubahannya", Kind: KindWrite}})
	var draft strings.Builder
	var modelErr error
	if _, failed, _ := svc.execWrite(ctx, run, &draft, &modelErr, nil); failed {
		t.Fatalf("execWrite failed: %v", modelErr)
	}
	joined := ""
	for _, m := range seen {
		joined += "\n" + m.Content
	}
	if !strings.Contains(joined, "Judul Lama") {
		t.Fatalf("model messages do not contain the read file content: %q", joined)
	}
}

func TestExecReadFailsHonestlyForEditWithoutFile(t *testing.T) {
	ctx := context.Background()
	svc := testService(t)
	run := &Run{ID: "run-read-nofile", Kind: AgentEditFile, Prompt: "edit file itu dong"}
	if err := os.MkdirAll(svc.runDir(run), 0o755); err != nil {
		t.Fatal(err)
	}
	run.Steps = []StepState{{Step: Step{Title: "Baca file yang sekarang", Kind: KindRead}}}
	_, failed, _ := svc.execRead(ctx, run, 0)
	if !failed {
		t.Fatal("edit-file read with no filename must fail honestly, not pretend to read")
	}
}

// --- C12: structured tool calling ---

func TestStructuredToolLoopWritesViaTool(t *testing.T) {
	ctx := context.Background()
	svc := testService(t)
	calls := 0
	svc.ChatStream = func(ctx context.Context, model string, messages []providers.Message, onText func(string) error) (ChatResult, error) {
		calls++
		var text string
		if calls == 1 {
			text = "Saya tulis dulu filenya:\n```toolcall\n{\"tool\": \"write_file\", \"arguments\": {\"path\": \"index.html\", \"content\": \"<h1>tooled</h1>\\n\"}}\n```\n"
		} else {
			text = "Selesai, file sudah ditulis.\n"
		}
		if err := onText(text); err != nil {
			return ChatResult{}, err
		}
		return ChatResult{Usage: Usage{PromptTokens: 10, CompletionTokens: 5, TotalTokens: 15}}, nil
	}
	run, _, err := svc.CreateRun(ctx, "buatkan website hello", "auto", "chat-1", "auto")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Permission(ctx, run.ID, true, "execute"); err != nil {
		t.Fatal(err)
	}
	done, err := svc.Execute(ctx, run.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	if done.Status != StatusCompleted {
		t.Fatalf("status = %s, error %q", done.Status, done.Error)
	}
	if done.ToolMode != ToolModeStructured {
		t.Fatalf("tool_mode = %q, want structured", done.ToolMode)
	}
	if done.ToolCalls != 1 {
		t.Fatalf("tool_calls = %d, want 1", done.ToolCalls)
	}
	raw, err := os.ReadFile(filepath.Join(svc.workDir(done), "index.html"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "<h1>tooled</h1>") {
		t.Fatalf("index.html = %q, want the tool-written content", raw)
	}
}

func TestUnknownToolCallFailsHonestlyAndFallsBack(t *testing.T) {
	ctx := context.Background()
	svc := testService(t)
	calls := 0
	svc.ChatStream = func(ctx context.Context, model string, messages []providers.Message, onText func(string) error) (ChatResult, error) {
		calls++
		var text string
		if calls == 1 {
			text = "```toolcall\n{\"tool\": \"nukes\", \"arguments\": {}}\n```\n"
		} else {
			text = "```index.html\n<h1>fallback</h1>\n```\n"
		}
		if err := onText(text); err != nil {
			return ChatResult{}, err
		}
		return ChatResult{}, nil
	}
	run, _, err := svc.CreateRun(ctx, "buatkan website hello", "auto", "chat-1", "auto")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Permission(ctx, run.ID, true, "execute"); err != nil {
		t.Fatal(err)
	}
	done, err := svc.Execute(ctx, run.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	if done.Status != StatusCompleted {
		t.Fatalf("status = %s", done.Status)
	}
	if done.ToolMode != ToolModeStructured {
		t.Fatalf("tool_mode = %q, want structured (tool was called, even though it errored)", done.ToolMode)
	}
	raw, err := os.ReadFile(filepath.Join(svc.workDir(done), "index.html"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "fallback") {
		t.Fatalf("index.html = %q, want the fenced fallback content", raw)
	}
}

func TestFencedOnlyRunIsLabelledFallback(t *testing.T) {
	ctx := context.Background()
	svc := testService(t)
	svc.ChatStream = fakeDraft("```index.html\n<h1>hello</h1>\n```\nSelesai.\n")
	run, _, err := svc.CreateRun(ctx, "buatkan website hello", "auto", "chat-1", "auto")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Permission(ctx, run.ID, true, "execute"); err != nil {
		t.Fatal(err)
	}
	done, err := svc.Execute(ctx, run.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	if done.ToolMode != ToolModeFallbackFenced {
		t.Fatalf("tool_mode = %q, want fallback_fenced", done.ToolMode)
	}
	if !strings.Contains(done.Result, "fallback_fenced") {
		t.Fatalf("result %q does not label the fallback", done.Result)
	}
}

// --- C16: usage recorded ---

func TestAgentUsageRecorded(t *testing.T) {
	ctx := context.Background()
	svc := testService(t)
	svc.ChatStream = fakeDraftWithUsage(
		"```index.html\n<h1>hello</h1>\n```\nSelesai.\n",
		Usage{PromptTokens: 120, CompletionTokens: 30, TotalTokens: 150}, false)
	run, _, err := svc.CreateRun(ctx, "buatkan website hello", "auto", "chat-1", "auto")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Permission(ctx, run.ID, true, "execute"); err != nil {
		t.Fatal(err)
	}
	done, err := svc.Execute(ctx, run.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	if done.Usage.TotalTokens != 150 || done.Usage.PromptTokens != 120 || done.Usage.CompletionTokens != 30 {
		t.Fatalf("usage = %+v, want 120/30/150", done.Usage)
	}
	if done.Usage.Calls != 1 {
		t.Fatalf("usage calls = %d, want 1", done.Usage.Calls)
	}
	// Persistence: a fresh GetRun (re-read from SQLite) keeps it.
	got, err := svc.GetRun(ctx, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Usage.TotalTokens != 150 {
		t.Fatalf("reloaded usage = %+v, want 150 total tokens", got.Usage)
	}
	// usage_events: exactly one row for this call (the run is the
	// first record of it, Recorded=false).
	since := time.Now().Add(-time.Hour)
	events, err := svc.DB.UsageSince(ctx, "acc-1", since)
	if err != nil {
		t.Fatal(err)
	}
	found := 0
	for _, ev := range events {
		if ev.ProviderID == "openai" && ev.Model == "gpt-test" && ev.TotalTokens == 150 {
			found++
		}
	}
	if found != 1 {
		t.Fatalf("usage_events rows for this call = %d, want exactly 1 (events: %+v)", found, events)
	}
}

func TestAgentUsageNotDoubleRecorded(t *testing.T) {
	ctx := context.Background()
	svc := testService(t)
	svc.ChatStream = fakeDraftWithUsage(
		"```index.html\n<h1>hello</h1>\n```\nSelesai.\n",
		Usage{PromptTokens: 50, CompletionTokens: 10, TotalTokens: 60}, true)
	run, _, err := svc.CreateRun(ctx, "buatkan website hello", "auto", "chat-1", "auto")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Permission(ctx, run.ID, true, "execute"); err != nil {
		t.Fatal(err)
	}
	done, err := svc.Execute(ctx, run.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	// The run still shows the usage (visibility), but no
	// usage_events row is written: the transport already recorded it.
	if done.Usage.TotalTokens != 60 {
		t.Fatalf("usage = %+v, want 60 total", done.Usage)
	}
	since := time.Now().Add(-time.Hour)
	events, err := svc.DB.UsageSince(ctx, "acc-1", since)
	if err != nil {
		t.Fatal(err)
	}
	for _, ev := range events {
		if ev.ProviderID == "openai" && ev.Model == "gpt-test" {
			t.Fatalf("already-recorded call was recorded again: %+v", ev)
		}
	}
}

// --- C15: Git OAuth ---

func TestGitOAuthFlowFakeServer(t *testing.T) {
	ctx := context.Background()
	svc := testService(t)
	var gotForm map[string]string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/login/oauth/access_token":
			_ = r.ParseForm()
			gotForm = map[string]string{
				"client_id":     r.Form.Get("client_id"),
				"client_secret": r.Form.Get("client_secret"),
				"code":          r.Form.Get("code"),
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprint(w, `{"access_token":"gho_oauth_token","token_type":"bearer"}`)
		case "/user":
			if r.Header.Get("Authorization") != "Bearer gho_oauth_token" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprint(w, `{"login":"octouser"}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	svc.GitOAuthOverride["github"] = GitOAuthEndpoints{
		AuthURL: srv.URL + "/login/oauth/authorize", TokenURL: srv.URL + "/login/oauth/access_token",
		APIBase: srv.URL, Scope: "repo",
	}
	authURL, state, err := svc.StartGitOAuth("github", "client-123", "http://localhost:8080/oauth/callback")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(authURL, "client_id=client-123") || !strings.Contains(authURL, "scope=repo") || !strings.Contains(authURL, "state="+state) {
		t.Fatalf("auth URL = %q", authURL)
	}
	integ, err := svc.CompleteGitOAuth(ctx, "github", "code-abc", state, "secret-xyz", "http://localhost:8080/oauth/callback")
	if err != nil {
		t.Fatal(err)
	}
	if integ.AccountName != "octouser" || integ.AuthKind != "oauth_token" {
		t.Fatalf("integration = %+v", integ)
	}
	if gotForm["client_id"] != "client-123" || gotForm["code"] != "code-abc" || gotForm["client_secret"] != "secret-xyz" {
		t.Fatalf("token exchange form = %v", gotForm)
	}
	token, err := svc.gitToken(ctx, "github")
	if err != nil || token != "gho_oauth_token" {
		t.Fatalf("stored token = %q, err %v", token, err)
	}
	// The state is single-use: replaying it must fail.
	if _, err := svc.CompleteGitOAuth(ctx, "github", "code-abc", state, "secret-xyz", ""); err == nil {
		t.Fatal("replayed OAuth state was accepted")
	}
}

func TestGitOAuthStartGitLabURL(t *testing.T) {
	svc := testService(t)
	authURL, _, err := svc.StartGitOAuth("gitlab", "gl-client", "http://localhost:8080/oauth/callback")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(authURL, "https://gitlab.com/oauth/authorize?") || !strings.Contains(authURL, "response_type=code") {
		t.Fatalf("gitlab auth URL = %q", authURL)
	}
	if _, _, err := svc.StartGitOAuth("bitbucket", "bb-client", ""); err == nil {
		t.Fatal("bitbucket OAuth must fail honestly (no flow wired)")
	}
}

// --- C14: pinned dial + browser render ---

func TestPinnedDialBlocksPrivateIP(t *testing.T) {
	ctx := context.Background()
	if _, err := pinnedFetchDial(ctx, "tcp", "127.0.0.1:9"); err == nil {
		t.Fatal("dial to loopback was allowed")
	} else if !strings.Contains(err.Error(), "not a public address") {
		t.Fatalf("dial error = %q, want a private-address refusal", err)
	}
	// The redirect validator refuses a redirect to a private host.
	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:9/x", nil)
	if err := fetchCheckRedirect(req, []*http.Request{{}}); err == nil {
		t.Fatal("redirect to loopback was allowed")
	}
}

func TestFetchPageRenderedGetOnlyFallback(t *testing.T) {
	empty := ""
	chromeBinOverride = &empty
	defer func() { chromeBinOverride = nil }()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(`<html><body><div id="x"></div><script>document.getElementById('x').textContent='rendered-hello';</script><p>static text</p></body></html>`))
	}))
	defer srv.Close()
	fetchPageAllowPrivate = true
	defer func() { fetchPageAllowPrivate = false }()
	text, mode, err := FetchPageRendered(context.Background(), srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	if mode != "get-only" {
		t.Fatalf("mode = %q, want get-only when no Chrome is available", mode)
	}
	if !strings.Contains(text, "static text") {
		t.Fatalf("GET text = %q", text)
	}
	if strings.Contains(text, "rendered-hello") {
		t.Fatalf("GET-only fetch must not contain JS-rendered text: %q", text)
	}
}

func TestFetchPageRenderedBrowserRendersJS(t *testing.T) {
	if FindChromeBinary() == "" {
		t.Skip("no headless Chrome installed in this environment")
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(`<html><body><div id="x"></div><script>document.getElementById('x').textContent='rendered-hello';</script><p>static text</p></body></html>`))
	}))
	defer srv.Close()
	fetchPageAllowPrivate = true
	defer func() { fetchPageAllowPrivate = false }()
	text, mode, err := FetchPageRendered(context.Background(), srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	if mode != "browser" {
		t.Fatalf("mode = %q, want browser when Chrome is installed", mode)
	}
	if !strings.Contains(text, "rendered-hello") {
		t.Fatalf("browser text = %q, want the JS-rendered text", text)
	}
}

// --- C11: repo URL parsing ---

func TestParseRepoURL(t *testing.T) {
	cases := []struct {
		in                string
		host, owner, repo string
	}{
		{"https://github.com/tester/repo", "github", "tester", "repo"},
		{"https://github.com/tester/repo.git", "github", "tester", "repo"},
		{"git@github.com:tester/repo.git", "github", "tester", "repo"},
		{"https://gitlab.com/group/proj", "gitlab", "group", "proj"},
	}
	for _, c := range cases {
		h, o, r, err := ParseRepoURL(c.in)
		if err != nil || h != c.host || o != c.owner || r != c.repo {
			t.Fatalf("ParseRepoURL(%q) = %q %q %q, err %v", c.in, h, o, r, err)
		}
	}
	if _, _, _, err := ParseRepoURL("not a url"); err == nil {
		t.Fatal("garbage URL parsed without error")
	}
}
