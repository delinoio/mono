// SPDX-License-Identifier: FSL-1.1-ALv2

package layers_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/agent"
	"github.com/delinoio/mono/servers/sandrun-api/internal/agent/devin"
	"github.com/delinoio/mono/servers/sandrun-api/internal/agent/devin/devinfake"
	"github.com/delinoio/mono/servers/sandrun-api/internal/layers"
	"github.com/delinoio/mono/servers/sandrun-api/internal/testenv"
)

// renewalShareLockTracer records the PostgreSQL backend that took the
// renewal's shared request-row lock. The renewal keeps that lock until its
// transaction ends, so the backend is the blocker that a concurrent
// cancellation on another replica must queue behind.
type renewalShareLockTracer struct {
	holder atomic.Int32
}

type renewalShareLockKey struct{}

func (g *renewalShareLockTracer) TraceQueryStart(ctx context.Context, _ *pgx.Conn, q pgx.TraceQueryStartData) context.Context {
	if strings.HasSuffix(q.SQL, "FROM requests WHERE request_id = $1 FOR SHARE") {
		return context.WithValue(ctx, renewalShareLockKey{}, true)
	}
	return ctx
}

func (g *renewalShareLockTracer) TraceQueryEnd(ctx context.Context, conn *pgx.Conn, q pgx.TraceQueryEndData) {
	// The end callback runs once the lock is granted, so the recorded backend
	// holds it. Only the renewal of this world takes the share lock.
	if q.Err == nil && ctx.Value(renewalShareLockKey{}) != nil {
		g.holder.Store(int32(conn.PgConn().PID()))
	}
}

// TestDevinRenewalRacesCancellationOnAnotherReplica stages a cancellation on a
// replica without the watcher lease while the lease holder's renewal call is
// in flight. The in-process vendor request lock does not order the two
// replicas, so the database must: the final vendor claim and the stored claim
// state must agree, and a released stored claim must never hide an active
// vendor claim.
func TestDevinRenewalRacesCancellationOnAnotherReplica(t *testing.T) {
	t.Parallel()
	const sid = "ses-renew-cancel"
	fake := devinfake.New(t, devinAPIToken, "sandrun-outpost")
	var claimCalls, releaseCalls atomic.Int32
	claimStarted, claimGate := make(chan struct{}), make(chan struct{})
	releaseServed, releaseGate := make(chan struct{}), make(chan struct{})
	openClaim, openRelease := sync.OnceFunc(func() { close(claimGate) }), sync.OnceFunc(func() { close(releaseGate) })
	defer openClaim()
	defer openRelease()
	serveReleased := sync.OnceFunc(func() { close(releaseServed) })
	vendor := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/"+sid+"/claim") && claimCalls.Add(1) == 2:
			// The renewal call: hold it, then let the vendor accept it.
			close(claimStarted)
			select {
			case <-claimGate:
			case <-r.Context().Done():
				return
			}
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/"+sid+"/release") && releaseCalls.Add(1) > 1:
			// Keep the periodic release of ended requests from repairing the
			// outcome before the cancellation's own release returns.
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/"+sid+"/release"):
			// The cancellation's release: the vendor applies it at once, but
			// the response reaches SandRun only after the renewal settled.
			rec := httptest.NewRecorder()
			fake.Server.Config.Handler.ServeHTTP(rec, r)
			serveReleased()
			select {
			case <-releaseGate:
			case <-r.Context().Done():
				return
			}
			for k, v := range rec.Header() {
				w.Header()[k] = v
			}
			w.WriteHeader(rec.Code)
			_, _ = w.Write(rec.Body.Bytes())
			return
		}
		fake.Server.Config.Handler.ServeHTTP(w, r)
	}))
	t.Cleanup(vendor.Close)
	timing := fastAgentTiming()
	timing.SyncInterval = 4 * time.Second
	renewalLock := &renewalShareLockTracer{}
	w := createDevinWorldWithOptions(t, sandrunv1.GuestOs_GUEST_OS_LINUX, fake,
		layers.Options{AgentTiming: timing, Devin: devin.Options{BaseURL: vendor.URL}},
		testenv.WithQueryTracer(t, renewalLock))
	w.full()
	replica := w.env.NewReplica(t, testenv.WithLayerOptions(layers.Options{
		OwnSand: w.fake, Devin: devin.Options{BaseURL: vendor.URL},
	}, &layers.Layers{}))
	eventually(t, "the original instance to start the Devin watch", func() bool {
		return w.env.App.Lease.Held() && !replica.App.Lease.Held() && fake.Streams() == 1
	})
	fake.AddSession(sid, true)
	req := w.requestBySource(t, sid)
	workerID := "sandrun-" + req.GetRequestId()
	fake.ExpireClaim(sid)
	select {
	case <-claimStarted:
	case <-time.After(15 * time.Second):
		t.Fatal("the renewal call did not start")
	}

	renewalPID := renewalLock.holder.Load()
	if renewalPID == 0 {
		t.Fatal("the renewal did not take its shared request lock before the vendor call")
	}
	// A cancellation that returns, or a vendor release that is served, before
	// the lock wait shows that the database did not order the two replicas.
	// Either ends the wait below at once instead of after its timeout.
	early := make(chan error, 2)
	canceled := make(chan error, 1)
	go func() {
		_, err := replica.User(w.org.Admin).Work.CancelRequest(t.Context(), connect.NewRequest(&sandrunv1.CancelRequestRequest{
			OrganizationId: w.org.ID, RequestId: req.GetRequestId(),
		}))
		canceled <- err
		early <- fmt.Errorf("CancelRequest returned (%v) while the renewal call was still pending", err)
	}()
	waitDone := make(chan struct{})
	defer close(waitDone)
	go func() {
		select {
		case <-releaseServed:
			early <- errors.New("the vendor served the cancellation's release while the renewal call was still pending")
		case <-waitDone:
		}
	}()
	// Without the database ordering, the cancellation ends the request and
	// releases the vendor claim while the renewal call is still pending. With
	// it, the cancellation's request-row lock waits behind the renewal's
	// shared lock. Observe that wait before the vendor accepts the renewal,
	// so a missing overlap fails here instead of passing serially.
	waitForLockWaiterOrError(t, w.env, lockWait{
		blockerPID: renewalPID, query: "FROM requests WHERE request_id = $1 FOR UPDATE",
	}, early)
	select {
	case <-releaseServed:
		t.Fatal("the vendor served the cancellation's release before the renewal settled")
	default:
	}
	openClaim()
	eventuallyCtx(t, "the renewal to settle", noPendingAdmission(w.env.DB.Pool, w.org.ID))
	openRelease()
	select {
	case err := <-canceled:
		if err != nil {
			t.Fatalf("CancelRequest: %v", err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("CancelRequest did not return")
	}

	eventuallyCtx(t, "the canceled request's claim to be released", claimObservation(w.l.Agents, req.GetRequestId(), func(claim *agent.Claim) bool {
		phase, acceptor := fake.State(sid)
		if phase == "claimed" && acceptor == workerID && claim.State == agent.ClaimReleased {
			t.Fatalf("the stored claim is released while the vendor claim %q is active", acceptor)
		}
		return phase == "pending" && claim.State == agent.ClaimReleased
	}))
	assertNoPendingAdmission(t, w.env, w.org.ID)
	t.Log("A cancellation on another replica raced the renewal. The vendor claim ended and the stored claim is released, with no marker left.")
}

// claimObservation is an eventuallyCtx observation of a stored claim. It reads
// the claim under the observation context and retries a read that fails while
// the observation is active. Once the observation ended, it reports the read
// error, so the wait names the condition that timed out.
func claimObservation(agents *agent.Hub, requestID string, holds func(*agent.Claim) bool) observeCondition {
	return func(ctx context.Context) (bool, error) {
		claim, err := agents.Claim(ctx, requestID)
		if err != nil {
			if ctx.Err() != nil {
				return false, err
			}
			return false, nil
		}
		return holds(claim), nil
	}
}
