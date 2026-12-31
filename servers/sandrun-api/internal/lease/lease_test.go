// SPDX-License-Identifier: FSL-1.1-ALv2

package lease

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/delinoio/mono/servers/sandrun-api/internal/db/dbtest"
)

// testClock is a settable clock for the local lease deadline.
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

// renewOnce is renewOnceWithin with ctx also bounding the call.
func (l *Lease) renewOnce(ctx context.Context) { l.renewOnceWithin(ctx, ctx) }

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

// lossBlockedOnOwnershipLock reports whether a goroutine is blocked on a mutex
// inside the loss transition (Lease.lose), which is where the transition waits
// for the ownership lock that a running WhileHeld callback holds. It reads the
// goroutine dump instead of sleeping, so a test can tell "the transition
// reached the lock and waits" from "the transition has not started yet".
func lossBlockedOnOwnershipLock() bool {
	buf := make([]byte, 1<<20)
	for {
		n := runtime.Stack(buf, true)
		if n < len(buf) {
			buf = buf[:n]
			break
		}
		buf = make([]byte, 2*len(buf))
	}
	for _, g := range strings.Split(string(buf), "\n\n") {
		header, _, _ := strings.Cut(g, "\n")
		if strings.Contains(header, "sync.Mutex.Lock") && strings.Contains(g, "(*Lease).lose(") {
			return true
		}
	}
	return false
}

// TestWhileHeldRunsOnlyWhileHeld checks that fn is not run without the lease.
func TestWhileHeldRunsOnlyWhileHeld(t *testing.T) {
	t.Parallel()
	l, _ := newTestLease()
	ran := false
	if l.WhileHeld(func() { ran = true }) || ran {
		t.Fatal("fn ran without the lease")
	}
	acquireFor(t, l, time.Now().Add(time.Hour))
	if !l.WhileHeld(func() { ran = true }) || !ran {
		t.Fatal("fn did not run with the lease")
	}
	l.lose(reasonReleased)
	ran = false
	if l.WhileHeld(func() { ran = true }) || ran {
		t.Fatal("fn ran after the lease was lost")
	}
}

// TestWhileHeldSerializesWithLoss checks that the loss transition waits for
// a running fn and runs OnLose only after it, so OnLose sees the effects of
// fn, and that a call after the transition does not run fn.
func TestWhileHeldSerializesWithLoss(t *testing.T) { //nolint:paralleltest // Not parallel: checks goroutine stacks across the process.
	const waitTimeout = 5 * time.Second

	l, lost := newTestLease()
	// published is set by the WhileHeld callback as its last effect. OnLose
	// records whether it saw that effect, so a loss transition that runs
	// before the callback returns fails the test even if it is not noticed
	// through timing.
	var published, lostBeforePublish atomic.Bool
	l.OnLose = func() {
		if !published.Load() {
			lostBeforePublish.Store(true)
		}
		lost.Add(1)
	}
	acquireFor(t, l, time.Now().Add(time.Hour))

	inFn := make(chan struct{})
	releaseFn := make(chan struct{})
	release := sync.OnceFunc(func() { close(releaseFn) })
	whileHeldDone := make(chan struct{})
	var lossDone chan struct{}
	joinWorker := func(done <-chan struct{}, name string) bool {
		t.Helper()
		select {
		case <-done:
			return true
		case <-time.After(waitTimeout):
			t.Errorf("timed out waiting for the %s worker to exit", name)
			return false
		}
	}
	t.Cleanup(func() {
		release()
		joinWorker(whileHeldDone, "WhileHeld")
		if lossDone != nil {
			joinWorker(lossDone, "loss transition")
		}
	})

	var whileHeldRan bool
	go func() {
		defer close(whileHeldDone)
		whileHeldRan = l.WhileHeld(func() {
			close(inFn)
			<-releaseFn
			published.Store(true)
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
	// Wait until the loss transition has reached the ownership lock held by
	// fn, or has completed, which is the failure. Neither case depends on a
	// fixed delay.
	eventually(t, "the loss transition to reach the ownership lock", func() bool {
		select {
		case <-lossDone:
			return true
		default:
			return lossBlockedOnOwnershipLock()
		}
	})
	select {
	case <-lossDone:
		t.Fatal("the loss transition did not wait for the running fn")
	default:
	}
	if got := lost.Load(); got != 0 {
		t.Fatalf("OnLose ran %d times before fn returned", got)
	}

	release()
	if !joinWorker(whileHeldDone, "WhileHeld") {
		return
	}
	if !whileHeldRan {
		t.Fatal("WhileHeld reported that fn did not run")
	}
	if !joinWorker(lossDone, "loss transition") {
		return
	}
	if got := lost.Load(); got != 1 {
		t.Fatalf("OnLose ran %d times, want 1", got)
	}
	if lostBeforePublish.Load() {
		t.Fatal("OnLose ran before fn published its effect")
	}
	if l.WhileHeld(func() { t.Error("fn ran after the loss transition") }) {
		t.Fatal("WhileHeld ran fn after the loss transition")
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
	if !l.Held() || !l.WhileHeld(func() {}) {
		t.Fatal("ownership ended before the expiry")
	}
	clock.Advance(time.Millisecond)
	if l.Held() || l.WhileHeld(func() { t.Error("fn ran at the expiry") }) {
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
	if err := runBlockedRenewalScenario(t, checkpointTimeout); err != nil {
		t.Fatal(err)
	}
}

// checkpointTimeout bounds the wait for each renewal checkpoint of the
// blocked-renewal scenario, so a missing checkpoint fails the test and lets
// Cleanup run before the package timeout.
const checkpointTimeout = 10 * time.Second

// awaitCheckpoint waits for signal until the deadline of timeout. It also
// stops when the lease worker has exited (workerDone), because no later
// signal can arrive then. The returned error names the missing checkpoint.
func awaitCheckpoint(signal, workerDone <-chan struct{}, name string, timeout time.Duration) error {
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-signal:
		return nil
	case <-workerDone:
		return fmt.Errorf("the lease worker exited before the %q checkpoint", name)
	case <-timer.C:
		return fmt.Errorf("timed out after %s waiting for the %q checkpoint", timeout, name)
	}
}

// runBlockedRenewalScenario runs the blocked-renewal scenario. It returns an
// error when a checkpoint is missing; other failures end the test directly.
func runBlockedRenewalScenario(t *testing.T, timeout time.Duration) error {
	t.Helper()
	database := dbtest.New(t)
	clock := newTestClock()
	var acquired, lost atomic.Int32
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	a := &Lease{DB: database, InstanceID: "a", DeadlineNow: clock.Now, Logger: logger,
		OnAcquire: func(context.Context) { acquired.Add(1) }, OnLose: func() { lost.Add(1) },
		renewEvery: 20 * time.Millisecond, poll: 5 * time.Millisecond}
	b := &Lease{DB: database, InstanceID: "b", Logger: logger}

	type acquisitionResult struct {
		held bool
		err  error
	}
	firstAcquisition := make(chan acquisitionResult, 1)
	var calls atomic.Int32
	blocked := make(chan struct{})
	unblock := make(chan struct{})
	third := make(chan struct{})
	a.renew = func(ctx context.Context) (bool, error) {
		switch calls.Add(1) {
		case 1:
			held, err := a.TryAcquire(ctx)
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
		release()
		<-done
	})

	startupCtx, cancelStartup := context.WithTimeout(ctx, 5*time.Second)
	defer cancelStartup()
	go func() { defer close(done); a.Run(ctx) }()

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
	if err := awaitCheckpoint(blocked, done, "blocked", timeout); err != nil {
		return err
	}
	if !a.Held() {
		t.Fatal("the instance does not hold the lease before the expiry")
	}
	if held, err := b.TryAcquire(ctx); err != nil || held {
		t.Fatalf("the other instance took a valid lease: %v %v", held, err)
	}

	// The expiry arrives while the renewal is still blocked.
	clock.Advance(TTL)
	if a.Held() {
		t.Fatal("the instance holds the lease at the confirmed expiry")
	}
	eventually(t, "the loss callback", func() bool { return lost.Load() == 1 })
	// Expire the database row independently of the local ownership deadline.
	tag, err := database.Pool.Exec(ctx, "UPDATE instance_leases SET expire_time = now() - interval '1 second' WHERE lease_name = $1", Name)
	if err != nil || tag.RowsAffected() != 1 {
		t.Fatalf("expire lease row: updated %d rows, error %v", tag.RowsAffected(), err)
	}
	if held, err := b.TryAcquire(ctx); err != nil || !held {
		t.Fatalf("the other instance could not take the expired lease: %v %v", held, err)
	}

	// The blocked renewal now reports success of the lost period.
	release()
	if err := awaitCheckpoint(third, done, "third", timeout); err != nil {
		return err
	}
	if a.Held() {
		t.Fatal("a late result reactivated the lost ownership")
	}
	if got := lost.Load(); got != 1 {
		t.Fatalf("OnLose ran %d times, want 1", got)
	}
	if got := acquired.Load(); got != 1 {
		t.Fatalf("OnAcquire ran %d times, want 1", got)
	}
	return nil
}

type watchedLease struct {
	lease   *Lease
	confirm chan struct{}
	started chan context.Context
	losses  *atomic.Int32
}

func newWatchedLease(t *testing.T) watchedLease {
	t.Helper()
	l, losses := newTestLease()
	w := watchedLease{
		lease:   l,
		confirm: make(chan struct{}),
		started: make(chan context.Context, 2),
		losses:  losses,
	}
	s := &Supervisor{Logger: l.Logger}
	s.Add(ComponentFunc{ComponentName: "test", RunFunc: func(ctx context.Context) error {
		w.started <- ctx
		<-ctx.Done()
		return nil
	}})
	l.OnAcquire = func(context.Context) { s.Start() }
	l.OnLose = func() {
		s.Stop()
		losses.Add(1)
	}
	l.renew = func(context.Context) (bool, error) {
		// Let the reply arrive after the attempt's deadline when the test asks.
		select {
		case <-w.confirm:
			return true, nil
		case <-t.Context().Done():
			return false, t.Context().Err()
		}
	}
	l.init()
	go l.watch(t.Context())
	t.Cleanup(s.Stop)
	synctest.Wait()
	return w
}

func (w watchedLease) componentContext(t *testing.T) context.Context {
	t.Helper()
	select {
	case ctx := <-w.started:
		return ctx
	default:
		t.Fatal("supervisor did not start the component")
		return nil
	}
}

func TestWatcherReschedulesForConfirmedAcquisition(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		w := newWatchedLease(t)
		for period := int32(1); period <= 2; period++ {
			// The first attempt starts at 0.010 s and succeeds at 30.005 s.
			// Both periods confirm while the watcher is waiting on an unheld poll.
			time.Sleep(10 * time.Millisecond)
			go w.lease.renewOnce(t.Context())
			synctest.Wait()
			time.Sleep(TTL - 5*time.Millisecond)
			w.confirm <- struct{}{}
			synctest.Wait()

			ctx := w.componentContext(t)
			go w.lease.renewOnce(t.Context())
			synctest.Wait()
			if !w.lease.Held() || ctx.Err() != nil || w.losses.Load() != period-1 {
				t.Fatalf("period %d ended before its deadline", period)
			}

			time.Sleep(5 * time.Millisecond)
			synctest.Wait()
			if w.lease.Held() || ctx.Err() != context.Canceled || w.losses.Load() != period {
				t.Fatalf("period %d at deadline: held = %v, component error = %v, losses = %d",
					period, w.lease.Held(), ctx.Err(), w.losses.Load())
			}

			w.confirm <- struct{}{}
			synctest.Wait()
			if w.lease.Held() || len(w.started) != 0 || w.losses.Load() != period {
				t.Fatalf("late renewal changed period %d after loss", period)
			}
		}
	})
}

func TestWatcherReschedulesForConfirmedRenewal(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		w := newWatchedLease(t)
		go w.lease.renewOnce(t.Context())
		w.confirm <- struct{}{}
		synctest.Wait()
		ctx := w.componentContext(t)

		time.Sleep(RenewInterval)
		go w.lease.renewOnce(t.Context())
		w.confirm <- struct{}{}
		synctest.Wait()

		time.Sleep(RenewInterval)
		go w.lease.renewOnce(t.Context())
		synctest.Wait()
		time.Sleep(RenewInterval + time.Millisecond)
		synctest.Wait()
		if !w.lease.Held() || ctx.Err() != nil || len(w.started) != 0 || w.losses.Load() != 0 {
			t.Fatal("confirmed renewal did not preserve the active component past the original deadline")
		}

		time.Sleep(RenewInterval - time.Millisecond)
		synctest.Wait()
		if w.lease.Held() || ctx.Err() != context.Canceled || w.losses.Load() != 1 {
			t.Fatalf("at renewed deadline: held = %v, component error = %v, losses = %d",
				w.lease.Held(), ctx.Err(), w.losses.Load())
		}

		w.confirm <- struct{}{}
		synctest.Wait()
		if w.lease.Held() || len(w.started) != 0 || w.losses.Load() != 1 {
			t.Fatal("late renewal changed the ended ownership period")
		}
	})
}

func TestWaitIgnoresExpiredAcquisition(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		clock := newTestClock()
		l, lost := newTestLease()
		l.DeadlineNow = clock.Now
		acquireFor(t, l, clock.Now().Add(TTL))
		if err := l.Wait(t.Context()); err != nil {
			t.Fatalf("Wait with a current lease: %v", err)
		}

		// Advance to the deadline before the watcher records the loss.
		clock.Advance(TTL)
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		if err := l.Wait(ctx); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("Wait with an expired lease: got %v, want %v", err, context.DeadlineExceeded)
		}
		if got := lost.Load(); got != 1 {
			t.Fatalf("OnLose ran %d times, want 1", got)
		}

		done := make(chan error, 1)
		go func() { done <- l.Wait(t.Context()) }()
		synctest.Wait()
		select {
		case err := <-done:
			t.Fatalf("Wait without a lease returned %v", err)
		default:
		}
		acquireFor(t, l, clock.Now().Add(TTL))
		if err := <-done; err != nil {
			t.Fatalf("Wait after reacquisition: %v", err)
		}
	})
}

func TestWaitEndsDuringExpiryCleanup(t *testing.T) {
	t.Parallel()
	for _, wantErr := range []error{context.Canceled, context.DeadlineExceeded} {
		t.Run(wantErr.Error(), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				clock := newTestClock()
				l, _ := newTestLease()
				l.DeadlineNow = clock.Now
				cleanupStarted := make(chan struct{})
				cleanupGate := make(chan struct{})
				defer close(cleanupGate)
				l.OnLose = func() {
					close(cleanupStarted)
					<-cleanupGate
				}
				acquireFor(t, l, clock.Now().Add(TTL))
				clock.Advance(TTL)

				ctx, cancel := context.WithTimeout(t.Context(), time.Second)
				defer cancel()
				done := make(chan error, 1)
				go func() { done <- l.Wait(ctx) }()
				<-cleanupStarted
				if wantErr == context.Canceled {
					cancel()
				} else {
					time.Sleep(time.Second)
				}
				synctest.Wait()
				select {
				case err := <-done:
					if !errors.Is(err, wantErr) {
						t.Fatalf("Wait during OnLose: got %v, want %v", err, wantErr)
					}
				default:
					t.Fatal("Wait still blocked on OnLose after its context ended")
				}
			})
		})
	}
}

func TestWaitSharesExpiryWhileTransitionIsBlocked(t *testing.T) {
	t.Parallel()
	clock := newTestClock()
	expireAt := clock.Now().Add(TTL)
	l, lost := newTestLease()
	observedExpiry := make(chan struct{}, 3)
	l.DeadlineNow = func() time.Time {
		now := clock.Now()
		if now.Equal(expireAt) {
			select {
			case observedExpiry <- struct{}{}:
			default:
			}
		}
		return now
	}
	var workers sync.WaitGroup
	defer workers.Wait()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	acquireStarted := make(chan struct{})
	acquireGate := make(chan struct{})
	finishAcquire := sync.OnceFunc(func() { close(acquireGate) })
	defer finishAcquire()
	cleanupStarted := make(chan struct{})
	cleanupGate := make(chan struct{})
	finishCleanup := sync.OnceFunc(func() { close(cleanupGate) })
	defer finishCleanup()
	cleanupFinished := make(chan struct{})
	acquiredAfterCleanup := make(chan bool, 1)
	firstAcquire := true
	l.OnAcquire = func(context.Context) {
		if firstAcquire {
			firstAcquire = false
			close(acquireStarted)
			<-acquireGate
			return
		}
		select {
		case <-cleanupFinished:
			acquiredAfterCleanup <- true
		default:
			acquiredAfterCleanup <- false
		}
	}
	l.OnLose = func() {
		if lost.Add(1) == 1 {
			close(cleanupStarted)
			<-cleanupGate
			close(cleanupFinished)
		}
	}

	waitFor := func(ch <-chan struct{}, what string) {
		t.Helper()
		select {
		case <-ch:
		case <-ctx.Done():
			t.Fatalf("timed out waiting for %s", what)
		}
	}
	workers.Go(func() { l.applyRenewal(context.Background(), 0, true, "", expireAt) })
	waitFor(acquireStarted, "OnAcquire")
	clock.Advance(TTL)

	cancelCtx, cancelWaiter := context.WithCancel(ctx)
	defer cancelWaiter()
	canceled := make(chan error, 1)
	workers.Go(func() { canceled <- l.Wait(cancelCtx) })
	waitFor(observedExpiry, "the first waiter to observe expiry")
	l.mu.Lock()
	request := l.pendingExpiry
	l.mu.Unlock()
	if request == nil {
		t.Fatal("the first waiter did not request expiry")
	}
	live := make(chan error, 2)
	for range cap(live) {
		workers.Go(func() { live <- l.Wait(ctx) })
	}
	for range cap(live) {
		waitFor(observedExpiry, "another waiter to observe expiry")
	}

	l.mu.Lock()
	sharedRequest := l.pendingExpiry
	l.mu.Unlock()
	if sharedRequest != request {
		t.Fatal("later waiters did not share the first expiry request")
	}

	cancelWaiter()
	select {
	case err := <-canceled:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Wait during OnAcquire: got %v, want context.Canceled", err)
		}
	case <-ctx.Done():
		t.Fatal("Wait still blocked on the transition lock after cancellation")
	}

	finishAcquire()
	waitFor(cleanupStarted, "OnLose")
	epoch, _, _ := l.snapshot()
	workers.Go(func() { l.applyRenewal(context.Background(), epoch, true, "", clock.Now().Add(TTL)) })
	select {
	case err := <-live:
		t.Fatalf("Wait during cleanup returned %v", err)
	default:
	}
	finishCleanup()
	select {
	case afterCleanup := <-acquiredAfterCleanup:
		if !afterCleanup {
			t.Fatal("OnAcquire ran before OnLose finished")
		}
	case <-ctx.Done():
		t.Fatal("OnAcquire did not run after OnLose finished")
	}
	for range cap(live) {
		if err := <-live; err != nil {
			t.Fatalf("Wait after reacquisition: %v", err)
		}
	}
	if got := lost.Load(); got != 1 {
		t.Fatalf("OnLose ran %d times, want 1", got)
	}
}

func TestExpiryRequestRechecksPeriodAndDeadline(t *testing.T) {
	t.Parallel()
	clock := newTestClock()
	l, lost := newTestLease()
	l.DeadlineNow = clock.Now
	acquireFor(t, l, clock.Now().Add(TTL))

	newRequest := func() chan struct{} {
		l.mu.Lock()
		defer l.mu.Unlock()
		l.pendingExpiry = make(chan struct{})
		return l.pendingExpiry
	}
	request := newRequest()
	l.expireIfDue(request)
	select {
	case <-request:
	default:
		t.Fatal("a request that found a valid deadline did not wake waiters")
	}
	if !l.Held() || lost.Load() != 0 {
		t.Fatal("the request expired a valid lease")
	}

	oldRequest := newRequest()
	l.lose(reasonReleased)
	select {
	case <-oldRequest:
	default:
		t.Fatal("release did not notify the expired period's waiters")
	}
	acquireFor(t, l, clock.Now().Add(TTL))
	clock.Advance(TTL)
	currentRequest := newRequest()

	l.expireIfDue(oldRequest)
	if got := lost.Load(); got != 1 {
		t.Fatalf("the old request recorded an extra loss: got %d loss callbacks, want 1", got)
	}
	select {
	case <-currentRequest:
		t.Fatal("the old request completed the current period's expiry request")
	default:
	}

	l.expireIfDue(currentRequest)
	if got := lost.Load(); got != 2 {
		t.Fatalf("OnLose ran %d times, want 2", got)
	}
}

func TestWaitRechecksOwnershipAfterWake(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		l, _ := newTestLease()
		l.init()
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		done := make(chan error, 1)
		go func() { done <- l.Wait(ctx) }()
		synctest.Wait()

		// A waiter can observe the signal from an ownership period after
		// the loss transition has already installed the next channel.
		l.mu.Lock()
		previous := l.acquired
		l.acquired = make(chan struct{})
		close(previous)
		l.mu.Unlock()
		synctest.Wait()
		select {
		case err := <-done:
			t.Fatalf("Wait after a stale wake returned %v", err)
		default:
		}

		cancel()
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Fatalf("Wait after cancellation: got %v, want %v", err, context.Canceled)
		}
	})
}

// acquireDeadlineTolerance is the scheduling slack allowed between the
// confirmed expiry and the deadline of the acquisition context.
const acquireDeadlineTolerance = 50 * time.Millisecond

// checkAcquireDeadline returns an error when deadline is not within tolerance
// of expireAt on either side. A deadline before the expiry would end the
// acquisition work early; one after it would let that work delay the loss
// transition.
func checkAcquireDeadline(deadline, expireAt time.Time, tolerance time.Duration) error {
	if delta := deadline.Sub(expireAt); delta < -tolerance || delta > tolerance {
		return fmt.Errorf("the acquisition context has deadline %v, %v from the expiry %v, want within %v", deadline, delta, expireAt, tolerance)
	}
	return nil
}

// TestLeaseAcquireCallbackBoundedByExpiry checks that the work that runs on
// acquisition cannot delay the expiry transition: its context ends at the
// confirmed expiry, so a callback that waits on I/O (a database read) returns
// then, and the loss transition runs OnLose right after it instead of after
// the full I/O timeout.
func TestLeaseAcquireCallbackBoundedByExpiry(t *testing.T) {
	t.Parallel()
	l, lost := newTestLease()
	var expireAt, deadline time.Time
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
	applied := make(chan struct{})
	go func() {
		defer close(applied)
		expireAt = time.Now().Add(200 * time.Millisecond)
		l.applyRenewal(context.Background(), 0, true, "", expireAt)
	}()
	var startupFailure string
	select {
	case <-started:
	case <-applied:
		startupFailure = "applyRenewal returned before the acquisition callback started"
	case <-time.After(2 * time.Second):
		startupFailure = "acquisition callback did not start within two seconds"
	}
	// The callback can start and return before this goroutine runs. Receiving
	// from started also publishes expireAt and the callback's deadline.
	select {
	case <-started:
	default:
		t.Fatal(startupFailure)
	}
	// The context is a timeout of the remaining time, so its deadline can
	// differ from the expiry by the time that the call took.
	if !hasDeadline {
		t.Fatalf("the acquisition context has no deadline, want the expiry %v", expireAt)
	}
	if err := checkAcquireDeadline(deadline, expireAt, acquireDeadlineTolerance); err != nil {
		t.Fatal(err)
	}

	// The watcher's expiry check waits for the callback, which ends at the
	// expiry; OnLose runs right after, well before the 10 second I/O bound.
	begin := time.Now()
	time.Sleep(time.Until(expireAt) + 10*time.Millisecond)
	l.expireIfDue(nil)
	<-applied
	if took := time.Since(begin); took > 2*time.Second {
		t.Fatalf("the loss transition took %v after the acquisition started, want about the expiry", took)
	}
	if end := <-returned; end.Sub(expireAt) > time.Second {
		t.Fatalf("the callback returned %v after the expiry", end.Sub(expireAt))
	}
	if l.Held() || lost.Load() != 1 {
		t.Fatalf("held %v, OnLose ran %d times, want not held and once", l.Held(), lost.Load())
	}
}

// gateHandler blocks the lease_acquired record until release is closed, as a
// slow log sink does.
type gateHandler struct {
	slog.Handler
	reached chan struct{}
	release chan struct{}
}

func (h gateHandler) Handle(ctx context.Context, r slog.Record) error {
	if r.Message == "lease_acquired" {
		close(h.reached)
		<-h.release
	}
	return h.Handler.Handle(ctx, r)
}

// TestLeaseAcquireLogAfterExpiryStartsNoWork checks that a lease_acquired log
// that returns after the confirmed deadline cannot start work, that the expiry
// transition still runs OnLose, and that a fresh acquisition still starts work
// exactly once.
func TestLeaseAcquireLogAfterExpiryStartsNoWork(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name        string
		advance     time.Duration
		wantAcquire int32
	}{
		{name: "deadline passed while logging", advance: 2 * time.Second, wantAcquire: 0},
		{name: "deadline not passed", advance: 0, wantAcquire: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			clock := newTestClock()
			h := gateHandler{
				Handler: slog.NewTextHandler(io.Discard, nil),
				reached: make(chan struct{}),
				release: make(chan struct{}),
			}
			l, lost := newTestLease()
			l.Logger = slog.New(h)
			l.DeadlineNow = clock.Now
			var acquired atomic.Int32
			l.OnAcquire = func(context.Context) { acquired.Add(1) }
			l.init()
			expireAt := clock.Now().Add(time.Second)
			applied := make(chan struct{})
			// Any exit after the worker starts, including the startup timeout
			// below, must release the logger gate and join the worker. A
			// worker that reaches the logger late would otherwise block on the
			// gate while it holds the lease transition lock.
			const joinTimeout = 5 * time.Second
			release := sync.OnceFunc(func() { close(h.release) })
			t.Cleanup(func() {
				release()
				select {
				case <-applied:
				case <-time.After(joinTimeout):
					t.Errorf("timed out waiting for the %q acquisition worker to exit", tc.name)
				}
			})
			go func() {
				defer close(applied)
				l.applyRenewal(context.Background(), 0, true, "", expireAt)
			}()
			select {
			case <-h.reached:
			case <-time.After(5 * time.Second):
				t.Fatal("the lease_acquired log did not start")
			}
			clock.Advance(tc.advance)
			release()
			<-applied
			if got := acquired.Load(); got != tc.wantAcquire {
				t.Fatalf("OnAcquire ran %d times, want %d", got, tc.wantAcquire)
			}
			// The expiry transition ends the period and runs OnLose.
			clock.Advance(2 * time.Second)
			l.expireIfDue(nil)
			if l.Held() || lost.Load() != 1 {
				t.Fatalf("held %v, OnLose ran %d times, want not held and once", l.Held(), lost.Load())
			}
		})
	}
}

// cancelHandler cancels a context when the lease_acquired record is written,
// as a worker that is shutting down while the log runs.
type cancelHandler struct {
	slog.Handler
	cancel context.CancelFunc
}

func (h cancelHandler) Handle(ctx context.Context, r slog.Record) error {
	if r.Message == "lease_acquired" {
		h.cancel()
	}
	return h.Handler.Handle(ctx, r)
}

// TestLeaseAcquireLogCanceledWorkerStartsNoWork checks that a worker context
// that is canceled while the lease_acquired record is written starts no
// components, and that OnAcquire's context ends with the worker context.
func TestLeaseAcquireLogCanceledWorkerStartsNoWork(t *testing.T) {
	t.Parallel()
	clock := newTestClock()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	l, _ := newTestLease()
	l.Logger = slog.New(cancelHandler{Handler: slog.NewTextHandler(io.Discard, nil), cancel: cancel})
	l.DeadlineNow = clock.Now
	var acquired atomic.Int32
	l.OnAcquire = func(context.Context) { acquired.Add(1) }
	l.init()
	l.applyRenewal(ctx, 0, true, "", clock.Now().Add(time.Second))
	if got := acquired.Load(); got != 0 {
		t.Fatalf("OnAcquire ran %d times after the worker was canceled, want 0", got)
	}
}

// TestLeaseAcquireCallbackContextEndsWithWorker checks that the context of
// OnAcquire ends when the worker context is canceled.
func TestLeaseAcquireCallbackContextEndsWithWorker(t *testing.T) {
	t.Parallel()
	clock := newTestClock()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	l, _ := newTestLease()
	l.DeadlineNow = clock.Now
	var acquireCtx context.Context
	l.OnAcquire = func(c context.Context) { acquireCtx = c; cancel() }
	l.init()
	l.applyRenewal(ctx, 0, true, "", clock.Now().Add(time.Hour))
	if acquireCtx == nil {
		t.Fatal("OnAcquire did not run")
	}
	if acquireCtx.Err() == nil {
		t.Fatal("the context of OnAcquire is live after the worker context was canceled")
	}
}

func TestLeaseRunSkipsAcquisitionAfterCancellation(t *testing.T) {
	t.Parallel()
	l, _ := newTestLease()
	l.DB = dbtest.New(t)
	calls := 0
	l.renew = func(context.Context) (bool, error) {
		calls++
		return true, nil
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	l.Run(ctx)

	if calls != 0 {
		t.Fatalf("%d acquisition or renewal calls, want 0", calls)
	}
}

// TestLeaseRunAfterCanceledStartup checks a startup cancellation that arrives
// after the caller admitted the lease worker and before the first call: the
// worker context is still live, and no acquisition may start. A live startup
// context acquires, and its later cancellation does not stop the renewals.
func TestLeaseRunAfterCanceledStartup(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		canceled bool
	}{
		{name: "canceled before the first call", canceled: true},
		{name: "live startup"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			l, _ := newTestLease()
			l.DB = dbtest.New(t)
			l.renewEvery = time.Millisecond
			var calls atomic.Int32
			l.renew = func(context.Context) (bool, error) {
				calls.Add(1)
				return false, nil
			}
			startup, cancelStartup := context.WithCancel(t.Context())
			defer cancelStartup()
			if tc.canceled {
				cancelStartup()
			}
			ctx, cancel := context.WithCancel(t.Context())
			done := make(chan struct{})
			go func() { defer close(done); l.RunAfterStartup(startup, ctx) }()
			t.Cleanup(func() { cancel(); <-done })

			if tc.canceled {
				// Absence has no event to wait for. This window covers many
				// renewal intervals of a worker that ignores the startup.
				time.Sleep(100 * time.Millisecond)
				if got := calls.Load(); got != 0 {
					t.Fatalf("%d acquisition calls after a canceled startup, want 0", got)
				}
			} else {
				eventually(t, "the first acquisition", func() bool { return calls.Load() > 0 })
				cancelStartup()
				seen := calls.Load()
				eventually(t, "a call after the startup cancellation", func() bool { return calls.Load() > seen+1 })
			}
			cancel()
			awaitLeaseEvent(t, done, "Run to return")
		})
	}
}

// waitForHeld waits for the first lease acquisition of the worker whose Run
// ends by closing done. The wait has its own deadline, independent of the
// worker context, and it also fails at once when the worker exits first, so a
// refused or failing acquisition ends the fixture with the failed phase and
// not with the package timeout. The cleanup of the caller still cancels and
// joins the worker.
func waitForHeld(t *testing.T, ctx context.Context, a *Lease, done <-chan struct{}) {
	t.Helper()
	startupCtx, cancelStartup := context.WithTimeout(ctx, 5*time.Second)
	defer cancelStartup()
	go func() {
		select {
		case <-done:
			cancelStartup()
		case <-startupCtx.Done():
		}
	}()
	err := a.Wait(startupCtx)
	select {
	case <-done:
		if !a.Held() {
			t.Fatalf("the worker exited before the first lease acquisition: %v", err)
		}
		return
	default:
	}
	if err != nil {
		t.Fatalf("timed out waiting for the first lease acquisition: %v", err)
	}
}

// goroutineBlockedIn reports whether a goroutine is blocked on a mutex inside
// the function whose stack line contains fn.
func goroutineBlockedIn(fn string) bool {
	buf := make([]byte, 1<<20)
	for {
		n := runtime.Stack(buf, true)
		if n < len(buf) {
			buf = buf[:n]
			break
		}
		buf = make([]byte, 2*len(buf))
	}
	for _, g := range strings.Split(string(buf), "\n\n") {
		header, _, _ := strings.Cut(g, "\n")
		if strings.Contains(header, "sync.Mutex.Lock") && strings.Contains(g, fn) {
			return true
		}
	}
	return false
}

// TestLeaseRunCancelWhileAcquisitionWaitsForTransition checks that a
// confirmed acquisition that waits for a running transition (such as the
// OnLose of the previous period) starts no ownership period and runs no
// OnAcquire when Run is canceled meanwhile, and that the shutdown release
// still deletes the row that the acquisition wrote.
func TestLeaseRunCancelWhileAcquisitionWaitsForTransition(t *testing.T) { //nolint:paralleltest // Not parallel: checks goroutine stacks across the process.
	database := dbtest.New(t)
	var acquired atomic.Int32
	l := &Lease{
		DB:         database,
		InstanceID: "a",
		Logger:     slog.New(slog.NewTextHandler(io.Discard, nil)),
		OnAcquire:  func(context.Context) { acquired.Add(1) },
	}
	l.init()
	// The acquisition writes the row and confirms it, as a real renewal does.
	l.renew = l.TryAcquire

	// Stand in for a previous transition whose callback still runs: it holds
	// transitionMu until the test lets it finish.
	l.transitionMu.Lock()
	unlocked := false
	defer func() {
		if !unlocked {
			l.transitionMu.Unlock()
		}
	}()

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan struct{})
	go func() { defer close(done); l.Run(ctx) }()

	eventually(t, "the acquisition to wait for the transition lock", func() bool {
		return goroutineBlockedIn("(*Lease).applyRenewal(")
	})
	cancel()
	l.transitionMu.Unlock()
	unlocked = true
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("Run did not return after cancellation")
	}

	if got := acquired.Load(); got != 0 {
		t.Fatalf("OnAcquire ran %d times after Run was canceled, want 0", got)
	}
	if l.Held() {
		t.Fatal("the lease is held after Run was canceled")
	}
	var rows int
	if err := database.Pool.QueryRow(context.Background(), "SELECT count(*) FROM instance_leases WHERE lease_name = $1 AND holder = $2", Name, "a").Scan(&rows); err != nil || rows != 0 {
		t.Fatalf("the shutdown release left %d rows, error %v; want 0", rows, err)
	}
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
	a.renew = a.TryAcquire
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); a.Run(ctx) }()
	t.Cleanup(func() { cancel(); <-done })
	waitForHeld(t, ctx, a, done)
	_, initialExpiry, _ := a.snapshot()

	// A renewal that starts after the clock moves confirms a later expiry.
	// Wait for that confirmation and not for a count of renewal calls, because
	// a call that sampled the clock before the move confirms the old expiry.
	clock.Advance(20 * time.Second)
	eventually(t, "a confirmed expiry later than the initial one", func() bool {
		_, expireAt, held := a.snapshot()
		return held && expireAt.After(initialExpiry)
	})
	// Past the first deadline (30 s after the acquisition).
	clock.Advance(15 * time.Second)
	time.Sleep(50 * time.Millisecond)
	if !a.Held() || lost.Load() != 0 {
		t.Fatalf("held %v, OnLose ran %d times after the renewal", a.Held(), lost.Load())
	}
}

// TestLeaseReleaseDrain checks that releasing the lease still gives it up at
// once: OnLose runs once, the row is deleted and another instance takes it
// without waiting for the TTL.
func TestLeaseReleaseDrain(t *testing.T) {
	t.Parallel()
	database := dbtest.New(t)
	var lost atomic.Int32
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	a := &Lease{DB: database, InstanceID: "a", Logger: logger,
		OnLose: func() { lost.Add(1) }, renewEvery: 20 * time.Millisecond, poll: 5 * time.Millisecond}
	b := &Lease{DB: database, InstanceID: "b", Logger: logger}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); a.Run(ctx) }()
	t.Cleanup(func() { cancel(); <-done })
	waitForHeld(t, ctx, a, done)
	if held, err := b.TryAcquire(context.Background()); err != nil || held {
		t.Fatalf("the other instance took a valid lease: %v %v", held, err)
	}
	// The drain ends the context of Run, which releases the lease.
	cancel()
	<-done
	if a.Held() || lost.Load() != 1 {
		t.Fatalf("held %v, OnLose ran %d times after the drain", a.Held(), lost.Load())
	}
	if held, err := b.TryAcquire(context.Background()); err != nil || !held {
		t.Fatalf("the other instance could not take the released lease: %v %v", held, err)
	}
}

func TestLeaseRunRenewsDuringComponentDrain(t *testing.T) {
	t.Parallel()
	a, lost := newTestLease()
	a.DB = dbtest.New(t)
	clock := newTestClock()
	a.DeadlineNow = clock.Now
	a.renewEvery = 20 * time.Millisecond
	acquisitions := 0
	a.renew = func(ctx context.Context) (bool, error) {
		acquisitions++
		if acquisitions == 1 {
			return a.TryAcquire(ctx)
		}
		return false, errors.New("hold the original local deadline until drain starts")
	}
	s := &Supervisor{Logger: a.Logger}
	started, stopping, finish := make(chan struct{}), make(chan struct{}), make(chan struct{})
	finishDrain := sync.OnceFunc(func() { close(finish) })
	s.Add(ComponentFunc{ComponentName: "gated", RunFunc: func(ctx context.Context) error {
		close(started)
		<-ctx.Done()
		close(stopping)
		<-finish
		return nil
	}})
	a.OnAcquire = func(context.Context) { s.Start() }
	a.OnDrain = s.BeginStop
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); a.Run(ctx) }()
	t.Cleanup(func() { finishDrain(); cancel(); <-done })
	awaitLeaseEvent(t, started, "component start")
	epoch, initialExpiry, _ := a.snapshot()
	clock.Advance(20 * time.Second)
	cancel()
	awaitLeaseEvent(t, stopping, "component cancellation")

	if a.Held() || a.WhileHeld(func() { t.Error("admitted work during drain") }) {
		t.Fatal("the draining holder admitted new work")
	}
	if err := a.Wait(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("Wait on draining holder returned %v, want cancellation", err)
	}
	eventually(t, "drain renewal", func() bool {
		currentEpoch, confirmedExpiry, held := a.snapshot()
		return held && currentEpoch == epoch && confirmedExpiry.After(initialExpiry)
	})
	clock.Advance(15 * time.Second)
	_, confirmedExpiry, held := a.snapshot()
	if !held || !clock.Now().After(initialExpiry) || !clock.Now().Before(confirmedExpiry) {
		t.Fatal("the holder did not retain ownership past its original deadline")
	}
	b := &Lease{DB: a.DB, InstanceID: "successor", Logger: a.Logger}
	if held, err := b.TryAcquire(t.Context()); err != nil || held {
		t.Fatalf("successor acquired before the drain finished: held=%v err=%v", held, err)
	}
	finishDrain()
	awaitLeaseEvent(t, done, "lease release")
	if lost.Load() != 0 {
		t.Fatalf("OnLose ran %d times after OnDrain, want 0", lost.Load())
	}
	if held, err := b.TryAcquire(t.Context()); err != nil || !held {
		t.Fatalf("successor could not acquire after release: held=%v err=%v", held, err)
	}
}

func TestLeaseRunDrainDoesNotReacquireAfterLoss(t *testing.T) {
	t.Parallel()
	a, lost := newTestLease()
	a.DB = dbtest.New(t)
	a.renewEvery = 20 * time.Millisecond
	stopping, drained := make(chan struct{}), make(chan struct{})
	finishDrain := sync.OnceFunc(func() { close(drained) })
	a.OnDrain = func() <-chan struct{} {
		close(stopping)
		return drained
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); a.Run(ctx) }()
	t.Cleanup(func() { finishDrain(); cancel(); <-done })
	eventually(t, "initial acquisition", a.Held)
	cancel()
	awaitLeaseEvent(t, stopping, "drain start")

	// Expire the database row while the holder is still draining. A drain
	// renewal must refuse the expired row even before the local deadline.
	// The row expires at -infinity, not at now(): the renewal compares
	// expire_time with now(), which is the start time of its own statement.
	// A renewal that started just before this UPDATE has an earlier now()
	// than the UPDATE, so a row that expired at the UPDATE's now() is still
	// live for that renewal, which then extends it by a full TTL and the
	// holder never loses the lease.
	if _, err := a.DB.Pool.Exec(t.Context(), "UPDATE instance_leases SET expire_time = '-infinity' WHERE lease_name = $1", Name); err != nil {
		t.Fatal(err)
	}
	eventually(t, "local lease loss", func() bool {
		_, _, held := a.snapshot()
		return !held
	})
	b := &Lease{DB: a.DB, InstanceID: "successor", Logger: a.Logger}
	if held, err := b.TryAcquire(t.Context()); err != nil || !held {
		t.Fatalf("successor could not acquire the expired lease: held=%v err=%v", held, err)
	}
	finishDrain()
	awaitLeaseEvent(t, done, "old process shutdown")
	if lost.Load() != 0 {
		t.Fatalf("OnLose ran %d times during an active drain, want 0", lost.Load())
	}
	if held, err := a.TryAcquire(t.Context()); err != nil || held {
		t.Fatalf("old shutdown removed the successor's lease: acquired=%v err=%v", held, err)
	}
}

// The shutdown window of the tests whose components never stop before the
// deadline and that then need the delete of the row to complete. Production
// keeps ReleaseReserve for the delete, which one commit on a loaded test
// database can exceed: a forced checkpoint of a parallel DROP DATABASE took
// seconds in CI. So these tests give the delete the whole releaseTimeout.
const (
	drainTestWindow  = time.Second
	drainTestReserve = releaseTimeout
	drainTestTimeout = drainTestWindow + drainTestReserve
)

// awaitDrainedShutdown waits for a shutdown with the drain test window.
func awaitDrainedShutdown(t *testing.T, done <-chan struct{}, description string) {
	t.Helper()
	select {
	case <-done:
	case <-time.After(drainTestTimeout + 5*time.Second):
		t.Fatalf("timed out waiting for %s", description)
	}
}

// TestLeaseReleaseShare checks the split of the shutdown window that the
// drain tests replace.
func TestLeaseReleaseShare(t *testing.T) {
	t.Parallel()
	for timeout, want := range map[time.Duration]time.Duration{
		0:                      ReleaseReserve,
		2 * time.Second:        ReleaseReserve,
		400 * time.Millisecond: 100 * time.Millisecond,
	} {
		if got := (&Lease{componentDrainTimeout: timeout}).releaseShare(); got != want {
			t.Errorf("release share of a %v window = %v, want %v", timeout, got, want)
		}
	}
}

func TestLeaseRunBoundsComponentDrain(t *testing.T) {
	t.Parallel()
	a, _ := newTestLease()
	a.DB = dbtest.New(t)
	a.componentDrainTimeout, a.releaseReserve = drainTestTimeout, drainTestReserve
	// The gate stays open for the assertions: only the drain deadline may end
	// Run. Cleanup closes it so a Run that waits only for OnDrain still stops,
	// and then joins the goroutine with a bound instead of blocking until the
	// package timeout.
	gate := make(chan struct{})
	finishGate := sync.OnceFunc(func() { close(gate) })
	a.OnDrain = func() <-chan struct{} { return gate }
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); a.Run(ctx) }()
	t.Cleanup(func() {
		finishGate()
		cancel()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("timed out joining the Run goroutine after releasing the drain gate")
		}
	})
	eventually(t, "initial acquisition", a.Held)
	start := time.Now()
	cancel()
	awaitDrainedShutdown(t, done, "lease release at the component drain deadline")
	// The components get the window without the release reserve.
	if time.Since(start) < drainTestWindow*3/4 {
		t.Fatal("the holder released the lease before the drain deadline")
	}
	b := &Lease{DB: a.DB, InstanceID: "successor", Logger: a.Logger}
	if held, err := b.TryAcquire(t.Context()); err != nil || !held {
		t.Fatalf("component that never stopped blocked takeover: held=%v err=%v", held, err)
	}
}

func awaitLeaseEvent(t *testing.T, event <-chan struct{}, description string) {
	t.Helper()
	select {
	case <-event:
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for %s", description)
	}
}

// TestLeaseReleaseWaitsForRenewalInFlight checks that the drain lets a
// renewal call in flight finish before it deletes the row. The stub models
// pgx and the server: the call returns at once when its context ends, but the
// server still writes the row afterwards, because pgx stops a statement only
// with an asynchronous cancel request. If the drain abandoned the call, that
// late write would follow the deletion and block the next instance until the
// TTL ends.
func TestLeaseReleaseWaitsForRenewalInFlight(t *testing.T) {
	t.Parallel()
	database := dbtest.New(t)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	a := &Lease{DB: database, InstanceID: "a", Logger: logger,
		renewEvery: 20 * time.Millisecond, poll: 5 * time.Millisecond}
	b := &Lease{DB: database, InstanceID: "b", Logger: logger}
	draining := make(chan struct{})
	releaseWrite := sync.OnceFunc(func() { close(draining) })
	// The simulated server write runs in one goroutine that only the second
	// renewal call launches. It stores its result in writeErr and then closes
	// writeDone once, so the renewal call, the test body and the cleanup all
	// wait on the same signal. The write uses the test's database pool, so
	// cleanup must join it before the fixture closes the pool.
	var (
		writeLaunched atomic.Bool
		writeErr      error
		writeDone     = make(chan struct{})
	)
	var calls atomic.Int32
	var renewalCancelled atomic.Bool
	a.renew = func(ctx context.Context) (bool, error) {
		switch calls.Add(1) {
		case 1:
			return a.TryAcquire(ctx)
		case 2:
		default:
			return false, errors.New("a renewal started after the drain")
		}
		// The second call is in flight when the drain starts. The server
		// holds the write until the test releases it, whether or not the
		// client still waits.
		writeLaunched.Store(true)
		go func() {
			defer close(writeDone)
			<-draining
			// The write has its own deadline, so that a stuck database call
			// still returns and releases the waiters on writeDone. It does
			// not derive from the renewal context: the server write outlives
			// the client cancellation.
			writeCtx, cancelWrite := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancelWrite()
			_, writeErr = a.TryAcquire(writeCtx)
		}()
		select {
		case <-writeDone:
			return writeErr == nil, writeErr
		case <-ctx.Done():
			renewalCancelled.Store(true)
			return false, ctx.Err()
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); a.Run(ctx) }()
	// Registered before any assertion that can end the test after Run starts.
	// After Run is joined no renewal call can start, so whether the second
	// call launched the writer is final and the join below cannot wait for a
	// writer that never starts. The writer is bounded by its own deadline.
	t.Cleanup(func() {
		releaseWrite()
		cancel()
		<-done
		if writeLaunched.Load() {
			<-writeDone
		}
	})
	waitForHeld(t, ctx, a, done)
	eventually(t, "the renewal in flight", func() bool { return calls.Load() >= 2 })
	// Start the shutdown while the server write is still gated, so that the
	// drain must decide what to do with a renewal call that has not finished.
	cancel()
	// Give the drain time to act on the call in flight. A drain that cancels
	// the call or returns without it ends Run or the call context here.
	select {
	case <-done:
		t.Fatal("Run returned before the renewal in flight finished")
	case <-time.After(200 * time.Millisecond):
	}
	if renewalCancelled.Load() {
		t.Fatal("the drain cancelled the renewal call in flight")
	}
	releaseWrite()
	awaitLeaseEvent(t, done, "lease release after the renewal finished")
	// Wait for the server write, so that a write after the deletion is seen.
	awaitLeaseEvent(t, writeDone, "the server write of the renewal")
	if writeErr != nil {
		t.Fatalf("server write of the renewal: %v", writeErr)
	}
	if n := calls.Load(); n != 2 {
		t.Fatalf("%d renewal calls, want 2", n)
	}
	if held, err := b.TryAcquire(context.Background()); err != nil || !held {
		t.Fatalf("the other instance could not take the released lease: %v %v", held, err)
	}
}

// TestLeaseReleaseBoundsRenewalInFlight checks that the drain abandons a
// renewal call that does not finish within the drain grace, and still
// releases the lease.
func TestLeaseReleaseBoundsRenewalInFlight(t *testing.T) {
	t.Parallel()
	database := dbtest.New(t)
	var lost atomic.Int32
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	a := &Lease{DB: database, InstanceID: "a", Logger: logger, OnLose: func() { lost.Add(1) },
		renewEvery: 20 * time.Millisecond, poll: 5 * time.Millisecond, drainGrace: 100 * time.Millisecond}
	b := &Lease{DB: database, InstanceID: "b", Logger: logger}
	var calls atomic.Int32
	a.renew = func(ctx context.Context) (bool, error) {
		switch calls.Add(1) {
		case 1:
			return a.TryAcquire(ctx)
		case 2:
		default:
			return false, errors.New("a renewal started after the drain")
		}
		// A renewal that returns only when its context ends.
		<-ctx.Done()
		return false, ctx.Err()
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); a.Run(ctx) }()
	t.Cleanup(func() { cancel(); <-done })
	waitForHeld(t, ctx, a, done)
	eventually(t, "the renewal in flight", func() bool { return calls.Load() >= 2 })
	start := time.Now()
	cancel()
	// The drain must end near the 100 ms grace. The bound is far above the
	// grace to tolerate a slow scheduler and below RenewalDrainGrace, so a
	// drain that ignores the configured grace (default grace, no grace, or a
	// wait for the renewal to end on its own) fails here and does not hang.
	const drainUpperBound = time.Second
	select {
	case <-done:
	case <-time.After(drainUpperBound):
		t.Fatalf("the drain did not finish within %v of the shutdown, the drain grace is 100ms", drainUpperBound)
	}
	elapsed := time.Since(start)
	if elapsed < 100*time.Millisecond {
		t.Fatalf("the drain abandoned the renewal after %v, before the drain grace", elapsed)
	}
	if elapsed >= drainUpperBound {
		t.Fatalf("the drain took %v, want less than %v", elapsed, drainUpperBound)
	}
	if a.Held() || lost.Load() != 1 || calls.Load() != 2 {
		t.Fatalf("held %v, OnLose ran %d times and %d renewal calls after the drain", a.Held(), lost.Load(), calls.Load())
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
	var lost atomic.Int32
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	a := &Lease{DB: database, InstanceID: "a", Logger: logger,
		OnLose: func() { lost.Add(1) }}
	b := &Lease{DB: database, InstanceID: "b", Logger: logger}
	// The renewal commits the row and then reports an error, as a call does
	// when the connection breaks after the commit.
	a.renew = func(ctx context.Context) (bool, error) {
		if _, err := a.TryAcquire(context.Background()); err != nil {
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

// TestLeaseReleaseKeepsOtherHolderRow checks that a drain of an instance that
// does not own the lease leaves the row of the current holder.
func TestLeaseReleaseKeepsOtherHolderRow(t *testing.T) {
	t.Parallel()
	database := dbtest.New(t)
	var lost atomic.Int32
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	a := &Lease{DB: database, InstanceID: "a", Logger: logger,
		OnLose: func() { lost.Add(1) }}
	b := &Lease{DB: database, InstanceID: "b", Logger: logger}
	if held, err := b.TryAcquire(context.Background()); err != nil || !held {
		t.Fatalf("b could not acquire: %v %v", held, err)
	}
	a.Release()
	if lost.Load() != 0 {
		t.Fatalf("OnLose ran %d times for an instance that never held the lease", lost.Load())
	}
	// Check the row before b renews: a renewal inserts a missing row and
	// would hide a release that deleted the row of the current holder.
	var holder string
	if err := database.Pool.QueryRow(context.Background(), "SELECT holder FROM instance_leases WHERE lease_name = $1", Name).Scan(&holder); err != nil || holder != "b" {
		t.Fatalf("the row of the other holder was deleted: holder %q, error %v", holder, err)
	}
	if held, err := b.TryAcquire(context.Background()); err != nil || !held {
		t.Fatalf("b could not renew after the release of another instance: %v %v", held, err)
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
	l.renew = func(context.Context) (bool, error) { return next() }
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

// lossCleanup is an OnLose callback that a test holds open, to model
// components that are slow to stop after the lease is lost.
type lossCleanup struct {
	started chan struct{}
	gate    chan struct{}
	runs    atomic.Int32
	open    func()
}

func newLossCleanup() *lossCleanup {
	c := &lossCleanup{started: make(chan struct{}), gate: make(chan struct{})}
	c.open = sync.OnceFunc(func() { close(c.gate) })
	return c
}

// onLose is the OnLose callback: it announces itself and waits for the gate.
func (c *lossCleanup) onLose() {
	if c.runs.Add(1) == 1 {
		close(c.started)
	}
	<-c.gate
}

// TestLeaseShutdownBoundedDuringLossCleanup checks that a shutdown that starts
// while the cleanup of an earlier lease loss is still running returns at the
// component drain deadline instead of waiting for the cleanup, whichever
// goroutine runs the loss: the expiry watcher, the renewal loop on an expired
// deadline or the renewal loop on a refusal. The gate of the cleanup stays
// closed until the assertions end.
func TestLeaseShutdownBoundedDuringLossCleanup(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		setup func(l *Lease, clock *testClock, refuse *atomic.Bool) (trigger func())
	}{
		{"expiry watcher", func(l *Lease, clock *testClock, refuse *atomic.Bool) func() {
			l.renewEvery = time.Hour
			l.poll = 5 * time.Millisecond
			return func() { clock.Advance(2 * TTL) }
		}},
		{"renewal loop after expiry", func(l *Lease, clock *testClock, refuse *atomic.Bool) func() {
			l.renewEvery = 10 * time.Millisecond
			l.poll = time.Hour
			return func() { clock.Advance(2 * TTL) }
		}},
		{"renewal loop after refusal", func(l *Lease, clock *testClock, refuse *atomic.Bool) func() {
			l.renewEvery = 10 * time.Millisecond
			l.poll = time.Hour
			return func() { refuse.Store(true) }
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			database := dbtest.New(t)
			cleanup := newLossCleanup()
			clock := newTestClock()
			l := &Lease{
				DB: database, InstanceID: "a", Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
				DeadlineNow: clock.Now, OnLose: cleanup.onLose,
				componentDrainTimeout: drainTestTimeout, releaseReserve: drainTestReserve,
			}
			var acquired, refuse atomic.Bool
			l.renew = func(ctx context.Context) (bool, error) {
				if !acquired.CompareAndSwap(false, true) {
					if refuse.Load() {
						return false, nil
					}
					return false, errors.New("keep the local deadline")
				}
				return l.TryAcquire(ctx)
			}
			l.OnDrain = func() <-chan struct{} {
				t.Error("OnDrain ran although the loss cleanup already stops the components")
				return nil
			}
			trigger := tc.setup(l, clock, &refuse)
			ctx, cancel := context.WithCancel(t.Context())
			done := make(chan struct{})
			go func() { defer close(done); l.Run(ctx) }()
			t.Cleanup(func() {
				cleanup.open()
				cancel()
				select {
				case <-done:
				case <-time.After(drainTestTimeout + 5*time.Second):
					t.Error("timed out joining the Run goroutine after opening the cleanup gate")
				}
			})
			eventually(t, "initial acquisition", l.Held)
			trigger()
			awaitLeaseEvent(t, cleanup.started, "the loss cleanup to start")

			start := time.Now()
			cancel()
			awaitDrainedShutdown(t, done, "shutdown while the loss cleanup is blocked")
			if elapsed := time.Since(start); elapsed < drainTestWindow/2 {
				t.Fatalf("Run returned after %v, before the drain deadline %v could apply", elapsed, drainTestWindow)
			}
			// The deadline ended the shutdown with the cleanup still running, and
			// the release removed the row, so the successor takes over at once.
			b := &Lease{DB: database, InstanceID: "successor", Logger: l.Logger}
			if held, err := b.TryAcquire(t.Context()); err != nil || !held {
				t.Fatalf("the successor could not acquire after the bounded shutdown: held=%v err=%v", held, err)
			}
		})
	}
}

// TestLeaseShutdownKeepsSuccessorRowAfterLoss checks that a shutdown that
// follows a refused renewal, with the loss cleanup still blocked, does not
// delete the row of the instance that took the lease.
func TestLeaseShutdownKeepsSuccessorRowAfterLoss(t *testing.T) {
	t.Parallel()
	database := dbtest.New(t)
	cleanup := newLossCleanup()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	a := &Lease{DB: database, InstanceID: "a", Logger: logger, OnLose: cleanup.onLose,
		renewEvery: 20 * time.Millisecond, poll: time.Hour, componentDrainTimeout: 100 * time.Millisecond}
	// The renewals of a take and renew the row, whatever its expiry, while a
	// is still its holder. A renewal between the expiry of the row and the
	// takeover of the successor, or one that runs while the UPDATE commits,
	// extends the row again, and the successor then finds a live row. The
	// takeover below therefore runs with the renewals paused. A renewal that
	// is already in flight finishes first, because the lock waits for it.
	var renewing sync.Mutex
	a.renew = func(ctx context.Context) (bool, error) {
		renewing.Lock()
		defer renewing.Unlock()
		return a.TryAcquire(ctx)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); a.Run(ctx) }()
	t.Cleanup(func() {
		cleanup.open()
		cancel()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("timed out joining the Run goroutine")
		}
	})
	eventually(t, "initial acquisition", a.Held)
	// Expire the row so that the successor can take it, as in the drain test.
	// The row expires at -infinity for the reason given in
	// TestLeaseRunDrainDoesNotReacquireAfterLoss. Renewals resume afterwards,
	// and the first one finds the successor as the holder: the refusal.
	func() {
		renewing.Lock()
		defer renewing.Unlock()
		if _, err := database.Pool.Exec(t.Context(), "UPDATE instance_leases SET expire_time = '-infinity' WHERE lease_name = $1", Name); err != nil {
			t.Fatal(err)
		}
		b := &Lease{DB: database, InstanceID: "successor", Logger: logger}
		if held, err := b.TryAcquire(t.Context()); err != nil || !held {
			t.Fatalf("the successor could not take the expired row: held=%v err=%v", held, err)
		}
	}()
	awaitLeaseEvent(t, cleanup.started, "the loss cleanup after the refusal")
	cancel()
	awaitLeaseEvent(t, done, "bounded shutdown")
	var holder string
	if err := database.Pool.QueryRow(t.Context(), "SELECT holder FROM instance_leases WHERE lease_name = $1", Name).Scan(&holder); err != nil || holder != "successor" {
		t.Fatalf("the old holder removed the row of its successor: holder %q, error %v", holder, err)
	}
}

// TestLeaseReacquisitionWaitsForLossCleanup checks that a new ownership period
// starts no OnAcquire while the OnLose of the previous period runs, that a
// canceled caller stops waiting without starting a period, and that the
// acquisition proceeds in order once the cleanup finishes.
func TestLeaseReacquisitionWaitsForLossCleanup(t *testing.T) {
	t.Parallel()
	l, _ := newTestLease()
	cleanup := newLossCleanup()
	l.OnLose = cleanup.onLose
	var events struct {
		sync.Mutex
		order []string
	}
	record := func(event string) {
		events.Lock()
		defer events.Unlock()
		events.order = append(events.order, event)
	}
	l.OnLose = func() { record("lose-begin"); cleanup.onLose(); record("lose-end") }
	l.OnAcquire = func(context.Context) { record("acquire") }
	acquireFor(t, l, time.Now().Add(time.Hour))
	record("first-acquire-done")

	lost := make(chan struct{})
	go func() { defer close(lost); l.lose(reasonNotHolder) }()
	awaitLeaseEvent(t, cleanup.started, "the loss cleanup to start")

	// The transition lock is free while the cleanup runs, so a shutdown can
	// observe the cleanup: its completion channel closes with the cleanup.
	cleaned := l.beginDrain()
	if cleaned == nil {
		t.Fatal("beginDrain did not report the cleanup in flight")
	}
	select {
	case <-cleaned:
		t.Fatal("the cleanup channel closed before the cleanup finished")
	default:
	}

	epoch, _, _ := l.snapshot()
	canceled, cancelWaiter := context.WithCancel(t.Context())
	cancelWaiter()
	l.applyRenewal(canceled, epoch, true, "", time.Now().Add(time.Hour))
	if l.Held() {
		t.Fatal("a canceled acquisition started a period during the cleanup")
	}

	acquired := make(chan struct{})
	go func() {
		defer close(acquired)
		l.applyRenewal(t.Context(), epoch, true, "", time.Now().Add(time.Hour))
	}()
	select {
	case <-acquired:
		t.Fatal("the new period started while the previous cleanup was running")
	case <-time.After(100 * time.Millisecond):
	}
	if l.Held() {
		t.Fatal("the lease is held while the previous cleanup is running")
	}
	cleanup.open()
	awaitLeaseEvent(t, acquired, "the acquisition after the cleanup")
	awaitLeaseEvent(t, lost, "the loss transition")
	awaitLeaseEvent(t, cleaned, "the cleanup channel")
	if !l.Held() {
		t.Fatal("the acquisition after the cleanup did not give the lease")
	}
	events.Lock()
	defer events.Unlock()
	want := []string{"acquire", "first-acquire-done", "lose-begin", "lose-end", "acquire"}
	if strings.Join(events.order, ",") != strings.Join(want, ",") {
		t.Fatalf("callback order %v, want %v", events.order, want)
	}
}

// TestLeaseShutdownReleaseSharesDeadline checks that a delete that waits on a
// row lock ends at the shared shutdown deadline, after a loss cleanup used the
// share of the components, instead of starting its own release timeout.
func TestLeaseShutdownReleaseSharesDeadline(t *testing.T) {
	t.Parallel()
	const drainTimeout = 400 * time.Millisecond
	database := dbtest.New(t)
	cleanup := newLossCleanup()
	var acquired, refuse atomic.Bool
	l := &Lease{
		DB: database, InstanceID: "a", Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		OnLose: cleanup.onLose, renewEvery: 10 * time.Millisecond, poll: time.Hour,
		componentDrainTimeout: drainTimeout,
	}
	l.renew = func(ctx context.Context) (bool, error) {
		if !acquired.CompareAndSwap(false, true) {
			if refuse.Load() {
				return false, nil
			}
			return false, errors.New("keep the local deadline")
		}
		return l.TryAcquire(ctx)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); l.Run(ctx) }()
	t.Cleanup(func() {
		cleanup.open()
		cancel()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Error("timed out joining the Run goroutine after opening the cleanup gate")
		}
	})
	eventually(t, "initial acquisition", l.Held)
	refuse.Store(true)
	awaitLeaseEvent(t, cleanup.started, "the loss cleanup to start")

	tx, err := database.Pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	if _, err := tx.Exec(t.Context(), "SELECT 1 FROM instance_leases WHERE lease_name = $1 FOR UPDATE", Name); err != nil {
		t.Fatal(err)
	}

	start := time.Now()
	cancel()
	// Well above the shared deadline and well below releaseTimeout.
	select {
	case <-done:
	case <-time.After(releaseTimeout / 2):
		t.Fatalf("Run did not return %v after the shutdown started with deadline %v", time.Since(start), drainTimeout)
	}
}
