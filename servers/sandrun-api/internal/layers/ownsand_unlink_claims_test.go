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
	"github.com/delinoio/mono/servers/sandrun-api/internal/agent/claude/claudefake"
	"github.com/delinoio/mono/servers/sandrun-api/internal/agent/cursor"
	"github.com/delinoio/mono/servers/sandrun-api/internal/agent/cursor/cursorfake"
	"github.com/delinoio/mono/servers/sandrun-api/internal/agent/devin"
	"github.com/delinoio/mono/servers/sandrun-api/internal/agent/devin/devinfake"
	"github.com/delinoio/mono/servers/sandrun-api/internal/app"
	"github.com/delinoio/mono/servers/sandrun-api/internal/db"
	"github.com/delinoio/mono/servers/sandrun-api/internal/layers"
	"github.com/delinoio/mono/servers/sandrun-api/internal/ownsandclient/ownsandfake"
	"github.com/delinoio/mono/servers/sandrun-api/internal/testenv"
)

const (
	queuedRequest   = sandrunv1.RequestState_REQUEST_STATE_QUEUED
	canceledRequest = sandrunv1.RequestState_REQUEST_STATE_CANCELED
	linkRemoved     = sandrunv1.RequestEndReason_REQUEST_END_REASON_INTEGRATION_REMOVED
)

func TestOwnSandUnlinkDuringCursorAdmission(t *testing.T) {
	t.Parallel()
	for _, change := range []string{"removing", "removed", "replaced"} {
		t.Run(change, func(t *testing.T) {
			tracer := &watchSyncTracer{}
			w := newQueuedCursorWorld(t, tracer.option(t))
			resumeSync := tracer.hold(t)
			const id = "cursor-unlink"
			resumeClaim := make(chan struct{})
			releaseClaim := sync.OnceFunc(func() { close(resumeClaim) })
			defer releaseClaim()
			w.cursor.HoldClaim(id, resumeClaim)
			w.cursor.AddRequest(id, true)
			eventually(t, "the Cursor claim call", func() bool {
				_, calls, _ := w.cursor.WatchCalls()
				return len(calls) == 1
			})

			ctx := t.Context()
			if change == "removing" {
				claim, err := w.l.Links.ClaimRemoval(ctx, w.org.ID, nil)
				if err != nil || !claim.HasLink() {
					t.Fatalf("claim removal: has link = %t, error = %v", claim.HasLink(), err)
				}
				defer w.l.Links.ReleaseRemoval(context.WithoutCancel(ctx), claim)
			} else if err := unlinkOwnSand(ctx, w.env, w.org); err != nil {
				t.Fatal(err)
			}
			if change == "replaced" {
				if _, err := w.setLink(w.org.Admin, w.osOrg, ownsandKey('a')); err != nil {
					t.Fatal(err)
				}
			}

			releaseClaim()
			eventually(t, "release of the acknowledged Cursor claim", func() bool { return w.cursor.Released(id) == 1 })
			if _, held := w.cursor.Claim(id); held {
				t.Fatal("Cursor still holds the unused claim")
			}
			w.assertUnusedWatchClaimCleared(t)
			t.Log("Cursor released the acknowledged claim. No request, claim, or pending admission remained.")

			if change == "replaced" {
				resumeSync()
				// Cursor lists the pending entry again on the replacement watcher.
				if req := w.requestBySource(t, id); req.GetState() != queuedRequest {
					t.Fatalf("request under the new link = %s, want QUEUED", req.GetState())
				}
			}
		})
	}
}

func TestDevinAdmissionDuringOwnSandUnlink(t *testing.T) {
	t.Parallel()
	const id = "devin-unlink"
	fake := devinfake.New(t, devinAPIToken, "sandrun-outpost")
	claimGate := newUnlinkGate()
	var gateOnce sync.Once
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/opbeta/outposts/devins/"+id+"/claim" {
			gateOnce.Do(func() { claimGate.pause(r.Context()) })
		}
		fake.Server.Config.Handler.ServeHTTP(w, r)
	}))
	t.Cleanup(api.Close)
	tracer := &watchSyncTracer{}
	workTiming := testenv.FastWorkTiming()
	workTiming.PassInterval = time.Hour
	w := createDevinWorldWithOptions(t, sandrunv1.GuestOs_GUEST_OS_LINUX, fake, layers.Options{
		Devin: devin.Options{BaseURL: api.URL}, WorkTiming: &workTiming,
	}, tracer.option(t))
	w.full()
	eventually(t, "the Devin watch", func() bool { return fake.Streams() == 1 })
	resumeSync := tracer.hold(t)
	resumeClaim := sync.OnceFunc(func() { close(claimGate.resume) })
	defer resumeClaim()
	fake.AddSession(id, true)
	ctx, cancel := context.WithTimeout(t.Context(), lockWaitTimeout)
	defer cancel()
	claimGate.wait(t, ctx)
	if err := unlinkOwnSand(ctx, w.env, w.org); err != nil {
		t.Fatal(err)
	}
	if _, err := w.setLink(w.org.Admin, w.osOrg, ownsandKey('a')); err != nil {
		t.Fatal(err)
	}
	resumeClaim()
	eventually(t, "release of the acknowledged Devin claim", func() bool { return fake.Releases(id) == 1 })
	if phase, acceptor := fake.State(id); phase != "pending" || acceptor != "" {
		t.Fatalf("Devin claim after release = %q, %q", phase, acceptor)
	}
	w.assertUnusedWatchClaimCleared(t)
	t.Log("Devin released the acknowledged claim without admitting work on the replacement link.")

	// The replacement watcher lists the released session and claims it again.
	resumeSync()
	req := w.requestBySource(t, id)
	w.waitForUnlinkClaimDispatch(t, id, 0)
	if err := unlinkOwnSand(ctx, w.env, w.org); err != nil {
		t.Fatal(err)
	}
	w.assertRequestCanceledByUnlink(t, req.GetRequestId())
	w.assertClaim(t, req.GetRequestId(), agent.ClaimReleased)
	if n := fake.Releases(id); n != 2 {
		t.Fatalf("Devin releases = %d, want one per successful claim", n)
	}
	t.Log("The replacement watcher admitted the session. The next unlink canceled it and released its claim.")
}

func TestOwnSandUnlinkDuringClaudeAdmission(t *testing.T) {
	t.Parallel()
	tracer := &watchSyncTracer{}
	workTiming := testenv.FastWorkTiming()
	workTiming.PassInterval = time.Hour
	profile := agentProfileProto("claude-agents", "", sandrunv1.GuestOs_GUEST_OS_LINUX, time.Hour)
	w := startClaudeWorld(t, profile, 0, layers.Options{WorkTiming: &workTiming}, tracer.option(t))
	w.full()
	proc := w.proc(t)
	resumeSync := tracer.hold(t)
	const orderID = "order_unlink"
	spawn := claudefake.Spawn{OrderID: orderID, SessionID: "session_unlink", WorkOrder: claudeWorkOrder}
	var hooks sync.WaitGroup
	t.Cleanup(hooks.Wait)
	holder := holdTxOn(t, directAdmissionSession(t, w.env.DB).Begin, `SELECT pg_advisory_xact_lock(
		hashtextextended('sandrun.direct-demand:' || $1::uuid::text || ':' || $2::smallint::text || ':' || $3::text, 0))`,
		w.org.ID, int16(sandrunv1.AgentVendor_AGENT_VENDOR_CLAUDE_CODE), orderID)
	// The worker never fails the test. A work-order setup error reaches this
	// goroutine through setupErrs, before the hook could take the lock, and
	// through the result.
	setupErrs := make(chan error, 1)
	done := startClaudeHook(&hooks, setupErrs, func() (int, string, error) { return proc.SpawnErr(spawn) })
	waitForLockWaiterOrError(t, w.env, lockWait{blockerPID: holder.pid, query: "SELECT pg_advisory_xact_lock("}, setupErrs)
	if err := unlinkOwnSand(t.Context(), w.env, w.org); err != nil {
		t.Fatal(err)
	}
	if _, err := w.setLink(w.org.Admin, w.osOrg, ownsandKey('a')); err != nil {
		t.Fatal(err)
	}
	holder.commit()
	if got := claudeHookOutcome(t, done, "the hook from the removed link", setupErrs); got.code != 1 || !strings.Contains(got.message, "OwnSand link") {
		t.Fatalf("stale Claude hook = %+v, want retry due to the missing link", got)
	}
	w.assertNoRequestsOrClaims(t)
	t.Log("The Claude hook from the old orchestrator returned retry and created no request or claim.")

	resumeSync()
	eventually(t, "the replacement Claude orchestrator", func() bool {
		running := w.orch.Running()
		return len(running) == 1 && running[0] != proc
	})
	if code, message := w.proc(t).Spawn(spawn); code != 0 || !strings.Contains(message, "queued") {
		t.Fatalf("replacement Claude hook = %d: %s, want queued", code, message)
	}
	req := w.requestBySource(t, orderID)
	w.waitForUnlinkClaimDispatch(t, orderID, 0)
	if err := unlinkOwnSand(t.Context(), w.env, w.org); err != nil {
		t.Fatal(err)
	}
	w.assertRequestCanceledByUnlink(t, req.GetRequestId())
	t.Log("The replacement orchestrator admitted the order. The next unlink canceled it.")
}

func (w *agentWorld) assertRequestCanceledByUnlink(t *testing.T, requestID string) {
	t.Helper()
	r := w.request(t, requestID)
	if r.GetState() != canceledRequest || r.GetEndReason() != linkRemoved {
		t.Fatalf("request after unlink = %s/%s, want CANCELED/INTEGRATION_REMOVED", r.GetState(), r.GetEndReason())
	}
}

func (w *agentWorld) assertUnusedWatchClaimCleared(t *testing.T) {
	t.Helper()
	eventually(t, "the pending admission to clear", func() bool {
		var pending bool
		err := w.env.DB.Pool.QueryRow(t.Context(), "SELECT EXISTS (SELECT 1 FROM pending_agent_claims WHERE organization_id = $1)", w.org.ID).Scan(&pending)
		if err != nil {
			t.Fatal(err)
		}
		return !pending
	})
	w.assertNoRequestsOrClaims(t)
}

// watchSyncTracer pauses reconciliation while a watcher still has its old
// link ID. The next reconciliation sees the replacement as already active.
type watchSyncTracer struct {
	next atomic.Pointer[unlinkGate]
}

// watchSyncPoolMinConns is the smallest traced pool that keeps database
// capacity available while watchSyncTracer pauses a reconciliation query.
const watchSyncPoolMinConns = 3

func (tr *watchSyncTracer) option(t *testing.T) testenv.Option {
	t.Helper()
	return func(o *app.Options) {
		cfg := o.DB.Pool.Config()
		cfg.ConnConfig.Tracer = tr
		// The paused reconciliation query keeps one pooled connection, and
		// the admission, unlink and link reads of the test still need more.
		// A pool_max_conns of 1 or 2 in the fixture URL would starve them.
		// Keep a higher configured limit.
		cfg.MaxConns = max(cfg.MaxConns, watchSyncPoolMinConns)
		pool, err := pgxpool.NewWithConfig(t.Context(), cfg)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(pool.Close)
		o.DB = &db.DB{Pool: pool}
	}
}

func (tr *watchSyncTracer) hold(t *testing.T) func() {
	t.Helper()
	gate := newUnlinkGate()
	resume := sync.OnceFunc(func() { close(gate.resume) })
	t.Cleanup(resume)
	tr.next.Store(gate)
	ctx, cancel := context.WithTimeout(t.Context(), lockWaitTimeout)
	defer cancel()
	gate.wait(t, ctx)
	return resume
}

func (tr *watchSyncTracer) TraceQueryStart(ctx context.Context, _ *pgx.Conn, q pgx.TraceQueryStartData) context.Context {
	if strings.Contains(q.SQL, "FROM agent_integrations i JOIN ownsand_links l") {
		tr.next.Swap(nil).pause(ctx)
	}
	return ctx
}

func (*watchSyncTracer) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

func TestOwnSandUnlinkWithBoundCursorRunner(t *testing.T) {
	t.Parallel()
	const (
		starting   = sandrunv1.RequestState_REQUEST_STATE_STARTING
		running    = sandrunv1.RequestState_REQUEST_STATE_RUNNING
		failed     = sandrunv1.RequestState_REQUEST_STATE_FAILED
		runnerLost = sandrunv1.RequestEndReason_REQUEST_END_REASON_RUNNER_LOST
		vendorID   = "bound-runner"
	)
	for _, tc := range []struct {
		name       string
		before     sandrunv1.RequestState
		after      sandrunv1.RequestState
		reason     sandrunv1.RequestEndReason
		userDelete bool
	}{
		{name: "unlink queued", before: queuedRequest, after: canceledRequest, reason: linkRemoved},
		{name: "user deletes queued", before: queuedRequest, after: failed, reason: runnerLost, userDelete: true},
		{name: "unlink starting", before: starting, after: failed, reason: runnerLost},
		{name: "unlink running", before: running, after: failed, reason: runnerLost},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newQueuedCursorWorld(t)
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
			defer cancel()
			gate := newUnlinkGate()
			if tc.before == queuedRequest {
				var first atomic.Bool
				first.Store(true)
				// Hold the dispatcher's create call. Let teardown replay it and
				// delete the sandbox while the original call is still pending.
				w.fake.SetCreateHook(func(context.Context) error {
					if first.Swap(false) {
						close(gate.reached)
						<-gate.resume
						return connect.NewError(connect.CodeUnavailable, errors.New("original create response lost"))
					}
					return nil
				})
				defer close(gate.resume)
			}
			w.fake.Update(w.osOrg, func(o *ownsandfake.Org) { o.CreateError = nil })
			w.cursor.AddRequest(vendorID, true)
			id := w.requestBySource(t, vendorID).GetRequestId()
			var runnerID string
			if tc.before == queuedRequest {
				gate.wait(t, ctx)
				if err := w.env.DB.Pool.QueryRow(ctx, "SELECT runner_id::text FROM runners WHERE request_id = $1 AND state = $2",
					id, int16(sandrunv1.RunnerState_RUNNER_STATE_CREATING)).Scan(&runnerID); err != nil {
					t.Fatalf("find the bound creating runner: %v", err)
				}
				w.assertUnlinkClaim(t, id, vendorID, queuedRequest, agent.ClaimHeld, 0)
			} else {
				runnerID = w.waitRequest(t, id, starting).GetRunnerId()
				w.waitRunner(t, runnerID, sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK)
				if tc.before == running {
					w.cursor.Connect("sandrun-" + id)
					w.l.Agents.Poll(ctx)
					w.waitRequest(t, id, running)
				}
			}

			if tc.userDelete {
				if _, err := w.env.User(w.org.Admin).Work.DeleteRunner(ctx, connect.NewRequest(&sandrunv1.DeleteRunnerRequest{
					OrganizationId: w.org.ID, RunnerId: runnerID,
				})); err != nil {
					t.Fatal(err)
				}
			} else if err := unlinkOwnSand(ctx, w.env, w.org); err != nil {
				t.Fatal(err)
			}
			got := w.request(t, id)
			if got.GetState() != tc.after || got.GetEndReason() != tc.reason {
				t.Fatalf("request state/reason = %v/%v, want %v/%v", got.GetState(), got.GetEndReason(), tc.after, tc.reason)
			}
			w.waitRunner(t, runnerID, sandrunv1.RunnerState_RUNNER_STATE_DELETED)
			if len(w.fake.Sandboxes(w.osOrg)) != 1 || w.fake.Active(w.osOrg) != 0 {
				t.Fatal("expected one sandbox to have been created and deleted")
			}
			if tc.after == canceledRequest {
				w.assertUnlinkClaim(t, id, vendorID, canceledRequest, agent.ClaimReleased, 1)
			}
			t.Logf("Request ended as %s/%s. Sandbox cleanup completed.", got.GetState(), got.GetEndReason())
		})
	}
}

// unlinkTracedPoolMinConns is the smallest traced pool that lets
// assertUnlinkClaim read while two unlinks hold their connections at the gates.
const unlinkTracedPoolMinConns = 3

func TestOwnSandUnlinkReleasesItsOwnClaimsAfterCommit(t *testing.T) {
	t.Parallel()
	for _, outcome := range []string{"commit", "rollback"} {
		t.Run(outcome, func(t *testing.T) {
			tracer := &unlinkCommitTracer{}
			w := newQueuedCursorWorld(t, func(o *app.Options) {
				cfg := o.DB.Pool.Config()
				cfg.ConnConfig.Tracer = tracer
				// While the first unlink holds a connection after COMMIT and
				// the second holds one before COMMIT, assertUnlinkClaim still
				// needs a third connection to read. A pool_max_conns of 1 or 2
				// would starve those reads. Keep a higher configured limit.
				cfg.MaxConns = max(cfg.MaxConns, unlinkTracedPoolMinConns)
				pool, err := pgxpool.NewWithConfig(t.Context(), cfg)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(pool.Close)
				o.DB = &db.DB{Pool: pool}
			})
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
			defer cancel()
			pool := w.env.DB.Pool
			removeAsync := func() <-chan error {
				result := make(chan error, 1)
				go func() { result <- unlinkOwnSand(ctx, w.env, w.org) }()
				return result
			}
			receive := func(result <-chan error) error {
				t.Helper()
				select {
				case err := <-result:
					return err
				case <-ctx.Done():
					t.Fatal("unlink did not finish:", ctx.Err())
					return nil
				}
			}

			firstID := w.queueCursorClaim(t, "first")
			firstCommit := newUnlinkGate()
			tracer.next.Store(&unlinkCommitGates{after: firstCommit})
			first := removeAsync()
			firstCommit.wait(t, ctx)
			w.assertUnlinkClaim(t, firstID, "first", canceledRequest, agent.ClaimHeld, 0)

			w.relinkAndWaitForWatch(t)
			secondID := w.queueCursorClaim(t, "second")
			if outcome == "rollback" {
				if _, err := pool.Exec(ctx, `
					CREATE FUNCTION reject_unlink_commit() RETURNS trigger LANGUAGE plpgsql AS $$
					BEGIN
						RAISE EXCEPTION 'injected unlink commit failure';
					END;
					$$;
					CREATE CONSTRAINT TRIGGER reject_unlink_commit
						AFTER DELETE ON ownsand_links DEFERRABLE INITIALLY DEFERRED
						FOR EACH ROW EXECUTE FUNCTION reject_unlink_commit();`); err != nil {
					t.Fatal(err)
				}
			}

			beforeSecondCommit, afterSecondCommit := newUnlinkGate(), newUnlinkGate()
			tracer.next.Store(&unlinkCommitGates{before: beforeSecondCommit, after: afterSecondCommit})
			second := removeAsync()
			beforeSecondCommit.wait(t, ctx)
			w.assertUnlinkClaim(t, secondID, "second", queuedRequest, agent.ClaimHeld, 0)

			close(firstCommit.resume)
			if err := receive(first); err != nil {
				t.Fatal(err)
			}
			if attempts := w.cursor.FailAttempts("second"); attempts != 0 {
				t.Errorf("second unlink produced %d vendor calls before commit, want 0", attempts)
			}
			w.assertUnlinkClaim(t, firstID, "first", canceledRequest, agent.ClaimReleased, 1)
			w.assertUnlinkClaim(t, secondID, "second", queuedRequest, agent.ClaimHeld, 0)
			t.Log("First unlink released its own claim while the second cancellation was still uncommitted.")

			close(beforeSecondCommit.resume)
			if outcome == "rollback" {
				wantCode(t, "second unlink with a failed commit", receive(second), connect.CodeInternal)
				if !strings.Contains(w.env.Logs.String(), "injected unlink commit failure") {
					t.Fatal("PostgreSQL did not report the injected commit failure")
				}
				w.assertUnlinkClaim(t, secondID, "second", queuedRequest, agent.ClaimHeld, 0)
				link, ok, err := w.l.Links.Get(ctx, pool, w.org.ID)
				if err != nil || !ok || !link.Dispatchable() {
					t.Fatalf("link after failed commit = %+v, %v, %v", link, ok, err)
				}
				t.Log("Second unlink rolled back, cleared the removal mark and made no vendor call.")
			} else {
				afterSecondCommit.wait(t, ctx)
				w.assertUnlinkClaim(t, secondID, "second", canceledRequest, agent.ClaimHeld, 0)
				close(afterSecondCommit.resume)
				if err := receive(second); err != nil {
					t.Fatal(err)
				}
				w.assertUnlinkClaim(t, secondID, "second", canceledRequest, agent.ClaimReleased, 1)
				t.Log("Second unlink released its claim after its cancellation became visible.")
			}
		})
	}
}

func TestOwnSandUnlinkClaimReleaseRetries(t *testing.T) {
	t.Parallel()
	w := newQueuedCursorWorld(t)
	const vendorID = "retry"
	id := w.queueCursorClaim(t, vendorID)
	w.cursor.FailClaimCalls(true)
	if err := unlinkOwnSand(t.Context(), w.env, w.org); err != nil {
		t.Fatal(err)
	}
	w.assertUnlinkClaim(t, id, vendorID, canceledRequest, agent.ClaimHeld, 1)
	if _, ok, err := w.l.Links.Get(t.Context(), w.env.DB.Pool, w.org.ID); err != nil || ok {
		t.Fatalf("link still present after failed vendor release: %v, %v", ok, err)
	}

	w.cursor.FailClaimCalls(false)
	w.l.Agents.Poll(t.Context())
	w.assertUnlinkClaim(t, id, vendorID, canceledRequest, agent.ClaimReleased, 2)
	t.Log("Unlink committed while Cursor returned HTTP 503. The next claim poll released the held claim.")
}

func newQueuedCursorWorld(t *testing.T, opts ...testenv.Option) *cursorWorld {
	t.Helper()
	return newQueuedCursorWorldWithClaimPolling(t, true, opts...)
}

// newQueuedCursorWorldWithoutClaimPolling returns a queued Cursor world whose
// lease holder runs no claim round at all, not even the first one right after
// the lease acquisition. Only a test that calls Hub.Poll runs a round. Use it
// when the test must show that the code under test, and not the claim poller,
// released a claim.
func newQueuedCursorWorldWithoutClaimPolling(t *testing.T, opts ...testenv.Option) *cursorWorld {
	t.Helper()
	return newQueuedCursorWorldWithClaimPolling(t, false, opts...)
}

func newQueuedCursorWorldWithClaimPolling(t *testing.T, claimPolling bool, opts ...testenv.Option) *cursorWorld {
	t.Helper()
	fake := cursorfake.New(t, cursorKey, "sandrun-pool")
	timing := fastAgentTiming()
	timing.PollInterval = time.Hour // Keep automatic retries out of the ordering checks.
	timing.DisableClaimPolling = !claimPolling
	workTiming := testenv.FastWorkTiming()
	// Only work changes start dispatcher passes. See queueCursorClaim.
	workTiming.PassInterval = time.Hour
	w := startCursorWorldWithOptions(t, sandrunv1.GuestOs_GUEST_OS_LINUX, layers.Options{
		Cursor: cursor.Options{RelistInterval: time.Hour}, AgentTiming: timing, WorkTiming: &workTiming,
	}, fake, opts...)
	eventually(t, "the Cursor stream", func() bool { return fake.Streams() == 1 })
	w.fake.Update(w.osOrg, func(o *ownsandfake.Org) {
		o.CreateError = connect.NewWireError(connect.CodeUnavailable, errors.New("full"))
	})
	return w
}

// relinkAndWaitForWatch sets a new OwnSand link after an unlink removed the
// old one, and waits until the new Cursor watch session follows its stream.
// The removal stops the watcher, and the new link starts a new session. A
// session lists the pending requests before it opens its stream, and the
// fake sends a `created` event only to open streams. A request that is
// added between the list and the stream is therefore never admitted. So
// wait for the old stream to close before the new link, and for the new
// stream to open before the caller adds a request.
func (w *cursorWorld) relinkAndWaitForWatch(t *testing.T) {
	t.Helper()
	eventually(t, "the Cursor stream to close after the unlink", func() bool { return w.cursor.Streams() == 0 })
	if _, err := w.setLink(w.org.Admin, w.osOrg, ownsandKey('a')); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the Cursor stream of the new link", func() bool { return w.cursor.Streams() == 1 })
}

func (w *cursorWorld) queueCursorClaim(t *testing.T, vendorID string) string {
	t.Helper()
	creates := w.fake.Calls("CreateSandbox")
	w.cursor.AddRequest(vendorID, true)
	id := w.requestBySource(t, vendorID).GetRequestId()
	w.waitForUnlinkClaimDispatch(t, vendorID, creates)
	w.assertUnlinkClaim(t, id, vendorID, queuedRequest, agent.ClaimHeld, 0)
	return id
}

func (w *agentWorld) waitForUnlinkClaimDispatch(t *testing.T, vendorID string, creates int) {
	t.Helper()
	// The first dispatcher pass commits a runner reservation, calls OwnSand
	// and deletes the reservation when OwnSand reports no capacity. Wait
	// until that pass leaves the request queued without a runner. The world
	// has no periodic passes.
	//
	// Read the CreateSandbox count first. Once the fake has counted the
	// call, the reservation is already committed. A runner count of zero
	// that is read afterwards can then only mean that the pass deleted the
	// reservation. Reading the runner count first could see zero before the
	// pass commits the reservation, and the count of the call could then
	// pass on the next read, which proves nothing about the deletion.
	eventually(t, "the dispatcher to delete the runner of "+vendorID, func() bool {
		if w.fake.Calls("CreateSandbox") <= creates {
			return false
		}
		var runners int
		if err := w.env.DB.Pool.QueryRow(t.Context(), "SELECT count(*) FROM runners WHERE organization_id = $1", w.org.ID).Scan(&runners); err != nil {
			t.Fatal(err)
		}
		return runners == 0
	})
}

func (w *cursorWorld) assertUnlinkClaim(t *testing.T, id, vendorID string, state sandrunv1.RequestState, claimState agent.ClaimState, attempts int) {
	t.Helper()
	r := w.request(t, id)
	if r.GetState() != state || (state == canceledRequest && r.GetEndReason() != linkRemoved) {
		t.Fatalf("%s: request state/reason = %v/%v, want state %v", vendorID, r.GetState(), r.GetEndReason(), state)
	}
	claim, err := w.l.Agents.Claim(t.Context(), id)
	if err != nil || claim.State != claimState {
		t.Fatalf("%s: claim = %+v, %v, want %v", vendorID, claim, err, claimState)
	}
	if got := w.cursor.FailAttempts(vendorID); got != attempts || w.cursor.Released(vendorID) != 0 {
		t.Fatalf("%s: Cursor fail attempts = %d, releases = %d, want %d and 0", vendorID, got, w.cursor.Released(vendorID), attempts)
	}
	if _, held := w.cursor.Claim(vendorID); held != (claimState == agent.ClaimHeld) {
		t.Fatalf("%s: Cursor reports held = %v, claim state = %v", vendorID, held, claimState)
	}
}

type unlinkGate struct {
	reached chan struct{}
	resume  chan struct{}
}

func newUnlinkGate() *unlinkGate {
	return &unlinkGate{reached: make(chan struct{}), resume: make(chan struct{})}
}

func (g *unlinkGate) pause(ctx context.Context) {
	if g == nil {
		return
	}
	close(g.reached)
	select {
	case <-g.resume:
	case <-ctx.Done():
	}
}

func (g *unlinkGate) wait(t *testing.T, ctx context.Context) {
	t.Helper()
	select {
	case <-g.reached:
	case <-ctx.Done():
		t.Fatal("operation did not reach its gate:", ctx.Err())
	}
}

type unlinkCommitGates struct{ before, after *unlinkGate }
type unlinkTraceKey struct{}

// The tracer pauses only the transaction that deletes the link. At QueryEnd
// on a successful COMMIT, a separate connection can see its changes.
type unlinkCommitTracer struct {
	next atomic.Pointer[unlinkCommitGates]
	txs  sync.Map
}

func (tr *unlinkCommitTracer) TraceQueryStart(ctx context.Context, conn *pgx.Conn, q pgx.TraceQueryStartData) context.Context {
	switch q.SQL {
	case "DELETE FROM ownsand_links WHERE ownsand_link_id = $1":
		if gates := tr.next.Swap(nil); gates != nil {
			tr.txs.Store(conn, gates)
		}
	case "rollback":
		tr.txs.Delete(conn)
	case "commit":
		if value, ok := tr.txs.LoadAndDelete(conn); ok {
			gates := value.(*unlinkCommitGates)
			gates.before.pause(ctx)
			return context.WithValue(ctx, unlinkTraceKey{}, gates.after)
		}
	}
	return ctx
}

func (*unlinkCommitTracer) TraceQueryEnd(ctx context.Context, _ *pgx.Conn, q pgx.TraceQueryEndData) {
	if gate, ok := ctx.Value(unlinkTraceKey{}).(*unlinkGate); ok && q.Err == nil {
		gate.pause(ctx)
	}
}
