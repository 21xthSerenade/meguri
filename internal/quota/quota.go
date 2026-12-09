// Package quota tracks real-time quota per account: usage recorded from
// real token counts per request, per account, per model, with warnings
// at 80% and 90% and a shared-quota model for providers whose models
// draw from one pool (e.g. subscription plans).
package quota

import "time"

// Quota is one account's usage against its limit.
type Quota struct {
	AccountID  string
	ProviderID string
	// ModelID is set for per-model quotas, empty for whole-account ones.
	ModelID   string
	Used      int64
	Limit     int64 // 0 means the provider reports no limit; Percent is then 0
	ResetAt   time.Time
	UpdatedAt time.Time
}

// Percent returns used/limit as 0-100. With no known limit it is 0.
func (q Quota) Percent() float64 {
	if q.Limit <= 0 {
		return 0
	}
	return float64(q.Used) / float64(q.Limit) * 100
}

// Remaining returns limit-used, or -1 when the limit is unknown.
func (q Quota) Remaining() int64 {
	if q.Limit <= 0 {
		return -1
	}
	r := q.Limit - q.Used
	if r < 0 {
		return 0
	}
	return r
}

// IsExceeded reports whether usage reached the limit.
func (q Quota) IsExceeded() bool {
	return q.Limit > 0 && q.Used >= q.Limit
}
