package muse

import "github.com/21xthSerenade/meguri/internal/providers"

// StaticModels is the fallback model list, used only when the live
// fetch (GET /v1/models) fails. Context window is 1,048,576 tokens for
// all Muse models (Meta Model API). Contributor variants are
// discounted, but content may be used for training: they carry a
// warning and are never the default.
var StaticModels = []providers.ModelInfo{
	{ID: "muse-spark-1.3", DisplayName: "Muse Spark 1.3", ContextTokens: 1048576, Capabilities: []providers.Capability{providers.CapChat}, Description: "Latest Muse Spark model (default)."},
	{ID: "muse-spark-1.2", DisplayName: "Muse Spark 1.2", ContextTokens: 1048576, Capabilities: []providers.Capability{providers.CapChat}},
	{ID: "muse-spark-1.1", DisplayName: "Muse Spark 1.1", ContextTokens: 1048576, Capabilities: []providers.Capability{providers.CapChat}},
	{ID: "muse-wonder-1.0", DisplayName: "Muse Wonder 1.0", ContextTokens: 1048576, Capabilities: []providers.Capability{providers.CapChat}, Description: "Preview, most capable."},
	{ID: "muse-spark-1.3-contributor", DisplayName: "Muse Spark 1.3 Contributor", ContextTokens: 1048576, Contributor: true, Capabilities: []providers.Capability{providers.CapChat}, Description: "Discounted; content may be used for training."},
	{ID: "muse-spark-1.2-contributor", DisplayName: "Muse Spark 1.2 Contributor", ContextTokens: 1048576, Contributor: true, Capabilities: []providers.Capability{providers.CapChat}, Description: "Discounted; content may be used for training."},
}

// ContributorWarning is shown when a contributor model is selected.
const ContributorWarning = "Contributor model: discounted, but your content may be used for training. Standard models are the default."
