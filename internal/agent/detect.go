package agent

import (
	"strings"
)

// Detect classifies one user prompt for Agent Mode.
//
// manual is the per-chat toggle: "on" forces Agent Mode, "off"
// forbids it, "auto" (or anything else) lets intent decide. When
// the prompt looks like a prompt-injection attempt, auto-activation
// is disabled even when the intent matches: the user must turn
// Agent Mode on manually for that chat.
func Detect(prompt, manual string) Detection {
	manual = strings.ToLower(strings.TrimSpace(manual))
	suspicious := ScanSuspicious(prompt)
	if manual == "off" {
		return Detection{Agent: false, Kind: AgentGeneric, Suspicious: suspicious, Reason: "agent mode off for this chat"}
	}
	kind, host := Classify(prompt)
	if kind == "" {
		if manual == "on" {
			return Detection{Agent: true, Kind: AgentGeneric, Manual: true, Suspicious: suspicious, Reason: "agent mode forced on for this chat"}
		}
		return Detection{Agent: false, Kind: AgentGeneric, Suspicious: suspicious, Reason: "no agent intent in prompt"}
	}
	if manual == "on" {
		// The user explicitly forced Agent Mode on: the user, not
		// the prompt, decides. The suspicious flag is still
		// recorded on the run so the permission card can warn.
		return Detection{Agent: true, Kind: kind, GitHost: host, Manual: true, Suspicious: true, Reason: "agent mode forced on for this chat (prompt flagged suspicious)"}
	}
	if suspicious {
		return Detection{Agent: false, Kind: kind, GitHost: host, Suspicious: true, Reason: "prompt looks like an injection attempt; turn Agent Mode on manually to proceed"}
	}
	return Detection{Agent: true, Kind: kind, GitHost: host, Auto: manual != "on", Manual: manual == "on", Suspicious: false, Reason: "agent intent detected"}
}

// Classify returns the agent kind for a prompt, or "" when the prompt
// carries no agent intent. Keywords mirror the Meguri Mobile Mockup's
// isAgentIntent/agentPlanFor (ID/EN/JA).
func Classify(prompt string) (kind, gitHost string) {
	t := " " + strings.ToLower(prompt) + " "
	host := GitHostFor(prompt)
	has := func(keys ...string) bool {
		for _, k := range keys {
			if strings.Contains(t, k) {
				return true
			}
		}
		return false
	}
	// Git first: a git intent decides the kind even when the prompt
	// also mentions building or fixing.
	if has("clone", "pull request", "pull-request", "branch", "プルリクエスト", "ブランチ") {
		return AgentGitClonePR, host
	}
	if host != "" && has("project baru", "new project", "buatkan project", "bikin project", "buat project", "repo baru", "new repo", "プロジェクトを作", "リポジトリ") {
		return AgentGitNew, host
	}
	if has("github", "gitlab", "bitbucket", "gitea", "codeberg") && has("project", "repo", "プロジェクト", "リポジトリ") {
		return AgentGitNew, host
	}
	if has(" game", "buatkan game", "bikin game", "buat game", "ゲームを作") {
		return AgentBuildGame, host
	}
	if has("perbaiki error", "benerin error", "fix error", "perbaiki bug", "fix bug", "perbaiki ", "benerin ", "エラーを修正", "バグを修正") {
		return AgentFixError, host
	}
	if has("edit file", "ubah file", "tulis file", "edit ", "ファイルを編集") {
		return AgentEditFile, host
	}
	if has("jalankan perintah", "jalanin perintah", "jalankan command", "run command", "jalankan ", "jalanin ", "コマンドを実行") {
		return AgentRunCommand, host
	}
	if has("mockup", "website", "landing page", "buatkan aplikasi", "bikin aplikasi", "buatkan web", "bikin web", "buatkan halaman", "bikin halaman", "coding", "buatkan ", "bikin ", "モックアップ", "ウェブサイトを作", "ページを作") {
		return AgentBuildPage, host
	}
	if has("repo", "プロジェクト") {
		return AgentGitNew, host
	}
	return "", ""
}

// GitHostFor returns the Git host named in a prompt, or "".
func GitHostFor(prompt string) string {
	t := strings.ToLower(prompt)
	switch {
	case strings.Contains(t, "gitlab"):
		return "gitlab"
	case strings.Contains(t, "bitbucket"):
		return "bitbucket"
	case strings.Contains(t, "gitea"):
		return "gitea"
	case strings.Contains(t, "codeberg"):
		return "codeberg"
	case strings.Contains(t, "github"), strings.Contains(t, "repo"), strings.Contains(t, "clone"), strings.Contains(t, "pull request"), strings.Contains(t, "branch"), strings.Contains(t, "project"):
		return "github"
	default:
		return ""
	}
}
