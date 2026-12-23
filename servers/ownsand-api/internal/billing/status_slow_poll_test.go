// SPDX-License-Identifier: FSL-1.1-ALv2

package billing_test

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	"go.opentelemetry.io/otel/attribute"

	accountsv1 "github.com/delinoio/mono/protos/delino/accounts/v1"
	"github.com/delinoio/mono/protos/delino/accounts/v1/accountsv1connect"
	"github.com/delinoio/mono/servers/ownsand-api/internal/accounts/accountstest"
	"github.com/delinoio/mono/servers/ownsand-api/internal/billing"
)

func TestRunSlowPollDoesNotDelayMaintenance(t *testing.T) {
	t.Parallel()
	f := newStatusFixture(t, time.Date(2026, 11, 7, 9, 0, 0, 0, time.UTC))
	f.addOrg(t, org2)
	f.clock.Advance(billing.SuspendAfter - time.Second)
	f.addOrg(t, org1)
	f.link(t, org1, accountA)
	f.addPendingUnlink(t, org1)
	if _, err := f.db.Pool.Exec(context.Background(),
		"UPDATE billing_pending_unlinks SET next_attempt_time = $1 WHERE organization_id = $2",
		f.clock.Now().Add(time.Second), org1); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	var workers sync.WaitGroup
	defer func() { cancel(); workers.Wait() }()
	gate := f.fake.Hold(accountstest.MethodListBillingStatusChanges)
	defer gate.Release()
	followerMeter := newTestMeter(t)
	timing := billing.DefaultStatusTiming()
	timing.Tick = 20 * time.Millisecond
	timing.Poll = time.Hour
	for _, instance := range []struct {
		held  bool
		meter *testMeter
	}{{held: true, meter: f.registry}, {held: false, meter: followerMeter}} {
		worker := billing.NewStatuses(billing.StatusOptions{
			DB: f.db, Logger: f.logger, Now: f.clock.Now, Client: f.fake.Client(), Metrics: instance.meter, Timing: &timing,
			Ownership: func() (uint64, bool) { return 0, instance.held },
		})
		workers.Go(func() { worker.Run(ctx) })
	}

	eventually(t, "the open Accounts poll", func() bool { return len(gate.Entered) == 1 })
	gauges := func(suspended, pending float64) bool {
		for _, meter := range []*testMeter{f.registry, followerMeter} {
			phase, phaseOK := meter.gauge(t, "ownsand_billing_organizations", attribute.String("phase", "suspended"))
			unlinks, unlinksOK := meter.gauge(t, "ownsand_billing_pending_unlinks")
			if !phaseOK || !unlinksOK || phase != suspended || unlinks != pending {
				return false
			}
		}
		return true
	}
	eventually(t, "both instances' initial gauges", func() bool { return gauges(0, 1) })
	f.clock.Advance(2 * time.Second)
	eventuallyContext(t, "the stored suspension and confirmed unlink while the poll is held", func(ctx context.Context) bool {
		_, _, pending := f.pendingUnlinkContext(ctx, t, org1)
		return !pending && f.loadContext(ctx, t, org2).Phase == billing.PhaseSuspended
	})
	eventually(t, "both instances' refreshed gauges", func() bool { return gauges(1, 0) })
	eventually(t, "the suspension and unlink logs", func() bool {
		logs := f.logText()
		return strings.Contains(logs, `"msg":"billing_status_changed"`) && strings.Contains(logs, `"source":"time"`) &&
			strings.Contains(logs, `"msg":"billing_unlink_confirmed"`)
	})
	if polls := f.fake.Calls(accountstest.MethodListBillingStatusChanges); polls != 1 {
		t.Fatalf("status polls while the first poll was held = %d, want 1", polls)
	}
	if unlinks := f.fake.Calls(accountstest.MethodUnlinkOrganization); unlinks != 1 {
		t.Fatalf("unlink calls while the poll was held = %d, want 1", unlinks)
	}
}

// TestRunOverdueStatusPollRunsOnce holds the first poll across three Poll
// intervals while the instance keeps the lease. After the release, exactly one
// follow-up poll starts, even though three intervals elapsed. The next poll
// is due one full interval after the follow-up started. The test controls the
// clock and the poll timer, so a worker that queued one poll for each missed
// interval makes the exact-count checks fail.
func TestRunOverdueStatusPollRunsOnce(t *testing.T) {
	t.Parallel()
	const (
		poll = 200 * time.Millisecond
		tick = 50 * time.Millisecond
		// noPollWait is the real time that a check waits to see that no
		// poll arrives. A queued poll that runs on its own goroutine is the
		// only case that needs it. The timer resets already prove that the
		// worker started no poll before it went idle.
		noPollWait = 100 * time.Millisecond
	)
	base := time.Date(2026, 11, 7, 9, 0, 0, 0, time.UTC)
	f := newStatusFixture(t, base)
	closed := make(chan struct{})
	client := &blockingPolls{UsageServiceClient: f.fake.Client(), called: make(chan struct{}), release: make(chan struct{}, 1), closed: closed}
	timer := &fakeReportTimer{fire: make(chan time.Time, 1), resets: make(chan time.Duration, 1)}
	cadence := &clock{}
	cadence.Set(base)
	timing := billing.DefaultStatusTiming()
	timing.Poll, timing.Tick = poll, tick
	statuses := billing.NewStatuses(billing.StatusOptions{
		DB: f.db, Logger: f.logger, Client: client, Timing: &timing,
		// The instance holds the lease of one epoch during the whole test.
		Ownership: func() (uint64, bool) { return 0, true },
	})
	billing.SetRunSeamsForTest(statuses, cadence.Now, func(time.Duration) billing.TestStatusPollTimer {
		return timer
	})
	startStatusRunWithTimer(t, statuses, timer)
	t.Cleanup(func() { close(closed) })

	// idle waits until the worker goes idle on its timer and returns the
	// delay it asked for. The worker reaches the timer only after it
	// finished every poll that it dispatched, so a poll request first fails
	// the test.
	idle := func(what string) time.Duration {
		t.Helper()
		select {
		case <-client.called:
			t.Fatalf("a poll started before the worker went idle: %s", what)
		case d := <-timer.resets:
			return d
		case <-time.After(statusWorkerTimeout):
			t.Fatalf("timed out waiting for the poll timer reset: %s", what)
		}
		return 0
	}
	noPoll := func(what string) {
		t.Helper()
		select {
		case <-client.called:
			t.Fatalf("an unexpected poll request: %s", what)
		case d := <-timer.resets:
			t.Fatalf("the worker went idle (timer delay %v) while it should be polling: %s", d, what)
		case <-time.After(noPollWait):
		}
	}

	receive(t, client.called, "the first poll")
	first := cadence.Now()
	if !first.Equal(base) {
		t.Fatalf("first poll started at %v, want %v", first, base)
	}
	// The first poll takes three intervals. No other poll can reach Accounts
	// while it holds the lease, and the worker cannot reach its timer.
	cadence.Advance(3 * poll)
	noPoll("while the first poll was active")
	client.release <- struct{}{}

	// Three intervals are overdue and the worker starts one poll for them.
	receive(t, client.called, "the overdue follow-up poll")
	followUp := cadence.Now()
	if want := base.Add(3 * poll); !followUp.Equal(want) {
		t.Fatalf("follow-up poll started at %v, want %v", followUp, want)
	}
	// The follow-up is slow too. The next poll is due one interval after its
	// start, not after its end.
	cadence.Advance(tick)
	client.release <- struct{}{}

	deadline := followUp.Add(poll)
	for cadence.Now().Before(deadline) {
		want := min(tick, deadline.Sub(cadence.Now()))
		if got := idle("after the follow-up poll or a timer tick"); got != want {
			t.Fatalf("poll timer delay at %v = %v, want %v", cadence.Now(), got, want)
		}
		cadence.Advance(want)
		timer.Fire(t)
	}

	receive(t, client.called, "the poll one interval after the follow-up")
	if got := cadence.Now(); !got.Equal(deadline) {
		t.Fatalf("next poll started at %v, want %v", got, deadline)
	}
	client.release <- struct{}{}
	// Only one poll starts for the due interval. Then the worker waits for
	// the interval after it.
	if got, want := idle("after the next poll"), tick; got != want {
		t.Fatalf("poll timer delay after the next poll = %v, want %v", got, want)
	}
	noPoll("after the next poll finished")
}

func TestRunSlowPollIsSingleFlight(t *testing.T) {
	t.Parallel()
	const tick = 20 * time.Millisecond
	// The overdue-interval case has its own fake-clock test,
	// TestRunOverdueStatusPollRunsOnce.
	t.Run("kicks across lease loss", func(t *testing.T) {
		f := newStatusFixture(t, time.Date(2026, 11, 7, 9, 0, 0, 0, time.UTC))
		gate := f.fake.Hold(accountstest.MethodListBillingStatusChanges)
		var held atomic.Bool
		held.Store(true)
		timing := billing.DefaultStatusTiming()
		timing.Tick, timing.Poll = tick, time.Hour
		statuses, _ := f.runStatuses(t, timing, f.fake.Client(), func() (uint64, bool) { return 0, held.Load() }, gate)
		eventually(t, "the first poll at the Accounts endpoint", func() bool { return len(gate.Entered) == 1 })

		for range 5 {
			statuses.KickPoll()
			time.Sleep(tick)
		}
		polls := func() int { return f.fake.Calls(accountstest.MethodListBillingStatusChanges) }
		if got := polls(); got != 1 {
			t.Fatalf("poll requests while the first was still active = %d, want 1", got)
		}
		held.Store(false)
		gate.Release()

		eventually(t, "the finished first poll", func() bool {
			return strings.Contains(f.logText(), `"msg":"billing_status_polled"`)
		})
		time.Sleep(5 * tick)
		if got := polls(); got != 1 {
			t.Fatalf("poll requests without the lease = %d, want 1", got)
		}
		held.Store(true)
		eventually(t, "the coalesced follow-up after reacquiring the lease", func() bool { return polls() == 2 })
		time.Sleep(5 * tick)
		if got := polls(); got != 2 {
			t.Fatalf("poll requests after multiple kicks = %d, want 2", got)
		}
	})
}

// cancelingPollClient waits for the test to let a canceled poll exit.
type cancelingPollClient struct {
	accountsv1connect.UsageServiceClient
	canceled chan error
	exit     <-chan struct{}
}

func (c cancelingPollClient) ListBillingStatusChanges(ctx context.Context, req *connect.Request[accountsv1.ListBillingStatusChangesRequest]) (*connect.Response[accountsv1.ListBillingStatusChangesResponse], error) {
	resp, err := c.UsageServiceClient.ListBillingStatusChanges(ctx, req)
	if ctx.Err() != nil {
		c.canceled <- ctx.Err()
		<-c.exit
	}
	return resp, err
}

func TestRunCancelsAndJoinsSlowPoll(t *testing.T) {
	t.Parallel()
	f := newStatusFixture(t, time.Date(2026, 11, 7, 9, 0, 0, 0, time.UTC))
	gate := f.fake.Hold(accountstest.MethodListBillingStatusChanges)
	exit := make(chan struct{})
	letPollExit := sync.OnceFunc(func() { close(exit) })
	client := cancelingPollClient{UsageServiceClient: f.fake.Client(), canceled: make(chan error, 1), exit: exit}
	timing := billing.DefaultStatusTiming()
	timing.Tick = 20 * time.Millisecond
	statuses := billing.NewStatuses(billing.StatusOptions{DB: f.db, Logger: f.logger, Now: f.clock.Now, Client: client, Timing: &timing})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { statuses.Run(ctx); close(done) }()
	defer func() {
		cancel()
		// Open both gates before joining, even if the RPC ignores cancellation.
		gate.Release()
		letPollExit()
		select {
		case <-done:
		case <-time.After(statusWorkerTimeout):
			t.Error("cleanup timed out waiting for Run to exit")
		}
	}()

	eventually(t, "the held poll before shutdown", func() bool { return len(gate.Entered) == 1 })
	statuses.KickPoll()
	cancel()
	select {
	case err := <-client.canceled:
		if err != context.Canceled {
			t.Fatalf("poll context error = %v, want context.Canceled", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("canceling Run did not interrupt the poll")
	}
	select {
	case <-done:
		t.Fatal("Run returned before the canceled poll exited")
	case <-time.After(5 * timing.Tick):
	}
	letPollExit()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("Run did not return after the canceled poll exited")
	}
	if got := f.fake.Calls(accountstest.MethodListBillingStatusChanges); got != 1 {
		t.Fatalf("poll requests after cancellation = %d, want 1", got)
	}
}

func TestRunMaintainsLocalStatusWithoutAccounts(t *testing.T) {
	t.Parallel()
	f := newStatusFixture(t, time.Date(2026, 11, 7, 9, 0, 0, 0, time.UTC))
	f.addOrg(t, org1)
	f.link(t, org1, accountA)
	f.addPendingUnlink(t, org1)
	f.clock.Advance(billing.SuspendAfter)
	timing := billing.DefaultStatusTiming()
	timing.Tick = 20 * time.Millisecond
	statuses := billing.NewStatuses(billing.StatusOptions{DB: f.db, Logger: f.logger, Now: f.clock.Now, Metrics: f.registry, Timing: &timing})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { statuses.Run(ctx); close(done) }()
	defer func() { cancel(); <-done }()
	statuses.KickPoll()

	eventuallyContext(t, "the stored suspension and gauges without an Accounts client", func(ctx context.Context) bool {
		suspended, phaseOK := f.registry.gauge(t, "ownsand_billing_organizations", attribute.String("phase", "suspended"))
		unlinks, unlinksOK := f.registry.gauge(t, "ownsand_billing_pending_unlinks")
		return phaseOK && unlinksOK && suspended == 1 && unlinks == 1 && f.loadContext(ctx, t, org1).Phase == billing.PhaseSuspended
	})
	if _, _, ok := f.pendingUnlink(t, org1); !ok {
		t.Fatal("the due unlink was removed without an Accounts client")
	}
}
