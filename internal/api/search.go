package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/21xthSerenade/meguri/internal/accounts"
	"github.com/21xthSerenade/meguri/internal/providers"
)

// --- /v1: web search (v0.3.1) ---
//
// POST /v1/search was an honest 501: no connected provider offered a
// search backend. It is now wired to the Perplexity Search API
// (POST https://api.perplexity.ai/search): ranked web results with
// title, URL, snippet and dates, no generated answer. With no
// Perplexity account it answers 400; a connected provider that
// claims search but has no backend (Antigravity, disabled for ToS
// risk) gets an honest per-provider error, not a fake success.

// firstSearchAccount returns the first enabled account that can
// search the web, with its backend.
func (s *Server) firstSearchAccount() (*accounts.Account, providers.SearchBackend) {
	for _, a := range s.Accounts.Enabled() {
		if !hasCapability(a, providers.CapSearch) || a.Provider == nil {
			continue
		}
		if b, ok := a.Provider.(*providers.Base); ok {
			if sb, ok := b.SearchBackend(); ok {
				return a, sb
			}
		}
	}
	return nil, nil
}

type searchRequest struct {
	Query      string `json:"query"`
	MaxResults int    `json:"max_results"`
	SearchType string `json:"search_type"`
}

// handleSearch serves POST /v1/search: {"query", "max_results"?,
// "search_type"?} in, {"object":"search_results","query","provider",
// "results":[{"title","url","snippet","date","last_updated"}]} out.
// The results are ranked best match first, straight from the
// upstream; Meguri generates no answer and invents no results.
func (s *Server) handleSearch(w http.ResponseWriter, r *http.Request) {
	var req searchRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "invalid JSON body: "+err.Error())
		return
	}
	if strings.TrimSpace(req.Query) == "" {
		writeError(w, http.StatusBadRequest, "invalid_request", "query is required")
		return
	}
	switch req.SearchType {
	case "", "web", "fast", "people":
	default:
		writeError(w, http.StatusBadRequest, "invalid_request", "search_type must be \"web\", \"fast\" or \"people\"")
		return
	}
	acct, backend := s.firstSearchAccount()
	if backend == nil {
		s.writeSearchUnsupported(w)
		return
	}
	out, err := backend.Search(r.Context(), providers.SearchRequest{
		Query: req.Query, MaxResults: req.MaxResults, SearchType: req.SearchType,
	})
	if err != nil {
		writeError(w, http.StatusBadGateway, "upstream_error", err.Error())
		return
	}
	results := out.Results
	if results == nil {
		results = []providers.SearchResult{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"object":   "search_results",
		"id":       out.ID,
		"query":    req.Query,
		"provider": acct.ProviderID,
		"results":  results,
	})
}

// writeSearchUnsupported answers when no connected account can
// search. A provider that claims the capability but has no backend
// gets its own reason (Antigravity is disabled, not unwired);
// otherwise the honest "connect Perplexity" 400.
func (s *Server) writeSearchUnsupported(w http.ResponseWriter) {
	for _, a := range s.Accounts.Enabled() {
		if a.Provider == nil || !hasCapability(a, providers.CapSearch) {
			continue
		}
		meta := a.Provider.Metadata()
		if meta.Disabled {
			writeError(w, http.StatusBadRequest, "unsupported_capability",
				fmt.Sprintf("provider %s offers search but is disabled: %s", a.ProviderID, meta.DisabledReason))
			return
		}
		writeError(w, http.StatusNotImplemented, "not_implemented",
			fmt.Sprintf("capability %q is offered by %s but no search backend is wired for it yet", providers.CapSearch, a.ProviderID))
		return
	}
	writeError(w, http.StatusBadRequest, "unsupported_capability", "no connected provider offers web search (connect Perplexity)")
}
