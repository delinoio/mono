// SPDX-License-Identifier: FSL-1.1-ALv2

package billing_test

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"

	accountsv1 "github.com/delinoio/mono/protos/delino/accounts/v1"
	"github.com/delinoio/mono/protos/delino/accounts/v1/accountsv1connect"
	"github.com/delinoio/mono/servers/ownsand-api/internal/accounts/accountstest"
	"github.com/delinoio/mono/servers/ownsand-api/internal/billing"
)

// TestRunSlowPendingUnlinkDoesNotDelayWorker checks that an UnlinkOrganization
// call that does not return does not hold back the status polls, the polls
// that a lease handover kicks or the recording of time-based suspensions:
// the retries of pending unlinks run apart from the other steps of the
// status worker.
func TestRunSlowPendingUnlinkDoesNotDelayWorker(t *testing.T) {
	t.Parallel()
	t0 := time.Date(2026, 11, 7, 9, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name string
		poll time.Duration
		// kick is true when the poll interval is too long for anything but
		// KickPoll to cause the second poll.
		kick bool
	}{
		{"poll cadence", 100 * time.Millisecond, false},
		{"lease handover kick", time.Hour, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newStatusFixture(t, t0)
			f.addOrg(t, org1)
			f.link(t, org1, accountA)
			f.addPendingUnlink(t, org1)
			// org2 is unlinked and blocked from its creation: three days later,
			// Advance stores the suspension.
			f.addOrg(t, org2)
			gate := f.fake.Hold(accountstest.MethodUnlinkOrganization)
			timing := billing.StatusTiming{Poll: tc.poll, Tick: 20 * time.Millisecond, UnlinkBackoffMin: time.Hour, UnlinkBackoffMax: 2 * time.Hour}
			statuses, worker := f.runStatuses(t, timing, f.fake.Client(), nil, gate)

			gate.WaitForEntry(t, worker.results)
			polls := func() int { return f.fake.Calls(accountstest.MethodListBillingStatusChanges) }
			eventually(t, "the poll of the first step", func() bool { return polls() >= 1 })
			base := polls()
			if tc.kick {
				statuses.KickPoll()
				eventually(t, "the poll after a kick while an unlink is in flight", func() bool { return polls() >= base+1 })
			} else {
				eventually(t, "two polls while an unlink is in flight", func() bool { return polls() >= base+2 })
			}

			f.clock.Advance(billing.SuspendAfter + time.Hour)
			eventuallyContext(t, "the time-based suspension while an unlink is in flight", func(ctx context.Context) bool {
				return f.loadContext(ctx, t, org2).Phase == billing.PhaseSuspended
			})
			if n := f.fake.Calls(accountstest.MethodUnlinkOrganization); n != 1 {
				t.Fatalf("UnlinkOrganization calls = %d while the first call is held, want 1", n)
			}

			if _, _, linked := f.fake.Link(org1); !linked {
				t.Fatal("the unlink took effect while the call was held")
			}

			// The retries go on once the call returns.
			gate.Release()
			eventuallyContext(t, "the confirmed unlink", func(ctx context.Context) bool {
				_, _, ok := f.pendingUnlinkContext(ctx, t, org1)
				return !ok
			})
			if _, _, linked := f.fake.Link(org1); linked {
				t.Fatal("delino-accounts still has the link")
			}
			if n := f.fake.Calls(accountstest.MethodUnlinkOrganization); n != 1 {
				t.Fatalf("UnlinkOrganization calls = %d, want 1: the pending unlink was sent twice", n)
			}
		})
	}
}

// TestRunStopsWithSlowPendingUnlink checks that cancellation reaches the
// pending unlink call and that Run waits for the retry batch to exit.
func TestRunStopsWithSlowPendingUnlink(t *testing.T) {
	t.Parallel()
	f := newStatusFixture(t, time.Date(2026, 11, 7, 9, 0, 0, 0, time.UTC))
	f.addOrg(t, org1)
	f.link(t, org1, accountA)
	f.addPendingUnlink(t, org1)
	gate := f.fake.Hold(accountstest.MethodUnlinkOrganization)
	timing := billing.StatusTiming{Poll: time.Hour, Tick: 20 * time.Millisecond, UnlinkBackoffMin: time.Hour, UnlinkBackoffMax: 2 * time.Hour}
	client := &heldUnlinkClient{
		UsageServiceClient: f.fake.Client(),
		result:             make(chan error, 1),
		release:            make(chan struct{}),
		exited:             make(chan struct{}),
	}
	// Release the call even when an assertion fails, before worker cleanup joins it.
	release := sync.OnceFunc(func() { close(client.release) })
	defer release()

	_, worker := f.runStatuses(t, timing, client, nil, gate)
	gate.WaitForEntry(t, worker.results)
	worker.cancel()
	if err := receive(t, client.result, "client-side unlink cancellation"); connect.CodeOf(err) != connect.CodeCanceled {
		t.Fatalf("UnlinkOrganization returned %v, want canceled", err)
	}

	// Give Run time to return early if it does not join the blocked batch.
	select {
	case <-worker.exited:
		t.Fatal("Run exited while the canceled unlink call was still held")
	case <-time.After(200 * time.Millisecond):
	}
	release()
	if err := worker.waitForResult(t); err != nil {
		t.Fatal(err)
	}
	select {
	case <-client.exited:
	default:
		t.Fatal("Run exited before the unlink call returned")
	}
}

type heldUnlinkClient struct {
	accountsv1connect.UsageServiceClient
	result  chan error
	release chan struct{}
	exited  chan struct{}
}

func (c *heldUnlinkClient) UnlinkOrganization(ctx context.Context, req *connect.Request[accountsv1.UnlinkOrganizationRequest]) (*connect.Response[accountsv1.UnlinkOrganizationResponse], error) {
	defer close(c.exited)
	resp, err := c.UsageServiceClient.UnlinkOrganization(ctx, req)
	c.result <- err
	// Hold the client method after the RPC has observed cancellation. The
	// retry batch cannot return until this method does.
	<-c.release
	return resp, err
}

// TestRetryPendingUnlinksStopsWithoutLease checks that a retry batch sends
// nothing without the lease and stops at the next row when the lease is lost
// during the batch.
func TestRetryPendingUnlinksStopsWithoutLease(t *testing.T) {
	t.Parallel()
	t0 := time.Date(2026, 11, 7, 9, 0, 0, 0, time.UTC)
	f := newStatusFixture(t, t0)
	ctx := t.Context()
	f.addOrg(t, org1)
	f.addOrg(t, org2)
	f.link(t, org1, accountA)
	f.link(t, org2, accountA)
	// org1 is due earlier than org2, so the batch handles it first.
	f.addPendingUnlink(t, org1)
	f.clock.Advance(time.Second)
	f.addPendingUnlink(t, org2)
	f.clock.Advance(time.Second)

	var mu sync.Mutex
	isHeld := false
	setHeld := func(v bool) { mu.Lock(); isHeld = v; mu.Unlock() }
	statuses := billing.NewStatuses(billing.StatusOptions{DB: f.db, Logger: f.logger, Now: f.clock.Now, Client: f.fake.Client(),
		Ownership: func() (uint64, bool) { mu.Lock(); defer mu.Unlock(); return 0, isHeld }})

	if err := statuses.RetryPendingUnlinks(ctx); err != nil {
		t.Fatal(err)
	}
	if n := f.fake.Calls(accountstest.MethodUnlinkOrganization); n != 0 {
		t.Fatalf("a batch without the lease sent %d unlinks", n)
	}

	setHeld(true)
	gate := f.fake.Hold(accountstest.MethodUnlinkOrganization)
	worker := startStatusWorker(t, "RetryPendingUnlinks", gate, statuses.RetryPendingUnlinks)
	gate.WaitForEntry(t, worker.results)
	setHeld(false)
	gate.Release()
	if err := gate.WaitForResult(t, worker.results); err != nil {
		t.Fatal(err)
	}
	if n := f.fake.Calls(accountstest.MethodUnlinkOrganization); n != 1 {
		t.Fatalf("UnlinkOrganization calls = %d, want 1: the batch went on after the lease was lost", n)
	}
	if _, _, ok := f.pendingUnlink(t, org1); ok {
		t.Fatal("the first pending unlink stayed after a success")
	}
	if _, _, ok := f.pendingUnlink(t, org2); !ok {
		t.Fatal("the second pending unlink was handled after the lease was lost")
	}
}

// leaseControl is a controllable Ownership function for retry batch tests.
type leaseControl struct {
	mu    sync.Mutex
	epoch uint64
	held  bool
}

func (l *leaseControl) set(epoch uint64, held bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.epoch, l.held = epoch, held
}

func (l *leaseControl) ownership() (uint64, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.epoch, l.held
}

// newTwoRowUnlinkFixture adds two linked organizations with pending unlinks,
// org1 due earlier than org2, and returns a Statuses that follows lease.
func newTwoRowUnlinkFixture(t *testing.T, lease *leaseControl) (*statusFixture, *billing.Statuses) {
	t.Helper()
	f := newStatusFixture(t, time.Date(2026, 11, 7, 9, 0, 0, 0, time.UTC))
	f.addOrg(t, org1)
	f.addOrg(t, org2)
	f.link(t, org1, accountA)
	f.link(t, org2, accountA)
	f.addPendingUnlink(t, org1)
	f.clock.Advance(time.Second)
	f.addPendingUnlink(t, org2)
	f.clock.Advance(time.Second)
	statuses := billing.NewStatuses(billing.StatusOptions{DB: f.db, Logger: f.logger, Now: f.clock.Now, Client: f.fake.Client(), Ownership: lease.ownership})
	return f, statuses
}

// TestRetryPendingUnlinksStopsAfterLeaseEpochChange checks that a retry batch
// that a lease loss and reacquisition in a new lease period overtook finishes
// its row in progress, starts no further row from its stale list and leaves
// the unvisited row due for a batch of the new period.
func TestRetryPendingUnlinksStopsAfterLeaseEpochChange(t *testing.T) {
	t.Parallel()
	lease := &leaseControl{}
	f, statuses := newTwoRowUnlinkFixture(t, lease)

	lease.set(1, true)
	gate := f.fake.Hold(accountstest.MethodUnlinkOrganization)
	worker := startStatusWorker(t, "RetryPendingUnlinks", gate, statuses.RetryPendingUnlinks)
	gate.WaitForEntry(t, worker.results)
	// Lose the lease and reacquire it in a new period while org1 is in flight.
	lease.set(1, false)
	lease.set(2, true)
	gate.Release()
	if err := gate.WaitForResult(t, worker.results); err != nil {
		t.Fatal(err)
	}
	if n := f.fake.Calls(accountstest.MethodUnlinkOrganization); n != 1 {
		t.Fatalf("UnlinkOrganization calls = %d, want 1: the batch went on in a new lease period", n)
	}
	if _, _, ok := f.pendingUnlink(t, org1); ok {
		t.Fatal("the row in progress stayed after a success")
	}
	if _, next, ok := f.pendingUnlink(t, org2); !ok || next.After(f.clock.Now()) {
		t.Fatalf("the unvisited row: next=%v ok=%v, want it present and still due", next, ok)
	}

	// A fresh batch under the new epoch processes the left-over row.
	if err := statuses.RetryPendingUnlinks(t.Context()); err != nil {
		t.Fatal(err)
	}
	if n := f.fake.Calls(accountstest.MethodUnlinkOrganization); n != 2 {
		t.Fatalf("UnlinkOrganization calls = %d after the fresh batch, want 2", n)
	}
	if _, _, ok := f.pendingUnlink(t, org2); ok {
		t.Fatal("the second pending unlink stayed after the fresh batch")
	}
}

// TestRetryPendingUnlinksSteadyEpochHandlesAllRows checks that a batch in an
// unchanged lease period keeps the oldest-first order and sends every row.
func TestRetryPendingUnlinksSteadyEpochHandlesAllRows(t *testing.T) {
	t.Parallel()
	lease := &leaseControl{}
	f, statuses := newTwoRowUnlinkFixture(t, lease)

	lease.set(7, true)
	gate := f.fake.Hold(accountstest.MethodUnlinkOrganization)
	worker := startStatusWorker(t, "RetryPendingUnlinks", gate, statuses.RetryPendingUnlinks)
	gate.WaitForEntry(t, worker.results)
	// The oldest row is first: the other row waits while it is in flight.
	if _, _, ok := f.pendingUnlink(t, org2); !ok {
		t.Fatal("the second row was handled before the first call returned")
	}
	gate.Release()
	if err := gate.WaitForResult(t, worker.results); err != nil {
		t.Fatal(err)
	}
	if n := f.fake.Calls(accountstest.MethodUnlinkOrganization); n != 2 {
		t.Fatalf("UnlinkOrganization calls = %d, want 2", n)
	}
	for _, org := range []string{org1, org2} {
		if _, _, ok := f.pendingUnlink(t, org); ok {
			t.Fatalf("the pending unlink of %s stayed after a steady-epoch batch", org)
		}
	}
}

// TestPendingUnlinkGateWaitFailure covers a pending unlink that cannot reach
// the gate because its next attempt is still in the future.
func TestPendingUnlinkGateWaitFailure(t *testing.T) {
	t.Parallel()
	due := time.Date(2026, 11, 7, 9, 0, 0, 0, time.UTC)
	f := newStatusFixture(t, due)
	f.addOrg(t, org1)
	f.link(t, org1, accountA)
	f.addPendingUnlink(t, org1)
	f.clock.Set(due.Add(-time.Second))

	const method = accountstest.MethodUnlinkOrganization
	t.Run("one-shot result", func(t *testing.T) {
		gate := f.fake.Hold(method)
		worker := startStatusWorker(t, "UnlinkPending", gate, func(ctx context.Context) error {
			return f.statuses.UnlinkPending(ctx, org1)
		})
		want := fmt.Sprintf("worker completed before %s entered the gate (result: <nil>)", method)
		if err := gate.AwaitEntry(worker.results, statusWorkerTimeout); err == nil || err.Error() != want {
			t.Fatalf("gate wait = %v, want %q", err, want)
		}
		// Cleanup must still join after AwaitEntry consumes the only result.
	})

	t.Run("background entry timeout", func(t *testing.T) {
		gate := f.fake.Hold(method)
		var worker *statusWorker
		t.Cleanup(func() {
			if worker == nil {
				return
			}
			select {
			case <-worker.exited:
			default:
				t.Error("status Run still active after worker cleanup")
			}
		})
		timing := billing.StatusTiming{Poll: time.Hour, Tick: 20 * time.Millisecond, UnlinkBackoffMin: time.Hour, UnlinkBackoffMax: 2 * time.Hour}
		_, worker = f.runStatuses(t, timing, f.fake.Client(), nil, gate)
		eventually(t, "the first poll", func() bool {
			return f.fake.Calls(accountstest.MethodListBillingStatusChanges) > 0
		})
		want := fmt.Sprintf("timed out waiting for %s to enter the gate", method)
		if err := gate.AwaitEntry(worker.results, 50*time.Millisecond); err == nil || err.Error() != want {
			t.Fatalf("gate wait = %v, want %q", err, want)
		}
	})

	if n := f.fake.Calls(method); n != 0 {
		t.Fatalf("UnlinkOrganization calls = %d before the next attempt, want 0", n)
	}
	if attempts, next, ok := f.pendingUnlink(t, org1); !ok || attempts != 0 || !next.Equal(due) {
		t.Fatalf("before the next attempt: attempts=%d next=%v ok=%v, want the row untouched", attempts, next, ok)
	}
}

func TestPendingUnlinkGateWaitReportsWorkerError(t *testing.T) {
	t.Parallel()
	fake := accountstest.New(t, nil)
	const method = accountstest.MethodUnlinkOrganization
	gate := fake.Hold(method)
	worker := startStatusWorker(t, "UnlinkPending", gate, func(context.Context) error {
		return errors.New("organization lock failed")
	})
	want := fmt.Sprintf("worker completed before %s entered the gate (result: organization lock failed)", method)
	if err := gate.AwaitEntry(worker.results, statusWorkerTimeout); err == nil || err.Error() != want {
		t.Fatalf("gate wait = %v, want %q", err, want)
	}
}

func TestStatusWorkerCleanupTimeout(t *testing.T) {
	t.Parallel()
	unblock := make(chan struct{})
	defer close(unblock)
	worker := startStatusWorker(t, "stalled status worker", nil, func(ctx context.Context) error {
		<-unblock
		return ctx.Err()
	})
	const want = "timed out waiting for stalled status worker to exit"
	if err := worker.stop(20 * time.Millisecond); err == nil || err.Error() != want {
		t.Fatalf("worker cleanup = %v, want %q", err, want)
	}
}
