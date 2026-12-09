package budget_test

import (
	"testing"
	"time"

	"github.com/21xthSerenade/meguri/internal/budget"
	"github.com/21xthSerenade/meguri/internal/pricing"
	"github.com/21xthSerenade/meguri/internal/providers"
)

func TestCostOfRealTokensTimesLivePrice(t *testing.T) {
	p := pricing.Price{Input: 1.25, CachedInput: 0.15, Output: 4.25, Known: true}
	u := providers.Usage{PromptTokens: 1000000, CachedPromptTokens: 500000, CompletionTokens: 1000000}
	cost, known := budget.CostOf(u, p)
	if !known {
		t.Fatal("known price reported unknown")
	}
	// 0.5M uncached * 1.25 + 0.5M cached * 0.15 + 1M out * 4.25
	want := 0.5*1.25 + 0.5*0.15 + 1*4.25
	if cost != want {
		t.Fatalf("cost = %v, want %v", cost, want)
	}
}

func TestCostOfUnknownPriceIsUnknownNotFree(t *testing.T) {
	cost, known := budget.CostOf(providers.Usage{PromptTokens: 1000, CompletionTokens: 1000}, pricing.Unknown("https://example.com/pricing"))
	if known || cost != 0 {
		t.Fatalf("unknown price cost = %v known=%v, want 0/false", cost, known)
	}
}

func TestBudgetCapWarnAndSwitch(t *testing.T) {
	b := budget.NewBudget(100, "IDR")
	if b.Evaluate(50) != budget.CapOK {
		t.Fatalf("50%% = %s, want ok", b.Evaluate(50))
	}
	if b.Evaluate(80) != budget.CapWarn80 {
		t.Fatalf("80%% = %s, want warn80", b.Evaluate(80))
	}
	if !b.WarnAt80(85) {
		t.Fatal("85% should warn")
	}
	if b.Evaluate(100) != budget.CapSwitchToFree || !b.ShouldSwitchToFree(120) {
		t.Fatalf("100%%+ = %s, want switch-to-free", b.Evaluate(100))
	}
	if b.Remaining(60) != 40 {
		t.Fatalf("remaining = %v, want 40", b.Remaining(60))
	}
	noCap := budget.NewBudget(0, "USD")
	if noCap.Evaluate(999999) != budget.CapOK {
		t.Fatal("no-cap budget must never switch")
	}
}

func TestSubBudgets(t *testing.T) {
	s := budget.NewSubBudgets()
	s.Set("openai", 50)
	if l, ok := s.Limit("openai"); !ok || l != 50 {
		t.Fatalf("limit = %v ok=%v, want 50/true", l, ok)
	}
	if got := s.PercentUsed("openai", 40); got != 80 {
		t.Fatalf("percent = %v, want 80", got)
	}
	if got := s.PercentUsed("groq", 40); got != 0 {
		t.Fatalf("uncapped provider percent = %v, want 0", got)
	}
}

func TestLedgerBreakdown(t *testing.T) {
	l := budget.NewLedger()
	l.Add("openai", 5.0, true)
	l.Add("openai", 1.0, true)
	l.Add("groq", 0.5, true)
	l.Add("muse", 3.0, false) // unknown price: not counted as spend
	if l.Total() != 6.5 {
		t.Fatalf("total = %v, want 6.5", l.Total())
	}
	if l.UnknownCount("muse") != 1 {
		t.Fatalf("muse unknown count = %d, want 1", l.UnknownCount("muse"))
	}
	bd := l.Breakdown()
	if len(bd) != 2 || bd[0].ProviderID != "openai" || bd[1].ProviderID != "groq" {
		t.Fatalf("breakdown = %+v, want openai then groq", bd)
	}
}

func TestProjection(t *testing.T) {
	// Day 10 of November (30 days), $10 spent -> $30 projected.
	now := time.Date(2026, 11, 10, 12, 0, 0, 0, time.UTC)
	if got := budget.ProjectedMonthEnd(10, now); got != 30 {
		t.Fatalf("projection = %v, want 30", got)
	}
	if budget.DaysLeft(now) != 20 {
		t.Fatalf("days left = %d, want 20", budget.DaysLeft(now))
	}
}
