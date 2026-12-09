package budget

import (
	"sort"
	"sync"
)

// Ledger records real spend per provider for the current month.
type Ledger struct {
	mu    sync.RWMutex
	spent map[string]float64
	// unknown counts spend whose price was UNKNOWN (cost not counted).
	unknown map[string]int
}

// NewLedger returns an empty spend ledger.
func NewLedger() *Ledger {
	return &Ledger{spent: make(map[string]float64), unknown: make(map[string]int)}
}

// Add records a cost for a provider. When known is false the spend is
// counted as unknown-priced, not as zero cost.
func (l *Ledger) Add(providerID string, cost float64, known bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if known {
		l.spent[providerID] += cost
	} else {
		l.unknown[providerID]++
	}
}

// Spent returns one provider's recorded spend.
func (l *Ledger) Spent(providerID string) float64 {
	l.mu.RLock()
	defer l.mu.RUnlock()
	return l.spent[providerID]
}

// UnknownCount returns how many of a provider's requests had an
// unknown price (and so are missing from the spend).
func (l *Ledger) UnknownCount(providerID string) int {
	l.mu.RLock()
	defer l.mu.RUnlock()
	return l.unknown[providerID]
}

// Total returns all recorded spend.
func (l *Ledger) Total() float64 {
	l.mu.RLock()
	defer l.mu.RUnlock()
	var total float64
	for _, v := range l.spent {
		total += v
	}
	return total
}

// TotalUnknown returns how many requests across all providers had an
// unknown price (and so are missing from the spend total). Added for
// the v0.3.0 UI slice: the budget page must show the unknown-priced
// request count next to the spent total, never as zero cost.
func (l *Ledger) TotalUnknown() int {
	l.mu.RLock()
	defer l.mu.RUnlock()
	var total int
	for _, v := range l.unknown {
		total += v
	}
	return total
}

// Breakdown returns per-provider spend, highest first.
func (l *Ledger) Breakdown() []ProviderSpend {
	l.mu.RLock()
	defer l.mu.RUnlock()
	out := make([]ProviderSpend, 0, len(l.spent))
	for id, v := range l.spent {
		out = append(out, ProviderSpend{ProviderID: id, Spent: v, UnknownRequests: l.unknown[id]})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Spent > out[j].Spent })
	return out
}

// ProviderSpend is one provider's share of the month's spend.
type ProviderSpend struct {
	ProviderID      string
	Spent           float64
	UnknownRequests int
}
