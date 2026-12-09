package quota

import (
	"context"
	"time"
)

// Refresher fetches a live quota snapshot for one account from the
// provider (when the provider exposes a quota endpoint).
type Refresher interface {
	FetchQuota(ctx context.Context, accountID string) (Quota, error)
}

// Refresh asks the provider for the account's current quota and stores
// it in the tracker. A provider with no quota endpoint returns an
// error from FetchQuota; the locally tracked usage is kept instead.
func (t *Tracker) Refresh(ctx context.Context, r Refresher, accountID string) (Quota, error) {
	q, err := r.FetchQuota(ctx, accountID)
	if err != nil {
		return Quota{}, err
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if existing, ok := t.usage[accountID]; ok && q.Used == 0 {
		// Provider reports a limit but no usage: keep locally tracked
		// usage, adopt the limit and reset time.
		q.Used = existing.Used
	}
	q.UpdatedAt = time.Now()
	t.usage[accountID] = &q
	return q, nil
}
