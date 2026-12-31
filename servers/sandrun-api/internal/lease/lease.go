// SPDX-License-Identifier: FSL-1.1-ALv2

// Package lease holds the instance lease in Postgres. Only the instance that
// holds the lease runs the dispatcher, reconcilers and daily jobs. RPCs and
// webhooks run on every instance.
// The holder renews the lease every 10 seconds; it expires 30 seconds after
// the last renewal, so a crashed holder loses it. A holder that cannot
// confirm a renewal stops owning the lease at its last confirmed local
// deadline, whether or not the renewal call has returned. A draining
// instance renews its existing lease while the registered components stop and
// then releases it, both within ComponentDrainTimeout. A loss callback does not
// hold the transition lock, so a shutdown that starts while the cleanup of a
// lost lease runs observes that cleanup with the same deadline. The owning contract
// is the Runtime and Language section of docs/servers-sandrun-api-foundation.md.
package lease

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/delinoio/mono/servers/sandrun-api/internal/db"
)

// Lease timing of the contract.
const (
	Name          = "control-plane"
	TTL           = 30 * time.Second
	RenewInterval = 10 * time.Second
	// ExpiryPollInterval bounds how long the expiry watcher sleeps; it also
	// wakes at the deadline when that is sooner.
	ExpiryPollInterval = time.Second
	// RenewalDrainGrace bounds how long a renewal call in flight can
	// continue after the context of Run ends, before Run releases the lease.
	RenewalDrainGrace = 2 * time.Second
	// ComponentDrainTimeout covers component shutdown and lease release.
	// ReleaseReserve protects the last part of the window for the release.
	ComponentDrainTimeout = 56 * time.Second
	// ReleaseReserve is the end of the shared shutdown window that Run keeps
	// for the deletion of its row. The waits for the components end this much
	// earlier, so a cleanup that uses its whole share still leaves time to
	// release the lease.
	ReleaseReserve = 500 * time.Millisecond
	// releaseTimeout bounds a Release call without an earlier deadline.
	releaseTimeout = 5 * time.Second
)

// Reasons of the lease_lost log.
const (
	reasonExpired   = "expired"
	reasonNotHolder = "not_holder"
	reasonReleased  = "released"
)

// Lease is one instance's view of the lease.
type Lease struct {
	DB         *db.DB
	InstanceID string
	Logger     *slog.Logger
	// DeadlineNow is the clock of the local ownership deadline. Tests can
	// set it independently of database time. It defaults to time.Now.
	DeadlineNow func() time.Time
	// OnAcquire runs when the instance gains the lease; OnLose runs when it
	// loses or releases it. The context of OnAcquire ends at the confirmed
	// expiry of the new ownership period: OnAcquire runs while the
	// transition lock is held, and the expiry transition (and so OnLose)
	// waits for it, so any I/O of OnAcquire must stop with its context.
	OnAcquire func(ctx context.Context)
	OnLose    func()
	// OnLoseBegin runs once per lost ownership period, right after local
	// ownership is cleared and before the synchronous lease_lost log. It is
	// for cancelation only: it must return without blocking, so a blocked
	// log sink cannot keep workers running after another instance can take
	// over the row. OnLose still runs afterwards and waits for the cleanup.
	// It does not run when the period ends while draining, because OnDrain
	// already started the cleanup.
	OnLoseBegin func()
	// OnDrain starts cleanup in place of OnLose during process shutdown.
	// It must return without blocking. Its channel closes when cleanup
	// finishes. A nil channel indicates that no cleanup is pending.
	OnDrain func() <-chan struct{}

	// Test overrides. Zero values select the production behavior.
	renew                 func(ctx context.Context) (bool, error)
	renewEvery            time.Duration
	poll                  time.Duration
	drainGrace            time.Duration
	componentDrainTimeout time.Duration
	releaseReserve        time.Duration

	// transitionMu serializes the state changes of ownership transitions
	// together with OnAcquire. It is taken before mu and never while holding
	// mu. It is not held while OnLoseBegin, the lease_lost log or OnLose run:
	// a shutdown must be able to observe a cleanup in flight with a deadline.
	// cleanup serializes OnLose with the next OnAcquire instead.
	transitionMu sync.Mutex

	mu            sync.Mutex
	held          bool
	draining      bool      // ownership remains confirmed, but work cannot start
	expireAt      time.Time // confirmed expiry of the current ownership period
	epoch         uint64    // changes at every acquisition and every loss
	acquired      chan struct{}
	changed       chan struct{} // closed and replaced when ownership or its deadline changes
	pendingExpiry chan struct{} // shared expiry request for the current period
	// cleanup is non-nil from the moment a loss clears ownership until its
	// callbacks have returned, and closes then. The next acquisition and
	// OnAcquire wait for it, so the cleanup of one period never overlaps the
	// next period. A loss during a drain leaves it nil, because OnDrain owns
	// that cleanup.
	cleanup chan struct{}
	// workerDone is the Done channel of the context of Run. It is nil until
	// Run starts.
	workerDone <-chan struct{}
}

func (l *Lease) init() {
	l.mu.Lock()
	if l.acquired == nil {
		l.acquired = make(chan struct{})
		l.changed = make(chan struct{})
	}
	l.mu.Unlock()
}

func (l *Lease) signalChangeLocked() {
	close(l.changed)
	l.changed = make(chan struct{})
}

func (l *Lease) deadlineNow() time.Time {
	if l.DeadlineNow != nil {
		return l.DeadlineNow()
	}
	return time.Now()
}

// heldLocked reports whether this instance can start work: it holds the
// lease with a current deadline and has not started to drain. l.mu must be held.
func (l *Lease) heldLocked() bool {
	return l.held && !l.draining && l.deadlineNow().Before(l.expireAt)
}

// Held reports whether this instance holds the lease and can start work.
func (l *Lease) Held() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.heldLocked()
}

// ShuttingDown reports whether the context of Run has ended. It turns true at
// once, while Held still reports true until the drain starts, which waits for
// a renewal call in flight. Work that must not start during a shutdown checks
// it, as Supervisor does before it runs a component.
func (l *Lease) ShuttingDown() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	select {
	case <-l.workerDone:
		return true
	default:
		return false
	}
}

// WhileHeld runs fn while this instance holds the lease and reports whether
// it ran. It holds the ownership lock for the whole call, and the transition
// that clears ownership takes the same lock before it runs OnLose. So fn
// either completes before the transition (and OnLose sees its effects) or
// is not run at all.
//
// fn must be short, in-memory work: it must not do database or stream I/O,
// block, or call a method of the lease (Held, WhileHeld, Wait), because the
// lock is not reentrant and the lock stalls the renewal loop.
func (l *Lease) WhileHeld(fn func()) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.heldLocked() {
		return false
	}
	fn()
	return true
}

// Wait blocks until the instance can start work with a held lease or
// ctx ends. An expired period requests loss
// asynchronously so ctx can end while a transition or OnLose is pending.
func (l *Lease) Wait(ctx context.Context) error {
	l.init()
	for {
		l.mu.Lock()
		if l.heldLocked() {
			l.mu.Unlock()
			return nil
		}
		ch := l.acquired
		switch {
		case l.draining:
			ch = l.changed
		case l.held:
			// The closed acquisition channel refers to an expired period.
			if l.pendingExpiry == nil {
				l.pendingExpiry = make(chan struct{})
				go l.expireIfDue(l.pendingExpiry)
			}
			ch = l.pendingExpiry
		}
		l.mu.Unlock()
		select {
		case <-ch:
			// Recheck ownership after acquisition or expiry.
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// TryAcquire takes or renews the lease once and reports whether this
// instance holds it. Run applies the result to local ownership state.
// Both the stored expiry and the takeover check use the same PostgreSQL
// transaction timestamp, so differences in instance wall clocks do not
// affect acquisition or renewal.
func (l *Lease) TryAcquire(ctx context.Context) (bool, error) {
	var holder string
	err := l.DB.Pool.QueryRow(ctx, `INSERT INTO instance_leases (lease_name, holder, expire_time) VALUES ($1, $2, now() + make_interval(secs => $3))
		ON CONFLICT (lease_name) DO UPDATE SET holder = EXCLUDED.holder, expire_time = EXCLUDED.expire_time
		WHERE instance_leases.holder = EXCLUDED.holder OR instance_leases.expire_time <= now()
		RETURNING holder`, Name, l.InstanceID, TTL.Seconds()).Scan(&holder)
	if err != nil {
		// No row: another instance holds a valid lease.
		if errors.Is(err, pgx.ErrNoRows) {
			return false, nil
		}
		return false, err
	}
	return holder == l.InstanceID, nil
}

// renewExisting extends only a live row that still belongs to this holder.
// An abandoned call can never recreate the row after shutdown deletes it.
func (l *Lease) renewExisting(ctx context.Context) (bool, error) {
	result, err := l.DB.Pool.Exec(ctx, `UPDATE instance_leases SET expire_time = now() + make_interval(secs => $3)
		WHERE lease_name = $1 AND holder = $2 AND expire_time > now()`, Name, l.InstanceID, TTL.Seconds())
	return result.RowsAffected() == 1, err
}

// beginLossLocked ends the current ownership period. The caller holds
// transitionMu and mu and has checked that the instance owns the lease. It
// clears the ownership, releases mu and returns the callbacks of the loss, which
// the caller runs with after, once it released transitionMu. The callbacks start
// the cancelation through OnLoseBegin, log the loss and run OnLose. done closes
// when they have returned. When a drain already started the cleanup, the
// callbacks only log the loss, without waiting for the log sink, and done is
// nil.
func (l *Lease) beginLossLocked(reason string) (after func(), done <-chan struct{}) {
	draining := l.draining
	l.held = false
	l.draining = false
	l.expireAt = time.Time{}
	l.epoch++
	l.acquired = make(chan struct{})
	l.signalChangeLocked()
	l.completeExpiryRequestLocked()
	attrs := []any{slog.String("instance_id", l.InstanceID), slog.String("reason", reason)}
	if draining {
		l.mu.Unlock()
		// The loss is part of the shutdown: its log must not hold the drain
		// loop, the expiry watcher or the release.
		return func() { l.warnDetached("lease_lost", attrs...) }, nil
	}
	cleanup := make(chan struct{})
	l.cleanup = cleanup
	l.mu.Unlock()
	return func() {
		defer func() {
			l.mu.Lock()
			l.cleanup = nil
			l.mu.Unlock()
			close(cleanup)
		}()
		// Cancel the workers before the log: the log call can block on its sink.
		if l.OnLoseBegin != nil {
			l.OnLoseBegin()
		}
		l.Logger.Warn("lease_lost", attrs...)
		if l.OnLose != nil {
			l.OnLose()
		}
	}, cleanup
}

// lose ends the ownership period when there is one and reports whether it did.
// A loss that still owes the cleanup runs its callbacks in the caller, because
// OnLose must finish before the caller goes on.
func (l *Lease) lose(reason string) bool {
	l.init()
	l.transitionMu.Lock()
	l.mu.Lock()
	if !l.held {
		l.mu.Unlock()
		l.transitionMu.Unlock()
		return false
	}
	after, _ := l.beginLossLocked(reason)
	l.transitionMu.Unlock()
	after()
	return true
}

// completeExpiryRequestLocked wakes the waiters so they can recheck ownership.
func (l *Lease) completeExpiryRequestLocked() {
	if l.pendingExpiry != nil {
		close(l.pendingExpiry)
		l.pendingExpiry = nil
	}
}

// expireIfDue ends ownership when the confirmed deadline has passed. A
// request from Wait applies only while it is pending for the same period.
func (l *Lease) expireIfDue(request <-chan struct{}) {
	if after := l.beginExpiry(request); after != nil {
		after()
	}
}

// beginExpiry is the state change of expireIfDue. It returns the callbacks of
// the loss for the caller to run, or nil when the period did not end.
func (l *Lease) beginExpiry(request <-chan struct{}) func() {
	l.init()
	l.transitionMu.Lock()
	defer l.transitionMu.Unlock()
	l.mu.Lock()
	if request != nil && request != l.pendingExpiry {
		l.mu.Unlock()
		return nil
	}
	if !l.held || l.deadlineNow().Before(l.expireAt) {
		if request != nil {
			l.completeExpiryRequestLocked()
		}
		l.mu.Unlock()
		return nil
	}
	after, _ := l.beginLossLocked(reasonExpired)
	return after
}

// applyRenewal applies the result of a renewal call that started in the
// ownership period epoch and confirmed the lease until expireAt when ok. A
// result from an earlier period (the instance lost or released the lease
// while the call was in flight) is dropped, so a late success cannot
// reactivate it, and a result that arrives after the expiry does not extend
// it. A fresh acquisition starts a new period. ctx is the context of the
// caller that confirmed the renewal. An acquisition waits for the cleanup of
// the previous period (OnLose) and for a running OnAcquire, so applyRenewal
// checks ctx again under the lock and again after the synchronous acquisition
// log: a canceled caller (Run is shutting down) starts no period and runs no
// OnAcquire, and Release then deletes the row. The context of OnAcquire derives
// from ctx.
func (l *Lease) applyRenewal(ctx context.Context, epoch uint64, ok bool, reason string, expireAt time.Time) {
	l.init()
	for {
		wait, after := l.applyRenewalOnce(ctx, epoch, ok, reason, expireAt)
		if wait != nil {
			// The previous period is still cleaning up. Wait without holding the
			// transition lock, so a shutdown is not blocked behind the cleanup.
			select {
			case <-wait:
				continue
			case <-ctx.Done():
				return
			}
		}
		if after != nil {
			after()
		}
		return
	}
}

// applyRenewalOnce is one attempt of applyRenewal under the transition lock.
// It returns the cleanup to wait for before the acquisition can proceed, or
// the callbacks of a loss for the caller to run after the lock is released.
func (l *Lease) applyRenewalOnce(ctx context.Context, epoch uint64, ok bool, reason string, expireAt time.Time) (wait <-chan struct{}, after func()) {
	l.transitionMu.Lock()
	defer l.transitionMu.Unlock()
	l.mu.Lock()
	if ctx.Err() != nil || l.epoch != epoch {
		l.mu.Unlock()
		return nil, nil
	}
	now := l.deadlineNow()
	switch {
	case l.held && ok && now.Before(l.expireAt):
		if expireAt.After(l.expireAt) {
			l.expireAt = expireAt
			l.signalChangeLocked()
		}
		l.mu.Unlock()
	case l.held && ok:
		after, _ = l.beginLossLocked(reasonExpired)
	case l.held:
		after, _ = l.beginLossLocked(reason)
	case ok && now.Before(expireAt) && l.cleanup != nil:
		// OnLose of the previous period has not returned. Its components must
		// have stopped before the next period starts them again.
		wait = l.cleanup
		l.mu.Unlock()
	case ok && now.Before(expireAt):
		l.held = true
		l.expireAt = expireAt
		l.epoch++
		close(l.acquired)
		l.signalChangeLocked()
		// OnAcquire holds transitionMu, which the expiry transition needs
		// before it can end this period. Bound it by the confirmed expiry, so
		// that its I/O cannot keep work of this ownership period running
		// past it. It also ends with the worker context, so a Run that is
		// shutting down cancels the components that OnAcquire starts.
		//
		// Use the confirmed expiry itself as the deadline when it uses the
		// real-time clock. A timeout measured from the earlier now reading
		// would end after the expiry when the goroutine is descheduled before
		// it creates the context. DeadlineNow can differ from the real-time
		// clock, so translate the remaining time when a clock is injected.
		deadline := expireAt
		if l.DeadlineNow != nil {
			deadline = time.Now().Add(expireAt.Sub(now))
		}
		acquireCtx, cancel := context.WithDeadline(ctx, deadline)
		defer cancel()
		l.mu.Unlock()
		l.logAcquired(acquireCtx)
		// A slow logger can return after the confirmed expiry. The expiry
		// transition waits for transitionMu, so this period is still marked
		// held, but it must not start work: OnAcquire would start components
		// that nothing stops until the pending expiry transition runs OnLose.
		// acquireCtx follows the real-time clock and DeadlineNow can differ
		// from it, so check both. The worker context can also end while the
		// record is written (Run is shutting down); OnAcquire must not start
		// components then either, and Release still deletes the row.
		if ctx.Err() != nil || acquireCtx.Err() != nil || !l.deadlineNow().Before(expireAt) {
			return nil, nil
		}
		if l.OnAcquire != nil {
			l.OnAcquire(acquireCtx)
		}
	default:
		l.mu.Unlock()
	}
	return wait, after
}

// logAcquired writes the lease_acquired record and waits for the write only
// until ctx ends. The caller holds transitionMu, which the shutdown needs
// before it can release the lease and the expiry transition needs before it
// can end the period.
func (l *Lease) logAcquired(ctx context.Context) {
	logger, instanceID := l.Logger, l.InstanceID
	logged := make(chan struct{})
	// Workaround for a log sink that blocks (a full stdout pipe). The
	// goroutine is abandoned when the sink never returns. It holds no lock and
	// owns no cleanup, so the only cost is the lost record. Scope: the
	// acquisition log. Remove it when the logger can no longer block its
	// caller.
	go func() {
		defer close(logged)
		logger.Info("lease_acquired", slog.String("instance_id", instanceID))
	}()
	select {
	case <-logged:
	case <-ctx.Done():
	}
}

// snapshot returns the ownership period and its expiry for the next renewal.
func (l *Lease) snapshot() (epoch uint64, expireAt time.Time, held bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.epoch, l.expireAt, l.held
}

// watch ends the ownership period at the confirmed expiry, even when the
// renewal call has not returned. Confirmed changes let it reschedule before
// the current timer fires.
func (l *Lease) watch(ctx context.Context) {
	poll := l.poll
	if poll <= 0 {
		poll = ExpiryPollInterval
	}
	timer := time.NewTimer(poll)
	defer timer.Stop()
	for {
		// Read the deadline and its signal together so a change before the
		// select also wakes the watcher.
		l.mu.Lock()
		held, expireAt, changed := l.held, l.expireAt, l.changed
		l.mu.Unlock()
		wait := poll
		if held {
			wait = min(poll, expireAt.Sub(l.deadlineNow()))
		}
		timer.Reset(wait)

		select {
		case <-ctx.Done():
			return
		case <-changed:
		case <-timer.C:
			l.expireIfDue(nil)
		}
	}
}

// renewOnceWithin takes or renews the lease once. A renewal of a held lease is
// bounded by the confirmed expiry, because a result after it is useless. A
// failed renewal keeps the lease until that expiry. callParent bounds the call.
// ctx is checked before starting the call and before applying its result.
func (l *Lease) renewOnceWithin(ctx, callParent context.Context) {
	epoch, expireAt, held := l.snapshot()
	if held && !l.deadlineNow().Before(expireAt) {
		l.expireIfDue(nil)
		epoch, expireAt, held = l.snapshot()
	}
	// The expiry of a successful call is TTL after the moment before the
	// call, which is no later than the expire_time that TryAcquire wrote.
	start := l.deadlineNow()
	timeout := TTL
	if held {
		timeout = expireAt.Sub(start)
	}
	callCtx, cancel := context.WithTimeout(callParent, timeout)
	defer cancel()
	renew := l.renew
	if renew == nil {
		renew = l.TryAcquire
	}
	l.confirmRenewal(ctx, callCtx, renew, epoch, start, false)
}

// confirmRenewal runs one renewal call and applies its result. draining
// reports a renewal of the shutdown drain, whose caller a log sink must not
// hold.
func (l *Lease) confirmRenewal(ctx, callCtx context.Context, renew func(context.Context) (bool, error), epoch uint64, start time.Time, draining bool) {
	if ctx.Err() != nil {
		return
	}
	ok, err := renew(callCtx)
	if ctx.Err() != nil {
		return
	}
	if err != nil {
		// An error does not confirm that another holder owns the lease, so
		// it changes no state: a held lease stays held until the confirmed
		// expiry, which the watcher enforces, and a later successful
		// renewal moves that expiry. Only a definitive refusal ends
		// ownership at once.
		if draining {
			l.warnDetached("lease_renew_failed", slog.Any("error", err))
		} else {
			l.Logger.Warn("lease_renew_failed", slog.Any("error", err))
		}
		return
	}
	l.applyRenewal(ctx, epoch, ok, reasonNotHolder, start.Add(TTL))
}

// Run keeps the lease while ctx is active. On shutdown it starts draining
// the components, renews only the current lease, and then releases it. The
// whole shutdown, including a wait for a loss cleanup that is already running
// and the release, ends at the component drain deadline. The waits for the
// components end ReleaseReserve before it.
func (l *Lease) Run(ctx context.Context) { l.RunAfterStartup(context.Background(), ctx) }

// RunAfterStartup is Run for a process that can still be starting: it starts
// no acquisition when startup ends before the first one. ctx does not end with
// a startup cancellation, because the lease keeps renewing while the caller
// shuts down, so Run cannot see that cancellation by itself. startup has no
// other effect: after the first call started, only ctx stops the lease.
func (l *Lease) RunAfterStartup(startup, ctx context.Context) {
	l.init()
	l.mu.Lock()
	l.workerDone = ctx.Done()
	l.mu.Unlock()
	interval := l.renewEvery
	if interval <= 0 {
		interval = RenewInterval
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	watchCtx, stopWatch := context.WithCancel(context.WithoutCancel(ctx))
	watcherDone := make(chan struct{})
	go func() { defer close(watcherDone); l.watch(watchCtx) }()
	// A renewal call in flight when ctx ends must finish before the release
	// deletes the row. pgx stops a canceled statement only with an
	// asynchronous cancel request, so the server can still run an abandoned
	// renewal after the delete. That renewal writes the row again, and the
	// next instance then waits for the TTL. So the calls use a context that
	// ends RenewalDrainGrace after ctx. A call that is still running then is
	// abandoned; the release still deletes the row, and a late write of that
	// call expires with the TTL.
	grace := l.drainGrace
	if grace <= 0 {
		grace = RenewalDrainGrace
	}
	callCtx, stopCalls := afterEnd(ctx, grace)
	defer stopCalls()
	loopDone := make(chan struct{})
	go func() {
		defer close(loopDone)
		// The check is next to the first call, so that a cancellation at any
		// earlier point of the startup prevents the acquisition.
		if startup.Err() != nil {
			return
		}
		for {
			l.renewOnceWithin(ctx, callCtx)
			select {
			case <-ctx.Done():
			case <-ticker.C:
				// Both cases can be ready. The calls outlive ctx, so start no
				// renewal after it ended.
				if ctx.Err() == nil {
					continue
				}
			}
			return
		}
	}()
	<-ctx.Done()
	// The deadline of the shutdown starts when ctx ends and covers every wait
	// after it. The watcher and the renewal loop can be inside a loss cleanup
	// (OnLose) when that happens, and they return only after it, so the joins
	// give up at the deadline instead of waiting for the cleanup.
	shutdown, cancelShutdown := context.WithTimeout(context.WithoutCancel(ctx), l.drainTimeout())
	defer cancelShutdown()
	end, _ := shutdown.Deadline()
	components, cancelComponents := context.WithDeadline(shutdown, end.Add(-l.releaseShare()))
	defer cancelComponents()
	if !l.awaitUntil(loopDone, components) {
		l.warnDetached("lease_renewal_loop_abandoned", slog.Duration("timeout", l.drainTimeout()))
	}
	l.drain(components, interval)
	l.release(shutdown)
	stopWatch()
	if !l.awaitUntil(watcherDone, shutdown) {
		l.warnDetached("lease_expiry_watcher_abandoned", slog.Duration("timeout", l.drainTimeout()))
	}
}

// releaseShare is the end of the shutdown window that the waits for the
// components leave to the delete of the row. A short test window keeps at
// least three quarters for the components.
func (l *Lease) releaseShare() time.Duration {
	if l.releaseReserve > 0 {
		return l.releaseReserve
	}
	return min(ReleaseReserve, l.drainTimeout()/4)
}

// warnDetached writes a warning of the shutdown path without waiting for the
// log sink.
//
// Workaround for a log sink that blocks (a full stdout pipe). The handler
// also holds every later record behind the blocked one, so no record that the
// shutdown writes, during the drain or after it, may hold its caller. The
// goroutine is abandoned when the sink never returns. It holds no lock of the
// lease, so the only cost is the lost record. Scope: the warnings of Run and
// Release, including the failed renewals and the lease loss of the drain.
// Remove it when the logger can no longer block its caller.
func (l *Lease) warnDetached(msg string, attrs ...any) {
	go l.Logger.Warn(msg, attrs...)
}

// awaitUntil waits until done closes or ctx ends, and reports whether done
// closed. It prefers done when both are ready.
func (l *Lease) awaitUntil(done <-chan struct{}, ctx context.Context) bool {
	select {
	case <-done:
		return true
	default:
	}
	select {
	case <-done:
		return true
	case <-ctx.Done():
		return false
	}
}

func (l *Lease) drainTimeout() time.Duration {
	if l.componentDrainTimeout > 0 {
		return l.componentDrainTimeout
	}
	return ComponentDrainTimeout
}

// beginDrain starts the cleanup of a holder that shuts down and returns the
// channel that closes when it finishes. When a loss has already started the
// cleanup, beginDrain returns that cleanup's channel without waiting for it,
// so the caller can bound the wait. It returns nil when nothing is pending.
func (l *Lease) beginDrain() <-chan struct{} {
	l.init()
	l.transitionMu.Lock()
	defer l.transitionMu.Unlock()
	l.mu.Lock()
	if l.cleanup != nil {
		cleanup := l.cleanup
		l.mu.Unlock()
		return cleanup
	}
	if l.held && !l.draining && !l.deadlineNow().Before(l.expireAt) {
		// The deadline has passed and the expiry transition has not run. End
		// the period here and track its cleanup with the drain deadline,
		// instead of letting Release run OnLose without a bound.
		after, done := l.beginLossLocked(reasonExpired)
		go after()
		return done
	}
	if l.OnDrain == nil || !l.heldLocked() {
		l.mu.Unlock()
		return nil
	}
	l.draining = true
	l.signalChangeLocked()
	l.mu.Unlock()
	return l.OnDrain()
}

// drain stops the components with the lease still renewed. ctx carries the
// shutdown deadline.
func (l *Lease) drain(ctx context.Context, interval time.Duration) {
	timeout := l.drainTimeout()
	drainCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	drained := l.beginDrain()
	if drained == nil {
		return
	}
	go func() {
		select {
		case <-drained:
			cancel()
		case <-drainCtx.Done():
		}
	}()
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-drained:
			return
		case <-drainCtx.Done():
			if errors.Is(drainCtx.Err(), context.DeadlineExceeded) {
				l.warnDetached("lease_component_drain_timed_out", slog.Duration("timeout", timeout))
			}
			return
		default:
		}
		l.renewWhileDraining(drainCtx)
		select {
		case <-drained:
			return
		case <-drainCtx.Done():
		case <-ticker.C:
		}
	}
}

func (l *Lease) renewWhileDraining(ctx context.Context) {
	epoch, expireAt, held := l.snapshot()
	start := l.deadlineNow()
	if !held || !start.Before(expireAt) {
		return
	}
	callCtx, cancel := context.WithTimeout(ctx, expireAt.Sub(start))
	defer cancel()
	l.confirmRenewal(ctx, callCtx, l.renewExisting, epoch, start, true)
}

// afterEnd returns a context that ends grace after ctx ends, or when the
// returned function is called.
func afterEnd(ctx context.Context, grace time.Duration) (context.Context, context.CancelFunc) {
	extended, cancel := context.WithCancel(context.WithoutCancel(ctx))
	go func() {
		select {
		case <-extended.Done():
			return
		case <-ctx.Done():
		}
		timer := time.NewTimer(grace)
		defer timer.Stop()
		select {
		case <-extended.Done():
		case <-timer.C:
			cancel()
		}
	}()
	return extended, cancel
}

// Release gives the lease up. It ends a local ownership period when there
// is one, runs OnLose if OnDrain did not already start cleanup, and always
// deletes the row of this instance. The row can exist without a confirmed
// ownership period: an acquisition whose call was
// canceled or failed after the database committed it never set the local
// ownership, and its row would otherwise block the replacement until the
// TTL ends. The delete is scoped to this holder, so the row of another
// instance stays. The lease_lost log of a release during a drain runs in the
// background (see beginLossLocked) and does not delay the delete or the
// shutdown that waits for the release, so a blocked log sink cannot hold
// either. The delete ends after
// releaseTimeout. A row that the delete could not remove expires with the TTL.
func (l *Lease) Release() { l.release(context.Background()) }

// release is Release with the delete also bounded by ctx, which carries the
// shutdown deadline of Run.
func (l *Lease) release(ctx context.Context) {
	l.lose(reasonReleased)
	ctx, cancel := context.WithTimeout(ctx, releaseTimeout)
	defer cancel()
	if _, err := l.DB.Pool.Exec(ctx, "DELETE FROM instance_leases WHERE lease_name = $1 AND holder = $2", Name, l.InstanceID); err != nil {
		l.warnDetached("lease_release_failed", slog.Any("error", err))
	}
}
