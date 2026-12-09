package claudecode

// QuotaEndpoint is the provider's quota endpoint, when it exposes one.
// Claude Code subscription quota is not exposed via an API: Meguri
// tracks usage locally from real token counts instead (internal/quota),
// and the subscription models share one pool (quota.Pool).
const QuotaEndpoint = ""

// HasQuotaEndpoint reports whether the provider exposes a quota API.
func HasQuotaEndpoint() bool { return QuotaEndpoint != "" }
