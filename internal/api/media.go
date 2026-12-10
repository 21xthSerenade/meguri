package api

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/21xthSerenade/meguri/internal/accounts"
	"github.com/21xthSerenade/meguri/internal/agent"
	"github.com/21xthSerenade/meguri/internal/providers"
)

// --- /v1: media endpoints (v0.3.0 Gap 1) ---
//
// The Core slice answered these with 501. They are now wired to the
// media backends: Stability (image), ElevenLabs (speech), Runway
// (video). The handler picks the first enabled account whose provider
// offers the capability and implements the matching backend; with no
// such account it answers 400, the same honest error search.go gives
// when no account can search.

// firstImageAccount returns the first enabled account that can
// generate images, with its backend.
func (s *Server) firstImageAccount() (*accounts.Account, providers.ImageBackend) {
	for _, a := range s.Accounts.Enabled() {
		if !hasCapability(a, providers.CapImage) || a.Provider == nil {
			continue
		}
		if b, ok := a.Provider.(*providers.Base); ok {
			if ib, ok := b.ImageBackend(); ok {
				return a, ib
			}
		}
	}
	return nil, nil
}

// firstSpeechAccount returns the first enabled account that can
// synthesize speech, with its backend.
func (s *Server) firstSpeechAccount() (*accounts.Account, providers.SpeechBackend) {
	for _, a := range s.Accounts.Enabled() {
		if !hasCapability(a, providers.CapAudio) || a.Provider == nil {
			continue
		}
		if b, ok := a.Provider.(*providers.Base); ok {
			if sb, ok := b.SpeechBackend(); ok {
				return a, sb
			}
		}
	}
	return nil, nil
}

// firstVideoAccount returns the first enabled account that can
// generate video, with its backend.
func (s *Server) firstVideoAccount() (*accounts.Account, providers.VideoBackend) {
	for _, a := range s.Accounts.Enabled() {
		if !hasCapability(a, providers.CapVideo) || a.Provider == nil {
			continue
		}
		if b, ok := a.Provider.(*providers.Base); ok {
			if vb, ok := b.VideoBackend(); ok {
				return a, vb
			}
		}
	}
	return nil, nil
}

func hasCapability(a *accounts.Account, cap providers.Capability) bool {
	for _, c := range a.Provider.Capabilities() {
		if c == cap {
			return true
		}
	}
	return false
}

type imagesRequest struct {
	Prompt string `json:"prompt"`
	Model  string `json:"model"`
	Size   string `json:"size"`
	N      int    `json:"n"`
}

// handleImages serves POST /v1/images/generations (OpenAI shape in,
// OpenAI shape out: {"created": ..., "data": [{"b64_json": ...}]}).
func (s *Server) handleImages(w http.ResponseWriter, r *http.Request) {
	var req imagesRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "invalid JSON body: "+err.Error())
		return
	}
	if strings.TrimSpace(req.Prompt) == "" {
		writeError(w, http.StatusBadRequest, "invalid_request", "prompt is required")
		return
	}
	_, backend := s.firstImageAccount()
	if backend == nil {
		writeError(w, http.StatusBadRequest, "unsupported_capability", "no connected provider offers image generation (connect Stability AI)")
		return
	}
	out, err := backend.GenerateImage(r.Context(), providers.ImageRequest{
		Prompt: req.Prompt, Model: req.Model, Size: req.Size, N: req.N,
	})
	if err != nil {
		writeError(w, http.StatusBadGateway, "upstream_error", err.Error())
		return
	}
	data := make([]any, 0, len(out.Images))
	for _, img := range out.Images {
		item := map[string]any{}
		if img.B64 != "" {
			item["b64_json"] = img.B64
		}
		if img.URL != "" {
			item["url"] = img.URL
		}
		if img.RevisedPrompt != "" {
			item["revised_prompt"] = img.RevisedPrompt
		}
		data = append(data, item)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"created": time.Now().Unix(),
		"data":    data,
	})
}

type speechRequest struct {
	Input          string `json:"input"`
	Model          string `json:"model"`
	Voice          string `json:"voice"`
	ResponseFormat string `json:"response_format"`
}

// handleSpeech serves POST /v1/audio/speech and returns the audio
// bytes with the backend's content type.
func (s *Server) handleSpeech(w http.ResponseWriter, r *http.Request) {
	var req speechRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "invalid JSON body: "+err.Error())
		return
	}
	if strings.TrimSpace(req.Input) == "" {
		writeError(w, http.StatusBadRequest, "invalid_request", "input is required")
		return
	}
	_, backend := s.firstSpeechAccount()
	if backend == nil {
		writeError(w, http.StatusBadRequest, "unsupported_capability", "no connected provider offers text-to-speech (connect ElevenLabs)")
		return
	}
	out, err := backend.TextToSpeech(r.Context(), providers.SpeechRequest{
		Input: req.Input, Model: req.Model, Voice: req.Voice, Format: req.ResponseFormat,
	})
	if err != nil {
		writeError(w, http.StatusBadGateway, "upstream_error", err.Error())
		return
	}
	ct := out.ContentType
	if ct == "" {
		ct = "audio/mpeg"
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("Content-Length", fmt.Sprint(len(out.Audio)))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(out.Audio)
}

type videosRequest struct {
	Prompt string `json:"prompt"`
	Model  string `json:"model"`
	Image  string `json:"image"` // optional first-frame image, base64 (no data URI prefix)
}

// handleVideos serves POST /v1/videos: starts an async video task
// and returns its id. The client polls GET /v1/videos/{id}.
func (s *Server) handleVideos(w http.ResponseWriter, r *http.Request) {
	var req videosRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "invalid JSON body: "+err.Error())
		return
	}
	if strings.TrimSpace(req.Prompt) == "" {
		writeError(w, http.StatusBadRequest, "invalid_request", "prompt is required")
		return
	}
	acct, backend := s.firstVideoAccount()
	if backend == nil {
		writeError(w, http.StatusBadRequest, "unsupported_capability", "no connected provider offers video generation (connect Runway)")
		return
	}
	out, err := backend.GenerateVideo(r.Context(), providers.VideoRequest{
		Prompt: req.Prompt, Model: req.Model, ImageB64: req.Image,
	})
	if err != nil {
		writeError(w, http.StatusBadGateway, "upstream_error", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"id":       acct.ProviderID + ":" + out.TaskID,
		"object":   "video",
		"status":   out.Status,
		"model":    req.Model,
		"provider": acct.ProviderID,
	})
}

// firstEmbeddingAccount returns the first enabled account whose
// provider can embed text (OpenAI-compatible providers).
func (s *Server) firstEmbeddingAccount() (*accounts.Account, providers.EmbeddingBackend) {
	for _, a := range s.Accounts.Enabled() {
		if a.Provider == nil {
			continue
		}
		if b, ok := a.Provider.(*providers.Base); ok {
			if eb, ok := b.EmbeddingBackend(); ok {
				return a, eb
			}
		}
	}
	return nil, nil
}

// firstTranscriptionAccount returns the first enabled account whose
// provider can transcribe audio (OpenAI-compatible providers).
func (s *Server) firstTranscriptionAccount() (*accounts.Account, providers.TranscriptionBackend) {
	for _, a := range s.Accounts.Enabled() {
		if a.Provider == nil {
			continue
		}
		if b, ok := a.Provider.(*providers.Base); ok {
			if tb, ok := b.TranscriptionBackend(); ok {
				return a, tb
			}
		}
	}
	return nil, nil
}

type embeddingsRequest struct {
	Input any    `json:"input"` // string or []string
	Model string `json:"model"`
}

// handleEmbeddings serves POST /v1/embeddings (D4.1): any
// OpenAI-compatible provider account can serve it; with no such
// account it answers 400.
func (s *Server) handleEmbeddings(w http.ResponseWriter, r *http.Request) {
	var req embeddingsRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "invalid JSON body: "+err.Error())
		return
	}
	acct, backend := s.firstEmbeddingAccount()
	if backend == nil {
		writeError(w, http.StatusBadRequest, "unsupported_capability", "no connected provider offers text embeddings (connect an OpenAI-compatible provider)")
		return
	}
	embReq := providers.EmbeddingRequest{Model: req.Model}
	switch v := req.Input.(type) {
	case string:
		embReq.Input = v
	case []any:
		for _, item := range v {
			if str, ok := item.(string); ok {
				embReq.Inputs = append(embReq.Inputs, str)
			}
		}
	}
	if embReq.Input == "" && len(embReq.Inputs) == 0 {
		writeError(w, http.StatusBadRequest, "invalid_request", "input is required")
		return
	}
	out, err := backend.Embed(r.Context(), embReq)
	if err != nil {
		writeError(w, http.StatusBadGateway, "upstream_error", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"object": "list", "model": out.Model, "data": out.Data,
		"provider": acct.ProviderID,
		"usage": map[string]any{
			"prompt_tokens": out.Usage.PromptTokens, "total_tokens": out.Usage.TotalTokens,
		},
	})
}

// handleTranscriptions serves POST /v1/audio/transcriptions (D4.1):
// multipart form with a "file" field and optional "model"/"language".
func (s *Server) handleTranscriptions(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseMultipartForm(32 << 20); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "multipart form with a file field is required: "+err.Error())
		return
	}
	file, header, err := r.FormFile("file")
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "file field is required")
		return
	}
	defer file.Close()
	audio, err := io.ReadAll(file)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "could not read audio file: "+err.Error())
		return
	}
	_, backend := s.firstTranscriptionAccount()
	if backend == nil {
		writeError(w, http.StatusBadRequest, "unsupported_capability", "no connected provider offers audio transcription (connect an OpenAI-compatible provider)")
		return
	}
	out, err := backend.Transcribe(r.Context(), providers.TranscriptionRequest{
		Audio: audio, Filename: header.Filename,
		Model: r.FormValue("model"), Language: r.FormValue("language"),
	})
	if err != nil {
		writeError(w, http.StatusBadGateway, "upstream_error", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"text": out.Text})
}

// handleFetch serves POST /v1/fetch (D4.1): GET a public page and
// return its extracted text, using the same fetch logic as Agent
// Mode's fetch_page (private IPs blocked, 1 MB cap). This is a
// text fetch, not a rendered browser.
func (s *Server) handleFetch(w http.ResponseWriter, r *http.Request) {
	var req struct {
		URL string `json:"url"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "invalid JSON body: "+err.Error())
		return
	}
	if strings.TrimSpace(req.URL) == "" {
		writeError(w, http.StatusBadRequest, "invalid_request", "url is required")
		return
	}
	text, err := agent.FetchPage(r.Context(), req.URL)
	if err != nil {
		writeError(w, http.StatusBadGateway, "upstream_error", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"url": req.URL, "text": text})
}

// handleVideoStatus serves GET /v1/videos/{id}: the id is
// "<provider>:<task-id>" as returned by POST /v1/videos.
func (s *Server) handleVideoStatus(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	providerID, taskID, ok := strings.Cut(id, ":")
	if !ok || providerID == "" || taskID == "" {
		writeError(w, http.StatusBadRequest, "invalid_request", "video id must be \"<provider>:<task-id>\" as returned by POST /v1/videos")
		return
	}
	_, backend := s.firstVideoAccount()
	if backend == nil {
		writeError(w, http.StatusBadRequest, "unsupported_capability", "no connected provider offers video generation (connect Runway)")
		return
	}
	out, err := backend.VideoStatus(r.Context(), taskID)
	if err != nil {
		writeError(w, http.StatusBadGateway, "upstream_error", err.Error())
		return
	}
	resp := map[string]any{
		"id":       id,
		"object":   "video",
		"status":   out.Status,
		"provider": providerID,
	}
	if out.VideoURL != "" {
		resp["video_url"] = out.VideoURL
	}
	writeJSON(w, http.StatusOK, resp)
}
