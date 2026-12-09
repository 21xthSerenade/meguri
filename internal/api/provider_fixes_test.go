package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

// Provider/quota/pricing fixes (B03-B15): API tests for the new routes.

func TestPatchAccountEnabledNicknameDefaultModel(t *testing.T) {
	srv, _ := testServer(t)
	rec := doReq(t, srv, "127.0.0.1:1234", "PATCH", "/api/v3/accounts/a1",
		`{"enabled":false,"nickname":"Work","default_model":"m1","thinking_level":"high"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("PATCH account status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var out struct {
		Enabled       bool   `json:"enabled"`
		Nickname      string `json:"nickname"`
		DefaultModel  string `json:"default_model"`
		ThinkingLevel string `json:"thinking_level"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if out.Enabled || out.Nickname != "Work" || out.DefaultModel != "m1" || out.ThinkingLevel != "high" {
		t.Fatalf("patched account = %+v, want disabled/Work/m1/high", out)
	}
	// Unknown account -> 404; bad thinking level -> 400.
	rec = doReq(t, srv, "127.0.0.1:1234", "PATCH", "/api/v3/accounts/nope", `{"enabled":true}`)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("PATCH unknown account status = %d, want 404", rec.Code)
	}
	rec = doReq(t, srv, "127.0.0.1:1234", "PATCH", "/api/v3/accounts/a1", `{"thinking_level":"ultra"}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("PATCH bad thinking status = %d, want 400", rec.Code)
	}
}

func TestAddCustomAccountWithoutAPIKey(t *testing.T) {
	srv, _ := testServer(t)
	// B08: a custom (Ollama/LM Studio) account needs no api_key.
	rec := doReq(t, srv, "127.0.0.1:1234", "POST", "/api/v3/accounts",
		`{"id":"ollama1","provider_id":"custom","name":"Local Ollama","base_url":"http://localhost:11434/v1"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST custom account status = %d, body = %s", rec.Code, rec.Body.String())
	}
	// Any other provider still requires a key.
	rec = doReq(t, srv, "127.0.0.1:1234", "POST", "/api/v3/accounts",
		`{"id":"x1","provider_id":"fake","name":"NoKey"}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("POST keyless fake account status = %d, want 400", rec.Code)
	}
}

func TestRotationPostPersistsAndLoads(t *testing.T) {
	srv, _ := testServer(t)
	rec := doReq(t, srv, "127.0.0.1:1234", "POST", "/api/v3/rotation",
		`{"provider_id":"fake","enabled":true,"mode":"random","order":["a1"]}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST rotation status = %d, body = %s", rec.Code, rec.Body.String())
	}
	rec = doReq(t, srv, "127.0.0.1:1234", "GET", "/api/v3/rotation", "")
	var out struct {
		Configs map[string]struct {
			Mode    string   `json:"mode"`
			Enabled bool     `json:"enabled"`
			Order   []string `json:"order"`
		} `json:"configs"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	cfg, ok := out.Configs["fake"]
	if !ok || cfg.Mode != "random" || !cfg.Enabled || len(cfg.Order) != 1 || cfg.Order[0] != "a1" {
		t.Fatalf("rotation configs = %+v, want fake random/[a1]", out.Configs)
	}
	rec = doReq(t, srv, "127.0.0.1:1234", "POST", "/api/v3/rotation",
		`{"provider_id":"fake","mode":"bogus"}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("POST rotation bogus mode status = %d, want 400", rec.Code)
	}
}

func TestComboCRUDAndUse(t *testing.T) {
	srv, _ := testServer(t)
	rec := doReq(t, srv, "127.0.0.1:1234", "POST", "/api/v3/combos",
		`{"id":"c1","name":"Cheap then free","members":[{"provider_id":"fake","model":"m1"}]}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST combo status = %d, body = %s", rec.Code, rec.Body.String())
	}
	rec = doReq(t, srv, "127.0.0.1:1234", "GET", "/api/v3/combos", "")
	var list struct {
		Combos []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"combos"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&list); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(list.Combos) != 1 || list.Combos[0].ID != "c1" {
		t.Fatalf("combos = %+v, want one c1", list.Combos)
	}
	// Use the combo: it must actually call the fake backend.
	rec = doReq(t, srv, "127.0.0.1:1234", "POST", "/api/v3/combos/c1/use",
		`{"messages":[{"role":"user","content":"hi"}]}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST combo use status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "ok from m1") {
		t.Fatalf("combo use body = %s, want fake backend reply", rec.Body.String())
	}
	rec = doReq(t, srv, "127.0.0.1:1234", "DELETE", "/api/v3/combos/c1", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("DELETE combo status = %d", rec.Code)
	}
	rec = doReq(t, srv, "127.0.0.1:1234", "POST", "/api/v3/combos/c1/use",
		`{"messages":[{"role":"user","content":"hi"}]}`)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("POST deleted combo use status = %d, want 404", rec.Code)
	}
}

func TestBudgetPostSetsCap(t *testing.T) {
	srv, _ := testServer(t)
	rec := doReq(t, srv, "127.0.0.1:1234", "POST", "/api/v3/budget",
		`{"monthly_limit":0.5,"currency":"USD"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST budget status = %d, body = %s", rec.Code, rec.Body.String())
	}
	rec = doReq(t, srv, "127.0.0.1:1234", "GET", "/api/v3/budget", "")
	var out struct {
		MonthlyLimit float64 `json:"monthly_limit"`
		CapStatus    string  `json:"cap_status"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if out.MonthlyLimit != 0.5 {
		t.Fatalf("budget monthly_limit = %v, want 0.5", out.MonthlyLimit)
	}
	// Clear the cap again.
	rec = doReq(t, srv, "127.0.0.1:1234", "POST", "/api/v3/budget", `{"clear":true}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST budget clear status = %d", rec.Code)
	}
}

func TestManualPriceAndManualQuota(t *testing.T) {
	srv, _ := testServer(t)
	rec := doReq(t, srv, "127.0.0.1:1234", "POST", "/api/v3/pricing/manual",
		`{"provider_id":"fake","model":"m1","input_per_1m":1.5,"cached_input_per_1m":0.2,"output_per_1m":3}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST manual price status = %d, body = %s", rec.Code, rec.Body.String())
	}
	rec = doReq(t, srv, "127.0.0.1:1234", "POST", "/api/v3/quota/manual",
		`{"account_id":"a1","limit":1000,"reset_at":"2026-12-10T00:00:00Z"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST manual quota status = %d, body = %s", rec.Code, rec.Body.String())
	}
	rec = doReq(t, srv, "127.0.0.1:1234", "GET", "/api/v3/quota", "")
	var q struct {
		Accounts []struct {
			AccountID  string   `json:"account_id"`
			Limit      int64    `json:"limit"`
			LimitKnown bool     `json:"limit_known"`
			Percent    *float64 `json:"percent"`
			Source     string   `json:"source"`
			ResetAt    *string  `json:"reset_at"`
		} `json:"accounts"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&q); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(q.Accounts) != 1 {
		t.Fatalf("quota accounts = %d, want 1", len(q.Accounts))
	}
	acct := q.Accounts[0]
	if !acct.LimitKnown || acct.Limit != 1000 || acct.Percent == nil || *acct.Percent != 0 || acct.Source != "manual" {
		t.Fatalf("quota = %+v, want known limit 1000, percent 0, source manual", acct)
	}
	if acct.ResetAt == nil || *acct.ResetAt != "2026-12-10T00:00:00Z" {
		t.Fatalf("quota reset_at = %v, want 2026-12-10T00:00:00Z", acct.ResetAt)
	}
}

func TestQuotaUnknownHasNullPercent(t *testing.T) {
	srv, _ := testServer(t)
	rec := doReq(t, srv, "127.0.0.1:1234", "GET", "/api/v3/quota", "")
	var q struct {
		Accounts []struct {
			LimitKnown bool     `json:"limit_known"`
			Percent    *float64 `json:"percent"`
			Remaining  int64    `json:"remaining"`
		} `json:"accounts"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&q); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(q.Accounts) != 1 || q.Accounts[0].LimitKnown || q.Accounts[0].Percent != nil || q.Accounts[0].Remaining != -1 {
		t.Fatalf("unknown quota = %+v, want limit_known=false, percent=null, remaining=-1", q.Accounts)
	}
}

func TestActivityRecordsChatAndLastUsed(t *testing.T) {
	srv, _ := testServer(t)
	rec := doReq(t, srv, "127.0.0.1:1234", "POST", "/v1/chat/completions",
		`{"model":"m1","messages":[{"role":"user","content":"hello"}]}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("chat status = %d, body = %s", rec.Code, rec.Body.String())
	}
	rec = doReq(t, srv, "127.0.0.1:1234", "GET", "/api/v3/activity?account_id=a1", "")
	var act struct {
		Events []struct {
			AccountID string `json:"account_id"`
			Model     string `json:"model"`
			Success   bool   `json:"success"`
			LatencyMs int64  `json:"latency_ms"`
		} `json:"events"`
		LastUsed map[string]*string `json:"last_used"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&act); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(act.Events) != 1 || !act.Events[0].Success || act.Events[0].Model != "m1" {
		t.Fatalf("activity events = %+v, want one successful m1 event", act.Events)
	}
	if act.LastUsed["a1"] == nil {
		t.Fatalf("last_used = %+v, want a1 timestamp", act.LastUsed)
	}
}

func TestModelsV3ListsNoAccountProvider(t *testing.T) {
	srv, _ := testServer(t)
	rec := doReq(t, srv, "127.0.0.1:1234", "GET", "/api/v3/models", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/v3/models status = %d", rec.Code)
	}
	var out struct {
		Models []struct {
			ID         string `json:"id"`
			ProviderID string `json:"provider_id"`
			Enabled    bool   `json:"enabled"`
		} `json:"models"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	// fake2 has no account yet: its m2 must still be listed (B07).
	foundM1, foundM2 := false, false
	for _, m := range out.Models {
		if m.ProviderID == "fake" && m.ID == "m1" {
			foundM1 = true
		}
		if m.ProviderID == "fake2" && m.ID == "m2" {
			foundM2 = true
			if m.Enabled {
				t.Error("m2 (no account) must be listed with enabled=false")
			}
		}
	}
	if !foundM1 || !foundM2 {
		t.Fatalf("models = %+v, want fake/m1 and fake2/m2", out.Models)
	}
}

func TestProviderAdvancedAndDefaultModel(t *testing.T) {
	srv, _ := testServer(t)
	rec := doReq(t, srv, "127.0.0.1:1234", "PATCH", "/api/v3/providers/fake/advanced",
		`{"custom_endpoint":"https://example.invalid/v1","custom_headers":{"X-Test":"1"},"thinking_level":"low"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("PATCH provider advanced status = %d, body = %s", rec.Code, rec.Body.String())
	}
	rec = doReq(t, srv, "127.0.0.1:1234", "PATCH", "/api/v3/providers/fake",
		`{"default_model":"m1"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("PATCH provider default status = %d, body = %s", rec.Code, rec.Body.String())
	}
	// A chat for the alias must now serve the provider default (m1).
	rec = doReq(t, srv, "127.0.0.1:1234", "POST", "/v1/chat/completions",
		`{"model":"auto","messages":[{"role":"user","content":"hi"}]}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("alias chat status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "ok from m1") {
		t.Fatalf("alias chat body = %s, want m1 (provider default)", rec.Body.String())
	}
}
