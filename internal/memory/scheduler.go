package memory

import (
	"context"
	"time"
)

// Keeper scheduler (C4): the keeper runs automatically on the
// schedule stored in settings ("daily" or "weekly", default daily),
// plus the manual "run now" button. The scheduler never runs per
// message: it wakes once an hour, checks whether the last recorded
// keeper run is older than the schedule interval, and only then runs
// the rules keeper (proposal-only since C3, so a scheduled run can
// never change a memory without approval). The last-run timestamp
// the UI shows comes from the newest keeper_runs row
// (Service.KeeperLastRun), not from a separate clock.

// KeeperInterval returns how long a schedule waits between runs.
func KeeperInterval(schedule string) time.Duration {
	if schedule == "weekly" {
		return 7 * 24 * time.Hour
	}
	return 24 * time.Hour
}

// KeeperDue reports whether the keeper should run now: it has never
// run, or its last run finished at least one interval ago. A
// last-run time in the future (clock skew) counts as not due.
func KeeperDue(lastRun time.Time, schedule string, now time.Time) bool {
	if lastRun.IsZero() {
		return true
	}
	return !now.Before(lastRun.Add(KeeperInterval(schedule)))
}

// Scheduler runs the rules keeper on schedule. Run is the keeper
// pass to execute (normally Service.Keeper.RunRules); CheckInterval
// is how often due-ness is re-checked (default 1 hour). Start
// returns at once; the loop stops when ctx is cancelled.
type Scheduler struct {
	Service       *Service
	Run           func(ctx context.Context) (KeeperRun, error)
	CheckInterval time.Duration
}

// NewScheduler builds a Scheduler that runs the service's rules
// keeper on schedule.
func NewScheduler(svc *Service) *Scheduler {
	return &Scheduler{
		Service:       svc,
		Run:           func(ctx context.Context) (KeeperRun, error) { return svc.Keeper.RunRules(ctx) },
		CheckInterval: time.Hour,
	}
}

// RunDue runs the keeper once when it is due, and reports whether it
// ran. When memory is disabled in settings it never runs.
func (sch *Scheduler) RunDue(ctx context.Context) (bool, error) {
	st, err := sch.Service.Settings(ctx)
	if err != nil {
		return false, err
	}
	if !st.Enabled {
		return false, nil
	}
	last, found, err := sch.Service.KeeperLastRun(ctx)
	if err != nil {
		return false, err
	}
	var lastTime time.Time
	if found {
		lastTime = last.FinishedAt
		if lastTime.IsZero() {
			lastTime = last.StartedAt
		}
	}
	if !KeeperDue(lastTime, st.KeeperSchedule, time.Now().UTC()) {
		return false, nil
	}
	if _, err := sch.Run(ctx); err != nil {
		return true, err
	}
	return true, nil
}

// Start launches the scheduler loop: one due-check at once (a fresh
// install has no memories, so the first run is a no-op), then one
// every CheckInterval until ctx is cancelled.
func (sch *Scheduler) Start(ctx context.Context) {
	interval := sch.CheckInterval
	if interval <= 0 {
		interval = time.Hour
	}
	go func() {
		_, _ = sch.RunDue(ctx)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				_, _ = sch.RunDue(ctx)
			}
		}
	}()
}
