// SPDX-License-Identifier: FSL-1.1-ALv2

package lease

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/url"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/delinoio/mono/servers/ownsand-api/internal/db"
	"github.com/delinoio/mono/servers/ownsand-api/internal/db/dbtest"
)

// testClock is a settable clock for the local ownership deadline. The
// database timestamps use the database clock and never this one.
type testClock struct {
	mu  sync.Mutex
	now time.Time
}

func newTestClock() *testClock {
	return &testClock{now: time.Now().UTC().Truncate(time.Millisecond)}
}

func (c *testClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *testClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}

func newTestLease() (*Lease, *atomic.Int32) {
	var lost atomic.Int32
	l := &Lease{
		InstanceID: "test",
		Logger:     slog.New(slog.NewTextHandler(io.Discard, nil)),
		OnLose:     func() { lost.Add(1) },
	}
	return l, &lost
}

// acquireFor gives the lease to l until the real time expireAt, as a
// confirmed acquisition does.
func acquireFor(t *testing.T, l *Lease, expireAt time.Time) {
	t.Helper()
	epoch, _, _ := l.snapshot()
	l.applyRenewal(context.Background(), epoch, true, "", expireAt)
	if !l.Held() {
		t.Fatal("the acquisition did not give the lease")
	}
}

// setRowExpiry moves the expire_time of the lease row to the database time
// plus offset, as the passing of database time would.
func setRowExpiry(t *testing.T, database *db.DB, offset time.Duration) {
	t.Helper()
	tag, err := database.Pool.Exec(context.Background(),
		"UPDATE instance_leases SET expire_time = now() + make_interval(secs => $2) WHERE lease_name = $1", Name, offset.Seconds())
	if err != nil || tag.RowsAffected() != 1 {
		t.Fatalf("could not set the row expiry: rows %d, error %v", tag.RowsAffected(), err)
	}
}

// waitHeldBounded waits for the first acquisition of l with its own deadline,
// independent of the worker context, and fails with a startup diagnostic when
// the worker exits early or no acquisition is confirmed in time.
func waitHeldBounded(t *testing.T, l *Lease, workerDone <-chan struct{}) {
	t.Helper()
	waitCtx, cancelWait := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancelWait()
	result := make(chan error, 1)
	go func() { result <- l.Wait(waitCtx) }()
	select {
	case err := <-result:
		if err != nil {
			t.Fatalf("the lease was not acquired at startup: %v", err)
		}
	case <-workerDone:
		t.Fatal("the lease worker exited before the first acquisition")
	}
}

func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

// TestWhileHeldRunsOnlyWhileHeld checks that fn is not run without the lease.
func TestWhileHeldRunsOnlyWhileHeld(t *testing.T) {
	t.Parallel()
	l, _ := newTestLease()
	ran := false
	if l.WhileHeld(func(*Period) { ran = true }) || ran {
		t.Fatal("fn ran without the lease")
	}
	acquireFor(t, l, time.Now().Add(time.Hour))
	if !l.WhileHeld(func(*Period) { ran = true }) || !ran {
		t.Fatal("fn did not run with the lease")
	}
	l.lose(reasonReleased)
	ran = false
	if l.WhileHeld(func(*Period) { ran = true }) || ran {
		t.Fatal("fn ran after the lease was lost")
	}
}

func TestWhileHeldCapturesPeriodAcrossRenewalAndLoss(t *testing.T) {
	t.Parallel()
	l, _ := newTestLease()
	acquireFor(t, l, time.Now().Add(time.Hour))
	var first *Period
	l.WhileHeld(func(p *Period) { first = p })
	ctx, cancel := first.Context(context.Background())
	defer cancel()

	acquireFor(t, l, time.Now().Add(2*time.Hour))
	l.WhileHeld(func(p *Period) {
		if p != first || ctx.Err() != nil {
			t.Error("renewal ended or replaced the current period")
		}
	})

	l.lose(reasonReleased)
	acquireFor(t, l, time.Now().Add(time.Hour))
	l.WhileHeld(func(p *Period) {
		if p == first {
			t.Error("reacquisition reused the earlier period")
		}
	})
	eventually(t, "the earlier period's context to be canceled", func() bool { return ctx.Err() != nil })
}

func goroutineStacks() []string {
	buf := make([]byte, 1<<16)
	for {
		n := runtime.Stack(buf, true)
		if n < len(buf) {
			return strings.Split(string(buf[:n]), "\n\n")
		}
		buf = make([]byte, 2*len(buf))
	}
}

// waitLossBlockedOnOwnership waits until a goroutine that runs
// (*Lease).lose is blocked on a mutex. The caller holds the ownership lock
// and no other goroutine holds the transition lock, so that mutex is the
// ownership lock. Go has no mutex waiter count, so the helper reads the
// goroutine stacks, whose blocked state shows as sync.Mutex.Lock (or
// semacquire in older Go releases).
func waitLossBlockedOnOwnership(t *testing.T) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		for _, g := range goroutineStacks() {
			header, _, _ := strings.Cut(g, "\n")
			blocked := strings.Contains(header, "[sync.Mutex.Lock") || strings.Contains(header, "[semacquire")
			if blocked && strings.Contains(g, "(*Lease).lose(") {
				return
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("the loss transition did not reach the ownership wait")
		}
		time.Sleep(time.Millisecond)
	}
}

// TestWhileHeldSerializesWithLoss checks that the loss transition waits for
// a running fn and runs OnLose only after it, so OnLose sees the effects of
// fn, and that a call after the transition does not run fn.
func TestWhileHeldSerializesWithLoss(t *testing.T) { //nolint:paralleltest // Not parallel: checks goroutine stacks across the process.
	const waitTimeout = 5 * time.Second

	l, lost := newTestLease()
	acquireFor(t, l, time.Now().Add(time.Hour))

	inFn := make(chan struct{})
	releaseFn := make(chan struct{})
	release := sync.OnceFunc(func() { close(releaseFn) })
	whileHeldDone := make(chan struct{})
	var lossDone chan struct{}
	t.Cleanup(func() {
		release()
		ctx, cancel := context.WithTimeout(context.Background(), waitTimeout)
		defer cancel()
		for _, worker := range []struct {
			name string
			done <-chan struct{}
		}{
			{"WhileHeld", whileHeldDone},
			{"loss transition", lossDone},
		} {
			if worker.done == nil {
				continue
			}
			select {
			case <-worker.done:
			case <-ctx.Done():
				select {
				case <-worker.done:
				default:
					t.Errorf("%s worker did not exit before the cleanup deadline", worker.name)
				}
			}
		}
	})

	var whileHeldRan bool
	go func() {
		defer close(whileHeldDone)
		whileHeldRan = l.WhileHeld(func(*Period) {
			close(inFn)
			<-releaseFn
		})
	}()
	select {
	case <-inFn:
	case <-whileHeldDone:
		t.Fatal("WhileHeld returned before the callback started")
	case <-time.After(waitTimeout):
		t.Fatal("timed out waiting for the WhileHeld callback to start")
	}

	lossDone = make(chan struct{})
	go func() {
		defer close(lossDone)
		l.lose(reasonReleased)
	}()
	// Wait until the loss transition is blocked on the ownership lock that fn
	// holds, instead of assuming that a fixed delay was long enough for the
	// goroutine to start.
	waitLossBlockedOnOwnership(t)
	select {
	case <-lossDone:
		t.Fatal("the loss transition did not wait for the running fn")
	default:
	}
	if got := lost.Load(); got != 0 {
		t.Fatalf("OnLose ran %d times before fn returned", got)
	}

	release()
	select {
	case <-whileHeldDone:
	case <-time.After(waitTimeout):
		t.Fatal("WhileHeld did not return after the callback was released")
	}
	if !whileHeldRan {
		t.Fatal("WhileHeld reported that fn did not run")
	}
	select {
	case <-lossDone:
	case <-time.After(waitTimeout):
		t.Fatal("the loss transition stayed blocked")
	}
	if got := lost.Load(); got != 1 {
		t.Fatalf("OnLose ran %d times, want 1", got)
	}
	if l.WhileHeld(func(*Period) { t.Error("fn ran after the loss transition") }) {
		t.Fatal("WhileHeld ran fn after the loss transition")
	}
}

// TestPeriodStillHeldFollowsConfirmedExpiry checks that StillHeld, called
// inside WhileHeld, reports the confirmed expiry at the moment of the call,
// not the moment WhileHeld checked it, and that a renewal that arrived
// before the call keeps the period held.
func TestPeriodStillHeldFollowsConfirmedExpiry(t *testing.T) {
	t.Parallel()
	clock := newTestClock()
	l, _ := newTestLease()
	l.DeadlineNow = clock.Now
	acquireFor(t, l, clock.Now().Add(TTL))
	if (*Period)(nil).StillHeld() {
		t.Fatal("a nil period reported as held")
	}
	var results []bool
	if !l.WhileHeld(func(p *Period) {
		results = append(results, p.StillHeld())
		clock.Advance(TTL - time.Millisecond)
		results = append(results, p.StillHeld())
		clock.Advance(time.Millisecond)
		// The expiry passed while the callback held the ownership lock, so
		// the loss transition could not run yet.
		results = append(results, p.StillHeld())
	}) {
		t.Fatal("WhileHeld did not run fn")
	}
	if want := []bool{true, true, false}; !slices.Equal(results, want) {
		t.Fatalf("StillHeld before, just before and at the expiry = %v, want %v", results, want)
	}

	// A renewal that the lease confirmed before the old deadline extends the
	// same period past it.
	l2, _ := newTestLease()
	l2.DeadlineNow = clock.Now
	acquireFor(t, l2, clock.Now().Add(TTL))
	epoch2, expireAt2, _ := l2.snapshot()
	var first *Period
	l2.WhileHeld(func(p *Period) { first = p })
	clock.Advance(TTL - time.Second)
	l2.applyRenewal(context.Background(), epoch2, true, "", expireAt2.Add(TTL))
	clock.Advance(2 * time.Second)
	if !l2.WhileHeld(func(p *Period) {
		if p != first || !p.StillHeld() {
			t.Error("the renewed period was not held after the previous deadline")
		}
	}) {
		t.Fatal("WhileHeld did not run after the renewal")
	}
}

// TestHeldEndsAtConfirmedExpiry checks that ownership ends at the confirmed
// expiry without the watcher or a renewal result, and that a result that
// arrives after the expiry neither extends nor restores it.
func TestHeldEndsAtConfirmedExpiry(t *testing.T) {
	t.Parallel()
	clock := newTestClock()
	l, lost := newTestLease()
	l.DeadlineNow = clock.Now
	acquireFor(t, l, clock.Now().Add(TTL))
	epoch, expireAt, _ := l.snapshot()

	clock.Advance(TTL - time.Millisecond)
	if !l.Held() || !l.WhileHeld(func(*Period) {}) {
		t.Fatal("ownership ended before the expiry")
	}
	clock.Advance(time.Millisecond)
	if l.Held() || l.WhileHeld(func(*Period) { t.Error("fn ran at the expiry") }) {
		t.Fatal("ownership continued at the expiry")
	}

	// The watcher has not run: a renewal result of the same period arrives
	// after the expiry. It ends the period and does not extend it.
	l.applyRenewal(context.Background(), epoch, true, "", expireAt.Add(TTL))
	if l.Held() {
		t.Fatal("a result after the expiry extended the ownership")
	}
	if got := lost.Load(); got != 1 {
		t.Fatalf("OnLose ran %d times, want 1", got)
	}
	// The result of the ended period cannot restore it, and a second
	// expiry check does not run OnLose again.
	l.applyRenewal(context.Background(), epoch, true, "", clock.Now().Add(TTL))
	l.expireIfDue(nil)
	if l.Held() || lost.Load() != 1 {
		t.Fatalf("held %v, OnLose ran %d times", l.Held(), lost.Load())
	}
}

// TestLeaseExpiresWhileRenewalBlocked checks the expiry rule with a renewal
// that does not return: at the confirmed expiry the instance stops holding
// the lease and runs OnLose once, another instance takes the lease, and the
// late success of the blocked renewal cannot reactivate the lost ownership.
func TestLeaseExpiresWhileRenewalBlocked(t *testing.T) {
	t.Parallel()
	database := dbtest.New(t)
	clock := newTestClock()
	var acquired, lost atomic.Int32
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	a := &Lease{DB: database, InstanceID: "a", DeadlineNow: clock.Now, Logger: logger,
		OnAcquire: func(context.Context) { acquired.Add(1) }, OnLose: func() { lost.Add(1) },
		renewEvery: 20 * time.Millisecond, poll: 5 * time.Millisecond}
	b := &Lease{DB: database, InstanceID: "b", DeadlineNow: clock.Now, Logger: logger}

	type acquisitionResult struct {
		held bool
		err  error
	}
	firstAcquisition := make(chan acquisitionResult, 1)
	var calls atomic.Int32
	blocked := make(chan struct{})
	unblock := make(chan struct{})
	third := make(chan struct{})
	a.Renew = func(ctx context.Context, tryAcquire RenewFunc) (bool, error) {
		switch calls.Add(1) {
		case 1:
			held, err := tryAcquire(ctx)
			firstAcquisition <- acquisitionResult{held: held, err: err}
			return held, err
		case 2:
			// A renewal that does not return and ignores its context.
			close(blocked)
			<-unblock
			return true, nil
		case 3:
			close(third)
			return false, nil
		default:
			return false, nil
		}
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	var once sync.Once
	release := func() { once.Do(func() { close(unblock) }) }
	t.Cleanup(func() {
		cancel()
		// The fake renewal ignores cancellation and must be released before the join.
		release()
		<-done
	})

	startupCtx, cancelStartup := context.WithTimeout(ctx, 5*time.Second)
	defer cancelStartup()
	go func() { defer close(done); a.Run(ctx) }()

	waitForRenewal := func(checkpoint <-chan struct{}, what string) {
		t.Helper()
		select {
		case <-checkpoint:
		case <-done:
			t.Fatalf("lease worker exited while waiting for %s", what)
		case <-time.After(5 * time.Second):
			t.Fatalf("timed out waiting for %s", what)
		}
	}

	select {
	case result := <-firstAcquisition:
		if result.err != nil {
			t.Fatalf("first lease acquisition failed: %v", result.err)
		}
		if !result.held {
			t.Fatal("first lease acquisition was refused")
		}
	case <-startupCtx.Done():
		t.Fatalf("timed out waiting for the first lease acquisition: %v", startupCtx.Err())
	}
	if err := a.Wait(startupCtx); err != nil {
		t.Fatalf("timed out waiting for local lease ownership: %v", err)
	}
	waitForRenewal(blocked, "the second renewal to block")
	if !a.Held() {
		t.Fatal("the instance does not hold the lease before the expiry")
	}
	if held, err := b.TryAcquire(ctx); err != nil || held {
		t.Fatalf("the other instance took a valid lease: %v %v", held, err)
	}

	// The expiry arrives while the renewal is still blocked: the local
	// deadline passes and the database time passes the row's expire_time.
	clock.Advance(TTL)
	setRowExpiry(t, database, -time.Second)
	if a.Held() {
		t.Fatal("the instance holds the lease at the confirmed expiry")
	}
	eventually(t, "the loss callback", func() bool { return lost.Load() == 1 })
	if held, err := b.TryAcquire(ctx); err != nil || !held {
		t.Fatalf("the other instance could not take the expired lease: %v %v", held, err)
	}

	// The blocked renewal now reports success of the lost period.
	release()
	waitForRenewal(third, "the third renewal after the blocked renewal returned")
	if a.Held() {
		t.Fatal("a late result reactivated the lost ownership")
	}
	if got := lost.Load(); got != 1 {
		t.Fatalf("OnLose ran %d times, want 1", got)
	}
	if got := acquired.Load(); got != 1 {
		t.Fatalf("OnAcquire ran %d times, want 1", got)
	}
}

// TestWaitIgnoresExpiredAcquisition checks that Wait does not report a lease
// whose confirmed expiry has passed before the watcher recorded the loss: the
// acquisition channel is still closed then. Wait must request the loss,
// block until a current acquisition or the end of its context, and not spin.
func TestWaitIgnoresExpiredAcquisition(t *testing.T) {
	t.Parallel()
	clock := newTestClock()
	l, lost := newTestLease()
	l.DeadlineNow = clock.Now
	acquireFor(t, l, clock.Now().Add(TTL))

	// A current acquisition returns at once.
	if err := l.Wait(context.Background()); err != nil {
		t.Fatalf("Wait with a current lease: %v", err)
	}

	// The expiry passes and no watcher runs, so the loss is not recorded yet.
	clock.Advance(TTL)
	if l.Held() {
		t.Fatal("the instance holds the lease at the confirmed expiry")
	}

	// Wait ends only with its own context. Check that it requests expiry
	// and does not report the expired acquisition as current.
	lossDone := make(chan struct{})
	l.OnLose = func() {
		lost.Add(1)
		close(lossDone)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if err := l.Wait(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Wait for an expired lease returned %v, want the context error", err)
	}
	select {
	case <-lossDone:
	case <-time.After(5 * time.Second):
		t.Fatal("Wait did not request expiry")
	}
	if got := lost.Load(); got != 1 {
		t.Fatalf("OnLose ran %d times, want 1 (Wait records the expiry once)", got)
	}

	// A waiter that is blocked returns when a new period is acquired.
	waitDone := make(chan error, 1)
	waitCtx, waitCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer waitCancel()
	go func() { waitDone <- l.Wait(waitCtx) }()
	select {
	case err := <-waitDone:
		t.Fatalf("Wait returned %v without a current lease", err)
	case <-time.After(50 * time.Millisecond):
	}
	acquireFor(t, l, clock.Now().Add(TTL))
	select {
	case err := <-waitDone:
		if err != nil {
			t.Fatalf("Wait after the new acquisition: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Wait did not return after the new acquisition")
	}
}

func TestWaitReturnsWhileLossCallbackIsBlocked(t *testing.T) {
	t.Parallel()
	for _, want := range []error{context.Canceled, context.DeadlineExceeded} {
		t.Run(want.Error(), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				l, _ := newTestLease()
				lossStarted := make(chan struct{})
				releaseLoss := make(chan struct{})
				l.OnLose = func() {
					close(lossStarted)
					<-releaseLoss
				}
				defer close(releaseLoss)
				acquireFor(t, l, time.Now().Add(time.Second))
				time.Sleep(time.Second)

				var ctx context.Context
				var cancel context.CancelFunc
				if want == context.DeadlineExceeded {
					ctx, cancel = context.WithTimeout(context.Background(), time.Second)
				} else {
					ctx, cancel = context.WithCancel(context.Background())
				}
				defer cancel()
				result := make(chan error, 1)
				go func() { result <- l.Wait(ctx) }()
				select {
				case <-lossStarted:
				case <-time.After(time.Second):
					t.Fatal("Wait did not start the loss callback")
				}
				if want == context.Canceled {
					cancel()
				}
				select {
				case err := <-result:
					if !errors.Is(err, want) {
						t.Fatalf("Wait returned %v, want %v", err, want)
					}
				case <-time.After(2 * time.Second):
					t.Fatal("Wait did not return while OnLose was blocked")
				}
			})
		})
	}
}

func TestWaitDuringLeaseTransitions(t *testing.T) { //nolint:paralleltest // Not parallel: checks goroutine stacks across the process.
	database := dbtest.New(t)
	clock := newTestClock()
	l, lost := newTestLease()
	l.DB = database
	l.DeadlineNow = clock.Now
	// Keep expiry in the wait path while the actual lease loop uses Postgres.
	l.poll = time.Hour
	ticks := make(chan time.Time, 1)
	l.RenewTicks = ticks
	firstAcquire := make(chan struct{})
	releaseAcquire := make(chan struct{})
	lossStarted := make(chan struct{})
	releaseLoss := make(chan struct{})
	secondAcquire := make(chan struct{})
	var acquired, renewals atomic.Int32
	secondRenewal := make(chan struct{})
	l.Renew = func(ctx context.Context, tryAcquire RenewFunc) (bool, error) {
		ok, err := tryAcquire(ctx)
		if renewals.Add(1) == 2 && ok {
			close(secondRenewal)
		}
		return ok, err
	}
	l.OnAcquire = func(context.Context) {
		switch acquired.Add(1) {
		case 1:
			close(firstAcquire)
			<-releaseAcquire
		case 2:
			close(secondAcquire)
		}
	}
	l.OnLose = func() {
		if lost.Add(1) == 1 {
			close(lossStarted)
			<-releaseLoss
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	var releaseAcquireOnce, releaseLossOnce sync.Once
	unblockAcquire := func() { releaseAcquireOnce.Do(func() { close(releaseAcquire) }) }
	unblockLoss := func() { releaseLossOnce.Do(func() { close(releaseLoss) }) }
	var workers sync.WaitGroup
	defer func() {
		cancel()
		unblockAcquire()
		unblockLoss()
		workers.Wait()
	}()
	await := func(ch <-chan struct{}, what string) {
		t.Helper()
		select {
		case <-ch:
		case <-ctx.Done():
			t.Fatalf("timed out waiting for %s", what)
		}
	}
	workers.Go(func() { l.Run(ctx) })
	await(firstAcquire, "first acquisition callback")
	if err := l.Wait(ctx); err != nil {
		t.Fatalf("Wait during current acquisition: %v", err)
	}
	clock.Advance(TTL)

	const waiterCount = 4
	liveWait := make(chan error, 1)
	expiredWait := make(chan error, waiterCount)
	waitCtx, cancelWait := context.WithTimeout(ctx, 100*time.Millisecond)
	defer cancelWait()
	workers.Go(func() { liveWait <- l.Wait(ctx) })
	for range waiterCount {
		workers.Go(func() { expiredWait <- l.Wait(waitCtx) })
	}
	for range waiterCount {
		select {
		case err := <-expiredWait:
			if !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("Wait returned %v, want context.DeadlineExceeded", err)
			}
		case <-ctx.Done():
			t.Fatal("Wait did not return while OnAcquire was blocked")
		}
	}
	// Every timed waiter observed expiry and returned while the transition
	// lock was held. Any goroutine they started for expiry is still pending.
	requests := 0
	for _, stack := range goroutineStacks() {
		_, creator, _ := strings.Cut(stack, "\ncreated by ")
		if strings.Contains(creator, ".(*Lease).Wait in goroutine ") {
			requests++
		}
	}
	if requests != 1 {
		t.Fatalf("Wait started %d pending expiry requests, want 1", requests)
	}
	select {
	case <-lossStarted:
		t.Fatal("OnLose started before the first OnAcquire returned")
	default:
	}

	unblockAcquire()
	await(lossStarted, "loss callback requested by Wait")
	ticks <- clock.Now()
	await(secondRenewal, "second Postgres acquisition")
	select {
	case <-secondAcquire:
		t.Fatal("the next OnAcquire ran before OnLose returned")
	case err := <-liveWait:
		t.Fatalf("Wait returned %v before local reacquisition", err)
	default:
	}
	unblockLoss()
	await(secondAcquire, "fresh acquisition callback")
	select {
	case err := <-liveWait:
		if err != nil {
			t.Fatalf("Wait after fresh acquisition: %v", err)
		}
	case <-ctx.Done():
		t.Fatal("Wait did not return after fresh acquisition")
	}
	if got := lost.Load(); got != 1 {
		t.Fatalf("OnLose ran %d times, want one loss before shutdown", got)
	}
}

func TestWaitExpiryRequestIgnoresReplacementPeriod(t *testing.T) {
	t.Parallel()
	clock := newTestClock()
	l, lost := newTestLease()
	l.DeadlineNow = clock.Now
	acquireFor(t, l, clock.Now().Add(TTL))
	first := l.period
	clock.Advance(TTL)

	// The watcher handles the expired period before Wait's request runs.
	l.expireIfDue(nil)
	acquireFor(t, l, clock.Now().Add(TTL))
	second := l.period
	clock.Advance(TTL)

	l.expireIfDue(first)
	if l.period != second || lost.Load() != 1 {
		t.Fatalf("the first expiry request ended the replacement period: OnLose ran %d times", lost.Load())
	}
	l.expireIfDue(second)
	if l.period != nil || lost.Load() != 2 {
		t.Fatalf("the replacement period did not end on its own expiry: OnLose ran %d times", lost.Load())
	}
}

// TestLeaseAcquireCallbackBoundedByExpiry checks that the work that runs on
// acquisition cannot delay the expiry transition: its context ends at the
// confirmed expiry, so a callback that waits on I/O (a database read) returns
// then, and the loss transition runs OnLose right after it instead of after
// the full I/O timeout.
//
// The scenario runs in a synctest bubble, so the clock is virtual: the expiry
// cannot pass before the renewal goroutine reaches the acquisition check, no
// matter how the scheduler or the CI load delays it, and the deadline checks
// are exact instead of tolerance windows.
func TestLeaseAcquireCallbackBoundedByExpiry(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		l, lost := newTestLease()
		begin := time.Now()
		expireAt := begin.Add(200 * time.Millisecond)
		var deadline time.Time
		var hasDeadline bool
		started := make(chan struct{})
		returned := make(chan time.Time, 1)
		l.OnAcquire = func(ctx context.Context) {
			deadline, hasDeadline = ctx.Deadline()
			close(started)
			// Stand-in for a database read that runs until its context ends.
			select {
			case <-ctx.Done():
			case <-time.After(10 * time.Second):
			}
			returned <- time.Now()
		}
		l.init()
		// Cancelling the run context ends the callback on every path, so a
		// failure does not leave a goroutine blocked in the bubble.
		runCtx, cancel := context.WithCancel(context.Background())
		defer cancel()
		applied := make(chan struct{})
		go func() {
			defer close(applied)
			l.applyRenewal(runCtx, 0, true, "", expireAt)
		}()
		// The timeout is virtual time, so a callback that never starts fails
		// here instead of hanging until the package timeout.
		select {
		case <-started:
		case <-applied:
			t.Fatal("OnAcquire was not called: the renewal finished without an acquisition")
		case <-time.After(5 * time.Second):
			t.Fatal("OnAcquire did not start: the renewal goroutine never reached the acquisition callback")
		}
		// The clock has not moved, so the timeout of the remaining time ends
		// exactly at the confirmed expiry.
		if !hasDeadline || !deadline.Equal(expireAt) {
			t.Fatalf("the acquisition context has deadline %v (set: %v), want the expiry %v", deadline, hasDeadline, expireAt)
		}

		// The watcher's expiry check waits for the callback, which ends at the
		// expiry; OnLose runs right after, well before the 10 second I/O bound.
		time.Sleep(expireAt.Sub(time.Now()) + 10*time.Millisecond)
		l.expireIfDue(nil)
		<-applied
		if end := <-returned; !end.Equal(expireAt) {
			t.Fatalf("the callback returned at %v, want the expiry %v", end, expireAt)
		}
		if took := time.Since(begin); took != 210*time.Millisecond {
			t.Fatalf("the loss transition ended %v after the acquisition started, want 210ms (the expiry plus the sleep margin)", took)
		}
		if l.Held() || lost.Load() != 1 {
			t.Fatalf("held %v, OnLose ran %d times, want not held and once", l.Held(), lost.Load())
		}
	})
}

// TestLeaseRenewalExtendsOwnership checks that a renewal before the deadline
// moves the expiry, so the instance still holds the lease after the first
// deadline passed.
func TestLeaseRenewalExtendsOwnership(t *testing.T) {
	t.Parallel()
	database := dbtest.New(t)
	clock := newTestClock()
	var lost atomic.Int32
	a := &Lease{DB: database, InstanceID: "a", DeadlineNow: clock.Now,
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), OnLose: func() { lost.Add(1) },
		renewEvery: 20 * time.Millisecond, poll: 5 * time.Millisecond}

	// The renewal loop is sequential, so a gated call holds every later one.
	// Call 1 is the acquisition and passes through. Call 2 samples the clock
	// before the first advance and is held until after it, so it cannot
	// extend the expiry. Call 3 samples the advanced clock and is held before
	// it applies, so the test advances the clock again only after the
	// confirmed expiry has moved.
	var calls atomic.Int32
	started2, release2 := make(chan struct{}), make(chan struct{})
	started3, release3 := make(chan struct{}), make(chan struct{})
	var once2, once3 sync.Once
	open2 := func() { once2.Do(func() { close(release2) }) }
	open3 := func() { once3.Do(func() { close(release3) }) }
	gate := func(ctx context.Context, started chan<- struct{}, release <-chan struct{}) {
		close(started)
		select {
		case <-release:
		case <-ctx.Done():
		}
	}
	a.Renew = func(ctx context.Context, tryAcquire RenewFunc) (bool, error) {
		switch calls.Add(1) {
		case 2:
			gate(ctx, started2, release2)
		case 3:
			gate(ctx, started3, release3)
		}
		return tryAcquire(ctx)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); a.Run(ctx) }()
	t.Cleanup(func() { cancel(); open2(); open3(); <-done })
	waitHeldBounded(t, a, done)
	_, originalExpiry, _ := a.snapshot()

	waitFor := func(ch <-chan struct{}, what string) {
		t.Helper()
		select {
		case <-ch:
		case <-done:
			t.Fatalf("the lease worker exited while waiting for %s", what)
		case <-time.After(5 * time.Second):
			t.Fatalf("timed out waiting for %s", what)
		}
	}
	waitFor(started2, "the renewal that sampled the original clock")
	clock.Advance(20 * time.Second)
	open2()
	waitFor(started3, "the renewal that sampled the advanced clock")
	open3()
	eventually(t, "the confirmed expiry to move past the original deadline", func() bool {
		_, expireAt, held := a.snapshot()
		return held && expireAt.After(originalExpiry)
	})
	// Past the first deadline (30 s after the acquisition), which only a
	// confirmed renewal can survive.
	clock.Advance(15 * time.Second)
	time.Sleep(50 * time.Millisecond)
	if !a.Held() || lost.Load() != 0 {
		t.Fatalf("held %v, OnLose ran %d times after the renewal", a.Held(), lost.Load())
	}
}

// TestLeaseApplyRenewalDiscardsResultAfterCancel checks that a renewal
// result that reaches applyRenewal after the worker context ended changes no
// state: an acquisition does not give the lease, run OnAcquire or close the
// acquired channel, and a confirmed extension does not move the expiry.
func TestLeaseApplyRenewalDiscardsResultAfterCancel(t *testing.T) {
	t.Parallel()
	t.Run("acquisition", func(t *testing.T) {
		l, lost := newTestLease()
		var acquired atomic.Int32
		l.OnAcquire = func(context.Context) { acquired.Add(1) }
		epoch, _, _ := l.snapshot()
		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		l.applyRenewal(ctx, epoch, true, "", time.Now().Add(TTL))

		if l.Held() {
			t.Fatal("a canceled worker context still gave the lease")
		}
		if got := acquired.Load(); got != 0 {
			t.Fatalf("OnAcquire ran %d times, want 0", got)
		}
		select {
		case <-l.acquired:
			t.Fatal("the acquired channel was closed")
		default:
		}
		if gotEpoch, expireAt, held := l.snapshot(); gotEpoch != epoch || held || !expireAt.IsZero() {
			t.Fatalf("state changed: epoch %d -> %d, held %v, expireAt %v", epoch, gotEpoch, held, expireAt)
		}
		if lost.Load() != 0 {
			t.Fatalf("OnLose ran %d times, want 0", lost.Load())
		}

		// The same result under a live context still acquires the lease.
		l.applyRenewal(context.Background(), epoch, true, "", time.Now().Add(TTL))
		if !l.Held() || acquired.Load() != 1 {
			t.Fatalf("held %v, OnAcquire ran %d times under a live context", l.Held(), acquired.Load())
		}
	})

	t.Run("extension", func(t *testing.T) {
		l, lost := newTestLease()
		first := time.Now().Add(TTL)
		acquireFor(t, l, first)
		epoch, before, _ := l.snapshot()
		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		l.applyRenewal(ctx, epoch, true, "", first.Add(TTL))

		if !l.Held() {
			t.Fatal("a canceled worker context ended the ownership")
		}
		if gotEpoch, expireAt, _ := l.snapshot(); gotEpoch != epoch || !expireAt.Equal(before) {
			t.Fatalf("state changed: epoch %d -> %d, expireAt %v -> %v", epoch, gotEpoch, before, expireAt)
		}
		// A refusal that arrives after the cancel does not end the ownership
		// either; Run releases the lease when the workers stop.
		l.applyRenewal(ctx, epoch, false, reasonNotHolder, time.Time{})
		if !l.Held() || lost.Load() != 0 {
			t.Fatalf("held %v, OnLose ran %d times after a refusal under a canceled context", l.Held(), lost.Load())
		}

		// The same extension under a live context still applies.
		l.applyRenewal(context.Background(), epoch, true, "", first.Add(TTL))
		if _, expireAt, _ := l.snapshot(); !expireAt.Equal(first.Add(TTL)) {
			t.Fatalf("expireAt %v, want %v under a live context", expireAt, first.Add(TTL))
		}
	})
}

// TestLeaseRunCancelStopsAcquireCallback checks that stopping the lease
// workers cancels an acquisition callback that is still running, so the
// release and OnLose do not wait for the callback's own I/O bound (the
// cursor read timeout) or for the lease expiry.
func TestLeaseRunCancelStopsAcquireCallback(t *testing.T) {
	t.Parallel()
	database := dbtest.New(t)
	var lost atomic.Int32
	l := &Lease{DB: database, InstanceID: "a",
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), OnLose: func() { lost.Add(1) },
		renewEvery: 20 * time.Millisecond, poll: 5 * time.Millisecond}
	started := make(chan struct{})
	l.OnAcquire = func(ctx context.Context) {
		close(started)
		// Stand-in for a cursor read that runs until its context ends.
		select {
		case <-ctx.Done():
		case <-time.After(20 * time.Second):
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); l.Run(ctx) }()
	t.Cleanup(func() { cancel(); <-done })

	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("the acquisition callback did not start")
	}
	begin := time.Now()
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not return after cancel while the acquisition callback was running")
	}
	if took := time.Since(begin); took > 5*time.Second {
		t.Fatalf("Run took %v to return after cancel", took)
	}
	if l.Held() || lost.Load() != 1 {
		t.Fatalf("held %v, OnLose ran %d times, want not held and once", l.Held(), lost.Load())
	}
	var rows int
	if err := database.Pool.QueryRow(context.Background(), "SELECT count(*) FROM instance_leases WHERE lease_name = $1 AND holder = $2", Name, "a").Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if rows != 0 {
		t.Fatalf("the release left %d lease rows", rows)
	}
}

// TestTakeoverUsesDatabaseTime checks that the takeover decision and the
// written expire_time use the database clock only: an application clock that
// is an hour ahead cannot take a lease that is valid in database time, and one
// that is an hour behind cannot delay the takeover of an expired lease.
func TestTakeoverUsesDatabaseTime(t *testing.T) {
	t.Parallel()
	database := dbtest.New(t)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	ctx := context.Background()
	aheadClock, behindClock := newTestClock(), newTestClock()
	aheadClock.Advance(time.Hour)
	behindClock.Advance(-time.Hour)
	a := &Lease{DB: database, InstanceID: "a", Logger: logger, DeadlineNow: behindClock.Now}
	ahead := &Lease{DB: database, InstanceID: "ahead", Logger: logger, DeadlineNow: aheadClock.Now}
	behind := &Lease{DB: database, InstanceID: "behind", Logger: logger, DeadlineNow: behindClock.Now}

	if held, err := a.TryAcquire(ctx); err != nil || !held {
		t.Fatalf("a could not acquire: %v %v", held, err)
	}
	// The written expire_time is the database time plus the TTL, whatever the
	// application clock says.
	var seconds float64
	if err := database.Pool.QueryRow(ctx, "SELECT extract(epoch FROM expire_time - now()) FROM instance_leases WHERE lease_name = $1", Name).Scan(&seconds); err != nil {
		t.Fatal(err)
	}
	remaining := time.Duration(seconds * float64(time.Second))
	if remaining > TTL || remaining < TTL-5*time.Second {
		t.Fatalf("expire_time is %v after the database time, want about %v", remaining, TTL)
	}

	// A forward wall-clock step of a contender does not expire the row.
	if held, err := ahead.TryAcquire(ctx); err != nil || held {
		t.Fatalf("a contender with a clock one hour ahead took a valid lease: %v %v", held, err)
	}
	if held, err := a.TryAcquire(ctx); err != nil || !held {
		t.Fatalf("the holder could not renew: %v %v", held, err)
	}

	// The row expires in database time; a contender whose clock is an hour
	// behind takes it at once.
	setRowExpiry(t, database, -time.Second)
	if held, err := behind.TryAcquire(ctx); err != nil || !held {
		t.Fatalf("a contender with a clock one hour behind could not take an expired lease: %v %v", held, err)
	}
	// The previous holder cannot take it back while it is valid.
	if held, err := a.TryAcquire(ctx); err != nil || held {
		t.Fatalf("the previous holder took a valid lease: %v %v", held, err)
	}
}

func testLeaseSessionIsolation(t *testing.T, test func(*testing.T, *db.DB)) {
	t.Helper()
	for _, isolation := range []pgx.TxIsoLevel{pgx.ReadCommitted, pgx.RepeatableRead} {
		t.Run(string(isolation), func(t *testing.T) {
			database, err := db.Open(t.Context(), dbtest.NewURL(t)+"&default_transaction_isolation="+url.PathEscape(string(isolation)))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(database.Close)
			var actual string
			if err := database.Pool.QueryRow(t.Context(), "SHOW default_transaction_isolation").Scan(&actual); err != nil {
				t.Fatal(err)
			}
			if actual != string(isolation) {
				t.Fatalf("session isolation = %q, want %q", actual, isolation)
			}
			test(t, database)
		})
	}
}

// TestTakeoverAfterExpiryDuringLockWait checks that the takeover decision and
// the written expire_time are measured after the acquisition holds the
// advisory lock. The contender starts its transaction while the incumbent is
// still valid and then waits for the lock; the incumbent expires during that
// wait. The contender must take the lease on that attempt, and the stored
// expire_time must be the TTL after the statement, which is after the old
// expiry, not the TTL after the start of the transaction.
func TestTakeoverAfterExpiryDuringLockWait(t *testing.T) {
	t.Parallel()
	testLeaseSessionIsolation(t, testTakeoverAfterExpiryDuringLockWait)
}

func testTakeoverAfterExpiryDuringLockWait(t *testing.T, database *db.DB) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	ctx := context.Background()
	incumbent := &Lease{DB: database, InstanceID: "incumbent", Logger: logger}
	contender := &Lease{DB: database, InstanceID: "contender", Logger: logger}
	if held, err := incumbent.TryAcquire(ctx); err != nil || !held {
		t.Fatalf("the incumbent could not acquire: %v %v", held, err)
	}
	// The blocker holds the ordering lock, as an acquisition or a release in
	// flight does.
	tx, err := database.Pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	committed := false
	t.Cleanup(func() {
		if !committed {
			_ = tx.Rollback(ctx)
		}
	})
	if err := lockLeaseName(ctx, tx); err != nil {
		t.Fatal(err)
	}

	type result struct {
		held bool
		err  error
	}
	done := make(chan struct{})
	results := make(chan result, 1)
	go func() {
		defer close(done)
		held, err := contender.TryAcquire(ctx)
		results <- result{held, err}
	}()
	// The contender is queued behind the lock with its transaction already
	// started.
	waitForLeaseLockWait(ctx, t, tx, done)

	// Expire the incumbent in the blocking transaction after the contender
	// starts waiting. The contender must see the version committed as the lock
	// is released. The earlier version still has a valid lease.
	var oldExpiry time.Time
	if err := tx.QueryRow(ctx, `UPDATE instance_leases SET expire_time = clock_timestamp()
		WHERE lease_name = $1 RETURNING expire_time`, Name).Scan(&oldExpiry); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	committed = true

	select {
	case r := <-results:
		if r.err != nil || !r.held {
			t.Fatalf("the contender did not take the lease that expired during the lock wait on the first attempt: %v %v", r.held, r.err)
		}
	case <-time.After(releaseTimeout):
		t.Fatal("the contender did not finish after the lock was released")
	}
	var holder string
	var newExpiry time.Time
	if err := database.Pool.QueryRow(ctx, "SELECT holder, expire_time FROM instance_leases WHERE lease_name = $1", Name).Scan(&holder, &newExpiry); err != nil {
		t.Fatal(err)
	}
	if holder != contender.InstanceID {
		t.Fatalf("holder = %q, want %q", holder, contender.InstanceID)
	}
	// The statement ran after the old expiry, so the new expiry is more than
	// one TTL after it. A transaction-start time would put it before.
	if newExpiry.Before(oldExpiry.Add(TTL)) {
		t.Fatalf("expire_time %v is before the old expiry plus the TTL (%v): it was measured before the lock wait", newExpiry, oldExpiry.Add(TTL))
	}
	// The incumbent no longer holds a valid lease, and the contender's lease
	// is valid for a contender and renews for its holder.
	if held, err := incumbent.TryAcquire(ctx); err != nil || held {
		t.Fatalf("the previous holder took a valid lease: %v %v", held, err)
	}
	if held, err := contender.TryAcquire(ctx); err != nil || !held {
		t.Fatalf("the holder could not renew: %v %v", held, err)
	}
}

// releaseDrainJoinTimeout bounds the cleanup join of TestLeaseReleaseDrain, so a
// stuck worker cannot hold the cleanup until the Go package timeout.
const releaseDrainJoinTimeout = 5 * time.Second

// joinWithin waits for done for at most d. When the worker does not exit in
// time, it reports a diagnostic through errorf and returns false.
func joinWithin(errorf func(format string, args ...any), done <-chan struct{}, d time.Duration, name string) bool {
	select {
	case <-done:
		return true
	case <-time.After(d):
		select {
		case <-done:
			return true
		default:
		}
		errorf("%s worker did not exit before the cleanup deadline", name)
		return false
	}
}

// TestLeaseReleaseDrain checks that releasing the lease still gives it up at
// once: OnLose runs once, the row is deleted and another instance takes it
// without waiting for the TTL.
func TestLeaseReleaseDrain(t *testing.T) {
	t.Parallel()
	database := dbtest.New(t)
	clock := newTestClock()
	var lost atomic.Int32
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	a := &Lease{DB: database, InstanceID: "a", DeadlineNow: clock.Now, Logger: logger,
		OnLose: func() { lost.Add(1) }, renewEvery: 20 * time.Millisecond, poll: 5 * time.Millisecond}
	b := &Lease{DB: database, InstanceID: "b", DeadlineNow: clock.Now, Logger: logger}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); a.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		joinWithin(t.Errorf, done, releaseDrainJoinTimeout, "lease")
	})
	waitHeldBounded(t, a, done)
	if held, err := b.TryAcquire(context.Background()); err != nil || held {
		t.Fatalf("the other instance took a valid lease: %v %v", held, err)
	}
	// The drain ends the context of Run, which releases the lease.
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the drain did not finish: the lease worker did not return after its context ended")
	}
	if a.Held() || lost.Load() != 1 {
		t.Fatalf("held %v, OnLose ran %d times after the drain", a.Held(), lost.Load())
	}
	if held, err := b.TryAcquire(context.Background()); err != nil || !held {
		t.Fatalf("the other instance could not take the released lease: %v %v", held, err)
	}
}

// TestLeaseReleaseAfterUncertainAcquisition checks that a drain deletes the
// row of an acquisition that the database committed but the instance never
// confirmed (the call failed or was canceled), without OnLose, and that
// another holder takes the lease at once.
func TestLeaseReleaseAfterUncertainAcquisition(t *testing.T) {
	t.Parallel()
	database := dbtest.New(t)
	clock := newTestClock()
	var lost atomic.Int32
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	a := &Lease{DB: database, InstanceID: "a", DeadlineNow: clock.Now, Logger: logger,
		OnLose: func() { lost.Add(1) }}
	b := &Lease{DB: database, InstanceID: "b", DeadlineNow: clock.Now, Logger: logger}
	// The renewal commits the row and then reports an error, as a call does
	// when the connection breaks after the commit.
	a.Renew = func(_ context.Context, tryAcquire RenewFunc) (bool, error) {
		if _, err := tryAcquire(context.Background()); err != nil {
			return false, err
		}
		return false, errors.New("connection reset after commit")
	}
	a.renewOnce(context.Background())
	if a.Held() {
		t.Fatal("an unconfirmed acquisition set the ownership")
	}
	if held, err := b.TryAcquire(context.Background()); err != nil || held {
		t.Fatalf("the other instance took a valid lease: %v %v", held, err)
	}
	a.Release()
	if lost.Load() != 0 {
		t.Fatalf("OnLose ran %d times for an unconfirmed acquisition", lost.Load())
	}
	if held, err := b.TryAcquire(context.Background()); err != nil || !held {
		t.Fatalf("the other instance could not take the released lease: %v %v", held, err)
	}
}

// leaseLockWaitObservation bounds the wait for a lease operation to queue
// behind the held advisory lock. It stays below releaseTimeout so the test
// can observe a waiting release before it times out.
const leaseLockWaitObservation = 3 * time.Second

// waitForLeaseLockWait polls from inside the holding transaction until a
// backend waits for the advisory lock that the transaction holds: an
// advisory lock in pg_locks that is not granted, on the same lock key as the
// granted advisory lock of the holder, whose blocking backends include the
// holder. pg_locks and pg_blocking_pids read the live lock table, so the
// holding transaction sees a waiter that starts after it. The wait ends the
// test when done closes first (the operation did not wait for the lock) or
// when the observation deadline passes.
func waitForLeaseLockWait(ctx context.Context, t *testing.T, tx pgx.Tx, done <-chan struct{}) {
	t.Helper()
	var holderPID int32
	if err := tx.QueryRow(ctx, "SELECT pg_backend_pid()").Scan(&holderPID); err != nil {
		t.Fatal(err)
	}
	deadline := time.NewTimer(leaseLockWaitObservation)
	defer deadline.Stop()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		var waiting bool
		err := tx.QueryRow(ctx, `SELECT EXISTS (
	SELECT 1 FROM pg_locks AS waiter
	JOIN pg_locks AS held
	  ON held.locktype = 'advisory' AND held.granted AND held.pid = $1
	  AND held.database = waiter.database
	  AND held.classid = waiter.classid AND held.objid = waiter.objid AND held.objsubid = waiter.objsubid
	WHERE waiter.locktype = 'advisory' AND NOT waiter.granted
	AND waiter.database = (SELECT oid FROM pg_database WHERE datname = current_database())
	AND $1 = ANY(pg_blocking_pids(waiter.pid)))`, holderPID).Scan(&waiting)
		if err != nil {
			t.Fatal(err)
		}
		if waiting {
			return
		}
		select {
		case <-done:
			t.Fatal("the lease operation finished while the advisory lock was held")
		case <-deadline.C:
			t.Fatalf("the lease operation did not queue for the advisory lock within %v", leaseLockWaitObservation)
		case <-ticker.C:
		}
	}
}

// TestLeaseReleaseWaitsForInFlightAcquisition checks that a drain that races
// an acquisition still settling in the database (the client returned an
// ambiguous result, the transaction is uncommitted) waits for it and deletes
// the row it commits, so the replacement does not wait for the TTL.
func TestLeaseReleaseWaitsForInFlightAcquisition(t *testing.T) {
	t.Parallel()
	testLeaseSessionIsolation(t, testLeaseReleaseWaitsForInFlightAcquisition)
}

func testLeaseReleaseWaitsForInFlightAcquisition(t *testing.T, database *db.DB) {
	clock := newTestClock()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	a := &Lease{DB: database, InstanceID: "a", DeadlineNow: clock.Now, Logger: logger}
	b := &Lease{DB: database, InstanceID: "b", DeadlineNow: clock.Now, Logger: logger}

	// The acquisition transaction of a: it holds the ordering lock and has
	// inserted the row, but has not committed.
	ctx := context.Background()
	tx, err := database.Pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	committed := false
	t.Cleanup(func() {
		if !committed {
			_ = tx.Rollback(ctx)
		}
	})
	if err := lockLeaseName(ctx, tx); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, "INSERT INTO instance_leases (lease_name, holder, expire_time) VALUES ($1, $2, now() + make_interval(secs => $3))",
		Name, a.InstanceID, TTL.Seconds()); err != nil {
		t.Fatal(err)
	}

	released := make(chan struct{})
	go func() { defer close(released); a.Release() }()
	// Observe, before the commit, that the release is queued behind the
	// advisory lock of the acquisition. A fixed sleep could not tell a
	// release that waits from one that has not started yet, and a release
	// that ignored the lock would still delete the row after the commit.
	waitForLeaseLockWait(ctx, t, tx, released)

	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	committed = true
	select {
	case <-released:
	case <-time.After(releaseTimeout):
		t.Fatal("the release did not finish after the acquisition committed")
	}
	var rows int
	if err := database.Pool.QueryRow(ctx, "SELECT count(*) FROM instance_leases WHERE lease_name = $1 AND holder = $2", Name, a.InstanceID).Scan(&rows); err != nil || rows != 0 {
		t.Fatalf("rows left for the stopped holder = %d (error: %v)", rows, err)
	}
	if held, err := b.TryAcquire(ctx); err != nil || !held {
		t.Fatalf("the other instance could not take the released lease: %v %v", held, err)
	}
}

// TestLeaseReleaseKeepsOtherHolderRow checks that a drain of an instance that
// does not own the lease leaves the row of the current holder.
func TestLeaseReleaseKeepsOtherHolderRow(t *testing.T) {
	t.Parallel()
	database := dbtest.New(t)
	clock := newTestClock()
	var lost atomic.Int32
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	a := &Lease{DB: database, InstanceID: "a", DeadlineNow: clock.Now, Logger: logger,
		OnLose: func() { lost.Add(1) }}
	b := &Lease{DB: database, InstanceID: "b", DeadlineNow: clock.Now, Logger: logger}
	if held, err := b.TryAcquire(context.Background()); err != nil || !held {
		t.Fatalf("b could not acquire: %v %v", held, err)
	}
	a.Release()
	var holder string
	if err := database.Pool.QueryRow(context.Background(), "SELECT holder FROM instance_leases WHERE lease_name = $1", Name).Scan(&holder); err != nil || holder != "b" {
		t.Fatalf("row holder after nonholder release = %q, want b (error: %v)", holder, err)
	}
	if lost.Load() != 0 {
		t.Fatalf("OnLose ran %d times for an instance that never held the lease", lost.Load())
	}
	if held, err := b.TryAcquire(context.Background()); err != nil || !held {
		t.Fatalf("b could not renew: %v %v", held, err)
	}
}

// newRenewTestLease returns a lease with a test clock, a text log buffer and
// a renewal stub that returns the result of next.
func newRenewTestLease(next func() (bool, error)) (*Lease, *testClock, *atomic.Int32, *bytes.Buffer) {
	clock := newTestClock()
	l, lost := newTestLease()
	var logs bytes.Buffer
	l.Logger = slog.New(slog.NewTextHandler(&logs, nil))
	l.DeadlineNow = clock.Now
	l.Renew = func(context.Context, RenewFunc) (bool, error) { return next() }
	l.init()
	return l, clock, lost, &logs
}

// TestRenewalErrorKeepsLeaseUntilConfirmedExpiry checks that a failed
// renewal does not end ownership, that ownership still ends at the
// unchanged confirmed expiry, and that a later success moves the expiry.
func TestRenewalErrorKeepsLeaseUntilConfirmedExpiry(t *testing.T) {
	t.Parallel()
	fail := true
	l, clock, lost, logs := newRenewTestLease(func() (bool, error) {
		if fail {
			return false, errors.New("connection reset")
		}
		return true, nil
	})
	start := clock.Now()
	acquireFor(t, l, start.Add(TTL))
	_, confirmed, _ := l.snapshot()

	clock.Advance(RenewInterval)
	l.renewOnce(context.Background())
	if !l.Held() || lost.Load() != 0 {
		t.Fatalf("held %v, OnLose ran %d times after a renewal error", l.Held(), lost.Load())
	}
	if _, got, _ := l.snapshot(); !got.Equal(confirmed) {
		t.Fatalf("expiry moved to %v, want %v", got, confirmed)
	}
	if !strings.Contains(logs.String(), "lease_renew_failed") || strings.Contains(logs.String(), "lease_lost") {
		t.Fatalf("unexpected logs: %s", logs.String())
	}

	// A success after the error and before the expiry moves the expiry.
	fail = false
	clock.Advance(RenewInterval)
	renewedAt := clock.Now()
	l.renewOnce(context.Background())
	if _, got, _ := l.snapshot(); !got.Equal(renewedAt.Add(TTL)) {
		t.Fatalf("expiry %v, want %v", got, renewedAt.Add(TTL))
	}
	clock.Advance(TTL - time.Second)
	if !l.Held() || lost.Load() != 0 {
		t.Fatalf("ownership did not survive the original deadline: held %v, OnLose %d", l.Held(), lost.Load())
	}

	// Without a further success, ownership ends once, with reason expired.
	fail = true
	l.renewOnce(context.Background())
	clock.Advance(time.Second)
	l.expireIfDue(nil)
	l.expireIfDue(nil)
	if l.Held() || lost.Load() != 1 {
		t.Fatalf("held %v, OnLose ran %d times, want released once", l.Held(), lost.Load())
	}
	if !strings.Contains(logs.String(), "reason=expired") {
		t.Fatalf("missing lease_lost reason=expired: %s", logs.String())
	}
}

// TestRenewalRefusalLosesLeaseAtOnce checks that a definitive (false, nil)
// refusal still ends ownership immediately and is not a renewal failure.
func TestRenewalRefusalLosesLeaseAtOnce(t *testing.T) {
	t.Parallel()
	l, clock, lost, logs := newRenewTestLease(func() (bool, error) { return false, nil })
	acquireFor(t, l, clock.Now().Add(TTL))
	clock.Advance(RenewInterval)
	l.renewOnce(context.Background())
	if l.Held() || lost.Load() != 1 {
		t.Fatalf("held %v, OnLose ran %d times, want lost once", l.Held(), lost.Load())
	}
	if !strings.Contains(logs.String(), "reason=not_holder") || strings.Contains(logs.String(), "lease_renew_failed") {
		t.Fatalf("unexpected logs: %s", logs.String())
	}
}

// TestRenewalErrorWhileNotHeldChangesNothing checks that a failed
// acquisition attempt leaves the lease unheld and runs no callback.
func TestRenewalErrorWhileNotHeldChangesNothing(t *testing.T) {
	t.Parallel()
	l, _, lost, logs := newRenewTestLease(func() (bool, error) { return false, errors.New("down") })
	l.renewOnce(context.Background())
	if l.Held() || lost.Load() != 0 {
		t.Fatalf("held %v, OnLose ran %d times", l.Held(), lost.Load())
	}
	if strings.Contains(logs.String(), "lease_lost") {
		t.Fatalf("unexpected lease_lost log: %s", logs.String())
	}
}

// TestWatcherWakesOnAcquisitionWithShortRemainingTenure checks that the expiry
// watcher, which sleeps for a whole poll interval while the lease is not
// held, ends a new ownership period at its confirmed deadline instead of
// after that sleep. Renewal never advances the period, as when a renewal
// call stays blocked or fails.
func TestWatcherWakesOnAcquisitionWithShortRemainingTenure(t *testing.T) {
	t.Parallel()
	l, lost := newTestLease()
	// A poll interval far beyond the test: only the wake can end the period in
	// time.
	l.poll = time.Hour
	var periodCtx context.Context
	ctx, cancel := context.WithCancel(context.Background())
	var watcher sync.WaitGroup
	watcher.Add(1)
	go func() { defer watcher.Done(); l.watch(ctx) }()
	defer func() { cancel(); watcher.Wait() }()
	// Let the watcher plan its first sleep without a deadline.
	time.Sleep(50 * time.Millisecond)

	acquiredAt := time.Now()
	acquireFor(t, l, acquiredAt.Add(200*time.Millisecond))
	if !l.WhileHeld(func(p *Period) { periodCtx = p.ctx }) {
		t.Fatal("the lease was not held after the acquisition")
	}
	eventually(t, "the loss callback at the confirmed deadline", func() bool { return lost.Load() == 1 })
	if elapsed := time.Since(acquiredAt); elapsed > 3*time.Second {
		t.Fatalf("the period ended after %v, want about its 200ms deadline and long before the %v poll", elapsed, l.poll)
	}
	if periodCtx.Err() == nil {
		t.Fatal("the expired period was not canceled")
	}
	if l.Held() {
		t.Fatal("the lease is still held after the expiry")
	}
}

// TestWatcherStaleWakeDoesNotExpireNewerPeriod checks that a wake left over
// from an earlier period only makes the watcher recompute its sleep: the
// deadline of the newer period decides, so the newer period stays intact.
func TestWatcherStaleWakeDoesNotExpireNewerPeriod(t *testing.T) {
	t.Parallel()
	l, lost := newTestLease()
	l.poll = time.Hour
	l.init()
	// The first acquisition leaves a wake that nobody consumed, and ends before
	// the watcher runs. The second acquisition finds the wake already pending.
	acquireFor(t, l, time.Now().Add(time.Hour))
	l.lose(reasonReleased)
	acquireFor(t, l, time.Now().Add(time.Hour))
	if got := lost.Load(); got != 1 {
		t.Fatalf("OnLose ran %d times before the watcher started, want 1", got)
	}
	epoch, _ := l.Ownership()

	ctx, cancel := context.WithCancel(context.Background())
	var watcher sync.WaitGroup
	watcher.Add(1)
	go func() { defer watcher.Done(); l.watch(ctx) }()
	defer func() { cancel(); watcher.Wait() }()
	// The wake is consumed when the watcher has recomputed its sleep.
	eventually(t, "the watcher to consume the stale wake", func() bool { return len(l.wake) == 0 })
	time.Sleep(50 * time.Millisecond)
	if gotEpoch, held := l.Ownership(); !held || gotEpoch != epoch || lost.Load() != 1 {
		t.Fatalf("a stale wake ended the newer period: epoch %d (was %d), held %v, OnLose %d", gotEpoch, epoch, held, lost.Load())
	}

	// A later acquisition with a short deadline still ends at its own deadline,
	// while an earlier period's wake has no effect on it.
	l.lose(reasonReleased)
	acquireFor(t, l, time.Now().Add(150*time.Millisecond))
	eventually(t, "the short period to expire", func() bool { return lost.Load() == 3 })
}
