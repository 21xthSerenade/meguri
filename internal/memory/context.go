package memory

import (
	"context"
	"fmt"
	"strings"
)

// ContextBlockHeader is the fixed system block retrieved memory is
// injected as. It tells the model these are saved facts to use, not
// text to parrot back.
const ContextBlockHeader = "Meguri shared memory (facts the user has saved; use them, do not repeat them verbatim unless asked):"

// EstimateTokens approximates tokens as chars/4, the same rough
// budget the rest of Meguri uses for prompt sizing.
func EstimateTokens(text string) int {
	return len([]rune(text)) / 4
}

// ContextBuilder retrieves the top memories for a query and formats
// them as one system block under a hard token budget.
type ContextBuilder struct {
	Store *Store
	// BudgetTokens is the hard cap for the whole block (header plus
	// lines). Zero means DefaultContextBudgetTokens.
	BudgetTokens int
}

// NewContextBuilder builds a ContextBuilder over store.
func NewContextBuilder(store *Store, budgetTokens int) *ContextBuilder {
	return &ContextBuilder{Store: store, BudgetTokens: budgetTokens}
}

// Retrieve returns the formatted context block for query, plus the
// memories that made it in. It returns "" (and no memories) when
// nothing matches, so callers can skip injection entirely. The block
// never exceeds the token budget: memories are added in rank order
// until the next one would overflow, and a single oversized memory
// is truncated to what fits.
func (b *ContextBuilder) Retrieve(ctx context.Context, query string) (string, []Memory, error) {
	budget := b.BudgetTokens
	if budget <= 0 {
		budget = DefaultContextBudgetTokens
	}
	// Retrieve a few more than will fit so truncation picks the best.
	candidates, err := b.Store.Search(ctx, query, 20)
	if err != nil {
		return "", nil, err
	}
	if len(candidates) == 0 {
		return "", nil, nil
	}
	header := ContextBlockHeader
	used := EstimateTokens(header)
	var lines []string
	var included []Memory
	for i, m := range candidates {
		line := "- " + strings.TrimSpace(m.Content)
		cost := EstimateTokens(line) + 1 // +1 for the newline
		if used+cost > budget {
			if len(included) == 0 {
				// Nothing fits yet: truncate this one memory to the
				// remaining budget rather than returning nothing.
				room := (budget - used - 1) * 4
				if room <= 0 {
					break
				}
				runes := []rune(line)
				if len(runes) > room {
					line = string(runes[:room]) + "…"
				}
				lines = append(lines, line)
				included = append(included, m)
			}
			break
		}
		_ = i
		lines = append(lines, line)
		included = append(included, m)
		used += cost
	}
	if len(included) == 0 {
		return "", nil, nil
	}
	block := header + "\n" + strings.Join(lines, "\n")
	if EstimateTokens(block) > budget {
		return "", nil, fmt.Errorf("memory: context block exceeded budget after truncation")
	}
	return block, included, nil
}
