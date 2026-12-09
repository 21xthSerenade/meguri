package custom

// QuotaEndpoint is the provider's quota endpoint, when it exposes one.
// A custom endpoint reports no quota: Meguri tracks usage locally from
// real token counts instead (internal/quota).
const QuotaEndpoint = ""

// HasQuotaEndpoint reports whether the provider exposes a quota API.
func HasQuotaEndpoint() bool { return QuotaEndpoint != "" }
