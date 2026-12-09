// Smart Combos chain providers into one virtual provider.
// Adapted from 9Router (MIT), adapted to Go for Meguri.
package router

import "sync"

// ComboMember is one (provider, model) step of a Smart Combo
// (GOAL.md: Smart Combos — a named chain of provider+model pairs tried
// in order, e.g. a subscription model first, then a cheap one, then a
// free one).
type ComboMember struct {
	ProviderID string
	Model      string
}

// Combo is a named fallback chain. The starting member rotates
// (sticky round-robin) so repeated combo calls spread load across the
// chain instead of always hammering the first member.
type Combo struct {
	// ID is the stored combo id ("" for an ad-hoc combo built in code).
	ID      string
	Name    string
	Members []ComboMember

	mu     sync.Mutex
	sticky int
}

// Order returns the members rotated to start at the sticky member, and
// advances the sticky index for the next call. Members are copied.
func (c *Combo) Order() []ComboMember {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.Members) == 0 {
		return nil
	}
	start := c.sticky % len(c.Members)
	c.sticky = (c.sticky + 1) % len(c.Members)
	out := make([]ComboMember, 0, len(c.Members))
	out = append(out, c.Members[start:]...)
	out = append(out, c.Members[:start]...)
	return out
}
