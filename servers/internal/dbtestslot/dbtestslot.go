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
// A test process uses one slot connection per configured admin URL. The
// connection holds the slot locks of the tests that use that URL, so tests
// that hold a slot or wait for one share the connection. When the process
// ends, Postgres frees its slot locks.
//
// A process keeps that connection only while one of its tests holds a slot. It
// closes the connection after the last release and after each probe round that
// takes no slot, so that waiting and idle processes do not use up the
// connections of the server. Each of their rounds opens a new connection, so
// the waits between those rounds grow. A connection that the server rejects
// with "too many connections" is tried again, like a taken slot. A connection
// that ends without an answer of the server, as a burst of connections can
// cause, is tried again a limited number of times.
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
	"log/slog"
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
// connections that create and drop its databases, the pooled connections of
// the test and the slot connection of its process. A process keeps a slot
// connection only while it holds a slot, so there is at most one such
// connection for each held slot. Most tests use 7 or fewer admin and pooled
// connections at a time; a test can open more for a short time, and the budget
// holds for the average of the running tests.
const connectionsPerSlot = 8

// reservedConnections stays free for the superuser reserve of Postgres,
// clients that take no slot, such as a developer's psql session, and the
// short-lived slot connections of the processes that wait for a slot.
const reservedConnections = 20

// pollInterval is the mean wait before a test tries the slots again on the
// slot connection that its process keeps.
const pollInterval = 25 * time.Millisecond

// maxPollInterval bounds the mean wait of a process that holds no slot. Each
// of its probe rounds opens a connection, so its waits double from
// pollInterval up to this value.
const maxPollInterval = 500 * time.Millisecond

// tooManyConnections is the SQLSTATE of a connection that Postgres rejects
// because the server, the database or the role has no free connection.
const tooManyConnections = "53300"

// maxUnansweredConnects is the number of slot connections in a row that can
// end without an answer of the server before the wait for a slot fails.
const maxUnansweredConnects = 8

var (
	// errServerFull reports a slot connection that the server rejected with
	// tooManyConnections.
	errServerFull = errors.New("the fixture slot database has too many connections")
	// errSlotConnect is the diagnostic of a failed slot connection.
	errSlotConnect = errors.New("connect to the fixture slot database " + CoordinationDatabase + " failed: check server access and CONNECT permission")
	// errNoServerAnswer is errSlotConnect for a connection without an answer
	// of the server.
	errNoServerAnswer = fmt.Errorf("%w", errSlotConnect)
)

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

	// slotCount replaces Slots(max_connections) when it is not zero.
	slotCount int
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
	// not hold it. A session with no held slot is closed with its suspect
	// slots: see closeIdleLocked.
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
// that frees it. A server without a free connection for the slot connection is
// tried again, like a server without a free slot. A connection without an
// answer is tried again up to maxUnansweredConnects times in a row: a process
// that waits without a connection opens many of them.
func (s *server) lock(ctx context.Context) (func(), error) {
	interval := pollInterval
	reportedFull := false
	unanswered := 0
	for {
		slot, generation, ok, err := s.tryLock(ctx)
		if errors.Is(err, errNoServerAnswer) {
			unanswered++
		} else {
			unanswered = 0
		}
		switch {
		case errors.Is(err, errServerFull):
			// Report it once: the wait has no time limit of its own.
			if !reportedFull {
				reportedFull = true
				slog.WarnContext(ctx, "fixture_slot_connection_rejected", "reason", "too_many_connections")
			}
		case unanswered > 0 && unanswered < maxUnansweredConnects:
		case err != nil:
			return nil, err
		case ok:
			return func() { s.unlock(slot, generation) }, nil
		}
		wait := interval/2 + rand.N(interval)
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(wait):
		}
		if s.connected() {
			interval = pollInterval
		} else {
			interval = min(2*interval, maxPollInterval)
		}
	}
}

// connected reports whether this process keeps a slot connection.
func (s *server) connected() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.conn != nil
}

// tryLock tries every slot that this process does not hold, starting at a
// random slot so that waiting processes do not all compete for the same one.
// It connects first when the process holds no slot, and closes that connection
// again when it takes none.
func (s *server) tryLock(ctx context.Context) (slot int32, generation int, ok bool, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	// A done context fails before the probe sends any SQL. Return its error
	// without touching the session: the session holds the slots of other
	// tests.
	if err := ctx.Err(); err != nil {
		return 0, 0, false, err
	}
	if s.conn == nil {
		if err := s.connect(ctx); err != nil {
			return 0, 0, false, err
		}
	}
	s.reconcileAllLocked()
	if s.conn == nil {
		return 0, 0, false, errors.New("the fixture slot connection ended")
	}
	slot, generation, ok, err = s.probeLocked(ctx)
	s.closeIdleLocked()
	return slot, generation, ok, err
}

// probeLocked tries every free slot once. The caller holds s.mu.
func (s *server) probeLocked(ctx context.Context) (slot int32, generation int, ok bool, err error) {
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
			s.failedLocked(slot)
			if ctx.Err() != nil {
				return 0, 0, false, ctx.Err()
			}
			return 0, 0, false, errors.New("take a slot advisory lock failed")
		}
		if locked {
			s.held[slot] = true
			return slot, s.generation, true, nil
		}
	}
	return 0, 0, false, nil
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
// The caller holds s.mu.
func (s *server) failedLocked(slot int32) {
	if !s.usableLocked() {
		s.closeLocked()
		return
	}
	delete(s.held, slot)
	s.suspect[slot] = true
	s.reconcileLocked(slot)
}

// closeIdleLocked closes a connection that holds no slot for a test, so that a
// waiting or idle process uses no connection of the server. It also frees every
// lock of a suspect slot, which no later call of this process is certain to
// reconcile and other test processes cannot. While a test holds a slot, the
// connection stays open. The caller holds s.mu.
func (s *server) closeIdleLocked() {
	if s.conn != nil && len(s.held) == 0 {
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
		return connectError(ctx, err)
	}
	var maxConnections int
	if err := conn.QueryRow(ctx, "SELECT current_setting('max_connections')::int").Scan(&maxConnections); err != nil {
		closeConn(conn)
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		return errors.New("read max_connections failed")
	}
	s.conn = conn
	s.slots = Slots(maxConnections)
	if s.slotCount != 0 {
		s.slots = s.slotCount
	}
	s.generation++
	s.held = map[int32]bool{}
	s.suspect = map[int32]bool{}
	return nil
}

// connectError replaces an error of the slot connection. A pgx connect error
// can contain the host, the user or the URL, so only its kind is kept: a
// rejection of the server or a connection without its answer.
func connectError(ctx context.Context, err error) error {
	if ctxErr := ctx.Err(); ctxErr != nil {
		return ctxErr
	}
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) {
		return errNoServerAnswer
	}
	if pgErr.Code == tooManyConnections {
		return errServerFull
	}
	return errSlotConnect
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
	s.closeIdleLocked()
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
