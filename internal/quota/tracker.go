// Package quota tracks real-time usage per account (GOAL.md:
// Real-time Quota tracking, adapted from 9Router (MIT), adapted
// to Go for Meguri). Counts come only from upstream usage reports.
package quota

import (
	"sync"
	"time"
)

// UsageEvent is one real request's token usage, recorded by the router
// from ChatResponse.Usage.
type UsageEvent struct {
	AccountID        string
	ProviderID       string
	ModelID          string
	PromptTokens     int
	CompletionTokens int
	At               time.Time
}

// Tracker records real usage events per account per model and keeps the
// running quota per account. Limits come from the provider (when it
// reports one) via SetLimit; without a limit Percent stays 0 and only
// raw usage is tracked.
type Tracker struct {
	mu     sync.RWMutex
	usage  map[string]*Quota // key: accountID
	models map[string]*Quota // key: accountID + "\x00" + modelID
}

// NewTracker returns an empty tracker.
func NewTracker() *Tracker {
	return &Tracker{
		usage:  make(map[string]*Quota),
		models: make(map[string]*Quota),
	}
}

// SetLimit records the quota limit (and reset time) for an account.
func (t *Tracker) SetLimit(accountID, providerID string, limit int64, resetAt time.Time) {
	t.mu.Lock()
	defer t.mu.Unlock()
	q, ok := t.usage[accountID]
	if !ok {
		q = &Quota{AccountID: accountID, ProviderID: providerID}
		t.usage[accountID] = q
	}
	q.Limit = limit
	q.ResetAt = resetAt
	q.UpdatedAt = time.Now()
}

// Record adds one real usage event to the account and per-model totals.
func (t *Tracker) Record(e UsageEvent) {
	if e.At.IsZero() {
		e.At = time.Now()
	}
	total := int64(e.PromptTokens + e.CompletionTokens)
	t.mu.Lock()
	defer t.mu.Unlock()
	q, ok := t.usage[e.AccountID]
	if !ok {
		q = &Quota{AccountID: e.AccountID, ProviderID: e.ProviderID, UpdatedAt: e.At}
		t.usage[e.AccountID] = q
	}
	q.Used += total
	q.UpdatedAt = e.At
	mk := e.AccountID + "\x00" + e.ModelID
	mq, ok := t.models[mk]
	if !ok {
		mq = &Quota{AccountID: e.AccountID, ProviderID: e.ProviderID, ModelID: e.ModelID, UpdatedAt: e.At}
		t.models[mk] = mq
	}
	mq.Used += total
	mq.UpdatedAt = e.At
}

// Get returns the account quota, or a zero quota when nothing is recorded.
func (t *Tracker) Get(accountID string) Quota {
	t.mu.RLock()
	defer t.mu.RUnlock()
	if q, ok := t.usage[accountID]; ok {
		return *q
	}
	return Quota{AccountID: accountID}
}

// GetModel returns the per-model quota for one account+model.
func (t *Tracker) GetModel(accountID, modelID string) Quota {
	t.mu.RLock()
	defer t.mu.RUnlock()
	if q, ok := t.models[accountID+"\x00"+modelID]; ok {
		return *q
	}
	return Quota{AccountID: accountID, ModelID: modelID}
}

// Reset clears usage for an account (e.g. after its reset time passes).
// Limits are kept.
func (t *Tracker) Reset(accountID string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if q, ok := t.usage[accountID]; ok {
		q.Used = 0
		q.UpdatedAt = time.Now()
	}
	for k, q := range t.models {
		if q.AccountID == accountID {
			t.models[k].Used = 0
			t.models[k].UpdatedAt = time.Now()
		}
	}
}
