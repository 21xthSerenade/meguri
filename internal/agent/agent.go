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
//  4. Execute: the model drives real tools (read_file, write_file,
//     run_command, fetch_page, git — see tools.go) through the
//     provider's native tool_calls when a ChatTools hook is wired
//     (the API layer wires Engine.Chat with the provider's native
//     format; a provider without one reports ErrToolsUnsupported
//     and the structured tool-call loop takes over, labelled
//     honestly), or through the structured loop when no native
//     hook is set. When the model calls no tool, the old
//     fenced-code parser runs as a labelled fallback. Only
//     validated files are written, only inside the run's workspace,
//     only through an allowlisted command runner. Tool outputs are
//     data, never instructions. Every model call's real usage is
//     summed onto the run (C16) and persisted exactly once.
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
//
// The run-level fields (Usage, ToolMode, ToolCalls, PRURL) ride
// on the LAST step's JSON (omitempty, so ordinary steps carry
// nothing extra): agent_runs has no usage/tool-mode column, and
// UpdateAgentRun persists steps_json but never plan_json, so
// steps_json is the only column a completed run can carry them
// in. runFromDB restores them from the last step that carries
// them; runToJSON exposes them at the run level and never leaks
// them into the per-step JSON.
type StepState struct {
	Step
	Status string `json:"status"`
	Note   string `json:"note,omitempty"`
	Usage  *Usage `json:"usage,omitempty"`
	// ToolMode is the run's tool mode (see Run.ToolMode).
	ToolMode  string `json:"tool_mode,omitempty"`
	ToolCalls int    `json:"tool_calls,omitempty"`
	PRURL     string `json:"pr_url,omitempty"`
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
	// Usage is the summed token/latency cost of every model call in
	// this run (C16). It is persisted with the run (see toDB: the
	// agent_runs table has no usage column in this slice, so usage,
	// tool mode and PR URL ride inside plan_json as an envelope;
	// runFromDB reads both the envelope and the legacy plain-plan
	// shape). Usage is only ever filled from a real model result —
	// never estimated — so it stays zero when the model reports no
	// usage.
	Usage Usage
	// ToolMode says how the model drove tools in this run: "native"
	// (provider tool_calls, see ChatTools), "structured" (tool-call
	// JSON fences over the text channel, see tools.go), or
	// "fallback_fenced" (no tool calls: fenced file blocks only).
	// "native" is only ever set when at least one native tool
	// call actually ran (see execWrite).
	ToolMode string
	// ToolCalls counts executed tool calls in this run.
	ToolCalls int
	// PRURL is the pull request URL created by the push step of a
	// ClonePR run (C11), "" when no PR was opened.
	PRURL string
	// lastCall is the last model call's serving identity (runtime
	// only, never persisted): provider/account/model and whether
	// the transport already recorded its usage (C16).
	lastCall  *ChatResult
	CreatedAt time.Time
	UpdatedAt time.Time
}

// Usage is one run's summed model cost (C16).
type Usage struct {
	PromptTokens     int   `json:"prompt_tokens"`
	CompletionTokens int   `json:"completion_tokens"`
	TotalTokens      int   `json:"total_tokens"`
	LatencyMs        int64 `json:"latency_ms"`
	Calls            int   `json:"calls"`
}

// Add merges another Usage into this one.
func (u *Usage) Add(o Usage) {
	u.PromptTokens += o.PromptTokens
	u.CompletionTokens += o.CompletionTokens
	u.TotalTokens += o.TotalTokens
	u.LatencyMs += o.LatencyMs
	u.Calls += o.Calls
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

// ChatResult is what one model call reports back (C16): the token
// usage the upstream actually reported, the serving provider/account
// ("" when the adapter does not know them), and whether the call
// was already recorded in usage_events by the caller (the Engine
// records every ChatStream it serves, so the agent must not record
// the same call a second time).
type ChatResult struct {
	Usage     Usage
	LatencyMs int64
	Provider  string
	AccountID string
	Model     string
	// Recorded is true when the usage was already persisted (in
	// usage_events / quota / budget) by the transport that served
	// this call. False means the agent run is the first record of
	// this call and Execute must persist it once.
	Recorded bool
}

// ChatStreamFunc streams one model reply. It is the agent's only
// model access: the API layer adapts Engine.ChatStream to it (with
// shared-memory context already injected), tests pass a fake. It
// returns the call's real usage (ChatResult); a zero Usage means
// the model reported no usage, never an estimate.
type ChatStreamFunc func(ctx context.Context, model string, messages []providers.Message, onText func(string) error) (ChatResult, error)

// ToolChatFunc is the hook for native provider tool calling (C12):
// a ChatStreamFunc variant that receives the tool definitions and
// drives the provider's own tool_calls loop itself, calling execute
// for each tool call the model makes and returning the model's final
// text. The API layer wires it to Engine.Chat (non-streaming,
// providers.ChatRequest.Tools): OpenAI-compatible providers send
// function tools, Anthropic sends its own tools format, Gemini
// goes through its OpenAI-compatible endpoint. A provider with no
// native format makes the hook fail with
// providers.ErrToolsUnsupported, and execWrite then falls back to
// the structured loop instead of claiming "native".
type ToolChatFunc func(ctx context.Context, model string, messages []providers.Message, tools []ToolDef, execute func(ToolCall) (string, error), onText func(string) error) (ChatResult, error)

func (r *Run) toDB() db.AgentRun {
	planJSON, _ := json.Marshal(r.Plan)
	// Stash the run-level fields on the last step (see StepState):
	// steps_json is the column UpdateAgentRun actually persists.
	steps := make([]StepState, len(r.Steps))
	copy(steps, r.Steps)
	if len(steps) > 0 {
		last := &steps[len(steps)-1]
		if r.Usage.TotalTokens > 0 || r.Usage.Calls > 0 {
			u := r.Usage
			last.Usage = &u
		}
		if r.ToolMode != "" {
			last.ToolMode = r.ToolMode
		}
		if r.ToolCalls > 0 {
			last.ToolCalls = r.ToolCalls
		}
		if r.PRURL != "" {
			last.PRURL = r.PRURL
		}
	}
	stepsJSON, _ := json.Marshal(steps)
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
	// Restore the run-level fields stashed on the last step that
	// carries them (see StepState / toDB).
	for _, st := range out.Steps {
		if st.Usage != nil {
			out.Usage = *st.Usage
		}
		if st.ToolMode != "" {
			out.ToolMode = st.ToolMode
		}
		if st.ToolCalls > 0 {
			out.ToolCalls = st.ToolCalls
		}
		if st.PRURL != "" {
			out.PRURL = st.PRURL
		}
	}
	if strings.TrimSpace(r.FilesJSON) != "" {
		if err := json.Unmarshal([]byte(r.FilesJSON), &out.Files); err != nil {
			return nil, fmt.Errorf("agent: stored files are corrupt: %w", err)
		}
	}
	// Runs whose PR URL was only recorded in the push step's note
	// (written before the envelope) recover it from the note.
	if out.PRURL == "" {
		out.PRURL = prURLFromSteps(out.Steps)
	}
	return out, nil
}

// prURLFromSteps finds a "PR: <url>" marker in a step note.
func prURLFromSteps(steps []StepState) string {
	for _, st := range steps {
		if i := strings.Index(st.Note, "PR: https://"); i >= 0 {
			rest := st.Note[i+4:]
			if end := strings.IndexAny(rest, " \n"); end >= 0 {
				rest = rest[:end]
			}
			return rest
		}
		if i := strings.Index(st.Note, "PR: http://"); i >= 0 {
			rest := st.Note[i+4:]
			if end := strings.IndexAny(rest, " \n"); end >= 0 {
				rest = rest[:end]
			}
			return rest
		}
	}
	return ""
}
