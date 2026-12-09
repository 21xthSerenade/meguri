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
}
