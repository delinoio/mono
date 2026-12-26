// SPDX-License-Identifier: FSL-1.1-ALv2

package layers_test

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/delinoio/mono/go/ownsand"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/agent"
	"github.com/delinoio/mono/servers/sandrun-api/internal/agent/cursor"
	"github.com/delinoio/mono/servers/sandrun-api/internal/agent/cursor/cursorfake"
	"github.com/delinoio/mono/servers/sandrun-api/internal/api"
	"github.com/delinoio/mono/servers/sandrun-api/internal/app"
	"github.com/delinoio/mono/servers/sandrun-api/internal/db"
	"github.com/delinoio/mono/servers/sandrun-api/internal/jobs"
	"github.com/delinoio/mono/servers/sandrun-api/internal/layers"
	"github.com/delinoio/mono/servers/sandrun-api/internal/ownsandclient/ownsandfake"
	"github.com/delinoio/mono/servers/sandrun-api/internal/testenv"
	"github.com/delinoio/mono/servers/sandrun-api/internal/work"
)

const cursorKey = "crsr_service_account_key_0123456789"

type cursorWorld struct {
	*agentWorld
	cursor        *cursorfake.Fake
	integrationID string
	profileID     string
}

func newCursorWorld(t *testing.T, guest sandrunv1.GuestOs, opts ...testenv.Option) *cursorWorld {
	t.Helper()
	return newCursorWorldTiming(t, guest, agent.Timing{}, opts...)
}

// newCursorWorldTiming is newCursorWorld with agent timing (zero: the fast
// test timing).
func newCursorWorldTiming(t *testing.T, guest sandrunv1.GuestOs, timing agent.Timing, opts ...testenv.Option) *cursorWorld {
	t.Helper()
	fake := cursorfake.New(t, cursorKey, "sandrun-pool")
	w := startCursorWorld(t, guest, timing, fake, opts...)
	eventually(t, "the Cursor stream", func() bool { return fake.Streams() == 1 })
	return w
}

func startCursorWorld(t *testing.T, guest sandrunv1.GuestOs, timing agent.Timing, fake *cursorfake.Fake, opts ...testenv.Option) *cursorWorld {
	t.Helper()
	return startCursorWorldRelisting(t, guest, timing, fake, time.Hour, opts...)
}

func startCursorWorldRelisting(t *testing.T, guest sandrunv1.GuestOs, timing agent.Timing, fake *cursorfake.Fake, relist time.Duration, opts ...testenv.Option) *cursorWorld {
	t.Helper()
	return startCursorWorldWithOptions(t, guest, layers.Options{Cursor: cursor.Options{RelistInterval: relist}, AgentTiming: timing}, fake, opts...)
}

// startCursorWorldWithOptions is startCursorWorld with explicit layer
// options. It sets the Cursor API origin to the fake.
func startCursorWorldWithOptions(t *testing.T, guest sandrunv1.GuestOs, layerOpts layers.Options, fake *cursorfake.Fake, opts ...testenv.Option) *cursorWorld {
	t.Helper()
	if layerOpts.Cursor.BaseURL == "" {
		layerOpts.Cursor.BaseURL = fake.Server.URL
	}
	// A Windows guest needs the rules that accept WINDOWS profiles (the
	// production rules reject them until OwnSand supports Windows OUTBOUND).
	layerOpts.WindowsGuests = layerOpts.WindowsGuests || guest == sandrunv1.GuestOs_GUEST_OS_WINDOWS
	w := newAgentWorld(t, layerOpts, opts...)
	cw := &cursorWorld{agentWorld: w, cursor: fake}
	cw.integrationID = w.createIntegration(t, &sandrunv1.CreateAgentIntegrationRequest{
		Vendor: sandrunv1.AgentVendor_AGENT_VENDOR_CURSOR, Name: "cursor",
		Settings:    &sandrunv1.CreateAgentIntegrationRequest_Cursor{Cursor: &sandrunv1.CursorSettings{PoolName: "sandrun-pool"}},
		Credentials: &sandrunv1.CreateAgentIntegrationRequest_CursorCredentials{CursorCredentials: &sandrunv1.CursorCredentials{ServiceAccountApiKey: cursorKey}},
	})
	p := agentProfileProto("cursor-agents", cw.integrationID, guest, time.Hour)
	if guest == sandrunv1.GuestOs_GUEST_OS_WINDOWS {
		w.useFakeWindowsTemplate(p)
	}
	cw.profileID = w.createProfile(t, p)
	return cw
}

func TestCursorClaimExpiryDoesNotBlockDispatch(t *testing.T) {
	t.Parallel()
	fake := cursorfake.New(t, cursorKey, "sandrun-pool")
	releaseStarted, finishRelease := make(chan struct{}), make(chan struct{})
	unblockRelease := sync.OnceFunc(func() { close(finishRelease) })
	defer unblockRelease()
	var blocked atomic.Bool
	vendor := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/fail") && blocked.CompareAndSwap(false, true) {
			close(releaseStarted)
			select {
			case <-finishRelease:
				http.Error(w, "temporarily unavailable", http.StatusServiceUnavailable)
			case <-r.Context().Done():
			}
			return
		}
		fake.Server.Config.Handler.ServeHTTP(w, r)
	}))
	t.Cleanup(func() {
		fake.DropStreams()
		vendor.Close()
	})
	w := startCursorWorldWithOptions(t, sandrunv1.GuestOs_GUEST_OS_LINUX,
		layers.Options{Cursor: cursor.Options{BaseURL: vendor.URL, RelistInterval: time.Hour}}, fake)
	eventually(t, "the Cursor stream", func() bool { return fake.Streams() == 1 })
	w.fake.Update(w.osOrg, func(o *ownsandfake.Org) {
		o.CreateError = connect.NewWireError(connect.CodeUnavailable, errors.New("no capacity"))
	})

	other := &workWorld{
		world: &world{env: w.env, fake: w.fake, l: w.l, org: w.env.NewOrg("bob")},
		osOrg: api.NewID(),
	}
	other.fake.AddOrg(other.osOrg, ownsandKey('b'))
	if _, err := other.setLink(other.org.Admin, other.osOrg, ownsandKey('b')); err != nil {
		t.Fatal(err)
	}
	profileID := other.createProfile(t, devProfileProto("linux-dev", 0, 0))

	keys := []string{"bc-blocked-expiry-one", "bc-blocked-expiry-two"}
	requestIDs := make([]string, 0, len(keys))
	for _, key := range keys {
		fake.AddRequest(key, true)
		req := w.requestBySource(t, key)
		if _, held := fake.Claim(key); !held || req.GetState() != sandrunv1.RequestState_REQUEST_STATE_QUEUED {
			t.Fatalf("expected a held claim and queued request, got %v", req)
		}
		requestIDs = append(requestIDs, req.GetRequestId())
	}

	w.env.Clock.Advance(time.Hour)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	select {
	case <-releaseStarted:
	case <-ctx.Done():
		t.Fatal("the vendor did not receive a release attempt")
	}

	session := other.createSession(t, w.env.User(other.org.Owner), profileID)
	for _, id := range requestIDs {
		assertQueueExpiry(t, w.waitRequest(t, id, sandrunv1.RequestState_REQUEST_STATE_EXPIRED))
	}
	other.waitState(t, session.GetDevSessionId(), sandrunv1.RequestState_REQUEST_STATE_RUNNING)
	for _, id := range requestIDs {
		claim, err := w.l.Agents.Claim(t.Context(), id)
		if err != nil || claim.State != agent.ClaimHeld {
			t.Fatalf("claim %s while the first release is blocked = %v, %v, want held", id, claim, err)
		}
	}
	t.Log("Both requests expired and the other organization started a dev session while Cursor held the first release response.")

	unblockRelease()
	for i, id := range requestIDs {
		eventually(t, "the expired claim to settle", func() bool {
			claim, err := w.l.Agents.Claim(t.Context(), id)
			message, ok := fake.Failed(keys[i])
			return err == nil && claim.State == agent.ClaimReleased && ok && strings.Contains(message, "maximum queue wait")
		})
	}
	t.Log("After the first release returned HTTP 503, the poller settled both claims, including the retry.")
}

func TestCursorColdReservationReleasesExpiredClaim(t *testing.T) {
	t.Parallel()
	gate := &cursorColdReservationGate{
		lockReached: make(chan struct{}), resumeLock: make(chan struct{}),
		commitReached: make(chan struct{}), resumeCommit: make(chan struct{}),
	}
	fake := cursorfake.New(t, cursorKey, "sandrun-pool")
	w := startCursorWorld(t, sandrunv1.GuestOs_GUEST_OS_LINUX, agent.Timing{}, fake, func(o *app.Options) {
		cfg := o.DB.Pool.Config()
		cfg.ConnConfig.Tracer = gate
		// The gate pauses one connection, so the request reads of the test and the
		// expiry commit need another one even at pool_max_conns=1. Only this
		// traced pool gets it.
		cfg.MaxConns = max(cfg.MaxConns, 2)
		pool, err := pgxpool.NewWithConfig(t.Context(), cfg)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(pool.Close)
		o.DB = &db.DB{Pool: pool}
	})
	w.fake.Update(w.osOrg, func(o *ownsandfake.Org) {
		o.CreateError = connect.NewWireError(connect.CodeUnavailable, errors.New("no capacity"))
	})
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	const key = "bc-cold-reservation"
	w.cursor.AddRequest(key, true)
	select {
	case <-gate.lockReached:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	req := w.requestBySource(t, key)
	assertHeld := func() {
		t.Helper()
		if _, held := w.cursor.Claim(key); !held || w.cursor.FailAttempts(key) != 0 {
			t.Fatal("Cursor claim changed before the expiry transaction committed")
		}
	}
	assertHeld()
	holder := holdTxOutsidePool(t, w.env, "SELECT 1 FROM requests WHERE request_id = $1 FOR UPDATE", req.GetRequestId())
	close(gate.resumeLock)
	waitForLockWaiter(t, w.env, lockWait{blockerPID: holder.pid, query: "FROM requests WHERE request_id = $1 FOR UPDATE"})
	w.env.Clock.Advance(time.Hour)
	holder.commit()
	select {
	case <-gate.commitReached:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if current := workRequest(t, w.workWorld, req.GetRequestId()); current.GetState() != sandrunv1.RequestState_REQUEST_STATE_QUEUED {
		t.Fatalf("request before reservation commit: %v", current)
	}
	assertHeld()
	close(gate.resumeCommit)

	assertQueueExpiry(t, w.waitRequest(t, req.GetRequestId(), sandrunv1.RequestState_REQUEST_STATE_EXPIRED))
	eventually(t, "the Cursor claim is released with the committed expiry", func() bool {
		claim, err := w.l.Agents.Claim(ctx, req.GetRequestId())
		message, ok := w.cursor.Failed(key)
		return err == nil && claim.State == agent.ClaimReleased && ok && strings.Contains(message, "maximum queue wait")
	})
	if attempts, creates := w.cursor.FailAttempts(key), w.fake.Calls("CreateSandbox"); attempts != 1 || creates != 0 {
		t.Fatalf("Cursor failure notifications = %d, CreateSandbox calls = %d, want 1 and 0", attempts, creates)
	}
	t.Log("The claim stayed held until the reservation committed. Cursor received one expiry notification and OwnSand received no create call.")
}

// Pause the first request lock and the commit on that connection.
type cursorColdReservationGate struct {
	conn                        atomic.Pointer[pgx.Conn]
	commitPaused                atomic.Bool
	lockReached, resumeLock     chan struct{}
	commitReached, resumeCommit chan struct{}
}

func (g *cursorColdReservationGate) TraceQueryStart(ctx context.Context, conn *pgx.Conn, q pgx.TraceQueryStartData) context.Context {
	switch {
	case strings.HasSuffix(q.SQL, "FROM requests WHERE request_id = $1 FOR UPDATE") && g.conn.CompareAndSwap(nil, conn):
		close(g.lockReached)
		select {
		case <-g.resumeLock:
		case <-ctx.Done():
		}
	case q.SQL == "commit" && g.conn.Load() == conn && g.commitPaused.CompareAndSwap(false, true):
		close(g.commitReached)
		select {
		case <-g.resumeCommit:
		case <-ctx.Done():
		}
	}
	return ctx
}

func (*cursorColdReservationGate) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

func TestCursorClaimDuringProfileDeletion(t *testing.T) {
	t.Parallel()
	w := newCursorWorld(t, sandrunv1.GuestOs_GUEST_OS_LINUX)
	const id = "bc-deleted-profile"
	holder := holdTxOutsidePool(t, w.env, "DELETE FROM runner_profiles WHERE runner_profile_id = $1", w.profileID)
	w.cursor.AddRequest(id, true)
	waitForLockWaiter(t, w.env, lockWait{blockerPID: holder.pid,
		query: "SELECT 1 FROM runner_profiles WHERE organization_id = $1 AND runner_profile_id = $2 FOR SHARE"})
	if n := w.cursor.ClaimCount(id); n != 1 {
		t.Fatalf("%d claims while admission waits for the profile, want 1", n)
	}
	holder.commit()
	eventually(t, "release of the unused vendor claim", func() bool { return w.cursor.Released(id) == 1 })
	if _, held := w.cursor.Claim(id); held {
		t.Error("the vendor claim is still active")
	}
	w.assertNoRequestsOrClaims(t)
}

func TestCursorClaimDuringProfileDeletionRetriesRelease(t *testing.T) {
	t.Parallel()
	for _, scenario := range []string{"poll", "repeated_demand", "lease_turnover"} {
		t.Run(scenario, func(t *testing.T) {
			timing := fastAgentTiming()
			// Each step runs one poll explicitly. A PollInterval of one hour is not
			// enough: the poller also runs a first round right after the lease
			// acquisition, which under load can land between the failed release
			// of the admission and the step that waits for exactly one attempt.
			timing.PollInterval = time.Hour
			timing.DisableClaimPolling = true
			const guest = sandrunv1.GuestOs_GUEST_OS_LINUX
			const id = "bc-deleted-profile"
			// The blocked admission transaction holds one pool connection, so the
			// watch and poller need more to run at pool_max_conns=1. The sync
			// tracer raises the pool to the size that its paused query needs.
			syncTracer := &watchSyncTracer{}
			w := newCursorWorldTiming(t, guest, timing, syncTracer.option(t))
			w.cursor.FailClaimCalls(true)
			holder := holdTxOutsidePool(t, w.env, "DELETE FROM runner_profiles WHERE runner_profile_id = $1", w.profileID)
			func() {
				resume := make(chan struct{})
				w.cursor.HoldClaim(id, resume)
				defer close(resume)
				w.cursor.AddRequest(id, true)
				eventually(t, "the claim call to reach Cursor", func() bool {
					_, calls, _ := w.cursor.WatchCalls()
					return len(calls) == 1
				})
				w.assertAdmissionCredential(t, sandrunv1.AgentCredential_AGENT_CREDENTIAL_SERVICE_ACCOUNT_API_KEY, cursorKey)
			}()
			waitForLockWaiter(t, w.env, lockWait{blockerPID: holder.pid,
				query: "SELECT 1 FROM runner_profiles WHERE organization_id = $1 AND runner_profile_id = $2 FOR SHARE"})
			if n := w.cursor.ClaimCount(id); n != 1 {
				t.Fatalf("%d claims while admission waits for the profile, want 1", n)
			}
			// The deletion also removes the integration from the desired watcher
			// set. Once a sync sees that, it cancels the watch and the context of
			// the admission's release call, which then fails with "context
			// canceled" before it reaches Cursor. The poller would retry such a
			// release later, but this fixture counts the vendor's attempts.
			// Pause the next watcher sync until the admission's own failed
			// release has reached Cursor, so that the attempt count is exact.
			resumeSync := syncTracer.hold(t)
			holder.commit()
			eventually(t, "failed release of the unused vendor claim", func() bool {
				return w.cursor.ReleaseAttempts(id) == 1
			})
			resumeSync()
			if _, held := w.cursor.Claim(id); !held {
				t.Fatal("the vendor claim disappeared after the release failed")
			}
			w.assertNoRequestsOrClaims(t)

			var replica *testenv.Env
			deleteIntegration := func(env *testenv.Env) error {
				_, err := env.User(w.org.Owner).Integration.DeleteAgentIntegration(t.Context(), connect.NewRequest(&sandrunv1.DeleteAgentIntegrationRequest{
					OrganizationId: w.org.ID, AgentIntegrationId: w.integrationID,
				}))
				return err
			}

			failedAttempts := 1
			switch scenario {
			case "poll":
				eventually(t, "the watch to stop after profile deletion", func() bool {
					return w.cursor.Streams() == 0
				})
				replica = w.admissionReplica(t)
				if err := deleteIntegration(replica); connect.CodeOf(err) != connect.CodeFailedPrecondition {
					t.Fatalf("replica DeleteAgentIntegration while release fails = %v, want failed_precondition", err)
				}
				if err := deleteSandRunOrg(t.Context(), replica, w.org); connect.CodeOf(err) != connect.CodeFailedPrecondition {
					t.Fatalf("replica DeleteOrganization while release fails = %v, want failed_precondition", err)
				}
				if attempts := w.cursor.ReleaseAttempts(id); attempts != 1 {
					t.Fatalf("release attempts after replica deletions = %d, want only the holder's attempt", attempts)
				}
				w.assertAdmissionCredential(t, sandrunv1.AgentCredential_AGENT_CREDENTIAL_SERVICE_ACCOUNT_API_KEY, cursorKey)
			case "repeated_demand":
				w.createProfile(t, agentProfileProto("replacement", w.integrationID, guest, time.Hour))
				w.cursor.AddRequest(id, true)
				eventually(t, "release retry on the repeated demand", func() bool {
					return w.cursor.ReleaseAttempts(id) == 2
				})
				failedAttempts++
			case "lease_turnover":
				w.l.Agents.Poll(t.Context())
				if attempts := w.cursor.ReleaseAttempts(id); attempts != 2 {
					t.Fatalf("release attempts under the original lease = %d, want 2", attempts)
				}
				w.env.Stop()
				w.cursor.FailClaimCalls(false)
				// The replica must recover on its own, so it polls again.
				timing.PollInterval = 200 * time.Millisecond
				timing.DisableClaimPolling = false
				var layer layers.Layers
				replica := w.env.NewReplica(t, testenv.WithLayerOptions(layers.Options{
					OwnSand: w.fake, AgentTiming: timing, Cursor: cursor.Options{BaseURL: w.cursor.Server.URL},
				}, &layer))
				eventually(t, "the replica to recover and release the old claim", func() bool {
					return replica.App.Lease.Held() && w.cursor.Released(id) == 1 && pendingAdmissions(t, replica, w.org.ID) == 0
				})
				if attempts := w.cursor.ReleaseAttempts(id); attempts != 3 {
					t.Fatalf("release attempts after lease turnover = %d, want 3", attempts)
				}
				if _, held := w.cursor.Claim(id); held {
					t.Fatal("the old vendor claim is still active")
				}
				w.assertNoRequestsOrClaims(t)
				if err := deleteIntegration(replica); err != nil {
					t.Fatalf("delete the integration after recovery: %v", err)
				}
				t.Log("A new instance released the unused claim and removed its pending marker after the profile was deleted.")
				return
			}

			w.cursor.FailClaimCalls(false)
			w.l.Agents.Poll(t.Context())
			w.l.Agents.Poll(t.Context())
			if attempts, releases := w.cursor.ReleaseAttempts(id), w.cursor.Released(id); attempts != failedAttempts+1 || releases != 1 {
				t.Fatalf("release attempts = %d, successes = %d, want %d and 1", attempts, releases, failedAttempts+1)
			}
			if _, held := w.cursor.Claim(id); held {
				t.Fatal("the vendor claim is still active")
			}
			_, claims, _ := w.cursor.WatchCalls()
			if len(claims) != 1 {
				t.Fatalf("claim attempts = %v, want only the original claim", claims)
			}
			w.assertNoRequestsOrClaims(t)
			t.Logf("A poll without a vendor event released the claim after %d failed attempts. A second poll made no release call.", failedAttempts)
			if replica != nil {
				if err := deleteIntegration(replica); err != nil {
					t.Fatalf("replica DeleteAgentIntegration after confirmed release: %v", err)
				}
				if err := deleteSandRunOrg(t.Context(), replica, w.org); err != nil {
					t.Fatalf("replica DeleteOrganization after confirmed release: %v", err)
				}
				t.Log("The replica refused both deletion calls and retained the Cursor credential until the lease holder released the claim. Both deletion calls then succeeded.")
			}
			if scenario == "repeated_demand" {
				w.cursor.Announce(id, 2)
				w.requestBySource(t, id)
			}
		})
	}
}

// TestCursorRequestLifecycle: a pending request is claimed with a SandRun
// worker ID and becomes a request; the runner installs nothing new, gets a
// session token of the claim in its credential file and never the service
// account API key, starts `agent worker ... start` with the claim's worker ID,
// becomes BUSY when the worker connects, and its exit ends the request
// (ENDED, COMPLETED) and the runner.
func TestCursorRequestLifecycle(t *testing.T) {
	t.Parallel()
	w := newCursorWorld(t, sandrunv1.GuestOs_GUEST_OS_LINUX)
	w.cursor.AddRequest("bc-1", true)
	req := w.requestBySource(t, "bc-1")
	if req.GetKind() != sandrunv1.WorkloadKind_WORKLOAD_KIND_AGENT_SESSION || req.GetRunnerProfileId() != w.profileID {
		t.Fatalf("request %v", req)
	}
	workerID, ok := w.cursor.Claim("bc-1")
	if !ok || workerID != "sandrun-"+req.GetRequestId() {
		t.Fatalf("claim %q %v", workerID, ok)
	}
	runner := w.eventuallyBoundRunner(t, "runner waits for work", req.GetRequestId(), func(runner *sandrunv1.Runner) bool {
		return runner.GetState() == sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK
	})
	sandboxID := runner.GetOwnsandSandboxId()
	dir := agent.RunnerDir(sandrunv1.GuestOs_GUEST_OS_LINUX, runner.GetRunnerId())
	cred, ok := w.fake.File(w.osOrg, sandboxID, dir+"/"+agent.CredentialFile)
	tokens := w.cursor.SessionTokens("bc-1")
	if !ok || len(tokens) != 1 || string(cred) != tokens[0] {
		t.Fatalf("credential file %q %v, session tokens %v", cred, ok, tokens)
	}
	script := w.guest.startScript(sandboxID)
	for _, want := range []string{
		"export CURSOR_AGENT_WORKER_ID='" + workerID + "'",
		"exec 'agent' 'worker' '--pool' 'sandrun-pool' '--worker-dir' \"$HOME\" '--idle-release-timeout' '600' '--auth-token-file' '" + dir + "/credential' 'start' >>'" + dir + "/runner.log' 2>&1",
		"[ -r '" + dir + "/credential' ] || exit 20",
	} {
		if !strings.Contains(script, want) {
			t.Fatalf("start script lacks %q:\n%s", want, script)
		}
	}
	if strings.Contains(script, "CURSOR_API_KEY") || strings.Contains(script, "rm -f") {
		t.Fatalf("the worker must read the kept token file, not an API key:\n%s", script)
	}
	if all := w.guest.all(); strings.Contains(all, cursorKey) || strings.Contains(all, tokens[0]) {
		t.Fatal("an exec command or environment carries a Cursor credential")
	}
	if w.request(t, req.GetRequestId()).GetState() != sandrunv1.RequestState_REQUEST_STATE_STARTING {
		t.Fatal("not STARTING before the worker connects")
	}
	w.cursor.Connect(workerID)
	w.waitRunner(t, runner.GetRunnerId(), sandrunv1.RunnerState_RUNNER_STATE_BUSY)
	w.waitRequest(t, req.GetRequestId(), sandrunv1.RequestState_REQUEST_STATE_RUNNING)
	w.cursor.Disconnect(workerID)
	if err := w.guest.exitProgram(sandboxID, 0); err != nil {
		t.Fatalf("exit the program: %v", err)
	}
	r := w.waitRequest(t, req.GetRequestId(), sandrunv1.RequestState_REQUEST_STATE_ENDED)
	if r.GetEndReason() != sandrunv1.RequestEndReason_REQUEST_END_REASON_COMPLETED {
		t.Fatalf("end reason %v", r.GetEndReason())
	}
	run := w.waitRunner(t, runner.GetRunnerId(), sandrunv1.RunnerState_RUNNER_STATE_DELETED)
	if run.GetEndReason() != sandrunv1.RunnerEndReason_RUNNER_END_REASON_WORK_DONE {
		t.Fatalf("runner end %v", run.GetEndReason())
	}
	// The claim is done: Cursor freed it, so the release found no claim.
	eventually(t, "claim released", func() bool {
		c, err := w.l.Agents.Claim(context.Background(), req.GetRequestId())
		return err == nil && c.State == agent.ClaimReleased
	})
	if _, failed := w.cursor.Failed("bc-1"); failed {
		t.Fatal("a served request was failed")
	}
	for _, h := range w.cursor.AuthHeaders() {
		if !strings.HasPrefix(h, "Basic ") {
			t.Fatalf("auth header %q", h)
		}
	}
	logs := w.env.Logs.String()
	if strings.Contains(logs, cursorKey) || strings.Contains(logs, tokens[0]) {
		t.Fatal("a Cursor credential reached the log")
	}
}

// Without a session token of the claim, no worker starts: SandRun does not
// fall back to the service account API key.
func TestCursorSessionTokenFailureStartsNoWorker(t *testing.T) {
	t.Parallel()
	w := newCursorWorld(t, sandrunv1.GuestOs_GUEST_OS_LINUX)
	w.cursor.FailTokenCalls(true)
	w.cursor.AddRequest("bc-no-token", true)
	req := w.requestBySource(t, "bc-no-token")
	failed := w.waitRequest(t, req.GetRequestId(), sandrunv1.RequestState_REQUEST_STATE_FAILED)
	if failed.GetEndReason() != sandrunv1.RequestEndReason_REQUEST_END_REASON_RUNNER_START_FAILED {
		t.Fatalf("end reason = %s", failed.GetEndReason())
	}
	if all := w.guest.all(); strings.Contains(all, cursorKey) || strings.Contains(all, "--auth-token-file") {
		t.Fatalf("a worker start or the API key reached the guest:\n%s", all)
	}
	logs := w.env.Logs.String()
	if !strings.Contains(logs, "create the Cursor session token") {
		t.Error("the startup diagnostic lacks the session token step")
	}
	if strings.Contains(logs, cursorKey) {
		t.Error("the API key reached the log")
	}
}

// The worker can exit before a status poll sees it connected, so the request
// never records a start time. A zero exit still ran the session and releases
// the claim; any other exit gave up before a worker served it and fails it.
func TestCursorClaimEndsWithoutObservedStart(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		code   int64
		state  sandrunv1.RequestState
		reason sandrunv1.RequestEndReason
		failed bool
	}{
		{"completed", 0, sandrunv1.RequestState_REQUEST_STATE_ENDED, sandrunv1.RequestEndReason_REQUEST_END_REASON_COMPLETED, false},
		{"runner lost", 1, sandrunv1.RequestState_REQUEST_STATE_FAILED, sandrunv1.RequestEndReason_REQUEST_END_REASON_RUNNER_LOST, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			w := newCursorWorld(t, sandrunv1.GuestOs_GUEST_OS_LINUX)
			w.cursor.AddRequest("bc-unobserved", true)
			req := w.requestBySource(t, "bc-unobserved")
			runner := w.eventuallyBoundRunner(t, "runner waits for work", req.GetRequestId(), func(runner *sandrunv1.Runner) bool {
				return runner.GetState() == sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK
			})
			if err := w.guest.exitProgram(runner.GetOwnsandSandboxId(), tc.code); err != nil {
				t.Fatalf("exit the program: %v", err)
			}
			ended := w.waitRequest(t, req.GetRequestId(), tc.state)
			if ended.GetEndReason() != tc.reason || ended.GetStartedAt() != nil {
				t.Fatalf("request %v, want %v without a start time", ended, tc.reason)
			}
			eventually(t, "claim released", func() bool {
				c, err := w.l.Agents.Claim(context.Background(), req.GetRequestId())
				return err == nil && c.State == agent.ClaimReleased
			})
			wantFail, wantRelease := 0, 1
			if tc.failed {
				wantFail, wantRelease = 1, 0
			}
			if got, gotRelease := w.cursor.FailAttempts("bc-unobserved"), w.cursor.ReleaseAttempts("bc-unobserved"); got != wantFail || gotRelease != wantRelease {
				t.Fatalf("fail calls %d, release calls %d, want %d and %d", got, gotRelease, wantFail, wantRelease)
			}
		})
	}
}

// Keep a successful Exec's outcome from committing until the old lease holder
// stops. The worker command and credential write use the real driver path.
func failCursorStartCommits(t *testing.T, w *cursorWorld) func() {
	t.Helper()
	return failStartCommits(t, w.env)
}

// failStartCommits makes PostgreSQL abort the transaction that saves the exec
// ID of a started program, for any source with a reserved start.
func failStartCommits(t *testing.T, env *testenv.Env) func() {
	t.Helper()
	ctx := t.Context()
	if _, err := env.DB.Pool.Exec(ctx, `
		CREATE FUNCTION fail_cursor_start() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN
			RAISE EXCEPTION 'injected Cursor start commit failure' USING ERRCODE = '40001';
		END;
		$$;
		CREATE CONSTRAINT TRIGGER fail_cursor_start
			AFTER UPDATE ON runners DEFERRABLE INITIALLY DEFERRED
			FOR EACH ROW WHEN (OLD.program_exec_id IS NULL AND NEW.program_exec_id IS NOT NULL)
			EXECUTE FUNCTION fail_cursor_start();`); err != nil {
		t.Fatal(err)
	}
	return func() {
		t.Helper()
		if _, err := env.DB.Pool.Exec(ctx, "DROP TRIGGER fail_cursor_start ON runners; DROP FUNCTION fail_cursor_start();"); err != nil {
			t.Fatal(err)
		}
	}
}

func (w *cursorWorld) startSuccessor(t *testing.T) *testenv.Env {
	t.Helper()
	return w.env.NewReplica(t, testenv.WithLayerOptions(layers.Options{
		OwnSand: w.fake, AgentTiming: fastAgentTiming(), Cursor: cursor.Options{BaseURL: w.cursor.Server.URL, RelistInterval: time.Hour},
	}, &layers.Layers{}))
}

func (w *cursorWorld) cursorExecIDs(t *testing.T, runnerID string) (pending, saved string) {
	t.Helper()
	if err := w.env.DB.Pool.QueryRow(t.Context(), `
		SELECT COALESCE(pending_program_exec_id::text, ''), COALESCE(program_exec_id::text, '')
		FROM runners WHERE runner_id = $1`, runnerID).Scan(&pending, &saved); err != nil {
		t.Fatal(err)
	}
	return pending, saved
}

type cursorWorkerStart struct {
	sandboxID string
	execID    string
}

func recordCursorStarts(t *testing.T, w *cursorWorld, attach ownsandfake.AttachFunc) <-chan cursorWorkerStart {
	t.Helper()
	starts := make(chan cursorWorkerStart, 8)
	w.fake.SetExec(func(ctx context.Context, sandboxID string, p ownsand.ExecParams) (*ownsand.ExecResult, error) {
		code := int64(0)
		if !strings.Contains(p.Command[len(p.Command)-1], agent.LogFile) {
			return &ownsand.ExecResult{Kind: ownsand.ExecResultExited, ExitCode: &code}, nil
		}
		select {
		case starts <- cursorWorkerStart{sandboxID, p.ExecID}:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		now := time.Now()
		return nil, p.OnEvent(ownsand.ExecEvent{Kind: ownsand.ExecEventStarted, ExecID: p.ExecID, StartTime: &now})
	}, attach)
	return starts
}

func takeCursorStart(t *testing.T, starts <-chan cursorWorkerStart) cursorWorkerStart {
	t.Helper()
	select {
	case start := <-starts:
		return start
	case <-time.After(5 * time.Second):
		t.Fatal("Cursor worker start did not reach OwnSand")
		return cursorWorkerStart{}
	}
}

func (w *cursorWorld) stopAtPendingStart(t *testing.T, req *sandrunv1.Request, start cursorWorkerStart, want sandrunv1.RunnerState) *sandrunv1.Runner {
	t.Helper()
	eventually(t, "the failed start commit", func() bool {
		return strings.Contains(w.env.Logs.String(), "injected Cursor start commit failure")
	})
	w.env.StopBackground()
	req = w.request(t, req.GetRequestId())
	runner := w.runner(t, req.GetRunnerId())
	if runner.GetState() != want || runner.GetOwnsandSandboxId() != start.sandboxID {
		t.Fatalf("runner after failed start commit = %v", runner)
	}
	if pending, saved := w.cursorExecIDs(t, runner.GetRunnerId()); pending != start.execID || saved != "" {
		t.Fatalf("pending and saved exec IDs = %q and %q, want %q pending only", pending, saved, start.execID)
	}
	return runner
}

func TestCursorRecoversPendingStartAfterLeaseHandoff(t *testing.T) {
	t.Parallel()
	type recoveryCase int
	const (
		live recoveryCase = iota
		retainedExit
		deletion
		concurrentStart
	)
	for _, tc := range []struct {
		name  string
		state sandrunv1.RunnerState
		mode  recoveryCase
	}{
		{"cold", sandrunv1.RunnerState_RUNNER_STATE_PREPARING, live},
		{"warm", sandrunv1.RunnerState_RUNNER_STATE_WARM, live},
		{"retained exit", sandrunv1.RunnerState_RUNNER_STATE_PREPARING, retainedExit},
		{"concurrent runner deletion", sandrunv1.RunnerState_RUNNER_STATE_PREPARING, deletion},
		{"concurrent start outcome", sandrunv1.RunnerState_RUNNER_STATE_PREPARING, concurrentStart},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newCursorWorld(t, sandrunv1.GuestOs_GUEST_OS_LINUX)
			if tc.state == sandrunv1.RunnerState_RUNNER_STATE_WARM {
				enableWarmProfiles(t, w.workWorld, w.profileID)
				eventually(t, "an unbound warm runner", func() bool {
					var count int
					err := w.env.DB.Pool.QueryRow(t.Context(), "SELECT count(*) FROM runners WHERE runner_profile_id = $1 AND state = $2 AND request_id IS NULL",
						w.profileID, tc.state).Scan(&count)
					return err == nil && count == 1
				})
			}
			attachIDs := make(chan cursorWorkerStart, 8)
			exit := make(chan struct{})
			replayed := make(chan struct{})
			var attempts atomic.Int32
			starts := recordCursorStarts(t, w, func(ctx context.Context, sandboxID, execID string, p ownsand.AttachParams) (*ownsand.ExecResult, error) {
				select {
				case attachIDs <- cursorWorkerStart{sandboxID, execID}:
				case <-ctx.Done():
					return nil, ctx.Err()
				}
				if tc.mode == retainedExit {
					return &ownsand.ExecResult{ExecID: execID, Kind: ownsand.ExecResultExited, ExitCode: new(int64)}, nil
				}
				switch attempts.Add(1) {
				case 1:
					return nil, connect.NewWireError(connect.CodeUnavailable, errors.New("injected attachment failure"))
				case 2:
					return nil, p.OnEvent(ownsand.ExecEvent{Kind: ownsand.ExecEventStarted, ExecID: execID})
				case 3:
					if tc.mode == concurrentStart {
						// The old driver settles its write while an earlier
						// attach returns not_found for the same exec.
						_, err := w.env.DB.Pool.Exec(ctx, `
							UPDATE runners SET program_exec_id = $2, pending_program_exec_id = NULL, state = $3
							WHERE ownsand_sandbox_id = $1 AND pending_program_exec_id = $2`,
							sandboxID, execID, sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK)
						if err != nil {
							return nil, err
						}
						return nil, connect.NewWireError(connect.CodeNotFound, errors.New("exec was not found before the start committed"))
					}
				}
				if tc.mode != deletion {
					now := time.Now()
					if err := p.OnEvent(ownsand.ExecEvent{Kind: ownsand.ExecEventStarted, ExecID: execID, StartTime: &now}); err != nil {
						return nil, err
					}
				}
				select {
				case <-exit:
					if tc.mode == deletion {
						now := time.Now()
						err := p.OnEvent(ownsand.ExecEvent{Kind: ownsand.ExecEventStarted, ExecID: execID, StartTime: &now})
						close(replayed)
						if err != nil {
							return nil, err
						}
					}
					return &ownsand.ExecResult{ExecID: execID, Kind: ownsand.ExecResultExited, ExitCode: new(int64)}, nil
				case <-ctx.Done():
					return nil, ctx.Err()
				}
			})
			restore := failCursorStartCommits(t, w)
			w.cursor.AddRequest("handoff", true)
			req := w.requestBySource(t, "handoff")
			start := takeCursorStart(t, starts)
			runner := w.stopAtPendingStart(t, req, start, tc.state)
			writes := w.fake.Calls("WriteFile")
			restore()
			w.startSuccessor(t)

			wantAttachments := 3
			switch tc.mode {
			case retainedExit:
				wantAttachments = 1
			case concurrentStart:
				wantAttachments = 4
			}
			for range wantAttachments {
				if got := takeCursorStart(t, attachIDs); got != start {
					t.Fatalf("AttachExec = %v, want the original %v", got, start)
				}
			}
			if tc.mode == deletion {
				w.fake.Update(w.osOrg, func(org *ownsandfake.Org) {
					org.DeleteError = connect.NewWireError(connect.CodeUnavailable, errors.New("hold runner in DELETING"))
				})
				_, err := w.env.User(w.org.Admin).Work.DeleteRunner(t.Context(), connect.NewRequest(&sandrunv1.DeleteRunnerRequest{
					OrganizationId: w.org.ID, RunnerId: runner.GetRunnerId(),
				}))
				if err != nil {
					t.Fatal(err)
				}
				close(exit)
				select {
				case <-replayed:
				case <-time.After(5 * time.Second):
					t.Fatal("the attach did not replay the guest start")
				}
				if pending, saved := w.cursorExecIDs(t, runner.GetRunnerId()); pending != start.execID || saved != "" {
					t.Fatalf("stale start changed exec IDs to %q and %q", pending, saved)
				}
				w.fake.Update(w.osOrg, func(org *ownsandfake.Org) { org.DeleteError = nil })
				ended := w.waitRequest(t, req.GetRequestId(), sandrunv1.RequestState_REQUEST_STATE_FAILED)
				if ended.GetEndReason() != sandrunv1.RequestEndReason_REQUEST_END_REASON_RUNNER_LOST {
					t.Fatalf("deletion request outcome = %v", ended)
				}
			} else {
				if tc.mode != retainedExit {
					w.waitRunner(t, runner.GetRunnerId(), sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK)
					close(exit)
				}
				ended := w.waitRequest(t, req.GetRequestId(), sandrunv1.RequestState_REQUEST_STATE_ENDED)
				if ended.GetEndReason() != sandrunv1.RequestEndReason_REQUEST_END_REASON_COMPLETED {
					t.Fatalf("recovered request outcome = %v", ended)
				}
				if pending, saved := w.cursorExecIDs(t, runner.GetRunnerId()); pending != "" || saved != start.execID {
					t.Fatalf("pending and saved exec IDs = %q and %q, want %q saved only", pending, saved, start.execID)
				}
			}
			w.waitRunner(t, runner.GetRunnerId(), sandrunv1.RunnerState_RUNNER_STATE_DELETED)
			if got := w.fake.Calls("WriteFile"); got != writes {
				t.Fatalf("credential writes = %d, want %d", got, writes)
			}
			select {
			case duplicate := <-starts:
				t.Fatalf("second worker start = %v", duplicate)
			default:
			}
		})
	}
}

// OwnSand rejects an attach with a billing error before it reads the sandbox,
// so a sandbox that ended during the block looks the same as a live one. The
// follower of a pending start retires the start only when a status read
// confirms the end.
func TestCursorBillingBlockedPendingStart(t *testing.T) {
	t.Parallel()
	type outcome int
	const (
		keep outcome = iota
		retire
	)
	for _, tc := range []struct {
		name     string
		state    sandrunv1.RunnerState
		arrange  func(w *cursorWorld, sandboxID string)
		want     outcome
		attempts int // start attempts to preload, to reach the limit
	}{
		{"cold live", sandrunv1.RunnerState_RUNNER_STATE_PREPARING, func(w *cursorWorld, id string) {
			w.fake.SetSandboxState(w.osOrg, id, ownsandv1.SandboxState_SANDBOX_STATE_PAUSED)
		}, keep, 0},
		{"warm live", sandrunv1.RunnerState_RUNNER_STATE_WARM, func(w *cursorWorld, id string) {
			w.fake.SetSandboxState(w.osOrg, id, ownsandv1.SandboxState_SANDBOX_STATE_PAUSED)
		}, keep, 0},
		{"cold transient status error", sandrunv1.RunnerState_RUNNER_STATE_PREPARING, func(w *cursorWorld, _ string) {
			w.fake.Update(w.osOrg, func(o *ownsandfake.Org) {
				o.GetError = connect.NewWireError(connect.CodeUnavailable, errors.New("injected status failure"))
			})
		}, keep, 0},
		{"cold proxy not found", sandrunv1.RunnerState_RUNNER_STATE_PREPARING, func(w *cursorWorld, _ string) {
			w.fake.Update(w.osOrg, func(o *ownsandfake.Org) {
				// An error without the wire marker is an intermediary's HTTP 404.
				o.GetError = connect.NewError(connect.CodeNotFound, errors.New("proxy 404"))
			})
		}, keep, 0},
		{"cold terminal", sandrunv1.RunnerState_RUNNER_STATE_PREPARING, func(w *cursorWorld, id string) {
			w.fake.EndSandbox(w.osOrg, id, ownsandv1.SandboxEndReason_SANDBOX_END_REASON_LOST_ON_DEVICE, ownsandv1.SandboxState_SANDBOX_STATE_FAILED)
		}, retire, 0},
		{"warm terminal", sandrunv1.RunnerState_RUNNER_STATE_WARM, func(w *cursorWorld, id string) {
			w.fake.EndSandbox(w.osOrg, id, ownsandv1.SandboxEndReason_SANDBOX_END_REASON_LOST_ON_DEVICE, ownsandv1.SandboxState_SANDBOX_STATE_FAILED)
		}, retire, 0},
		{"cold wire not found", sandrunv1.RunnerState_RUNNER_STATE_PREPARING, func(w *cursorWorld, id string) {
			w.fake.Update(w.osOrg, func(o *ownsandfake.Org) {
				// Fail only the original sandbox. An organization-wide error
				// would also fail the status read of the replacement sandbox
				// when it starts before the test clears the error, and the
				// request would then start a third attempt.
				o.GetSandboxErrors = map[string]error{id: connect.NewWireError(connect.CodeNotFound, errors.New("sandbox not found"))}
			})
		}, retire, 0},
		{"cold terminal at the attempt limit", sandrunv1.RunnerState_RUNNER_STATE_PREPARING, func(w *cursorWorld, id string) {
			w.fake.EndSandbox(w.osOrg, id, ownsandv1.SandboxEndReason_SANDBOX_END_REASON_LOST_ON_DEVICE, ownsandv1.SandboxState_SANDBOX_STATE_FAILED)
		}, retire, work.MaxStartAttempts},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newCursorWorld(t, sandrunv1.GuestOs_GUEST_OS_LINUX)
			if tc.state == sandrunv1.RunnerState_RUNNER_STATE_WARM {
				enableWarmProfiles(t, w.workWorld, w.profileID)
				eventually(t, "an unbound warm runner", func() bool {
					var count int
					err := w.env.DB.Pool.QueryRow(t.Context(), "SELECT count(*) FROM runners WHERE runner_profile_id = $1 AND state = $2 AND request_id IS NULL",
						w.profileID, tc.state).Scan(&count)
					return err == nil && count == 1
				})
			}
			starts := recordCursorStarts(t, w, func(ctx context.Context, _, _ string, _ ownsand.AttachParams) (*ownsand.ExecResult, error) {
				<-ctx.Done()
				return nil, ctx.Err()
			})
			restore := failCursorStartCommits(t, w)
			w.cursor.AddRequest("blocked", true)
			req := w.requestBySource(t, "blocked")
			start := takeCursorStart(t, starts)
			runner := w.stopAtPendingStart(t, req, start, tc.state)
			restore()
			if tc.attempts > 0 {
				if _, err := w.env.DB.Pool.Exec(t.Context(), "UPDATE requests SET start_attempts = $2 WHERE request_id = $1", req.GetRequestId(), tc.attempts); err != nil {
					t.Fatal(err)
				}
			}
			queued := w.request(t, req.GetRequestId()).GetQueuedAt().AsTime()
			writes := w.fake.Calls("WriteFile")
			tc.arrange(w, start.sandboxID)
			attaches := w.fake.Calls("AttachExec")
			blocked := billingBlocked(t)
			w.fake.Update(w.osOrg, func(o *ownsandfake.Org) { o.AttachError = blocked })
			w.startSuccessor(t)

			if tc.want == keep {
				// The follower keeps attaching to the same exec.
				eventually(t, "repeated blocked attaches", func() bool { return w.fake.Calls("AttachExec") >= attaches+3 })
				if got := w.runner(t, runner.GetRunnerId()); got.GetState() != tc.state || got.GetOwnsandSandboxId() != start.sandboxID {
					t.Fatalf("runner while billing blocked = %v", got)
				}
				if pending, saved := w.cursorExecIDs(t, runner.GetRunnerId()); pending != start.execID || saved != "" {
					t.Fatalf("pending and saved exec IDs = %q and %q, want %q pending only", pending, saved, start.execID)
				}
				if tc.state == sandrunv1.RunnerState_RUNNER_STATE_PREPARING {
					current := w.request(t, req.GetRequestId())
					if current.GetState() != sandrunv1.RequestState_REQUEST_STATE_STARTING || current.GetRunnerId() != runner.GetRunnerId() || current.GetStartAttempts() != 1 {
						t.Fatalf("request while billing blocked = %v", current)
					}
					if claim, err := w.l.Agents.Claim(t.Context(), req.GetRequestId()); err != nil || claim.State != agent.ClaimHeld {
						t.Fatalf("claim while billing blocked = %v, %v", claim, err)
					}
				}
				if w.fake.Calls("WriteFile") != writes {
					t.Fatal("credential written while the original sandbox could be live")
				}
				select {
				case duplicate := <-starts:
					t.Fatalf("second worker start = %v", duplicate)
				default:
				}
				return
			}

			w.waitRunner(t, runner.GetRunnerId(), sandrunv1.RunnerState_RUNNER_STATE_FAILED)
			// The injected status error only models the confirmation; clear it
			// so the replacement sandbox is not read as lost.
			w.fake.Update(w.osOrg, func(o *ownsandfake.Org) { o.GetError, o.AttachError = nil, nil })
			if tc.state == sandrunv1.RunnerState_RUNNER_STATE_WARM {
				return
			}
			if tc.attempts > 0 {
				ended := w.waitRequest(t, req.GetRequestId(), sandrunv1.RequestState_REQUEST_STATE_FAILED)
				if ended.GetEndReason() != sandrunv1.RequestEndReason_REQUEST_END_REASON_RUNNER_START_FAILED {
					t.Fatalf("request at the attempt limit = %v", ended)
				}
				eventually(t, "the claim release", func() bool {
					claim, err := w.l.Agents.Claim(t.Context(), req.GetRequestId())
					return err == nil && claim.State == agent.ClaimReleased
				})
				return
			}
			replacement := takeCursorStart(t, starts)
			if replacement.sandboxID == start.sandboxID || replacement.execID == start.execID {
				t.Fatalf("replacement = %v, original = %v", replacement, start)
			}
			current := w.request(t, req.GetRequestId())
			if current.GetRunnerId() == runner.GetRunnerId() || current.GetStartAttempts() != 2 || !current.GetQueuedAt().AsTime().Equal(queued) {
				t.Fatalf("request after cleanup = %v, queued at %v before", current, queued)
			}
			for _, sb := range w.fake.Sandboxes(w.osOrg) {
				if sb.GetSandboxId() == start.sandboxID && !ownsand.IsTerminal(sb.GetState()) {
					t.Fatalf("original sandbox is still %s", sb.GetState())
				}
			}
		})
	}
}

// An untimestamped Started from the initial exec is only an admission
// acknowledgement of a paused continuation. The runner must stay pending under
// the reserved exec ID until a timestamped start confirms it.
func TestCursorUntimestampedInitialStartStaysPending(t *testing.T) {
	t.Parallel()
	w := newCursorWorld(t, sandrunv1.GuestOs_GUEST_OS_LINUX)
	var attaches atomic.Int32
	release := make(chan struct{})
	exit := make(chan struct{})
	starts := make(chan cursorWorkerStart, 8)
	w.fake.SetExec(func(ctx context.Context, sandboxID string, p ownsand.ExecParams) (*ownsand.ExecResult, error) {
		code := int64(0)
		if !strings.Contains(p.Command[len(p.Command)-1], agent.LogFile) {
			return &ownsand.ExecResult{Kind: ownsand.ExecResultExited, ExitCode: &code}, nil
		}
		starts <- cursorWorkerStart{sandboxID, p.ExecID}
		return nil, p.OnEvent(ownsand.ExecEvent{Kind: ownsand.ExecEventStarted, ExecID: p.ExecID})
	}, func(ctx context.Context, _, execID string, p ownsand.AttachParams) (*ownsand.ExecResult, error) {
		attaches.Add(1)
		select {
		case <-release:
			now := time.Now()
			if err := p.OnEvent(ownsand.ExecEvent{Kind: ownsand.ExecEventStarted, ExecID: execID, StartTime: &now}); err != nil {
				return nil, err
			}
			select {
			case <-exit:
				return &ownsand.ExecResult{ExecID: execID, Kind: ownsand.ExecResultExited, ExitCode: new(int64)}, nil
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		default:
			return nil, p.OnEvent(ownsand.ExecEvent{Kind: ownsand.ExecEventStarted, ExecID: execID})
		}
	})
	w.cursor.AddRequest("untimestamped", true)
	req := w.requestBySource(t, "untimestamped")
	start := takeCursorStart(t, starts)
	eventually(t, "attachments that see no guest start time", func() bool { return attaches.Load() >= 2 })
	runner := w.runner(t, w.request(t, req.GetRequestId()).GetRunnerId())
	if runner.GetState() == sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK {
		t.Fatalf("runner state = %v, want it to stay pending without a guest start time", runner.GetState())
	}
	if pending, saved := w.cursorExecIDs(t, runner.GetRunnerId()); pending != start.execID || saved != "" {
		t.Fatalf("pending and saved exec IDs = %q and %q, want %q pending only", pending, saved, start.execID)
	}
	close(release)
	w.waitRunner(t, runner.GetRunnerId(), sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK)
	if pending, saved := w.cursorExecIDs(t, runner.GetRunnerId()); pending != "" || saved != start.execID {
		t.Fatalf("pending and saved exec IDs = %q and %q, want %q saved only", pending, saved, start.execID)
	}
	close(exit)
	ended := w.waitRequest(t, req.GetRequestId(), sandrunv1.RequestState_REQUEST_STATE_ENDED)
	if ended.GetEndReason() != sandrunv1.RequestEndReason_REQUEST_END_REASON_COMPLETED {
		t.Fatalf("request outcome = %v", ended)
	}
	select {
	case duplicate := <-starts:
		t.Fatalf("second worker start = %v", duplicate)
	default:
	}
}

func TestCursorProgramSpawnFailure(t *testing.T) {
	t.Parallel()
	for _, scenario := range []struct {
		name          string
		handoff       bool
		replayStarted bool
	}{
		{name: "saved initial start"},
		{name: "retained result after handoff", handoff: true},
		{name: "replayed Started after handoff", handoff: true, replayStarted: true},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			w := newCursorWorld(t, sandrunv1.GuestOs_GUEST_OS_LINUX)
			allowFailure := make(chan struct{})
			starts := recordCursorStarts(t, w, func(ctx context.Context, _ string, execID string, p ownsand.AttachParams) (*ownsand.ExecResult, error) {
				if scenario.replayStarted {
					now := time.Now()
					if err := p.OnEvent(ownsand.ExecEvent{Kind: ownsand.ExecEventStarted, ExecID: execID, StartTime: &now}); err != nil {
						return nil, err
					}
				}
				select {
				case <-allowFailure:
					return &ownsand.ExecResult{ExecID: execID, Kind: ownsand.ExecResultFailed,
						FailureReason: ownsandv1.ExecFailureReason_EXEC_FAILURE_REASON_PROGRAM_NOT_FOUND}, nil
				case <-ctx.Done():
					return nil, ctx.Err()
				}
			})

			var restore func()
			if scenario.handoff {
				restore = failCursorStartCommits(t, w)
			}
			w.cursor.AddRequest("spawn-failure", true)
			req := w.requestBySource(t, "spawn-failure")
			start := takeCursorStart(t, starts)
			var runner *sandrunv1.Runner
			if scenario.handoff {
				runner = w.stopAtPendingStart(t, req, start, sandrunv1.RunnerState_RUNNER_STATE_PREPARING)
				restore()
				w.startSuccessor(t)
			} else {
				current := w.request(t, req.GetRequestId())
				runner = w.waitRunner(t, current.GetRunnerId(), sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK)
			}
			if scenario.replayStarted {
				w.waitRunner(t, runner.GetRunnerId(), sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK)
			}
			w.fake.Update(w.osOrg, func(org *ownsandfake.Org) { org.DeletePending = true })
			close(allowFailure)

			failed := w.waitRunner(t, runner.GetRunnerId(), sandrunv1.RunnerState_RUNNER_STATE_FAILED)
			if failed.GetEndReason() != sandrunv1.RunnerEndReason_RUNNER_END_REASON_START_FAILED {
				t.Fatalf("runner failure reason = %s, want START_FAILED", failed.GetEndReason())
			}
			eventually(t, "attempt to delete the failed sandbox", func() bool { return w.fake.Calls("DeleteSandbox") > 0 })
			current := w.request(t, req.GetRequestId())
			claim, err := w.l.Agents.Claim(t.Context(), req.GetRequestId())
			if current.GetRunnerId() != runner.GetRunnerId() || current.GetState() != sandrunv1.RequestState_REQUEST_STATE_STARTING ||
				current.GetStartAttempts() != 1 || err != nil || claim.State != agent.ClaimHeld {
				t.Fatalf("request or claim changed before sandbox deletion: request %v, claim %v, error %v", current, claim, err)
			}

			w.fake.Update(w.osOrg, func(org *ownsandfake.Org) { org.DeletePending = false })
			for range work.MaxStartAttempts - 1 {
				replacement := takeCursorStart(t, starts)
				if replacement.sandboxID == start.sandboxID || replacement.execID == start.execID {
					t.Fatalf("retry reused the failed sandbox or exec: %v after %v", replacement, start)
				}
				start = replacement
			}
			ended := w.waitRequest(t, req.GetRequestId(), sandrunv1.RequestState_REQUEST_STATE_FAILED)
			if ended.GetEndReason() != sandrunv1.RequestEndReason_REQUEST_END_REASON_RUNNER_START_FAILED ||
				ended.GetStartAttempts() != work.MaxStartAttempts || !ended.GetQueuedAt().AsTime().Equal(req.GetQueuedAt().AsTime()) {
				t.Fatalf("request after retries = %v, want RUNNER_START_FAILED after %d attempts with queue time %v",
					ended, work.MaxStartAttempts, req.GetQueuedAt())
			}
			if active := w.fake.Active(w.osOrg); active != 0 {
				t.Fatalf("active sandboxes = %d, want 0", active)
			}
		})
	}
}

func TestCursorRetiresUnrecoverableStartBeforeRetry(t *testing.T) {
	t.Parallel()
	for _, legacy := range []bool{false, true} {
		name := "exec not found"
		if legacy {
			name = "first rollout"
		}
		t.Run(name, func(t *testing.T) {
			w := newCursorWorld(t, sandrunv1.GuestOs_GUEST_OS_LINUX)
			var missing atomic.Pointer[cursorWorkerStart]
			attached := make(chan cursorWorkerStart, 8)
			starts := recordCursorStarts(t, w, func(ctx context.Context, sandboxID, execID string, _ ownsand.AttachParams) (*ownsand.ExecResult, error) {
				select {
				case attached <- cursorWorkerStart{sandboxID, execID}:
				case <-ctx.Done():
					return nil, ctx.Err()
				}
				if m := missing.Load(); m != nil && m.sandboxID == sandboxID {
					return nil, connect.NewWireError(connect.CodeNotFound, errors.New("exec is no longer retained"))
				}
				<-ctx.Done()
				return nil, ctx.Err()
			})

			var saved cursorWorkerStart
			if legacy {
				w.cursor.AddRequest("saved", true)
				savedReq := w.requestBySource(t, "saved")
				saved = takeCursorStart(t, starts)
				if got := takeCursorStart(t, attached); got != saved {
					t.Fatalf("initial saved exec attachment = %v, want %v", got, saved)
				}
				savedReq = w.request(t, savedReq.GetRequestId())
				w.waitRunner(t, savedReq.GetRunnerId(), sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK)
			}
			restore := failCursorStartCommits(t, w)
			w.cursor.AddRequest("ambiguous", true)
			req := w.requestBySource(t, "ambiguous")
			start := takeCursorStart(t, starts)
			missing.Store(&start)
			original := w.stopAtPendingStart(t, req, start, sandrunv1.RunnerState_RUNNER_STATE_PREPARING)
			restore()
			if legacy {
				// Restore the pre-upgrade schema and make Goose apply the actual
				// migration to these rows while the old lease worker is stopped.
				// Version 28 is unused here, and the last migration is 34. A migration that
				// takes a later version must also be reversed below, with its schema
				// change, before it merges.
				if _, err := w.env.DB.Pool.Exec(t.Context(), `
					ALTER TABLE runner_profiles DROP COLUMN no_max_ttl;
					DROP INDEX requests_non_terminal_idx;
					ALTER TABLE requests DROP COLUMN pause_time, DROP COLUMN resume_queue_time, DROP COLUMN resume_queue_deadline, DROP COLUMN creation_priority;
					ALTER TABLE runners DROP COLUMN device_state;
					ALTER TABLE audit_events DROP COLUMN actor_client_id;
					DROP TABLE pending_agent_claims;
					ALTER TABLE webhook_deliveries DROP COLUMN codex_failed_organization_id, DROP COLUMN codex_failed_session_id;
					ALTER TABLE runners DROP COLUMN pending_program_exec_id, DROP COLUMN legacy_cursor_start;
					ALTER TABLE github_surplus_checks DROP COLUMN trim_surplus;
					DROP FUNCTION runner_label_stale(uuid);
					DROP FUNCTION runner_group_stale(uuid);
					ALTER TABLE github_runners DROP COLUMN registered_runner_group_id;
					DROP TRIGGER clear_github_jit_reservation ON github_runners;
					DROP FUNCTION clear_github_jit_reservation();
					ALTER TABLE github_runners DROP COLUMN jit_not_attempted;
					ALTER TABLE runners DROP COLUMN create_uncertain, DROP COLUMN create_billing_failures, DROP COLUMN create_billing_retry_after;
					ALTER TABLE organizations DROP COLUMN settings_revision;
					ALTER TABLE agent_claims DROP COLUMN operator_message_time, DROP COLUMN operator_message_uncertain_time;
					ALTER TABLE requests DROP COLUMN dev_workspace_path, DROP COLUMN dev_guest_os, DROP COLUMN dev_profile_name;
					DELETE FROM goose_db_version WHERE version_id IN (17, 18, 19, 20, 21, 22, 23, 24, 25, 26, 27, 29, 30, 31, 32, 33, 34);`); err != nil {
					t.Fatal(err)
				}
				if _, err := w.env.DB.Pool.Exec(t.Context(), `
					INSERT INTO instance_leases (lease_name, holder, expire_time)
					VALUES ('control-plane', 'old-instance', clock_timestamp() + interval '1 minute')`); err != nil {
					t.Fatal(err)
				}
				logger := slog.New(slog.DiscardHandler)
				if err := w.env.DB.Migrate(t.Context(), logger); err == nil || !strings.Contains(err.Error(), "stop pre-upgrade SandRun lease workers") {
					t.Fatalf("migration with an active old lease = %v", err)
				}
				if _, err := w.env.DB.Pool.Exec(t.Context(), "DELETE FROM instance_leases WHERE holder = 'old-instance'"); err != nil {
					t.Fatal(err)
				}
				if err := w.env.DB.Migrate(t.Context(), logger); err != nil {
					t.Fatal(err)
				}
			}

			w.fake.Update(w.osOrg, func(org *ownsandfake.Org) {
				org.DeleteError = connect.NewWireError(connect.CodeUnavailable, errors.New("injected sandbox cleanup failure"))
			})
			firstWrites := w.fake.Calls("WriteFile")
			replica := w.startSuccessor(t)
			if legacy {
				if got := takeCursorStart(t, attached); got != saved {
					t.Fatalf("saved exec after cutover = %v, want %v", got, saved)
				}
			} else if got := takeCursorStart(t, attached); got != start {
				t.Fatalf("unavailable exec attachment = %v, want %v", got, start)
			}
			eventually(t, "a failed sandbox cleanup", func() bool {
				return strings.Contains(replica.Logs.String(), "injected sandbox cleanup failure")
			})
			w.waitRunner(t, original.GetRunnerId(), sandrunv1.RunnerState_RUNNER_STATE_FAILED)
			assertHeld := func() {
				t.Helper()
				current := w.request(t, req.GetRequestId())
				if current.GetState() != sandrunv1.RequestState_REQUEST_STATE_STARTING || current.GetRunnerId() != original.GetRunnerId() || current.GetStartAttempts() != 1 {
					t.Fatalf("request during cleanup = %v", current)
				}
				claim, err := w.l.Agents.Claim(t.Context(), req.GetRequestId())
				if err != nil || claim.State != agent.ClaimHeld {
					t.Fatalf("claim during cleanup = %v, %v", claim, err)
				}
				if w.fake.Calls("WriteFile") != firstWrites {
					t.Fatal("credential written before the original sandbox ended")
				}
				select {
				case duplicate := <-starts:
					t.Fatalf("started %v before the original sandbox ended", duplicate)
				default:
				}
			}
			assertHeld()
			replica.StopBackground()

			w.fake.Update(w.osOrg, func(org *ownsandfake.Org) {
				org.DeleteError = nil
				org.DeletePending = true
			})
			replica = w.startSuccessor(t)
			if legacy {
				if got := takeCursorStart(t, attached); got != saved {
					t.Fatalf("saved exec after another handoff = %v, want %v", got, saved)
				}
			}
			eventually(t, "a nonterminal sandbox delete response", func() bool {
				return strings.Contains(replica.Logs.String(), "OwnSand has not confirmed the end of the Cursor sandbox")
			})
			assertHeld()
			select {
			case unexpected := <-attached:
				t.Fatalf("unexpected attachment while retiring the original sandbox = %v", unexpected)
			default:
			}

			w.fake.Update(w.osOrg, func(org *ownsandfake.Org) { org.DeletePending = false })
			replacement := takeCursorStart(t, starts)
			if replacement.sandboxID == start.sandboxID || replacement.execID == start.execID {
				t.Fatalf("replacement = %v, original = %v", replacement, start)
			}
			for _, sb := range w.fake.Sandboxes(w.osOrg) {
				if sb.GetSandboxId() == start.sandboxID && !ownsand.IsTerminal(sb.GetState()) {
					t.Fatalf("original sandbox is still %s", sb.GetState())
				}
			}
			current := w.request(t, req.GetRequestId())
			if current.GetRunnerId() == original.GetRunnerId() || current.GetStartAttempts() != 2 {
				t.Fatalf("request after cleanup = %v", current)
			}
		})
	}
}

func TestCursorSandboxLossReleasesWaitingClaim(t *testing.T) {
	t.Parallel()
	const (
		waiting       = sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK
		starting      = sandrunv1.RequestState_REQUEST_STATE_STARTING
		runnerFailed  = sandrunv1.RunnerState_RUNNER_STATE_FAILED
		requestFailed = sandrunv1.RequestState_REQUEST_STATE_FAILED
		runnerLost    = sandrunv1.RequestEndReason_REQUEST_END_REASON_RUNNER_LOST
		vendorID      = "bc-sandbox-lost"
	)
	for _, scenario := range []string{"waiting", "vendor_unavailable", "busy", "already_terminal", "rollback"} {
		t.Run(scenario, func(t *testing.T) {
			ctx := t.Context()
			timing := fastAgentTiming()
			timing.PollInterval = time.Hour // Run claim polls only at the steps that need them.
			w := newCursorWorldTiming(t, sandrunv1.GuestOs_GUEST_OS_LINUX, timing)
			w.cursor.AddRequest(vendorID, true)
			requestID := w.requestBySource(t, vendorID).GetRequestId()
			req := w.waitRequest(t, requestID, starting)
			runnerID := req.GetRunnerId()
			runner := w.waitRunner(t, runnerID, waiting)

			checkClaim := func(state agent.ClaimState, failures, releases int) {
				t.Helper()
				if c, err := w.l.Agents.Claim(ctx, requestID); err != nil || c.State != state {
					t.Fatalf("claim = %+v, %v, want state %v", c, err, state)
				}
				if f, r := w.cursor.FailAttempts(vendorID), w.cursor.ReleaseAttempts(vendorID); f != failures || r != releases {
					t.Fatalf("Cursor fail/release attempts = %d/%d, want %d/%d", f, r, failures, releases)
				}
			}
			checkClaim(agent.ClaimHeld, 0, 0)
			wantRequestReason := runnerLost
			var restoreCommits func()
			switch scenario {
			case "vendor_unavailable":
				w.cursor.FailClaimCalls(true)
			case "busy":
				w.cursor.Connect("sandrun-" + requestID)
				w.l.Agents.Poll(ctx)
				w.waitRunner(t, runnerID, sandrunv1.RunnerState_RUNNER_STATE_BUSY)
				w.waitRequest(t, requestID, sandrunv1.RequestState_REQUEST_STATE_RUNNING)
			case "already_terminal":
				// Model a terminal request with a held claim and an active runner.
				wantRequestReason = sandrunv1.RequestEndReason_REQUEST_END_REASON_RUNNER_START_FAILED
				if _, err := w.env.DB.Pool.Exec(ctx, `UPDATE requests SET state = $2, end_reason = $3, end_time = now()
					WHERE request_id = $1`, requestID, int16(requestFailed), int16(wantRequestReason)); err != nil {
					t.Fatal(err)
				}
			case "rollback":
				restoreCommits = rejectWorkTransitionCommit(t, w.workWorld, "runners", int16(waiting), int16(runnerFailed))
			}

			w.fake.EndSandbox(w.osOrg, runner.GetOwnsandSandboxId(), ownsandv1.SandboxEndReason_SANDBOX_END_REASON_LOST_ON_DEVICE,
				ownsandv1.SandboxState_SANDBOX_STATE_FAILED)
			if scenario == "rollback" {
				waitForRejectedWorkCommit(t, w.workWorld)
				if r := w.runner(t, runnerID); r.GetState() != waiting {
					t.Fatalf("runner state after rollback = %v, want %v", r.GetState(), waiting)
				}
				if r := w.request(t, requestID); r.GetState() != starting {
					t.Fatalf("request state after rollback = %v, want %v", r.GetState(), starting)
				}
				checkClaim(agent.ClaimHeld, 0, 0)
				restoreCommits()
			}

			runner = w.waitRunner(t, runnerID, runnerFailed)
			if runner.GetEndReason() != sandrunv1.RunnerEndReason_RUNNER_END_REASON_SANDBOX_ENDED || runner.GetOwnsandEndReason() != "LOST_ON_DEVICE" {
				t.Fatalf("runner end reasons = %v / %q", runner.GetEndReason(), runner.GetOwnsandEndReason())
			}
			req = w.waitRequest(t, requestID, requestFailed)
			if req.GetEndReason() != wantRequestReason {
				t.Fatalf("request end reason = %v, want %v", req.GetEndReason(), wantRequestReason)
			}
			switch scenario {
			case "vendor_unavailable":
				eventually(t, "logged immediate release failure", func() bool {
					return strings.Contains(w.env.Logs.String(), "request_claim_release_failed")
				})
				checkClaim(agent.ClaimHeld, 1, 0)
				w.cursor.FailClaimCalls(false)
				w.l.Agents.Poll(ctx)
				checkClaim(agent.ClaimReleased, 2, 0)
			case "busy", "already_terminal":
				w.env.Stop() // Drain the sandbox driver before checking that it made no call.
				checkClaim(agent.ClaimHeld, 0, 0)
				if scenario == "busy" {
					w.l.Agents.Poll(ctx)
					checkClaim(agent.ClaimReleased, 0, 1)
				}
			default:
				eventually(t, "the sandbox check releases the claim without a claim poll", func() bool {
					c, err := w.l.Agents.Claim(ctx, requestID)
					return err == nil && c.State == agent.ClaimReleased
				})
				checkClaim(agent.ClaimReleased, 1, 0)
			}
		})
	}
}

func TestCursorCredentialCleanupFailure(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		started bool
		reason  sandrunv1.RequestEndReason
	}{
		{"exit before start event", false, sandrunv1.RequestEndReason_REQUEST_END_REASON_RUNNER_START_FAILED},
		{"exit after start event", true, sandrunv1.RequestEndReason_REQUEST_END_REASON_RUNNER_LOST},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newCursorWorld(t, sandrunv1.GuestOs_GUEST_OS_LINUX)
			cleanupCode := int64(22)
			w.fake.SetExec(func(_ context.Context, _ string, p ownsand.ExecParams) (*ownsand.ExecResult, error) {
				result := &ownsand.ExecResult{ExecID: p.ExecID, Kind: ownsand.ExecResultExited, ExitCode: new(int64)}
				if !strings.Contains(p.Command[len(p.Command)-1], agent.LogFile) {
					return result, nil
				}
				if tc.started {
					now := time.Now()
					return nil, p.OnEvent(ownsand.ExecEvent{Kind: ownsand.ExecEventStarted, ExecID: p.ExecID, StartTime: &now})
				}
				result.ExitCode = &cleanupCode
				return result, nil
			}, func(_ context.Context, _, execID string, _ ownsand.AttachParams) (*ownsand.ExecResult, error) {
				return &ownsand.ExecResult{ExecID: execID, Kind: ownsand.ExecResultExited, ExitCode: &cleanupCode}, nil
			})
			const id = "credential-cleanup-failed"
			w.cursor.AddRequest(id, true)
			req := w.requestBySource(t, id)
			failed := w.waitRequest(t, req.GetRequestId(), sandrunv1.RequestState_REQUEST_STATE_FAILED)
			if failed.GetEndReason() != tc.reason {
				t.Fatalf("end reason = %s, want %s", failed.GetEndReason(), tc.reason)
			}
			eventually(t, "sandbox deletion", func() bool {
				return w.fake.Calls("DeleteSandbox") > 0 && w.fake.Active(w.osOrg) == 0
			})
			if (w.fake.Calls("AttachExec") > 0) != tc.started {
				t.Fatalf("unexpected attach count: %d", w.fake.Calls("AttachExec"))
			}
			logs := w.env.Logs.String()
			if !tc.started && !strings.Contains(logs, "exit code 22") {
				t.Error("the startup diagnostic lacks the cleanup exit code")
			}
			if strings.Contains(logs, cursorKey) {
				t.Error("the credential reached the log")
			}
		})
	}
}

// TestCursorFollowUpBeforeRelease: when a follow-up of a request arrives
// before the claim poller released the claim of the ended request, SandRun
// releases the earlier claim before it claims the follow-up, so that a
// later poll does not release the follow-up's claim (Cursor identifies a
// claim only by the request ID).
func TestCursorFollowUpBeforeRelease(t *testing.T) {
	t.Parallel()
	timing := fastAgentTiming()
	timing.PollInterval = time.Hour // the test runs the poller with Poll
	w := newCursorWorldTiming(t, sandrunv1.GuestOs_GUEST_OS_LINUX, timing)
	ctx := context.Background()
	w.cursor.AddRequest("bc-follow", true)
	first := w.requestBySource(t, "bc-follow")
	workerID := "sandrun-" + first.GetRequestId()
	runner := w.eventuallyBoundRunner(t, "runner waits for work", first.GetRequestId(), func(runner *sandrunv1.Runner) bool {
		return runner.GetState() == sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK
	})
	w.cursor.Connect(workerID)
	w.l.Agents.Poll(ctx)
	w.waitRequest(t, first.GetRequestId(), sandrunv1.RequestState_REQUEST_STATE_RUNNING)
	// The worker exits after its idle release timeout; Cursor frees its
	// claim, and SandRun's claim row stays held until the next poll.
	w.cursor.Disconnect(workerID)
	if err := w.guest.exitProgram(runner.GetOwnsandSandboxId(), 0); err != nil {
		t.Fatalf("exit the program: %v", err)
	}
	w.waitRequest(t, first.GetRequestId(), sandrunv1.RequestState_REQUEST_STATE_ENDED)
	if c, err := w.l.Agents.Claim(ctx, first.GetRequestId()); err != nil || c.State != agent.ClaimHeld {
		t.Fatalf("claim %+v %v", c, err)
	}
	w.cursor.AddRequest("bc-follow", true)
	second := w.requestBySource(t, "bc-follow#2")
	if c, err := w.l.Agents.Claim(ctx, first.GetRequestId()); err != nil || c.State != agent.ClaimReleased {
		t.Fatalf("earlier claim %+v %v", c, err)
	}
	w.l.Agents.Poll(ctx)
	if got, ok := w.cursor.Claim("bc-follow"); !ok || got != "sandrun-"+second.GetRequestId() {
		t.Fatalf("live claim %q %v", got, ok)
	}
	if n := w.cursor.Released("bc-follow"); n != 0 {
		t.Fatalf("%d releases of the follow-up's claim", n)
	}
}

// TestCursorDuplicateEvents: repeated created events and lists of the same
// pending request create one request and one claim.
func TestCursorDuplicateEvents(t *testing.T) {
	t.Parallel()
	w := newCursorWorld(t, sandrunv1.GuestOs_GUEST_OS_LINUX)
	w.fake.Update(w.osOrg, func(o *ownsandfake.Org) {
		o.CreateError = connect.NewWireError(connect.CodeUnavailable, errors.New("full"))
	})
	w.cursor.AddRequest("bc-dup", true)
	req := w.requestBySource(t, "bc-dup")
	for range 3 {
		w.cursor.Announce("bc-dup", 1)
	}
	w.cursor.DropStreams()
	eventually(t, "a new stream", func() bool { return w.cursor.Streams() == 1 })
	stays(t, "one request", func() bool {
		n := 0
		for _, r := range w.requests(t) {
			if strings.HasPrefix(r.GetSourceKey(), "bc-dup") {
				n++
			}
		}
		return n == 1 && w.cursor.ClaimCount("bc-dup") == 1
	})
	if w.request(t, req.GetRequestId()).GetState() != sandrunv1.RequestState_REQUEST_STATE_QUEUED {
		t.Fatalf("the request left the queue: %v", w.request(t, req.GetRequestId()))
	}
}

// TestCursorClaimEndsBeforeRunner: at the maximum queue wait and on a user
// cancellation, SandRun ends the waiting turn with `fail` and a message; a
// canceled entry that Cursor shows again is not claimed again.
func TestCursorClaimEndsBeforeRunner(t *testing.T) {
	t.Parallel()
	w := newCursorWorld(t, sandrunv1.GuestOs_GUEST_OS_LINUX)
	w.fake.Update(w.osOrg, func(o *ownsandfake.Org) {
		o.CreateError = connect.NewWireError(connect.CodeUnavailable, errors.New("full"))
	})

	w.cursor.AddRequest("bc-wait", true)
	waiting := w.requestBySource(t, "bc-wait")
	w.env.Clock.Advance(2 * time.Hour)
	r := w.waitRequest(t, waiting.GetRequestId(), sandrunv1.RequestState_REQUEST_STATE_EXPIRED)
	if r.GetEndReason() != sandrunv1.RequestEndReason_REQUEST_END_REASON_MAX_QUEUE_WAIT {
		t.Fatalf("end reason %v", r.GetEndReason())
	}
	eventually(t, "fail at max queue wait", func() bool {
		m, ok := w.cursor.Failed("bc-wait")
		return ok && strings.Contains(m, "maximum queue wait")
	})

	canceledDemand := w.cursor.AddRequest("bc-cancel", true)
	canceled := w.requestBySource(t, canceledDemand.ID)
	w.cancel(t, canceled.GetRequestId())
	eventually(t, "fail at cancel", func() bool {
		m, ok := w.cursor.Failed(canceledDemand.ID)
		return ok && strings.Contains(m, "canceled")
	})
	c, err := w.l.Agents.Claim(context.Background(), canceled.GetRequestId())
	if err != nil || c.State != agent.ClaimReleased {
		t.Fatalf("claim %+v %v", c, err)
	}
	// The admission worker handles stream events in order. Wait for the next
	// request so the original admission has finished before replaying it.
	w.cursor.AddRequest("bc-profile", true)
	queued := w.requestBySource(t, "bc-profile")
	const replayBarrier = "bc-after-replay"
	w.cursor.Announce(canceledDemand.ID, canceledDemand.CreatedAtMs)
	w.cursor.Announce(replayBarrier, canceledDemand.CreatedAtMs)
	// The worker can attempt the barrier claim only after it handles the replay.
	// Announce adds neither ID to the pending list. WatchCalls includes 404s.
	eventually(t, "claim attempt after the replay", func() bool {
		_, attempts, _ := w.cursor.WatchCalls()
		return slices.Contains(attempts, replayBarrier)
	})
	_, attempts, _ := w.cursor.WatchCalls()
	count := 0
	for _, id := range attempts {
		if id == canceledDemand.ID {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("claim attempts for %q after replay = %d, want 1", canceledDemand.ID, count)
	}
	if r := w.request(t, canceled.GetRequestId()); r.GetState() != sandrunv1.RequestState_REQUEST_STATE_CANCELED ||
		r.GetEndReason() != sandrunv1.RequestEndReason_REQUEST_END_REASON_CANCELED_BY_USER {
		t.Fatalf("original request after replay = %v, want canceled by user", r)
	}
	for _, r := range w.requests(t) {
		if r.GetSourceKey() == canceledDemand.ID+"#2" {
			t.Fatalf("replayed demand created a second request: %v", r)
		}
	}

	// Deleting the profile ends the queued request and fails its turn.
	if _, err := w.env.User(w.org.Admin).Profile.DeleteRunnerProfile(context.Background(), connect.NewRequest(&sandrunv1.DeleteRunnerProfileRequest{
		OrganizationId: w.org.ID, RunnerProfileId: w.profileID})); err != nil {
		t.Fatal(err)
	}
	if r := w.request(t, queued.GetRequestId()); r.GetEndReason() != sandrunv1.RequestEndReason_REQUEST_END_REASON_PROFILE_DELETED {
		t.Fatalf("request %v", r)
	}
	eventually(t, "fail at profile deletion", func() bool {
		m, ok := w.cursor.Failed("bc-profile")
		return ok && strings.Contains(m, "profile")
	})
	eventually(t, "the watch stops without a profile", func() bool { return w.cursor.Streams() == 0 })
}

func TestCursorClaimExpiresAtRunnerBinding(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name      string
		raceSweep bool
	}{
		{"binding", false},
		{"competing_sweep", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			// Binding and the competing sweep each need an application
			// connection while the fixture holder keeps the row lock. Only
			// that case raises the configured pool limit.
			var opts []testenv.Option
			if tc.raceSweep {
				opts = append(opts, testenv.WithPoolCapacityAtLeast(t, 2))
			}
			w := newCursorWorld(t, sandrunv1.GuestOs_GUEST_OS_LINUX, opts...)
			wait, resume := holdCreateSandbox(t, w.fake, 1)
			const key = "bc-binding-deadline"
			w.cursor.AddRequest(key, true)
			wait()
			req := w.requestBySource(t, key)
			if _, ok := w.cursor.Claim(key); !ok || req.GetState() != sandrunv1.RequestState_REQUEST_STATE_QUEUED {
				t.Fatalf("expected a held claim and queued request, got %v", req)
			}

			if tc.raceSweep {
				// Binding and sweeping each need an application pool connection.
				holder := holdTxOutsidePool(t, w.env, "SELECT 1 FROM requests WHERE request_id = $1 FOR UPDATE", req.GetRequestId())
				const query = "FROM requests WHERE request_id = $1 FOR UPDATE"
				w.env.Clock.Advance(time.Hour)
				resume()
				bindingPID := waitForLockWaiter(t, w.env, lockWait{blockerPID: holder.pid, query: query})
				// A failed check must not leave the pass running, and a
				// stalled pass must not hold the test until the package
				// timeout.
				passCtx, cancelPass := context.WithCancel(ctx)
				done := make(chan struct{})
				go func() {
					defer close(done)
					w.l.Engine.Pass(passCtx, w.org.ID)
				}()
				t.Cleanup(func() {
					cancelPass()
					select {
					case <-done:
					case <-time.After(lockWaitTimeout):
						t.Errorf("competing sweep pass did not exit within %s after cancellation", lockWaitTimeout)
					}
				})
				waitForLockWaiter(t, w.env, lockWait{blockerPID: holder.pid, query: query, earlierWaiterPID: bindingPID})
				holder.commit()
				select {
				case <-done:
				case <-time.After(lockWaitTimeout):
					t.Fatalf("competing sweep pass did not finish within %s after the holder committed", lockWaitTimeout)
				}
			} else {
				w.env.Clock.Advance(time.Hour)
				resume()
			}

			assertQueueExpiry(t, w.waitRequest(t, req.GetRequestId(), sandrunv1.RequestState_REQUEST_STATE_EXPIRED))
			eventually(t, "the claim is released after expiry", func() bool {
				claim, err := w.l.Agents.Claim(ctx, req.GetRequestId())
				message, ok := w.cursor.Failed(key)
				return err == nil && claim.State == agent.ClaimReleased && ok && strings.Contains(message, "maximum queue wait")
			})
			assertUnusedSandboxDeleted(t, w.fake, w.osOrg)
			if got := w.cursor.FailAttempts(key); got != 1 {
				t.Fatalf("vendor failure notifications: %d, want 1", got)
			}
		})
	}
}

func TestCursorClaimRejectedWithoutEligibleDevice(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		advance time.Duration
		state   sandrunv1.RequestState
		reason  sandrunv1.RequestEndReason
		message string
	}{
		{"before_deadline", time.Hour - time.Millisecond, sandrunv1.RequestState_REQUEST_STATE_FAILED,
			sandrunv1.RequestEndReason_REQUEST_END_REASON_NO_ELIGIBLE_DEVICE, "can run the runner profile"},
		{"at_deadline", time.Hour, sandrunv1.RequestState_REQUEST_STATE_EXPIRED,
			sandrunv1.RequestEndReason_REQUEST_END_REASON_MAX_QUEUE_WAIT, "maximum queue wait"},
		{"after_deadline", time.Hour + time.Millisecond, sandrunv1.RequestState_REQUEST_STATE_EXPIRED,
			sandrunv1.RequestEndReason_REQUEST_END_REASON_MAX_QUEUE_WAIT, "maximum queue wait"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newCursorWorld(t, sandrunv1.GuestOs_GUEST_OS_LINUX)
			w.fake.Update(w.osOrg, func(o *ownsandfake.Org) {
				o.CreateError = connect.NewWireError(connect.CodeFailedPrecondition, errors.New("no eligible device"))
			})
			wait, resume := holdCreateSandbox(t, w.fake, 1)
			const key = "bc-no-device"
			w.cursor.AddRequest(key, true)
			wait()
			req := w.requestBySource(t, key)
			holder := holdTxOutsidePool(t, w.env, "SELECT 1 FROM requests WHERE request_id = $1 FOR UPDATE", req.GetRequestId())
			resume()
			waitForLockWaiter(t, w.env, lockWait{blockerPID: holder.pid, query: "FROM requests WHERE request_id = $1 FOR UPDATE"})
			w.env.Clock.Advance(tc.advance)

			if _, held := w.cursor.Claim(key); !held || w.cursor.FailAttempts(key) != 0 {
				t.Fatal("Cursor claim changed before the terminal transaction could commit")
			}
			holder.commit()

			r := w.waitRequest(t, req.GetRequestId(), tc.state)
			if r.GetEndReason() != tc.reason || r.GetStartAttempts() != 0 || r.GetRunnerId() != "" {
				t.Fatalf("request after cold rejection: %v", r)
			}
			resp, err := w.env.User(w.org.Owner).Work.ListRunners(t.Context(), connect.NewRequest(&sandrunv1.ListRunnersRequest{
				OrganizationId: w.org.ID, IncludeEnded: true,
			}))
			if err != nil {
				t.Fatal(err)
			}
			runners := resp.Msg.GetRunners()
			if len(runners) != 1 || runners[0].GetState() != sandrunv1.RunnerState_RUNNER_STATE_FAILED ||
				runners[0].GetEndReason() != sandrunv1.RunnerEndReason_RUNNER_END_REASON_START_FAILED ||
				runners[0].GetOwnsandSandboxId() != "" || len(w.fake.Sandboxes(w.osOrg)) != 0 {
				t.Fatalf("cold rejection should fail only the runner start and leave no sandbox: %v", runners)
			}
			eventually(t, "vendor claim released with the request outcome", func() bool {
				claim, err := w.l.Agents.Claim(t.Context(), req.GetRequestId())
				message, ok := w.cursor.Failed(key)
				return err == nil && claim.State == agent.ClaimReleased && ok && strings.Contains(message, tc.message)
			})
			if got := w.cursor.FailAttempts(key); got != 1 {
				t.Fatalf("vendor failure notifications: %d, want 1", got)
			}
		})
	}
}

// TestCursorIntegrationDeletionKeepsHeldClaims: when the release of a
// queued request's claim fails at the profile deletion, the integration
// cannot be deleted until the claim poller released the claim.
func TestCursorIntegrationDeletionKeepsHeldClaims(t *testing.T) {
	t.Parallel()
	w := newCursorWorld(t, sandrunv1.GuestOs_GUEST_OS_LINUX)
	w.fake.Update(w.osOrg, func(o *ownsandfake.Org) {
		o.CreateError = connect.NewWireError(connect.CodeUnavailable, errors.New("full"))
	})
	ctx := context.Background()
	w.cursor.AddRequest("bc-held", true)
	req := w.requestBySource(t, "bc-held")
	w.cursor.FailClaimCalls(true)
	if _, err := w.env.User(w.org.Admin).Profile.DeleteRunnerProfile(ctx, connect.NewRequest(&sandrunv1.DeleteRunnerProfileRequest{
		OrganizationId: w.org.ID, RunnerProfileId: w.profileID})); err != nil {
		t.Fatal(err)
	}
	del := func() error {
		_, err := w.env.User(w.org.Admin).Integration.DeleteAgentIntegration(ctx, connect.NewRequest(&sandrunv1.DeleteAgentIntegrationRequest{
			OrganizationId: w.org.ID, AgentIntegrationId: w.integrationID}))
		return err
	}
	if err := del(); connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Fatalf("delete with a held claim: %v", err)
	}
	w.cursor.FailClaimCalls(false)
	eventually(t, "the poller releases the claim", func() bool {
		c, err := w.l.Agents.Claim(ctx, req.GetRequestId())
		return err == nil && c.State == agent.ClaimReleased
	})
	if m, ok := w.cursor.Failed("bc-held"); !ok || !strings.Contains(m, "profile") {
		t.Fatalf("fail message %q %v", m, ok)
	}
	if err := del(); err != nil {
		t.Fatal(err)
	}
}

func TestEndedRequestRetentionKeepsHeldCursorClaim(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	timing := fastAgentTiming()
	timing.PollInterval = time.Hour // Run claim polls explicitly.
	passes := make(chan chan struct{})
	fake := cursorfake.New(t, cursorKey, "sandrun-pool")
	w := startCursorWorld(t, sandrunv1.GuestOs_GUEST_OS_LINUX, timing, fake, func(o *app.Options) {
		o.DailyJobInterval = 50 * time.Millisecond
	}, testenv.WithExtension(func(r *app.Registry) error {
		// This job runs after both retention jobs. Pause here so the test can
		// inspect each result before the next pass.
		r.AddDailyJob(jobs.Job{Name: "retention_sentinel", Run: func(ctx context.Context, _ time.Time) (int64, error) {
			resume := make(chan struct{})
			select {
			case passes <- resume:
			case <-ctx.Done():
				return 0, ctx.Err()
			}
			select {
			case <-resume:
				return 0, nil
			case <-ctx.Done():
				return 0, ctx.Err()
			}
		}})
		return nil
	}))
	awaitPass := func() chan struct{} {
		select {
		case resume := <-passes:
			return resume
		case <-time.After(15 * time.Second):
			t.Fatal("timed out waiting for the retention sentinel")
			return nil
		}
	}
	resume := awaitPass()
	w.fake.Update(w.osOrg, func(o *ownsandfake.Org) {
		o.CreateError = connect.NewWireError(connect.CodeUnavailable, errors.New("full"))
	})
	const vendorID = "bc-retention"
	w.cursor.AddRequest(vendorID, true)
	requestID := w.requestBySource(t, vendorID).GetRequestId()
	w.cursor.FailClaimCalls(true)
	if _, err := w.env.User(w.org.Admin).Profile.DeleteRunnerProfile(ctx, connect.NewRequest(&sandrunv1.DeleteRunnerProfileRequest{
		OrganizationId: w.org.ID, RunnerProfileId: w.profileID,
	})); err != nil {
		t.Fatal(err)
	}
	w.waitRequest(t, requestID, sandrunv1.RequestState_REQUEST_STATE_CANCELED)

	pool := w.env.DB.Pool
	jobTime := w.env.Clock.Now()
	// Make the aged request and the controls visible to retention in the same transaction.
	if _, err := pool.Exec(ctx, `WITH aged AS (
		UPDATE requests SET end_time = $2::timestamptz - interval '31 days'
		WHERE request_id = $1
		RETURNING organization_id, runner_profile_id, kind, source, state, priority
	), controls AS (
		INSERT INTO requests (request_id, organization_id, runner_profile_id, kind, source, source_key,
			state, priority, queue_time, queue_deadline, end_time, create_time, update_time)
		SELECT gen_random_uuid(), organization_id, runner_profile_id, kind, source, control.source_key,
			CASE WHEN age IS NULL THEN $4::smallint ELSE state END, priority, $2, $2, $2 - age, $2, $2
		FROM aged CROSS JOIN (VALUES
			('old-unclaimed', interval '31 days'),
			('old-released', interval '31 days'),
			('at-cutoff', interval '30 days'),
			('inside-cutoff', interval '29 days'),
			('open', NULL)
		) AS control(source_key, age)
		RETURNING request_id, organization_id, source_key
	)
	INSERT INTO agent_claims (request_id, organization_id, agent_integration_id, vendor,
		vendor_request_id, worker_id, state, create_time, update_time)
	SELECT request_id, organization_id, $3, $5, source_key, 'released-worker', $6, $2, $2
	FROM controls WHERE source_key = 'old-released'`, requestID, jobTime, w.integrationID,
		sandrunv1.RequestState_REQUEST_STATE_RUNNING, sandrunv1.AgentVendor_AGENT_VENDOR_CURSOR, agent.ClaimReleased); err != nil {
		t.Fatal(err)
	}
	assertRequests := func(want ...string) {
		t.Helper()
		rows, err := pool.Query(ctx, "SELECT source_key FROM requests WHERE organization_id = $1 ORDER BY source_key", w.org.ID)
		if err != nil {
			t.Fatal(err)
		}
		keys, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil || !slices.Equal(keys, want) {
			t.Fatalf("requests after retention = %v, %v, want %v", keys, err, want)
		}
	}
	close(resume)
	resume = awaitPass()
	assertRequests("at-cutoff", vendorID, "inside-cutoff", "open")
	var claimCount int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM agent_claims WHERE organization_id = $1", w.org.ID).Scan(&claimCount); err != nil || claimCount != 1 {
		t.Fatalf("claims after retention = %d, %v, want only the held claim", claimCount, err)
	}
	w.assertOrganizationRetainedClaim(t, requestID, vendorID)
	t.Log("Retention removed the expired unclaimed and released requests and the released claim. It kept the held request and the cutoff controls.")

	attempts := w.cursor.FailAttempts(vendorID)
	w.l.Agents.Poll(ctx)
	if got := w.cursor.FailAttempts(vendorID); got != attempts+1 {
		t.Fatalf("Cursor fail attempts after polling = %d, want %d", got, attempts+1)
	}
	if _, err := w.env.User(w.org.Admin).Integration.DeleteAgentIntegration(ctx, connect.NewRequest(&sandrunv1.DeleteAgentIntegrationRequest{
		OrganizationId: w.org.ID, AgentIntegrationId: w.integrationID,
	})); connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Fatalf("DeleteAgentIntegration with retained claim = %v, want failed precondition", err)
	}
	if err := w.deleteOrganization(ctx); connect.CodeOf(err) != connect.CodeInternal {
		t.Fatalf("DeleteOrganization while Cursor returns 503 = %v, want internal", err)
	}
	if got := w.cursor.FailAttempts(vendorID); got != attempts+2 {
		t.Fatalf("Cursor fail attempts after organization deletion = %d, want %d", got, attempts+2)
	}
	w.assertOrganizationRetainedClaim(t, requestID, vendorID)
	t.Log("The poller and organization deletion retried release. Integration deletion remained blocked, and the vendor credential survived.")

	w.cursor.FailClaimCalls(false)
	w.l.Agents.Poll(ctx)
	if c, err := w.l.Agents.Claim(ctx, requestID); err != nil || c.State != agent.ClaimReleased {
		t.Fatalf("claim after polling = %+v, %v, want released", c, err)
	}
	if _, held := w.cursor.Claim(vendorID); held {
		t.Fatal("polling after recovery did not release the vendor claim")
	}
	close(resume)
	awaitPass()
	assertRequests("at-cutoff", "inside-cutoff", "open")
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM agent_claims WHERE organization_id = $1", w.org.ID).Scan(&claimCount); err != nil || claimCount != 0 {
		t.Fatalf("claims after release and retention = %d, %v, want none", claimCount, err)
	}
	t.Log("After Cursor recovered, the poller released the vendor claim and retention at the same cutoff deleted both rows.")
}

func TestCursorWatchPaginationRepeats(t *testing.T) {
	t.Parallel()
	const (
		firstToken  = "page-token-A"
		secondToken = "page-token-B"
		backoff     = 100 * time.Millisecond
	)
	for _, tc := range []struct {
		name  string
		extra []cursorfake.Page
		want  []string
	}{
		{name: "same token", want: []string{"", firstToken, "", firstToken}},
		{name: "cycle", extra: []cursorfake.Page{{NextPageToken: secondToken}}, want: []string{"", firstToken, secondToken, "", firstToken}},
	} {
		// The control holds the offending page back for longer than the
		// backoff. The wait is measured from the moment the fake finished
		// serving that page, so the delay must not count toward it.
		for _, delayed := range []bool{false, true} {
			name := tc.name
			var offendingDelay time.Duration
			if delayed {
				name += " delayed offending page"
				offendingDelay = 4 * backoff
			}
			t.Run(name, func(t *testing.T) {
				fake := cursorfake.New(t, cursorKey, "sandrun-pool")
				for _, id := range []string{"earlier", "offending", "recovered"} {
					fake.AddRequest(id, false)
				}
				pages := []cursorfake.Page{{Requests: []cursorfake.Request{{ID: "earlier"}}, NextPageToken: firstToken}}
				pages = append(pages, tc.extra...)
				pages = append(pages,
					cursorfake.Page{Requests: []cursorfake.Request{{ID: "offending"}}, NextPageToken: firstToken, StreamCursor: "invalid-cursor", Delay: offendingDelay},
					cursorfake.Page{NextPageToken: firstToken},
					cursorfake.Page{Requests: []cursorfake.Request{{ID: "recovered"}}, StreamCursor: "recovered-cursor"},
				)
				fake.ScriptPages(pages...)
				timing := fastAgentTiming()
				timing.BackoffMin = backoff
				w := startCursorWorld(t, sandrunv1.GuestOs_GUEST_OS_LINUX, timing, fake)
				eventually(t, "the Cursor recovery stream", func() bool { return fake.Streams() == 1 })
				w.requestBySource(t, "recovered")

				lists, claims, streams := fake.WatchCalls()
				var tokens []string
				for _, call := range lists {
					tokens = append(tokens, call.PageToken)
				}
				if !slices.Equal(tokens, tc.want) {
					t.Fatalf("list tokens = %q, want %q", tokens, tc.want)
				}
				if !slices.Equal(claims, []string{"earlier", "recovered"}) || !slices.Equal(streams, []string{"recovered-cursor"}) {
					t.Fatalf("claim calls = %q, stream cursors = %q", claims, streams)
				}
				offending := 1 + len(tc.extra)
				minimum := backoff - backoff/5
				served := lists[offending].Served
				if served.IsZero() {
					t.Fatal("the fake did not record when it finished serving the offending page")
				}
				if delayed && served.Sub(lists[offending].At) < offendingDelay {
					t.Fatalf("the offending page was served after %v, want at least the %v delay", served.Sub(lists[offending].At), offendingDelay)
				}
				if elapsed := lists[offending+1].At.Sub(served); elapsed < minimum {
					t.Errorf("fresh list started %v after the offending page was served, want at least %v", elapsed, minimum)
				}
				logs := w.env.Logs.String()
				if !strings.Contains(logs, `"msg":"vendor_watch_reconnect"`) || !strings.Contains(logs, `"cause":"error"`) {
					t.Error("the error reconnect was not logged")
				}
				if strings.Contains(logs, firstToken) || strings.Contains(logs, secondToken) {
					t.Error("a page token appeared in the logs")
				}
			})
		}
	}
}

// TestCursorWatchSkipsListRecordsWithoutID checks that an unclaimed list row
// without an ID creates no admission record and no provider claim, and that
// valid rows on the same and later pages are still admitted.
func TestCursorWatchSkipsListRecordsWithoutID(t *testing.T) {
	t.Parallel()
	fake := cursorfake.New(t, cursorKey, "sandrun-pool")
	fake.AddRequest("valid-first", false)
	fake.AddRequest("valid-second", false)
	fake.ScriptPages(
		cursorfake.Page{Requests: []cursorfake.Request{{ID: ""}, {ID: "valid-first"}}, NextPageToken: "next", StreamCursor: "first-cursor"},
		cursorfake.Page{Requests: []cursorfake.Request{{ID: "valid-second"}, {ID: ""}}, StreamCursor: "final-cursor"},
	)
	w := startCursorWorld(t, sandrunv1.GuestOs_GUEST_OS_LINUX, agent.Timing{}, fake)
	eventually(t, "the Cursor stream", func() bool { return fake.Streams() == 1 })
	w.requestBySource(t, "valid-first")
	w.requestBySource(t, "valid-second")

	_, claims, streams := fake.WatchCalls()
	if !slices.Equal(claims, []string{"valid-first", "valid-second"}) || !slices.Equal(streams, []string{"final-cursor"}) {
		t.Fatalf("claim calls = %q, stream cursors = %q", claims, streams)
	}
	var requests, claimRows int
	if err := w.env.DB.Pool.QueryRow(t.Context(), `SELECT
		(SELECT count(*) FROM requests WHERE organization_id = $1),
		(SELECT count(*) FROM agent_claims WHERE organization_id = $1 AND vendor_request_id = '')`, w.org.ID).Scan(&requests, &claimRows); err != nil {
		t.Fatal(err)
	}
	if requests != 2 || claimRows != 0 {
		t.Fatalf("%d requests and %d claims without a vendor request ID, want 2 requests and none", requests, claimRows)
	}
	if got := strings.Count(w.env.Logs.String(), `"msg":"vendor_list_record_invalid"`); got != 2 {
		t.Errorf("vendor_list_record_invalid logs = %d, want 2", got)
	}
}

func TestCursorWatchPaginationUsesFinalCursor(t *testing.T) {
	t.Parallel()
	fake := cursorfake.New(t, cursorKey, "sandrun-pool")
	fake.AddRequest("first", false)
	fake.AddRequest("second", false)
	fake.ScriptPages(
		cursorfake.Page{Requests: []cursorfake.Request{{ID: "first"}}, NextPageToken: "next", StreamCursor: "first-cursor"},
		cursorfake.Page{Requests: []cursorfake.Request{{ID: "second"}}, StreamCursor: "final-cursor"},
	)
	w := startCursorWorld(t, sandrunv1.GuestOs_GUEST_OS_LINUX, agent.Timing{}, fake)
	eventually(t, "the Cursor stream", func() bool { return fake.Streams() == 1 })
	w.requestBySource(t, "first")
	w.requestBySource(t, "second")

	lists, claims, streams := fake.WatchCalls()
	if len(lists) != 2 || lists[0].PageToken != "" || lists[1].PageToken != "next" {
		t.Errorf("list calls = %v, want the initial page then next", lists)
	}
	if !slices.Equal(claims, []string{"first", "second"}) || !slices.Equal(streams, []string{"final-cursor"}) {
		t.Fatalf("claim calls = %q, stream cursors = %q", claims, streams)
	}
}

func TestCursorWatchRelistsWhileClaimIsBlocked(t *testing.T) {
	t.Parallel()
	for _, source := range []string{"list", "stream"} {
		t.Run(source, func(t *testing.T) {
			fake := cursorfake.New(t, cursorKey, "sandrun-pool")
			first := fake.AddRequest("blocked", false)
			missed := fake.AddRequest("missed", false)
			resume := make(chan struct{})
			fake.HoldClaim(first.ID, resume)
			initial := cursorfake.Page{StreamCursor: "initial"}
			if source == "list" {
				initial.Requests = []cursorfake.Request{first}
			}
			fake.ScriptPages(initial,
				cursorfake.Page{Requests: []cursorfake.Request{first}, NextPageToken: "later"},
				cursorfake.Page{Requests: []cursorfake.Request{missed}}, // Empty cursor returns 410.
				cursorfake.Page{Requests: []cursorfake.Request{first, missed}, StreamCursor: "recovered"},
			)
			timing := fastAgentTiming()
			timing.BackoffMin, timing.BackoffMax = time.Hour, time.Hour
			w := startCursorWorldRelisting(t, sandrunv1.GuestOs_GUEST_OS_LINUX, timing, fake, 500*time.Millisecond)
			w.fake.Update(w.osOrg, func(o *ownsandfake.Org) {
				o.CreateError = connect.NewWireError(connect.CodeUnavailable, errors.New("full"))
			})
			eventually(t, "the initial Cursor stream", func() bool { return fake.Streams() == 1 })
			if source == "stream" {
				fake.Announce(first.ID, first.CreatedAtMs)
			}
			eventually(t, "the blocked Cursor claim", func() bool {
				_, attempts, _ := fake.WatchCalls()
				return len(attempts) > 0
			})
			eventually(t, "the stream after the scheduled and 410 relists", func() bool {
				_, _, cursors := fake.WatchCalls()
				return slices.Contains(cursors, "recovered")
			})
			lists, attempts, cursors := fake.WatchCalls()
			if len(lists) < 4 || lists[2].PageToken != "later" || len(cursors) < 3 || !slices.Equal(cursors[:3], []string{"initial", "", "recovered"}) {
				t.Fatalf("lists = %v, stream cursors = %q", lists, cursors)
			}
			if !slices.Equal(attempts, []string{first.ID}) {
				t.Fatalf("claim attempts while blocked = %q", attempts)
			}
			logs := w.env.Logs.String()
			if strings.Count(logs, `"cause":"scheduled"`) < 2 || strings.Contains(logs, `"cause":"error"`) {
				t.Fatal("expected two scheduled reconnects and no error backoff")
			}
			w.assertNoRequestsOrClaims(t)
			t.Logf("Cursor listed page %q and opened streams %q while the only claim attempt %q was still blocked", lists[2].PageToken, cursors[:3], first.ID)

			close(resume)
			for _, id := range []string{first.ID, missed.ID} {
				req := w.requestBySource(t, id)
				w.waitRequest(t, req.GetRequestId(), sandrunv1.RequestState_REQUEST_STATE_QUEUED)
				claim, err := w.l.Agents.Claim(t.Context(), req.GetRequestId())
				if err != nil || claim.VendorRequestID != id || claim.State != agent.ClaimHeld {
					t.Fatalf("stored claim for %q = %+v, error = %v", id, claim, err)
				}
			}
			_, attempts, _ = fake.WatchCalls()
			if !slices.Equal(attempts, []string{first.ID, missed.ID}) || len(w.requests(t)) != 2 {
				t.Fatalf("claim attempts after release = %q, want one for each SandRun request", attempts)
			}
			t.Logf("SandRun listed two queued requests over Connect and stored one held claim for each; Cursor attempts = %q", attempts)
		})
	}
}

func TestCursorWatchResumesAfterAdmissionOverflow(t *testing.T) {
	t.Parallel()
	for _, scenario := range []string{"stable prefix", "shrunken list", "changed marker"} {
		t.Run(scenario, func(t *testing.T) {
			w := newCursorWorld(t, sandrunv1.GuestOs_GUEST_OS_LINUX)
			resume := make(chan struct{})
			w.cursor.HoldClaim("blocked", resume)
			w.cursor.AddRequest("blocked", true)
			eventually(t, "the blocked Cursor claim", func() bool {
				_, attempts, _ := w.cursor.WatchCalls()
				return len(attempts) > 0
			})
			missed := w.cursor.AddRequest("missed", false)

			// Fill the queue with entries that remain in the scripted list
			// but return 404 when the worker tries to claim them.
			prefix := make([]cursorfake.Request, 100)
			want := []string{"blocked"}
			for i := range prefix {
				prefix[i].ID = "stale-" + strconv.Itoa(i)
				want = append(want, prefix[i].ID)
			}
			w.cursor.ScriptPages(
				cursorfake.Page{Requests: prefix, NextPageToken: "later"},
				cursorfake.Page{Requests: []cursorfake.Request{missed}, StreamCursor: "overflow"},
			)
			w.cursor.DropStreams()
			eventually(t, "the stream after the full queue", func() bool {
				_, _, cursors := w.cursor.WatchCalls()
				return slices.Contains(cursors, "overflow") && w.cursor.Streams() == 1
			})
			if !strings.Contains(w.env.Logs.String(), `"cause":"admission_queue_full"`) {
				t.Fatal("the later page did not overflow the admission queue")
			}
			close(resume)
			eventually(t, "the first batch of claim attempts", func() bool {
				_, attempts, _ := w.cursor.WatchCalls()
				return len(attempts) == len(want)
			})

			var recovery []cursorfake.Request
			var changed cursorfake.Request
			switch scenario {
			case "stable prefix":
				recovery = prefix
			case "changed marker":
				changed = w.cursor.AddRequest(prefix[0].ID, false)
				recovery = []cursorfake.Request{prefix[1], changed}
				want = append(want, changed.ID)
			}
			w.cursor.ScriptPages(
				cursorfake.Page{Requests: recovery, NextPageToken: "later", StreamCursor: "intermediate"},
				cursorfake.Page{Requests: []cursorfake.Request{missed}, StreamCursor: "recovered"},
			)
			w.cursor.DropStreams()
			eventually(t, "the recovery stream", func() bool {
				_, _, cursors := w.cursor.WatchCalls()
				return slices.Contains(cursors, "recovered")
			})
			w.requestBySource(t, missed.ID)
			wantRequests := 2
			if changed.ID != "" {
				wantRequests++
				req := w.requestBySource(t, changed.ID)
				claim, err := w.l.Agents.Claim(t.Context(), req.GetRequestId())
				if err != nil || claim.DemandMarker != strconv.FormatInt(changed.CreatedAtMs, 10) {
					t.Fatalf("stored claim for changed demand = %+v, error = %v", claim, err)
				}
			}
			if n := len(w.requests(t)); n != wantRequests {
				t.Errorf("SandRun requests = %d, want %d", n, wantRequests)
			}
			_, attempts, cursors := w.cursor.WatchCalls()
			want = append(want, missed.ID)
			if !slices.Equal(attempts, want) {
				t.Fatalf("claim attempts = %q, want %q", attempts, want)
			}
			if len(cursors) != 3 || !slices.Equal(cursors[1:], []string{"overflow", "recovered"}) {
				t.Fatalf("stream cursors = %q, want the initial cursor then overflow and recovered", cursors)
			}
		})
	}
}

// TestCursorWatchOffersFailedEntryAgainDuringOverflow checks that an entry
// whose admission failed is not bypassed by later overflowing lists.
func TestCursorWatchOffersFailedEntryAgainDuringOverflow(t *testing.T) {
	t.Parallel()
	w := newCursorWorld(t, sandrunv1.GuestOs_GUEST_OS_LINUX)
	resume := make(chan struct{})
	w.cursor.HoldClaim("blocked", resume)
	w.cursor.AddRequest("blocked", true)
	eventually(t, "the blocked Cursor claim", func() bool {
		_, attempts, _ := w.cursor.WatchCalls()
		return len(attempts) > 0
	})
	early := w.cursor.AddRequest("early", false)
	missed := w.cursor.AddRequest("missed", false)
	w.cursor.FailClaimOnce(early.ID)

	// The first page fills the queue behind the blocked claim; the second
	// page overflows it, so every entry of the first page is bypassed later.
	prefix := []cursorfake.Request{early}
	for i := 0; i < 99; i++ {
		prefix = append(prefix, cursorfake.Request{ID: "stale-" + strconv.Itoa(i)})
	}
	w.cursor.ScriptPages(
		cursorfake.Page{Requests: prefix, NextPageToken: "later"},
		cursorfake.Page{Requests: []cursorfake.Request{missed}, StreamCursor: "overflow"},
	)
	w.cursor.DropStreams()
	eventually(t, "the stream after the full queue", func() bool {
		_, _, cursors := w.cursor.WatchCalls()
		return slices.Contains(cursors, "overflow") && w.cursor.Streams() == 1
	})
	close(resume)
	// The watcher admits one entry at a time. It starts the claim of the next
	// queued entry, stale-0, only after it recorded the failure of early, so
	// the attempt for stale-0 shows that the recovery list finds the failure.
	eventually(t, "the claim attempt after the failed claim", func() bool {
		attempts := claimAttempts(w.cursor)
		return slices.Contains(attempts, early.ID) && slices.Contains(attempts, "stale-0")
	})

	// A later list overflows again with the same prefix.
	w.cursor.ScriptPages(
		cursorfake.Page{Requests: prefix, NextPageToken: "later"},
		cursorfake.Page{Requests: []cursorfake.Request{missed}, StreamCursor: "recovered"},
	)
	w.cursor.DropStreams()
	eventually(t, "the second admission attempt of the failed entry", func() bool {
		return w.cursor.ClaimCount(early.ID) == 1
	})
	n := 0
	for _, id := range claimAttempts(w.cursor) {
		if id == early.ID {
			n++
		}
	}
	if n != 2 {
		t.Fatalf("claim attempts of %q = %d, want 2", early.ID, n)
	}
	if got := w.cursor.ClaimCount(early.ID); got != 1 {
		t.Fatalf("successful claims of %q = %d, want 1", early.ID, got)
	}
}

func claimAttempts(f *cursorfake.Fake) []string {
	_, attempts, _ := f.WatchCalls()
	return attempts
}

// TestCursorDeletionRefusedWhileClaimInFlight deletes an organization while
// one Cursor claim call is in flight and one request waits behind it. The
// in-flight claim has a pending marker, so the agent layer's precheck refuses
// the deletion before any hook's Prepare runs. The refusal must leave the
// claim call, the stream and the queued request untouched: the vendor
// watchers are stopped only by a deletion that passed the precheck. After the
// claim settles, the deletion completes.
func TestCursorDeletionRefusedWhileClaimInFlight(t *testing.T) {
	t.Parallel()
	fake := cursorfake.New(t, cursorKey, "sandrun-pool")
	resume := make(chan struct{})
	releaseClaim := sync.OnceFunc(func() { close(resume) })
	t.Cleanup(releaseClaim)
	canceled := fake.HoldClaim("blocked", resume)
	fake.AddRequest("blocked", false)
	fake.AddRequest("queued", false)
	w := startCursorWorld(t, sandrunv1.GuestOs_GUEST_OS_LINUX, agent.Timing{}, fake)
	eventually(t, "the Cursor stream and blocked claim", func() bool {
		_, attempts, _ := fake.WatchCalls()
		return fake.Streams() == 1 && len(attempts) > 0
	})

	// The refused deletion must not add a list or a stream, so the queued
	// request reaches its claim through the original watcher.
	listsBefore, _, streamsBefore := fake.WatchCalls()
	err := deleteSandRunOrg(t.Context(), w.env, w.org)
	if connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Fatalf("DeleteOrganization with a claim in flight = %v, want failed_precondition", err)
	}
	// The refusal happened before the watchers were stopped.
	stays(t, "the claim call, the stream and the claim attempts after the refused deletion", func() bool {
		select {
		case <-canceled:
			return false
		default:
		}
		lists, attempts, streams := fake.WatchCalls()
		return fake.Streams() == 1 && slices.Equal(attempts, []string{"blocked"}) &&
			len(lists) == len(listsBefore) && slices.Equal(streams, streamsBefore)
	})

	releaseClaim()
	// The settled claim lets the watcher admit the queued request. Wait for
	// that claim before the first retry, so that a retry cannot pass because
	// the queued request was dropped.
	eventually(t, "the claim attempts of the blocked and the queued request", func() bool {
		_, attempts, _ := fake.WatchCalls()
		return slices.Equal(attempts, []string{"blocked", "queued"})
	})
	eventually(t, "the claims of the blocked and the queued request", func() bool {
		return fake.ClaimCount("blocked") == 1 && fake.ClaimCount("queued") == 1
	})
	listsAfter, _, streamsAfter := fake.WatchCalls()
	if len(listsAfter) != len(listsBefore) || !slices.Equal(streamsAfter, streamsBefore) {
		t.Fatalf("pending lists = %d and stream cursors = %q after the release, want %d and %q as before the refused deletion", len(listsAfter), streamsAfter, len(listsBefore), streamsBefore)
	}
	// A retry can still meet a claim that a watcher admitted in the meantime.
	eventually(t, "organization deletion after the claim settled", func() bool {
		err := deleteSandRunOrg(t.Context(), w.env, w.org)
		if err != nil && connect.CodeOf(err) != connect.CodeFailedPrecondition {
			t.Fatal(err)
		}
		return err == nil
	})
	t.Log("DeleteOrganization was refused while a claim was in flight, left the claim call and stream running, and completed after the claim settled.")
}

// TestCursorWatchReconnect: after the stream drops, SandRun reconnects with
// backoff, lists again and claims a request whose created event it missed.
func TestCursorWatchReconnect(t *testing.T) {
	t.Parallel()
	w := newCursorWorld(t, sandrunv1.GuestOs_GUEST_OS_LINUX)
	w.fake.Update(w.osOrg, func(o *ownsandfake.Org) {
		o.CreateError = connect.NewWireError(connect.CodeUnavailable, errors.New("full"))
	})
	lists := w.cursor.Lists()
	// Queue the request silently (no created event) before the stream drops, so
	// it is already pending when the reconnect lists. Dropping first would let
	// the reconnect list snapshot before the enqueue and miss the request.
	w.cursor.AddRequest("bc-missed", false)
	w.cursor.DropStreams()
	w.requestBySource(t, "bc-missed")
	if w.cursor.Lists() <= lists {
		t.Fatal("no list after the reconnect")
	}
	if !strings.Contains(w.env.Logs.String(), `"msg":"vendor_watch_reconnect","organization_id"`) || !strings.Contains(w.env.Logs.String(), `"cause":"error"`) {
		t.Fatal("the reconnect was not logged")
	}
}

func TestCursorWatchSSEPayloadBoundary(t *testing.T) {
	t.Parallel()
	const limit = 1 << 20
	w := newCursorWorld(t, sandrunv1.GuestOs_GUEST_OS_LINUX)

	payload := func(req cursorfake.Request, extra int) string {
		prefix := fmt.Sprintf(`{"id":%q,"createdAtMs":%d,"pad":"`, req.ID, req.CreatedAtMs)
		return prefix + strings.Repeat("x", limit-len(prefix)-2+extra) + `"}`
	}
	frame := func(req cursorfake.Request, extra int) string {
		return "event: created\r\nid: boundary\r\ndata: " + payload(req, extra) + "\r\n\r\n"
	}

	valid := w.cursor.AddRequest("bc-at-limit", false)
	if len(payload(valid, 0)) != limit {
		t.Fatal("valid fixture does not carry exactly 1 MiB")
	}
	if sent := w.cursor.SendRawToStreams(frame(valid, 0)); sent != 1 {
		t.Fatalf("sent the valid frame to %d streams, want 1", sent)
	}
	eventually(t, "the 1 MiB event claim", func() bool { return w.cursor.ClaimCount(valid.ID) == 1 })
	w.requestBySource(t, valid.ID)
	if got := w.cursor.ClaimCount(valid.ID); got != 1 {
		t.Fatalf("valid event claims = %d, want exactly 1", got)
	}

	overLimit := w.cursor.AddRequest("bc-over-limit", false)
	afterError := w.cursor.AddRequest("bc-after-error", false)
	w.cursor.ScriptPages(cursorfake.Page{StreamCursor: "cursor-after-boundary-error"})
	_, _, streamCursors := w.cursor.WatchCalls()
	reconnectLists := w.cursor.Lists()
	raw := frame(overLimit, 1) + frame(afterError, 0)
	if sent := w.cursor.SendRawToStreams(raw); sent != 1 {
		t.Fatalf("sent the over-limit frames to %d streams, want 1", sent)
	}
	eventually(t, "a watcher reconnect after the parser error", func() bool {
		_, _, cursors := w.cursor.WatchCalls()
		return w.cursor.Lists() > reconnectLists && len(cursors) > len(streamCursors)
	})
	if got := w.cursor.ClaimCount(overLimit.ID); got != 0 {
		t.Errorf("over-limit event claims = %d, want 0", got)
	}
	if got := w.cursor.ClaimCount(afterError.ID); got != 0 {
		t.Errorf("event after the over-limit frame claims = %d, want 0", got)
	}
	if !strings.Contains(w.env.Logs.String(), `"msg":"vendor_watch_reconnect"`) || !strings.Contains(w.env.Logs.String(), `"cause":"error"`) {
		t.Fatal("the parser error did not use the watcher reconnect path")
	}
}

func TestCursorWatchReconnectExpiredCursor(t *testing.T) {
	t.Parallel()
	fake := cursorfake.New(t, cursorKey, "sandrun-pool")
	fake.AddRequest("bc-relisted", false)
	fake.ScriptPages(cursorfake.Page{}, cursorfake.Page{
		Requests: []cursorfake.Request{{ID: "bc-relisted"}}, StreamCursor: "fresh-cursor",
	})
	timing := fastAgentTiming()
	timing.BackoffMin, timing.BackoffMax = time.Hour, time.Hour
	w := startCursorWorld(t, sandrunv1.GuestOs_GUEST_OS_LINUX, timing, fake)
	eventually(t, "the Cursor watch after a 410", func() bool { return fake.Streams() == 1 })
	w.requestBySource(t, "bc-relisted")
	lists, claims, streams := fake.WatchCalls()
	if len(lists) != 2 || !slices.Equal(claims, []string{"bc-relisted"}) || !slices.Equal(streams, []string{"", "fresh-cursor"}) {
		t.Fatalf("after Cursor 410: got %d lists, claims %q, stream cursors %q", len(lists), claims, streams)
	}
	logs := w.env.Logs.String()
	if !strings.Contains(logs, `"status":410`) || strings.Count(logs, `"cause":"scheduled"`) != 1 || strings.Contains(logs, `"cause":"error"`) {
		t.Fatal("Cursor did not log HTTP 410 and a single scheduled reconnect")
	}
	t.Log("Cursor immediately relisted after HTTP 410 and admitted the pending request once")
}

// TestCursorWindowsNeedsGitBash: on Windows, Prepare fails clearly when
// the guest has no Git Bash, and the request returns to the queue.
func TestCursorWindowsNeedsGitBash(t *testing.T) {
	t.Parallel()
	w := newCursorWorld(t, sandrunv1.GuestOs_GUEST_OS_WINDOWS)
	// Allow one sandbox after recording the queue time. Withhold capacity
	// again so a retry cannot race the requeue assertions.
	var allowCreate atomic.Bool
	noCapacity := connect.NewWireError(connect.CodeUnavailable, errors.New("no capacity"))
	w.fake.SetCreateHook(func(context.Context) error {
		if allowCreate.CompareAndSwap(true, false) {
			return nil
		}
		return noCapacity
	})
	w.guest.mu.Lock()
	w.guest.installCode = 14
	w.guest.mu.Unlock()
	const queued = sandrunv1.RequestState_REQUEST_STATE_QUEUED
	w.cursor.AddRequest("bc-win", true)
	req := w.requestBySource(t, "bc-win")
	if req.GetState() != queued || req.GetStartAttempts() != 0 || req.GetQueuedAt() == nil {
		t.Fatalf("initial request must be queued with a timestamp and no start attempts: %v", req)
	}
	originalQueueTime := req.GetQueuedAt().AsTime()
	// Distinguish the queue time from the failure time without expiring a
	// runner reservation that the dispatcher made before the capacity change.
	w.env.Clock.Advance(time.Second)
	allowCreate.Store(true)

	var requeued *sandrunv1.Request
	eventually(t, "the request requeues after one failed start", func() bool {
		requeued = w.request(t, req.GetRequestId())
		return requeued.GetState() == queued && requeued.GetStartAttempts() == 1
	})
	if got := requeued.GetQueuedAt().AsTime(); requeued.GetQueuedAt() == nil || !got.Equal(originalQueueTime) {
		t.Fatalf("queue time after the failed start = %v, want %v", requeued.GetQueuedAt(), originalQueueTime)
	}
	eventually(t, "the missing Git Bash diagnostic after requeue", func() bool {
		return strings.Contains(w.env.Logs.String(), "Cursor workers on Windows need Git for Windows with Git Bash in the guest image")
	})
	if !strings.Contains(w.guest.all(), "irm 'https://cursor.com/install?win32=true' | iex") {
		t.Fatal("no Windows install script")
	}
	t.Logf("After one failed Windows start, the request returned to QUEUED with its original timestamp %s", originalQueueTime)
}

func TestCursorPreparationTimeoutFailsRunner(t *testing.T) {
	t.Parallel()
	w := newCursorWorld(t, sandrunv1.GuestOs_GUEST_OS_LINUX)
	w.guest.mu.Lock()
	w.guest.installTimedOut = true
	w.guest.mu.Unlock()
	w.cursor.AddRequest("bc-timeout", true)
	req := w.requestBySource(t, "bc-timeout")
	failed := w.waitRequest(t, req.GetRequestId(), sandrunv1.RequestState_REQUEST_STATE_FAILED)
	if got := failed.GetEndReason(); got != sandrunv1.RequestEndReason_REQUEST_END_REASON_RUNNER_START_FAILED {
		t.Fatalf("request end reason = %v, want runner start failure", got)
	}
	logs := w.env.Logs.String()
	if !strings.Contains(logs, "install the Cursor agent CLI: timed out") || !strings.Contains(logs, `"cause":"prepare_failed"`) {
		t.Fatal("preparation timeout failure was not logged")
	}
	if strings.Contains(w.guest.all(), agent.LogFile) {
		t.Fatal("SandRun started the runner after its preparation timed out")
	}
}

// TestCursorOrganizationDeletion: deleting the organization stops the
// watch and fails the queued request's turn while the key still exists; a
// failed release stops the deletion.
func TestCursorOrganizationDeletion(t *testing.T) {
	t.Parallel()
	w := newCursorWorld(t, sandrunv1.GuestOs_GUEST_OS_LINUX)
	w.fake.Update(w.osOrg, func(o *ownsandfake.Org) {
		o.CreateError = connect.NewWireError(connect.CodeUnavailable, errors.New("full"))
	})
	w.cursor.AddRequest("bc-org", true)
	req := w.requestBySource(t, "bc-org")
	// A release that fails stops the deletion and keeps the claim.
	w.cursor.FailClaimCalls(true)
	if _, err := w.env.User(w.org.Owner).Organization.DeleteOrganization(context.Background(), connect.NewRequest(&sandrunv1.DeleteOrganizationRequest{OrganizationId: w.org.ID})); err == nil {
		t.Fatal("the deletion went on after a failed release")
	}
	if c, err := w.l.Agents.Claim(context.Background(), req.GetRequestId()); err != nil || c.State != agent.ClaimHeld {
		t.Fatalf("claim %+v %v", c, err)
	}
	if _, ok := w.cursor.Claim("bc-org"); !ok {
		t.Fatal("the vendor claim is gone")
	}
	eventually(t, "the Cursor watch resumes after the failed release", func() bool {
		return w.cursor.Streams() == 1
	})
	w.cursor.FailClaimCalls(false)
	w.cursor.AddRequest("bc-after", true)
	w.requestBySource(t, "bc-after")
	if _, err := w.env.User(w.org.Owner).Organization.DeleteOrganization(context.Background(), connect.NewRequest(&sandrunv1.DeleteOrganizationRequest{OrganizationId: w.org.ID})); err != nil {
		t.Fatal(err)
	}
	if m, ok := w.cursor.Failed("bc-org"); !ok || !strings.Contains(m, "organization") {
		t.Fatalf("fail message %q %v", m, ok)
	}
	eventually(t, "the watch stops", func() bool { return w.cursor.Streams() == 0 })
	stays(t, "the deleted organization's watch stays stopped", func() bool { return w.cursor.Streams() == 0 })
}

func TestCursorOrganizationDeletionKeepsTerminalHeldClaims(t *testing.T) {
	t.Parallel()
	timing := fastAgentTiming()
	timing.PollInterval = time.Hour // Keep the poller from releasing the claims during the test.
	w := newCursorWorldTiming(t, sandrunv1.GuestOs_GUEST_OS_LINUX, timing)
	w.fake.Update(w.osOrg, func(o *ownsandfake.Org) {
		o.CreateError = connect.NewWireError(connect.CodeUnavailable, errors.New("full"))
	})
	ctx := t.Context()
	type request struct {
		vendorID string
		id       string
		attempts int
	}
	claims := []request{{vendorID: "bc-ended-first"}, {vendorID: "bc-ended-second"}}
	for i := range claims {
		w.cursor.AddRequest(claims[i].vendorID, true)
		claims[i].id = w.requestBySource(t, claims[i].vendorID).GetRequestId()
	}

	w.cursor.FailClaimCalls(true)
	if _, err := w.env.User(w.org.Owner).Profile.DeleteRunnerProfile(ctx, connect.NewRequest(&sandrunv1.DeleteRunnerProfileRequest{
		OrganizationId: w.org.ID, RunnerProfileId: w.profileID,
	})); err != nil {
		t.Fatal(err)
	}
	for i := range claims {
		w.waitRequest(t, claims[i].id, sandrunv1.RequestState_REQUEST_STATE_CANCELED)
		claims[i].attempts = w.cursor.FailAttempts(claims[i].vendorID)
	}

	if err := w.deleteOrganization(ctx); connect.CodeOf(err) != connect.CodeInternal {
		t.Fatalf("DeleteOrganization while Cursor returns 503 = %v, want internal", err)
	}
	for _, c := range claims {
		w.assertOrganizationRetainedClaim(t, c.id, c.vendorID)
		if got := w.cursor.FailAttempts(c.vendorID); got != c.attempts+1 {
			t.Fatalf("Cursor fail attempts for %s = %d, want %d", c.vendorID, got, c.attempts+1)
		}
	}
	t.Log("Cursor returned 503 for both ended claims. SandRun kept both claims, the organization and the credential.")

	w.cursor.FailClaimCalls(false)
	if err := w.deleteOrganization(ctx); err != nil {
		t.Fatalf("DeleteOrganization after Cursor recovered: %v", err)
	}
	for _, c := range claims {
		if _, held := w.cursor.Claim(c.vendorID); held || w.cursor.FailAttempts(c.vendorID) != c.attempts+2 {
			t.Fatalf("Cursor did not clear the retained claim for %s on the successful deletion retry", c.vendorID)
		}
	}
	if err := w.getOrganization(ctx); connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatalf("GetOrganization after successful deletion = %v, want not found", err)
	}
	t.Log("The next deletion call cleared both vendor claims and removed the organization.")
}

func TestCursorOrganizationDeletionReleasesBusyRunnerClaim(t *testing.T) {
	t.Parallel()
	timing := fastAgentTiming()
	timing.PollInterval = time.Hour // Prevent a background release after the work hook ends the request.
	w := newCursorWorldTiming(t, sandrunv1.GuestOs_GUEST_OS_LINUX, timing)
	const id = "bc-busy"
	w.cursor.AddRequest(id, true)
	req := w.requestBySource(t, id)
	workerID, held := w.cursor.Claim(id)
	if !held {
		t.Fatal("Cursor has no claim for the request")
	}
	w.eventuallyBoundRunner(t, "runner waits for work", req.GetRequestId(), func(runner *sandrunv1.Runner) bool {
		return runner.GetState() == sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK
	})
	w.cursor.Connect(workerID)
	w.l.Agents.Poll(t.Context())
	running := w.waitRequest(t, req.GetRequestId(), sandrunv1.RequestState_REQUEST_STATE_RUNNING)
	w.waitRunner(t, running.GetRunnerId(), sandrunv1.RunnerState_RUNNER_STATE_BUSY)

	if err := w.deleteOrganization(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, held := w.cursor.Claim(id); held {
		t.Fatal("Cursor still holds the busy runner's claim after deletion")
	}
	if released := w.cursor.Released(id); released != 1 {
		t.Fatalf("Cursor release count = %d, want 1", released)
	}
	if err := w.getOrganization(t.Context()); connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatalf("GetOrganization after successful deletion = %v, want not found", err)
	}
	t.Log("Deletion ended the busy runner and cleared its vendor claim once before removing the organization.")
}

// cursorRequestReadFault cancels one GetRequest query for the selected
// request. It leaves the joined claim query and the RPC context usable.
type cursorRequestReadFault struct {
	requestID atomic.Pointer[string]
}

func (f *cursorRequestReadFault) TraceQueryStart(ctx context.Context, _ *pgx.Conn, q pgx.TraceQueryStartData) context.Context {
	const getRequest = "SELECT " + work.RequestColumns + " FROM requests WHERE organization_id = $1 AND request_id = $2"
	if q.SQL == getRequest {
		if id := f.requestID.Load(); id != nil && q.Args[1] == *id && f.requestID.CompareAndSwap(id, nil) {
			queryCtx, cancel := context.WithCancel(ctx)
			cancel()
			return queryCtx
		}
	}
	return ctx
}

func (*cursorRequestReadFault) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

// TestCursorOrganizationDeletionRequestReadFailure faults the follow-up
// request read after the agent hook has found a held claim.
func TestCursorOrganizationDeletionRequestReadFailure(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	fake := cursorfake.New(t, cursorKey, "sandrun-pool")
	fault := &cursorRequestReadFault{}
	timing := fastAgentTiming()
	timing.PollInterval = time.Hour
	w := startCursorWorld(t, sandrunv1.GuestOs_GUEST_OS_LINUX, timing, fake, func(o *app.Options) {
		cfg := o.DB.Pool.Config()
		cfg.ConnConfig.Tracer = fault
		pool, err := pgxpool.NewWithConfig(ctx, cfg)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(pool.Close)
		o.DB = &db.DB{Pool: pool}
	})
	eventually(t, "the Cursor stream", func() bool { return fake.Streams() == 1 })
	w.fake.Update(w.osOrg, func(o *ownsandfake.Org) {
		o.CreateError = connect.NewWireError(connect.CodeUnavailable, errors.New("full"))
	})
	const id = "bc-request-read-failed"
	fake.AddRequest(id, true)
	requestID := w.requestBySource(t, id).GetRequestId()
	w.waitRequest(t, requestID, sandrunv1.RequestState_REQUEST_STATE_QUEUED)
	fault.requestID.Store(&requestID)
	err := w.deleteOrganization(ctx)
	if fault.requestID.Load() != nil {
		t.Fatal("the follow-up request read did not receive the fault")
	}
	if connect.CodeOf(err) != connect.CodeCanceled {
		t.Fatalf("DeleteOrganization with a canceled request read = %v, want canceled", err)
	}
	if !strings.Contains(w.env.Logs.String(), "load request "+requestID+" for held vendor claim") {
		t.Fatal("the agent hook did not report the failed follow-up request read")
	}
	w.assertOrganizationRetainedClaim(t, requestID, id)
	if attempts := fake.FailAttempts(id); attempts != 0 {
		t.Fatalf("Cursor fail attempts after a failed request read = %d, want 0", attempts)
	}
	t.Log("The request read was canceled. The RPC returned canceled and retained the organization, credential and claim without a vendor call.")

	if err := w.deleteOrganization(ctx); err != nil {
		t.Fatalf("DeleteOrganization after the request read recovered: %v", err)
	}
	if _, held := fake.Claim(id); held || fake.FailAttempts(id) != 1 {
		t.Fatal("Cursor did not clear the queued claim on the successful deletion retry")
	}
	if err := w.getOrganization(ctx); connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatalf("GetOrganization after successful deletion = %v, want not found", err)
	}
	t.Log("The next deletion call cleared the vendor claim and removed the organization.")
}

func (w *cursorWorld) deleteOrganization(ctx context.Context) error {
	_, err := w.env.User(w.org.Owner).Organization.DeleteOrganization(ctx, connect.NewRequest(&sandrunv1.DeleteOrganizationRequest{OrganizationId: w.org.ID}))
	return err
}

func (w *cursorWorld) getOrganization(ctx context.Context) error {
	_, err := w.env.User(w.org.Owner).Organization.GetOrganization(ctx, connect.NewRequest(&sandrunv1.GetOrganizationRequest{OrganizationId: w.org.ID}))
	return err
}

func (w *cursorWorld) assertOrganizationRetainedClaim(t *testing.T, requestID, vendorRequestID string) {
	t.Helper()
	ctx := t.Context()
	if err := w.getOrganization(ctx); err != nil {
		t.Fatalf("GetOrganization after failed deletion: %v", err)
	}
	key, err := w.l.Integrations.Credential(ctx, w.org.ID, w.integrationID, sandrunv1.AgentCredential_AGENT_CREDENTIAL_SERVICE_ACCOUNT_API_KEY)
	if err != nil || key != cursorKey {
		t.Fatalf("Cursor credential did not survive the failed deletion: %v", err)
	}
	if claim, err := w.l.Agents.Claim(ctx, requestID); err != nil || claim.State != agent.ClaimHeld {
		t.Fatalf("claim after failed deletion = %+v, %v, want held", claim, err)
	}
	if _, held := w.cursor.Claim(vendorRequestID); !held {
		t.Fatal("Cursor no longer holds the claim after failed deletion")
	}
}

func TestCursorOrganizationDeletionDatabaseFailure(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name      string
		setup     string
		restore   string
		wantError string
	}{
		{
			name:      "claim query",
			setup:     "ALTER TABLE agent_claims RENAME TO unavailable_claims",
			restore:   "ALTER TABLE unavailable_claims RENAME TO agent_claims",
			wantError: `"msg":"organization_deletion_prepare_failed","hook":"agent"`,
		},
		{
			name: "deletion transaction",
			setup: `CREATE TABLE deletion_blocker (organization_id uuid REFERENCES organizations);
				INSERT INTO deletion_blocker SELECT organization_id FROM organizations`,
			restore:   "DROP TABLE deletion_blocker",
			wantError: `violates foreign key constraint`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newCursorWorld(t, sandrunv1.GuestOs_GUEST_OS_LINUX)
			ctx := context.Background()
			if _, err := w.env.DB.Pool.Exec(ctx, tc.setup); err != nil {
				t.Fatal(err)
			}
			owner := w.env.User(w.org.Owner)
			if _, err := owner.Organization.DeleteOrganization(ctx, connect.NewRequest(&sandrunv1.DeleteOrganizationRequest{OrganizationId: w.org.ID})); connect.CodeOf(err) != connect.CodeInternal {
				t.Fatalf("DeleteOrganization error = %v, want internal", err)
			}
			if !strings.Contains(w.env.Logs.String(), tc.wantError) {
				t.Fatalf("missing deletion error %q", tc.wantError)
			}
			if _, err := w.env.DB.Pool.Exec(ctx, tc.restore); err != nil {
				t.Fatal(err)
			}
			eventually(t, "the Cursor watch resumes", func() bool { return w.cursor.Streams() == 1 })
			w.cursor.AddRequest("bc-after-db-error", true)
			w.requestBySource(t, "bc-after-db-error")
		})
	}
}

// TestCursorAdmissionStoresNewestObservedMarker: an entry queued behind a
// held claim is admitted with the newest marker observed for its ID, and a
// replay of that turn after cancellation makes no second claim call.
func TestCursorAdmissionStoresNewestObservedMarker(t *testing.T) {
	t.Parallel()
	// Record every observation that the watcher queued.
	type observation struct {
		id     string
		marker int64
	}
	var mu sync.Mutex
	queued := make(map[observation]struct{})
	fake := cursorfake.New(t, cursorKey, "sandrun-pool")
	w := startCursorWorldWithOptions(t, sandrunv1.GuestOs_GUEST_OS_LINUX, layers.Options{Cursor: cursor.Options{
		RelistInterval: time.Hour,
		OnOffer: func(id string, createdAtMs int64, accepted bool) {
			if accepted {
				mu.Lock()
				queued[observation{id, createdAtMs}] = struct{}{}
				mu.Unlock()
			}
		},
	}}, fake)
	eventually(t, "the Cursor stream", func() bool { return fake.Streams() == 1 })
	// Keep the claimed request queued so that the user can cancel it.
	w.fake.Update(w.osOrg, func(o *ownsandfake.Org) {
		o.CreateError = connect.NewWireError(connect.CodeUnavailable, errors.New("full"))
	})
	resume := make(chan struct{})
	// Release the held claim when a failed wait ends the test early.
	releaseClaim := sync.OnceFunc(func() { close(resume) })
	t.Cleanup(releaseClaim)
	w.cursor.HoldClaim("blocker", resume)
	w.cursor.AddRequest("blocker", true)
	eventually(t, "the held Cursor claim", func() bool {
		_, attempts, _ := w.cursor.WatchCalls()
		return slices.Contains(attempts, "blocker")
	})

	older := w.cursor.AddRequest("superseded", true)
	newer := older.CreatedAtMs + 1000
	w.cursor.Announce(older.ID, newer)
	// Free the worker only after the watcher accepted the newer observation
	// into the admission queue.
	eventually(t, "the newer marker in the admission queue", func() bool {
		mu.Lock()
		defer mu.Unlock()
		_, ok := queued[observation{older.ID, newer}]
		return ok
	})
	releaseClaim()

	req := w.requestBySource(t, older.ID)
	claim, err := w.l.Agents.Claim(t.Context(), req.GetRequestId())
	if err != nil || claim.DemandMarker != strconv.FormatInt(newer, 10) {
		t.Fatalf("stored claim = %+v, error = %v, want marker %d", claim, err, newer)
	}

	w.cancel(t, req.GetRequestId())
	eventually(t, "fail at cancel", func() bool {
		m, ok := w.cursor.Failed(older.ID)
		return ok && strings.Contains(m, "canceled")
	})
	const barrier = "after-replay"
	w.cursor.Announce(older.ID, newer)
	w.cursor.Announce(barrier, newer)
	eventually(t, "claim attempt after the replay", func() bool {
		_, attempts, _ := w.cursor.WatchCalls()
		return slices.Contains(attempts, barrier)
	})
	if n := w.cursor.ClaimCount(older.ID); n != 1 {
		t.Fatalf("successful claims for %q = %d, want 1", older.ID, n)
	}
	_, attempts, _ := w.cursor.WatchCalls()
	count := 0
	for _, id := range attempts {
		if id == older.ID {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("claim attempts for %q = %d, want 1", older.ID, count)
	}
}
