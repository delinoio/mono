// SPDX-License-Identifier: FSL-1.1-ALv2

// Package lease holds the instance lease in Postgres. An instance accepts
// agent channels and runs heartbeat timers and state transitions only while
// it holds the lease. The holder renews it every 10 seconds; it expires 30
// seconds after the last renewal, so a crashed holder loses it. A holder
// that cannot confirm a renewal stops owning the lease at the expire_time of
// its last successful renewal, whether or not the renewal call has returned.
// Agent channel admission also confirms the lease in the database (see
// ConfirmHolder).
// A draining instance releases it at once. The owning contract is the
// Runtime and Language section of docs/servers-ownsand-api-foundation.md.
package lease

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/delinoio/mono/servers/ownsand-api/internal/db"
)

// Lease timing of the contract.
const (
	Name          = "control-plane"
	TTL           = 30 * time.Second
	RenewInterval = 10 * time.Second
	// ExpiryPollInterval bounds how long the expiry watcher sleeps; it also
	// wakes at the deadline when that is sooner.
	ExpiryPollInterval = time.Second
	// releaseTimeout bounds the release, including its wait for an
	// acquisition that is still settling in the database.
	releaseTimeout = 5 * time.Second
	// confirmTimeout bounds the database read of ConfirmHolder.
	confirmTimeout = 5 * time.Second
)

// Reasons of the lease_lost log.
const (
	reasonExpired   = "expired"
	reasonNotHolder = "not_holder"
	reasonReleased  = "released"
)

// RenewFunc is a single database attempt to take or renew the lease.
type RenewFunc func(context.Context) (bool, error)

// RenewHook lets tests wrap the worker's database attempt.
type RenewHook func(ctx context.Context, tryAcquire RenewFunc) (bool, error)

// Lease is one instance's view of the lease.
type Lease struct {
	DB         *db.DB
	InstanceID string
	Logger     *slog.Logger
	// DeadlineNow is the clock of the local ownership deadline; it defaults
	// to time.Now. It never reaches the database: the expire_time that an
	// instance writes and the expiry that it compares against are both
	// computed with the database clock, so every instance decides takeover
	// on one shared time reference.
	DeadlineNow func() time.Time
	// OnAcquire runs when the instance gains the lease; OnLose runs when it
	// loses or releases it. The context of OnAcquire ends at the confirmed
	// expiry of the new ownership period: OnAcquire runs while the
	// transition lock is held, and the expiry transition (and so OnLose)
	// waits for it, so any I/O of OnAcquire must stop with its context.
	// OnLose runs before the lease_lost log, so it does not wait for the log
	// output.
	OnAcquire func(ctx context.Context)
	OnLose    func()

	// Renew overrides the worker's call to TryAcquire in tests.
	Renew RenewHook
	// RenewTicks replaces the renewal ticker in tests. The first attempt
	// still runs immediately. Keep the channel open until Run returns.
	RenewTicks <-chan time.Time

	// Test intervals. Zero values select the production behavior.
	renewEvery time.Duration
	poll       time.Duration

	// transitionMu serializes ownership transitions together with their
	// callbacks, so OnAcquire and OnLose of different transitions never
	// overlap or run out of order. It is taken before mu and never while
	// holding mu.
	transitionMu sync.Mutex

	mu       sync.Mutex
	held     bool
	expireAt time.Time // confirmed expiry of the current ownership period
	epoch    uint64    // changes at every acquisition and every loss
	acquired chan struct{}
	period   *Period
	// wake tells the expiry watcher that a new acquisition set a deadline,
	// which can be sooner than the poll interval that the watcher sleeps for.
	// It has room for one signal, and a signal that nobody needs is harmless:
	// the watcher rechecks the deadline under the transition lock.
	wake chan struct{}
}

func (l *Lease) init() {
	l.mu.Lock()
	if l.acquired == nil {
		l.acquired = make(chan struct{})
	}
	if l.wake == nil {
		l.wake = make(chan struct{}, 1)
	}
	l.mu.Unlock()
}

func (l *Lease) deadlineNow() time.Time {
	if l.DeadlineNow != nil {
		return l.DeadlineNow()
	}
	return time.Now()
}

// heldLocked reports ownership: the flag is set and the confirmed expiry has
// not passed. The expiry rule applies here as well as in the watcher, so an
// instance never reports the lease after its deadline, even in the interval
// before the watcher runs the loss transition. l.mu must be held.
func (l *Lease) heldLocked() bool {
	return l.held && l.deadlineNow().Before(l.expireAt)
}

// Held reports whether this instance holds the lease.
func (l *Lease) Held() bool {
	_, held := l.Ownership()
	return held
}

// Ownership returns the current epoch and whether this instance holds the
// lease. Renewals keep the same epoch. Each acquisition starts a new epoch.
func (l *Lease) Ownership() (epoch uint64, held bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.epoch, l.heldLocked()
}

// WhileHeld runs fn while this instance holds the lease and reports whether
// it ran. It holds the ownership lock for the whole call, and the transition
// that clears ownership takes the same lock before it runs OnLose. So fn
// either completes before the transition (and OnLose sees its effects) or
// is not run at all. Agent channel admission uses it to register a channel
// in the hub and capture its ownership period as one step.
//
// fn must be short, in-memory work: it must not do database or stream I/O,
// block, or call a method of the lease (Held, WhileHeld, Wait), because the
// lock is not reentrant and the lock stalls the renewal loop.
func (l *Lease) WhileHeld(fn func(*Period)) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.heldLocked() {
		return false
	}
	fn(l.period)
	return true
}

// Period identifies one acquisition of the lease. Renewals keep the same
// period. A later acquisition, even by the same instance, creates a new one.
type Period struct {
	lease  *Lease
	ctx    context.Context
	cancel context.CancelFunc

	expiryRequested bool // guarded by lease.mu
}

// StillHeld reports whether p is still the current ownership period and its
// confirmed expiry has not passed. It does not take the ownership lock, so
// the caller must already hold it: call StillHeld only from inside the
// callback of WhileHeld (including work that the callback runs before it
// returns, such as a guard that a hub publication invokes). A callback can
// need it when it waits for another lock after WhileHeld checked the expiry:
// the ownership lock then delays the expiry transition, and the wait can
// cross the confirmed expiry before the callback acts.
func (p *Period) StillHeld() bool {
	if p == nil {
		return false
	}
	l := p.lease
	return l.period == p && l.heldLocked()
}

func (p *Period) remaining() time.Duration {
	if p == nil {
		return 0
	}
	l := p.lease
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.period != p {
		return 0
	}
	return l.expireAt.Sub(l.deadlineNow())
}

// Context bounds work by this period's confirmed deadline at the start of
// the work and cancels it when ownership ends. An ended period gives an
// already-canceled context.
func (p *Period) Context(parent context.Context) (context.Context, context.CancelFunc) {
	remaining := p.remaining()
	ctx, cancel := context.WithTimeout(parent, remaining)
	if remaining <= 0 {
		return ctx, cancel
	}
	stop := context.AfterFunc(p.ctx, cancel)
	return ctx, func() {
		stop()
		cancel()
	}
}

// ContextUntilLoss cancels work when this period ends. Renewals extend the
// period, so the context keeps the parent's deadline.
func (p *Period) ContextUntilLoss(parent context.Context) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(parent)
	stop := context.AfterFunc(p.ctx, cancel)
	if p.ctx.Err() != nil {
		cancel()
	}
	return ctx, func() {
		stop()
		cancel()
	}
}

// LockRow shares the lock on this period's lease row through the end of tx.
// Release, renewal and takeover need a conflicting row lock. The caller
// must check the returned expiry against the database clock at the write.
// A zero expiry means the caller lost its period or the shared row.
func (p *Period) LockRow(ctx context.Context, tx pgx.Tx) (time.Time, error) {
	if p.remaining() <= 0 {
		return time.Time{}, nil
	}
	var expiry time.Time
	err := tx.QueryRow(ctx, `SELECT expire_time FROM instance_leases
		WHERE lease_name = $1 AND holder = $2 FOR SHARE`, Name, p.lease.InstanceID).Scan(&expiry)
	if errors.Is(err, pgx.ErrNoRows) {
		return time.Time{}, nil
	}
	if err != nil {
		return time.Time{}, err
	}
	// The query may have waited for a concurrent lease row update or loss.
	if p.remaining() <= 0 {
		return time.Time{}, nil
	}
	return expiry, nil
}

// Wait blocks until it observes current ownership or ctx ends. A waiter
// that observes expiry requests the loss transition asynchronously and
// waits for that period to end or for ctx to end.
func (l *Lease) Wait(ctx context.Context) error {
	l.init()
	for {
		l.mu.Lock()
		if l.heldLocked() {
			l.mu.Unlock()
			return nil
		}
		var ch <-chan struct{} = l.acquired
		if period := l.period; period != nil {
			// The acquisition channel is still closed for this expired
			// period. Concurrent waiters share its expiry request.
			ch = period.ctx.Done()
			if !period.expiryRequested {
				period.expiryRequested = true
				go l.expireIfDue(period)
			}
		}
		l.mu.Unlock()
		select {
		case <-ch:
			// Acquisition or loss changed ownership. Check it again.
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// TryAcquire takes or renews the lease once and reports whether this
// instance holds it. It does not change the local ownership state; Run does.
//
// The statement uses the database clock (statement_timestamp() is the time at
// which the client sent the statement) for the written expire_time and for the
// expiry check, never an application clock. now() would be the start of the
// transaction, which is before the wait for the advisory lock: an incumbent
// that expired during that wait would still look valid, and the contender
// would write an expire_time that is shorter than the TTL after its
// acquisition. The statement runs after the lock, so both read the time at
// which the acquisition holds the lock. A wall-clock step of one instance therefore cannot let it
// take a lease that another instance renewed, or delay its takeover of an
// abandoned one, and the local ownership deadline (a monotonic reading before
// the call) stays no later than the expire_time that the database wrote.
func (l *Lease) TryAcquire(ctx context.Context) (bool, error) {
	var holder string
	err := l.DB.InTx(ctx, func(tx pgx.Tx) error {
		if err := lockLeaseName(ctx, tx); err != nil {
			return err
		}
		return tx.QueryRow(ctx, `INSERT INTO instance_leases (lease_name, holder, expire_time) VALUES ($1, $2, statement_timestamp() + make_interval(secs => $3))
		ON CONFLICT (lease_name) DO UPDATE SET holder = EXCLUDED.holder, expire_time = EXCLUDED.expire_time
		WHERE instance_leases.holder = EXCLUDED.holder OR instance_leases.expire_time <= statement_timestamp()
		RETURNING holder`, Name, l.InstanceID, TTL.Seconds()).Scan(&holder)
	})
	if err != nil {
		// No row: another instance holds a valid lease.
		if errors.Is(err, pgx.ErrNoRows) {
			return false, nil
		}
		return false, err
	}
	return holder == l.InstanceID, nil
}

// ConfirmHolder reports whether this instance holds the lease both locally
// and in the database: the lease row names it and has not expired by the
// database clock. The local deadline alone is not proof, because the
// monotonic clock does not count the time of a host suspend, so a resumed
// instance can see a valid deadline after another instance took the lease.
// It does not change the local ownership state; the renewal loop does.
func (l *Lease) ConfirmHolder(ctx context.Context) (bool, error) {
	if !l.Held() {
		return false, nil
	}
	ctx, cancel := context.WithTimeout(ctx, confirmTimeout)
	defer cancel()
	var confirmed bool
	err := l.DB.Pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM instance_leases
		WHERE lease_name = $1 AND holder = $2 AND expire_time > statement_timestamp())`, Name, l.InstanceID).Scan(&confirmed)
	if err != nil {
		return false, err
	}
	return confirmed, nil
}

// lockLeaseName takes the transaction-scoped advisory lock that orders the
// acquisition and the release of the lease row. The acquisition holds it
// until its transaction ends, so a release that runs while an acquisition is
// still settling on the server (the client may have returned after a
// cancellation or a socket deadline) waits for the acquisition to commit or
// roll back and then deletes the row it wrote. Both operations use Read
// Committed so the statement after the lock sees rows committed during the
// wait. The lock key is derived from the lease name only; the delete stays
// scoped to the holder.
func lockLeaseName(ctx context.Context, tx pgx.Tx) error {
	_, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended($1, 0))", "ownsand-api/instance_leases/"+Name)
	return err
}

// loseLocked ends the current ownership period. The caller holds
// transitionMu and mu and has checked that the instance owns the lease;
// loseLocked releases mu, runs the callback and then logs the loss.
func (l *Lease) loseLocked(reason string) {
	l.held = false
	l.period.cancel()
	l.period = nil
	l.expireAt = time.Time{}
	l.epoch++
	l.acquired = make(chan struct{})
	l.mu.Unlock()
	// OnLose closes the agent channels. It runs before the log because the
	// log call is synchronous and does not return while its output is
	// blocked, and the channels of a former holder must not stay open for
	// that time.
	if l.OnLose != nil {
		l.OnLose()
	}
	l.Logger.Warn("lease_lost", slog.String("instance_id", l.InstanceID), slog.String("reason", reason))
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

// expireIfDue ends the ownership period when the confirmed expiry has passed.
// When period is set, the request only applies to that period.
func (l *Lease) expireIfDue(period *Period) {
	l.init()
	l.transitionMu.Lock()
	defer l.transitionMu.Unlock()
	l.mu.Lock()
	if !l.held || (period != nil && l.period != period) || l.deadlineNow().Before(l.expireAt) {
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
// it. A result that arrives after ctx ended is dropped as well, whether it
// would acquire, extend or end the ownership; Run releases the lease when the
// workers stop. A fresh acquisition starts a new period. The OnAcquire callback runs
// under ctx, the run context of the lease workers, so that stopping them
// cancels an acquisition callback that is still in progress.
func (l *Lease) applyRenewal(ctx context.Context, epoch uint64, ok bool, reason string, expireAt time.Time) {
	l.init()
	l.transitionMu.Lock()
	defer l.transitionMu.Unlock()
	l.mu.Lock()
	// Recheck the worker context under both locks. Stopping the workers can
	// cancel ctx after renewOnce checked it and before this call took the
	// locks, and a result that applies then would extend or acquire the lease
	// after shutdown began. Run releases the lease after the workers stop, so
	// a discarded result does not leave a stale row.
	if ctx.Err() != nil || l.epoch != epoch {
		l.mu.Unlock()
		return
	}
	now := l.deadlineNow()
	switch {
	case l.held && ok && now.Before(l.expireAt):
		if expireAt.After(l.expireAt) {
			l.expireAt = expireAt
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
		periodCtx, cancelPeriod := context.WithCancel(context.Background())
		l.period = &Period{lease: l, ctx: periodCtx, cancel: cancelPeriod}
		close(l.acquired)
		// The watcher may be asleep for a whole poll interval, which can be
		// longer than the time left of this acquisition when its renewal took
		// most of the TTL. Wake it to plan for the deadline of this period.
		select {
		case l.wake <- struct{}{}:
		default:
		}
		// OnAcquire holds transitionMu, which the expiry transition needs
		// before it can run OnLose. Bound it by the confirmed expiry, so
		// that its I/O cannot keep the channels admitted in the remaining
		// ownership window open past it. It also ends when the lease
		// workers stop, because Run releases the lease (which needs
		// transitionMu) only after the renewal that runs it returns.
		acquireCtx, cancel := context.WithTimeout(ctx, expireAt.Sub(now))
		defer cancel()
		l.mu.Unlock()
		l.Logger.Info("lease_acquired", slog.String("instance_id", l.InstanceID))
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
// renewal call has not returned. It wakes at the deadline or after the poll
// interval, whichever is sooner, so it does not depend on the renewal loop. A
// new acquisition wakes it at once, so that it replaces a sleep that was
// planned without a deadline (the lease was not held) by the deadline of the
// new period.
func (l *Lease) watch(ctx context.Context) {
	l.init()
	l.mu.Lock()
	wake := l.wake
	l.mu.Unlock()
	poll := l.poll
	if poll <= 0 {
		poll = ExpiryPollInterval
	}
	timer := time.NewTimer(poll)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		case <-wake:
			// Stop the pending sleep so that the reset below is the only one.
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
		}
		l.expireIfDue(nil)
		wait := poll
		if _, expireAt, held := l.snapshot(); held {
			if remaining := expireAt.Sub(l.deadlineNow()); remaining < wait {
				wait = max(remaining, time.Millisecond)
			}
		}
		timer.Reset(wait)
	}
}

// renewOnce takes or renews the lease once. A renewal of a held lease is
// bounded by the confirmed expiry, because a result after it is useless. A
// failed renewal keeps the lease until that expiry.
func (l *Lease) renewOnce(ctx context.Context) {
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
	callCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	renew := l.TryAcquire
	if l.Renew != nil {
		renew = func(ctx context.Context) (bool, error) {
			return l.Renew(ctx, l.TryAcquire)
		}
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

// Run keeps the lease until ctx ends and then releases it.
func (l *Lease) Run(ctx context.Context) {
	l.init()
	ticks := l.RenewTicks
	if ticks == nil {
		interval := l.renewEvery
		if interval <= 0 {
			interval = RenewInterval
		}
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		ticks = ticker.C
	}
	var watcher sync.WaitGroup
	watcher.Add(1)
	go func() { defer watcher.Done(); l.watch(ctx) }()
	defer watcher.Wait()
	for {
		l.renewOnce(ctx)
		select {
		case <-ctx.Done():
			l.Release()
			return
		case <-ticks:
		}
	}
}

// Release gives the lease up at once, for example when the instance starts
// to drain. It ends a local ownership period when there is one (and runs
// OnLose then), and it always deletes the row of this instance. The row can
// exist without a confirmed ownership period: an acquisition whose call was
// canceled or failed after the database committed it never set the local
// ownership, and its row would otherwise block the replacement until the
// TTL ends. The delete is scoped to this holder, so the row of another
// instance stays.
func (l *Lease) Release() {
	l.lose(reasonReleased)
	ctx, cancel := context.WithTimeout(context.Background(), releaseTimeout)
	defer cancel()
	// The delete runs under the advisory lock of the acquisition, so it is
	// ordered after an acquisition that the client has abandoned but the
	// database has not yet settled; otherwise that acquisition could insert
	// the row after the delete and block the replacement until the TTL ends.
	err := l.DB.InTx(ctx, func(tx pgx.Tx) error {
		if err := lockLeaseName(ctx, tx); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, "DELETE FROM instance_leases WHERE lease_name = $1 AND holder = $2", Name, l.InstanceID)
		return err
	})
	if err != nil {
		l.Logger.Warn("lease_release_failed", slog.Any("error", err))
	}
}
