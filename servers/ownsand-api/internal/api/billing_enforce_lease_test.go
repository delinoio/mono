// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"slices"
	"testing"
	"time"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/api"
	"github.com/delinoio/mono/servers/ownsand-api/internal/app"
	"github.com/delinoio/mono/servers/ownsand-api/internal/billing"
	"github.com/delinoio/mono/servers/ownsand-api/internal/lease"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

func TestBillingEnforcementRolloverCancelsActiveAndDropsQueuedPauses(t *testing.T) {
	t.Parallel()
	ticks := make(chan time.Time, 1)
	f := newMarkerFixtureWith(t, withTwoBillingOrderSlots(t), func(o *app.Options) {
		o.LeaseRenewTicks = ticks
	})
	ids := []string{f.create(t), f.create(t)}
	slices.Sort(ids)
	active, queued := ids[0], ids[1]
	setOrgPhase(t, f.env, f.org, billing.PhaseSuspended)
	lock := holdFixtureLock(t, f.env.DB.Pool, "SELECT 1 FROM sandboxes WHERE sandbox_id = $1 FOR UPDATE", active)
	defer rollbackFixtureLock(t, lock)
	enforcer := api.NewBillingEnforcer(f.env.App.Service, time.Hour)
	startFixtureLockWorker(t, "billing enforcement worker", func(ctx context.Context) struct{} {
		enforcer.Run(ctx)
		return struct{}{}
	})
	enforcer.Kick()
	waitForBlockedFixtureQuery(t, f.env, "%sandboxes%FOR NO KEY UPDATE%", lock.Conn().PgConn().PID())
	if pausedByBilling(t, f.env, queued) {
		t.Fatal("the second sandbox must still be queued behind the blocked pause")
	}

	var original, current *lease.Period
	f.env.App.Lease.WhileHeld(func(p *lease.Period) { original = p })
	f.env.App.Lease.Release()
	ticks <- time.Now()
	f.env.WaitForLease()
	f.env.App.Lease.WhileHeld(func(p *lease.Period) { current = p })
	if original == nil || current == nil || current == original {
		t.Fatal("the same process did not acquire a new lease period")
	}
	// Hold the row until the old job returns. Closing its agent channel
	// cannot interrupt a database query that is still waiting for the row.
	barrier := startFixtureLockWorker(t, "old billing command", func(context.Context) struct{} {
		enforcer.WaitForBillingCommandsForTest()
		return struct{}{}
	})
	select {
	case <-barrier:
	case <-time.After(fixtureLockTimeout):
		t.Fatal("lease loss did not cancel the active pause while its row was locked")
	}
	for _, id := range ids {
		if pauseCommands(f.agent, id) != 0 || pausedByBilling(t, f.env, id) {
			t.Fatalf("old work ran for sandbox %s on the new lease before a fresh selection", id)
		}
	}

	finishFixtureLock(t, "roll back", lock.Rollback)
	f.agent.Close()
	f.agent.Connect()
	enforcer.Kick()
	for _, id := range ids {
		waitState(t, f.org.OwnerClient, f.org.ID, id, ownsandv1.SandboxState_SANDBOX_STATE_PAUSED)
		if !pausedByBilling(t, f.env, id) || pauseCommands(f.agent, id) != 1 {
			t.Fatalf("the fresh pass did not mark sandbox %s and send exactly one pause", id)
		}
	}
}

func TestBillingEnforcementDropsQueuedPauseAfterLeaseReacquisition(t *testing.T) {
	t.Parallel()
	for _, scenario := range []struct {
		name, lock, waiter    string
		reconnectBeforeUnlock bool
	}{
		{"ordering lock", "SELECT pg_advisory_xact_lock(" + sandboxOrderLockTestKey + ")", "", true},
		{"sandbox row", "SELECT 1 FROM sandboxes WHERE sandbox_id = $1 FOR UPDATE", "%sandboxes%", false},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			ticks := make(chan time.Time, 1)
			f := newMarkerFixtureWith(t, func(o *app.Options) {
				o.LeaseRenewTicks = ticks
			})
			sandboxID := f.create(t)
			setOrgPhase(t, f.env, f.org, billing.PhaseSuspended)
			lock := holdFixtureLock(t, f.env.DB.Pool, scenario.lock, sandboxID)

			enforcer := api.NewBillingEnforcer(f.env.App.Service, time.Hour)
			_ = startFixtureLockWorker(t, "billing enforcement worker", func(ctx context.Context) struct{} {
				enforcer.Run(ctx)
				return struct{}{}
			})
			contended := f.env.App.Service.OrderLockContentionForTest()
			enforcer.Kick()
			if scenario.waiter == "" {
				// The ordering lock is polled with pg_try_advisory_lock, so
				// PostgreSQL shows no waiting backend: wait for the
				// enforcer's attempt that found the lock held.
				testenv.Eventually(t, "the enforcer finds the ordering lock held", func() bool {
					return f.env.App.Service.OrderLockContentionForTest() > contended
				})
			} else {
				waitForBlockedFixtureQuery(t, f.env, scenario.waiter, lock.Conn().PgConn().PID())
			}
			var original, current *lease.Period
			f.env.App.Lease.WhileHeld(func(p *lease.Period) { original = p })
			if original == nil {
				t.Fatal("lease lost before the handover")
			}
			f.env.App.Lease.Release()
			ticks <- time.Now()
			f.env.WaitForLease()
			f.env.App.Lease.WhileHeld(func(p *lease.Period) { current = p })
			if current == nil || current == original {
				t.Fatal("the same process did not acquire a new lease period")
			}
			f.agent.Close()
			if scenario.reconnectBeforeUnlock {
				f.agent.Connect()
			}
			finishFixtureLock(t, "roll back", lock.Rollback)

			// Join the old command without triggering a pass in the new period.
			barrier := startFixtureLockWorker(t, "old billing command", func(context.Context) struct{} {
				enforcer.WaitForBillingCommandsForTest()
				return struct{}{}
			})
			select {
			case <-barrier:
			case <-time.After(fixtureLockTimeout):
				t.Fatal("the old billing enforcement pass did not finish")
			}
			if pausedByBilling(t, f.env, sandboxID) {
				t.Error("the old pass marked the queued sandbox")
			}
			if count := pauseCommands(f.agent, sandboxID); count != 0 {
				t.Errorf("the old pass sent %d pause commands, want 0", count)
			}
			t.Log("the same control plane acquired a new lease while the target was still locked")
			if !t.Failed() {
				t.Log("the old pass left the sandbox unmarked and sent no pause")
			}

			if !scenario.reconnectBeforeUnlock {
				f.agent.Connect()
			}
			enforcer.Kick()
			waitState(t, f.org.OwnerClient, f.org.ID, sandboxID, ownsandv1.SandboxState_SANDBOX_STATE_PAUSED)
			if !pausedByBilling(t, f.env, sandboxID) || pauseCommands(f.agent, sandboxID) != 1 {
				t.Fatal("the fresh pass did not mark the sandbox and send exactly one pause")
			}
			t.Log("the fresh pass marked the sandbox and dispatched one pause on the reconnected agent channel")
		})
	}
}

func TestBillingEnforcementChecksDatabaseLeaseExpiryBeforeMark(t *testing.T) {
	t.Parallel()
	f := newMarkerFixtureWith(t, func(o *app.Options) {
		o.LeaseRenewTicks = make(chan time.Time)
	})
	sandboxID := f.create(t)
	setOrgPhase(t, f.env, f.org, billing.PhaseSuspended)

	// Expire only the database row. The instance's confirmed local deadline
	// stays in the future, so cancellation cannot hide a missing write guard.
	ctx, cancel := context.WithTimeout(t.Context(), fixtureLockTimeout)
	defer cancel()
	if _, err := f.env.DB.Pool.Exec(ctx, "UPDATE instance_leases SET expire_time = clock_timestamp() WHERE lease_name = $1", lease.Name); err != nil {
		t.Fatal(err)
	}
	enforcer := api.NewBillingEnforcer(f.env.App.Service, time.Hour)
	done, stop := startCancelableFixtureLockWorker(t, "billing enforcement worker", func(ctx context.Context) struct{} {
		enforcer.Run(ctx)
		return struct{}{}
	})
	enforcer.Kick()
	f.agent.Eventually("the scheduled pause checks the expired database lease", func() bool {
		return countLogs(f.env, `"msg":"billing_sandbox_pause_stale"`) == 1 || pausedByBilling(t, f.env, sandboxID)
	})
	if !f.env.App.Lease.Held() || pausedByBilling(t, f.env, sandboxID) || pauseCommands(f.agent, sandboxID) != 0 {
		t.Fatal("the expired database lease did not prevent marking and dispatch while local ownership persisted")
	}
	t.Log("the database expiry prevented marking and dispatch while local ownership persisted")
	// A direct pass can still enforce billing without the scheduled lease.
	stop()
	awaitFixtureLockWorker(t, done, stop, "stop billing enforcement worker")
	if err := enforcer.Pass(ctx); err != nil {
		t.Fatalf("manual pass: %v", err)
	}
	if !pausedByBilling(t, f.env, sandboxID) || pauseCommands(f.agent, sandboxID) != 1 {
		t.Fatal("the manual pass did not mark and pause the sandbox")
	}
	t.Log("the manual pass still marked and paused the sandbox")
}
