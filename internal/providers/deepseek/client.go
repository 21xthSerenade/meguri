package deepseek

import (
	"github.com/21xthSerenade/meguri/internal/providers"
	"github.com/21xthSerenade/meguri/internal/providers/openaicompat"
)

// newClient builds the shared OpenAI-compatible client for DeepSeek.
func newClient(baseURL string, keys []string, cfg providers.Config) *openaicompat.Client {
	return openaicompat.New(openaicompat.Config{
		Name:    "deepseek",
		BaseURL: baseURL,
		Keys:    keys,
		Models:  StaticModels,
		Headers: cfg.Headers,
	})
}
