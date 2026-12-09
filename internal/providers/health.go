package providers

// EvaluateHealth turns a provider's raw state into the honest status
// shown in Settings > Providers. It never claims Ready without a
// successful upstream call.
func EvaluateHealth(disabled, hasCredential, lastOK bool, lastErr error) HealthStatus {
	if disabled {
		return HealthDisabled
	}
	if !hasCredential {
		return HealthNoKeyYet
	}
	if lastOK {
		return HealthReady
	}
	if lastErr != nil {
		if StatusCodeOf(lastErr) == 401 || StatusCodeOf(lastErr) == 403 {
			return HealthKeyRejected
		}
		return HealthNotConnected
	}
	return HealthNotConnected
}
