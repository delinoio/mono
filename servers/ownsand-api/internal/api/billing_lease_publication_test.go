// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"errors"
	"testing"
	"time"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/api"
	"github.com/delinoio/mono/servers/ownsand-api/internal/app"
	"github.com/delinoio/mono/servers/ownsand-api/internal/hub"
	"github.com/delinoio/mono/servers/ownsand-api/internal/lease"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

// holdHubLock holds the hub lock of conn's hub until the returned function is
// called. It uses a guarded send whose guard blocks, because the hub runs the
// guard under its lock, so it needs no access to the hub internals.
func holdHubLock(t *testing.T, h *hub.Hub, conn *hub.Conn) (release func()) {
	t.Helper()
	entered := make(chan struct{})
	proceed := make(chan struct{})
	done := make(chan error, 1)
	errHold := errors.New("hub lock holder ends without a send")
	go func() {
		done <- h.SendWithGuardedAdmission(context.Background(), conn, &ownsandv1.AgentEnvelope{},
			func(publish func(func() error) error) error {
				return publish(func() error {
					close(entered)
					<-proceed
					return errHold
				})
			})
	}()
	select {
	case <-entered:
	case <-time.After(fixtureLockTimeout):
		t.Fatal("the hub lock holder did not reach its guard")
	}
	var once bool
	release = func() {
		if once {
			return
		}
		once = true
		close(proceed)
		select {
		case err := <-done:
			if !errors.Is(err, errHold) {
				t.Errorf("hub lock holder result = %v, want its own rejection", err)
			}
		case <-time.After(fixtureLockTimeout):
			t.Error("the hub lock holder did not finish after its release")
		}
	}
	t.Cleanup(release)
	return release
}

// waitOwnershipLockHeld waits until some caller holds the ownership lock of
// l for longer than a probe. The lease takes it for every Held call, so a Held
// call that does not return proves that a WhileHeld callback is running.
func waitOwnershipLockHeld(t *testing.T, l interface{ Held() bool }) {
	t.Helper()
	deadline := time.Now().Add(fixtureLockTimeout)
	for time.Now().Before(deadline) {
		probe := make(chan struct{})
		go func() {
			l.Held()
			close(probe)
		}()
		select {
		case <-probe:
			time.Sleep(2 * time.Millisecond)
		case <-time.After(100 * time.Millisecond):
			return
		}
	}
	t.Fatal("no WhileHeld callback holds the ownership lock")
}

type scheduledSend struct {
	err  error
	done chan struct{}
}

// TestScheduledBillingSendRechecksLeaseExpiryAtPublication checks that a
// scheduled billing command whose publication waits for the hub lock across
// the confirmed lease expiry is rejected with the lease-ended error, queues
// no envelope, and that the same period still publishes before its renewed
// deadline.
func TestScheduledBillingSendRechecksLeaseExpiryAtPublication(t *testing.T) {
	t.Parallel()
	for _, scenario := range []struct {
		name string
		// renew confirms a renewal that moves the deadline of the same
		// period before the wait.
		renew bool
		// advance is the lease clock step during the wait for the hub lock.
		// With renew, the clock is 20 seconds into the period, the previous
		// deadline is at 30 seconds and the renewed deadline at 50 seconds.
		advance time.Duration
		// wantLeaseEnded is the expected result of the send.
		wantLeaseEnded bool
	}{
		{name: "expiry crossed during the hub lock wait", advance: lease.TTL, wantLeaseEnded: true},
		{name: "past the expiry during the hub lock wait", advance: lease.TTL + time.Second, wantLeaseEnded: true},
		{name: "before the deadline", advance: lease.TTL - time.Second},
		{name: "renewed period past the previous deadline", renew: true, advance: 15 * time.Second},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			t.Parallel()
			leaseClock := testenv.NewClock()
			ticks := make(chan time.Time, 1)
			f := newMarkerFixtureWith(t, func(o *app.Options) {
				o.LeaseDeadlineNow = leaseClock.Now
				o.LeaseRenewTicks = ticks
			})
			sandboxID := f.create(t)
			svc := f.env.App.Service
			conn := svc.Hub.Live(f.dev.ID)
			if conn == nil {
				t.Fatal("the agent channel is not live")
			}
			var period *lease.Period
			if !f.env.App.Lease.WhileHeld(func(p *lease.Period) { period = p }) || period == nil {
				t.Fatal("the lease is not held")
			}
			if scenario.renew {
				// Confirm a renewal 20 seconds into the period. The period
				// then runs to 50 seconds and keeps its identity.
				leaseClock.Advance(20 * time.Second)
				ticks <- time.Now()
				testenv.Eventually(t, "the renewal to extend the period", func() bool {
					ctx, cancel := period.Context(t.Context())
					defer cancel()
					deadline, _ := ctx.Deadline()
					return time.Until(deadline) > 20*time.Second
				})
			}
			// Use the commands that the agent already received as the baseline.
			before := pauseCommands(f.agent, sandboxID)

			release := holdHubLock(t, svc.Hub, conn)
			send := &scheduledSend{done: make(chan struct{})}
			go func() {
				defer close(send.done)
				send.err = svc.SendScheduledPauseForTest(context.Background(), conn, period, sandboxID)
			}()
			// The send reserved its slot and passed the check inside
			// WhileHeld: it holds the ownership lock and waits for the hub lock.
			waitOwnershipLockHeld(t, f.env.App.Lease)
			select {
			case <-send.done:
				t.Fatalf("the send finished while the hub lock was held: %v", send.err)
			default:
			}
			// The expiry passes while the send waits. The ownership lock
			// keeps the loss transition pending.
			leaseClock.Advance(scenario.advance)
			release()
			select {
			case <-send.done:
			case <-time.After(fixtureLockTimeout):
				t.Fatal("the send did not finish after the hub lock was released")
			}

			if scenario.wantLeaseEnded {
				if !api.IsBillingLeaseEndedForTest(send.err) {
					t.Fatalf("send across the expiry = %v, want the lease-ended error", send.err)
				}
				// The queue and slot effects are asserted at the hub level
				// (TestSendWithGuardedAdmissionGuardRejectsUnderHubLock). Here
				// the loss transition closes the channel right after the send,
				// so this only checks the delivery of the rejected command.
				if got := pauseCommands(f.agent, sandboxID) - before; got != 0 {
					t.Fatalf("the agent received %d pause commands, want 0", got)
				}
				return
			}
			if send.err != nil {
				t.Fatalf("send before the deadline: %v", send.err)
			}
			f.agent.Eventually("the scheduled pause to reach the agent", func() bool {
				return pauseCommands(f.agent, sandboxID)-before == 1
			})
		})
	}
}
