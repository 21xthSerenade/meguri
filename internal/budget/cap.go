package budget

// CapStatus is what the budget cap says to do.
type CapStatus string

const (
	// CapOK is below 80% of budget.
	CapOK CapStatus = "ok"
	// CapWarn80 is 80% to below 100%: warn the user.
	CapWarn80 CapStatus = "warn80"
	// CapSwitchToFree is 100%: switch to free models.
	CapSwitchToFree CapStatus = "switch-to-free"
)

// Evaluate returns the cap status for the current spend.
func (b Budget) Evaluate(spent float64) CapStatus {
	if !b.HasCap() {
		return CapOK
	}
	switch pct := b.PercentUsed(spent); {
	case pct >= 100:
		return CapSwitchToFree
	case pct >= 80:
		return CapWarn80
	default:
		return CapOK
	}
}

// ShouldSwitchToFree reports whether the router must use free models
// only (budget reached).
func (b Budget) ShouldSwitchToFree(spent float64) bool {
	return b.Evaluate(spent) == CapSwitchToFree
}

// WarnAt80 reports whether the 80% warning should be shown.
func (b Budget) WarnAt80(spent float64) bool {
	return b.Evaluate(spent) == CapWarn80
}
