// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/delinoio/mono/servers/ownsand-api/internal/db"
	"github.com/delinoio/mono/servers/ownsand-api/internal/db/dbtest"
)

// The tests in this file run against a Postgres database
// (OWNSAND_TEST_DATABASE_URL) and use no agent: the callbacks stand for the
// work under the lock, which can wait for an unresponsive agent.

type lockLog struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *lockLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

func (l *lockLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.String()
}

// orderFixture is a Service on a fresh database whose session pool has
// poolConns connections (shared with the request pool, so the slot limit is
// half of it).
type orderFixture struct {
	url string
	s   *Service
	log *lockLog
}

func newOrderService(t *testing.T, url string, log *lockLog) *Service {
	t.Helper()
	d, err := db.Open(t.Context(), url)
	if err != nil {
		t.Fatalf("open database: %v", err)
	}
	t.Cleanup(d.Close)
	return &Service{DB: d, Logger: slog.New(slog.NewJSONHandler(io.MultiWriter(log), nil)), Now: time.Now}
}

func newOrderFixture(t *testing.T, poolConns string) *orderFixture {
	t.Helper()
	url := dbtest.NewURL(t) + "&pool_max_conns=" + poolConns
	log := &lockLog{}
	return &orderFixture{url: url, s: newOrderService(t, url, log), log: log}
}

// holdLock takes the ordering lock of the sandbox from a test connection and
// returns the function that releases it. The connection is dedicated, not one
// of the pool, and uses the settings of the session pool that the service
// takes its lock connections from, so both reach the same server and database.
//
// The connection is closed by a cleanup registered right after it connects, so
// a failed query or an assertion that ends the test before the returned
// function runs still closes it (closing releases the lock with the session).
// The returned function is that same idempotent close: tests call it where they
// release the lock, and the cleanup then does nothing. Exactly one close
// attempt is made on every path.
func holdLock(t *testing.T, pool *pgxpool.Pool, sandboxID string) (unlock func()) {
	t.Helper()
	conn, err := pgx.ConnectConfig(t.Context(), holderConnConfig(pool.Config()))
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	var once sync.Once
	unlock = func() { once.Do(func() { _ = conn.Close(context.Background()) }) }
	t.Cleanup(unlock)
	if _, err := conn.Exec(t.Context(), strings.Replace(sandboxOrderLockSQL, "pg_try_advisory_lock", "pg_advisory_lock", 1), sandboxID); err != nil {
		t.Fatalf("hold lock: %v", err)
	}
	return unlock
}

// holderConnConfig returns the connection settings of a pool for a dedicated
// connection outside it. The pool already parsed its URL, so every setting,
// including those that follow a pool_max_conns parameter, is kept; pool-only
// parameters are not part of the connection settings.
func holderConnConfig(cfg *pgxpool.Config) *pgx.ConnConfig {
	return cfg.ConnConfig.Copy()
}

// settled fails the test unless every slot returned, no organization count
// is left and no lock connection was discarded.
func (f *orderFixture) settled(t *testing.T) {
	t.Helper()
	f.checkCapacity(t)
	if strings.Contains(f.log.String(), "sandbox_order_lock_discarded") {
		t.Errorf("a lock connection was discarded: %s", f.log.String())
	}
}

// checkCapacity is settled without the log check. A cancellation that lands
// while a lock attempt is on the wire legitimately discards the connection,
// because Postgres can have granted the lock before the cancel.
func (f *orderFixture) checkCapacity(t *testing.T) {
	t.Helper()
	checkServicesCapacity(t, f.s)
}

// capacitySnapshot is the capacity that one service holds at one moment.
type capacitySnapshot struct {
	slots, callers, orgs, conns int
}

func snapshotCapacity(s *Service) capacitySnapshot {
	s.orderSlots.mu.Lock()
	orgs := len(s.orderSlots.orgs)
	s.orderSlots.mu.Unlock()
	return capacitySnapshot{
		slots:   len(s.orderSlots.sem),
		callers: len(s.orderSlots.callers),
		orgs:    orgs,
		conns:   int(s.DB.SessionPool().Stat().AcquiredConns()),
	}
}

func (c capacitySnapshot) String() string {
	return fmt.Sprintf("slots %d, caller slots %d, organizations %d, connections %d", c.slots, c.callers, c.orgs, c.conns)
}

// leaks reports whether any slot, organization count or connection is still
// occupied.
func (c capacitySnapshot) leaks() bool {
	return c.slots != 0 || c.callers != 0 || c.orgs != 0 || c.conns != 0
}

// retainedWhileWaiting lists the resources that a caller must not hold while
// it waits for a busy sandbox: a shared slot, a caller slot and a pooled
// connection. The organization count is not one of them, because it covers the
// whole request.
func (c capacitySnapshot) retainedWhileWaiting() []string {
	var held []string
	if c.slots != 0 {
		held = append(held, fmt.Sprintf("%d shared ordering slots", c.slots))
	}
	if c.callers != 0 {
		held = append(held, fmt.Sprintf("%d caller slots", c.callers))
	}
	if c.conns != 0 {
		held = append(held, fmt.Sprintf("%d pooled connections", c.conns))
	}
	return held
}

// awaitCapacity polls the snapshots of services until none of them leaks, and
// returns the error that names the first service that still leaks at the end of
// the window. Every service is checked: one service that is settled does not
// stand for another, because each has its own slots and its own pool.
func awaitCapacity(read []func() capacitySnapshot, within time.Duration) error {
	deadline := time.Now().Add(within)
	for i, snapshot := range read {
		for {
			got := snapshot()
			if !got.leaks() {
				break
			}
			if time.Now().After(deadline) {
				return fmt.Errorf("leaked capacity on service %d: %s", i+1, got)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	return nil
}

// checkServicesCapacity fails the test unless every service returned all of
// its capacity within five seconds.
func checkServicesCapacity(t *testing.T, services ...*Service) {
	t.Helper()
	read := make([]func() capacitySnapshot, len(services))
	for i, s := range services {
		read[i] = func() capacitySnapshot { return snapshotCapacity(s) }
	}
	if err := awaitCapacity(read, 5*time.Second); err != nil {
		t.Fatal(err)
	}
}

// waitContention waits until the service counted a lock attempt that found
// the lock held, beyond before, so a request is known to wait. early reports
// a failure that ends the wait at once (for example a result that arrived
// although the lock is held); it can be nil. The wait is bounded by the
// fixture budget.
func waitContention(t *testing.T, s *Service, before int64, what string, early func() error) {
	t.Helper()
	deadline := time.Now().Add(orderFixtureBudget)
	for s.OrderLockContentionForTest() <= before {
		if early != nil {
			if err := early(); err != nil {
				t.Fatalf("%s: %v", what, err)
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s did not meet the held lock within %s", what, orderFixtureBudget)
		}
		time.Sleep(5 * time.Millisecond)
	}
	if early != nil {
		if err := early(); err != nil {
			t.Fatalf("%s: %v", what, err)
		}
	}
}

func expectDone(t *testing.T, ch <-chan error, within time.Duration, what string) error {
	t.Helper()
	select {
	case err := <-ch:
		return err
	case <-time.After(within):
		t.Fatalf("%s did not finish within %s", what, within)
		return nil
	}
}

// orderFixtureBudget bounds every wait of the tests that hold callbacks open:
// the wait for a callback to start and the time a callback blocks. It also
// bounds the context of their requests, so a failed assertion cannot hang the
// test or the pool teardown behind it.
const orderFixtureBudget = 10 * time.Second

// callbackGate blocks the callbacks of a test until release. release is
// idempotent and registered as a cleanup, so a fatal assertion before the
// normal release still unblocks every started callback. The cleanup runs
// before the database pool closes, because newOrderFixture registers that
// close first and cleanups run in reverse order; Close waits for checked-out
// connections, which the blocked callbacks would otherwise keep forever.
type callbackGate struct {
	entered chan struct{}
	done    chan struct{}
	once    sync.Once
}

// newCallbackGate must be called after newOrderFixture. enteredCap is the
// number of callback starts that can be buffered.
func newCallbackGate(t *testing.T, enteredCap int) *callbackGate {
	t.Helper()
	g := &callbackGate{entered: make(chan struct{}, enteredCap), done: make(chan struct{})}
	t.Cleanup(g.release)
	return g
}

func (g *callbackGate) release() { g.once.Do(func() { close(g.done) }) }

// block is the callback that reports its start and then waits for release or
// the fixture budget.
func (g *callbackGate) block(*pgx.Conn) error {
	g.entered <- struct{}{}
	select {
	case <-g.done:
		return nil
	case <-time.After(orderFixtureBudget):
		return errors.New("callback was not released within the fixture budget")
	}
}

// waitEntered fails the test unless a callback starts within the fixture
// budget; what names the callback that was expected.
func (g *callbackGate) waitEntered(t *testing.T, what string) {
	t.Helper()
	select {
	case <-g.entered:
	case <-time.After(orderFixtureBudget):
		t.Fatalf("callback of %s did not start within %s", what, orderFixtureBudget)
	}
}

// requestContext is the context of the requests of a test that holds
// callbacks open: it ends with the fixture budget or with the test.
func requestContext(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), orderFixtureBudget)
	t.Cleanup(cancel)
	return ctx
}

func TestSandboxOrderWaitersHoldNoCapacity(t *testing.T) {
	t.Parallel()
	f := newOrderFixture(t, "4") // slot limit 2
	unlock := holdLock(t, f.s.DB.SessionPool(), "sandbox-busy")

	// More waiters than slots, all for the busy sandbox. Each has its own
	// organization, so the organization allowance does not refuse any of them.
	const waiters = 6
	var ran, running, overlap atomic.Int32
	results := make(chan error, waiters)
	contendedBefore := f.s.OrderLockContentionForTest()
	for i := range waiters {
		// Each waiter has its own organization: the organization bound is 1, so
		// waiters of one organization would be refused. The loop index keeps the
		// IDs distinct; a clock reading can repeat.
		orgID := "org-waiter-" + strconv.Itoa(i)
		go func() {
			results <- f.s.withSandboxOrderCaller(t.Context(), orgID, "sandbox-busy", func(*pgx.Conn) error {
				if running.Add(1) > 1 {
					overlap.Add(1)
				}
				ran.Add(1)
				time.Sleep(5 * time.Millisecond)
				running.Add(-1)
				return nil
			})
		}()
	}
	// Observe that a waiter met the held lock before the probe starts, and that
	// no waiter returned: the lock is held, so none can have a result.
	waitContention(t, f.s, contendedBefore, "a waiter", func() error {
		if len(results) > 0 {
			return fmt.Errorf("a waiter returned while the lock was held: %v", <-results)
		}
		return nil
	})

	// A request for another sandbox finds a slot and a connection although
	// the waiters outnumber the slots.
	other := make(chan error, 1)
	go func() {
		other <- f.s.withSandboxOrder(t.Context(), "sandbox-free", func(*pgx.Conn) error { return nil })
	}()
	if err := expectDone(t, other, 3*time.Second, "request for a free sandbox"); err != nil {
		t.Fatalf("free sandbox: %v", err)
	}
	if got := ran.Load(); got != 0 {
		t.Fatalf("callbacks ran %d times while the lock was held", got)
	}

	unlock()
	for range waiters {
		if err := expectDone(t, results, 10*time.Second, "waiter"); err != nil {
			t.Fatalf("waiter: %v", err)
		}
	}
	if got, want := ran.Load(), int32(waiters); got != want {
		t.Errorf("callbacks ran %d times, want %d", got, want)
	}
	if overlap.Load() != 0 {
		t.Error("callbacks for one sandbox overlapped")
	}
	f.settled(t)
}

func TestSandboxOrderOrganizationBound(t *testing.T) {
	t.Parallel()
	f := newOrderFixture(t, "8") // slot limit 4, caller slots 3, organization bound 1
	gate := newCallbackGate(t, 4)
	ctx := requestContext(t)
	first := make(chan error, 1)
	go func() { first <- f.s.withSandboxOrderCaller(ctx, "org-a", "sandbox-1", gate.block) }()
	gate.waitEntered(t, "the first request of org-a")

	// The probe runs synchronously, so its callback does not block: if the
	// request is admitted after all, it returns at once and the assertion
	// below reports the missing rejection instead of hanging the test.
	start := time.Now()
	err := f.s.withSandboxOrderCaller(ctx, "org-a", "sandbox-2", func(*pgx.Conn) error { return nil })
	if connect.CodeOf(err) != connect.CodeUnavailable || !strings.Contains(err.Error(), "too many concurrent pause or resume requests for the organization; retry") {
		t.Fatalf("second request of the organization = %v, want unavailable", err)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Errorf("the refusal took %s, want it immediate", elapsed)
	}

	// Another organization is not affected.
	other := make(chan error, 1)
	go func() { other <- f.s.withSandboxOrderCaller(ctx, "org-b", "sandbox-3", gate.block) }()
	gate.waitEntered(t, "the request of org-b")
	gate.release()
	if err := expectDone(t, first, 5*time.Second, "first request"); err != nil {
		t.Fatal(err)
	}
	if err := expectDone(t, other, 5*time.Second, "other organization"); err != nil {
		t.Fatal(err)
	}
	// The allowance is available again.
	if err := f.s.withSandboxOrderCaller(ctx, "org-a", "sandbox-2", func(*pgx.Conn) error { return nil }); err != nil {
		t.Fatalf("request after release: %v", err)
	}
	f.settled(t)
}

func TestSandboxOrderEnforcerReserve(t *testing.T) {
	t.Parallel()
	f := newOrderFixture(t, "8") // slot limit 4, caller slots 3
	gate := newCallbackGate(t, 8)
	ctx := requestContext(t)
	// The fixture observes the first decision of every caller on the caller
	// slots, so it does not infer the wait of the fourth caller from a sleep.
	decisions := make(chan bool, 8)
	f.s.orderSlots.callerGateDecision = func(blocked bool) { decisions <- blocked }
	results := make(chan error, 4)
	startCaller := func(org string) {
		go func() { results <- f.s.withSandboxOrderCaller(ctx, org, "sandbox-"+org, gate.block) }()
	}

	// Three callers of distinct organizations take the caller slots and hold
	// them. Their decisions precede their callbacks.
	for _, org := range []string{"org-a", "org-b", "org-c"} {
		startCaller(org)
	}
	for i := range 3 {
		gate.waitEntered(t, "caller "+strconv.Itoa(i+1)+" of 3")
	}
	for i := range 3 {
		select {
		case blocked := <-decisions:
			if blocked {
				t.Fatalf("caller %d of 3 had to wait for a caller slot, want a free slot", i+1)
			}
		default:
			t.Fatalf("no caller slot decision of caller %d of 3 was observed", i+1)
		}
	}

	// The fourth caller is the only one left to decide. It must find no
	// caller slot, which the observation shows before it waits.
	startCaller("org-d")
	select {
	case blocked := <-decisions:
		if !blocked {
			t.Fatal("a fourth caller took a caller slot that the enforcer reserves")
		}
	case <-gate.entered:
		t.Fatal("a fourth caller took a slot that the enforcer reserves")
	case <-time.After(orderFixtureBudget):
		t.Fatalf("the fourth caller did not reach the caller slot gate within %s", orderFixtureBudget)
	}

	// The enforcer completes while the three callers stay held.
	enforcer := make(chan error, 1)
	go func() {
		enforcer <- f.s.withSandboxOrder(ctx, "sandbox-suspended", func(*pgx.Conn) error { return nil })
	}()
	if err := expectDone(t, enforcer, 5*time.Second, "enforcer request"); err != nil {
		t.Fatalf("enforcer: %v", err)
	}
	select {
	case <-gate.entered:
		t.Fatal("the fourth caller ran while the three callers were held")
	default:
	}
	select {
	case err := <-results:
		t.Fatalf("a caller returned while the three callers were held: %v", err)
	default:
	}

	// After the release the fourth caller gets a slot and every caller ends.
	gate.release()
	for range 4 {
		if err := expectDone(t, results, 10*time.Second, "caller"); err != nil {
			t.Fatal(err)
		}
	}
	f.settled(t)
}

// TestSandboxOrderBusyCallerReleasesCapacityBeforeBackoff observes one caller
// at the moment it enters the wait after a busy attempt. No other request uses
// the service, so the capacity that the caller holds at that moment is the only
// one that the snapshot can show.
func TestSandboxOrderBusyCallerReleasesCapacityBeforeBackoff(t *testing.T) {
	t.Parallel()
	f := newOrderFixture(t, "4") // slot limit 2, caller slots 1
	unlock := holdLock(t, f.s.DB.SessionPool(), "sandbox-busy")
	type backoffState struct {
		attempt   int
		contended int64
		capacity  capacitySnapshot
	}
	states := make(chan backoffState, 1)
	f.s.orderSlots.backoffEntered = func(attempt int) {
		state := backoffState{attempt, f.s.OrderLockContentionForTest(), snapshotCapacity(f.s)}
		select {
		case states <- state:
		default: // only the first backoff is observed
		}
	}
	result := make(chan error, 1)
	contendedBefore := f.s.OrderLockContentionForTest()
	go func() {
		result <- f.s.withSandboxOrderCaller(requestContext(t), "org-a", "sandbox-busy", func(*pgx.Conn) error { return nil })
	}()
	var state backoffState
	select {
	case state = <-states:
	case err := <-result:
		t.Fatalf("the caller returned before it waited for the held lock: %v", err)
	case <-time.After(orderFixtureBudget):
		t.Fatalf("the caller did not enter the wait within %s", orderFixtureBudget)
	}
	if state.attempt != 0 || state.contended != contendedBefore+1 {
		t.Fatalf("first wait follows attempt %d with %d busy attempts, want attempt 0 and %d", state.attempt, state.contended-contendedBefore, 1)
	}
	if held := state.capacity.retainedWhileWaiting(); len(held) != 0 {
		t.Errorf("the caller holds %s while it waits for the busy sandbox", strings.Join(held, ", "))
	}
	if state.capacity.orgs != 1 {
		t.Errorf("organizations in flight during the wait = %d, want 1", state.capacity.orgs)
	}

	unlock()
	if err := expectDone(t, result, 10*time.Second, "the caller"); err != nil {
		t.Fatalf("caller: %v", err)
	}
	f.settled(t)
}

func TestCapacitySnapshotNamesEveryRetainedWaitResource(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		state capacitySnapshot
		want  string
	}{
		{"shared slot", capacitySnapshot{slots: 1}, "shared ordering slots"},
		{"caller slot", capacitySnapshot{callers: 1}, "caller slots"},
		{"connection", capacitySnapshot{conns: 1}, "pooled connections"},
	} {
		held := tc.state.retainedWhileWaiting()
		if len(held) != 1 || !strings.Contains(held[0], tc.want) {
			t.Errorf("%s retained: got %v, want one entry about %q", tc.name, held, tc.want)
		}
	}
	// The organization count covers the whole request, so it is allowed.
	if held := (capacitySnapshot{orgs: 1}).retainedWhileWaiting(); len(held) != 0 {
		t.Errorf("the organization count is not a wait resource: %v", held)
	}
	if held := (capacitySnapshot{}).retainedWhileWaiting(); len(held) != 0 {
		t.Errorf("a settled snapshot retains %v", held)
	}
}

func TestHoldLockClosesHolderWithoutUnlock(t *testing.T) {
	t.Parallel()
	f := newOrderFixture(t, "4")
	var unlock func()
	// The subtest ends without calling unlock, as a failed assertion would.
	t.Run("holder", func(t *testing.T) {
		unlock = holdLock(t, f.s.DB.SessionPool(), "sandbox-held")
	})
	// The cleanup of the subtest closed the holder, so the lock becomes free
	// once the server ended that session, which takes a short time after the
	// close. The probe takes the lock on one pooled connection and returns it.
	conn, err := f.s.DB.SessionPool().Acquire(t.Context())
	if err != nil {
		t.Fatalf("acquire: %v", err)
	}
	defer conn.Release()
	deadline := time.Now().Add(5 * time.Second)
	for {
		var granted bool
		if err := conn.QueryRow(t.Context(), sandboxOrderLockSQL, "sandbox-held").Scan(&granted); err != nil {
			t.Fatalf("try lock: %v", err)
		}
		if granted {
			var released bool
			if err := conn.QueryRow(t.Context(), sandboxOrderUnlockSQL, "sandbox-held").Scan(&released); err != nil || !released {
				t.Fatalf("unlock the probe: %v (released %v)", err, released)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the holder connection still holds the lock after its test ended")
		}
		time.Sleep(10 * time.Millisecond)
	}
	unlock() // a second close attempt is harmless
	unlock()
}

func TestSandboxOrderCanceledWaiterReleasesEverything(t *testing.T) {
	t.Parallel()
	f := newOrderFixture(t, "4")
	unlock := holdLock(t, f.s.DB.SessionPool(), "sandbox-busy")
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	// One identified waiter: the contention counter of the service then proves
	// that this waiter met the lock, which it could not for several waiters.
	result := make(chan error, 1)
	contendedBefore := f.s.OrderLockContentionForTest()
	go func() {
		result <- f.s.withSandboxOrderCaller(ctx, "org-a", "sandbox-busy", func(*pgx.Conn) error {
			t.Error("callback ran while the lock was held")
			return nil
		})
	}()
	waitContention(t, f.s, contendedBefore, "the waiter", func() error {
		if len(result) > 0 {
			return fmt.Errorf("the waiter returned before it was canceled: %v", <-result)
		}
		return nil
	})
	cancel()
	err := expectDone(t, result, 5*time.Second, "canceled waiter")
	var lockErr *orderLockError
	if !errors.As(err, &lockErr) {
		t.Fatalf("canceled waiter = %v, want orderLockError", err)
	}
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled waiter = %v, want the cancellation as its cause", err)
	}
	unlock()
	f.checkCapacity(t)
	discarded := strings.Count(f.log.String(), "sandbox_order_lock_discarded")
	if err := f.s.withSandboxOrderCaller(t.Context(), "org-a", "sandbox-busy", func(*pgx.Conn) error { return nil }); err != nil {
		t.Fatalf("request after cancel: %v", err)
	}
	f.checkCapacity(t)
	if got := strings.Count(f.log.String(), "sandbox_order_lock_discarded"); got != discarded {
		t.Errorf("the request after the cancel discarded a connection: %s", f.log.String())
	}
}

func TestSandboxOrderTwoServicesNeverOverlap(t *testing.T) {
	t.Parallel()
	f := newOrderFixture(t, "8")
	second := newOrderService(t, f.url, f.log)
	// The gate is created after both services, so its release cleanup runs
	// before their pools close.
	gate := newCallbackGate(t, 1)
	ctx := requestContext(t)
	var running, overlap, ran atomic.Int32
	enter := func() {
		if running.Add(1) > 1 {
			overlap.Add(1)
		}
	}
	leave := func() {
		ran.Add(1)
		running.Add(-1)
	}

	// The first service holds the lock of the sandbox in its callback.
	firstResult := make(chan error, 1)
	go func() {
		firstResult <- f.s.withSandboxOrder(ctx, "sandbox-shared", func(conn *pgx.Conn) error {
			enter()
			defer leave()
			return gate.block(conn)
		})
	}()
	gate.waitEntered(t, "the first service")

	// The second service is the only contender. It must meet the lock that the
	// first service holds, and its callback must not start before the release;
	// two service-local locks would let it start at once.
	secondEntered := make(chan struct{}, 1)
	secondResult := make(chan error, 1)
	contendedBefore := second.OrderLockContentionForTest()
	go func() {
		secondResult <- second.withSandboxOrder(ctx, "sandbox-shared", func(*pgx.Conn) error {
			secondEntered <- struct{}{}
			enter()
			defer leave()
			return nil
		})
	}()
	waitContention(t, second, contendedBefore, "the second service", func() error {
		if len(secondEntered) > 0 || len(secondResult) > 0 {
			return errors.New("its callback started while the first service held the lock")
		}
		return nil
	})

	gate.release()
	if err := expectDone(t, firstResult, 5*time.Second, "first service"); err != nil {
		t.Fatalf("first service: %v", err)
	}
	if err := expectDone(t, secondResult, 5*time.Second, "second service"); err != nil {
		t.Fatalf("second service: %v", err)
	}
	if overlap.Load() != 0 || ran.Load() != 2 {
		t.Errorf("overlap = %d, ran = %d, want 0 and 2", overlap.Load(), ran.Load())
	}
	// Each service owns its slots and its pool, so each one is checked.
	checkServicesCapacity(t, f.s, second)
	if strings.Contains(f.log.String(), "sandbox_order_lock_discarded") {
		t.Errorf("a lock connection was discarded: %s", f.log.String())
	}
}

func TestSandboxOrderCapacityCheckCoversEveryResource(t *testing.T) {
	t.Parallel()
	settled := func() capacitySnapshot { return capacitySnapshot{} }
	for _, tc := range []struct {
		name  string
		state capacitySnapshot
	}{
		{"slot", capacitySnapshot{slots: 1}},
		{"caller slot", capacitySnapshot{callers: 1}},
		{"organization", capacitySnapshot{orgs: 1}},
		{"connection", capacitySnapshot{conns: 1}},
	} {
		leaking := func() capacitySnapshot { return tc.state }
		if err := awaitCapacity([]func() capacitySnapshot{settled, settled}, time.Second); err != nil {
			t.Fatalf("settled services failed the check: %v", err)
		}
		if err := awaitCapacity([]func() capacitySnapshot{leaking, settled}, 20*time.Millisecond); err == nil || !strings.Contains(err.Error(), "service 1") {
			t.Errorf("%s left on the first service: got %v, want a failure for service 1", tc.name, err)
		}
		if err := awaitCapacity([]func() capacitySnapshot{settled, leaking}, 20*time.Millisecond); err == nil || !strings.Contains(err.Error(), "service 2") {
			t.Errorf("%s left on the second service: got %v, want a failure for service 2", tc.name, err)
		}
	}
}

func TestSandboxOrderCapacityArithmetic(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ limit, callers, org int }{
		{1, 1, 1}, {2, 1, 1}, {3, 2, 1}, {4, 3, 1}, {5, 4, 2}, {16, 15, 7},
	} {
		callers := sandboxOrderCallerSlots(tc.limit)
		if callers != tc.callers || sandboxOrderOrgLimit(callers) != tc.org {
			t.Errorf("limit %d: caller slots %d, organization bound %d, want %d and %d",
				tc.limit, callers, sandboxOrderOrgLimit(callers), tc.callers, tc.org)
		}
	}
}

func TestSandboxOrderPollWait(t *testing.T) {
	t.Parallel()
	// The contract durations are literals on purpose, so a change of the
	// production constants fails this test. The base wait starts at 25 ms,
	// doubles per attempt and stops at 500 ms; the jitter adds up to a
	// quarter of the base.
	for _, tc := range []struct {
		attempt int
		base    time.Duration
	}{
		{0, 25 * time.Millisecond},
		{1, 50 * time.Millisecond},
		{2, 100 * time.Millisecond},
		{3, 200 * time.Millisecond},
		{4, 400 * time.Millisecond},
		{5, 500 * time.Millisecond},
		{11, 500 * time.Millisecond},
	} {
		wantBound := tc.base/4 + time.Nanosecond
		var gotBound time.Duration
		draws := 0
		for _, tcDraw := range []struct {
			name string
			draw func(bound time.Duration) time.Duration
			want time.Duration
		}{
			{"zero draw", func(time.Duration) time.Duration { return 0 }, tc.base},
			{"maximum draw", func(bound time.Duration) time.Duration { return bound - 1 }, tc.base + tc.base/4},
		} {
			got := sandboxOrderPollWaitWith(tc.attempt, func(bound time.Duration) time.Duration {
				draws++
				gotBound = bound
				return tcDraw.draw(bound)
			})
			if got != tcDraw.want {
				t.Errorf("attempt %d, %s: wait = %s, want %s", tc.attempt, tcDraw.name, got, tcDraw.want)
			}
			if gotBound != wantBound {
				t.Errorf("attempt %d, %s: jitter bound = %s, want %s", tc.attempt, tcDraw.name, gotBound, wantBound)
			}
		}
		if draws != 2 {
			t.Errorf("attempt %d: the jitter was drawn %d times for 2 waits, want once per wait", tc.attempt, draws)
		}
	}
}

func TestSandboxOrderPollWaitUsesRandomJitter(t *testing.T) {
	t.Parallel()
	// The live helper stays within the jitter range of the contract.
	for _, base := range []time.Duration{25 * time.Millisecond, 500 * time.Millisecond} {
		attempt := 0
		if base == 500*time.Millisecond {
			attempt = 5
		}
		for range 50 {
			if got := sandboxOrderPollWait(attempt); got < base || got > base+base/4 {
				t.Fatalf("attempt %d: wait = %s, want %s to %s", attempt, got, base, base+base/4)
			}
		}
	}
}

func TestHolderConnConfigKeepsSettingsAfterPoolMaxConns(t *testing.T) {
	t.Parallel()
	// The settings that follow pool_max_conns must reach the holder: the
	// socket host, the generated database and the runtime parameters.
	const url = "postgres://tester@/earlier?pool_max_conns=4&host=/tmp/ownsand-sock&dbname=generated&application_name=ownsand-order-test"
	poolCfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		t.Fatalf("parse pool url: %v", err)
	}
	got := holderConnConfig(poolCfg)
	if got.Host != "/tmp/ownsand-sock" {
		t.Errorf("host = %q, want /tmp/ownsand-sock", got.Host)
	}
	if got.Database != "generated" {
		t.Errorf("database = %q, want generated", got.Database)
	}
	if got.RuntimeParams["application_name"] != "ownsand-order-test" {
		t.Errorf("application_name = %q, want ownsand-order-test", got.RuntimeParams["application_name"])
	}
	if _, ok := got.RuntimeParams["pool_max_conns"]; ok {
		t.Error("pool_max_conns is a pool parameter, not a runtime parameter")
	}
	if got == poolCfg.ConnConfig {
		t.Error("holder shares the pool's connection config")
	}
}
