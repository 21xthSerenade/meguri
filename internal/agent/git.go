package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// GitHost is one Git service Agent Mode can connect to (GOAL.md:
// GitHub, GitLab, Bitbucket, Gitea, Codeberg — Settings > Integrasi).
type GitHost struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	WebBase string `json:"web_base"`
	APIBase string `json:"api_base"`
	// APICreate is true when this slice can create a repo through
	// the host's API (Gap 6: Bitbucket, Gitea and Codeberg included).
	APICreate bool `json:"api_create"`
}

// GitHosts is the fixed host table. Custom/self-hosted Gitea instances
// use base_url on the integration row; the table holds the public
// defaults.
var GitHosts = map[string]GitHost{
	"github":    {ID: "github", Name: "GitHub", WebBase: "https://github.com", APIBase: "https://api.github.com", APICreate: true},
	"gitlab":    {ID: "gitlab", Name: "GitLab", WebBase: "https://gitlab.com", APIBase: "https://gitlab.com/api/v4", APICreate: true},
	"bitbucket": {ID: "bitbucket", Name: "Bitbucket", WebBase: "https://bitbucket.org", APIBase: "https://api.bitbucket.org/2.0", APICreate: true},
	"gitea":     {ID: "gitea", Name: "Gitea", WebBase: "https://gitea.com", APIBase: "https://gitea.com/api/v1", APICreate: true},
	"codeberg":  {ID: "codeberg", Name: "Codeberg", WebBase: "https://codeberg.org", APIBase: "https://codeberg.org/api/v1", APICreate: true},
}

// GitHostIDs returns the host ids in display order.
func GitHostIDs() []string { return []string{"github", "gitlab", "bitbucket", "gitea", "codeberg"} }

// ValidGitHost reports whether host is a known Git host id.
func ValidGitHost(host string) bool { _, ok := GitHosts[host]; return ok }

// gitHTTP is the client for Git API calls (overridable in tests).
var gitHTTP = &http.Client{Timeout: 30 * time.Second}

// createRepo creates a public repo on host for accountName using
// token. It returns the repo's web URL. apiBase overrides the host's
// default API base (tests point it at a local server).
func createRepo(ctx context.Context, host GitHost, apiBase, token, accountName, repoName string) (string, error) {
	if !host.APICreate {
		return "", fmt.Errorf("agent: creating a repo through the %s API is not implemented in this slice; create the repo in the browser, then ask Agent Mode to clone it", host.Name)
	}
	if apiBase == "" {
		apiBase = host.APIBase
	}
	var url string
	var body any
	var authHeader string
	switch host.ID {
	case "github":
		url = strings.TrimSuffix(apiBase, "/") + "/user/repos"
		body = map[string]any{"name": repoName, "private": false, "auto_init": false, "description": "Created with Meguri Agent Mode"}
		authHeader = "Bearer " + token
	case "gitlab":
		url = strings.TrimSuffix(apiBase, "/") + "/projects"
		body = map[string]any{"name": repoName, "visibility": "public"}
		authHeader = "Bearer " + token
	case "bitbucket":
		// Bitbucket creates repos under a workspace, which is the
		// account name (the token owner's workspace).
		url = strings.TrimSuffix(apiBase, "/") + "/repositories/" + accountName
		body = map[string]any{"scm": "git", "name": repoName, "is_private": false, "description": "Created with Meguri Agent Mode"}
		authHeader = "Bearer " + token
	case "gitea", "codeberg":
		// Gitea and Codeberg share the same API shape.
		url = strings.TrimSuffix(apiBase, "/") + "/user/repos"
		body = map[string]any{"name": repoName, "private": false, "auto_init": false, "description": "Created with Meguri Agent Mode"}
		authHeader = "Bearer " + token
	default:
		return "", fmt.Errorf("agent: creating a repo through the %s API is not implemented in this slice", host.Name)
	}
	raw, _ := json.Marshal(body)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(raw))
	if err != nil {
		return "", fmt.Errorf("agent: create repo request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", authHeader)
	req.Header.Set("User-Agent", "meguri-agent-mode")
	resp, err := gitHTTP.Do(req)
	if err != nil {
		return "", fmt.Errorf("agent: create repo on %s: %w", host.Name, err)
	}
	defer resp.Body.Close()
	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	if resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("agent: create repo on %s failed (%d): %s", host.Name, resp.StatusCode, strings.TrimSpace(string(respBody)))
	}
	var parsed struct {
		WebURL  string `json:"web_url"`
		HTMLURL string `json:"html_url"`
		Links   struct {
			HTML struct {
				Href string `json:"href"`
			} `json:"html"`
		} `json:"links"`
	}
	_ = json.Unmarshal(respBody, &parsed)
	if parsed.HTMLURL != "" {
		return parsed.HTMLURL, nil
	}
	if parsed.WebURL != "" {
		return parsed.WebURL, nil
	}
	if parsed.Links.HTML.Href != "" {
		return parsed.Links.HTML.Href, nil
	}
	return host.WebBase + "/" + accountName + "/" + repoName, nil
}

// PullRequest is one pull request (GitHub/GitLab terminology) /
// merge request to open.
type PullRequest struct {
	Title string
	Head  string // source branch (the feature branch)
	Base  string // target branch, usually "main"
	Body  string
}

// Issue is one open issue on a repo.
type Issue struct {
	Number int    `json:"number"`
	Title  string `json:"title"`
	State  string `json:"state"`
	URL    string `json:"url"`
	Author string `json:"author"`
}

// ParseRepoURL splits a repo URL into (host id, owner, repo). It
// accepts https://host/owner/repo(.git), git@host:owner/repo.git
// and ssh://git@host/owner/repo(.git). Unknown hosts fail: a PR
// can only be opened on a known Git host.
func ParseRepoURL(rawURL string) (hostID, owner, repo string, err error) {
	u := strings.TrimSpace(rawURL)
	u = strings.TrimSuffix(u, "/")
	u = strings.TrimSuffix(u, ".git")
	// scp-like: git@github.com:owner/repo
	if !strings.Contains(u, "://") {
		if at := strings.Index(u, "@"); at >= 0 {
			rest := u[at+1:]
			if colon := strings.Index(rest, ":"); colon >= 0 {
				host := rest[:colon]
				parts := strings.Split(strings.TrimPrefix(rest[colon+1:], "/"), "/")
				if len(parts) == 2 {
					return hostIDForWebBase(host), parts[0], parts[1], nil
				}
			}
		}
		return "", "", "", fmt.Errorf("agent: cannot parse repo URL %q", rawURL)
	}
	u = strings.TrimPrefix(u, "https://")
	u = strings.TrimPrefix(u, "http://")
	u = strings.TrimPrefix(u, "ssh://")
	u = strings.TrimPrefix(u, "git@")
	parts := strings.Split(u, "/")
	if len(parts) != 3 {
		return "", "", "", fmt.Errorf("agent: cannot parse repo URL %q", rawURL)
	}
	return hostIDForWebBase(parts[0]), parts[1], parts[2], nil
}

func hostIDForWebBase(host string) string {
	for id, h := range GitHosts {
		web := strings.TrimPrefix(strings.TrimPrefix(h.WebBase, "https://"), "http://")
		if web == host {
			return id
		}
	}
	return host
}

// CreatePullRequest opens a pull request (merge request on GitLab)
// on host and returns its web URL. GitHub, GitLab, Bitbucket,
// Gitea and Codeberg are all implemented; an unknown host fails
// honestly instead of pretending a PR exists.
func CreatePullRequest(ctx context.Context, host GitHost, apiBase, token, owner, repo string, pr PullRequest) (string, error) {
	if apiBase == "" {
		apiBase = host.APIBase
	}
	if strings.TrimSpace(pr.Title) == "" {
		pr.Title = "Perubahan dari Meguri Agent Mode"
	}
	if strings.TrimSpace(pr.Base) == "" {
		pr.Base = "main"
	}
	var url string
	var body any
	switch host.ID {
	case "github":
		url = strings.TrimSuffix(apiBase, "/") + "/repos/" + owner + "/" + repo + "/pulls"
		body = map[string]any{"title": pr.Title, "head": pr.Head, "base": pr.Base, "body": pr.Body}
	case "gitlab":
		project := urlPathEscape(owner + "/" + repo)
		url = strings.TrimSuffix(apiBase, "/") + "/projects/" + project + "/merge_requests"
		body = map[string]any{"title": pr.Title, "source_branch": pr.Head, "target_branch": pr.Base, "description": pr.Body}
	case "bitbucket":
		url = strings.TrimSuffix(apiBase, "/") + "/repositories/" + owner + "/" + repo + "/pullrequests"
		body = map[string]any{
			"title": pr.Title, "description": pr.Body,
			"source":      map[string]any{"branch": map[string]any{"name": pr.Head}},
			"destination": map[string]any{"branch": map[string]any{"name": pr.Base}},
		}
	case "gitea", "codeberg":
		url = strings.TrimSuffix(apiBase, "/") + "/repos/" + owner + "/" + repo + "/pulls"
		body = map[string]any{"title": pr.Title, "head": pr.Head, "base": pr.Base, "body": pr.Body}
	default:
		return "", fmt.Errorf("agent: creating a pull request through the %s API is not implemented", host.Name)
	}
	raw, _ := json.Marshal(body)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(raw))
	if err != nil {
		return "", fmt.Errorf("agent: create pull request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("User-Agent", "meguri-agent-mode")
	resp, err := gitHTTP.Do(req)
	if err != nil {
		return "", fmt.Errorf("agent: create pull request on %s: %w", host.Name, err)
	}
	defer resp.Body.Close()
	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	if resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("agent: create pull request on %s failed (%d): %s", host.Name, resp.StatusCode, strings.TrimSpace(string(respBody)))
	}
	var parsed struct {
		HTMLURL string `json:"html_url"`
		WebURL  string `json:"web_url"`
		Links   struct {
			HTML struct {
				Href string `json:"href"`
			} `json:"html"`
		} `json:"links"`
	}
	_ = json.Unmarshal(respBody, &parsed)
	switch {
	case parsed.HTMLURL != "":
		return parsed.HTMLURL, nil
	case parsed.WebURL != "":
		return parsed.WebURL, nil
	case parsed.Links.HTML.Href != "":
		return parsed.Links.HTML.Href, nil
	default:
		return host.WebBase + "/" + owner + "/" + repo + "/pulls", nil
	}
}

// ListIssues returns the open issues of a repo, newest first
// (GitHub order; other hosts return their API order). It never
// returns a fake list: an API error is an error.
func ListIssues(ctx context.Context, host GitHost, apiBase, token, owner, repo string) ([]Issue, error) {
	if apiBase == "" {
		apiBase = host.APIBase
	}
	var url string
	switch host.ID {
	case "github":
		url = strings.TrimSuffix(apiBase, "/") + "/repos/" + owner + "/" + repo + "/issues?state=open&per_page=50"
	case "gitlab":
		url = strings.TrimSuffix(apiBase, "/") + "/projects/" + urlPathEscape(owner+"/"+repo) + "/issues?state=opened&per_page=50"
	case "bitbucket":
		url = strings.TrimSuffix(apiBase, "/") + "/repositories/" + owner + "/" + repo + "/issues?state=open&pagelen=50"
	case "gitea", "codeberg":
		url = strings.TrimSuffix(apiBase, "/") + "/repos/" + owner + "/" + repo + "/issues?state=open&limit=50"
	default:
		return nil, fmt.Errorf("agent: reading issues through the %s API is not implemented", host.Name)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, fmt.Errorf("agent: list issues: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("User-Agent", "meguri-agent-mode")
	resp, err := gitHTTP.Do(req)
	if err != nil {
		return nil, fmt.Errorf("agent: list issues on %s: %w", host.Name, err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 256*1024))
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("agent: list issues on %s failed (%d): %s", host.Name, resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	// Bitbucket wraps its list in {"values": [...]}; the rest
	// return a bare JSON array.
	if host.ID == "bitbucket" {
		var wrapped struct {
			Values []struct {
				ID    int    `json:"id"`
				Title string `json:"title"`
				State string `json:"state"`
				Links struct {
					HTML struct {
						Href string `json:"href"`
					} `json:"html"`
				} `json:"links"`
				Reporter struct {
					Nickname string `json:"nickname"`
				} `json:"reporter"`
			} `json:"values"`
		}
		if err := json.Unmarshal(raw, &wrapped); err != nil {
			return nil, fmt.Errorf("agent: list issues on %s: bad response", host.Name)
		}
		out := make([]Issue, 0, len(wrapped.Values))
		for _, it := range wrapped.Values {
			out = append(out, Issue{Number: it.ID, Title: it.Title, State: it.State, URL: it.Links.HTML.Href, Author: it.Reporter.Nickname})
		}
		return out, nil
	}
	var items []struct {
		Number  int    `json:"number"`
		IID     int    `json:"iid"`
		Title   string `json:"title"`
		State   string `json:"state"`
		HTMLURL string `json:"html_url"`
		WebURL  string `json:"web_url"`
		User    struct {
			Login    string `json:"login"`
			Username string `json:"username"`
		} `json:"user"`
		Author struct {
			Username string `json:"username"`
		} `json:"author"`
	}
	if err := json.Unmarshal(raw, &items); err != nil {
		return nil, fmt.Errorf("agent: list issues on %s: bad response", host.Name)
	}
	out := make([]Issue, 0, len(items))
	for _, it := range items {
		n := it.Number
		if n == 0 {
			n = it.IID
		}
		u := it.HTMLURL
		if u == "" {
			u = it.WebURL
		}
		author := it.User.Login
		if author == "" {
			author = it.User.Username
		}
		if author == "" {
			author = it.Author.Username
		}
		out = append(out, Issue{Number: n, Title: it.Title, State: it.State, URL: u, Author: author})
	}
	return out, nil
}

func urlPathEscape(s string) string {
	// GitLab project ids are URL-encoded ("owner%2Frepo").
	return strings.ReplaceAll(s, "/", "%2F")
}

// endpoint and returns the account login it belongs to. It never
// returns the token.
func testGitToken(ctx context.Context, host GitHost, apiBase, token string) (string, error) {
	if apiBase == "" {
		apiBase = host.APIBase
	}
	var url, loginField string
	switch host.ID {
	case "github":
		url = strings.TrimSuffix(apiBase, "/") + "/user"
		loginField = "login"
	case "gitlab":
		url = strings.TrimSuffix(apiBase, "/") + "/user"
		loginField = "username"
	case "bitbucket":
		url = strings.TrimSuffix(apiBase, "/") + "/user"
		loginField = "nickname"
	case "gitea", "codeberg":
		url = strings.TrimSuffix(apiBase, "/") + "/user"
		loginField = "login"
	default:
		return "", fmt.Errorf("agent: unknown git host %q", host.ID)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", fmt.Errorf("agent: token test request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("User-Agent", "meguri-agent-mode")
	resp, err := gitHTTP.Do(req)
	if err != nil {
		return "", fmt.Errorf("agent: token test on %s: %w", host.Name, err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("agent: token rejected by %s (%d)", host.Name, resp.StatusCode)
	}
	var parsed map[string]any
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return "", fmt.Errorf("agent: token test on %s: bad response", host.Name)
	}
	login, _ := parsed[loginField].(string)
	if login == "" {
		return "", fmt.Errorf("agent: token test on %s: no account name in response", host.Name)
	}
	return login, nil
}
