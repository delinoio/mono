// SPDX-License-Identifier: FSL-1.1-ALv2

package layers_test

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/agent"
	"github.com/delinoio/mono/servers/sandrun-api/internal/app"
	"github.com/delinoio/mono/servers/sandrun-api/internal/db"
	"github.com/delinoio/mono/servers/sandrun-api/internal/ownsandclient/ownsandfake"
)

func TestCursorExpiryClaimReleaseStopsWithLease(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name       string
		lockSQL    string
		lockRow    bool
		blockedSQL string
		vendorDone bool
	}{
		{
			name:       "lookup",
			lockSQL:    "LOCK TABLE agent_claims IN ACCESS EXCLUSIVE MODE",
			blockedSQL: "FROM agent_claims c JOIN requests r",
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
			w := newCursorWorld(t, sandrunv1.GuestOs_GUEST_OS_LINUX)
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
			holder := holdTx(t, w.env, tc.lockSQL, args...)
			w.env.Clock.Advance(time.Hour)
			w.l.Engine.Kick(w.org.ID)
			waiterPID := waitForLockWaiter(t, w.env, lockWait{blockerPID: holder.pid, query: tc.blockedSQL})

			assertQueueExpiry(t, w.waitRequest(t, requestID, sandrunv1.RequestState_REQUEST_STATE_EXPIRED))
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
			ctx := t.Context()
			eventually(t, "PostgreSQL to stop waiting for the claim lock", func() bool {
				var blocked bool
				err := w.env.DB.Pool.QueryRow(ctx, "SELECT $1 = ANY(pg_blocking_pids($2))", holder.pid, waiterPID).Scan(&blocked)
				if err != nil {
					t.Fatal(err)
				}
				return !blocked
			})
			holder.commit()

			claim, err := w.l.Agents.Claim(ctx, requestID)
			if err != nil || claim.State != agent.ClaimHeld {
				t.Fatalf("claim after lease shutdown = %+v, %v, want held", claim, err)
			}
			successor := w.startSuccessor(t)
			eventually(t, "the next lease to release the claim", func() bool {
				claim, err := w.l.Agents.Claim(ctx, requestID)
				return successor.App.Lease.Held() && err == nil && claim.State == agent.ClaimReleased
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

func TestCursorCanceledRPCCleansUpCommittedClaim(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), lockWaitTimeout)
	defer cancel()
	tracer := &cancelRequestCommitTracer{reached: make(chan struct{}), testDone: ctx.Done()}
	w := newQueuedCursorWorld(t, func(o *app.Options) {
		cfg := o.DB.Pool.Config()
		cfg.ConnConfig.Tracer = tracer
		pool, err := pgxpool.NewWithConfig(ctx, cfg)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(pool.Close)
		o.DB = &db.DB{Pool: pool}
	})
	const vendorID = "cancel-rpc-after-commit"
	requestID := w.queueCursorClaim(t, vendorID)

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
	cancelRPC()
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
	conn     atomic.Pointer[pgx.Conn]
	reached  chan struct{}
	testDone <-chan struct{}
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
	case <-g.testDone:
	}
}
