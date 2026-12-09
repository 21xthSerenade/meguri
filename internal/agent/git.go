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

// testGitToken checks a token against the host's "who am I"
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
