package antigravity

// QuotaEndpoint is the provider's quota endpoint, when it exposes one.
// Antigravity has its own quota separate from Gemini CLI quota, but no
// public quota API is exposed and the provider is disabled.
const QuotaEndpoint = ""

// HasQuotaEndpoint reports whether the provider exposes a quota API.
func HasQuotaEndpoint() bool { return QuotaEndpoint != "" }
