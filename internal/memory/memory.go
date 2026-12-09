// Package memory is Meguri's shared memory: facts the user has saved,
// owned by the app (not by one chat). The front AI chats and writes
// memory; a separate back/keeper AI tidies, corrects and dedupes it.
//
// Storage is SQLite (migration 0005_memory.sql), one local file, and
// the app starts empty: no sample memories are ever seeded. Nothing
// is hard-deleted: a memory is only superseded or archived, and every
// change is written to memory_events so the user can review what the
// keeper did.
//
// Retrieval is hybrid keyword + recency + importance, under a hard
// token budget (default 800 tokens, ~chars/4). Three tiers in spirit
// (raw -> summary -> fact) live in one table: kind distinguishes
// facts, preferences, projects, people and decisions.
package memory

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/21xthSerenade/meguri/internal/db"
)

// Kinds, sources and statuses are closed sets; the API validates
// against them and the store rejects anything outside them.
var (
	ValidKinds    = []string{"fact", "preference", "project", "person", "decision"}
	ValidSources  = []string{"user", "front", "keeper", "import"}
	ValidStatuses = []string{"active", "superseded", "archived"}
	ValidActors   = []string{"user", "front", "keeper", "system"}
)

// ProposalActions are the memory_events actions that are keeper /
// front-AI proposals: unreviewed (reviewed=0) until the user
// approves or rejects them. Ordinary create/update/archive events
// are NOT proposals and must never appear in the review queue (C2).
var ProposalActions = []string{"propose_create", "propose_merge", "propose_correct", "propose_archive"}

// IsProposalAction reports whether an event action is a proposal
// awaiting user review.
func IsProposalAction(action string) bool {
	for _, a := range ProposalActions {
		if a == action {
			return true
		}
	}
	return false
}

// NormalizeImportance converts an importance value to the canonical
// 0-1 scale. Values in [0, 1] pass through unchanged; values in
// (1, 5] are the UI's 1-5 slider scale and map linearly onto 0-1
// (1 -> 0, 3 -> 0.5, 5 -> 1). Anything else is rejected.
func NormalizeImportance(v float64) (float64, error) {
	if v >= 0 && v <= 1 {
		return v, nil
	}
	if v > 1 && v <= 5 {
		return (v - 1) / 4, nil
	}
	return 0, fmt.Errorf("memory: importance must be between 0 and 1, or 1 and 5 on the UI scale")
}

// NormalizeImportanceJSON converts one raw JSON importance value to
// the canonical 0-1 scale. A JSON integer literal (what the UI sends:
// parseInt of a 1-5 slider, and save-to-memory's literal 3) is read
// on the 1-5 scale, so 1 means least important (0.0). A JSON decimal
// (0.5, 1.0) is read on the 0-1 scale, so 1.0 means most important.
// The two scales are only distinguishable by the literal, which is
// why this takes the raw JSON instead of a float64.
func NormalizeImportanceJSON(raw json.RawMessage) (float64, error) {
	s := strings.TrimSpace(string(raw))
	if s == "" || s == "null" {
		return 0, errors.New("memory: importance must not be null")
	}
	if strings.ContainsAny(s, ".eE") {
		v, err := strconv.ParseFloat(s, 64)
		if err != nil {
			return 0, fmt.Errorf("memory: importance %q is not a number", s)
		}
		if v < 0 || v > 1 {
			return 0, errors.New("memory: importance must be between 0 and 1")
		}
		return v, nil
	}
	n, err := strconv.Atoi(s)
	if err != nil {
		return 0, fmt.Errorf("memory: importance %q is not a number", s)
	}
	if n < 0 || n > 5 {
		return 0, errors.New("memory: importance must be between 0 and 1, or 1 and 5 on the UI scale")
	}
	if n == 0 {
		return 0, nil
	}
	return float64(n-1) / 4, nil
}

// MaxContentChars caps one memory: long-term facts stay short and the
// context budget stays meaningful.
const MaxContentChars = 4000

// DefaultContextBudgetTokens is the hard token budget for retrieved
// context injected into a chat (GOAL.md: token budget for retrieved
// context). Tokens are estimated as chars/4.
const DefaultContextBudgetTokens = 800

// Memory is one saved fact (row in memories).
type Memory struct {
	ID           string    `json:"id"`
	Kind         string    `json:"kind"`
	Content      string    `json:"content"`
	Source       string    `json:"source"`
	SourceDetail string    `json:"source_detail"`
	Importance   float64   `json:"importance"`
	Pinned       bool      `json:"pinned"`
	Status       string    `json:"status"`
	LastAccessed time.Time `json:"last_accessed_at,omitempty"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
}

// MemoryEvent is one entry in the edit log (row in memory_events).
// Keeper mistakes are visible here and user-reviewable: proposals the
// keeper LLM makes are stored with Reviewed=false and are never
// applied until the user approves them.
type MemoryEvent struct {
	ID         int64     `json:"id"`
	MemoryID   string    `json:"memory_id"`
	Action     string    `json:"action"`
	Actor      string    `json:"actor"`
	BeforeText string    `json:"before_text"`
	AfterText  string    `json:"after_text"`
	Reason     string    `json:"reason"`
	Reviewed   bool      `json:"reviewed"`
	CreatedAt  time.Time `json:"created_at"`
}

// KeeperRun is one keeper pass (row in keeper_runs). Model is the
// model that actually served the run (after rotation); Attempts is
// how many models were tried (1 when the first one worked).
type KeeperRun struct {
	ID         string    `json:"id"`
	Mode       string    `json:"mode"`
	Model      string    `json:"model"`
	Status     string    `json:"status"`
	Merged     int       `json:"merged"`
	Superseded int       `json:"superseded"`
	Proposals  int       `json:"proposals"`
	Archived   int       `json:"archived"`
	Attempts   int       `json:"attempts"`
	Error      string    `json:"error,omitempty"`
	StartedAt  time.Time `json:"started_at"`
	FinishedAt time.Time `json:"finished_at"`
}

// Store is the memory repository over a *db.DB. All methods take a
// context and return wrapped errors; the store holds no business
// rules beyond validation and ranking.
type Store struct {
	db *db.DB
}

// NewStore builds a Store over database.
func NewStore(database *db.DB) *Store { return &Store{db: database} }

// DB exposes the underlying database for the Service.
func (s *Store) DB() *db.DB { return s.db }

func newID(prefix string) string {
	b := make([]byte, 12)
	_, _ = rand.Read(b)
	return prefix + hex.EncodeToString(b)
}

func validKind(kind string) bool {
	for _, k := range ValidKinds {
		if k == kind {
			return true
		}
	}
	return false
}

func validSource(source string) bool {
	for _, k := range ValidSources {
		if k == source {
			return true
		}
	}
	return false
}

func validStatus(status string) bool {
	for _, k := range ValidStatuses {
		if k == status {
			return true
		}
	}
	return false
}

// actorFor maps a memory source to an event actor. "import" has no
// actor of its own, so it is logged as system.
func actorFor(source string) string {
	switch source {
	case "user", "front", "keeper":
		return source
	default:
		return "system"
	}
}

// Validate checks a memory's writable fields.
func Validate(m Memory) error {
	if !validKind(m.Kind) {
		return fmt.Errorf("memory: kind must be one of %s", strings.Join(ValidKinds, ", "))
	}
	if strings.TrimSpace(m.Content) == "" {
		return errors.New("memory: content must not be empty")
	}
	if len([]rune(m.Content)) > MaxContentChars {
		return fmt.Errorf("memory: content must be at most %d characters", MaxContentChars)
	}
	if m.Importance < 0 || m.Importance > 1 {
		return errors.New("memory: importance must be between 0 and 1")
	}
	if m.Source != "" && !validSource(m.Source) {
		return fmt.Errorf("memory: source must be one of %s", strings.Join(ValidSources, ", "))
	}
	if m.Status != "" && !validStatus(m.Status) {
		return fmt.Errorf("memory: status must be one of %s", strings.Join(ValidStatuses, ", "))
	}
	return nil
}

// Create inserts a memory and logs a create event. Empty Kind,
// Source and Status default to fact / user / active; Importance
// defaults to 0.5 when the caller leaves it at 0 and does not set
// it explicitly (callers that want 0 must use Update after create).
func (s *Store) Create(ctx context.Context, m Memory) (Memory, error) {
	if m.Kind == "" {
		m.Kind = "fact"
	}
	if m.Source == "" {
		m.Source = "user"
	}
	if m.Status == "" {
		m.Status = "active"
	}
	if err := Validate(m); err != nil {
		return Memory{}, err
	}
	m.ID = newID("mem_")
	now := time.Now().UTC()
	m.CreatedAt, m.UpdatedAt = now, now
	_, err := s.db.SQL().ExecContext(ctx, `
		INSERT INTO memories (id, kind, content, source, source_detail, importance, pinned, status, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		m.ID, m.Kind, m.Content, m.Source, m.SourceDetail, m.Importance, boolToInt(m.Pinned), m.Status,
		m.CreatedAt.Format(time.RFC3339), m.UpdatedAt.Format(time.RFC3339))
	if err != nil {
		return Memory{}, fmt.Errorf("memory: create: %w", err)
	}
	_, _ = s.LogEvent(ctx, MemoryEvent{
		MemoryID: m.ID, Action: "create", Actor: actorFor(m.Source),
		AfterText: m.Content, Reason: "created",
	})
	return m, nil
}

// Get returns one memory by id.
func (s *Store) Get(ctx context.Context, id string) (Memory, error) {
	var m Memory
	var pinned int
	var created, updated, accessed string
	err := s.db.SQL().QueryRowContext(ctx, `
		SELECT id, kind, content, source, source_detail, importance, pinned, status,
		       last_accessed_at, created_at, updated_at
		FROM memories WHERE id = ?`, id).Scan(
		&m.ID, &m.Kind, &m.Content, &m.Source, &m.SourceDetail, &m.Importance,
		&pinned, &m.Status, &accessed, &created, &updated)
	if err != nil {
		return Memory{}, fmt.Errorf("memory: get %q: %w", id, err)
	}
	m.Pinned = pinned != 0
	m.CreatedAt = parseTime(created)
	m.UpdatedAt = parseTime(updated)
	m.LastAccessed = parseTime(accessed)
	return m, nil
}

// ListFilter narrows List: empty Kind/Status means no filter.
type ListFilter struct {
	Kind   string
	Status string
	Limit  int
}

// List returns memories, newest first. Limit is clamped to 1..200
// (default 50).
func (s *Store) List(ctx context.Context, f ListFilter) ([]Memory, error) {
	limit := f.Limit
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	var args []any
	where := "WHERE 1=1"
	if f.Kind != "" {
		if !validKind(f.Kind) {
			return nil, fmt.Errorf("memory: unknown kind %q", f.Kind)
		}
		where += " AND kind = ?"
		args = append(args, f.Kind)
	}
	if f.Status != "" {
		if !validStatus(f.Status) {
			return nil, fmt.Errorf("memory: unknown status %q", f.Status)
		}
		where += " AND status = ?"
		args = append(args, f.Status)
	}
	args = append(args, limit)
	rows, err := s.db.SQL().QueryContext(ctx, `
		SELECT id, kind, content, source, source_detail, importance, pinned, status,
		       last_accessed_at, created_at, updated_at
		FROM memories `+where+` ORDER BY created_at DESC, id DESC LIMIT ?`, args...)
	if err != nil {
		return nil, fmt.Errorf("memory: list: %w", err)
	}
	defer rows.Close()
	return scanMemories(rows)
}

// Patch carries the optional fields of an update; nil means "leave".
type Patch struct {
	Content    *string
	Kind       *string
	Importance *float64
	Pinned     *bool
	Status     *string
}

// Update applies a patch, logs an update event with before/after
// content, and returns the updated memory plus the pre-update copy.
func (s *Store) Update(ctx context.Context, id string, p Patch, actor, reason string) (Memory, Memory, error) {
	before, err := s.Get(ctx, id)
	if err != nil {
		return Memory{}, Memory{}, err
	}
	after := before
	if p.Content != nil {
		after.Content = *p.Content
	}
	if p.Kind != nil {
		after.Kind = *p.Kind
	}
	if p.Importance != nil {
		after.Importance = *p.Importance
	}
	if p.Pinned != nil {
		after.Pinned = *p.Pinned
	}
	if p.Status != nil {
		after.Status = *p.Status
	}
	if err := Validate(after); err != nil {
		return Memory{}, Memory{}, err
	}
	after.UpdatedAt = time.Now().UTC()
	_, err = s.db.SQL().ExecContext(ctx, `
		UPDATE memories SET kind = ?, content = ?, importance = ?, pinned = ?, status = ?, updated_at = ?
		WHERE id = ?`,
		after.Kind, after.Content, after.Importance, boolToInt(after.Pinned), after.Status,
		after.UpdatedAt.Format(time.RFC3339), id)
	if err != nil {
		return Memory{}, Memory{}, fmt.Errorf("memory: update %q: %w", id, err)
	}
	if actor == "" {
		actor = "user"
	}
	if reason == "" {
		reason = "updated"
	}
	_, _ = s.LogEvent(ctx, MemoryEvent{
		MemoryID: id, Action: "update", Actor: actor,
		BeforeText: before.Content, AfterText: after.Content, Reason: reason,
	})
	return after, before, nil
}

// Archive soft-deletes a memory: status becomes archived, the row
// stays, and the event log records it. Memories are never
// hard-deleted.
func (s *Store) Archive(ctx context.Context, id, actor, reason string) (Memory, error) {
	after, _, err := s.Update(ctx, id, Patch{Status: strPtr("archived")}, actor, reason)
	if err != nil {
		return Memory{}, err
	}
	if actor == "" {
		actor = "user"
	}
	if reason == "" {
		reason = "archived"
	}
	_, _ = s.LogEvent(ctx, MemoryEvent{
		MemoryID: id, Action: "archive", Actor: actor, Reason: reason,
	})
	return after, nil
}

// BulkArchive archives every memory with the given status (and,
// when kind is non-empty, only that kind), returning the archived
// ids. This is bulk-ARCHIVE, never bulk-delete: rows stay in the
// table with status archived and each one gets its own archive
// event, so the user can list and review them afterwards (C9).
func (s *Store) BulkArchive(ctx context.Context, fromStatus, kind string) ([]string, error) {
	if fromStatus == "" {
		fromStatus = "active"
	}
	if !validStatus(fromStatus) {
		return nil, fmt.Errorf("memory: unknown status %q", fromStatus)
	}
	if kind != "" && !validKind(kind) {
		return nil, fmt.Errorf("memory: unknown kind %q", kind)
	}
	targets, err := s.List(ctx, ListFilter{Kind: kind, Status: fromStatus, Limit: 200})
	if err != nil {
		return nil, err
	}
	ids := []string{}
	for _, m := range targets {
		if _, err := s.Archive(ctx, m.ID, "user", "bulk archive"); err != nil {
			return ids, fmt.Errorf("memory: bulk archive %q: %w", m.ID, err)
		}
		ids = append(ids, m.ID)
	}
	// List is capped at 200 rows; archive in batches until nothing
	// with that status is left (bounded: 50 batches is far above
	// any real memory store).
	for len(targets) == 200 && len(ids) < 10000 {
		targets, err = s.List(ctx, ListFilter{Kind: kind, Status: fromStatus, Limit: 200})
		if err != nil {
			return ids, err
		}
		if len(targets) == 0 {
			break
		}
		for _, m := range targets {
			if _, err := s.Archive(ctx, m.ID, "user", "bulk archive"); err != nil {
				return ids, fmt.Errorf("memory: bulk archive %q: %w", m.ID, err)
			}
			ids = append(ids, m.ID)
		}
	}
	return ids, nil
}

// Supersede marks a memory superseded by another one (the keeper's
// dedupe outcome), logs a supersede event, and never deletes the row.
func (s *Store) Supersede(ctx context.Context, id, actor, reason string) (Memory, error) {
	after, _, err := s.Update(ctx, id, Patch{Status: strPtr("superseded")}, actor, reason)
	if err != nil {
		return Memory{}, err
	}
	if actor == "" {
		actor = "keeper"
	}
	if reason == "" {
		reason = "superseded"
	}
	_, _ = s.LogEvent(ctx, MemoryEvent{
		MemoryID: id, Action: "supersede", Actor: actor, Reason: reason,
	})
	return after, nil
}

// Search ranks active memories for a query: keyword token matches
// first, then importance, then recency. Pinned memories always come
// first. Memories that match no token are still returned (ranked by
// importance/recency) when the query is empty; for a non-empty query
// only matching memories are returned. Returned memories get their
// last_accessed_at refreshed (best effort) so the keeper's stale
// rule can tell "never accessed" from "accessed long ago".
func (s *Store) Search(ctx context.Context, query string, limit int) ([]Memory, error) {
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	all, err := s.List(ctx, ListFilter{Status: "active", Limit: 200})
	if err != nil {
		return nil, err
	}
	tokens := tokenize(query)
	type scored struct {
		m     Memory
		score float64
	}
	var ranked []scored
	now := time.Now()
	for _, m := range all {
		matched := 0
		if len(tokens) > 0 {
			hay := tokenize(m.Content + " " + m.Kind)
			set := make(map[string]bool, len(hay))
			for _, t := range hay {
				set[t] = true
			}
			for _, t := range tokens {
				if set[t] {
					matched++
				}
			}
			if matched == 0 {
				continue
			}
		}
		// Hybrid score: keyword hits dominate, importance next,
		// recency (linear decay over 90 days) breaks ties.
		ageDays := now.Sub(m.UpdatedAt).Hours() / 24
		recency := 0.0
		if ageDays < 90 {
			recency = (90 - ageDays) / 90
		}
		score := float64(matched)*10 + m.Importance*2 + recency
		ranked = append(ranked, scored{m: m, score: score})
	}
	sort.SliceStable(ranked, func(i, j int) bool {
		if ranked[i].m.Pinned != ranked[j].m.Pinned {
			return ranked[i].m.Pinned
		}
		if ranked[i].score != ranked[j].score {
			return ranked[i].score > ranked[j].score
		}
		return ranked[i].m.UpdatedAt.After(ranked[j].m.UpdatedAt)
	})
	out := make([]Memory, 0, limit)
	for i, r := range ranked {
		if i >= limit {
			break
		}
		out = append(out, r.m)
	}
	if len(out) > 0 {
		_, _ = s.touchAccessed(ctx, out)
	}
	return out, nil
}

// touchAccessed refreshes last_accessed_at for the given memories.
func (s *Store) touchAccessed(ctx context.Context, ms []Memory) (int64, error) {
	now := time.Now().UTC().Format(time.RFC3339)
	var total int64
	for _, m := range ms {
		res, err := s.db.SQL().ExecContext(ctx,
			`UPDATE memories SET last_accessed_at = ? WHERE id = ?`, now, m.ID)
		if err != nil {
			return total, err
		}
		n, _ := res.RowsAffected()
		total += n
	}
	return total, nil
}

// LogEvent appends one row to the edit log and returns its id.
func (s *Store) LogEvent(ctx context.Context, ev MemoryEvent) (int64, error) {
	if ev.Action == "" {
		return 0, errors.New("memory: event action is required")
	}
	if ev.Actor == "" {
		ev.Actor = "system"
	}
	res, err := s.db.SQL().ExecContext(ctx, `
		INSERT INTO memory_events (memory_id, action, actor, before_text, after_text, reason, reviewed, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		ev.MemoryID, ev.Action, ev.Actor, ev.BeforeText, ev.AfterText, ev.Reason,
		boolToInt(ev.Reviewed), time.Now().UTC().Format(time.RFC3339))
	if err != nil {
		return 0, fmt.Errorf("memory: log event: %w", err)
	}
	id, _ := res.LastInsertId()
	return id, nil
}

// GetEvent returns one event by id.
func (s *Store) GetEvent(ctx context.Context, id int64) (MemoryEvent, error) {
	var ev MemoryEvent
	var reviewed int
	var created string
	err := s.db.SQL().QueryRowContext(ctx, `
		SELECT id, memory_id, action, actor, before_text, after_text, reason, reviewed, created_at
		FROM memory_events WHERE id = ?`, id).Scan(
		&ev.ID, &ev.MemoryID, &ev.Action, &ev.Actor, &ev.BeforeText, &ev.AfterText,
		&ev.Reason, &reviewed, &created)
	if err != nil {
		return MemoryEvent{}, fmt.Errorf("memory: get event %d: %w", id, err)
	}
	ev.Reviewed = reviewed != 0
	ev.CreatedAt = parseTime(created)
	return ev, nil
}

// ListEvents returns the newest events first. Limit clamps to 1..200
// (default 50).
func (s *Store) ListEvents(ctx context.Context, limit int) ([]MemoryEvent, error) {
	return s.ListEventsFiltered(ctx, ListEventsFilter{Limit: limit})
}

// ListEventsFilter narrows ListEventsFiltered: Actions restricts to
// those actions (empty means all); Reviewed, when non-nil, restricts
// to reviewed (true) or unreviewed (false) events.
type ListEventsFilter struct {
	Actions  []string
	Reviewed *bool
	Limit    int
}

// ListEventsFiltered returns the newest events first, optionally
// filtered by action and reviewed flag. The review queue is
// Actions=ProposalActions + Reviewed=false: ordinary create/update/
// archive events never match it (C2).
func (s *Store) ListEventsFiltered(ctx context.Context, f ListEventsFilter) ([]MemoryEvent, error) {
	limit := f.Limit
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	var args []any
	where := "WHERE 1=1"
	if len(f.Actions) > 0 {
		placeholders := make([]string, len(f.Actions))
		for i, a := range f.Actions {
			placeholders[i] = "?"
			args = append(args, a)
		}
		where += " AND action IN (" + strings.Join(placeholders, ", ") + ")"
	}
	if f.Reviewed != nil {
		where += " AND reviewed = ?"
		args = append(args, boolToInt(*f.Reviewed))
	}
	args = append(args, limit)
	rows, err := s.db.SQL().QueryContext(ctx, `
		SELECT id, memory_id, action, actor, before_text, after_text, reason, reviewed, created_at
		FROM memory_events `+where+` ORDER BY id DESC LIMIT ?`, args...)
	if err != nil {
		return nil, fmt.Errorf("memory: list events: %w", err)
	}
	defer rows.Close()
	out := []MemoryEvent{}
	for rows.Next() {
		var ev MemoryEvent
		var reviewed int
		var created string
		if err := rows.Scan(&ev.ID, &ev.MemoryID, &ev.Action, &ev.Actor, &ev.BeforeText,
			&ev.AfterText, &ev.Reason, &reviewed, &created); err != nil {
			return nil, fmt.Errorf("memory: scan event: %w", err)
		}
		ev.Reviewed = reviewed != 0
		ev.CreatedAt = parseTime(created)
		out = append(out, ev)
	}
	return out, rows.Err()
}

// MarkEventReviewed sets an event's reviewed flag.
func (s *Store) MarkEventReviewed(ctx context.Context, id int64, reviewed bool) error {
	res, err := s.db.SQL().ExecContext(ctx,
		`UPDATE memory_events SET reviewed = ? WHERE id = ?`, boolToInt(reviewed), id)
	if err != nil {
		return fmt.Errorf("memory: mark event %d reviewed: %w", id, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("memory: mark event %d reviewed: %w", id, err)
	}
	if n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// RecordKeeperRun persists a finished keeper run, including how
// many memories it archived (migration 0010).
func (s *Store) RecordKeeperRun(ctx context.Context, run KeeperRun) error {
	if run.ID == "" {
		run.ID = newID("kr_")
	}
	_, err := s.db.SQL().ExecContext(ctx, `
		INSERT INTO keeper_runs (id, mode, model, status, merged, superseded, proposals, archived, attempts, error, started_at, finished_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		run.ID, run.Mode, run.Model, run.Status, run.Merged, run.Superseded, run.Proposals, run.Archived, run.Attempts, run.Error,
		run.StartedAt.Format(time.RFC3339), run.FinishedAt.Format(time.RFC3339))
	if err != nil {
		return fmt.Errorf("memory: record keeper run: %w", err)
	}
	return nil
}

// ListKeeperRuns returns keeper runs, newest first. Limit clamps to
// 1..200 (default 50).
func (s *Store) ListKeeperRuns(ctx context.Context, limit int) ([]KeeperRun, error) {
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	rows, err := s.db.SQL().QueryContext(ctx, `
		SELECT id, mode, model, status, merged, superseded, proposals, archived, attempts, error, started_at, finished_at
		FROM keeper_runs ORDER BY started_at DESC, id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, fmt.Errorf("memory: list keeper runs: %w", err)
	}
	defer rows.Close()
	out := []KeeperRun{}
	for rows.Next() {
		var run KeeperRun
		var started, finished string
		if err := rows.Scan(&run.ID, &run.Mode, &run.Model, &run.Status, &run.Merged,
			&run.Superseded, &run.Proposals, &run.Archived, &run.Attempts, &run.Error, &started, &finished); err != nil {
			return nil, fmt.Errorf("memory: scan keeper run: %w", err)
		}
		run.StartedAt = parseTime(started)
		run.FinishedAt = parseTime(finished)
		out = append(out, run)
	}
	return out, rows.Err()
}

// Export returns every memory (any status) for export, newest
// first. Unlike List it has no 200-row cap: an export must be
// complete.
func (s *Store) Export(ctx context.Context) ([]Memory, error) {
	rows, err := s.db.SQL().QueryContext(ctx, `
		SELECT id, kind, content, source, source_detail, importance, pinned, status,
		       last_accessed_at, created_at, updated_at
		FROM memories ORDER BY created_at DESC, id DESC`)
	if err != nil {
		return nil, fmt.Errorf("memory: export: %w", err)
	}
	defer rows.Close()
	return scanMemories(rows)
}

// --- helpers ---

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func parseTime(s string) time.Time {
	if s == "" {
		return time.Time{}
	}
	t, _ := time.Parse(time.RFC3339, s)
	return t
}

func strPtr(s string) *string { return &s }

// tokenize lowercases text and splits on anything that is not a
// letter or digit, dropping one-character tokens (they match noise).
func tokenize(text string) []string {
	var out []string
	var cur strings.Builder
	flush := func() {
		if cur.Len() >= 2 {
			out = append(out, cur.String())
		}
		cur.Reset()
	}
	for _, r := range strings.ToLower(text) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			cur.WriteRune(r)
		} else {
			flush()
		}
	}
	flush()
	return out
}

// tokenSet returns the distinct tokens of a text.
func tokenSet(text string) map[string]bool {
	set := make(map[string]bool)
	for _, t := range tokenize(text) {
		set[t] = true
	}
	return set
}

// jaccard is the token-set Jaccard similarity of two texts.
func jaccard(a, b string) float64 {
	sa, sb := tokenSet(a), tokenSet(b)
	if len(sa) == 0 || len(sb) == 0 {
		return 0
	}
	inter := 0
	for t := range sa {
		if sb[t] {
			inter++
		}
	}
	union := len(sa) + len(sb) - inter
	if union == 0 {
		return 0
	}
	return float64(inter) / float64(union)
}

func scanMemories(rows *sql.Rows) ([]Memory, error) {
	out := []Memory{}
	for rows.Next() {
		var m Memory
		var pinned int
		var created, updated, accessed string
		if err := rows.Scan(&m.ID, &m.Kind, &m.Content, &m.Source, &m.SourceDetail,
			&m.Importance, &pinned, &m.Status, &accessed, &created, &updated); err != nil {
			return nil, fmt.Errorf("memory: scan memory: %w", err)
		}
		m.Pinned = pinned != 0
		m.CreatedAt = parseTime(created)
		m.UpdatedAt = parseTime(updated)
		m.LastAccessed = parseTime(accessed)
		out = append(out, m)
	}
	return out, rows.Err()
}
