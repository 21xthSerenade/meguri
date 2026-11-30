package provider

import "strings"

// NewGroq builds the Groq provider.
//
// Groq exposes an OpenAI-compatible endpoint
// (https://api.groq.com/openai/v1) that speaks the same chat-completions
// wire format, so no request/response translation is needed — only the base
// URL and key differ.
func NewGroq(name, baseURL string, keys, models []string) *openAICompatible {
	if strings.TrimSpace(baseURL) == "" {
		baseURL = "https://api.groq.com/openai/v1"
	}
	return NewOpenAICompatible(name, baseURL, keys, models)
}
