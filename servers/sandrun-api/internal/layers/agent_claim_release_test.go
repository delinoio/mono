// SPDX-License-Identifier: FSL-1.1-ALv2

package layers_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/agent"
	"github.com/delinoio/mono/servers/sandrun-api/internal/agent/cursor"
	"github.com/delinoio/mono/servers/sandrun-api/internal/agent/cursor/cursorfake"
	"github.com/delinoio/mono/servers/sandrun-api/internal/app"
	"github.com/delinoio/mono/servers/sandrun-api/internal/db"
	"github.com/delinoio/mono/servers/sandrun-api/internal/layers"
	"github.com/delinoio/mono/servers/sandrun-api/internal/ownsandclient/ownsandfake"
	"github.com/delinoio/mono/servers/sandrun-api/internal/testenv"
)

func TestCursorExpiryClaimReleaseStopsWithLease(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name       string
		lockSQL    string
		lockRow    bool
		blockedSQL string
		vendorDone bool
		// expireFirst expires the request before the lock exists. The claim
		// poller reads agent_claims all the time. If the lock came first, its
		// reads would wait for it and could hold every connection of a pool
		// with one or two connections, so the expiry could never commit.
		// The vendor release stays parked, so the claim is still held when
		// the lock arrives. The test then releases the parked call with HTTP
		// 503 and pauses the next lookup of ended claims at its connection
		// (see endedClaimLookupGate), so the waiter that it observes is that
		// lookup and not a startup check.
		expireFirst bool
	}{
		{
			name:        "lookup",
			lockSQL:     "LOCK TABLE agent_claims IN ACCESS EXCLUSIVE MODE",
			blockedSQL:  releaseLookupPredicate,
			expireFirst: true,
		},
		{
			name:       "settlement",
			lockSQL:    "SELECT 1 FROM agent_claims WHERE request_id = $1 FOR UPDATE",
			lockRow:    true,
			blockedSQL: "UPDATE agent_claims SET state",
			vendorDone: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			fake := cursorfake.New(t, cursorKey, "sandrun-pool")
			baseURL, parked := fake.Server.URL, make(chan struct{})
			var opts []testenv.Option
			var gate *endedClaimLookupGate
			var failFirstClaim func()
			if tc.expireFirst {
				baseURL, failFirstClaim = parkFirstClaimFailure(t, fake, parked)
				gate = newEndedClaimLookupGate(t.Context().Done())
				opts = append(opts, testenv.WithQueryTracer(t, gate))
			}
			w := startCursorWorldWithOptions(t, sandrunv1.GuestOs_GUEST_OS_LINUX,
				layers.Options{Cursor: cursor.Options{BaseURL: baseURL, RelistInterval: time.Hour}}, fake, opts...)
			eventually(t, "the Cursor stream", func() bool { return fake.Streams() == 1 })
			w.fake.Update(w.osOrg, func(o *ownsandfake.Org) {
				o.CreateError = connect.NewWireError(connect.CodeUnavailable, errors.New("no capacity"))
			})
			const vendorID = "expiry-during-lease-loss"
			w.cursor.AddRequest(vendorID, true)
			requestID := w.requestBySource(t, vendorID).GetRequestId()
			var args []any
			if tc.lockRow {
				args = append(args, requestID)
			}
			// The lock holder and the EXPIRED check stay off the application pool.
			// A claim worker that waits for the lock keeps a pool connection, so a
			// pool of one or two connections could not serve a holder or a
			// GetRequest call at the same time.
			var holder heldTx
			var waiterPID int32
			if tc.expireFirst {
				w.env.Clock.Advance(time.Hour)
				w.l.Engine.Kick(w.org.ID)
				select {
				case <-parked:
				case <-time.After(lockWaitTimeout):
					t.Fatal("the vendor release did not start after the expiry")
				}
				waitForQueueExpiryOutsidePool(t, w.env, requestID)
				// The parked call keeps the first release round from looking
				// at the claim again. Arm the gate, then let the call fail with
				// HTTP 503, which leaves the claim held. The next round of the
				// poller looks up the ended claims, and the gate stops that
				// query on its application connection before pgx sends it.
				gate.arm()
				failFirstClaim()
				var lookupPID int32
				select {
				case lookupPID = <-gate.reached:
				case <-time.After(lockWaitTimeout):
					t.Fatal("the lookup of ended claims did not reach its connection after the vendor release failed")
				}
				// The lock exists only now, so the stopped query cannot have
				// started before it. Open the gate afterwards, so that the
				// lookup is the query that waits for the lock.
				holder = holdTxOutsidePool(t, w.env, tc.lockSQL, args...)
				gate.open()
				waiterPID = waitForLockWaiter(t, w.env, lockWait{blockerPID: holder.pid, waiterPID: lookupPID, query: tc.blockedSQL})
			} else {
				holder = holdTxOutsidePool(t, w.env, tc.lockSQL, args...)
				w.env.Clock.Advance(time.Hour)
				w.l.Engine.Kick(w.org.ID)
				waiterPID = waitForLockWaiter(t, w.env, lockWait{blockerPID: holder.pid, query: tc.blockedSQL})
				waitForQueueExpiryOutsidePool(t, w.env, requestID)
			}
			if _, ok := w.cursor.Failed(vendorID); ok != tc.vendorDone {
				t.Fatalf("Cursor confirmed release = %v, want %v", ok, tc.vendorDone)
			}

			done := make(chan struct{})
			go func() {
				w.env.Stop()
				close(done)
			}()
			select {
			case <-done:
			case <-time.After(lockWaitTimeout):
				t.Fatal("SandRun did not stop while the claim operation was blocked")
			}
			// pgx sends cancellation asynchronously. Keep the lock held
			// until PostgreSQL stops waiting, so the update cannot run.
			// A failed observation ends the test with the holder still open, and
			// its rollback cleanup releases the lock.
			eventuallyCtx(t, "PostgreSQL to stop waiting for the claim lock", func(ctx context.Context) (bool, error) {
				var blocked bool
				err := w.env.DB.Pool.QueryRow(ctx, "SELECT $1 = ANY(pg_blocking_pids($2))", holder.pid, waiterPID).Scan(&blocked)
				return !blocked, err
			})
			holder.commit()

			ctx := t.Context()
			claim, err := w.l.Agents.Claim(ctx, requestID)
			if err != nil || claim.State != agent.ClaimHeld {
				t.Fatalf("claim after lease shutdown = %+v, %v, want held", claim, err)
			}
			successor := w.startSuccessor(t)
			eventuallyCtx(t, "the next lease to release the claim", func(ctx context.Context) (bool, error) {
				if !successor.App.Lease.Held() {
					return false, nil
				}
				return claimObservation(w.l.Agents, requestID, func(claim *agent.Claim) bool {
					return claim.State == agent.ClaimReleased
				})(ctx)
			})
			response, err := successor.User(w.org.Owner).Work.GetRequest(ctx, connect.NewRequest(&sandrunv1.GetRequestRequest{
				OrganizationId: w.org.ID, RequestId: requestID,
			}))
			if err != nil {
				t.Fatal(err)
			}
			assertQueueExpiry(t, response.Msg.GetRequest())
			t.Logf("SandRun stopped with the PostgreSQL %s lock held. The successor released the held claim and kept the request expired.", tc.name)
		})
	}
}

// parkFirstClaimFailure returns the base URL of a proxy to fake that parks the
// first request that reports a claim failure to the vendor until its caller
// gives up, the test ends or the returned function runs. It closes parked
// when that request arrives. The function answers the parked request with
// HTTP 503, which leaves the claim held, and does nothing when called again.
// Later requests pass.
func parkFirstClaimFailure(t *testing.T, fake *cursorfake.Fake, parked chan<- struct{}) (string, func()) {
	t.Helper()
	var first atomic.Bool
	testEnded, fail := make(chan struct{}), make(chan struct{})
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/fail") && first.CompareAndSwap(false, true) {
			close(parked)
			select {
			case <-fail:
				http.Error(w, "temporarily unavailable", http.StatusServiceUnavailable)
			case <-r.Context().Done():
			case <-testEnded:
			}
			return
		}
		fake.Server.Config.Handler.ServeHTTP(w, r)
	}))
	t.Cleanup(func() {
		fake.DropStreams()
		close(testEnded)
		proxy.Close()
	})
	return proxy.URL, sync.OnceFunc(func() { close(fail) })
}

// releaseLookupPredicate is the part of the ended-claim lookup (releaseEnded
// in the agent package) that no other claim query has. The startup checks and
// the other lookups share the join of agent_claims and requests, so the join
// alone does not identify the lookup that releases ended claims.
const releaseLookupPredicate = "NOT (r.state = ANY($1))"

// endedClaimLookupGate stops the next lookup of ended claims after arm at its
// application connection, before pgx sends the statement, and reports the
// PostgreSQL backend PID of that connection. It is a pgx query tracer (see
// testenv.WithQueryTracer). The lookup is the query that the claim poller
// sends to release the claims of ended requests. Because the gate reports the
// PID before any lock exists, the test can take its lock after it knows which
// backend runs the lookup, and then require that backend to wait.
//
// The gate holds the query until open, until the query context ends, until
// done closes or until lockWaitTimeout passes, so a failed test cannot leave
// the poller stopped. It stops one query: later lookups pass.
type endedClaimLookupGate struct {
	armed atomic.Bool
	// reached receives the backend PID of the stopped lookup.
	reached chan int32
	release chan struct{}
	once    sync.Once
	done    <-chan struct{}
}

func newEndedClaimLookupGate(done <-chan struct{}) *endedClaimLookupGate {
	return &endedClaimLookupGate{reached: make(chan int32, 1), release: make(chan struct{}), done: done}
}

// arm makes the gate stop the next lookup of ended claims.
func (g *endedClaimLookupGate) arm() { g.armed.Store(true) }

// open lets the stopped lookup, and every later one, go on.
func (g *endedClaimLookupGate) open() { g.once.Do(func() { close(g.release) }) }

func (g *endedClaimLookupGate) TraceQueryStart(ctx context.Context, conn *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	if !strings.Contains(data.SQL, "FROM agent_claims c JOIN requests r") || !strings.Contains(data.SQL, releaseLookupPredicate) ||
		!g.armed.CompareAndSwap(true, false) {
		return ctx
	}
	g.reached <- int32(conn.PgConn().PID())
	timeout := time.NewTimer(lockWaitTimeout)
	defer timeout.Stop()
	select {
	case <-g.release:
	case <-ctx.Done():
	case <-g.done:
	case <-timeout.C:
	}
	return ctx
}

func (g *endedClaimLookupGate) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

// waitForQueueExpiryOutsidePool waits until the request has expired from its
// queue, like assertQueueExpiry, but reads the row on a fixture connection.
// A blocked claim worker can hold an application pool connection, so the
// check must not need one. A GetRequest RPC could wait for it until the
// lock is released, which this test does only after the worker stopped.
func waitForQueueExpiryOutsidePool(t *testing.T, env *testenv.Env, requestID string) {
	t.Helper()
	conn, closeConn := openLockFixtureConn(t, t.Context(), env, "request reader")
	t.Cleanup(closeConn)
	var state, endReason, startAttempts int16
	var runnerID string
	eventuallyCtx(t, "request "+sandrunv1.RequestState_REQUEST_STATE_EXPIRED.String(), func(ctx context.Context) (bool, error) {
		err := conn.QueryRow(ctx, "SELECT state, end_reason, start_attempts, COALESCE(runner_id::text, '') FROM requests WHERE request_id = $1",
			requestID).Scan(&state, &endReason, &startAttempts, &runnerID)
		return state == int16(sandrunv1.RequestState_REQUEST_STATE_EXPIRED), err
	})
	if endReason != int16(sandrunv1.RequestEndReason_REQUEST_END_REASON_MAX_QUEUE_WAIT) || startAttempts != 0 || runnerID != "" {
		t.Fatalf("request after queue expiry: state %d, end reason %d, start attempts %d, runner %q",
			state, endReason, startAttempts, runnerID)
	}
}

func TestCursorCanceledRPCCleansUpCommittedClaim(t *testing.T) {
	t.Parallel()
	// The scenario deadline starts after the fixture world and the initial
	// claim, which wait on a database slot and the dispatcher under their own
	// bounds, so setup time does not consume it. The tracer gate follows the
	// test context, so cleanup releases the held handler if the scenario
	// fails. The world runs no automatic claim round: the claim poller would
	// otherwise release the committed claim and satisfy the same assertions
	// without the handler's own cleanup.
	tracer := &cancelRequestCommitTracer{reached: make(chan struct{}), serverCanceled: make(chan struct{}), testDone: t.Context().Done()}
	w := newQueuedCursorWorldWithoutClaimPolling(t, func(o *app.Options) {
		cfg := o.DB.Pool.Config()
		cfg.ConnConfig.Tracer = tracer
		pool, err := pgxpool.NewWithConfig(t.Context(), cfg)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(pool.Close)
		o.DB = &db.DB{Pool: pool}
	})
	const vendorID = "cancel-rpc-after-commit"
	requestID := w.queueCursorClaim(t, vendorID)

	ctx, cancel := context.WithTimeout(t.Context(), lockWaitTimeout)
	defer cancel()
	rpcCtx, cancelRPC := context.WithCancel(ctx)
	defer cancelRPC()
	result := make(chan error, 1)
	go func() {
		_, err := w.env.User(w.org.Admin).Work.CancelRequest(rpcCtx, connect.NewRequest(&sandrunv1.CancelRequestRequest{
			OrganizationId: w.org.ID, RequestId: requestID,
		}))
		result <- err
	}()
	select {
	case <-tracer.reached:
	case <-ctx.Done():
		t.Fatal("CancelRequest did not commit")
	}
	// The handler holds the commit: nothing has released the claim yet.
	if got := w.cursor.FailAttempts(vendorID); got != 0 {
		t.Fatalf("Cursor fail attempts = %d at the commit gate, want 0", got)
	}
	cancelRPC()
	// The gate stays closed until the server side of the RPC observed the
	// cancellation, so the handler's cleanup must run on its own budget.
	select {
	case <-tracer.serverCanceled:
	case <-ctx.Done():
		t.Fatal("the server did not observe the RPC cancellation at the commit gate")
	}
	select {
	case err := <-result:
		if connect.CodeOf(err) != connect.CodeCanceled {
			t.Fatalf("CancelRequest = %v, want canceled", err)
		}
	case <-ctx.Done():
		t.Fatal("CancelRequest did not return")
	}
	eventually(t, "the canceled RPC to settle the claim", func() bool {
		claim, err := w.l.Agents.Claim(ctx, requestID)
		return err == nil && claim.State == agent.ClaimReleased
	})
	if got := w.request(t, requestID).GetEndReason(); got != sandrunv1.RequestEndReason_REQUEST_END_REASON_CANCELED_BY_USER {
		t.Fatalf("request end reason = %v, want CANCELED_BY_USER", got)
	}
	if got := w.cursor.FailAttempts(vendorID); got != 1 {
		t.Fatalf("Cursor fail attempts = %d, want 1", got)
	}
	t.Log("CancelRequest committed, then settled its claim after the client canceled.")
}

type cancelRequestCommitTracer struct {
	conn    atomic.Pointer[pgx.Conn]
	reached chan struct{}
	// serverCanceled closes when the held query context ended, which means
	// that the server side of the RPC observed the client's cancellation.
	// The test deadline releases the gate without closing it.
	serverCanceled chan struct{}
	testDone       <-chan struct{}
}

func (g *cancelRequestCommitTracer) TraceQueryStart(ctx context.Context, conn *pgx.Conn, q pgx.TraceQueryStartData) context.Context {
	if strings.HasPrefix(q.SQL, "UPDATE requests SET state") && q.Args[1] == int16(canceledRequest) {
		g.conn.Store(conn)
	}
	return ctx
}

func (g *cancelRequestCommitTracer) TraceQueryEnd(ctx context.Context, conn *pgx.Conn, q pgx.TraceQueryEndData) {
	if q.CommandTag.String() != "COMMIT" || !g.conn.CompareAndSwap(conn, nil) {
		return
	}
	close(g.reached)
	// PostgreSQL has committed. Keep the handler at the commit boundary until
	// the HTTP server observes cancellation.
	select {
	case <-ctx.Done():
		close(g.serverCanceled)
	case <-g.testDone:
	}
}
