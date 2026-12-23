// SPDX-License-Identifier: FSL-1.1-ALv2

package billing_test

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/delinoio/mono/servers/ownsand-api/internal/accounts/accountstest"
	"github.com/delinoio/mono/servers/ownsand-api/internal/billing"
)

// TestRunManualUnlinkRetry checks that the lease holder's status worker
// retries a due pending unlink in its first iteration by default, and starts
// no retry batch with ManualUnlinkRetry, so only an explicit
// RetryPendingUnlinks call sends the unlink.
func TestRunManualUnlinkRetry(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		manual bool
	}{
		{"default retries automatically", false},
		{"manual option leaves the retry to the caller", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newStatusFixture(t, time.Date(2026, 11, 7, 9, 0, 0, 0, time.UTC))
			f.addOrg(t, org1)
			f.link(t, org1, accountA)
			f.addPendingUnlink(t, org1)
			f.clock.Advance(time.Second)

			ctx, cancel := context.WithCancel(context.Background())
			var workers sync.WaitGroup
			defer func() { cancel(); workers.Wait() }()
			// A long tick leaves the first iteration as the only one.
			timing := billing.DefaultStatusTiming()
			timing.Tick = time.Hour
			timing.Poll = time.Hour
			worker := billing.NewStatuses(billing.StatusOptions{
				DB: f.db, Logger: f.logger, Now: f.clock.Now, Client: f.fake.Client(), Metrics: f.registry, Timing: &timing,
				Ownership:         func() (uint64, bool) { return 0, true },
				ManualUnlinkRetry: tc.manual,
			})
			workers.Go(func() { worker.Run(ctx) })

			if !tc.manual {
				eventuallyContext(t, "the automatic retry of the due unlink", func(ctx context.Context) bool {
					_, _, pending := f.pendingUnlinkContext(ctx, t, org1)
					return !pending
				})
				if n := f.fake.Calls(accountstest.MethodUnlinkOrganization); n != 1 {
					t.Fatalf("UnlinkOrganization calls = %d, want 1", n)
				}
				return
			}
			// The first iteration records the gauges after it would have
			// started a retry batch.
			eventually(t, "the first iteration of the worker", func() bool {
				unlinks, ok := f.registry.gauge(t, "ownsand_billing_pending_unlinks")
				return ok && unlinks == 1
			})
			if n := f.fake.Calls(accountstest.MethodUnlinkOrganization); n != 0 {
				t.Fatalf("UnlinkOrganization calls = %d, want 0 with ManualUnlinkRetry", n)
			}
			if _, _, pending := f.pendingUnlink(t, org1); !pending {
				t.Fatal("the pending unlink was removed without an explicit retry")
			}
			if err := worker.RetryPendingUnlinks(ctx); err != nil {
				t.Fatal(err)
			}
			if n := f.fake.Calls(accountstest.MethodUnlinkOrganization); n != 1 {
				t.Fatalf("UnlinkOrganization calls after an explicit retry = %d, want 1", n)
			}
			if _, _, pending := f.pendingUnlink(t, org1); pending {
				t.Fatal("the pending unlink stayed after an explicit retry")
			}
		})
	}
}
