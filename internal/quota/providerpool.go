package quota

import "sync"

// Pool is a shared quota: several models draw from one limit (for
// example the models on one subscription plan). One bar is shown for
// the whole pool, not one per model.
type Pool struct {
	ID     string
	Models []string
	quota  Quota
}

// NewPool builds a shared-quota pool for models.
func NewPool(id string, models []string) *Pool {
	return &Pool{ID: id, Models: append([]string(nil), models...)}
}

// Contains reports whether modelID draws from this pool.
func (p *Pool) Contains(modelID string) bool {
	for _, m := range p.Models {
		if m == modelID {
			return true
		}
	}
	return false
}

// SetQuota replaces the pool quota snapshot.
func (p *Pool) SetQuota(q Quota) { p.quota = q }

// Quota returns the pool's quota snapshot.
func (p *Pool) Quota() Quota { return p.quota }

// AddUsage adds tokens to the shared pool total.
func (p *Pool) AddUsage(tokens int64) { p.quota.Used += tokens }

// Pools is the registry of shared-quota pools, keyed by model ID.
type Pools struct {
	mu      sync.RWMutex
	pools   []*Pool
	byModel map[string]*Pool
}

// NewPools returns an empty pool registry.
func NewPools() *Pools { return &Pools{byModel: make(map[string]*Pool)} }

// Add registers a pool.
func (ps *Pools) Add(p *Pool) {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	ps.pools = append(ps.pools, p)
	for _, m := range p.Models {
		ps.byModel[m] = p
	}
}

// For returns the pool a model draws from, or nil when the model has
// its own quota.
func (ps *Pools) For(modelID string) *Pool {
	ps.mu.RLock()
	defer ps.mu.RUnlock()
	return ps.byModel[modelID]
}
