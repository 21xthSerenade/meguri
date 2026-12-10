package catalog

import (
	"github.com/21xthSerenade/meguri/internal/providers"
	"github.com/21xthSerenade/meguri/internal/providers/runway"
)

// mediaEntries are media-only providers: they have a real public API
// for their own modality, and their Chat refuses with a media-only
// message pointing at the /v1 image/audio/video endpoint that calls
// them. See internal/providers/{stability,elevenlabs,runway}.
var mediaEntries = []Entry{
	{
		ID:           "stability",
		Name:         "Stability AI",
		Tier:         providers.TierCheap,
		Auth:         providers.AuthAPIKey,
		Capabilities: []providers.Capability{providers.CapImage},
		Description:  "Stability AI image generation API (https://api.stability.ai/v1). Image-only: use POST /v1/images/generations.",
		// stability.ai/pricing is 404; the API pricing page moved
		// to the Developer Platform (verified live 2026-12-10).
		PricingURL: "https://platform.stability.ai/pricing",
		Kind:       KindMedia,
		StubReason: "Stability AI is image generation only: use POST /v1/images/generations, not chat",
		StaticModels: []providers.ModelInfo{
			{ID: "stable-diffusion-xl-1024-v1-0", DisplayName: "Stable Diffusion XL", Capabilities: []providers.Capability{providers.CapImage}},
			{ID: "stable-diffusion-v1-6", DisplayName: "Stable Diffusion v1.6", Capabilities: []providers.Capability{providers.CapImage}},
		},
	},
	{
		ID:           "elevenlabs",
		Name:         "ElevenLabs",
		Tier:         providers.TierSubscription,
		Auth:         providers.AuthAPIKey,
		Capabilities: []providers.Capability{providers.CapAudio},
		Description:  "ElevenLabs text-to-speech API (https://api.elevenlabs.io/v1). Audio-only: use POST /v1/audio/speech. Its /v1/models list is a bare array, not the {data:[...]} shape the shared client parses.",
		PricingURL:   "https://elevenlabs.io/pricing",
		Kind:         KindMedia,
		StubReason:   "ElevenLabs is audio (text-to-speech) only: use POST /v1/audio/speech, not chat",
		StaticModels: []providers.ModelInfo{
			{ID: "eleven_multilingual_v2", DisplayName: "Eleven Multilingual v2", Capabilities: []providers.Capability{providers.CapAudio}},
			{ID: "eleven_turbo_v2_5", DisplayName: "Eleven Turbo v2.5", Capabilities: []providers.Capability{providers.CapAudio}},
		},
	},
	{
		ID:           "runway",
		Name:         "Runway",
		Tier:         providers.TierSubscription,
		Auth:         providers.AuthAPIKey,
		Capabilities: []providers.Capability{providers.CapVideo},
		Description:  "Runway video generation API (https://api.runwayml.com/v1). Video-only: use POST /v1/videos (async task, poll for the result). Runway has no models list endpoint, so the model list is static.",
		PricingURL:   "https://runwayml.com/pricing",
		Kind:         KindMedia,
		StubReason:   "Runway is video generation only: use POST /v1/videos, not chat",
		StaticModels: runway.StaticModels,
	},
}
