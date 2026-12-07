// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"bytes"
	"context"
	"errors"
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
	deadline := time.Now().Add(5 * time.Second)
	for {
		f.s.orderSlots.mu.Lock()
		orgs := len(f.s.orderSlots.orgs)
		f.s.orderSlots.mu.Unlock()
		acquired := f.s.DB.SessionPool().Stat().AcquiredConns()
		if len(f.s.orderSlots.sem) == 0 && len(f.s.orderSlots.callers) == 0 && orgs == 0 && acquired == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("leaked capacity: slots %d, caller slots %d, organizations %d, connections %d",
				len(f.s.orderSlots.sem), len(f.s.orderSlots.callers), orgs, acquired)
		}
		time.Sleep(10 * time.Millisecond)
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

	// More waiters than slots, all for the busy sandbox.
	const waiters = 6
	var ran, running, overlap atomic.Int32
	results := make(chan error, waiters)
	for range waiters {
		go func() {
			results <- f.s.withSandboxOrderCaller(t.Context(), "org-a-"+time.Now().String(), "sandbox-busy", func(*pgx.Conn) error {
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
	time.Sleep(300 * time.Millisecond)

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

func TestSandboxOrderCanceledWaitersReleaseEverything(t *testing.T) {
	t.Parallel()
	f := newOrderFixture(t, "4")
	unlock := holdLock(t, f.s.DB.SessionPool(), "sandbox-busy")
	ctx, cancel := context.WithCancel(t.Context())
	results := make(chan error, 3)
	for _, org := range []string{"org-a", "org-b", "org-c"} {
		go func() {
			results <- f.s.withSandboxOrderCaller(ctx, org, "sandbox-busy", func(*pgx.Conn) error {
				t.Error("callback ran while the lock was held")
				return nil
			})
		}()
	}
	time.Sleep(200 * time.Millisecond)
	cancel()
	for range 3 {
		err := expectDone(t, results, 5*time.Second, "canceled waiter")
		var lockErr *orderLockError
		if !errors.As(err, &lockErr) {
			t.Fatalf("canceled waiter = %v, want orderLockError", err)
		}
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
	var running, overlap, ran atomic.Int32
	var wg sync.WaitGroup
	for i := range 10 {
		s := f.s
		if i%2 == 1 {
			s = second
		}
		wg.Go(func() {
			err := s.withSandboxOrder(t.Context(), "sandbox-shared", func(*pgx.Conn) error {
				if running.Add(1) > 1 {
					overlap.Add(1)
				}
				time.Sleep(10 * time.Millisecond)
				ran.Add(1)
				running.Add(-1)
				return nil
			})
			if err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if overlap.Load() != 0 || ran.Load() != 10 {
		t.Errorf("overlap = %d, ran = %d, want 0 and 10", overlap.Load(), ran.Load())
	}
	f.settled(t)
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
