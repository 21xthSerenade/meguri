package budget

// SubBudgets are per-provider monthly caps inside the main budget.
type SubBudgets struct {
	limits map[string]float64
}

// NewSubBudgets returns an empty per-provider cap set.
func NewSubBudgets() *SubBudgets { return &SubBudgets{limits: make(map[string]float64)} }

// Set caps one provider's monthly spend. A limit of 0 removes the cap.
func (s *SubBudgets) Set(providerID string, limit float64) {
	if limit <= 0 {
		delete(s.limits, providerID)
		return
	}
	s.limits[providerID] = limit
}

// Limit returns the cap for a provider, and whether one is set.
func (s *SubBudgets) Limit(providerID string) (float64, bool) {
	l, ok := s.limits[providerID]
	return l, ok
}

// PercentUsed returns spent/limit as 0-100 for one provider, or 0 when
// the provider has no sub-budget.
func (s *SubBudgets) PercentUsed(providerID string, spent float64) float64 {
	l, ok := s.limits[providerID]
	if !ok || l <= 0 {
		return 0
	}
	return spent / l * 100
}
