// SPDX-License-Identifier: FSL-1.1-ALv2

// Package dbtestslot limits how many Postgres-backed tests use one test
// server at the same time.
//
// Tests that create their own databases can run in parallel, and `go test`
// also runs several test binaries at once. Every running test holds pooled
// connections, so on a machine with many CPUs the tests can use more
// connections than the server allows (`max_connections`), and then fail with
// "too many clients". A test takes a slot before it creates a database and
// keeps it until the test ends. A slot is a session-level advisory lock on
// the shared `postgres` database, so all test processes on the server use
// the same limit even when their fixtures use different admin databases.
//
// Each test process opens one slot connection per configured admin URL. The
// connection holds the slot locks of the tests that use that URL, so tests
// that hold a slot or wait for one share the connection. When the process
// ends, Postgres frees its slot locks.
//
// All databases of one top-level test on one server, including those of its
// subtests, share one slot. A test that uses databases on two servers holds
// one slot on each server, and releases each slot after the last database of
// that server is dropped. A test never waits for a second slot on a server
// where it already holds one, so the slots of one server cannot deadlock.
//
// Tests that hold a slot on one server while they wait for a slot on another
// can block each other in a cycle, for example when two tests take two full
// servers in opposite orders. Such a wait therefore has a time limit, after
// which the waiting test fails and its cleanups free its slots. A wait of a
// test that holds no slot on another server has no time limit of its own.
package dbtestslot

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"net"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// CoordinationDatabase is common to all fixture admin URLs on a server.
// Postgres advisory locks are scoped to the database of the session, so a lock
// that all test processes of a server share is taken there.
const CoordinationDatabase = "postgres"

// lockNamespace is the first key of the slot advisory locks. It keeps the
// slot locks apart from other advisory locks on the coordination database.
const lockNamespace int32 = 0x64627473 // "dbts"

// connectionsPerSlot is the connection budget of one running test: the admin
// connections that create and drop its databases and the pooled connections
// of the test. Most tests use 7 or fewer at a time; a test can open more for
// a short time, and the budget holds for the average of the running tests.
const connectionsPerSlot = 8

// reservedConnections stays free for the slot connections of the test
// processes, the superuser reserve of Postgres and clients that take no slot,
// such as a developer's psql session.
const reservedConnections = 20

// pollInterval is the mean wait before a test tries the slots again.
const pollInterval = 25 * time.Millisecond

// crossServerWaitLimit bounds the wait for a slot while the same top-level
// test holds a slot on another server. It is far above an ordinary wait for a
// busy server and below the default `go test` timeout of 10 minutes.
const crossServerWaitLimit = 2 * time.Minute

// errCrossServerWait reports that such a wait reached its limit.
var errCrossServerWait = errors.New("cross-server slot wait limit reached")

// Slots returns the number of slots for a server that accepts maxConnections
// connections. It is always at least 1.
func Slots(maxConnections int) int {
	return max(1, (maxConnections-reservedConnections)/connectionsPerSlot)
}

// Locker takes one slot. It returns a function that frees the slot.
type Locker func(ctx context.Context) (release func(), err error)

// holdKey identifies one hold: the slot of one top-level test on one server.
type holdKey struct {
	root   string
	server string
}

// hold is the slot of one top-level test on one server.
type hold struct {
	refs    int
	ready   chan struct{}
	err     error
	release func()
	// held reports that the lock of the hold succeeded.
	held bool
	// cancel ends the lock of the hold. It is nil after the lock returned.
	cancel context.CancelCauseFunc
	// limit cancels the lock while the top-level test holds a slot on another
	// server. It is nil while the wait has no time limit.
	limit *time.Timer
}

// Limiter shares one slot between all callers of one top-level test on one
// server.
type Limiter struct {
	mu    sync.Mutex
	holds map[holdKey]*hold
	// waitLimit replaces crossServerWaitLimit when it is not zero.
	waitLimit time.Duration
}

var (
	std Limiter

	serversMu sync.Mutex
	servers   = map[string]*server{}
)

// Acquire takes a slot for the top-level test of t on the server of the admin
// URL, and frees it in a cleanup of t when no other database of that
// top-level test on that server still uses it. A test that uses two servers
// holds one slot on each. Call it before the test creates a database, so that
// the cleanup frees the slot after the database is dropped. While the
// top-level test holds a slot on another server, the wait for a free slot
// fails the test after 2 minutes. Otherwise the wait has no time limit of its
// own; the `go test` timeout ends it.
func Acquire(t testing.TB, admin string) {
	t.Helper()
	srv, err := serverFor(admin)
	if err != nil {
		t.Fatalf("dbtestslot: take a test database slot: %v", err)
	}
	std.Acquire(t, srv.identity(), srv.lock)
}

// Acquire is the Acquire function of the package with an explicit locker. The
// server names the server that the locker takes its slot on; callers of one
// top-level test share a slot only when they name the same server. The locker
// must return when its context ends, which also applies the time limit of a
// wait across servers.
func (l *Limiter) Acquire(t testing.TB, server string, lock Locker) {
	t.Helper()
	root, _, _ := strings.Cut(t.Name(), "/")
	l.acquireAs(t, root, server, lock)
}

// acquireAs takes the slot of the top-level test named root on the server.
func (l *Limiter) acquireAs(t testing.TB, root, server string, lock Locker) {
	t.Helper()
	key := holdKey{root: root, server: server}
	l.mu.Lock()
	if l.holds == nil {
		l.holds = map[holdKey]*hold{}
	}
	h := l.holds[key]
	if h == nil {
		ctx, cancel := context.WithCancelCause(t.Context())
		defer cancel(nil)
		h = &hold{ready: make(chan struct{}), cancel: cancel}
		l.holds[key] = h
		h.refs++
		l.limitWaitsLocked(root)
		l.mu.Unlock()
		release, err := lock(ctx)
		if cause := context.Cause(ctx); err != nil && errors.Is(cause, errCrossServerWait) {
			err = cause
		}
		l.mu.Lock()
		if h.limit != nil {
			h.limit.Stop()
		}
		h.cancel, h.limit = nil, nil
		h.release, h.err, h.held = release, err, err == nil
		// The new slot bounds the other waits of this top-level test.
		l.limitWaitsLocked(root)
		l.mu.Unlock()
		close(h.ready)
	} else {
		h.refs++
		l.mu.Unlock()
		<-h.ready
	}
	t.Cleanup(func() { l.unref(key, h) })
	if h.err != nil {
		t.Fatalf("dbtestslot: take a test database slot: %v", h.err)
	}
}

func (l *Limiter) unref(key holdKey, h *hold) {
	l.mu.Lock()
	h.refs--
	last := h.refs == 0
	if last {
		delete(l.holds, key)
		l.limitWaitsLocked(key.root)
	}
	l.mu.Unlock()
	if last && h.release != nil {
		h.release()
	}
}

// limitWaitsLocked starts the time limit of each pending slot wait of the
// top-level test named root while that test holds a slot, which is then on
// another server, and stops the limit while it holds none. Without a held
// slot the test cannot be part of a cycle of waits. The caller holds l.mu.
func (l *Limiter) limitWaitsLocked(root string) {
	var held []string
	for key, h := range l.holds {
		if key.root == root && h.held {
			held = append(held, key.server)
		}
	}
	slices.Sort(held)
	for key, h := range l.holds {
		if key.root != root || h.cancel == nil {
			continue
		}
		switch {
		case len(held) == 0:
			if h.limit != nil {
				h.limit.Stop()
				h.limit = nil
			}
		case h.limit == nil:
			limit := l.waitLimit
			if limit == 0 {
				limit = crossServerWaitLimit
			}
			cancel := h.cancel
			cause := fmt.Errorf("%w: no free slot on %s after %s while this test holds a slot on %s; tests that use several servers can block each other unless all take them in the same order",
				errCrossServerWait, key.server, limit, strings.Join(held, ", "))
			h.limit = time.AfterFunc(limit, func() { cancel(cause) })
		}
	}
}

// slotConn is the part of *pgx.Conn that the slot connection uses. Tests
// replace it to inject errors.
type slotConn interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	Ping(ctx context.Context) error
	IsClosed() bool
	Close(ctx context.Context) error
}

// recoveryTimeout bounds the checks and the reconciliation after a failed
// statement. They use their own context, because the context of the failed
// statement can be done.
const recoveryTimeout = 10 * time.Second

// probeTimeout bounds one slot probe. A probe does not wait for the lock, so a
// probe without an answer in this time means that the connection no longer
// answers.
const probeTimeout = 10 * time.Second

// server is the slot connection of this process for one admin URL.
type server struct {
	config *pgx.ConnConfig
	// namespace is the first key of the slot advisory locks.
	namespace int32

	// probeLimit replaces probeTimeout when it is not zero.
	probeLimit time.Duration

	// mu serializes the use of conn, which is not safe for concurrent use.
	mu    sync.Mutex
	conn  slotConn
	slots int
	// generation counts the connections. A lock taken on an earlier
	// connection ended with that connection's session.
	generation int
	// held has the slots that this process holds on conn. A session can
	// take an advisory lock that it already holds again, so the process
	// must not try those slots for another test.
	held map[int32]bool
	// suspect has the slots whose state on conn is unknown after a failed
	// probe or unlock on a connection that is still usable. The session can
	// still hold such a slot, so the process neither takes it for a test nor
	// counts it as free until reconcileLocked verifies that the session does
	// not hold it. A session with no held slot does not keep suspect slots:
	// closeIdleSuspectLocked closes it.
	suspect map[int32]bool
}

func serverFor(admin string) (*server, error) {
	serversMu.Lock()
	defer serversMu.Unlock()
	if srv := servers[admin]; srv != nil {
		return srv, nil
	}
	// The pool parser keeps pool options of the URL out of the startup
	// parameters of the slot connection.
	config, err := pgxpool.ParseConfig(admin)
	if err != nil {
		// The parser error can contain credentials from the URL.
		return nil, errors.New("invalid admin database URL")
	}
	srv := &server{config: config.ConnConfig, namespace: lockNamespace, held: map[int32]bool{}, suspect: map[int32]bool{}}
	servers[admin] = srv
	return srv, nil
}

// identity names the server that the slot connection uses: its address, so
// admin URLs that differ only in the database, user or options share the
// slots of one server.
func (s *server) identity() string {
	return net.JoinHostPort(s.config.Host, strconv.Itoa(int(s.config.Port)))
}

// lock waits until this process holds a free slot and returns the function
// that frees it.
func (s *server) lock(ctx context.Context) (func(), error) {
	for {
		slot, generation, ok, err := s.tryLock(ctx)
		if err != nil {
			return nil, err
		}
		if ok {
			return func() { s.unlock(slot, generation) }, nil
		}
		wait := pollInterval/2 + rand.N(pollInterval)
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(wait):
		}
	}
}

// tryLock tries every slot that this process does not hold, starting at a
// random slot so that waiting processes do not all compete for the same one.
//
// A connection that no process test uses can end while it is cached, for
// example through `idle_session_timeout` or a restart of the server. Its end
// loses no slot, so when the first probe on such a connection finds it dead,
// tryLock connects again once and probes again instead of failing the test.
func (s *server) tryLock(ctx context.Context) (slot int32, generation int, ok bool, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	// A done context fails before the probe sends any SQL. Return its error
	// without touching the session: the session holds the slots of other
	// tests.
	if err := ctx.Err(); err != nil {
		return 0, 0, false, err
	}
	// Only a connection from an earlier call can have ended while idle. A
	// connection that this call opens is not retried.
	reconnect := s.conn != nil
	for {
		if s.conn == nil {
			if err := s.connect(ctx); err != nil {
				return 0, 0, false, err
			}
		}
		s.reconcileAllLocked()
		if s.conn == nil {
			return 0, 0, false, errors.New("the fixture slot connection ended")
		}
		// The session holds no slot and no slot is unverified, so ending it
		// loses nothing.
		idle := len(s.held) == 0 && len(s.suspect) == 0
		slot, generation, ok, ended, err := s.probeLocked(ctx)
		if ended && idle && reconnect && ctx.Err() == nil {
			reconnect = false
			continue
		}
		return slot, generation, ok, err
	}
}

// probeLocked tries every free slot once. ended reports that a failed probe
// closed the connection because it no longer answered. The caller holds s.mu.
func (s *server) probeLocked(ctx context.Context) (slot int32, generation int, ok, ended bool, err error) {
	first := rand.IntN(s.slots)
	for i := range s.slots {
		slot := int32((first + i) % s.slots)
		if s.held[slot] || s.suspect[slot] {
			continue
		}
		locked, err := s.probeSlotLocked(ctx, slot)
		if err != nil {
			// The probe may or may not have taken the lock. A usable
			// connection keeps the locks of other tests; the slot of the
			// probe stays unavailable until the session is verified.
			ended := s.failedLocked(slot)
			if ctx.Err() != nil {
				return 0, 0, false, false, ctx.Err()
			}
			return 0, 0, false, ended, errors.New("take a slot advisory lock failed")
		}
		if locked {
			s.held[slot] = true
			return slot, s.generation, true, false, nil
		}
	}
	return 0, 0, false, false, nil
}

// probeSlotLocked tries to take slot once. The caller holds s.mu.
//
// pgx closes a connection whose statement context ends, which frees the slots
// of the other tests. The probe therefore does not end with ctx, which only
// ends the wait between two probes. It has its own time limit, because a
// connection without an answer would otherwise block this server for every
// test.
func (s *server) probeSlotLocked(ctx context.Context, slot int32) (locked bool, err error) {
	limit := s.probeLimit
	if limit == 0 {
		limit = probeTimeout
	}
	probeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), limit)
	defer cancel()
	err = s.conn.QueryRow(probeCtx, "SELECT pg_try_advisory_lock($1, $2)", s.namespace, slot).Scan(&locked)
	return locked, err
}

// failedLocked handles a failed statement for slot. A dead connection is
// closed, which frees every lock of its session. On a connection that still
// answers, only slot becomes suspect, and the session reconciles it at once.
// ended reports that the connection was closed because it no longer answered.
// The caller holds s.mu.
func (s *server) failedLocked(slot int32) (ended bool) {
	if !s.usableLocked() {
		s.closeLocked()
		return true
	}
	delete(s.held, slot)
	s.suspect[slot] = true
	s.reconcileLocked(slot)
	ended = s.conn == nil
	s.closeIdleSuspectLocked()
	return ended
}

// closeIdleSuspectLocked closes a connection that holds no slot for a test
// but still has a suspect slot, which frees every lock of its session. No
// later call of this process is certain to reconcile that slot, and other test
// processes cannot, so an open session could keep it until this process ends.
// While a test holds a slot, the connection stays open. The caller holds s.mu.
func (s *server) closeIdleSuspectLocked() {
	if s.conn != nil && len(s.held) == 0 && len(s.suspect) > 0 {
		s.closeLocked()
	}
}

// usableLocked reports whether the slot connection is open and answers. The
// caller holds s.mu.
func (s *server) usableLocked() bool {
	if s.conn == nil || s.conn.IsClosed() {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), recoveryTimeout)
	defer cancel()
	return s.conn.Ping(ctx) == nil
}

// reconcileLocked releases slot on the session with a fresh bounded context
// and frees it for reuse. The unlock succeeds whether or not the session held
// the lock, so a successful statement proves that the session no longer holds
// it. When the statement fails, the slot stays suspect, or the connection is
// closed when it no longer answers. The caller holds s.mu.
func (s *server) reconcileLocked(slot int32) {
	ctx, cancel := context.WithTimeout(context.Background(), recoveryTimeout)
	defer cancel()
	if _, err := s.conn.Exec(ctx, "SELECT pg_advisory_unlock($1, $2)", s.namespace, slot); err != nil {
		if !s.usableLocked() {
			s.closeLocked()
		}
		return
	}
	delete(s.suspect, slot)
}

// reconcileAllLocked retries the suspect slots. The caller holds s.mu.
func (s *server) reconcileAllLocked() {
	for slot := range s.suspect {
		if s.conn == nil {
			return
		}
		s.reconcileLocked(slot)
	}
}

func (s *server) connect(ctx context.Context) error {
	config := s.config.Copy()
	config.Database = CoordinationDatabase
	conn, err := pgx.ConnectConfig(ctx, config)
	if err != nil {
		// A pgx connect error can contain the host, the user or the URL.
		return errors.New("connect to the fixture slot database " + CoordinationDatabase + " failed: check server access and CONNECT permission")
	}
	var maxConnections int
	if err := conn.QueryRow(ctx, "SELECT current_setting('max_connections')::int").Scan(&maxConnections); err != nil {
		closeConn(conn)
		return errors.New("read max_connections failed")
	}
	s.conn = conn
	s.slots = Slots(maxConnections)
	s.generation++
	s.held = map[int32]bool{}
	s.suspect = map[int32]bool{}
	return nil
}

func (s *server) unlock(slot int32, generation int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.conn == nil || generation != s.generation || !s.held[slot] {
		// The connection that held the lock ended, and the lock with it.
		return
	}
	delete(s.held, slot)
	ctx, cancel := context.WithTimeout(context.Background(), recoveryTimeout)
	defer cancel()
	if _, err := s.conn.Exec(ctx, "SELECT pg_advisory_unlock($1, $2)", s.namespace, slot); err != nil {
		// The unlock may not have happened. Closing a dead connection frees
		// every lock of its session. A connection that still answers keeps
		// the locks of the other tests, and only this slot stays unavailable
		// until the session is verified not to hold it.
		if !s.usableLocked() {
			s.closeLocked()
			return
		}
		s.suspect[slot] = true
		s.reconcileLocked(slot)
	}
	// This release can be the last one while this slot or an earlier one is
	// still suspect.
	s.closeIdleSuspectLocked()
}

// closeLocked closes the slot connection. The caller holds s.mu.
func (s *server) closeLocked() {
	closeConn(s.conn)
	s.conn = nil
	s.held = map[int32]bool{}
	s.suspect = map[int32]bool{}
}

func closeConn(conn slotConn) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = conn.Close(ctx)
}
