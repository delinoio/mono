// SPDX-License-Identifier: FSL-1.1-ALv2

package billing_test

import (
	"context"
	"testing"
	"time"

	"github.com/delinoio/mono/servers/ownsand-api/internal/accounts/accountstest"
	"github.com/delinoio/mono/servers/ownsand-api/internal/billing"
)

// TestRunManualPollLeavesPollsToTheCaller checks that a worker with
// ManualPoll never reads the status feed by itself, not at the first held
// lease, on KickPoll or at an interval, while its other activities still
// run, and that the default worker polls at the first held lease.
func TestRunManualPollLeavesPollsToTheCaller(t *testing.T) {
	t.Parallel()
	const tick = 20 * time.Millisecond
	polls := func(f *statusFixture) int { return f.fake.Calls(accountstest.MethodListBillingStatusChanges) }

	t.Run("manual", func(t *testing.T) {
		f := newStatusFixture(t, time.Date(2026, 11, 7, 9, 0, 0, 0, time.UTC))
		f.addOrg(t, org1)
		f.clock.Advance(billing.SuspendAfter)
		timing := billing.DefaultStatusTiming()
		timing.Tick, timing.Poll = tick, tick
		statuses := billing.NewStatuses(billing.StatusOptions{
			DB: f.db, Logger: f.logger, Now: f.clock.Now, Client: f.fake.Client(), Timing: &timing, ManualPoll: true,
		})
		startStatusRun(t, statuses, nil)

		eventuallyContext(t, "the stored suspension of the maintenance loop", func(ctx context.Context) bool {
			return f.loadContext(ctx, t, org1).Phase == billing.PhaseSuspended
		})
		statuses.KickPoll()
		time.Sleep(10 * tick)
		if got := polls(f); got != 0 {
			t.Fatalf("status feed reads of the manual worker = %d, want 0", got)
		}
		if err := statuses.Poll(t.Context()); err != nil {
			t.Fatal(err)
		}
		if got := polls(f); got != 1 {
			t.Fatalf("status feed reads after an explicit Poll = %d, want 1", got)
		}
	})

	t.Run("default", func(t *testing.T) {
		f := newStatusFixture(t, time.Date(2026, 11, 7, 9, 0, 0, 0, time.UTC))
		timing := billing.DefaultStatusTiming()
		timing.Tick, timing.Poll = tick, time.Hour
		f.runStatuses(t, timing, f.fake.Client(), func() (uint64, bool) { return 0, true }, nil)

		eventually(t, "the first poll on the held lease", func() bool { return polls(f) == 1 })
		time.Sleep(5 * tick)
		if got := polls(f); got != 1 {
			t.Fatalf("status feed reads of the default worker = %d, want 1", got)
		}
	})
}
