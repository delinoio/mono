// SPDX-License-Identifier: FSL-1.1-ALv2

package dbtestslot

import (
	"context"
	"errors"
	"math/rand/v2"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/delinoio/mono/servers/internal/dbtesturl"
)

func TestSlots(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ maxConnections, want int }{
		{0, 1},
		{9, 1},
		{27, 1},
		{36, 2},
		{100, 10},
		{400, 47},
	} {
		if got := Slots(tc.maxConnections); got != tc.want {
			t.Errorf("Slots(%d) = %d, want %d", tc.maxConnections, got, tc.want)
		}
	}
}

// fakeLocker counts the slots that are taken and not yet released.
type fakeLocker struct {
	locks, held atomic.Int32
	err         error
}

func (f *fakeLocker) lock(context.Context) (func(), error) {
	f.locks.Add(1)
	if f.err != nil {
		return nil, f.err
	}
	f.held.Add(1)
	return func() { f.held.Add(-1) }, nil
}

func TestSubtestsShareTheSlotOfTheirTopLevelTest(t *testing.T) {
	t.Parallel()
	var l Limiter
	f := &fakeLocker{}
	t.Run("root", func(t *testing.T) {
		l.Acquire(t, "server", f.lock)
		// A second database of the same test shares the slot.
		l.Acquire(t, "server", f.lock)
		// Cleanups run in reverse order: this one runs after the parallel
		// subtests ended and before the releases of the Acquire calls above.
		t.Cleanup(func() {
			if got := f.held.Load(); got != 1 {
				t.Errorf("held slots after the subtests = %d, want 1", got)
			}
		})
		for _, name := range []string{"a", "b"} {
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				l.Acquire(t, "server", f.lock)
			})
		}
	})
	if got := f.locks.Load(); got != 1 {
		t.Fatalf("slot locks = %d, want 1", got)
	}
	if got := f.held.Load(); got != 0 {
		t.Fatalf("held slots after the test = %d, want 0", got)
	}
}

// barrierTimeout bounds the wait of a test for its peers, so that a peer that
// failed before it arrived fails the test instead of hanging it.
const barrierTimeout = 10 * time.Second

// barrier lets a fixed number of parallel subtests wait for each other.
type barrier struct{ wg sync.WaitGroup }

func newBarrier(parties int) *barrier {
	b := &barrier{}
	b.wg.Add(parties)
	return b
}

// arrive reports that the caller reached the barrier, and waits until all
// parties arrived.
func (b *barrier) arrive(t testing.TB) {
	t.Helper()
	b.wg.Done()
	done := make(chan struct{})
	go func() {
		b.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(barrierTimeout):
		t.Fatal("the other top-level test did not reach the barrier")
	}
}

func TestEachTopLevelTestTakesItsOwnSlot(t *testing.T) {
	t.Parallel()
	var l Limiter
	f := &fakeLocker{}
	roots := []string{"first", "second"}
	// Both roots hold their slot at the same time, as two top-level tests
	// that run in parallel do. When the roots shared one slot, the second
	// acquire would join the hold of the first and the fake locker would
	// see one slot.
	acquired, checked := newBarrier(len(roots)), newBarrier(len(roots))
	t.Run("group", func(t *testing.T) {
		// Subtests of this test stand in for two top-level tests. Their
		// names share the first element, so name the top-level test
		// explicitly.
		for _, root := range roots {
			t.Run(root, func(t *testing.T) {
				t.Parallel()
				l.acquireAs(t, root, "server", f.lock)
				acquired.arrive(t)
				if got := f.held.Load(); got != int32(len(roots)) {
					t.Errorf("held slots while %s and its peer run = %d, want %d", root, got, len(roots))
				}
				// Keep the slot until the peer checked the count too.
				checked.arrive(t)
			})
		}
	})
	if got := f.locks.Load(); got != int32(len(roots)) {
		t.Fatalf("slot locks = %d, want %d", got, len(roots))
	}
	if got := f.held.Load(); got != 0 {
		t.Fatalf("held slots after the tests = %d, want 0", got)
	}
}

func TestFixturesOnTwoServersHoldOneSlotOnEachServer(t *testing.T) {
	t.Parallel()
	var l Limiter
	a, b := &fakeLocker{}, &fakeLocker{}
	t.Run("root", func(t *testing.T) {
		// Two fixtures on server a and one on server b: a slot per server.
		t.Run("a", func(t *testing.T) {
			l.Acquire(t, "a", a.lock)
			l.Acquire(t, "a", a.lock)
			if got := a.held.Load(); got != 1 {
				t.Errorf("held slots on a = %d, want 1", got)
			}
		})
		// The slot on a is free again, because both fixtures on a ended.
		if got := a.held.Load(); got != 0 {
			t.Errorf("held slots on a after its fixtures = %d, want 0", got)
		}
		l.Acquire(t, "b", b.lock)
		l.Acquire(t, "a", a.lock)
		if got, want := b.held.Load(), int32(1); got != want {
			t.Errorf("held slots on b = %d, want %d", got, want)
		}
		if got := a.held.Load(); got != 1 {
			t.Errorf("held slots on a = %d, want 1", got)
		}
	})
	if got := a.locks.Load(); got != 2 {
		t.Errorf("slot locks on a = %d, want 2", got)
	}
	if got := b.locks.Load(); got != 1 {
		t.Errorf("slot locks on b = %d, want 1", got)
	}
	if a.held.Load() != 0 || b.held.Load() != 0 {
		t.Fatalf("held slots after the test = %d on a and %d on b, want 0", a.held.Load(), b.held.Load())
	}
}

func TestEachServerSlotIsReleasedAfterItsOwnFixtures(t *testing.T) {
	t.Parallel()
	var l Limiter
	a, b := &fakeLocker{}, &fakeLocker{}
	t.Run("root", func(t *testing.T) {
		l.Acquire(t, "b", b.lock)
		// Cleanups run in reverse order: this check runs after the fixture
		// on a ended and before the fixture on b ends.
		t.Cleanup(func() {
			if got := b.held.Load(); got != 1 {
				t.Errorf("held slots on b = %d, want 1", got)
			}
			if got := a.held.Load(); got != 0 {
				t.Errorf("held slots on a = %d, want 0", got)
			}
		})
		t.Run("a", func(t *testing.T) {
			l.Acquire(t, "a", a.lock)
			if got := a.held.Load(); got != 1 {
				t.Errorf("held slots on a = %d, want 1", got)
			}
		})
	})
	if a.held.Load() != 0 || b.held.Load() != 0 {
		t.Fatalf("held slots after the test = %d on a and %d on b, want 0", a.held.Load(), b.held.Load())
	}
}

func TestServerIdentityIgnoresTheAdminDatabase(t *testing.T) {
	t.Parallel()
	same1, err := serverFor("postgres://u:p@identity-host:5432/one")
	if err != nil {
		t.Fatal(err)
	}
	same2, err := serverFor("postgres://other:q@identity-host:5432/two")
	if err != nil {
		t.Fatal(err)
	}
	other, err := serverFor("postgres://u:p@identity-host:5433/one")
	if err != nil {
		t.Fatal(err)
	}
	if same1.identity() != same2.identity() {
		t.Errorf("identity of one server = %q and %q, want equal", same1.identity(), same2.identity())
	}
	if same1.identity() == other.identity() {
		t.Errorf("identity of two servers = %q, want different", same1.identity())
	}
}

func TestLockFailureFailsTheTestAndFreesTheEntry(t *testing.T) {
	t.Parallel()
	var l Limiter
	f := &fakeLocker{err: errors.New("no server")}
	var failed bool
	t.Run("root", func(t *testing.T) {
		ft := &fatalRecorder{TB: t}
		func() {
			defer func() { _ = recover() }()
			l.Acquire(ft, "server", f.lock)
		}()
		failed = ft.fatal
	})
	if !failed {
		t.Fatal("Acquire did not fail the test")
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.holds) != 0 {
		t.Fatalf("holds after a failed lock = %d, want 0", len(l.holds))
	}
}

// fatalRecorder records Fatalf and stops the caller with a panic instead of
// failing the real test.
type fatalRecorder struct {
	testing.TB
	fatal bool
}

func (r *fatalRecorder) Fatalf(string, ...any) {
	r.fatal = true
	panic("fatal")
}

// adminURL returns the admin URL of a server test database, or skips the
// test. The servers that use this package each read their own variable.
func adminURL(t *testing.T) string {
	t.Helper()
	for _, name := range []string{"ACCOUNTS_TEST_DATABASE_URL", "OWNSAND_TEST_DATABASE_URL", "SANDRUN_TEST_DATABASE_URL"} {
		if v := os.Getenv(name); v != "" {
			return v
		}
	}
	t.Skip("no server test database URL is set; skipping a Postgres-backed test")
	return ""
}

// newTestServer returns a slot connection with two slots in a random lock
// namespace, so that the slots of tests that run at the same time in other
// processes do not count.
func newTestServer(t *testing.T, admin string, namespace int32) *server {
	t.Helper()
	config, err := pgxpool.ParseConfig(admin)
	if err != nil {
		t.Fatal("invalid admin database URL")
	}
	s := &server{config: config.ConnConfig, namespace: namespace, held: map[int32]bool{}, suspect: map[int32]bool{}}
	s.mu.Lock()
	err = s.connect(t.Context())
	s.slots = 2
	s.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.conn != nil {
			s.closeLocked()
		}
	})
	return s
}

func TestServerSlotsAreExclusive(t *testing.T) {
	t.Parallel()
	admin := adminURL(t)
	// The allocator only needs the coordination database to exist. Keep the
	// password that pgx resolves from a passfile scoped to the admin database.
	otherAdmin, err := dbtesturl.ChildWithPassfile(admin, "dbtestslot_other", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Run("same admin database", func(t *testing.T) {
		testExclusiveSlots(t, admin, admin)
	})
	t.Run("different admin databases", func(t *testing.T) {
		testExclusiveSlots(t, admin, otherAdmin)
	})
}

func testExclusiveSlots(t *testing.T, firstAdmin, secondAdmin string) {
	t.Helper()
	namespace := rand.Int32()
	// Two slot connections stand in for two test processes.
	a := newTestServer(t, firstAdmin, namespace)
	b := newTestServer(t, secondAdmin, namespace)

	// One session does not take a slot that it already holds again.
	releaseA1, err := a.lock(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	releaseA2, err := a.lock(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(a.held) != 2 {
		t.Fatalf("slots held by the first session = %d, want 2", len(a.held))
	}

	// The other session waits while both slots are taken.
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	_, err = b.lock(ctx)
	cancel()
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("lock with every slot taken = %v, want the deadline error", err)
	}

	// A released slot goes to the waiting session.
	got := make(chan error, 1)
	go func() {
		release, err := b.lock(t.Context())
		if err == nil {
			release()
		}
		got <- err
	}()
	releaseA1()
	select {
	case err := <-got:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the waiting session did not get the released slot")
	}
	releaseA2()
	if len(a.held) != 0 {
		t.Fatalf("slots held after the releases = %d, want 0", len(a.held))
	}
}

// faultConn wraps a slot connection and fails chosen statements. A failed
// probe or unlock does not reach the wrapped connection, as with an error
// that the driver returns before it sends the statement.
type faultConn struct {
	slotConn
	mu sync.Mutex
	// failProbe and failUnlock count the statements that still fail.
	failProbe, failUnlock int
	// failPing makes Ping fail, as for a connection that no longer answers.
	failPing bool
	// cancelOnProbe, when set, runs when a probe fails, as for a context that
	// ends while the statement runs.
	cancelOnProbe context.CancelFunc
}

type errRow struct{ err error }

func (r errRow) Scan(...any) error { return r.err }

var errInjected = errors.New("injected statement error")

func (c *faultConn) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	c.mu.Lock()
	fail := c.failProbe > 0
	if fail {
		c.failProbe--
	}
	cancel := c.cancelOnProbe
	c.mu.Unlock()
	if fail {
		if cancel != nil {
			cancel()
		}
		return errRow{errInjected}
	}
	return c.slotConn.QueryRow(ctx, sql, args...)
}

func (c *faultConn) Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	c.mu.Lock()
	fail := c.failUnlock > 0
	if fail {
		c.failUnlock--
	}
	c.mu.Unlock()
	if fail {
		return pgconn.CommandTag{}, errInjected
	}
	return c.slotConn.Exec(ctx, sql, args...)
}

func (c *faultConn) Ping(ctx context.Context) error {
	c.mu.Lock()
	failPing := c.failPing
	c.mu.Unlock()
	if failPing {
		return errInjected
	}
	return c.slotConn.Ping(ctx)
}

// lockedElsewhere reports whether another session holds the advisory lock of
// slot, by trying to take it on the session of probe.
func lockedElsewhere(t *testing.T, probe *pgx.Conn, namespace, slot int32) bool {
	t.Helper()
	var got bool
	if err := probe.QueryRow(t.Context(), "SELECT pg_try_advisory_lock($1, $2)", namespace, slot).Scan(&got); err != nil {
		t.Fatalf("probe slot %d: %v", slot, err)
	}
	if got {
		if _, err := probe.Exec(t.Context(), "SELECT pg_advisory_unlock($1, $2)", namespace, slot); err != nil {
			t.Fatalf("release probe of slot %d: %v", slot, err)
		}
	}
	return !got
}

// newFaultServer returns a server with the slot connection of newTestServer
// wrapped in a faultConn, and a second session for checks.
func newFaultServer(t *testing.T) (*server, *faultConn, *pgx.Conn, int32) {
	t.Helper()
	admin := adminURL(t)
	namespace := rand.Int32()
	s := newTestServer(t, admin, namespace)
	fc := &faultConn{slotConn: s.conn}
	s.mu.Lock()
	s.conn = fc
	s.mu.Unlock()
	config, err := pgxpool.ParseConfig(admin)
	if err != nil {
		t.Fatal("invalid admin database URL")
	}
	cc := config.ConnConfig.Copy()
	cc.Database = CoordinationDatabase
	probe, err := pgx.ConnectConfig(t.Context(), cc)
	if err != nil {
		t.Fatal("connect the probe session failed")
	}
	t.Cleanup(func() { _ = probe.Close(context.Background()) })
	return s, fc, probe, namespace
}

func TestCanceledProbeKeepsTheHeldSlots(t *testing.T) {
	t.Parallel()
	s, _, probe, namespace := newFaultServer(t)
	release, err := s.lock(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	var held int32
	for slot := range s.held {
		held = slot
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := s.lock(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("lock with a canceled context = %v, want the canceled error", err)
	}
	if !lockedElsewhere(t, probe, namespace, held) {
		t.Fatal("the canceled probe released a slot of another test")
	}
	if !s.held[held] {
		t.Fatal("the canceled probe dropped the held slot from the process state")
	}
}

func TestFailedProbeKeepsTheHeldSlots(t *testing.T) {
	t.Parallel()
	s, fc, probe, namespace := newFaultServer(t)
	release, err := s.lock(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	var held int32
	for slot := range s.held {
		held = slot
	}
	fc.mu.Lock()
	fc.failProbe = 1
	fc.mu.Unlock()
	if _, err := s.lock(t.Context()); err == nil {
		t.Fatal("lock with a failing probe succeeded")
	}
	if !lockedElsewhere(t, probe, namespace, held) {
		t.Fatal("the failed probe released a slot of another test")
	}
}

func TestFailedUnlockKeepsTheOtherSlotAndReconcilesTheKey(t *testing.T) {
	t.Parallel()
	s, fc, probe, namespace := newFaultServer(t)
	release1, err := s.lock(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	release2, err := s.lock(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer release2()
	slots := make([]int32, 0, 2)
	for slot := range s.held {
		slots = append(slots, slot)
	}
	// The wrapper fails the first unlock only; the reconciliation succeeds.
	fc.mu.Lock()
	fc.failUnlock = 1
	fc.mu.Unlock()
	release1()
	if s.conn == nil {
		t.Fatal("a recoverable unlock error closed the connection")
	}
	// Exactly one of the two slots was released by release1; the other one
	// is still locked by the session for the second test.
	locked := 0
	for _, slot := range slots {
		if lockedElsewhere(t, probe, namespace, slot) {
			locked++
		}
	}
	if locked != 1 {
		t.Fatalf("slots still locked after one release = %d, want 1", locked)
	}
	if len(s.suspect) != 0 {
		t.Fatalf("suspect slots after the reconciliation = %d, want 0", len(s.suspect))
	}
}

func TestFailedUnlockKeepsTheKeyUnavailableUntilReconciled(t *testing.T) {
	t.Parallel()
	s, fc, probe, namespace := newFaultServer(t)
	release1, err := s.lock(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	release2, err := s.lock(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer release2()
	both := make([]int32, 0, 2)
	for slot := range s.held {
		both = append(both, slot)
	}
	// The unlock, the immediate reconciliation and the reconciliation of
	// the next lock attempt fail.
	fc.mu.Lock()
	fc.failUnlock = 3
	fc.mu.Unlock()
	release1()
	if s.conn == nil {
		t.Fatal("a recoverable unlock error closed the connection")
	}
	if len(s.suspect) != 1 {
		t.Fatalf("suspect slots = %d, want 1", len(s.suspect))
	}
	var suspectSlot int32
	for slot := range s.suspect {
		suspectSlot = slot
	}
	other := both[0]
	if suspectSlot == other {
		other = both[1]
	}
	if !lockedElsewhere(t, probe, namespace, other) {
		t.Fatal("the failed unlock released the other held slot")
	}
	// One slot is held and one is suspect, so an attempt gets no slot while
	// the reconciliation fails.
	if _, _, ok, err := s.tryLock(t.Context()); err != nil || ok {
		t.Fatalf("tryLock with a suspect slot = ok %v, err %v; want no slot", ok, err)
	}
	if !s.suspect[suspectSlot] {
		t.Fatal("the key became available before it was reconciled")
	}
	// The next lock reconciles the key and takes it. This wait has its own
	// bound, because the context of the test does not end while lock waits for
	// a slot that the reconciliation never frees.
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	release3, err := s.lock(ctx)
	if err != nil {
		t.Fatalf("lock after the reconciliation: %v", err)
	}
	release3()
	if len(s.suspect) != 0 {
		t.Fatalf("suspect slots after the reconciliation = %d, want 0", len(s.suspect))
	}
}

// waitUnlocked waits until no session other than probe holds the lock of
// slot. The server frees the locks of a closed connection asynchronously.
func waitUnlocked(t *testing.T, probe *pgx.Conn, namespace, slot int32) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for lockedElsewhere(t, probe, namespace, slot) {
		if time.Now().After(deadline) {
			t.Fatalf("slot %d is still locked", slot)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestFinalReleaseClosesTheSessionThatCannotReconcile(t *testing.T) {
	t.Parallel()
	s, fc, probe, namespace := newFaultServer(t)
	release, err := s.lock(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	var held int32
	for slot := range s.held {
		held = slot
	}
	// The unlock and the immediate reconciliation fail, and no other local
	// acquisition follows.
	fc.mu.Lock()
	fc.failUnlock = 2
	fc.mu.Unlock()
	release()
	if s.conn != nil || len(s.suspect) != 0 {
		t.Fatal("the idle session stayed open with a suspect slot")
	}
	waitUnlocked(t, probe, namespace, held)
}

func TestLastReleaseClosesTheSessionWithAnEarlierSuspectSlot(t *testing.T) {
	t.Parallel()
	s, fc, probe, namespace := newFaultServer(t)
	release1, err := s.lock(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	release2, err := s.lock(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	fc.mu.Lock()
	fc.failUnlock = 2
	fc.mu.Unlock()
	release1()
	if s.conn == nil || len(s.suspect) != 1 || len(s.held) != 1 {
		t.Fatal("the session of an active hold did not keep its connection and suspect slot")
	}
	var held, suspect int32
	for slot := range s.held {
		held = slot
	}
	for slot := range s.suspect {
		suspect = slot
	}
	if !lockedElsewhere(t, probe, namespace, held) || !lockedElsewhere(t, probe, namespace, suspect) {
		t.Fatal("the failed unlock released a slot of the active session")
	}
	// The last release succeeds, and the session still holds the suspect
	// slot of the earlier release.
	release2()
	if s.conn != nil || len(s.suspect) != 0 {
		t.Fatal("the idle session stayed open with a suspect slot")
	}
	waitUnlocked(t, probe, namespace, held)
	waitUnlocked(t, probe, namespace, suspect)
}

func TestFailedProbeOnIdleSessionClosesItWhenItCannotReconcile(t *testing.T) {
	t.Parallel()
	s, fc, _, _ := newFaultServer(t)
	release, err := s.lock(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	release()
	generation := s.generation
	fc.mu.Lock()
	fc.failProbe = 1
	fc.failUnlock = 1
	fc.mu.Unlock()
	if _, err := s.lock(t.Context()); err == nil || err.Error() != "take a slot advisory lock failed" {
		t.Fatalf("lock with a failing probe = %v, want the probe error", err)
	}
	if s.conn != nil || len(s.suspect) != 0 {
		t.Fatal("the idle session stayed open with a suspect slot")
	}
	if s.generation != generation {
		t.Fatal("a failed probe on an answering connection reconnected")
	}
}

func TestDeadConnectionIsClosed(t *testing.T) {
	t.Parallel()
	s, fc, _, _ := newFaultServer(t)
	release, err := s.lock(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	fc.mu.Lock()
	fc.failUnlock = 1
	fc.failPing = true
	fc.mu.Unlock()
	release()
	if s.conn != nil || len(s.held) != 0 || len(s.suspect) != 0 {
		t.Fatal("a dead connection stayed open or kept slot state")
	}
}

// endIdleConnection makes the next probe on the cached connection of s fail
// with a connection that no longer answers, as after an idle session timeout.
func endIdleConnection(fc *faultConn) {
	fc.mu.Lock()
	defer fc.mu.Unlock()
	fc.failProbe = 1
	fc.failPing = true
}

func TestIdleDeadConnectionReconnectsOnTheNextLock(t *testing.T) {
	t.Parallel()
	s, fc, probe, namespace := newFaultServer(t)
	release, err := s.lock(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	release()
	if s.conn == nil || len(s.held) != 0 {
		t.Fatal("the final release closed the connection or kept a slot")
	}
	generation := s.generation
	endIdleConnection(fc)
	release, err = s.lock(t.Context())
	if err != nil {
		t.Fatalf("lock after the idle session ended: %v", err)
	}
	if s.generation != generation+1 {
		t.Fatalf("connection generation = %d, want %d", s.generation, generation+1)
	}
	if len(s.held) != 1 {
		t.Fatalf("held slots = %d, want 1", len(s.held))
	}
	var held int32
	for slot := range s.held {
		held = slot
	}
	if !lockedElsewhere(t, probe, namespace, held) {
		t.Fatal("the slot of the reconnected session is not locked")
	}
	release()
	if len(s.held) != 0 || lockedElsewhere(t, probe, namespace, held) {
		t.Fatal("the release did not free the slot on the new session")
	}
}

func TestDeadConnectionWithActiveHoldsStillFails(t *testing.T) {
	t.Parallel()
	s, fc, _, _ := newFaultServer(t)
	release, err := s.lock(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	generation := s.generation
	endIdleConnection(fc)
	if _, err := s.lock(t.Context()); err == nil || err.Error() != "take a slot advisory lock failed" {
		t.Fatalf("lock on a dead session with an active hold = %v, want the probe error", err)
	}
	if s.conn != nil || len(s.held) != 0 {
		t.Fatal("the dead connection stayed open or kept slot state")
	}
	if s.generation != generation {
		t.Fatal("a dead session with an active hold reconnected")
	}
	// The lost slot is gone with its session, so the next lock connects.
	release2, err := s.lock(t.Context())
	if err != nil {
		t.Fatalf("lock after the failure: %v", err)
	}
	release2()
}

func TestDeadIdleConnectionWithDoneContextReturnsTheContextError(t *testing.T) {
	t.Parallel()
	s, fc, _, _ := newFaultServer(t)
	release, err := s.lock(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	release()
	generation := s.generation
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	endIdleConnection(fc)
	fc.mu.Lock()
	fc.cancelOnProbe = cancel
	fc.mu.Unlock()
	if _, err := s.lock(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("lock with a context that ends during the probe = %v, want the canceled error", err)
	}
	if s.generation != generation {
		t.Fatal("a done context reconnected")
	}
}

func TestFailedProbeOnAnsweringIdleConnectionDoesNotReconnect(t *testing.T) {
	t.Parallel()
	s, fc, _, _ := newFaultServer(t)
	release, err := s.lock(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	release()
	generation := s.generation
	fc.mu.Lock()
	fc.failProbe = 1
	fc.mu.Unlock()
	if _, err := s.lock(t.Context()); err == nil || err.Error() != "take a slot advisory lock failed" {
		t.Fatalf("lock with a failing probe = %v, want the probe error", err)
	}
	if s.conn == nil || s.generation != generation {
		t.Fatal("a failed probe on an answering connection closed it or reconnected")
	}
}

// TestIdleSessionTimeoutEndsTheCachedSession ends the unused slot session
// with a server-side idle session timeout, as in a long-running test process.
func TestIdleSessionTimeoutEndsTheCachedSession(t *testing.T) {
	t.Parallel()
	admin := adminURL(t)
	config, err := pgxpool.ParseConfig(admin)
	if err != nil {
		t.Fatal("invalid admin database URL")
	}
	cc := config.ConnConfig.Copy()
	if cc.RuntimeParams == nil {
		cc.RuntimeParams = map[string]string{}
	}
	cc.RuntimeParams["idle_session_timeout"] = "300ms"
	s := &server{config: cc, namespace: rand.Int32(), held: map[int32]bool{}, suspect: map[int32]bool{}}
	t.Cleanup(func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.conn != nil {
			s.closeLocked()
		}
	})
	probeConfig := config.ConnConfig.Copy()
	probeConfig.Database = CoordinationDatabase
	probe, err := pgx.ConnectConfig(t.Context(), probeConfig)
	if err != nil {
		t.Fatal("connect the probe session failed")
	}
	t.Cleanup(func() { _ = probe.Close(context.Background()) })

	release, err := s.lock(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	release()
	var pid int32
	if err := s.conn.QueryRow(t.Context(), "SELECT pg_backend_pid()").Scan(&pid); err != nil {
		t.Fatal(err)
	}
	// Wait for the server to end the unused session.
	deadline := time.Now().Add(10 * time.Second)
	for {
		var n int
		if err := probe.QueryRow(t.Context(), "SELECT count(*) FROM pg_stat_activity WHERE pid = $1", pid).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the idle session timeout did not end the unused slot session")
		}
		time.Sleep(50 * time.Millisecond)
	}
	release, err = s.lock(t.Context())
	if err != nil {
		t.Fatalf("lock after the unused session ended: %v", err)
	}
	release()
}

// stalledConn is a slot connection that gets no answer to a probe, like one to
// a server that stopped responding. As with pgx, the end of the statement
// context ends the statement and closes the connection.
type stalledConn struct {
	slotConn
	// cancelWaiter runs when the probe starts.
	cancelWaiter context.CancelFunc
	probeErr     error
	closed       bool
}

func (c *stalledConn) QueryRow(ctx context.Context, _ string, _ ...any) pgx.Row {
	c.cancelWaiter()
	<-ctx.Done()
	c.probeErr, c.closed = ctx.Err(), true
	return errRow{c.probeErr}
}

func (c *stalledConn) IsClosed() bool { return c.closed }

func (c *stalledConn) Close(context.Context) error { return nil }

func TestStalledProbeEndsAtItsOwnTimeLimit(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	conn := &stalledConn{cancelWaiter: cancel}
	// The held slot of another test keeps the lock from connecting again.
	s := &server{conn: conn, slots: 2, probeLimit: 50 * time.Millisecond, held: map[int32]bool{0: true}, suspect: map[int32]bool{}}
	done := make(chan error, 1)
	go func() {
		_, err := s.lock(ctx)
		done <- err
	}()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("lock = %v, want the canceled error", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the stalled probe did not end")
	}
	// The canceled waiter must not end the probe, only its time limit.
	if !errors.Is(conn.probeErr, context.DeadlineExceeded) {
		t.Fatalf("probe ended with %v, want its time limit", conn.probeErr)
	}
	if s.conn != nil {
		t.Fatal("the connection without an answer stayed open")
	}
}
