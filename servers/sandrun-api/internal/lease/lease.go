// SPDX-License-Identifier: FSL-1.1-ALv2

// Package lease holds the instance lease in Postgres. Only the instance that
// holds the lease runs the background components of sandrun-api (the
// dispatcher, the vendor watchers, the Claude Code orchestrators, the
// reconcilers and the daily jobs); RPCs and webhooks run on every instance.
// The holder renews the lease every 10 seconds; it expires 30 seconds after
// the last renewal, so a crashed holder loses it. A holder that cannot
// confirm a renewal stops owning the lease at its last confirmed local
// deadline, whether or not the renewal call has returned. A draining
// instance renews its existing lease while the registered components stop,
// up to ComponentDrainTimeout, and then releases it. The owning contract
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
	// ComponentDrainTimeout allows 55 seconds for the Claude Code
	// orchestrator and its spawn hooks, plus one second to propagate the
	// stop signal through the supervisor, within the container stop budget.
	ComponentDrainTimeout = 56 * time.Second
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

	// transitionMu serializes ownership transitions together with their
	// callbacks, so OnAcquire and OnLose of different transitions never
	// overlap or run out of order. It is taken before mu and never while
	// holding mu.
	transitionMu sync.Mutex

	mu            sync.Mutex
	held          bool
	draining      bool      // ownership remains confirmed, but work cannot start
	expireAt      time.Time // confirmed expiry of the current ownership period
	epoch         uint64    // changes at every acquisition and every loss
	acquired      chan struct{}
	changed       chan struct{} // closed and replaced when ownership or its deadline changes
	pendingExpiry chan struct{} // shared expiry request for the current period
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

// loseLocked ends the current ownership period. The caller holds
// transitionMu and mu and has checked that the instance owns the lease;
// loseLocked releases mu, starts the cancelation through OnLoseBegin, logs the
// loss and runs OnLose, unless cleanup has already started by a drain.
func (l *Lease) loseLocked(reason string) {
	draining := l.draining
	l.held = false
	l.draining = false
	l.expireAt = time.Time{}
	l.epoch++
	l.acquired = make(chan struct{})
	l.signalChangeLocked()
	l.completeExpiryRequestLocked()
	l.mu.Unlock()
	// Cancel the workers before the log: the log call can block on its sink.
	if !draining && l.OnLoseBegin != nil {
		l.OnLoseBegin()
	}
	l.Logger.Warn("lease_lost", slog.String("instance_id", l.InstanceID), slog.String("reason", reason))
	if !draining && l.OnLose != nil {
		l.OnLose()
	}
}

// lose ends the ownership period when there is one and reports whether it did.
func (l *Lease) lose(reason string) bool {
	l.init()
	l.transitionMu.Lock()
	defer l.transitionMu.Unlock()
	l.mu.Lock()
	if !l.held {
		l.mu.Unlock()
		return false
	}
	l.loseLocked(reason)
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
	l.init()
	l.transitionMu.Lock()
	defer l.transitionMu.Unlock()
	l.mu.Lock()
	if request != nil && request != l.pendingExpiry {
		l.mu.Unlock()
		return
	}
	if !l.held || l.deadlineNow().Before(l.expireAt) {
		if request != nil {
			l.completeExpiryRequestLocked()
		}
		l.mu.Unlock()
		return
	}
	l.loseLocked(reasonExpired)
}

// applyRenewal applies the result of a renewal call that started in the
// ownership period epoch and confirmed the lease until expireAt when ok. A
// result from an earlier period (the instance lost or released the lease
// while the call was in flight) is dropped, so a late success cannot
// reactivate it, and a result that arrives after the expiry does not extend
// it. A fresh acquisition starts a new period. ctx is the context of the
// caller that confirmed the renewal. The call can wait on transitionMu while
// an earlier transition runs its callback, so applyRenewal checks ctx again
// under the lock and again after the synchronous acquisition log: a canceled
// caller (Run is shutting down) starts no period and runs no OnAcquire, and
// Release then deletes the row. The context of OnAcquire derives from ctx.
func (l *Lease) applyRenewal(ctx context.Context, epoch uint64, ok bool, reason string, expireAt time.Time) {
	l.init()
	l.transitionMu.Lock()
	defer l.transitionMu.Unlock()
	l.mu.Lock()
	if ctx.Err() != nil || l.epoch != epoch {
		l.mu.Unlock()
		return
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
		l.loseLocked(reasonExpired)
	case l.held:
		l.loseLocked(reason)
	case ok && now.Before(expireAt):
		l.held = true
		l.expireAt = expireAt
		l.epoch++
		close(l.acquired)
		l.signalChangeLocked()
		// OnAcquire holds transitionMu, which the expiry transition needs
		// before it can run OnLose. Bound it by the confirmed expiry, so
		// that its I/O cannot keep work of this ownership period running
		// past it. It also ends with the worker context, so a Run that is
		// shutting down cancels the components that OnAcquire starts.
		acquireCtx, cancel := context.WithTimeout(ctx, expireAt.Sub(now))
		defer cancel()
		l.mu.Unlock()
		l.Logger.Info("lease_acquired", slog.String("instance_id", l.InstanceID))
		// A slow logger can return after the confirmed expiry. The expiry
		// transition waits for transitionMu, so this period is still marked
		// held, but it must not start work: OnAcquire would start components
		// that nothing stops until the pending expiry transition runs OnLose.
		// acquireCtx follows the real-time clock and DeadlineNow can differ
		// from it, so check both. The worker context can also end while the
		// record is written (Run is shutting down); OnAcquire must not start
		// components then either, and Release still deletes the row.
		if ctx.Err() != nil || acquireCtx.Err() != nil || !l.deadlineNow().Before(expireAt) {
			return
		}
		if l.OnAcquire != nil {
			l.OnAcquire(acquireCtx)
		}
	default:
		l.mu.Unlock()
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

// renewOnce takes or renews the lease once. A renewal of a held lease is
// bounded by the confirmed expiry, because a result after it is useless. A
// failed renewal keeps the lease until that expiry.
func (l *Lease) renewOnce(ctx context.Context) { l.renewOnceWithin(ctx, ctx) }

// renewOnceWithin is renewOnce with the call bounded by callParent instead of
// ctx. It checks ctx before starting the call and before applying its result.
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
	l.confirmRenewal(ctx, callCtx, renew, epoch, start)
}

func (l *Lease) confirmRenewal(ctx, callCtx context.Context, renew func(context.Context) (bool, error), epoch uint64, start time.Time) {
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
		l.Logger.Warn("lease_renew_failed", slog.Any("error", err))
		return
	}
	l.applyRenewal(ctx, epoch, ok, reasonNotHolder, start.Add(TTL))
}

// Run keeps the lease while ctx is active. On shutdown it starts draining
// the components, renews only the current lease, and then releases it.
func (l *Lease) Run(ctx context.Context) {
	l.init()
	interval := l.renewEvery
	if interval <= 0 {
		interval = RenewInterval
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	watchCtx, stopWatch := context.WithCancel(context.WithoutCancel(ctx))
	var watcher sync.WaitGroup
	watcher.Add(1)
	go func() { defer watcher.Done(); l.watch(watchCtx) }()
	defer func() {
		stopWatch()
		watcher.Wait()
	}()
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
		break
	}
	l.drain(ctx, interval)
	l.Release()
}

func (l *Lease) beginDrain() <-chan struct{} {
	if l.OnDrain == nil {
		return nil
	}
	l.transitionMu.Lock()
	defer l.transitionMu.Unlock()
	l.mu.Lock()
	if !l.heldLocked() {
		l.mu.Unlock()
		return nil
	}
	l.draining = true
	l.signalChangeLocked()
	l.mu.Unlock()
	return l.OnDrain()
}

func (l *Lease) drain(ctx context.Context, interval time.Duration) {
	timeout := l.componentDrainTimeout
	if timeout <= 0 {
		timeout = ComponentDrainTimeout
	}
	drainCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), timeout)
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
				l.Logger.Warn("lease_component_drain_timed_out", slog.Duration("timeout", timeout))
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
	l.confirmRenewal(ctx, callCtx, l.renewExisting, epoch, start)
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
// instance stays.
func (l *Lease) Release() {
	l.lose(reasonReleased)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := l.DB.Pool.Exec(ctx, "DELETE FROM instance_leases WHERE lease_name = $1 AND holder = $2", Name, l.InstanceID); err != nil {
		l.Logger.Warn("lease_release_failed", slog.Any("error", err))
	}
}
