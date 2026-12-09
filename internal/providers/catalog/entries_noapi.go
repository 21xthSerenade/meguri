package catalog

import "github.com/21xthSerenade/meguri/internal/providers"

// noAPIEntries are catalog providers with NO public API Meguri can
// call, registered with correct metadata so the UI can show them
// honestly. Chat, Test and DiscoverModels refuse with the StubReason,
// which names the real cause:
//
//   - IDE / subscription products (cursor, windsurf, codeium, cody,
//     tabnine, jetbrains, amazonq): no public chat-completions API;
//     the OAuth login is an unofficial subscription lane.
//   - metaai: no public API for the Meta AI app itself; the detail
//     page points at the muse and llama providers instead.
//   - midjourney: no official public API; unofficial bots stay
//     unsupported.
//   - aleph: enterprise-only (per-deployment URL); the 2026-12-09
//     probe could not confirm a Responses-shaped endpoint (the
//     gateway 401s every path, even nonsense ones, and POSTs time
//     out), so no client is shipped and nothing is faked.
//
// Nothing here pretends to work: a NoAPI provider reports No key yet
// with no key, and Not connected after a refused call.
var noAPIEntries = []Entry{
	{
		ID:              "cursor",
		Name:            "Cursor",
		Tier:            providers.TierSubscription,
		Auth:            providers.AuthOAuth,
		Capabilities:    []providers.Capability{providers.CapChat},
		Description:     "Cursor AI IDE subscription. No public chat-completions API; the Cursor account login is an unofficial OAuth lane for routers.",
		OAuthLoginURL:   "https://cursor.com",
		OAuthUnofficial: true,
		RiskWarning:     "Unofficial OAuth via the Cursor account login: proxying a Cursor subscription can violate Cursor terms and risk the account; use your own account.",
		Kind:            KindNoAPI,
		StubReason:      "Cursor has no public chat API: the subscription is used inside the Cursor IDE only, and no proxy path is built in this slice",
	},
	{
		ID:              "windsurf",
		Name:            "Windsurf",
		Tier:            providers.TierSubscription,
		Auth:            providers.AuthOAuth,
		Capabilities:    []providers.Capability{providers.CapChat},
		Description:     "Windsurf AI IDE subscription. No public chat-completions API; the Windsurf account login is an unofficial OAuth lane for routers.",
		OAuthLoginURL:   "https://windsurf.com",
		OAuthUnofficial: true,
		RiskWarning:     "Unofficial OAuth via the Windsurf account login: proxying a Windsurf subscription can violate Windsurf terms and risk the account; use your own account.",
		Kind:            KindNoAPI,
		StubReason:      "Windsurf has no public chat API: the subscription is used inside the Windsurf IDE only, and no proxy path is built in this slice",
	},
	{
		ID:              "codeium",
		Name:            "Codeium",
		Tier:            providers.TierFree,
		Auth:            providers.AuthOAuth,
		Capabilities:    []providers.Capability{providers.CapChat},
		Description:     "Codeium (Exafunction) AI coding subscription. No public chat-completions API; the Codeium account login is an unofficial OAuth lane for routers.",
		OAuthLoginURL:   "https://codeium.com",
		OAuthUnofficial: true,
		RiskWarning:     "Unofficial OAuth via the Codeium account login: proxying a Codeium subscription can violate Codeium terms and risk the account; use your own account.",
		Kind:            KindNoAPI,
		StubReason:      "Codeium has no public chat API: the subscription is used inside the Codeium/Windsurf extensions only, and no proxy path is built in this slice",
	},
	{
		ID:              "cody",
		Name:            "Sourcegraph Cody",
		Tier:            providers.TierSubscription,
		Auth:            providers.AuthOAuth,
		Capabilities:    []providers.Capability{providers.CapChat},
		Description:     "Sourcegraph Cody subscription. No public chat-completions API for routers; the Sourcegraph account login is an unofficial OAuth lane.",
		OAuthLoginURL:   "https://sourcegraph.com",
		OAuthUnofficial: true,
		RiskWarning:     "Unofficial OAuth via the Sourcegraph account login: proxying a Cody subscription can violate Sourcegraph terms and risk the account; use your own account.",
		Kind:            KindNoAPI,
		StubReason:      "Sourcegraph Cody has no public chat API for routers (enterprise instances use their own Cody Gateway); no proxy path is built in this slice",
	},
	{
		ID:              "amazonq",
		Name:            "Amazon Q",
		Tier:            providers.TierSubscription,
		Auth:            providers.AuthOAuth,
		Capabilities:    []providers.Capability{providers.CapChat},
		Description:     "Amazon Q Developer via AWS Builder ID (device flow). No public OpenAI-compatible chat API; the Builder ID login is an unofficial OAuth lane for routers.",
		OAuthLoginURL:   "https://profile.aws.amazon.com",
		OAuthUnofficial: true,
		RiskWarning:     "Unofficial OAuth via AWS Builder ID: proxying an Amazon Q subscription can violate AWS terms and risk the account; use your own account.",
		Kind:            KindNoAPI,
		StubReason:      "Amazon Q has no public OpenAI-compatible chat API: it is used inside IDEs and the AWS console via Builder ID, and no proxy path is built in this slice",
	},
	{
		ID:           "tabnine",
		Name:         "Tabnine",
		Tier:         providers.TierSubscription,
		Auth:         providers.AuthAPIKey,
		Capabilities: []providers.Capability{providers.CapChat},
		Description:  "Tabnine AI coding subscription. No public chat-completions API verified for routers.",
		Kind:         KindNoAPI,
		StubReason:   "Tabnine has no public chat API verified for routers, and no proxy path is built in this slice",
	},
	{
		ID:           "jetbrains",
		Name:         "JetBrains AI",
		Tier:         providers.TierSubscription,
		Auth:         providers.AuthAPIKey,
		Capabilities: []providers.Capability{providers.CapChat},
		Description:  "JetBrains AI subscription (JetBrains IDEs). No public chat-completions API verified for routers.",
		Kind:         KindNoAPI,
		StubReason:   "JetBrains AI has no public chat API verified for routers, and no proxy path is built in this slice",
	},
	{
		ID:           "metaai",
		Name:         "Meta AI",
		Tier:         providers.TierFree,
		Auth:         providers.AuthAPIKey,
		Capabilities: []providers.Capability{providers.CapChat},
		Description:  "Meta AI app. There is no public chat API for the Meta AI app itself; use Muse AI (api.meta.ai) or the Llama API (api.llama.com) instead.",
		Kind:         KindNoAPI,
		StubReason:   "Meta AI has no public chat API; use the Muse AI or Llama providers instead",
	},
	{
		ID:           "midjourney",
		Name:         "Midjourney API",
		Tier:         providers.TierSubscription,
		Auth:         providers.AuthAPIKey,
		Capabilities: []providers.Capability{providers.CapImage},
		Description:  "Midjourney image generation. There is no official public Midjourney API; only unofficial bots exist, which Meguri does not support.",
		Kind:         KindNoAPI,
		StubReason:   "Midjourney has no official public API; unofficial bots are not supported",
	},
	{
		ID:           "aleph",
		Name:         "Aleph Alpha",
		Tier:         providers.TierCheap,
		Auth:         providers.AuthAPIKey,
		Capabilities: []providers.Capability{providers.CapChat},
		Description:  "Aleph Alpha PhariaAI is enterprise-only (contact sales, per-deployment URL). The 2026-12-09 probe could not confirm a Responses-shaped endpoint: the gateway answers 401 for every path (including nonsense paths) and POSTs time out, so no client is shipped.",
		Kind:         KindNoAPI,
		StubReason:   "Aleph Alpha is enterprise-only (per-deployment URL) and its Responses-shaped endpoint could not be confirmed by the 2026-12-09 probe (gateway 401s all paths, POSTs time out); no client is shipped",
	},
}
