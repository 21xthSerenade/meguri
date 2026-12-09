package anthropic

// QuotaEndpoint is the provider's quota endpoint, when it exposes one.
// Empty means the provider reports no quota: Meguri tracks usage
// locally from real token counts instead (internal/quota).
const QuotaEndpoint = ""

// HasQuotaEndpoint reports whether the provider exposes a quota API.
func HasQuotaEndpoint() bool { return QuotaEndpoint != "" }
