package router

import (
	"math/rand"
	"sort"
	"sync"
	"time"

	"github.com/21xthSerenade/meguri/internal/accounts"
	"github.com/21xthSerenade/meguri/internal/quota"
)

// RRMode is one per-provider Round Robin mode (GOAL.md: Round Robin
// lives inside each provider detail page, rotating accounts within the
// same provider).
type RRMode string

const (
	// RRSequential rotates accounts in RoundRobinOrder, one after another.
	RRSequential RRMode = "sequential"
	// RRRandom picks a random enabled account per request.
	RRRandom RRMode = "random"
	// RRMostQuotaFirst picks the account with the most quota left
	// (accounts with no known limit sort after limited ones).
	RRMostQuotaFirst RRMode = "most-quota-first"
)

// RoundRobin holds the rotation state for one provider's accounts.
type RoundRobin struct {
	Mode RRMode
	mu   sync.Mutex
	idx  int
	rng  *rand.Rand
}

// NewRoundRobin returns a RoundRobin in sequential mode.
func NewRoundRobin(mode RRMode) *RoundRobin {
	if mode == "" {
		mode = RRSequential
	}
	return &RoundRobin{Mode: mode, rng: rand.New(rand.NewSource(time.Now().UnixNano()))}
}

// Order returns the provider's accounts in the order they should be
// tried for the next request. The input is already filtered to enabled
// accounts with built providers; Order only reorders them.
func (r *RoundRobin) Order(accts []*accounts.Account, q *quota.Tracker) []*accounts.Account {
	if len(accts) <= 1 {
		return accts
	}
	switch r.Mode {
	case RRRandom:
		out := append([]*accounts.Account(nil), accts...)
		r.mu.Lock()
		r.rng.Shuffle(len(out), func(i, j int) { out[i], out[j] = out[j], out[i] })
		r.mu.Unlock()
		return out
	case RRMostQuotaFirst:
		out := append([]*accounts.Account(nil), accts...)
		sort.SliceStable(out, func(i, j int) bool {
			qi, qj := quotaOf(q, out[i].ID), quotaOf(q, out[j].ID)
			ri, rj := remaining(qi), remaining(qj)
			if (ri == nil) != (rj == nil) {
				return rj == nil // known limits first
			}
			if ri == nil {
				return false
			}
			return *ri > *rj
		})
		return out
	default: // sequential
		r.mu.Lock()
		start := r.idx % len(accts)
		r.idx = (r.idx + 1) % len(accts)
		r.mu.Unlock()
		out := make([]*accounts.Account, 0, len(accts))
		out = append(out, accts[start:]...)
		out = append(out, accts[:start]...)
		return out
	}
}

func quotaOf(q *quota.Tracker, accountID string) quota.Quota {
	if q == nil {
		return quota.Quota{}
	}
	return q.Get(accountID)
}

// remaining returns the tokens left, or nil when the limit is unknown.
func remaining(q quota.Quota) *int64 {
	if q.Limit <= 0 {
		return nil
	}
	left := q.Remaining()
	return &left
}
