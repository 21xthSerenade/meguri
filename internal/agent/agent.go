// Package agent is Meguri v0.3.0 Agent Mode (GOAL.md, mandatory).
//
// Architecture (agent-architecture-patterns: Plan-and-Execute — the
// path is knowable up front, so plan once, execute steps, no
// re-planning unless a step fails):
//
//  1. Detect: the prompt is classified by intent keywords (ID/EN/JA,
//     mirroring the Meguri Mobile Mockup's isAgentIntent). Agent Mode
//     turns on automatically from intent; a manual per-chat toggle
//     can force it on or off.
//  2. Plan: a deterministic plan is built from the intent kind —
//     never from free model text, so an injected instruction cannot
//     smuggle in a new step (prompt-injection-defense: the model
//     proposes, the system disposes).
//  3. Permission: nothing irreversible runs before the user allows
//     it. Writes, commands and push/merge/publish are separate gates:
//     an execute permission covers local writes + allowlisted
//     commands; push needs a second, explicit push permission.
//  4. Execute: the model drafts file contents as fenced code blocks
//     over the normal streaming chat (SSE, with shared-memory context
//     injected by the API layer); only validated blocks are written,
//     only inside the run's workspace, only through an allowlisted
//     command runner. Tool outputs are data, never instructions.
//
// Local-first: the workspace lives under the Meguri data directory
// (<data>/agent-workspace/<run-id>/), Git tokens are encrypted at
// rest with the device key, and the server only ever serves
// localhost. No step ever runs without a recorded permission
// decision in SQLite (internal/db/agent.go).
package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/21xthSerenade/meguri/internal/db"
	"github.com/21xthSerenade/meguri/internal/providers"
)

// RunStatus values. A run is created awaiting_permission and only
// leaves that state through an explicit permission decision.
const (
	StatusAwaitingPermission = "awaiting_permission"
	StatusApproved           = "approved"
	StatusRunning            = "running"
	StatusAwaitingPush       = "awaiting_push"
	StatusCompleted          = "completed"
	StatusDenied             = "denied"
	StatusBlocked            = "blocked"
	StatusFailed             = "failed"
)

// Permission values recorded on a run.
const (
	PermPending     = "pending"
	PermAllowed     = "allowed"
	PermDenied      = "denied"
	PermPushAllowed = "push_allowed"
	PermPushDenied  = "push_denied"
)

// StepStatus values.
const (
	StepPending   = "pending"
	StepRunning   = "running"
	StepDone      = "done"
	StepSkipped   = "skipped"
	StepBlocked   = "blocked"
	StepFailed    = "failed"
	StepAwaitPerm = "awaiting_permission"
)

// StepKind values. "git" steps are the only ones that touch a remote;
// "run" steps only ever run allowlisted commands (see validate.go);
// "fetch" steps only GET one public page the user linked (see
// fetch.go).
const (
	KindRead    = "read"
	KindWrite   = "write"
	KindRun     = "run"
	KindGit     = "git"
	KindPreview = "preview"
	KindSummary = "summary"
	KindFetch   = "fetch"
)

// Agent kinds (intent classification).
const (
	AgentBuildPage  = "build_page"
	AgentBuildGame  = "build_game"
	AgentFixError   = "fix_error"
	AgentEditFile   = "edit_file"
	AgentGitNew     = "git_new_project"
	AgentGitClonePR = "git_clone_pr"
	AgentRunCommand = "run_command"
	AgentGeneric    = "generic"
)

// Step is one planned action. NeedsPermission marks steps that must
// not run before the user allows it; Irreversible marks steps that
// need the second (push) gate. Title is the Indonesian display text
// (the mockup's language); TitleKey is the i18n dictionary key the
// UI translates it through (EN/ID/JA) — the key wins when present,
// Title stays as the fallback for old stored runs.
type Step struct {
	Title           string `json:"title"`
	TitleKey        string `json:"title_key,omitempty"`
	Detail          string `json:"detail"`
	Kind            string `json:"kind"`
	NeedsPermission bool   `json:"needs_permission"`
	Irreversible    bool   `json:"irreversible"`
}

// StepState is a Step plus its execution state.
type StepState struct {
	Step
	Status string `json:"status"`
	Note   string `json:"note,omitempty"`
}

// Plan is the deterministic plan for one run.
type Plan struct {
	Kind  string `json:"kind"`
	Title string `json:"title"`
	// TitleKey is the i18n key for Title (see Step.TitleKey).
	TitleKey string `json:"title_key,omitempty"`
	Steps    []Step `json:"steps"`
	// GateAt is the index of the first irreversible (push/publish)
	// step, or -1 when the plan has none.
	GateAt       int    `json:"gate_at"`
	WriteSummary string `json:"write_summary"`
	CmdSummary   string `json:"cmd_summary"`
}

// WrittenFile is one file the executor wrote into the workspace.
type WrittenFile struct {
	Path string `json:"path"`
	Size int64  `json:"size"`
}

// Run is one Agent Mode task, persisted in agent_runs.
type Run struct {
	ID            string
	ChatID        string
	Kind          string
	Title         string
	Prompt        string
	Model         string
	GitHost       string
	AutoActivated bool
	Suspicious    bool
	Status        string
	Permission    string
	Plan          Plan
	Steps         []StepState
	Files         []WrittenFile
	Result        string
	Error         string
	CreatedAt     time.Time
	UpdatedAt     time.Time
}

// Detection is the result of classifying one prompt.
type Detection struct {
	Agent   bool   `json:"agent"`
	Kind    string `json:"kind"`
	GitHost string `json:"git_host,omitempty"`
	Auto    bool   `json:"auto"`
	Manual  bool   `json:"manual"`
	// Suspicious is true when the prompt looks like a prompt-injection
	// attempt (see ScanSuspicious). Auto-activation is disabled then:
	// the user must turn Agent Mode on manually for that chat.
	Suspicious bool   `json:"suspicious"`
	Reason     string `json:"reason"`
}

// ChatStreamFunc streams one model reply. It is the agent's only
// model access: the API layer adapts Engine.ChatStream to it (with
// shared-memory context already injected), tests pass a fake.
type ChatStreamFunc func(ctx context.Context, model string, messages []providers.Message, onText func(string) error) error

func (r *Run) toDB() db.AgentRun {
	planJSON, _ := json.Marshal(r.Plan)
	stepsJSON, _ := json.Marshal(r.Steps)
	filesJSON, _ := json.Marshal(r.Files)
	if filesJSON == nil {
		filesJSON = []byte("[]")
	}
	return db.AgentRun{
		ID: r.ID, ChatID: r.ChatID, Kind: r.Kind, Title: r.Title,
		Prompt: r.Prompt, Model: r.Model, GitHost: r.GitHost,
		AutoActivated: r.AutoActivated, Suspicious: r.Suspicious,
		Status: r.Status, Permission: r.Permission,
		PlanJSON: string(planJSON), StepsJSON: string(stepsJSON),
		FilesJSON: string(filesJSON), Result: r.Result, Error: r.Error,
		CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
	}
}

func runFromDB(r db.AgentRun) (*Run, error) {
	out := &Run{
		ID: r.ID, ChatID: r.ChatID, Kind: r.Kind, Title: r.Title,
		Prompt: r.Prompt, Model: r.Model, GitHost: r.GitHost,
		AutoActivated: r.AutoActivated, Suspicious: r.Suspicious,
		Status: r.Status, Permission: r.Permission,
		Result: r.Result, Error: r.Error,
		CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
	}
	if err := json.Unmarshal([]byte(r.PlanJSON), &out.Plan); err != nil {
		return nil, fmt.Errorf("agent: stored plan is corrupt: %w", err)
	}
	if err := json.Unmarshal([]byte(r.StepsJSON), &out.Steps); err != nil {
		return nil, fmt.Errorf("agent: stored steps are corrupt: %w", err)
	}
	if strings.TrimSpace(r.FilesJSON) != "" {
		if err := json.Unmarshal([]byte(r.FilesJSON), &out.Files); err != nil {
			return nil, fmt.Errorf("agent: stored files are corrupt: %w", err)
		}
	}
	return out, nil
}
