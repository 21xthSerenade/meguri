package catalog

import "github.com/21xthSerenade/meguri/internal/providers"

// disabledEntries are catalog providers whose service is discontinued.
// They stay listed for completeness (the mockup lists them) but are
// Disabled like Antigravity: never used, never charged.
var disabledEntries = []Entry{
	{
		ID:             "octoai",
		Name:           "OctoAI",
		Tier:           providers.TierCheap,
		Auth:           providers.AuthAPIKey,
		Capabilities:   []providers.Capability{providers.CapChat},
		Description:    "OctoAI (OctoML) inference API. NVIDIA acquired OctoML in September 2024 and wound down commercial access on 31 October 2024; the hosted service no longer exists.",
		Kind:           KindDisabled,
		DisabledReason: "service discontinued 31 Oct 2024 (NVIDIA acquired OctoML); the hosted API no longer exists",
		StubReason:     "OctoAI was discontinued on 31 Oct 2024 and has no API anymore",
	},
	{
		ID:             "anyscale",
		Name:           "Anyscale",
		Tier:           providers.TierCheap,
		Auth:           providers.AuthAPIKey,
		Capabilities:   []providers.Capability{providers.CapChat},
		Description:    "Anyscale Endpoints. The self-serve multi-tenant Endpoints API was sunset on 1 August 2024; LLM serving moved into the enterprise Anyscale Platform (annual contracts, no self-serve key).",
		Kind:           KindDisabled,
		DisabledReason: "self-serve Endpoints API sunset 1 Aug 2024; LLM serving is enterprise-only now",
		StubReason:     "Anyscale Endpoints was sunset on 1 Aug 2024; the self-serve API no longer exists",
	},
	{
		ID:             "yi",
		Name:           "Yi · 01.AI",
		Tier:           providers.TierFree,
		Auth:           providers.AuthAPIKey,
		Capabilities:   []providers.Capability{providers.CapChat},
		Description:    "01.AI Yi API. The documented endpoint https://api.lingyiwanwu.com/v1 answered 404 (and /v1/models 410 Gone) on the 2026-12-09 probe, so the API is discontinued or moved; no replacement endpoint is verified.",
		Kind:           KindDisabled,
		DisabledReason: "01.AI Yi API discontinued: https://api.lingyiwanwu.com/v1/models answered 410 Gone on the 2026-12-09 probe (and /v1 404)",
		StubReason:     "01.AI Yi API endpoint https://api.lingyiwanwu.com/v1 answered 404 / 410 Gone on the 2026-12-09 probe; the API appears discontinued or moved",
	},
}
