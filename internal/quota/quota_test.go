package quota_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/21xthSerenade/meguri/internal/quota"
)

func TestPercentAndRemaining(t *testing.T) {
	q := quota.Quota{Used: 80, Limit: 100}
	if q.Percent() != 80 {
		t.Fatalf("percent = %v, want 80", q.Percent())
	}
	if q.Remaining() != 20 {
		t.Fatalf("remaining = %d, want 20", q.Remaining())
	}
	if q.Level() != quota.LevelWarn80 {
		t.Fatalf("level = %s, want warn80", q.Level())
	}
	if q.WarningMessage() == "" {
		t.Fatal("warn80 must produce a warning message")
	}
	unknown := quota.Quota{Used: 50}
	if unknown.Percent() != 0 || unknown.Remaining() != -1 {
		t.Fatalf("no-limit quota = %v/%d, want 0/-1", unknown.Percent(), unknown.Remaining())
	}
}

func TestWarningLevels(t *testing.T) {
	cases := []struct {
		pct  float64
		want quota.WarningLevel
	}{
		{0, quota.LevelOK}, {79.9, quota.LevelOK}, {80, quota.LevelWarn80},
		{89.9, quota.LevelWarn80}, {90, quota.LevelWarn90}, {99.9, quota.LevelWarn90},
		{100, quota.LevelExceeded}, {120, quota.LevelExceeded},
	}
	for _, c := range cases {
		if got := quota.LevelFor(c.pct); got != c.want {
			t.Errorf("LevelFor(%v) = %s, want %s", c.pct, got, c.want)
		}
	}
}

func TestTrackerRecordsRealUsage(t *testing.T) {
	tr := quota.NewTracker()
	tr.SetLimit("acc1", "openai", 1000, time.Now().Add(24*time.Hour))
	tr.Record(quota.UsageEvent{AccountID: "acc1", ProviderID: "openai", ModelID: "gpt-5", PromptTokens: 600, CompletionTokens: 200})
	tr.Record(quota.UsageEvent{AccountID: "acc1", ProviderID: "openai", ModelID: "gpt-5", PromptTokens: 100, CompletionTokens: 0})
	q := tr.Get("acc1")
	if q.Used != 900 || q.Percent() != 90 {
		t.Fatalf("account quota = %+v, want used 900 / 90%%", q)
	}
	if q.Level() != quota.LevelWarn90 {
		t.Fatalf("level = %s, want warn90", q.Level())
	}
	mq := tr.GetModel("acc1", "gpt-5")
	if mq.Used != 900 {
		t.Fatalf("per-model used = %d, want 900", mq.Used)
	}
	tr.Reset("acc1")
	if got := tr.Get("acc1").Used; got != 0 {
		t.Fatalf("after reset used = %d, want 0", got)
	}
	if got := tr.Get("acc1").Limit; got != 1000 {
		t.Fatalf("after reset limit = %d, want 1000 kept", got)
	}
}

type stubRefresher struct {
	q   quota.Quota
	err error
}

func (s stubRefresher) FetchQuota(ctx context.Context, accountID string) (quota.Quota, error) {
	return s.q, s.err
}

func TestTrackerRefreshAdoptsLimitKeepsLocalUsage(t *testing.T) {
	tr := quota.NewTracker()
	tr.Record(quota.UsageEvent{AccountID: "a", ProviderID: "p", ModelID: "m", PromptTokens: 50, CompletionTokens: 50})
	r := stubRefresher{q: quota.Quota{AccountID: "a", ProviderID: "p", Limit: 1000, ResetAt: time.Now().Add(time.Hour)}}
	q, err := tr.Refresh(context.Background(), r, "a")
	if err != nil {
		t.Fatalf("Refresh: %v", err)
	}
	if q.Limit != 1000 || q.Used != 100 {
		t.Fatalf("refreshed = %+v, want limit 1000 + local used 100", q)
	}
	if _, err := tr.Refresh(context.Background(), stubRefresher{err: errors.New("no quota endpoint")}, "a"); err == nil {
		t.Fatal("Refresh with failing refresher succeeded, want error")
	}
}

func TestSharedPool(t *testing.T) {
	pools := quota.NewPools()
	p := quota.NewPool("cc-sub", []string{"cc/claude-opus-5", "cc/claude-sonnet-4-5"})
	pools.Add(p)
	if got := pools.For("cc/claude-opus-5"); got != p {
		t.Fatal("pool lookup for member model failed")
	}
	if got := pools.For("gpt-5"); got != nil {
		t.Fatal("non-member model returned a pool")
	}
	p.SetQuota(quota.Quota{Limit: 1000})
	p.AddUsage(850)
	if p.Quota().Level() != quota.LevelWarn80 {
		t.Fatalf("pool level = %s, want warn80 at 85%%", p.Quota().Level())
	}
}
