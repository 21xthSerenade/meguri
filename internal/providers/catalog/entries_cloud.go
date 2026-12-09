package catalog

import "github.com/21xthSerenade/meguri/internal/providers"

// cloudEntries are providers with a real public API whose wire format
// the shared OpenAI-compatible client cannot speak, so each has its
// own backend package: Azure (deployment paths + api-version), Bedrock
// (SigV4 + Converse API), Vertex (Gemini generateContent +
// project/location paths), Replicate (async predictions API).
var cloudEntries = []Entry{
	{
		ID:            "azure",
		Name:          "Azure OpenAI",
		Tier:          providers.TierSubscription,
		Auth:          providers.AuthAPIKey,
		Capabilities:  []providers.Capability{providers.CapChat},
		Description:   "Azure OpenAI Service. Official Microsoft account OAuth besides an API key. Chat runs under a deployment-scoped path with an api-version; set the endpoint to https://{resource}.openai.azure.com/openai/deployments/{deployment}.",
		PricingURL:    "https://azure.microsoft.com/en-us/pricing/details/cognitive-services/openai-service/",
		OAuthLoginURL: "https://portal.azure.com",
		Kind:          KindAzure,
		StubReason:    "Azure OpenAI needs a deployment endpoint: set the endpoint to https://{resource}.openai.azure.com/openai/deployments/{deployment}",
	},
	{
		ID:            "bedrock",
		Name:          "AWS Bedrock",
		Tier:          providers.TierCheap,
		Auth:          providers.AuthAPIKey,
		Capabilities:  []providers.Capability{providers.CapChat},
		Description:   "AWS Bedrock via the Converse API with SigV4 signing. The account key is the AWS access key id; set the secret access key and region as custom headers (x-aws-secret-access-key, x-aws-region).",
		PricingURL:    "https://aws.amazon.com/bedrock/pricing/",
		OAuthLoginURL: "https://console.aws.amazon.com",
		Kind:          KindBedrock,
		StubReason:    "AWS Bedrock needs an access key + secret (custom header x-aws-secret-access-key) + region (custom header x-aws-region)",
		StaticModels: []providers.ModelInfo{
			chatModel("anthropic.claude-sonnet-4-5-20250929-v1:0", 200000),
			chatModel("anthropic.claude-haiku-4-5-20251001-v1:0", 200000),
			chatModel("meta.llama3-70b-instruct-v1:0", 8192),
		},
	},
	{
		ID:            "vertex",
		Name:          "Google Vertex AI",
		Tier:          providers.TierCheap,
		Auth:          providers.AuthAPIKey,
		Capabilities:  []providers.Capability{providers.CapChat},
		Description:   "Google Vertex AI (Gemini generateContent). Set the endpoint to https://{location}-aiplatform.googleapis.com/v1/projects/{project}/locations/{location}; auth is a Google OAuth2 access token or an API key (x-goog-api-key).",
		PricingURL:    "https://cloud.google.com/vertex-ai/pricing",
		OAuthLoginURL: "https://console.cloud.google.com",
		Kind:          KindVertex,
		StubReason:    "Google Vertex AI needs a project/location endpoint: set the endpoint to https://{location}-aiplatform.googleapis.com/v1/projects/{project}/locations/{location}",
		StaticModels: []providers.ModelInfo{
			chatModel("gemini-2.5-flash", 1048576),
			chatModel("gemini-2.5-pro", 1048576),
			chatModel("gemini-2.0-flash", 1048576),
		},
	},
	{
		ID:           "replicate",
		Name:         "Replicate",
		Tier:         providers.TierCheap,
		Auth:         providers.AuthAPIKey,
		Capabilities: []providers.Capability{providers.CapChat, providers.CapImage, providers.CapVideo},
		Description:  "Replicate hosted models via the async predictions API (POST /v1/models/{owner}/{name}/predictions, then poll). Model ids are owner/name; chat models only.",
		PricingURL:   "https://replicate.com/pricing",
		Kind:         KindReplicate,
		StaticModels: []providers.ModelInfo{
			chatModel("meta/meta-llama-3-70b-instruct", 8192),
			chatModel("meta/meta-llama-3.1-405b-instruct", 131072),
			chatModel("mistralai/mistral-7b-instruct-v0.3", 32768),
		},
	},
}
