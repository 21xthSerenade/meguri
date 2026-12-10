// Format Translator, RTK Token Saver + Caveman, Proxy Pools,
// Tunnel status and in-app update check (v0.3.1 spec fixes).
//
// Adapted from 9Router (MIT), adapted to Go for Meguri.
package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/21xthSerenade/meguri/internal/app"
	"github.com/21xthSerenade/meguri/internal/providers"
	"github.com/21xthSerenade/meguri/internal/proxy"
	"github.com/21xthSerenade/meguri/internal/tokensaver"
	"github.com/21xthSerenade/meguri/internal/translator"
)

// --- Translator settings (SQLite settings KV) ---

type translatorSettings struct {
	Auto bool              `json:"auto"`
	From translator.Format `json:"from"`
	To   translator.Format `json:"to"`
}

func defaultTranslatorSettings() translatorSettings {
	// Mockup default: auto-translate ON, OpenAI -> Claude (the pair
	// the mockup's live example translates).
	return translatorSettings{Auto: true, From: translator.FormatOpenAI, To: translator.FormatAnthropic}
}

func (s *Server) loadTranslatorSettings(ctx context.Context) translatorSettings {
	st := defaultTranslatorSettings()
	d := s.dbOrNil()
	if d == nil {
		return st
	}
	if v, found, err := d.GetSetting(ctx, "translator:auto"); err == nil && found {
		st.Auto = v == "true"
	}
	if v, found, err := d.GetSetting(ctx, "translator:from"); err == nil && found && translator.Valid(translator.Format(v)) {
		st.From = translator.Format(v)
	}
	if v, found, err := d.GetSetting(ctx, "translator:to"); err == nil && found && translator.Valid(translator.Format(v)) {
		st.To = translator.Format(v)
	}
	return st
}

func (s *Server) saveTranslatorSettings(ctx context.Context, st translatorSettings) error {
	d := s.dbOrNil()
	if d == nil {
		return fmt.Errorf("translator: no database")
	}
	if !translator.Valid(st.From) || !translator.Valid(st.To) {
		return fmt.Errorf("translator: unknown format")
	}
	if err := d.SetSetting(ctx, "translator:auto", boolStr(st.Auto)); err != nil {
		return err
	}
	if err := d.SetSetting(ctx, "translator:from", string(st.From)); err != nil {
		return err
	}
	return d.SetSetting(ctx, "translator:to", string(st.To))
}

func boolStr(b bool) string {
	if b {
		return "true"
	}
	return "false"
}

func (s *Server) handleTranslatorSettings(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		st := s.loadTranslatorSettings(r.Context())
		writeJSON(w, http.StatusOK, map[string]any{
			"auto": st.Auto, "from": string(st.From), "to": string(st.To),
			"formats": translator.Formats,
		})
	case http.MethodPost:
		var st translatorSettings
		if err := json.NewDecoder(r.Body).Decode(&st); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_request", "invalid JSON body: "+err.Error())
			return
		}
		if err := s.saveTranslatorSettings(r.Context(), st); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"auto": st.Auto, "from": string(st.From), "to": string(st.To),
			"formats": translator.Formats,
		})
	default:
		writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "only GET and POST are supported")
	}
}

func (s *Server) handleTranslatorTranslate(w http.ResponseWriter, r *http.Request) {
	var req struct {
		From translator.Format `json:"from"`
		To   translator.Format `json:"to"`
		Body json.RawMessage   `json:"body"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "invalid JSON body: "+err.Error())
		return
	}
	if !translator.Valid(req.From) || !translator.Valid(req.To) {
		writeError(w, http.StatusBadRequest, "invalid_request", "from and to must be one of openai, anthropic, gemini, codex")
		return
	}
	if len(req.Body) == 0 {
		writeError(w, http.StatusBadRequest, "invalid_request", "body is required")
		return
	}
	out, err := translator.TranslateRequest(req.From, req.To, req.Body)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	var parsed any
	_ = json.Unmarshal(out, &parsed)
	writeJSON(w, http.StatusOK, map[string]any{"from": string(req.From), "to": string(req.To), "body": parsed})
}

// --- Token Saver ---

func (s *Server) handleTokenSaver(w http.ResponseWriter, r *http.Request) {
	d := s.dbOrNil()
	switch r.Method {
	case http.MethodGet:
		st := tokensaver.Load(r.Context(), d)
		writeJSON(w, http.StatusOK, map[string]any{
			"rtk_enabled": st.RTKEnabled, "caveman_enabled": st.CavemanEnabled,
			"caveman_level": st.CavemanLevel, "rtk_threshold": st.RTKThreshold,
			"note": "Token counts are estimates (characters / 4). Caveman saves reply tokens, not prompt tokens.",
		})
	case http.MethodPost:
		var st tokensaver.Settings
		if err := json.NewDecoder(r.Body).Decode(&st); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_request", "invalid JSON body: "+err.Error())
			return
		}
		if d == nil {
			writeError(w, http.StatusServiceUnavailable, "unavailable", "no database: settings cannot be saved")
			return
		}
		if err := tokensaver.Save(r.Context(), d, st); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
			return
		}
		st = tokensaver.Load(r.Context(), d)
		writeJSON(w, http.StatusOK, map[string]any{
			"rtk_enabled": st.RTKEnabled, "caveman_enabled": st.CavemanEnabled,
			"caveman_level": st.CavemanLevel, "rtk_threshold": st.RTKThreshold,
		})
	default:
		writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "only GET and POST are supported")
	}
}

// tokenSaverApply runs RTK/Caveman over outbound messages when
// enabled. It returns the (possibly changed) messages and stats;
// with both switches off the input is returned unchanged.
func (s *Server) tokenSaverApply(ctx context.Context, msgs []providers.Message) ([]providers.Message, tokensaver.Stats) {
	st := tokensaver.Load(ctx, s.dbOrNil())
	return tokensaver.Apply(msgs, st)
}

// --- Proxy Pools + MITM (not available) + Tunnel (not available) ---

// SetProxy wires the live Proxy Pools service. Nil means the
// feature is unavailable (never enabled).
func (s *Server) SetProxy(svc *proxy.Service) { s.Proxy = svc }

func (s *Server) handleProxy(w http.ResponseWriter, r *http.Request) {
	d := s.dbOrNil()
	switch r.Method {
	case http.MethodGet:
		cfg := proxy.DefaultConfig()
		if s.Proxy != nil {
			cfg = s.Proxy.Config()
		} else if d != nil {
			cfg = proxy.Load(r.Context(), d)
		}
		writeJSON(w, http.StatusOK, s.liveProxyStatus(cfg))
	case http.MethodPost:
		var cfg proxy.Config
		if err := json.NewDecoder(r.Body).Decode(&cfg); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_request", "invalid JSON body: "+err.Error())
			return
		}
		if err := cfg.Validate(); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
			return
		}
		if d == nil {
			writeError(w, http.StatusServiceUnavailable, "unavailable", "no database: settings cannot be saved")
			return
		}
		if err := proxy.Save(r.Context(), d, cfg); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
			return
		}
		if s.Proxy != nil {
			s.Proxy.Update(cfg)
		}
		writeJSON(w, http.StatusOK, s.liveProxyStatus(cfg))
	default:
		writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "only GET and POST are supported")
	}
}

// liveProxyStatus is proxyStatus with the MITM entry replaced by
// the live bridge status, so the dashboard never shows a stale
// "not available" for a bridge that is now implemented.
func (s *Server) liveProxyStatus(cfg proxy.Config) map[string]any {
	out := proxyStatus(cfg)
	out["mitm"] = s.mitmStatus()
	return out
}

func proxyStatus(cfg proxy.Config) map[string]any {
	return map[string]any{
		"enabled": cfg.Enabled, "mode": cfg.Mode, "pools": cfg.Pools,
		"mitm": map[string]any{
			"available": true,
			"note":      "The MITM Bridge is implemented. See GET /api/v3/mitm for its status; it is off by default and needs the Risk Notice acknowledgement to enable.",
		},
		"note": "Meguri ships no proxies. Supply your own http:// or https:// proxy URLs; SOCKS5 is not supported.",
	}
}

func (s *Server) handleProxyTest(w http.ResponseWriter, r *http.Request) {
	var req struct {
		URL    string `json:"url"`
		Target string `json:"target"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "invalid JSON body: "+err.Error())
		return
	}
	if strings.TrimSpace(req.URL) == "" {
		writeError(w, http.StatusBadRequest, "invalid_request", "url is required")
		return
	}
	status, err := proxy.Test(r.Context(), req.URL, req.Target)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": status >= 200 && status < 400, "status": status})
}

// handleTunnel reports the honest Tunnel state: not implemented.
// There is no tunnel binary and no central server in Meguri, so
// enabling a tunnel would expose local credentials with nothing
// to connect to. The endpoint exists so the UI can show that
// truth instead of a dead toggle.
func (s *Server) handleTunnel(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost {
		writeError(w, http.StatusNotImplemented, "not_implemented",
			"tunnel is not available in this build: Meguri has no central server and ships no tunnel client")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"available":   false,
		"enabled":     false,
		"reason":      "No tunnel is implemented. Meguri is local-first with no central server; a tunnel would expose this device's credentials to the internet.",
		"warning":     "A tunnel, if it existed, would expose your local credentials and API keys. It would be opt-in only, with a warning.",
		"alternative": "Use --allow-lan on the same Wi-Fi to pair a second phone, or SSH port-forwarding to reach Meguri from elsewhere.",
	})
}

// --- In-app update check ---

func (s *Server) handleUpdates(w http.ResponseWriter, r *http.Request) {
	current := app.Version
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://api.github.com/repos/21xthSerenade/meguri/releases/latest", nil)
	if err != nil {
		writeJSON(w, http.StatusOK, updateResult(current, "", "", "", err.Error()))
		return
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "meguri/"+current)
	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		writeJSON(w, http.StatusOK, updateResult(current, "", "", "", "could not reach github.com: "+err.Error()))
		return
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		writeJSON(w, http.StatusOK, updateResult(current, "", "", "", err.Error()))
		return
	}
	if resp.StatusCode == http.StatusNotFound {
		writeJSON(w, http.StatusOK, updateResult(current, "", "", "", "no GitHub Release exists yet"))
		return
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		writeJSON(w, http.StatusOK, updateResult(current, "", "", "", fmt.Sprintf("github.com answered HTTP %d", resp.StatusCode)))
		return
	}
	var rel struct {
		TagName     string `json:"tag_name"`
		HTMLURL     string `json:"html_url"`
		PublishedAt string `json:"published_at"`
	}
	if err := json.Unmarshal(body, &rel); err != nil {
		writeJSON(w, http.StatusOK, updateResult(current, "", "", "", "could not parse the GitHub response: "+err.Error()))
		return
	}
	writeJSON(w, http.StatusOK, updateResult(current, rel.TagName, rel.HTMLURL, rel.PublishedAt, ""))
}

func updateResult(current, latest, url, published, errMsg string) map[string]any {
	out := map[string]any{
		"current":          current,
		"latest":           latest,
		"update_available": latest != "" && latest != current,
		"url":              url,
		"published_at":     published,
		"checked_at":       time.Now().UTC().Format(time.RFC3339),
	}
	if errMsg != "" {
		out["error"] = errMsg
	}
	return out
}

// --- /v1 translated endpoints ---

// handleAnthropicMessages serves POST /v1/messages (Anthropic
// Messages API shape): translate in, route through the Engine,
// translate the reply back.
func (s *Server) handleAnthropicMessages(w http.ResponseWriter, r *http.Request) {
	raw, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "could not read body: "+err.Error())
		return
	}
	s.serveTranslated(w, r, translator.FormatAnthropic, raw)
}

// handleGeminiGenerate serves POST /v1beta/models/{model}:generateContent
// (Gemini shape): translate in, route, translate back. The model is
// parsed from the path because Go's ServeMux cannot express the
// ":generateContent" suffix after a wildcard.
func (s *Server) handleGeminiGenerate(w http.ResponseWriter, r *http.Request) {
	raw, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "could not read body: "+err.Error())
		return
	}
	model := strings.TrimPrefix(r.URL.Path, "/v1beta/models/")
	model = strings.TrimSuffix(model, ":generateContent")
	model = strings.TrimSpace(model)
	if model != "" && model != r.URL.Path {
		// The model in the path wins over the body, when present.
		var body map[string]any
		if json.Unmarshal(raw, &body) == nil {
			body["model"] = model
			raw, _ = json.Marshal(body)
		}
	}
	s.serveTranslated(w, r, translator.FormatGemini, raw)
}

func (s *Server) serveTranslated(w http.ResponseWriter, r *http.Request, format translator.Format, raw []byte) {
	req, err := translator.ParseRequest(format, raw)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	model := strings.TrimSpace(req.Model)
	if model == "" {
		model = "auto"
	}
	msgs := append([]providers.Message{}, req.Messages...)
	if req.System != "" {
		msgs = append([]providers.Message{{Role: "system", Content: req.System}}, msgs...)
	}
	msgs, tsStats := s.tokenSaverApply(r.Context(), msgs)
	chatReq := providers.ChatRequest{Model: model, Messages: msgs, MaxTokens: req.MaxTokens, Temperature: req.Temperature}
	res, err := s.Engine.Chat(r.Context(), model, chatReq)
	if err != nil {
		s.writeRouterError(w, err)
		return
	}
	out, err := translator.RenderResponse(format, res.Response.Model, res.Response.Content, res.Response.Usage)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-Meguri-Tokensaver-Applied", boolStr(tsStats.Applied))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(out)
}

// serveTranslatedChat is the auto-translator path for
// POST /v1/chat/completions: when the translator's auto setting is
// on and the body is not OpenAI-shaped, the request is translated
// in, routed, and answered in the same format. Streaming is not
// supported for translated formats (honest 400).
func (s *Server) serveTranslatedChat(w http.ResponseWriter, r *http.Request, raw []byte) bool {
	st := s.loadTranslatorSettings(r.Context())
	if !st.Auto {
		return false
	}
	format, err := translator.DetectFormat(raw)
	if err != nil || format == translator.FormatOpenAI {
		return false
	}
	var peek struct {
		Stream bool `json:"stream"`
	}
	_ = json.Unmarshal(raw, &peek)
	if peek.Stream {
		writeError(w, http.StatusBadRequest, "invalid_request", "streaming is not supported for translated formats (anthropic/gemini/codex); send stream:false")
		return true
	}
	s.serveTranslated(w, r, format, raw)
	return true
}
