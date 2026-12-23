// SPDX-License-Identifier: FSL-1.1-ALv2

package dbtestslot

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"net"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgproto3"
	"github.com/jackc/pgx/v5/pgxpool"
)

// rejectingServer accepts Postgres connections and rejects each of them with a
// FATAL error of the given SQLSTATE, as a server without a free connection
// does. It returns its address and calls rejected before each rejection.
func rejectingServer(t *testing.T, code string, rejected func()) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go rejectConnection(conn, code, rejected)
		}
	}()
	return listener.Addr().String()
}

func rejectConnection(conn net.Conn, code string, rejected func()) {
	defer func() { _ = conn.Close() }()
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
	rejected()
	backend.Send(&pgproto3.ErrorResponse{Severity: "FATAL", SeverityUnlocalized: "FATAL", Code: code, Message: "rejected"})
	_ = backend.Flush()
}

func newRejectedServer(t *testing.T, code string, rejected func()) *server {
	t.Helper()
	config, err := pgx.ParseConfig("postgres://fixture@" + rejectingServer(t, code, rejected) + "/postgres?sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	return &server{config: config, namespace: lockNamespace, held: map[int32]bool{}, suspect: map[int32]bool{}}
}

func TestFullServerIsTriedAgainUntilTheWaitEnds(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var attempts atomic.Int32
	s := newRejectedServer(t, tooManyConnections, func() {
		if attempts.Add(1) == 3 {
			cancel()
		}
	})
	if _, err := s.lock(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("lock on a full server = %v, want the canceled error", err)
	}
	if got := attempts.Load(); got != 3 {
		t.Fatalf("connection attempts = %d, want 3", got)
	}
	if s.conn != nil {
		t.Fatal("a rejected connection was kept")
	}
}

func TestOtherConnectionRejectionFailsTheWait(t *testing.T) {
	t.Parallel()
	var attempts atomic.Int32
	// invalid_authorization_specification
	s := newRejectedServer(t, "28000", func() { attempts.Add(1) })
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	_, err := s.lock(ctx)
	if err == nil || errors.Is(err, errServerFull) || ctx.Err() != nil {
		t.Fatalf("lock on a rejecting server = %v, want the connection error", err)
	}
	if got := attempts.Load(); got != 1 {
		t.Fatalf("connection attempts = %d, want 1", got)
	}
}

// closingServer ends each connection without an answer, as an overflowing
// listen queue does. It returns its address and calls closed for each one.
func closingServer(t *testing.T, closed func()) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			closed()
			_ = conn.Close()
		}
	}()
	return listener.Addr().String()
}

func TestUnansweredConnectionsFailTheWaitAfterTheLimit(t *testing.T) {
	t.Parallel()
	var attempts atomic.Int32
	config, err := pgx.ParseConfig("postgres://fixture@" + closingServer(t, func() { attempts.Add(1) }) + "/postgres?sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	s := &server{config: config, namespace: lockNamespace, held: map[int32]bool{}, suspect: map[int32]bool{}}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	if _, err := s.lock(ctx); !errors.Is(err, errSlotConnect) || ctx.Err() != nil {
		t.Fatalf("lock without an answer = %v, want the connection error", err)
	}
	if got := attempts.Load(); got != maxUnansweredConnects {
		t.Fatalf("connection attempts = %d, want %d", got, maxUnansweredConnects)
	}
}

func TestWaiterConnectsAfterUnansweredAndRejectedConnections(t *testing.T) {
	t.Parallel()
	admin := adminURL(t)
	config, err := pgxpool.ParseConfig(admin)
	if err != nil {
		t.Fatal("invalid admin database URL")
	}
	var dials, unanswered, rejections atomic.Int32
	closing := closingServer(t, func() { unanswered.Add(1) })
	full := rejectingServer(t, tooManyConnections, func() { rejections.Add(1) })
	cc := config.ConnConfig.Copy()
	dial := cc.DialFunc
	// The first connection gets no answer and the second reaches a full server.
	cc.DialFunc = func(ctx context.Context, network, address string) (net.Conn, error) {
		switch dials.Add(1) {
		case 1:
			return dial(ctx, "tcp", closing)
		case 2:
			return dial(ctx, "tcp", full)
		default:
			return dial(ctx, network, address)
		}
	}
	// TLS negotiation with the two fake servers would end both without an
	// answer.
	if cc.TLSConfig != nil {
		t.Skip("the test database requires TLS")
	}
	// The fallback attempts of one connection would count as more dials.
	cc.Fallbacks = nil
	s := &server{config: cc, namespace: rand.Int32(), slotCount: 1, held: map[int32]bool{}, suspect: map[int32]bool{}}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	release, err := s.lock(ctx)
	if err != nil {
		t.Fatalf("lock after the failed connections: %v", err)
	}
	release()
	if unanswered.Load() != 1 || rejections.Load() != 1 {
		t.Fatalf("unanswered and rejected connections = %d and %d, want 1 and 1", unanswered.Load(), rejections.Load())
	}
}

// sessions counts the sessions on the server that have the application name.
func sessions(t *testing.T, probe *pgx.Conn, name string) int {
	t.Helper()
	var n int
	if err := probe.QueryRow(t.Context(), "SELECT count(*) FROM pg_stat_activity WHERE application_name = $1", name).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// waitSessions waits for the count, because the server ends the backend of a
// closed connection asynchronously.
func waitSessions(t *testing.T, probe *pgx.Conn, name string, want int) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		got := sessions(t, probe, name)
		if got == want {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("sessions of %s = %d, want %d", name, got, want)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestOnlyProcessesThatHoldASlotKeepASession(t *testing.T) {
	t.Parallel()
	admin := adminURL(t)
	namespace := rand.Int32()
	// newProcess stands in for one test process with its own session name.
	newProcess := func(name string) *server {
		config, err := pgxpool.ParseConfig(admin)
		if err != nil {
			t.Fatal("invalid admin database URL")
		}
		cc := config.ConnConfig.Copy()
		if cc.RuntimeParams == nil {
			cc.RuntimeParams = map[string]string{}
		}
		cc.RuntimeParams["application_name"] = name
		s := &server{config: cc, namespace: namespace, slotCount: 1, held: map[int32]bool{}, suspect: map[int32]bool{}}
		t.Cleanup(func() {
			s.mu.Lock()
			defer s.mu.Unlock()
			if s.conn != nil {
				s.closeLocked()
			}
		})
		return s
	}
	holderName := fmt.Sprintf("dbtestslot_holder_%d", namespace)
	waiterName := fmt.Sprintf("dbtestslot_waiter_%d", namespace)
	holder, waiter := newProcess(holderName), newProcess(waiterName)
	probeConfig, err := pgxpool.ParseConfig(admin)
	if err != nil {
		t.Fatal("invalid admin database URL")
	}
	probeConfig.ConnConfig.Database = CoordinationDatabase
	probe, err := pgx.ConnectConfig(t.Context(), probeConfig.ConnConfig)
	if err != nil {
		t.Fatal("connect the probe session failed")
	}
	t.Cleanup(func() { _ = probe.Close(context.Background()) })

	release, err := holder.lock(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	waitSessions(t, probe, holderName, 1)

	// A round that takes no slot ends the session of the waiter.
	if _, _, ok, err := waiter.tryLock(t.Context(), ""); err != nil || ok {
		t.Fatalf("tryLock with the slot taken = ok %v, err %v; want no slot", ok, err)
	}
	if waiter.connected() {
		t.Fatal("the waiter kept its session after a round without a slot")
	}
	waitSessions(t, probe, waiterName, 0)

	// The waiter still gets the slot once it is free.
	got := make(chan error, 1)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	var releaseWaiter func()
	go func() {
		release, err := waiter.lock(ctx)
		releaseWaiter = release
		got <- err
	}()
	release()
	// An idle process keeps no session either.
	if holder.connected() {
		t.Fatal("the holder kept its session after its last release")
	}
	waitSessions(t, probe, holderName, 0)
	if err := <-got; err != nil {
		t.Fatalf("wait for the freed slot: %v", err)
	}
	waitSessions(t, probe, waiterName, 1)
	releaseWaiter()
	waitSessions(t, probe, waiterName, 0)
}
