// SPDX-License-Identifier: FSL-1.1-ALv2

package dbtestslot

import (
	"context"
	"math/rand/v2"
	"net"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgproto3"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

// slotServer is a fake Postgres server with one slot. It answers the
// statements of a slot connection in the simple protocol.
type slotServer struct {
	address string

	mu sync.Mutex
	// started is the start time that new connections report.
	started int
	// owner is the connection that holds the slot.
	owner    net.Conn
	sessions int
	// refused receives the start time that a connection reported when the
	// server refuses it the slot.
	refused chan int
}

func newSlotServer(t *testing.T) *slotServer {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	s := &slotServer{address: listener.Addr().String(), started: 1, refused: make(chan int, 1024)}
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go s.serve(conn)
		}
	}()
	return s
}

func (s *slotServer) serve(conn net.Conn) {
	s.mu.Lock()
	started := s.started
	s.sessions++
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.sessions--
		if s.owner == conn {
			s.owner = nil
		}
		s.mu.Unlock()
		_ = conn.Close()
	}()
	backend := pgproto3.NewBackend(conn, conn)
	for {
		message, err := backend.ReceiveStartupMessage()
		if err != nil {
			return
		}
		if _, ok := message.(*pgproto3.SSLRequest); ok {
			if _, err := conn.Write([]byte("N")); err != nil {
				return
			}
			continue
		}
		break
	}
	backend.Send(&pgproto3.AuthenticationOk{})
	backend.Send(&pgproto3.ParameterStatus{Name: "client_encoding", Value: "UTF8"})
	backend.Send(&pgproto3.ParameterStatus{Name: "standard_conforming_strings", Value: "on"})
	backend.Send(&pgproto3.BackendKeyData{ProcessID: 1, SecretKey: []byte{0, 0, 0, 1}})
	backend.Send(&pgproto3.ReadyForQuery{TxStatus: 'I'})
	for {
		if err := backend.Flush(); err != nil {
			return
		}
		message, err := backend.Receive()
		if err != nil {
			return
		}
		query, ok := message.(*pgproto3.Query)
		if !ok {
			return
		}
		switch {
		case strings.Contains(query.String, "max_connections"):
			sendRow(backend, []uint32{pgtype.Int4OID, pgtype.Int8OID, pgtype.Int8OID}, "20", "7", strconv.Itoa(started))
		case strings.Contains(query.String, "pg_try_advisory_lock"):
			s.mu.Lock()
			locked := s.owner == nil || s.owner == conn
			if locked {
				s.owner = conn
			} else {
				select {
				case s.refused <- started:
				default:
				}
			}
			s.mu.Unlock()
			sendRow(backend, []uint32{pgtype.BoolOID}, boolText(locked))
		case strings.Contains(query.String, "pg_advisory_unlock"):
			s.mu.Lock()
			unlocked := s.owner == conn
			if unlocked {
				s.owner = nil
			}
			s.mu.Unlock()
			sendRow(backend, []uint32{pgtype.BoolOID}, boolText(unlocked))
		default:
			backend.Send(&pgproto3.EmptyQueryResponse{})
		}
		backend.Send(&pgproto3.ReadyForQuery{TxStatus: 'I'})
	}
}

func sendRow(backend *pgproto3.Backend, types []uint32, values ...string) {
	description := &pgproto3.RowDescription{}
	row := &pgproto3.DataRow{}
	for i, value := range values {
		description.Fields = append(description.Fields, pgproto3.FieldDescription{Name: []byte("column" + strconv.Itoa(i)), DataTypeOID: types[i]})
		row.Values = append(row.Values, []byte(value))
	}
	backend.Send(description)
	backend.Send(row)
	backend.Send(&pgproto3.CommandComplete{CommandTag: []byte("SELECT 1")})
}

func boolText(value bool) string {
	if value {
		return "t"
	}
	return "f"
}

// slotURL returns an admin URL of the hosts, in the order in which pgx tries them.
func slotURL(database string, hosts ...string) string {
	return "postgres://fixture@" + strings.Join(hosts, ",") + "/" + database + "?sslmode=disable&default_query_exec_mode=simple_protocol"
}

// closedAddress returns an address that accepts no connection.
func closedAddress(t *testing.T) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := listener.Addr().String()
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	return address
}

func urlServer(t *testing.T, admin string) *server {
	t.Helper()
	srv, err := serverFor(admin)
	if err != nil {
		t.Fatal(err)
	}
	return srv
}

// restart makes new connections report another start time, as another server
// at the same address would.
func (s *slotServer) restart(started int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.started = started
}

func (s *slotServer) held() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.owner != nil
}

// waitSessions waits for the count, because the server notices a closed
// connection asynchronously.
func (s *slotServer) waitSessions(t *testing.T, want int) {
	t.Helper()
	deadline := time.Now().Add(barrierTimeout)
	for {
		s.mu.Lock()
		got := s.sessions
		s.mu.Unlock()
		if got == want {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("sessions of %s = %d, want %d", s.address, got, want)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// acquireServerLater takes the slot of the server that srv reaches for the
// top-level test named root, in its own goroutine because it can wait.
func (f *fixtureTest) acquireServerLater(l *Limiter, root string, srv *server) <-chan bool {
	done := make(chan bool, 1)
	go func() {
		ok := false
		defer func() {
			if v := recover(); v != nil && v != f {
				panic(v)
			}
			done <- ok
		}()
		l.acquireServer(f, root, srv)
		ok = true
	}()
	return done
}

func (f *fixtureTest) acquireServer(t *testing.T, l *Limiter, root string, srv *server) {
	t.Helper()
	if !result(t, f.acquireServerLater(l, root, srv)) {
		t.Fatalf("take a slot: %s", f.message)
	}
}

func assertNoHolds(t *testing.T, l *Limiter) {
	t.Helper()
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.holds) != 0 {
		t.Errorf("holds after the tests = %d, want 0", len(l.holds))
	}
}

func TestFallbackServersHoldOneSlotEach(t *testing.T) {
	t.Parallel()
	l := &Limiter{}
	a, b := newSlotServer(t), newSlotServer(t)
	// Both URLs name the same first host, which answers no connection.
	unreachable := closedAddress(t)
	// The fake servers differ only by their start time.
	b.restart(2)
	first, second := &fixtureTest{TB: t}, &fixtureTest{TB: t}
	first.acquireServer(t, l, "root", urlServer(t, slotURL("one", unreachable, a.address)))
	second.acquireServer(t, l, "root", urlServer(t, slotURL("one", unreachable, b.address)))
	if !a.held() || !b.held() {
		t.Fatalf("held slots = %v on the first server and %v on the second, want both", a.held(), b.held())
	}
	// Each slot is held until the last fixture on its own server ends.
	second.end()
	if !a.held() || b.held() {
		t.Fatalf("held slots after the second fixture = %v and %v, want the first only", a.held(), b.held())
	}
	first.end()
	if a.held() {
		t.Fatal("the slot of the first server is held after its fixture")
	}
	assertNoHolds(t, l)
}

func TestAddressesOfOneServerShareItsSlot(t *testing.T) {
	t.Parallel()
	l := &Limiter{}
	a := newSlotServer(t)
	_, port, err := net.SplitHostPort(a.address)
	if err != nil {
		t.Fatal(err)
	}
	test := &fixtureTest{TB: t}
	// The server has one slot, so a second slot of this test would block it.
	for _, admin := range []string{
		slotURL("one", a.address),
		slotURL("two", "localhost:"+port),
		slotURL("three", closedAddress(t), a.address),
		slotURL("one", a.address),
	} {
		test.acquireServer(t, l, "root", urlServer(t, admin))
	}
	if !a.held() {
		t.Fatal("no slot is held")
	}
	// Callers that share the slot keep no slot connection.
	a.waitSessions(t, 1)
	test.end()
	if a.held() {
		t.Fatal("the slot is held after the fixtures")
	}
	a.waitSessions(t, 0)
	assertNoHolds(t, l)
}

func TestWaitIdentifiesAServerThatChanged(t *testing.T) {
	t.Parallel()
	l := &Limiter{}
	a := newSlotServer(t)
	holder, waiter := &fixtureTest{TB: t}, &fixtureTest{TB: t}
	holder.acquireServer(t, l, "holder", urlServer(t, slotURL("one", a.address)))
	done := waiter.acquireServerLater(l, "root", urlServer(t, slotURL("two", a.address)))
	awaitRefusal := func(started int) {
		t.Helper()
		deadline := time.After(barrierTimeout)
		for {
			select {
			case got := <-a.refused:
				if got == started {
					return
				}
			case <-deadline:
				t.Fatalf("no connection of the server started at %d waited", started)
			}
		}
	}
	awaitRefusal(1)
	// The next connection of the waiter reaches another server, as a later
	// host of a host list can be.
	a.restart(2)
	awaitRefusal(2)
	holder.end()
	if !result(t, done) {
		t.Fatalf("wait for the freed slot failed: %s", waiter.message)
	}
	l.mu.Lock()
	_, rekeyed := l.holds[holdKey{root: "root", server: "7/2"}]
	l.mu.Unlock()
	if !rekeyed {
		t.Error("the slot is not held for the server that the connection reached")
	}
	waiter.end()
	assertNoHolds(t, l)
}

func TestWaitToReachAnotherServerHasALimit(t *testing.T) {
	t.Parallel()
	l := &Limiter{waitLimit: 100 * time.Millisecond}
	a := newSlotServer(t)
	full := rejectingServer(t, tooManyConnections, func() {})
	test := &fixtureTest{TB: t}
	test.acquireServer(t, l, "root", urlServer(t, slotURL("one", a.address)))
	if result(t, test.acquireServerLater(l, "root", urlServer(t, slotURL("one", full)))) {
		t.Fatal("a full server gave a slot")
	}
	assertCrossServerFailure(t, test, a.address)
	test.end()
	assertNoHolds(t, l)
}

// TestOneDatabaseServerHasOneIdentity checks the identity query on a real
// server.
func TestOneDatabaseServerHasOneIdentity(t *testing.T) {
	t.Parallel()
	admin := adminURL(t)
	namespace := rand.Int32()
	process := func(change func(*pgxpool.Config)) *server {
		t.Helper()
		config, err := pgxpool.ParseConfig(admin)
		if err != nil {
			t.Fatal("invalid admin database URL")
		}
		change(config)
		return &server{config: config.ConnConfig, namespace: namespace, slotCount: 1, held: map[int32]bool{}, suspect: map[int32]bool{}}
	}
	direct := process(func(*pgxpool.Config) {})
	// Another name for the same host, and a session whose settings change how
	// the server writes times.
	alias := process(func(config *pgxpool.Config) {
		cc := config.ConnConfig
		if cc.RuntimeParams == nil {
			cc.RuntimeParams = map[string]string{}
		}
		cc.RuntimeParams["timezone"] = "Asia/Seoul"
		cc.RuntimeParams["datestyle"] = "German"
		if strings.HasPrefix(cc.Host, "/") {
			return
		}
		host := cc.Host
		cc.Host = "dbtestslot-alias.invalid"
		cc.LookupFunc = func(ctx context.Context, _ string) ([]string, error) {
			return net.DefaultResolver.LookupHost(ctx, host)
		}
		cc.Fallbacks = nil
	})
	l := &Limiter{}
	test := &fixtureTest{TB: t}
	test.acquireServer(t, l, "root", direct)
	test.acquireServer(t, l, "root", alias)
	l.mu.Lock()
	holds := len(l.holds)
	l.mu.Unlock()
	if holds != 1 {
		t.Errorf("slots of one server = %d, want 1", holds)
	}
	test.end()
	assertNoHolds(t, l)
}
