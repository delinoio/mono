// SPDX-License-Identifier: FSL-1.1-ALv2

package layers_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5/pgxpool"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/agent"
	"github.com/delinoio/mono/servers/sandrun-api/internal/agent/devin"
	"github.com/delinoio/mono/servers/sandrun-api/internal/agent/devin/devinfake"
	"github.com/delinoio/mono/servers/sandrun-api/internal/api"
	"github.com/delinoio/mono/servers/sandrun-api/internal/layers"
	"github.com/delinoio/mono/servers/sandrun-api/internal/testenv"
)

// These tests are negative controls for the database observations of the agent
// fixtures. A stalled checkout or SQL statement must end the wait at its
// deadline with the name of the condition, and the fixture must release what
// it holds with its own cleanup deadline.

// observationStallBudget is the short observation budget of the stall tests.
const observationStallBudget = 300 * time.Millisecond

// observationStallLimit is how late a bounded wait may return. A wait that
// ignores its context returns only at the test end, long after this limit.
const observationStallLimit = 5 * time.Second

// requireBoundedTimeout checks that a stalled wait returned an error that names
// what and that it returned by the stall limit after start.
func requireBoundedTimeout(t *testing.T, err error, what string, start time.Time) {
	t.Helper()
	requireBoundedError(t, err, "timed out waiting for "+what, start)
}

// requireBoundedError checks that a stalled operation returned an error that
// contains want and that it returned by the stall limit after start.
func requireBoundedError(t *testing.T, err error, want string, start time.Time) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("stalled operation error = %v, want one that contains %q", err, want)
	}
	if elapsed := time.Since(start); elapsed > observationStallLimit {
		t.Fatalf("stalled observation returned after %v, want it near %v", elapsed, observationStallBudget)
	}
}

// onlyConnectionPool returns a pool of one connection on the database of env
// and holds that connection until the test cleanup. The test cleanup releases
// the holder before it closes the pool.
func onlyConnectionPool(t *testing.T, env *testenv.Env) *pgxpool.Pool {
	t.Helper()
	cfg := env.DB.Pool.Config()
	cfg.MaxConns = 1
	pool, err := pgxpool.NewWithConfig(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	conn, err := pool.Acquire(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(conn.Release)
	return pool
}

func TestPendingAdmissionObservationDeadline(t *testing.T) {
	t.Parallel()
	const what = "the renewal to settle"
	t.Run("held connection", func(t *testing.T) {
		t.Parallel()
		env := testenv.New(t)
		pool := onlyConnectionPool(t, env)
		start := time.Now()
		err := waitObserved(observationStallBudget, what, noPendingAdmission(pool, api.NewID()))
		requireBoundedTimeout(t, err, what, start)
	})
	t.Run("blocked statement", func(t *testing.T) {
		t.Parallel()
		env := testenv.New(t)
		// The lock holder runs on its own connection and rolls back with its
		// own deadline, so the blocked read cannot keep the lock.
		holdTxOutsidePool(t, env, "LOCK TABLE pending_agent_claims IN ACCESS EXCLUSIVE MODE")
		start := time.Now()
		err := waitObserved(observationStallBudget, what, noPendingAdmission(env.DB.Pool, api.NewID()))
		requireBoundedTimeout(t, err, what, start)
	})
	t.Run("settled marker", func(t *testing.T) {
		t.Parallel()
		env := testenv.New(t)
		if err := waitObserved(observationStallBudget, what, noPendingAdmission(env.DB.Pool, api.NewID())); err != nil {
			t.Fatalf("observation without a marker: %v", err)
		}
	})
}

func TestClaimObservationDeadline(t *testing.T) {
	t.Parallel()
	const what = "the canceled request's claim to be released"
	w := newAgentWorld(t, layers.Options{})
	holdTxOutsidePool(t, w.env, "LOCK TABLE agent_claims IN ACCESS EXCLUSIVE MODE")
	start := time.Now()
	err := waitObserved(observationStallBudget, what, claimObservation(w.l.Agents, api.NewID(), func(*agent.Claim) bool { return true }))
	requireBoundedTimeout(t, err, what, start)
}

func TestRunnerFixturePhaseDeadline(t *testing.T) {
	t.Parallel()
	t.Run("update behind a table lock", func(t *testing.T) {
		t.Parallel()
		env := testenv.New(t)
		holdTxOutsidePool(t, env, "LOCK TABLE requests IN ACCESS EXCLUSIVE MODE")
		const phase = "setting the start attempts before the resume"
		start := time.Now()
		err := withinPhase(observationStallBudget, phase, func(ctx context.Context) error {
			_, err := env.DB.Pool.Exec(ctx, "UPDATE requests SET start_attempts = 3 WHERE request_id = $1", api.NewID())
			return err
		})
		requireBoundedError(t, err, phase+": ", start)
	})
	t.Run("claim read behind a table lock", func(t *testing.T) {
		t.Parallel()
		w := newAgentWorld(t, layers.Options{})
		holdTxOutsidePool(t, w.env, "LOCK TABLE agent_claims IN ACCESS EXCLUSIVE MODE")
		const phase = "reading the claim after the recovery"
		start := time.Now()
		err := withinPhase(observationStallBudget, phase, func(ctx context.Context) error {
			_, err := w.l.Agents.Claim(ctx, api.NewID())
			return err
		})
		requireBoundedError(t, err, phase+": ", start)
	})
}

// TestPollStopsAtDeadlineWhenSQLStalls proves that the test poll returns at the
// context deadline instead of waiting for a database read that does not return.
func TestPollStopsAtDeadlineWhenSQLStalls(t *testing.T) {
	t.Parallel()
	fake := devinfake.New(t, devinAPIToken, "sandrun-outpost")
	timing := fastAgentTiming()
	timing.PollInterval = time.Hour // Only the explicit poll reads claims.
	w := createDevinWorldWithOptions(t, sandrunv1.GuestOs_GUEST_OS_LINUX, fake,
		layers.Options{AgentTiming: timing, Devin: devin.Options{BaseURL: fake.Server.URL}})
	w.full()
	eventuallyCtx(t, "the Devin stream", func(context.Context) (bool, error) { return fake.Streams() == 1, nil })
	holdTxOutsidePool(t, w.env, "LOCK TABLE agent_claims IN ACCESS EXCLUSIVE MODE")
	ctx, cancel := context.WithTimeout(t.Context(), observationStallBudget)
	defer cancel()
	start := time.Now()
	w.l.Agents.Poll(ctx)
	if ctx.Err() == nil {
		t.Fatal("Poll returned before its deadline while the claim reads were blocked")
	}
	if elapsed := time.Since(start); elapsed > observationStallLimit {
		t.Fatalf("Poll returned after %v, want it near %v", elapsed, observationStallBudget)
	}
}

// TestPollStopsWaitingForBackgroundReleaseRound proves that the test poll stops
// waiting at its deadline for a release round that the background poller
// started, and that the stopped wait does not cancel that round.
func TestPollStopsWaitingForBackgroundReleaseRound(t *testing.T) {
	t.Parallel()
	const sid = "ses-poll-background-round"
	fake := devinfake.New(t, devinAPIToken, "sandrun-outpost")
	// armed is false until CancelRequest returns. The cancellation releases its
	// claim inside CancelRequest, and the background poller can release it
	// there too, because the poller runs every 50ms. Which of the two makes
	// the first vendor call is a race, so the fixture cannot tell them apart
	// by the call count. It tells them apart by time: every release before
	// CancelRequest returns fails, and the first release after it comes from
	// the background poller alone, because nothing else releases the claim
	// then.
	var armed atomic.Bool
	roundStarted, roundGate := make(chan struct{}), make(chan struct{})
	startRound := sync.OnceFunc(func() { close(roundStarted) })
	openRound := sync.OnceFunc(func() { close(roundGate) })
	defer openRound()
	vendor := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/"+sid+"/release") {
			if !armed.Load() {
				// The release of the cancellation, or of a poller round that
				// raced it, fails, so the claim of the ended request stays for
				// the background release round.
				rw.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			// The background round's release: block it until the test opens
			// the round.
			startRound()
			select {
			case <-roundGate:
			case <-r.Context().Done():
				return
			}
		}
		fake.Server.Config.Handler.ServeHTTP(rw, r)
	}))
	t.Cleanup(vendor.Close)
	w := createDevinWorldWithOptions(t, sandrunv1.GuestOs_GUEST_OS_LINUX, fake,
		layers.Options{AgentTiming: fastAgentTiming(), Devin: devin.Options{BaseURL: vendor.URL}})
	w.full()
	eventuallyCtx(t, "the Devin stream", func(context.Context) (bool, error) { return fake.Streams() == 1, nil })
	fake.AddSession(sid, true)
	req := w.requestBySource(t, sid)
	if _, err := w.env.User(w.org.Admin).Work.CancelRequest(t.Context(), connect.NewRequest(&sandrunv1.CancelRequestRequest{
		OrganizationId: w.org.ID, RequestId: req.GetRequestId(),
	})); err != nil {
		t.Fatalf("CancelRequest: %v", err)
	}
	armed.Store(true)
	select {
	case <-roundStarted:
	case <-time.After(observeBudget):
		t.Fatal("the background poller did not start a release round")
	}

	ctx, cancel := context.WithTimeout(t.Context(), observationStallBudget)
	defer cancel()
	start := time.Now()
	w.l.Agents.Poll(ctx)
	if ctx.Err() == nil {
		t.Fatal("Poll returned before its deadline while the background release round was blocked")
	}
	if elapsed := time.Since(start); elapsed > observationStallLimit {
		t.Fatalf("Poll returned after %v, want it near %v", elapsed, observationStallBudget)
	}
	if got := fake.Releases(sid); got != 0 {
		t.Fatalf("vendor releases while the round is blocked = %d, want 0", got)
	}

	openRound()
	eventuallyCtx(t, "the background round to release the claim", claimObservation(w.l.Agents, req.GetRequestId(), func(claim *agent.Claim) bool {
		return claim.State == agent.ClaimReleased
	}))
}

// TestLegacyMarkerWaitFailsWhileMarkerRemains is the negative control of the
// legacy marker waits: while the vendor lookup keeps failing, recovery keeps the
// marker, and the bounded wait reports the missing removal.
func TestLegacyMarkerWaitFailsWhileMarkerRemains(t *testing.T) {
	t.Parallel()
	const sid = "ses-legacy-marker-wait"
	fake := devinfake.New(t, devinAPIToken, "sandrun-outpost")
	timing := fastAgentTiming()
	timing.PollInterval = time.Hour
	w := createDevinWorldWithOptions(t, sandrunv1.GuestOs_GUEST_OS_LINUX, fake,
		layers.Options{AgentTiming: timing, Devin: devin.Options{BaseURL: fake.Server.URL}})
	eventuallyCtx(t, "the original Devin stream", func(context.Context) (bool, error) { return fake.Streams() == 1, nil })
	w.insertLegacyMarker(t, fake, sid)

	fake.FailLookups(true)
	var next layers.Layers
	replica := w.env.NewReplica(t, testenv.WithLayerOptions(layers.Options{
		OwnSand: w.fake, AgentTiming: timing, Devin: devin.Options{BaseURL: fake.Server.URL},
	}, &next))
	start := time.Now()
	err := waitLegacyMarkerRemoved(2*time.Second, next.Agents, replica, w.org.ID)
	requireBoundedTimeout(t, err, "legacy marker removal", start)
	if got := pendingAdmissions(t, replica, w.org.ID); got != 1 {
		t.Fatalf("pending admissions after the failed wait = %d, want the legacy marker", got)
	}
	fake.FailLookups(false)
	if err := waitLegacyMarkerRemoved(observeBudget, next.Agents, replica, w.org.ID); err != nil {
		t.Fatalf("wait after the lookup recovered: %v", err)
	}
}
