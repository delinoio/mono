// SPDX-License-Identifier: FSL-1.1-ALv2

package dbtestslot

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// singleSlot is a controlled server with one slot. waiting receives one value
// for each caller that finds the slot taken.
type singleSlot struct {
	slot    chan struct{}
	waiting chan struct{}
}

func newSingleSlot() *singleSlot {
	return &singleSlot{slot: make(chan struct{}, 1), waiting: make(chan struct{}, 8)}
}

func (s *singleSlot) lock(ctx context.Context) (func(), error) {
	release := func() { <-s.slot }
	select {
	case s.slot <- struct{}{}:
		return release, nil
	default:
	}
	s.waiting <- struct{}{}
	select {
	case s.slot <- struct{}{}:
		return release, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (s *singleSlot) awaitWaiter(t testing.TB) {
	t.Helper()
	select {
	case <-s.waiting:
	case <-time.After(barrierTimeout):
		t.Fatal("no test waited for the slot")
	}
}

// fixtureTest stands in for a test that uses the fixture: the Cleanup
// functions that it collects run when end is called, and Fatalf records the
// failure and stops the caller with a panic. It keeps the order of two
// top-level tests independent of the `-parallel` limit.
type fixtureTest struct {
	testing.TB
	cleanups []func()
	message  string
	err      error
}

func (f *fixtureTest) Cleanup(cleanup func()) { f.cleanups = append(f.cleanups, cleanup) }

func (f *fixtureTest) Fatalf(format string, args ...any) {
	f.message = fmt.Sprintf(format, args...)
	for _, arg := range args {
		if err, ok := arg.(error); ok {
			f.err = err
		}
	}
	panic(f)
}

func (f *fixtureTest) end() {
	for i := len(f.cleanups) - 1; i >= 0; i-- {
		f.cleanups[i]()
	}
	f.cleanups = nil
}

// acquire takes a slot for the top-level test named root and reports whether
// the fixture did not fail.
func (f *fixtureTest) acquire(l *Limiter, root, server string, lock Locker) (ok bool) {
	f.Helper()
	defer func() {
		if v := recover(); v != nil && v != f {
			panic(v)
		}
	}()
	l.acquireAs(f, root, server, lock)
	return true
}

// acquireLater runs acquire in its own goroutine, for a wait.
func (f *fixtureTest) acquireLater(l *Limiter, root, server string, lock Locker) <-chan bool {
	done := make(chan bool, 1)
	go func() { done <- f.acquire(l, root, server, lock) }()
	return done
}

func result(t testing.TB, done <-chan bool) bool {
	t.Helper()
	select {
	case ok := <-done:
		return ok
	case <-time.After(barrierTimeout):
		t.Fatal("the wait for a slot did not end")
		return false
	}
}

// waitLimited reports whether the pending wait of root on server has a time
// limit.
func waitLimited(t testing.TB, l *Limiter, root, server string) bool {
	t.Helper()
	l.mu.Lock()
	defer l.mu.Unlock()
	h := l.holds[holdKey{root: root, server: server}]
	if h == nil || h.cancel == nil {
		t.Fatalf("%s has no pending wait on %s", root, server)
	}
	return h.limit != nil
}

func assertCrossServerFailure(t testing.TB, f *fixtureTest, servers ...string) {
	t.Helper()
	if !errors.Is(f.err, errCrossServerWait) {
		t.Errorf("failure = %v, want the cross-server wait error", f.err)
	}
	for _, server := range servers {
		if !strings.Contains(f.message, server) {
			t.Errorf("failure %q does not name %s", f.message, server)
		}
	}
}

func TestOpposingWaitsAcrossServersEnd(t *testing.T) {
	t.Parallel()
	l := &Limiter{waitLimit: 100 * time.Millisecond}
	a, b := newSingleSlot(), newSingleSlot()
	first, second := &fixtureTest{TB: t}, &fixtureTest{TB: t}
	if !first.acquire(l, "first", "server-a", a.lock) || !second.acquire(l, "second", "server-b", b.lock) {
		t.Fatal("a free slot was not taken")
	}
	run := func(f *fixtureTest, root, server string, lock Locker) <-chan bool {
		done := make(chan bool, 1)
		go func() {
			ok := f.acquire(l, root, server, lock)
			// The test ends, which frees its slots for the other test.
			f.end()
			done <- ok
		}()
		return done
	}
	firstDone := run(first, "first", "server-b", b.lock)
	secondDone := run(second, "second", "server-a", a.lock)
	firstOK, secondOK := result(t, firstDone), result(t, secondDone)

	// One failure frees a slot, so the other test can proceed. Both limits can
	// also pass before the first failed test ends.
	if firstOK && secondOK {
		t.Fatal("neither of the opposing waits failed")
	}
	if !firstOK {
		assertCrossServerFailure(t, first, "server-a", "server-b")
	}
	if !secondOK {
		assertCrossServerFailure(t, second, "server-a", "server-b")
	}
	if len(a.slot) != 0 || len(b.slot) != 0 {
		t.Fatalf("held slots after the tests = %d on a and %d on b, want 0", len(a.slot), len(b.slot))
	}
}

func TestSlotTakenDuringAWaitLimitsTheWait(t *testing.T) {
	t.Parallel()
	l := &Limiter{waitLimit: 100 * time.Millisecond}
	a, b := newSingleSlot(), newSingleSlot()
	holder, waiter, sibling := &fixtureTest{TB: t}, &fixtureTest{TB: t}, &fixtureTest{TB: t}
	if !holder.acquire(l, "holder", "server-a", a.lock) {
		t.Fatal("a free slot was not taken")
	}
	// The wait on a starts while the top-level test holds no slot.
	done := waiter.acquireLater(l, "root", "server-a", a.lock)
	a.awaitWaiter(t)
	if waitLimited(t, l, "root", "server-a") {
		t.Error("the wait of a test without a slot elsewhere has a time limit")
	}
	if !sibling.acquire(l, "root", "server-b", b.lock) {
		t.Fatal("a free slot was not taken")
	}
	if result(t, done) {
		t.Fatal("the wait succeeded while the slot was taken")
	}
	assertCrossServerFailure(t, waiter, "server-a", "server-b")
	waiter.end()
	sibling.end()
	holder.end()
	if len(a.slot) != 0 || len(b.slot) != 0 {
		t.Fatalf("held slots after the tests = %d on a and %d on b, want 0", len(a.slot), len(b.slot))
	}
}

func TestWaitWithoutASlotElsewhereHasNoLimit(t *testing.T) {
	t.Parallel()
	l := &Limiter{}
	a := newSingleSlot()
	holder, waiter := &fixtureTest{TB: t}, &fixtureTest{TB: t}
	if !holder.acquire(l, "holder", "server-a", a.lock) {
		t.Fatal("a free slot was not taken")
	}
	done := waiter.acquireLater(l, "root", "server-a", a.lock)
	a.awaitWaiter(t)
	if waitLimited(t, l, "root", "server-a") {
		t.Error("the wait of a test without a slot elsewhere has a time limit")
	}
	holder.end()
	if !result(t, done) {
		t.Fatalf("wait for the freed slot failed: %s", waiter.message)
	}
	waiter.end()
	if len(a.slot) != 0 {
		t.Fatalf("held slots after the tests = %d, want 0", len(a.slot))
	}
}

func TestReleaseOfTheOtherSlotEndsTheLimit(t *testing.T) {
	t.Parallel()
	l := &Limiter{}
	a, b := newSingleSlot(), newSingleSlot()
	holder, userOfA, userOfB := &fixtureTest{TB: t}, &fixtureTest{TB: t}, &fixtureTest{TB: t}
	if !holder.acquire(l, "holder", "server-b", b.lock) || !userOfA.acquire(l, "root", "server-a", a.lock) {
		t.Fatal("a free slot was not taken")
	}
	done := userOfB.acquireLater(l, "root", "server-b", b.lock)
	b.awaitWaiter(t)
	if !waitLimited(t, l, "root", "server-b") {
		t.Error("the wait of a test with a slot on a has no time limit")
	}
	userOfA.end()
	if waitLimited(t, l, "root", "server-b") {
		t.Error("the wait still has a time limit after the release of the slot on a")
	}
	holder.end()
	if !result(t, done) {
		t.Fatalf("wait for the freed slot failed: %s", userOfB.message)
	}
	userOfB.end()
	if len(a.slot) != 0 || len(b.slot) != 0 {
		t.Fatalf("held slots after the tests = %d on a and %d on b, want 0", len(a.slot), len(b.slot))
	}
}

// probeConn is a slot connection whose probe runs a hook before it takes the
// lock, unless the context of the statement ended.
type probeConn struct {
	slotConn
	hook func()
}

func (c probeConn) QueryRow(ctx context.Context, _ string, _ ...any) pgx.Row {
	c.hook()
	return lockedRow{ctx.Err()}
}

func (c probeConn) Exec(context.Context, string, ...any) (pgconn.CommandTag, error) {
	return pgconn.CommandTag{}, nil
}

func (c probeConn) Close(context.Context) error { return nil }

type lockedRow struct{ err error }

func (r lockedRow) Scan(dest ...any) error {
	if r.err == nil {
		*dest[0].(*bool) = true
	}
	return r.err
}

func TestEndedWaitDoesNotInterruptAProbe(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	s := &server{slots: 1, held: map[int32]bool{}, suspect: map[int32]bool{}}
	// The limit of a wait can pass while a probe runs. Interrupting the
	// statement would close the connection and free the slots of other tests.
	s.conn = probeConn{hook: cancel}
	release, err := s.lock(ctx)
	if err != nil {
		t.Fatalf("lock while the context ends during the probe = %v, want the slot", err)
	}
	release()
}
