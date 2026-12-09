// Package budget tracks the user's monthly budget in their home
// currency, with sub-budgets per provider, real cost from real tokens
// times live model prices, a per-provider breakdown, an end-of-month
// projection, and a cap: warn at 80%, switch to free models at 100%.
package budget

// Budget is the user's monthly budget.
type Budget struct {
	// MonthlyLimit is the cap in the user's currency (see Currency).
	MonthlyLimit float64
	// Currency is the home currency: USD, IDR or JPY.
	Currency string
}

// NewBudget builds a monthly budget. A limit of 0 means no cap.
func NewBudget(monthlyLimit float64, currency string) Budget {
	if currency == "" {
		currency = "USD"
	}
	return Budget{MonthlyLimit: monthlyLimit, Currency: currency}
}

// PercentUsed returns spent/limit as 0-100. With no cap it is 0.
func (b Budget) PercentUsed(spent float64) float64 {
	if b.MonthlyLimit <= 0 {
		return 0
	}
	return spent / b.MonthlyLimit * 100
}

// Remaining returns limit-spent (negative when over budget).
func (b Budget) Remaining(spent float64) float64 {
	return b.MonthlyLimit - spent
}

// HasCap reports whether a cap is set.
func (b Budget) HasCap() bool { return b.MonthlyLimit > 0 }
