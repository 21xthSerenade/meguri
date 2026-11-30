package provider

import "strings"

// NewGemini builds the Google Gemini provider.
//
// Gemini exposes an OpenAI-compatible endpoint
// (https://generativelanguage.googleapis.com/v1beta/openai) that speaks the
// same chat-completions wire format, so no request/response translation is
// needed — only the base URL and key differ.
func NewGemini(name, baseURL string, keys, models []string) *openAICompatible {
	if strings.TrimSpace(baseURL) == "" {
		baseURL = "https://generativelanguage.googleapis.com/v1beta/openai"
	}
	return NewOpenAICompatible(name, baseURL, keys, models)
}
