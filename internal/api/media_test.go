package api

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/21xthSerenade/meguri/internal/accounts"
	"github.com/21xthSerenade/meguri/internal/app"
	"github.com/21xthSerenade/meguri/internal/auth"
	"github.com/21xthSerenade/meguri/internal/budget"
	"github.com/21xthSerenade/meguri/internal/crypto"
	"github.com/21xthSerenade/meguri/internal/db"
	"github.com/21xthSerenade/meguri/internal/memory"
	"github.com/21xthSerenade/meguri/internal/observability"
	"github.com/21xthSerenade/meguri/internal/providers"
	_ "github.com/21xthSerenade/meguri/internal/providers/anthropic"
	_ "github.com/21xthSerenade/meguri/internal/providers/antigravity"
	_ "github.com/21xthSerenade/meguri/internal/providers/catalog"
	_ "github.com/21xthSerenade/meguri/internal/providers/claudecode"
	_ "github.com/21xthSerenade/meguri/internal/providers/custom"
	_ "github.com/21xthSerenade/meguri/internal/providers/deepseek"
	_ "github.com/21xthSerenade/meguri/internal/providers/gemini"
	_ "github.com/21xthSerenade/meguri/internal/providers/groq"
	_ "github.com/21xthSerenade/meguri/internal/providers/mistral"
	_ "github.com/21xthSerenade/meguri/internal/providers/muse"
	_ "github.com/21xthSerenade/meguri/internal/providers/openai"
	"github.com/21xthSerenade/meguri/internal/quota"
	"github.com/21xthSerenade/meguri/internal/router"
)

// --- fake media backends (Chat refuses, media method answers) ---

type fakeImageBackend struct{}

func (f *fakeImageBackend) Chat(ctx context.Context, req providers.ChatRequest) (providers.ChatResponse, error) {
	return providers.ChatResponse{}, errMediaOnlyImage
}
func (f *fakeImageBackend) ChatStream(ctx context.Context, req providers.ChatRequest, fn func(providers.StreamChunk) error) error {
	return errMediaOnlyImage
}
func (f *fakeImageBackend) DiscoverModels(ctx context.Context) ([]providers.ModelInfo, error) {
	return []providers.ModelInfo{{ID: "sdxl", Capabilities: []providers.Capability{providers.CapImage}}}, nil
}
func (f *fakeImageBackend) Test(ctx context.Context) error { return nil }
func (f *fakeImageBackend) HasCredential() bool            { return true }
func (f *fakeImageBackend) GenerateImage(ctx context.Context, req providers.ImageRequest) (providers.ImageResponse, error) {
	if strings.TrimSpace(req.Prompt) == "" {
		return providers.ImageResponse{}, errEmptyPrompt
	}
	return providers.ImageResponse{Images: []providers.ImageData{{B64: "aGVsbG8="}}}, nil
}

type fakeSpeechBackend struct{}

func (f *fakeSpeechBackend) Chat(ctx context.Context, req providers.ChatRequest) (providers.ChatResponse, error) {
	return providers.ChatResponse{}, errMediaOnlyAudio
}
func (f *fakeSpeechBackend) ChatStream(ctx context.Context, req providers.ChatRequest, fn func(providers.StreamChunk) error) error {
	return errMediaOnlyAudio
}
func (f *fakeSpeechBackend) DiscoverModels(ctx context.Context) ([]providers.ModelInfo, error) {
	return []providers.ModelInfo{{ID: "eleven_multilingual_v2", Capabilities: []providers.Capability{providers.CapAudio}}}, nil
}
func (f *fakeSpeechBackend) Test(ctx context.Context) error { return nil }
func (f *fakeSpeechBackend) HasCredential() bool            { return true }
func (f *fakeSpeechBackend) TextToSpeech(ctx context.Context, req providers.SpeechRequest) (providers.SpeechResponse, error) {
	if strings.TrimSpace(req.Input) == "" {
		return providers.SpeechResponse{}, errEmptyPrompt
	}
	return providers.SpeechResponse{Audio: []byte("fake-mp3"), ContentType: "audio/mpeg"}, nil
}

type fakeVideoBackend struct{}

func (f *fakeVideoBackend) Chat(ctx context.Context, req providers.ChatRequest) (providers.ChatResponse, error) {
	return providers.ChatResponse{}, errMediaOnlyVideo
}
func (f *fakeVideoBackend) ChatStream(ctx context.Context, req providers.ChatRequest, fn func(providers.StreamChunk) error) error {
	return errMediaOnlyVideo
}
func (f *fakeVideoBackend) DiscoverModels(ctx context.Context) ([]providers.ModelInfo, error) {
	return []providers.ModelInfo{{ID: "gen4_turbo", Capabilities: []providers.Capability{providers.CapVideo}}}, nil
}
func (f *fakeVideoBackend) Test(ctx context.Context) error { return nil }
func (f *fakeVideoBackend) HasCredential() bool            { return true }
func (f *fakeVideoBackend) GenerateVideo(ctx context.Context, req providers.VideoRequest) (providers.VideoResponse, error) {
	if strings.TrimSpace(req.Prompt) == "" {
		return providers.VideoResponse{}, errEmptyPrompt
	}
	return providers.VideoResponse{TaskID: "task-1", Status: "processing"}, nil
}
func (f *fakeVideoBackend) VideoStatus(ctx context.Context, taskID string) (providers.VideoResponse, error) {
	return providers.VideoResponse{TaskID: taskID, Status: "succeeded", VideoURL: "https://cdn.example/v/task-1.mp4"}, nil
}

var (
	errMediaOnlyImage = errString("Stability AI is image generation only")
	errMediaOnlyAudio = errString("ElevenLabs is text-to-speech only")
	errMediaOnlyVideo = errString("Runway is video generation only")
	errEmptyPrompt    = errString("prompt is required")
)

type errString string

func (e errString) Error() string { return string(e) }

// mediaTestServer is testServer plus Stability / ElevenLabs / Runway
// accounts backed by the fake media backends.
func mediaTestServer(t *testing.T) *Server {
	t.Helper()
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })

	reg := providers.NewRegistry()
	addMedia := func(id, name string, cap providers.Capability, backend providers.ChatBackend) {
		meta := providers.Metadata{ID: id, Name: name, Tier: providers.TierCheap, Auth: providers.AuthAPIKey, Capabilities: []providers.Capability{cap}}
		models := []providers.ModelInfo{{ID: "m1", Capabilities: []providers.Capability{cap}}}
		if err := reg.Register(id, func(cfg providers.Config) (providers.Provider, error) {
			return providers.NewBase(meta, models, backend), nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	addMedia("stability", "Stability AI", providers.CapImage, &fakeImageBackend{})
	addMedia("elevenlabs", "ElevenLabs", providers.CapAudio, &fakeSpeechBackend{})
	addMedia("runway", "Runway", providers.CapVideo, &fakeVideoBackend{})

	key := make([]byte, crypto.DeviceKeySize)
	svc, err := accounts.New(database, reg, key)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for _, a := range []struct{ id, provider string }{
		{"img1", "stability"}, {"aud1", "elevenlabs"}, {"vid1", "runway"},
	} {
		if _, err := svc.Add(ctx, db.ProviderAccount{ID: a.id, ProviderID: a.provider, Name: "Test"}, "sk-test"); err != nil {
			t.Fatal(err)
		}
	}
	tracker := quota.NewTracker()
	ledger := budget.NewLedger()
	sel := &router.Selector{Quota: tracker}
	logger := observability.NewLogger(io.Discard, observability.LevelError)
	eng, err := router.NewEngine(svc, tracker, ledger, sel, logger)
	if err != nil {
		t.Fatal(err)
	}
	srv, err := NewServer(eng, svc, &app.App{}, logger)
	if err != nil {
		t.Fatal(err)
	}
	srv.SetMemory(memory.NewService(database))
	authSvc, err := auth.New(database, key)
	if err != nil {
		t.Fatal(err)
	}
	srv.SetAuth(authSvc)
	return srv
}

func TestMediaImagesEndpoint(t *testing.T) {
	srv := mediaTestServer(t)
	rec := doReq(t, srv, "127.0.0.1:1234", "POST", "/v1/images/generations", `{"prompt":"a sakura tree","size":"1024x1024"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("images status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var out struct {
		Data []struct {
			B64 string `json:"b64_json"`
		} `json:"data"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(out.Data) != 1 || out.Data[0].B64 != "aGVsbG8=" {
		t.Fatalf("images = %+v, want one b64 image", out)
	}
}

func TestMediaSpeechEndpoint(t *testing.T) {
	srv := mediaTestServer(t)
	rec := doReq(t, srv, "127.0.0.1:1234", "POST", "/v1/audio/speech", `{"input":"halo dunia"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("speech status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); ct != "audio/mpeg" {
		t.Fatalf("Content-Type = %q, want audio/mpeg", ct)
	}
	if rec.Body.String() != "fake-mp3" {
		t.Fatalf("speech body = %q, want fake-mp3", rec.Body.String())
	}
}

func TestMediaVideosEndpoint(t *testing.T) {
	srv := mediaTestServer(t)
	rec := doReq(t, srv, "127.0.0.1:1234", "POST", "/v1/videos", `{"prompt":"a sakura petal falling"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("videos status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var out struct {
		ID     string `json:"id"`
		Status string `json:"status"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if out.ID != "runway:task-1" || out.Status != "processing" {
		t.Fatalf("videos = %+v, want runway:task-1 processing", out)
	}
	rec = doReq(t, srv, "127.0.0.1:1234", "GET", "/v1/videos/runway:task-1", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("video status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var st struct {
		Status   string `json:"status"`
		VideoURL string `json:"video_url"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&st); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if st.Status != "succeeded" || st.VideoURL != "https://cdn.example/v/task-1.mp4" {
		t.Fatalf("video status = %+v, want succeeded + video url", st)
	}
}

func TestMediaEndpointsWithoutAccount(t *testing.T) {
	srv, _ := testServer(t) // chat-only fake account, no media
	for _, tc := range []struct{ method, path, body string }{
		{"POST", "/v1/images/generations", `{"prompt":"x"}`},
		{"POST", "/v1/audio/speech", `{"input":"x"}`},
		{"POST", "/v1/videos", `{"prompt":"x"}`},
	} {
		rec := doReq(t, srv, "127.0.0.1:1234", tc.method, tc.path, tc.body)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s %s status = %d, want 400 (no media account)", tc.method, tc.path, rec.Code)
		}
		if !strings.Contains(rec.Body.String(), "unsupported_capability") {
			t.Errorf("%s %s body = %s, want unsupported_capability", tc.method, tc.path, rec.Body.String())
		}
	}
}

func TestHealthProviderCount(t *testing.T) {
	srv, _ := testServer(t)
	rec := doReq(t, srv, "127.0.0.1:1234", "GET", "/api/v3/health", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("health status = %d", rec.Code)
	}
	var health struct {
		Providers     int    `json:"providers"`
		RegistryTotal int    `json:"registry_total"`
		Note          string `json:"providers_note"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&health); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if health.Providers != 65 || health.RegistryTotal != 67 {
		t.Fatalf("health providers = %d, registry_total = %d, want 65 / 67", health.Providers, health.RegistryTotal)
	}
	if health.Note == "" {
		t.Fatal("health has no providers_note")
	}

	rec = doReq(t, srv, "127.0.0.1:1234", "GET", "/api/v3/providers", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("providers status = %d", rec.Code)
	}
	var list struct {
		Providers []struct {
			ID     string `json:"id"`
			Mockup bool   `json:"mockup"`
		} `json:"providers"`
		Extras []struct {
			ID    string `json:"id"`
			Extra bool   `json:"extra"`
		} `json:"extras"`
		Count struct {
			Mockup        int `json:"mockup"`
			RegistryTotal int `json:"registry_total"`
			Extras        int `json:"extras"`
		} `json:"count"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&list); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if list.Count.Mockup != 65 || list.Count.RegistryTotal != 67 || list.Count.Extras != 2 {
		t.Fatalf("providers count = %+v, want 65 / 67 / 2 extras", list.Count)
	}
	// B01: the providers array holds exactly the 65 mockup rows;
	// anthropic + custom live in the separate extras array.
	if len(list.Providers) != 65 {
		t.Fatalf("providers rows = %d, want exactly 65 mockup rows", len(list.Providers))
	}
	if len(list.Extras) != 2 {
		t.Fatalf("extras rows = %d, want 2 (anthropic + custom)", len(list.Extras))
	}
	extraIDs := map[string]bool{}
	for _, p := range list.Extras {
		extraIDs[p.ID] = true
		if !p.Extra {
			t.Errorf("extra %q is not marked extra", p.ID)
		}
	}
	if !extraIDs["anthropic"] || !extraIDs["custom"] {
		t.Fatalf("extras = %v, want anthropic + custom", extraIDs)
	}
	for _, p := range list.Providers {
		if !p.Mockup {
			t.Errorf("provider %q in the mockup list is not mockup-flagged", p.ID)
		}
		if p.ID == "anthropic" || p.ID == "custom" {
			t.Errorf("extra %q leaked into the mockup providers list", p.ID)
		}
	}
}
