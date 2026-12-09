package api

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/21xthSerenade/meguri/internal/db"
	"github.com/21xthSerenade/meguri/internal/memory"
)

func mustCreateMemoryAPI(t *testing.T, srv *Server, kind, content string, importance string) string {
	t.Helper()
	body := fmt.Sprintf(`{"kind":%q,"content":%q`, kind, content)
	if importance != "" {
		body += `,"importance":` + importance
	}
	body += `}`
	rec := doReq(t, srv, "127.0.0.1:1", "POST", "/api/v3/memory", body)
	if rec.Code != 201 {
		t.Fatalf("create memory status = %d: %s", rec.Code, rec.Body.String())
	}
	return decodeBody(t, rec)["id"].(string)
}

func getJSON(t *testing.T, srv *Server, path string) (int, map[string]any) {
	t.Helper()
	rec := doReq(t, srv, "127.0.0.1:1", "GET", path, "")
	var out map[string]any
	if err := json.NewDecoder(rec.Body).Decode(&out); err != nil {
		t.Fatalf("GET %s: decode: %v (%s)", path, err, rec.Body.String())
	}
	return rec.Code, out
}

// C1: the UI's 1-5 slider values (and save-to-memory's literal 3)
// no longer 400 — they convert to the 0-1 scale.
func TestMemoryImportanceScale(t *testing.T) {
	srv, _ := testServer(t)
	cases := []struct {
		raw  string
		want float64
	}{
		{"1", 0},
		{"3", 0.5},
		{"5", 1},
		{"0.8", 0.8},
	}
	for _, tc := range cases {
		id := mustCreateMemoryAPI(t, srv, "fact", "importance "+tc.raw, tc.raw)
		_, out := getJSON(t, srv, "/api/v3/memory?status=active&limit=50")
		found := false
		for _, item := range out["memories"].([]any) {
			m := item.(map[string]any)
			if m["id"] == id {
				found = true
				if m["importance"].(float64) != tc.want {
					t.Errorf("importance %s stored as %v, want %v", tc.raw, m["importance"], tc.want)
				}
			}
		}
		if !found {
			t.Errorf("created memory %s not listed", id)
		}
	}
	// Out-of-range values still fail.
	for _, raw := range []string{"6", "-1", "1.5"} {
		rec := doReq(t, srv, "127.0.0.1:1", "POST", "/api/v3/memory",
			`{"kind":"fact","content":"bad importance","importance":`+raw+`}`)
		if rec.Code != 400 {
			t.Errorf("importance %s status = %d, want 400", raw, rec.Code)
		}
	}
	// PATCH with the UI scale works too.
	id := mustCreateMemoryAPI(t, srv, "fact", "patch me", "1")
	rec := doReq(t, srv, "127.0.0.1:1", "PATCH", "/api/v3/memory/"+id, `{"importance":3}`)
	if rec.Code != 200 {
		t.Fatalf("patch status = %d: %s", rec.Code, rec.Body.String())
	}
	if got := decodeBody(t, rec)["importance"].(float64); got != 0.5 {
		t.Fatalf("patched importance = %v, want 0.5", got)
	}
}

// C2: the review queue holds only real keeper proposals; ordinary
// create/edit/archive events never appear, and Approve on a
// non-proposal fails.
func TestMemoryReviewQueue(t *testing.T) {
	srv, _ := testServer(t)
	id := mustCreateMemoryAPI(t, srv, "fact", "Arief likes iced tea with lemon and honey", "3")
	// Ordinary edit: an update event, not a proposal.
	rec := doReq(t, srv, "127.0.0.1:1", "PATCH", "/api/v3/memory/"+id,
		`{"content":"Arief likes iced tea with lemon, honey and mint"}`)
	if rec.Code != 200 {
		t.Fatalf("patch status = %d: %s", rec.Code, rec.Body.String())
	}
	// A real proposal: near-duplicate triggers propose_merge.
	mustCreateMemoryAPI(t, srv, "fact", "Arief likes iced tea with honey and lemon", "5")
	rec = doReq(t, srv, "127.0.0.1:1", "POST", "/api/v3/memory/keeper/run", `{"mode":"rules"}`)
	if rec.Code != 200 {
		t.Fatalf("keeper run status = %d: %s", rec.Code, rec.Body.String())
	}
	_, queue := getJSON(t, srv, "/api/v3/memory/events?proposals_only=true")
	if queue["count"].(float64) != 1 {
		t.Fatalf("review queue = %v, want 1: %v", queue["count"], queue["events"])
	}
	ev := queue["events"].([]any)[0].(map[string]any)
	if ev["action"] != "propose_merge" || ev["reviewed"] != false {
		t.Fatalf("queue event = %v, want unreviewed propose_merge", ev)
	}
	// The full log has the ordinary events too.
	_, all := getJSON(t, srv, "/api/v3/memory/events?limit=50")
	if all["count"].(float64) < 3 {
		t.Fatalf("full log = %v, want >= 3", all["count"])
	}
	// Approve on the ordinary create event fails.
	var createID float64
	for _, item := range all["events"].([]any) {
		e := item.(map[string]any)
		if e["action"] == "create" {
			createID = e["id"].(float64)
			break
		}
	}
	if createID == 0 {
		t.Fatal("no create event in the log")
	}
	rec = doReq(t, srv, "127.0.0.1:1", "POST",
		fmt.Sprintf("/api/v3/memory/events/%d/review", int(createID)),
		`{"reviewed":true,"apply":true}`)
	if rec.Code != 400 || !strings.Contains(rec.Body.String(), "not a proposal") {
		t.Fatalf("approve non-proposal status = %d, want 400 'not a proposal': %s", rec.Code, rec.Body.String())
	}
	// Approve on the real proposal works.
	proposalID := ev["id"].(float64)
	rec = doReq(t, srv, "127.0.0.1:1", "POST",
		fmt.Sprintf("/api/v3/memory/events/%d/review", int(proposalID)),
		`{"reviewed":true,"apply":true}`)
	if rec.Code != 200 {
		t.Fatalf("approve proposal status = %d: %s", rec.Code, rec.Body.String())
	}
}

// C9: bulk archive archives (never deletes) and the archived
// memories stay listable.
func TestMemoryBulkArchive(t *testing.T) {
	srv, _ := testServer(t)
	a := mustCreateMemoryAPI(t, srv, "fact", "bulk one", "3")
	b := mustCreateMemoryAPI(t, srv, "fact", "bulk two", "3")
	c := mustCreateMemoryAPI(t, srv, "fact", "bulk three", "3")
	// Archive one by hand first so the bulk call has a mix.
	rec := doReq(t, srv, "127.0.0.1:1", "DELETE", "/api/v3/memory/"+c, "")
	if rec.Code != 200 {
		t.Fatalf("delete status = %d: %s", rec.Code, rec.Body.String())
	}
	rec = doReq(t, srv, "127.0.0.1:1", "POST", "/api/v3/memory/bulk-archive", `{"status":"active"}`)
	if rec.Code != 200 {
		t.Fatalf("bulk-archive status = %d: %s", rec.Code, rec.Body.String())
	}
	out := decodeBody(t, rec)
	if out["archived"].(float64) != 2 {
		t.Fatalf("archived = %v, want 2 (the already-archived one is not re-counted)", out["archived"])
	}
	ids := out["ids"].([]any)
	if len(ids) != 2 || (ids[0] != a && ids[0] != b) || (ids[1] != a && ids[1] != b) {
		t.Fatalf("archived ids = %v, want %s and %s", ids, a, b)
	}
	// Nothing active is left; all three are listable as archived.
	_, active := getJSON(t, srv, "/api/v3/memory?status=active")
	if active["count"].(float64) != 0 {
		t.Fatalf("active = %v, want 0 after bulk archive", active["count"])
	}
	_, archived := getJSON(t, srv, "/api/v3/memory?status=archived&limit=50")
	if archived["count"].(float64) != 3 {
		t.Fatalf("archived = %v, want 3", archived["count"])
	}
	// Bulk archive by explicit ids archives only those.
	d := mustCreateMemoryAPI(t, srv, "fact", "bulk four", "3")
	mustCreateMemoryAPI(t, srv, "fact", "bulk five", "3")
	rec = doReq(t, srv, "127.0.0.1:1", "POST", "/api/v3/memory/bulk-archive",
		`{"ids":["`+d+`"]}`)
	if rec.Code != 200 || decodeBody(t, rec)["archived"].(float64) != 1 {
		t.Fatalf("bulk-archive by ids status = %d: %s", rec.Code, rec.Body.String())
	}
}

// C6: toggling the LLM keeper on in settings takes effect without
// a restart — the next LLM keeper run uses the wired model.
func TestMemoryKeeperSettingsRewire(t *testing.T) {
	srv, _ := testServer(t)
	// Wire a fake chat model as the keeper provider, like serve3
	// wires the engine.
	srv.Memory.KeeperChatFuncProvider = func(ctx context.Context, st memory.Settings) memory.ChatFunc {
		return func(ctx context.Context, model, prompt string) (string, error) {
			return "[]", nil
		}
	}
	mustCreateMemoryAPI(t, srv, "fact", "Arief likes tea", "3")
	// LLM keeper off by default: run fails honestly.
	rec := doReq(t, srv, "127.0.0.1:1", "POST", "/api/v3/memory/keeper/run", `{"mode":"llm"}`)
	if rec.Code != 400 {
		t.Fatalf("llm keeper before enable status = %d, want 400", rec.Code)
	}
	// Enable it through the settings API — no restart.
	rec = doReq(t, srv, "127.0.0.1:1", "POST", "/api/v3/memory/settings",
		`{"keeper_llm_enabled":true,"keeper_model":"fake-model"}`)
	if rec.Code != 200 {
		t.Fatalf("settings status = %d: %s", rec.Code, rec.Body.String())
	}
	rec = doReq(t, srv, "127.0.0.1:1", "POST", "/api/v3/memory/keeper/run", `{"mode":"llm"}`)
	if rec.Code != 200 {
		t.Fatalf("llm keeper after enable status = %d: %s", rec.Code, rec.Body.String())
	}
	if run := decodeBody(t, rec); run["model"] != "fake-model" {
		t.Fatalf("keeper run model = %v, want fake-model (the newly set model)", run["model"])
	}
	// Disable it again through settings: LLM runs fail once more.
	rec = doReq(t, srv, "127.0.0.1:1", "POST", "/api/v3/memory/settings",
		`{"keeper_llm_enabled":false}`)
	if rec.Code != 200 {
		t.Fatalf("settings disable status = %d: %s", rec.Code, rec.Body.String())
	}
	rec = doReq(t, srv, "127.0.0.1:1", "POST", "/api/v3/memory/keeper/run", `{"mode":"llm"}`)
	if rec.Code != 400 {
		t.Fatalf("llm keeper after disable status = %d, want 400", rec.Code)
	}
}

// C29: compare injects the same shared memory context as /v1 chat.
// The fake backends capture the messages they receive, so the test
// proves the system block reached both compared models.
func TestCompareInjectsMemory(t *testing.T) {
	srv, svc := testServer(t)
	if _, err := svc.Add(context.Background(), db.ProviderAccount{ID: "a2", ProviderID: "fake2", Name: "Second"}, "sk-test2"); err != nil {
		t.Fatal(err)
	}
	mustCreateMemoryAPI(t, srv, "fact", "Arief likes iced tea with lemon", "3")
	rec := doReq(t, srv, "127.0.0.1:1", "POST", "/api/v3/compare",
		`{"prompt":"what tea does Arief like?","models":["m1","m2"]}`)
	if rec.Code != 200 {
		t.Fatalf("compare status = %d: %s", rec.Code, rec.Body.String())
	}
	for _, providerID := range []string{"fake", "fake2"} {
		be := testFakeBackends[providerID]
		if be == nil || len(be.lastMessages) < 2 {
			t.Fatalf("%s got %v messages, want the prompt plus an injected system block", providerID, be.lastMessages)
		}
		if be.lastMessages[0].Role != "system" ||
			!strings.Contains(be.lastMessages[0].Content, "Meguri shared memory") ||
			!strings.Contains(be.lastMessages[0].Content, "iced tea") {
			t.Fatalf("%s first message = %+v, want the memory system block", providerID, be.lastMessages[0])
		}
	}
}

// C8: archived and superseded memories are listable by status,
// including with a text query.
func TestMemoryListStatusFilter(t *testing.T) {
	srv, _ := testServer(t)
	a := mustCreateMemoryAPI(t, srv, "fact", "Arief likes iced tea with lemon", "3")
	mustCreateMemoryAPI(t, srv, "fact", "Arief likes iced tea with honey", "3")
	rec := doReq(t, srv, "127.0.0.1:1", "DELETE", "/api/v3/memory/"+a, "")
	if rec.Code != 200 {
		t.Fatalf("delete status = %d: %s", rec.Code, rec.Body.String())
	}
	_, archived := getJSON(t, srv, "/api/v3/memory?status=archived")
	if archived["count"].(float64) != 1 {
		t.Fatalf("archived = %v, want 1", archived["count"])
	}
	// With a text query over archived memories (Search only ranks
	// active ones, so this exercises the status+query path).
	_, found := getJSON(t, srv, "/api/v3/memory?status=archived&q=lemon")
	if found["count"].(float64) != 1 {
		t.Fatalf("archived+q=lemon = %v, want 1", found["count"])
	}
	_, notFound := getJSON(t, srv, "/api/v3/memory?status=archived&q=coffee")
	if notFound["count"].(float64) != 0 {
		t.Fatalf("archived+q=coffee = %v, want 0", notFound["count"])
	}
	_, superseded := getJSON(t, srv, "/api/v3/memory?status=superseded")
	if superseded["count"].(float64) != 0 {
		t.Fatalf("superseded = %v, want 0 (nothing superseded yet)", superseded["count"])
	}
}

// C4: the keeper schedule persists in settings and the last-run
// timestamp is exposed (null before the first run, set after one).
func TestMemorySettingsSchedule(t *testing.T) {
	srv, _ := testServer(t)
	_, st := getJSON(t, srv, "/api/v3/memory/settings")
	if st["keeper_schedule"] != "daily" {
		t.Fatalf("default keeper_schedule = %v, want daily", st["keeper_schedule"])
	}
	if st["keeper_last_run"] != nil {
		t.Fatalf("keeper_last_run = %v, want null before any run", st["keeper_last_run"])
	}
	rec := doReq(t, srv, "127.0.0.1:1", "POST", "/api/v3/memory/settings",
		`{"keeper_schedule":"weekly"}`)
	if rec.Code != 200 {
		t.Fatalf("settings weekly status = %d: %s", rec.Code, rec.Body.String())
	}
	if got := decodeBody(t, rec)["keeper_schedule"]; got != "weekly" {
		t.Fatalf("keeper_schedule = %v, want weekly", got)
	}
	rec = doReq(t, srv, "127.0.0.1:1", "POST", "/api/v3/memory/settings",
		`{"keeper_schedule":"monthly"}`)
	if rec.Code != 400 {
		t.Fatalf("keeper_schedule monthly status = %d, want 400", rec.Code)
	}
	mustCreateMemoryAPI(t, srv, "fact", "Arief likes tea", "3")
	rec = doReq(t, srv, "127.0.0.1:1", "POST", "/api/v3/memory/keeper/run", `{"mode":"rules"}`)
	if rec.Code != 200 {
		t.Fatalf("keeper run status = %d: %s", rec.Code, rec.Body.String())
	}
	_, st = getJSON(t, srv, "/api/v3/memory/settings")
	if st["keeper_last_run"] == nil || st["keeper_last_run"] == "" {
		t.Fatalf("keeper_last_run = %v, want a timestamp after a run", st["keeper_last_run"])
	}
}

// C7: keeper run history carries created_at (and archived).
func TestKeeperRunsJSONHasCreatedAt(t *testing.T) {
	srv, _ := testServer(t)
	mustCreateMemoryAPI(t, srv, "fact", "Arief likes tea", "3")
	rec := doReq(t, srv, "127.0.0.1:1", "POST", "/api/v3/memory/keeper/run", `{"mode":"rules"}`)
	if rec.Code != 200 {
		t.Fatalf("keeper run status = %d: %s", rec.Code, rec.Body.String())
	}
	_, out := getJSON(t, srv, "/api/v3/memory/keeper/runs")
	runs := out["runs"].([]any)
	if len(runs) != 1 {
		t.Fatalf("runs = %d, want 1", len(runs))
	}
	run := runs[0].(map[string]any)
	if run["created_at"] == nil || run["created_at"] == "" {
		t.Fatalf("run created_at missing: %v", run)
	}
	if run["created_at"] != run["started_at"] {
		t.Fatalf("created_at = %v, want started_at %v", run["created_at"], run["started_at"])
	}
	if _, ok := run["archived"]; !ok {
		t.Fatalf("run archived missing: %v", run)
	}
}
