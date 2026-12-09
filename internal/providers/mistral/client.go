package mistral

import (
	"github.com/21xthSerenade/meguri/internal/providers"
	"github.com/21xthSerenade/meguri/internal/providers/openaicompat"
)

// newClient builds the shared OpenAI-compatible client for Mistral.
func newClient(baseURL string, keys []string, cfg providers.Config) *openaicompat.Client {
	return openaicompat.New(openaicompat.Config{
		Name:    "mistral",
		BaseURL: baseURL,
		Keys:    keys,
		Models:  StaticModels,
		Headers: cfg.Headers,
	})
}
