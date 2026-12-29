// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"context"
	"log/slog"
	"math/rand/v2"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// sandboxOrderUnlockTimeout bounds the release of a sandbox ordering lock
// after the work under it ended, also when the request context is done.
const sandboxOrderUnlockTimeout = 5 * time.Second

// sandboxOrderLockSQL tries to take the Postgres session advisory lock of one
// sandbox without waiting and reports whether it was granted. The key is a hash of the sandbox ID, so two sandboxes can share a
// key; that only serializes them, it never lets two holders of one sandbox
// run together.
const sandboxOrderLockSQL = "SELECT pg_try_advisory_lock(hashtextextended('ownsand.sandbox-order:' || $1::text, 0))"

const sandboxOrderUnlockSQL = "SELECT pg_advisory_unlock(hashtextextended('ownsand.sandbox-order:' || $1::text, 0))"

// sandboxOrderSlots bounds the sandbox ordering locks that this instance
// holds at the same time, and the attempts to take one. Each one keeps a
// session pool connection for as long as the work under it runs, which can
// include the command wait. When the session pool is also the request pool,
// the bound is half of the pool, so the work under a lock (and the agent
// results that it waits for) always finds a free connection. A separate
// session pool serves only the locks, so the bound is its size.
//
// A caller that waits for a busy sandbox holds no slot: it polls the lock
// and returns the slot and the connection between attempts. Caller requests
// hold at most one slot less than the bound when the bound is at least 2, so
// the billing enforcer always finds a slot (the reserve). One organization
// can have only half of the caller slots (at least 1) in flight on this
// instance, waiting and holding together.
type sandboxOrderSlots struct {
	once sync.Once
	// sem holds the slots that every holder uses.
	sem chan struct{}
	// callers holds the slots that caller requests can use at most.
	callers chan struct{}
	// orgLimit is the number of caller requests of one organization.
	orgLimit int

	mu   sync.Mutex
	orgs map[string]int

	// contended counts the attempts that found the lock held by another
	// holder. Tests read it to know that a request is waiting.
	contended atomic.Int64

	// callerGateDecision, when set, is told the outcome of the first attempt
	// of every caller request on the caller slots: false when the request
	// got a caller slot at once (called after it took the slot), true when
	// none was free and the request is about to wait for one. It exists for
	// tests that must tell that a caller waits at the gate, and it does not
	// change admission. Set it before the first request; it is read without
	// a lock.
	callerGateDecision func(blocked bool)

	// backoffEntered is a test seam: when set, withSandboxOrderFor calls it
	// with the attempt number after a busy attempt returned its slots and its
	// connection, right before the wait. It is nil in production, and tests
	// set it before they start requests, so it needs no synchronization. Keep
	// it as long as a test observes the capacity that a waiting caller holds.
	backoffEntered func(attempt int)
}

// sandboxOrderSlotLimit returns the bound of sandboxOrderSlots for a session
// pool of sessionMax connections. separate reports whether the session pool
// is separate from the request pool.
func sandboxOrderSlotLimit(sessionMax int32, separate bool) int {
	if separate {
		return max(1, int(sessionMax))
	}
	return max(1, int(sessionMax)/2)
}

// sandboxOrderCallerSlots returns how many slots caller requests can hold at
// once for a bound of limit slots. One slot stays for the billing enforcer
// when limit is at least 2; with a limit of 1 there is no reserve.
func sandboxOrderCallerSlots(limit int) int {
	if limit >= 2 {
		return limit - 1
	}
	return max(1, limit)
}

// sandboxOrderOrgLimit returns how many caller requests of one organization
// can be in flight for callerSlots caller slots.
func sandboxOrderOrgLimit(callerSlots int) int {
	return max(1, callerSlots/2)
}

func (b *sandboxOrderSlots) init(limit int) {
	b.once.Do(func() {
		callerSlots := sandboxOrderCallerSlots(limit)
		b.sem = make(chan struct{}, limit)
		b.callers = make(chan struct{}, callerSlots)
		b.orgLimit = sandboxOrderOrgLimit(callerSlots)
		b.orgs = make(map[string]int)
	})
}

// enter counts one caller request of the organization, or reports false
// when the organization has used its allowance on this instance.
func (b *sandboxOrderSlots) enter(orgID string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.orgs[orgID] >= b.orgLimit {
		return false
	}
	b.orgs[orgID]++
	return true
}

func (b *sandboxOrderSlots) leave(orgID string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.orgs[orgID]--; b.orgs[orgID] <= 0 {
		delete(b.orgs, orgID)
	}
}

// acquire takes a slot. A caller request (caller true) also takes one of the
// caller slots, so the enforcer keeps its reserve.
func (b *sandboxOrderSlots) acquire(ctx context.Context, caller bool) error {
	if caller {
		select {
		case b.callers <- struct{}{}:
			b.observeCallerGate(false)
		default:
			b.observeCallerGate(true)
			select {
			case b.callers <- struct{}{}:
			case <-ctx.Done():
				return ctx.Err()
			}
		}
	}
	select {
	case b.sem <- struct{}{}:
		return nil
	case <-ctx.Done():
		if caller {
			<-b.callers
		}
		return ctx.Err()
	}
}

func (b *sandboxOrderSlots) observeCallerGate(blocked bool) {
	if b.callerGateDecision != nil {
		b.callerGateDecision(blocked)
	}
}

func (b *sandboxOrderSlots) release(caller bool) {
	<-b.sem
	if caller {
		<-b.callers
	}
}

const (
	sandboxOrderPollMin    = 25 * time.Millisecond
	sandboxOrderPollMax    = 500 * time.Millisecond
	sandboxOrderPollJitter = 4 // up to 1/4 of the wait
)

// sandboxOrderPollWait returns the wait before attempt n (0 for the first
// wait): 25 ms, doubling up to 500 ms, plus up to 25% random jitter.
func sandboxOrderPollWait(n int) time.Duration {
	return sandboxOrderPollWaitWith(n, func(bound time.Duration) time.Duration { return rand.N(bound) })
}

// sandboxOrderPollWaitWith is sandboxOrderPollWait with the jitter source
// injected, so a test can supply the endpoints of the jitter range without
// randomness. draw receives the exclusive upper bound of the jitter (a
// quarter of the base wait plus one nanosecond) and returns a duration in
// [0, bound).
func sandboxOrderPollWaitWith(n int, draw func(bound time.Duration) time.Duration) time.Duration {
	d := sandboxOrderPollMax
	if n < 5 {
		d = min(sandboxOrderPollMin<<n, sandboxOrderPollMax)
	}
	return d + draw(d/sandboxOrderPollJitter+1)
}

// orderLockError reports that withSandboxOrder could not take the lock, so fn
// did not run. An error of fn passes through unchanged.
type orderLockError struct{ err error }

func (e *orderLockError) Error() string { return "lock the sandbox ordering: " + e.err.Error() }
func (e *orderLockError) Unwrap() error { return e.err }

// withSandboxOrder runs fn while this caller holds the ordering lock of the
// sandbox. The lock is a Postgres advisory lock, so it orders callers on
// every API instance that uses the database, and a crashed instance
// releases it with its connection.
//
// A caller pause and an automatic billing resume of the same sandbox must
// not interleave: the resume checks that the billing mark still authorizes
// it, sends the command and waits for the agent's result under the lock,
// and the caller pause clears the mark and reads the sandbox state under the
// same lock. A pause that starts while the billing worker waits for a
// resume result waits for the lock. The durable command ID still prevents
// caller adoption if the result is unresolved when the lock is released.
// A resume that starts after a caller pause took ownership finds no mark.
//
// The lock connection comes from the session pool, because a transaction
// pooler such as PgBouncer can move the unlock to another server session.
// The callback can use the connection that holds the lock for a short
// transaction. When the lock cannot be released, the connection is closed
// so Postgres releases the lock with the session.
func (s *Service) withSandboxOrder(ctx context.Context, sandboxID string, fn func(*pgx.Conn) error) error {
	return s.withSandboxOrderFor(ctx, "", sandboxID, fn)
}

// withSandboxOrderCaller is withSandboxOrder for a caller request of the
// organization. It counts against the organization's allowance and cannot use
// the slot that the billing enforcer reserves. A request over the allowance
// returns retryable unavailable before it waits.
func (s *Service) withSandboxOrderCaller(ctx context.Context, orgID, sandboxID string, fn func(*pgx.Conn) error) error {
	s.initOrderSlots()
	if !s.orderSlots.enter(orgID) {
		s.Logger.WarnContext(ctx, "sandbox_order_organization_limit", slog.String("organization_id", orgID), slog.String("sandbox_id", sandboxID))
		return errUnavailable("too many concurrent pause or resume requests for the organization; retry")
	}
	defer s.orderSlots.leave(orgID)
	return s.withSandboxOrderFor(ctx, orgID, sandboxID, fn)
}

func (s *Service) initOrderSlots() {
	s.orderSlots.init(sandboxOrderSlotLimit(s.DB.SessionPool().Config().MaxConns, s.DB.SeparateSession()))
}

// InitSandboxOrdering sets up the instance's ordering slots at startup and
// warns if the configured pool leaves only one caller slot.
func (s *Service) InitSandboxOrdering() {
	s.initOrderSlots()
	if callerSlots := cap(s.orderSlots.callers); callerSlots < 2 {
		s.Logger.Warn("sandbox_order_organization_isolation_unavailable",
			slog.String("detail", "The session pool has too few caller slots for isolation of pauses between organizations"),
			slog.Int("caller_slots", callerSlots),
			slog.Int("session_pool_max_conns", int(s.DB.SessionPool().Config().MaxConns)),
			slog.Bool("separate_session_pool", s.DB.SeparateSession()))
	}
}

// withSandboxOrderFor takes the lock with pg_try_advisory_lock in a loop. A
// failed attempt returns its slot and connection before the wait, so a
// request that waits for a busy sandbox holds no capacity. orgID is empty for
// the billing enforcer, which uses every slot.
func (s *Service) withSandboxOrderFor(ctx context.Context, orgID, sandboxID string, fn func(*pgx.Conn) error) error {
	s.initOrderSlots()
	caller := orgID != ""
	session := s.DB.SessionPool()
	for attempt := 0; ; attempt++ {
		conn, err := s.tryOrderLock(ctx, session, caller, sandboxID)
		if err != nil {
			return &orderLockError{err}
		}
		if conn != nil {
			return s.runOrdered(ctx, sandboxID, caller, conn, fn)
		}
		if hook := s.orderSlots.backoffEntered; hook != nil {
			hook(attempt)
		}
		timer := time.NewTimer(sandboxOrderPollWait(attempt))
		select {
		case <-timer.C:
		case <-ctx.Done():
			timer.Stop()
			return &orderLockError{ctx.Err()}
		}
	}
}

// tryOrderLock makes one attempt. It returns the connection that holds the
// lock (with the slot), or nil with the slot and connection returned when
// another holder has the lock.
func (s *Service) tryOrderLock(ctx context.Context, session *pgxpool.Pool, caller bool, sandboxID string) (*pgxpool.Conn, error) {
	if err := s.orderSlots.acquire(ctx, caller); err != nil {
		return nil, err
	}
	conn, err := session.Acquire(ctx)
	if err != nil {
		s.orderSlots.release(caller)
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		// Nothing was sent, so the session holds no lock.
		conn.Release()
		s.orderSlots.release(caller)
		return nil, err
	}
	var granted bool
	if err := conn.QueryRow(ctx, sandboxOrderLockSQL, sandboxID).Scan(&granted); err != nil {
		// The lock request may have been granted just before the failure
		// (for example a canceled context), so the session cannot go back
		// to the pool.
		s.discardOrderConn(ctx, sandboxID, conn.Hijack(), err)
		s.orderSlots.release(caller)
		return nil, err
	}
	if !granted {
		s.orderSlots.contended.Add(1)
		conn.Release()
		s.orderSlots.release(caller)
		return nil, nil
	}
	return conn, nil
}

func (s *Service) runOrdered(ctx context.Context, sandboxID string, caller bool, conn *pgxpool.Conn, fn func(*pgx.Conn) error) error {
	defer s.orderSlots.release(caller)
	defer func() {
		unlockCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), sandboxOrderUnlockTimeout)
		defer cancel()
		var released bool
		if err := conn.QueryRow(unlockCtx, sandboxOrderUnlockSQL, sandboxID).Scan(&released); err != nil || !released {
			s.discardOrderConn(ctx, sandboxID, conn.Hijack(), err)
			return
		}
		conn.Release()
	}()
	return fn(conn.Conn())
}

// discardOrderConn closes a connection that may still hold a sandbox
// ordering lock, which releases the lock.
func (s *Service) discardOrderConn(ctx context.Context, sandboxID string, conn *pgx.Conn, cause error) {
	closeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), sandboxOrderUnlockTimeout)
	defer cancel()
	s.Logger.WarnContext(ctx, "sandbox_order_lock_discarded", slog.String("sandbox_id", sandboxID), slog.Any("error", cause))
	_ = conn.Close(closeCtx)
}
