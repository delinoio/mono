// SPDX-License-Identifier: FSL-1.1-ALv2

package layers_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/fieldmaskpb"

	"github.com/delinoio/mono/go/ownsand"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/agent"
	"github.com/delinoio/mono/servers/sandrun-api/internal/agent/devin"
	"github.com/delinoio/mono/servers/sandrun-api/internal/agent/devin/devinfake"
	"github.com/delinoio/mono/servers/sandrun-api/internal/app"
	"github.com/delinoio/mono/servers/sandrun-api/internal/layers"
	"github.com/delinoio/mono/servers/sandrun-api/internal/ownsandclient/ownsandfake"
	"github.com/delinoio/mono/servers/sandrun-api/internal/testenv"
	"github.com/delinoio/mono/servers/sandrun-api/internal/work"
)

const (
	devinAPIToken = "apk_devin_service_user_token_0123"
	// devinWatcherAPIToken is the API token of the watcher integration in the
	// cross-integration renewal tests. It differs from devinAPIToken, so the
	// token on a vendor call shows which integration made it.
	devinWatcherAPIToken = "apk_devin_watcher_user_token_8901"
	devinOutpostToken    = "dot_devin_outpost_token_4567"
)

type devinWorld struct {
	*agentWorld
	devin     *devinfake.Fake
	profileID string
}

func newDevinWorld(t *testing.T, guest sandrunv1.GuestOs, extra ...testenv.Option) *devinWorld {
	t.Helper()
	fake := devinfake.New(t, devinAPIToken, "sandrun-outpost")
	w := createDevinWorld(t, guest, fake, extra...)
	eventually(t, "the Devin watch", func() bool { return fake.Streams() == 1 })
	return w
}

func createDevinWorld(t *testing.T, guest sandrunv1.GuestOs, fake *devinfake.Fake, extra ...testenv.Option) *devinWorld {
	t.Helper()
	return createDevinWorldWithOptions(t, guest, fake,
		layers.Options{Devin: devin.Options{BaseURL: fake.Server.URL, ReleaseGrace: time.Minute}}, extra...)
}

func createDevinWorldWithOptions(t *testing.T, guest sandrunv1.GuestOs, fake *devinfake.Fake, opts layers.Options, extra ...testenv.Option) *devinWorld {
	t.Helper()
	w := newAgentWorld(t, opts, extra...)
	dw := &devinWorld{agentWorld: w, devin: fake}
	dw.profileID = dw.createDevinProfile(t, "devin", "devin-agents", guest)
	return dw
}

func (w *devinWorld) createDevinProfile(t *testing.T, integration, profile string, guest sandrunv1.GuestOs) string {
	t.Helper()
	id := w.createIntegration(t, &sandrunv1.CreateAgentIntegrationRequest{
		Vendor: sandrunv1.AgentVendor_AGENT_VENDOR_DEVIN, Name: integration,
		Settings: &sandrunv1.CreateAgentIntegrationRequest_Devin{Devin: &sandrunv1.DevinSettings{OutpostName: "sandrun-outpost"}},
		Credentials: &sandrunv1.CreateAgentIntegrationRequest_DevinCredentials{DevinCredentials: &sandrunv1.DevinCredentials{
			ApiToken: devinAPIToken, OutpostToken: devinOutpostToken}},
	})
	return w.createProfile(t, agentProfileProto(profile, id, guest, time.Hour))
}

func (w *devinWorld) full() {
	w.fake.Update(w.osOrg, func(o *ownsandfake.Org) {
		o.CreateError = connect.NewWireError(connect.CodeUnavailable, errors.New("full"))
	})
}

func TestDevinOrganizationDeletionRecovery(t *testing.T) {
	t.Parallel()
	w := newDevinWorld(t, sandrunv1.GuestOs_GUEST_OS_LINUX)
	w.full()
	w.devin.AddSession("ses-org", true)
	req := w.requestBySource(t, "ses-org")
	w.devin.FailReleases(true)
	ctx := context.Background()
	owner := w.env.User(w.org.Owner)
	if _, err := owner.Organization.DeleteOrganization(ctx, connect.NewRequest(&sandrunv1.DeleteOrganizationRequest{OrganizationId: w.org.ID})); connect.CodeOf(err) != connect.CodeInternal {
		t.Fatalf("DeleteOrganization error = %v, want internal", err)
	}
	if c, err := w.l.Agents.Claim(ctx, req.GetRequestId()); err != nil || c.State != agent.ClaimHeld {
		t.Fatalf("claim %+v %v", c, err)
	}
	if phase, acceptor := w.devin.State("ses-org"); phase != "claimed" || acceptor != "sandrun-"+req.GetRequestId() {
		t.Fatalf("queue entry %s %s", phase, acceptor)
	}
	eventually(t, "the Devin watch resumes after the failed release", func() bool { return w.devin.Streams() == 1 })
	w.devin.FailReleases(false)
	w.devin.AddSession("ses-after", true)
	w.requestBySource(t, "ses-after")
}

// TestDevinSessionLifecycle: a pending session is claimed with a SandRun
// acceptor ID; the runner gets only the outpost token (in its credential
// file), starts `devin worker start --session ... --acceptor-id ...`,
// becomes BUSY when the session runs, and its exit ends the request; SandRun
// releases the claim after the session terminated. The API token never
// reaches the guest.
func TestDevinSessionLifecycle(t *testing.T) {
	t.Parallel()
	w := newDevinWorld(t, sandrunv1.GuestOs_GUEST_OS_MACOS)
	w.devin.AddSession("ses-1", true)
	req := w.requestBySource(t, "ses-1")
	phase, acceptor := w.devin.State("ses-1")
	if phase != "claimed" || acceptor != "sandrun-"+req.GetRequestId() {
		t.Fatalf("queue entry %s %s", phase, acceptor)
	}
	runner := w.eventuallyBoundRunner(t, "runner waits for work", req.GetRequestId(), func(runner *sandrunv1.Runner) bool {
		return runner.GetState() == sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK
	})
	sandboxID := runner.GetOwnsandSandboxId()
	dir := agent.RunnerDir(sandrunv1.GuestOs_GUEST_OS_MACOS, runner.GetRunnerId())
	files := w.fake.Files(w.osOrg, sandboxID)
	if len(files) != 1 || string(files[dir+"/"+agent.CredentialFile]) != devinOutpostToken {
		t.Fatalf("guest files %q", files)
	}
	script := w.guest.startScript(sandboxID)
	want := "exec 'devin' 'worker' 'start' '--session=ses-1' '--outpost=outpost_env-0001' '--acceptor-id=" + acceptor + "' >>'" + dir + "/runner.log' 2>&1"
	if !strings.Contains(script, want) || !strings.Contains(script, "DEVIN_OUTPOSTS_TOKEN=$(cat '"+dir+"/credential')") {
		t.Fatalf("start script:\n%s", script)
	}
	if strings.Contains(script, "--once") {
		t.Fatal("the worker uses --once")
	}
	all := w.guest.all()
	if strings.Contains(all, devinAPIToken) || strings.Contains(all, devinOutpostToken) {
		t.Fatal("an exec command or environment carries a Devin credential")
	}
	if !strings.Contains(all, "https://cli.devin.ai/install.sh") {
		t.Fatal("no install script")
	}
	w.devin.SetSessionStatus("ses-1", "running")
	w.waitRunner(t, runner.GetRunnerId(), sandrunv1.RunnerState_RUNNER_STATE_BUSY)
	w.waitRequest(t, req.GetRequestId(), sandrunv1.RequestState_REQUEST_STATE_RUNNING)
	w.devin.SetEmptyLookup("ses-1", true)
	if err := w.guest.exitProgram(sandboxID, 0); err != nil {
		t.Fatalf("exit the program: %v", err)
	}
	r := w.waitRequest(t, req.GetRequestId(), sandrunv1.RequestState_REQUEST_STATE_ENDED)
	if r.GetEndReason() != sandrunv1.RequestEndReason_REQUEST_END_REASON_COMPLETED {
		t.Fatalf("end reason %v", r.GetEndReason())
	}
	w.waitRunner(t, runner.GetRunnerId(), sandrunv1.RunnerState_RUNNER_STATE_DELETED)
	eventually(t, "the empty queue-entry lookup fails during release", func() bool {
		logs := w.env.Logs.String()
		return strings.Contains(logs, "agent_claim_release_failed") && strings.Contains(logs, "DEVIN get_queue_entry: decode response: empty body")
	})
	w.assertClaim(t, req.GetRequestId(), agent.ClaimHeld)
	w.assertNoRelease(t, "ses-1")
	w.devin.SetSessionStatusSilently("ses-1", "terminated")
	w.devin.SetEmptyLookup("ses-1", false)
	eventually(t, "claim released", func() bool { return w.devin.Releases("ses-1") == 1 })
	eventually(t, "the release is recorded", func() bool {
		cl, err := w.l.Agents.Claim(t.Context(), req.GetRequestId())
		return err == nil && cl.State == agent.ClaimReleased
	})
	if len(w.devin.Messages("ses-1")) != 0 {
		t.Fatal("operator message for a served session")
	}
	stays(t, "one request", func() bool { return len(w.requests(t)) == 1 })
	logs := w.env.Logs.String()
	if strings.Contains(logs, devinAPIToken) || strings.Contains(logs, devinOutpostToken) || strings.Contains(logs, "connect-token-secret") {
		t.Fatal("a credential reached the log")
	}
}

// TestDevinClaimRelease: at the maximum queue wait SandRun shows an operator
// message and releases the claim (the session returns to the queue and is
// new demand); after a user cancellation the same entry is not claimed
// again; an entry that another acceptor takes ends the queued request.
func TestDevinClaimRelease(t *testing.T) {
	t.Parallel()
	w := newDevinWorld(t, sandrunv1.GuestOs_GUEST_OS_LINUX)
	w.full()
	w.devin.AddSession("ses-wait", true)
	waiting := w.requestBySource(t, "ses-wait")
	w.env.Clock.Advance(2 * time.Hour)
	w.waitRequest(t, waiting.GetRequestId(), sandrunv1.RequestState_REQUEST_STATE_EXPIRED)
	eventually(t, "release at max queue wait", func() bool { return w.devin.Releases("ses-wait") == 1 })
	if m := w.devin.Messages("ses-wait"); len(m) != 1 || !strings.Contains(m[0], "maximum queue wait") {
		t.Fatalf("operator messages %q", m)
	}
	// The released session is pending again: a new request takes it.
	again := w.requestBySource(t, "ses-wait#2")
	if again.GetState() != sandrunv1.RequestState_REQUEST_STATE_QUEUED {
		t.Fatalf("second request %v", again)
	}

	w.devin.AddSession("ses-cancel", true)
	canceled := w.requestBySource(t, "ses-cancel")
	w.cancel(t, canceled.GetRequestId())
	eventually(t, "release at cancel", func() bool { return w.devin.Releases("ses-cancel") == 1 })
	w.assertCanceledEntryDeclined(t, "ses-cancel")

	w.devin.AddSession("ses-lost", true)
	lost := w.requestBySource(t, "ses-lost")
	w.devin.ExpireClaim("ses-lost")
	eventually(t, "claimed again", func() bool { return w.devin.Claims("ses-lost") == 2 })
	w.devin.ClaimElsewhere("ses-lost")
	r := w.waitRequest(t, lost.GetRequestId(), sandrunv1.RequestState_REQUEST_STATE_CANCELED)
	if r.GetEndReason() != sandrunv1.RequestEndReason_REQUEST_END_REASON_CANCELED_BY_SOURCE {
		t.Fatalf("end reason %v", r.GetEndReason())
	}
	if w.devin.Releases("ses-lost") != 0 {
		t.Fatal("SandRun released another acceptor's claim")
	}
}

func (w *devinWorld) warmRunner(t *testing.T) *sandrunv1.Runner {
	t.Helper()
	ctx := t.Context()
	_, err := w.env.User(w.org.Admin).Profile.UpdateRunnerProfile(ctx, connect.NewRequest(&sandrunv1.UpdateRunnerProfileRequest{
		OrganizationId: w.org.ID, RunnerProfileId: w.profileID,
		Profile: &sandrunv1.RunnerProfile{WarmCount: 1}, UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"warm_count"}},
	}))
	if err != nil {
		t.Fatal(err)
	}
	var warm *sandrunv1.Runner
	eventually(t, "a warm Devin runner", func() bool {
		resp, err := w.env.User(w.org.Owner).Work.ListRunners(ctx, connect.NewRequest(&sandrunv1.ListRunnersRequest{
			OrganizationId: w.org.ID, States: []sandrunv1.RunnerState{sandrunv1.RunnerState_RUNNER_STATE_WARM},
		}))
		if err != nil {
			t.Fatal(err)
		}
		if len(resp.Msg.GetRunners()) == 0 {
			return false
		}
		warm = resp.Msg.GetRunners()[0]
		return true
	})
	return warm
}

func (w *devinWorld) assertClaim(t *testing.T, requestID string, want agent.ClaimState) {
	t.Helper()
	claim, err := w.l.Agents.Claim(t.Context(), requestID)
	if err != nil {
		t.Fatal(err)
	}
	if claim.State != want {
		t.Fatalf("claim state = %v, want %v", claim.State, want)
	}
}

func (w *devinWorld) assertNoRelease(t *testing.T, sessionID string) {
	t.Helper()
	if calls := w.devin.ReleaseAttempts(sessionID); calls != 0 {
		t.Fatalf("vendor release calls = %d, want 0", calls)
	}
	if len(w.devin.Messages(sessionID)) != 0 {
		t.Fatal("SandRun sent an operator message for a lost claim")
	}
}

func TestDevinClaimLossAfterDispatchWins(t *testing.T) {
	t.Parallel()
	// Dispatch holds one pool connection at the fixture gate while the loss
	// handler waits on its SQL lock, so a second one must exist at
	// pool_max_conns=1.
	w := newDevinWorld(t, sandrunv1.GuestOs_GUEST_OS_LINUX, testenv.WithPoolCapacityAtLeast(t, 2))
	warm := w.warmRunner(t)
	ctx := t.Context()
	// Pause dispatch after it locks the request but before it commits STARTING.
	_, err := w.env.DB.Pool.Exec(ctx, fmt.Sprintf(`
		CREATE FUNCTION pause_devin_binding() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN
			PERFORM pg_advisory_xact_lock(42);
			RETURN NEW;
		END $$;
		CREATE TRIGGER pause_devin_binding BEFORE UPDATE OF state ON requests
		FOR EACH ROW WHEN (OLD.state IS DISTINCT FROM NEW.state AND NEW.state = %d)
		EXECUTE FUNCTION pause_devin_binding();`, sandrunv1.RequestState_REQUEST_STATE_STARTING))
	if err != nil {
		t.Fatal(err)
	}
	binding := holdTxOutsidePool(t, w.env, "SELECT pg_advisory_xact_lock(42)")
	const sid = "ses-dispatch-wins"
	w.devin.AddSession(sid, true)
	req := w.requestBySource(t, sid)
	id := req.GetRequestId()
	waitForLockWaiter(t, w.env, lockWait{blockerPID: binding.pid,
		query: "UPDATE requests SET state = $2, runner_id = $3, update_time = $4"})
	// Keep the claim change uncommitted until the fake guest starts.
	claim := holdTxOutsidePool(t, w.env, "SELECT 1 FROM agent_claims WHERE request_id = $1 FOR UPDATE", id)
	// Use a separate connection to observe the locks. Both fixture
	// transactions also run outside the application pool, so dispatch and
	// claim loss keep every pool connection.
	observer, err := pgx.ConnectConfig(ctx, w.env.DB.Pool.Config().ConnConfig)
	if err != nil {
		t.Fatal(err)
	}
	defer observer.Close(ctx)
	w.devin.ClaimElsewhere(sid)
	eventually(t, "the loss event waits after looking up the claim", func() bool {
		var waiting bool
		err := observer.QueryRow(ctx, `SELECT EXISTS (
			SELECT 1 FROM pg_stat_activity WHERE datname = current_database() AND wait_event_type = 'Lock'
			AND (query LIKE '%FROM requests WHERE request_id = $1 FOR UPDATE%' OR query LIKE 'UPDATE agent_claims SET state%'))`).Scan(&waiting)
		if err != nil {
			t.Fatal(err)
		}
		return waiting
	})
	binding.commit()
	w.waitRunner(t, warm.GetRunnerId(), sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK)
	claim.commit()
	eventually(t, "the lost claim is released locally", func() bool {
		claim, err := w.l.Agents.Claim(ctx, id)
		return err == nil && claim.State == agent.ClaimReleased
	})
	r := w.request(t, id)
	if r.GetState() != sandrunv1.RequestState_REQUEST_STATE_STARTING || r.GetRunnerId() != warm.GetRunnerId() {
		t.Fatalf("claim loss changed the assigned request: %v", r)
	}
	w.finishDevinRequestAfterLoss(t, id, sid, warm)
}

func TestDevinClaimLossWhileRunning(t *testing.T) {
	t.Parallel()
	w := newDevinWorld(t, sandrunv1.GuestOs_GUEST_OS_LINUX)
	const sid = "ses-running"
	w.devin.AddSession(sid, true)
	req := w.requestBySource(t, sid)
	id := req.GetRequestId()
	started := w.waitRequest(t, id, sandrunv1.RequestState_REQUEST_STATE_STARTING)
	runner := w.waitRunner(t, started.GetRunnerId(), sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK)
	w.devin.SetSessionStatus(sid, "running")
	w.waitRequest(t, id, sandrunv1.RequestState_REQUEST_STATE_RUNNING)
	w.devin.DeleteSession(sid)
	eventually(t, "the lost claim is released locally", func() bool {
		claim, err := w.l.Agents.Claim(t.Context(), id)
		return err == nil && claim.State == agent.ClaimReleased
	})
	r := w.request(t, id)
	if r.GetState() != sandrunv1.RequestState_REQUEST_STATE_RUNNING || r.GetRunnerId() != runner.GetRunnerId() {
		t.Fatalf("claim loss changed the running request: %v", r)
	}
	w.finishDevinRequestAfterLoss(t, id, sid, runner)
}

func (w *devinWorld) finishDevinRequestAfterLoss(t *testing.T, id, sid string, runner *sandrunv1.Runner) {
	t.Helper()
	if err := w.guest.exitProgram(runner.GetOwnsandSandboxId(), 0); err != nil {
		t.Fatalf("exit the program: %v", err)
	}
	ended := w.waitRequest(t, id, sandrunv1.RequestState_REQUEST_STATE_ENDED)
	if ended.GetEndReason() != sandrunv1.RequestEndReason_REQUEST_END_REASON_COMPLETED || ended.GetRunnerId() != runner.GetRunnerId() {
		t.Fatalf("program exit did not complete the assigned request: %v", ended)
	}
	w.waitRunner(t, runner.GetRunnerId(), sandrunv1.RunnerState_RUNNER_STATE_DELETED)
	w.assertNoRelease(t, sid)
}

func TestDevinClaimLossBeforeDispatchWins(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		lost func(*devinfake.Fake, string)
	}{
		{"deleted", (*devinfake.Fake).DeleteSession},
		{"other_acceptor", (*devinfake.Fake).ClaimElsewhere},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// The dispatch waiter holds one pool connection, so the staged request
			// reads need a second one at pool_max_conns=1.
			w := newDevinWorld(t, sandrunv1.GuestOs_GUEST_OS_LINUX, testenv.WithPoolCapacityAtLeast(t, 2))
			warm := w.warmRunner(t)
			// Dispatch selects the warm runner and waits for its lock.
			dispatch := holdTxOutsidePool(t, w.env, "SELECT 1 FROM runners WHERE runner_id = $1 FOR UPDATE", warm.GetRunnerId())
			const sid = "ses-loss-wins"
			w.devin.AddSession(sid, true)
			req := w.requestBySource(t, sid)
			id := req.GetRequestId()
			waitForLockWaiter(t, w.env, lockWait{blockerPID: dispatch.pid, query: "FROM runners WHERE runner_id = $1 FOR UPDATE"})
			w.assertClaim(t, id, agent.ClaimHeld)

			tc.lost(w.devin, sid)
			canceled := w.waitRequest(t, id, sandrunv1.RequestState_REQUEST_STATE_CANCELED)
			if canceled.GetEndReason() != sandrunv1.RequestEndReason_REQUEST_END_REASON_CANCELED_BY_SOURCE || canceled.GetRunnerId() != "" {
				t.Fatalf("unexpected cancellation: %v", canceled)
			}
			w.assertClaim(t, id, agent.ClaimReleased)
			dispatch.commit()

			tc.lost(w.devin, sid)
			staysCtx(t, "the canceled request and the unassigned warm runner", func(ctx context.Context) (bool, error) {
				request, err := w.requestCtx(ctx, id)
				if err != nil {
					return false, err
				}
				runner, err := w.runnerCtx(ctx, warm.GetRunnerId())
				if err != nil {
					return false, err
				}
				return proto.Equal(request, canceled) &&
					runner.GetState() == sandrunv1.RunnerState_RUNNER_STATE_WARM, nil
			})
			w.assertNoRelease(t, sid)
		})
	}
}

func TestDevinClaimLossAfterRequestEnds(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		lost func(*devinfake.Fake, string)
	}{
		{"deleted", (*devinfake.Fake).DeleteSession},
		{"other_acceptor", (*devinfake.Fake).ClaimElsewhere},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fake := devinfake.New(t, devinAPIToken, "sandrun-outpost")
			timing := fastAgentTiming()
			timing.PollInterval = time.Hour
			w := createDevinWorldWithOptions(t, sandrunv1.GuestOs_GUEST_OS_LINUX, fake,
				layers.Options{AgentTiming: timing, Devin: devin.Options{BaseURL: fake.Server.URL}})
			eventually(t, "the Devin watch", func() bool { return fake.Streams() == 1 })
			w.full()

			const sid = "ses-ended"
			fake.AddSession(sid, true)
			id := w.requestBySource(t, sid).GetRequestId()
			ctx := t.Context()
			_, err := w.l.Engine.EndAgentRequestForClaimPoller(ctx, w.org.ID, id, work.RequestEnd{
				State:  sandrunv1.RequestState_REQUEST_STATE_CANCELED,
				Reason: sandrunv1.RequestEndReason_REQUEST_END_REASON_CANCELED_BY_USER,
			})
			if err != nil {
				t.Fatal(err)
			}
			canceled := w.request(t, id)
			fake.FailReleases(true)
			w.l.Agents.Poll(ctx)
			w.assertClaim(t, id, agent.ClaimHeld)
			if attempts := fake.ReleaseAttempts(sid); attempts != 1 {
				t.Fatalf("release attempts before confirmed loss = %d, want 1", attempts)
			}

			tc.lost(fake, sid)
			eventually(t, "the ended request's claim is released", func() bool {
				cl, err := w.l.Agents.Claim(ctx, id)
				return err == nil && cl.State == agent.ClaimReleased
			})
			tc.lost(fake, sid)
			// Admission of a later event proves that the watch processed the replay.
			fake.AddSession("ses-after-replay", true)
			w.requestBySource(t, "ses-after-replay")
			w.l.Agents.Poll(ctx)
			if got := w.request(t, id); !proto.Equal(got, canceled) {
				t.Fatalf("confirmed loss changed the canceled request: %v", got)
			}
			w.assertClaim(t, id, agent.ClaimReleased)
			if attempts := fake.ReleaseAttempts(sid); attempts != 1 {
				t.Fatalf("release attempts after replay and polling = %d, want 1", attempts)
			}
		})
	}
}

func TestDevinClaimLossConfirmsCurrentOwnership(t *testing.T) {
	t.Parallel()
	const guest = sandrunv1.GuestOs_GUEST_OS_LINUX
	w := newDevinWorld(t, guest)
	w.full()
	ready := make(chan struct{})
	w.devin.GateNextWatch(ready)
	w.createDevinProfile(t, "devin-second", "devin-agents-second", guest)
	eventually(t, "both watches for the outpost", func() bool { return w.devin.Streams() == 2 })

	const sid = "ses-lagging-watch"
	w.devin.AddSession(sid, false)
	w.devin.ClaimElsewhere(sid)
	w.devin.ExpireClaim(sid)
	id := w.requestBySource(t, sid).GetRequestId()
	w.assertClaim(t, id, agent.ClaimHeld)
	close(ready)
	// The second watch handles the mismatch before it tries the pending event.
	eventually(t, "the second watch processes its buffered events", func() bool {
		return len(w.devin.ClaimAttempts()) >= 2
	})
	if r := w.request(t, id); r.GetState() != sandrunv1.RequestState_REQUEST_STATE_QUEUED {
		t.Fatalf("older mismatch changed the queued request: %v", r)
	}
	w.assertClaim(t, id, agent.ClaimHeld)
	if phase, owner := w.devin.State(sid); phase != "claimed" || owner != "sandrun-"+id {
		t.Fatalf("provider reports phase %q and acceptor %q, want SandRun's claim", phase, owner)
	}

	w.devin.FailLookups(true)
	w.devin.ClaimElsewhere(sid)
	eventually(t, "the ownership lookup fails", func() bool {
		return strings.Contains(w.env.Logs.String(), "DEVIN get_queue_entry: HTTP 503")
	})
	if r := w.request(t, id); r.GetState() != sandrunv1.RequestState_REQUEST_STATE_QUEUED {
		t.Fatalf("failed lookup changed the queued request: %v", r)
	}
	w.assertClaim(t, id, agent.ClaimHeld)

	w.devin.FailLookups(false)
	w.devin.ClaimElsewhere(sid)
	canceled := w.waitRequest(t, id, sandrunv1.RequestState_REQUEST_STATE_CANCELED)
	if canceled.GetEndReason() != sandrunv1.RequestEndReason_REQUEST_END_REASON_CANCELED_BY_SOURCE {
		t.Fatalf("confirmed loss did not cancel the request by source: %v", canceled)
	}
	w.assertClaim(t, id, agent.ClaimReleased)
	w.assertNoRelease(t, sid)
}

func TestDevinClaimLossRollsBack(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		table string
		state int16
	}{
		{"agent_claims", int16(agent.ClaimReleased)},
		{"requests", int16(sandrunv1.RequestState_REQUEST_STATE_CANCELED)},
	} {
		t.Run(tc.table, func(t *testing.T) {
			w := newDevinWorld(t, sandrunv1.GuestOs_GUEST_OS_LINUX)
			w.full()
			ctx := t.Context()
			const sid = "ses-rollback"
			w.devin.AddSession(sid, true)
			req := w.requestBySource(t, sid)
			id := req.GetRequestId()
			_, err := w.env.DB.Pool.Exec(ctx, fmt.Sprintf(
				"ALTER TABLE %s ADD CONSTRAINT reject_devin_loss CHECK (state <> %d) NOT VALID", tc.table, tc.state))
			if err != nil {
				t.Fatal(err)
			}

			w.devin.DeleteSession(sid)
			eventually(t, "the loss write fails", func() bool {
				return strings.Contains(w.env.Logs.String(), "reject_devin_loss")
			})
			r := w.request(t, id)
			if r.GetState() != sandrunv1.RequestState_REQUEST_STATE_QUEUED || r.GetRunnerId() != "" {
				t.Fatalf("failed loss changed the request: %v", r)
			}
			w.assertClaim(t, id, agent.ClaimHeld)

			if _, err := w.env.DB.Pool.Exec(ctx, "ALTER TABLE "+tc.table+" DROP CONSTRAINT reject_devin_loss"); err != nil {
				t.Fatal(err)
			}
			w.devin.DeleteSession(sid)
			canceled := w.waitRequest(t, id, sandrunv1.RequestState_REQUEST_STATE_CANCELED)
			if canceled.GetEndReason() != sandrunv1.RequestEndReason_REQUEST_END_REASON_CANCELED_BY_SOURCE {
				t.Fatalf("retry did not cancel the request: %v", canceled)
			}
			w.assertClaim(t, id, agent.ClaimReleased)
			w.assertNoRelease(t, sid)
		})
	}
}

// TestDevinSourceKeyAfterRetention: when the retention job deleted the
// first request of a session, the next request of the session still gets
// an unused source key.
func TestDevinSourceKeyAfterRetention(t *testing.T) {
	t.Parallel()
	w := newDevinWorld(t, sandrunv1.GuestOs_GUEST_OS_LINUX)
	w.full()
	w.devin.AddSession("ses-keep", true)
	first := w.requestBySource(t, "ses-keep")
	w.env.Clock.Advance(2 * time.Hour)
	w.waitRequest(t, first.GetRequestId(), sandrunv1.RequestState_REQUEST_STATE_EXPIRED)
	second := w.requestBySource(t, "ses-keep#2")
	// The retention job deletes the first request (and its claim).
	if _, err := w.env.DB.Pool.Exec(context.Background(), "DELETE FROM requests WHERE request_id = $1", first.GetRequestId()); err != nil {
		t.Fatal(err)
	}
	w.env.Clock.Advance(2 * time.Hour)
	w.waitRequest(t, second.GetRequestId(), sandrunv1.RequestState_REQUEST_STATE_EXPIRED)
	third := w.requestBySource(t, "ses-keep#3")
	if third.GetState() != sandrunv1.RequestState_REQUEST_STATE_QUEUED {
		t.Fatalf("third request %v", third)
	}
}

// TestDevinCancelReleasedByPoller: when the claim poller releases the claim
// of a canceled request (as after a restart between the cancellation commit
// and its release step), the session that returns to the queue is still
// declined.
func TestDevinCancelReleasedByPoller(t *testing.T) {
	t.Parallel()
	w := newDevinWorld(t, sandrunv1.GuestOs_GUEST_OS_LINUX)
	w.full()
	w.devin.AddSession("ses-recover", true)
	req := w.requestBySource(t, "ses-recover")
	ctx := context.Background()
	// The cancellation commits without its release step.
	err := w.env.DB.InTx(ctx, func(tx pgx.Tx) error {
		_, err := w.l.Engine.EndRequestTx(ctx, tx, req.GetRequestId(), work.RequestEnd{State: sandrunv1.RequestState_REQUEST_STATE_CANCELED,
			Reason: sandrunv1.RequestEndReason_REQUEST_END_REASON_CANCELED_BY_USER})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	eventually(t, "the poller releases the claim", func() bool { return w.devin.Releases("ses-recover") == 1 })
	w.assertCanceledEntryDeclined(t, "ses-recover")
}

// assertCanceledEntryDeclined checks that SandRun declines the entry of a
// canceled request after its release. The released session is pending again:
// the vendor announces it once more. A session that is admitted afterwards is
// the processing barrier. SandRun handles the announcements of one watch in
// order, so once the barrier request exists, SandRun has handled the repeated
// announcement of the canceled entry. The entry then has no new claim
// attempt and no follow-up request.
func (w *devinWorld) assertCanceledEntryDeclined(t *testing.T, sid string) {
	t.Helper()
	countClaims := func() int {
		n := 0
		for _, attempted := range w.devin.ClaimAttempts() {
			if attempted == sid {
				n++
			}
		}
		return n
	}
	if phase, acceptor := w.devin.State(sid); phase != "pending" || acceptor != "" {
		t.Fatalf("released entry %q = phase %q, acceptor %q, want pending without an acceptor", sid, phase, acceptor)
	}
	before := countClaims()
	w.devin.Announce(sid)
	barrier := sid + "-barrier"
	w.devin.AddSession(barrier, true)
	w.requestBySource(t, barrier)
	if after := countClaims(); after != before {
		t.Errorf("claim attempts for the canceled entry %q after the barrier = %d, want the %d from before the announcement", sid, after, before)
	}
	for _, r := range w.requests(t) {
		if r.GetSourceKey() == sid+"#2" {
			t.Errorf("request %q exists: SandRun claimed the canceled entry again", r.GetSourceKey())
		}
	}
}

func TestDevinLookupFailureReleaseGrace(t *testing.T) {
	t.Parallel()
	t.Run("unavailable", func(t *testing.T) {
		testDevinLookupFailureReleaseGrace(t, func(fake *devinfake.Fake, _ string) {
			fake.FailLookups(true)
		}, "DEVIN get_queue_entry: HTTP 503")
	})
	for _, tc := range []struct {
		name string
		body string
	}{
		{"null", "null"},
		{"empty object", "{}"},
		{"wrong session", `{"metadata":{"session_id":"other"},"status":{"phase":"pending"}}`},
		{"missing phase", `{"metadata":{"session_id":"ses-release-grace"},"status":{"session_status":"terminated"}}`},
		{"missing acceptor", `{"metadata":{"session_id":"ses-release-grace"},"status":{"phase":"claimed","session_status":"terminated"}}`},
		{"missing session status", `{"metadata":{"session_id":"ses-release-grace"},"status":{"phase":"claimed","acceptor_id":"other"}}`},
		{"pending with acceptor", `{"metadata":{"session_id":"ses-release-grace"},"status":{"phase":"pending","acceptor_id":"other"}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			testDevinLookupFailureReleaseGrace(t, func(fake *devinfake.Fake, sid string) {
				fake.SetLookupBody(sid, &tc.body)
			}, "DEVIN get_queue_entry: invalid queue entry")
		})
	}
}

func newDevinReleaseWorld(t *testing.T, sid string) (*devinWorld, string, time.Time) {
	t.Helper()
	return newDevinReleaseWorldStarted(t, sid, true)
}

// newDevinReleaseWorldStarted ends the request COMPLETED. With started false
// the request keeps an empty start_time, like a worker that exited 0 before
// SandRun recorded RUNNING.
func newDevinReleaseWorldStarted(t *testing.T, sid string, started bool) (*devinWorld, string, time.Time) {
	t.Helper()
	w := newDevinWorld(t, sandrunv1.GuestOs_GUEST_OS_LINUX)
	requestID, endedAt := w.completeDevinRequest(t, sid, started)
	return w, requestID, endedAt
}

// completeDevinRequest admits sid and ends its request COMPLETED with the
// claim still held, for a release that the test drives.
func (w *devinWorld) completeDevinRequest(t *testing.T, sid string, started bool) (string, time.Time) {
	t.Helper()
	w.full()
	w.devin.AddSession(sid, true)
	requestID := w.requestBySource(t, sid).GetRequestId()
	// Stop background polling so each test step owns one round of release.
	w.env.Stop()
	endedAt := w.env.Clock.Now()
	var startTime *time.Time
	if started {
		st := endedAt.Add(-time.Minute)
		startTime = &st
	}
	if _, err := w.env.DB.Pool.Exec(t.Context(), `
		UPDATE requests SET state = $2, end_reason = $3, start_time = $4
		WHERE request_id = $1`, requestID, sandrunv1.RequestState_REQUEST_STATE_ENDED,
		sandrunv1.RequestEndReason_REQUEST_END_REASON_COMPLETED, startTime); err != nil {
		t.Fatal(err)
	}
	return requestID, endedAt
}

// TestDevinCompletedWithoutStartIsServed: a request that ended COMPLETED
// without a recorded start still counts as served work. Release waits for
// the session status or the grace, and shows no operator message.
func TestDevinCompletedWithoutStartIsServed(t *testing.T) {
	t.Parallel()
	const sid = "ses-completed-unstarted"
	w, requestID, endedAt := newDevinReleaseWorldStarted(t, sid, false)
	ctx := t.Context()
	if _, err := w.env.DB.Pool.Exec(ctx, "UPDATE requests SET end_time = $2 WHERE request_id = $1", requestID, endedAt); err != nil {
		t.Fatal(err)
	}
	w.l.Agents.Poll(ctx)
	w.assertClaim(t, requestID, agent.ClaimHeld)
	w.assertNoRelease(t, sid)
	if len(w.devin.Messages(sid)) != 0 {
		t.Fatal("operator message for a completed session")
	}

	// The test world configures one minute of release grace.
	w.env.Clock.Advance(time.Minute)
	w.l.Agents.Poll(ctx)
	w.assertClaim(t, requestID, agent.ClaimReleased)
	if releases := w.devin.Releases(sid); releases != 1 {
		t.Fatalf("releases = %d, want 1", releases)
	}
	if len(w.devin.Messages(sid)) != 0 {
		t.Fatal("operator message for a completed session")
	}
}

func testDevinLookupFailureReleaseGrace(t *testing.T, failLookup func(*devinfake.Fake, string), wantError string) {
	t.Helper()
	const sid = "ses-release-grace"
	w, requestID, endedAt := newDevinReleaseWorld(t, sid)
	failLookup(w.devin, sid)
	ctx := t.Context()

	w.l.Agents.Poll(ctx)
	w.assertClaim(t, requestID, agent.ClaimHeld)
	w.assertNoRelease(t, sid)
	if !strings.Contains(w.env.Logs.String(), "agent_claim_release_failed") || !strings.Contains(w.env.Logs.String(), wantError) {
		t.Fatal("the poller did not report the lookup error")
	}

	if _, err := w.env.DB.Pool.Exec(ctx, "UPDATE requests SET end_time = $2 WHERE request_id = $1", requestID, endedAt); err != nil {
		t.Fatal(err)
	}
	// The test world configures one minute of release grace.
	w.env.Clock.Advance(time.Minute - time.Microsecond)
	w.l.Agents.Poll(ctx)
	w.assertClaim(t, requestID, agent.ClaimHeld)
	w.assertNoRelease(t, sid)

	w.env.Clock.Advance(time.Microsecond)
	w.devin.FailReleases(true)
	w.l.Agents.Poll(ctx)
	w.assertClaim(t, requestID, agent.ClaimHeld)
	if attempts := w.devin.ReleaseAttempts(sid); attempts != 1 {
		t.Fatalf("release attempts at grace = %d, want 1", attempts)
	}

	w.devin.FailReleases(false)
	w.l.Agents.Poll(ctx)
	w.assertClaim(t, requestID, agent.ClaimReleased)
	// The fake only accepts release with the original acceptor ID.
	if attempts, releases := w.devin.ReleaseAttempts(sid), w.devin.Releases(sid); attempts != 2 || releases != 1 {
		t.Fatalf("release attempts = %d and successes = %d, want 2 and 1", attempts, releases)
	}
	if len(w.devin.Messages(sid)) != 0 {
		t.Fatal("operator message for a served session")
	}
}

func TestDevinReleaseRetriesAfterUnresolvedRedirect(t *testing.T) {
	t.Parallel()

	const sid = "ses-release-redirect"
	w, requestID, endedAt := newDevinReleaseWorld(t, sid)
	ctx := t.Context()
	if _, err := w.env.DB.Pool.Exec(ctx, "UPDATE requests SET end_time = $2 WHERE request_id = $1", requestID, endedAt); err != nil {
		t.Fatal(err)
	}
	// The test world configures one minute of release grace.
	w.env.Clock.Advance(time.Minute)

	w.devin.RedirectReleases(true)
	w.l.Agents.Poll(ctx)
	w.assertClaim(t, requestID, agent.ClaimHeld)
	if attempts := w.devin.ReleaseAttempts(sid); attempts != 1 {
		t.Fatalf("release attempts after the redirect = %d, want 1", attempts)
	}

	w.devin.RedirectReleases(false)
	w.l.Agents.Poll(ctx)
	w.assertClaim(t, requestID, agent.ClaimReleased)
	if attempts, releases := w.devin.ReleaseAttempts(sid), w.devin.Releases(sid); attempts != 2 || releases != 1 {
		t.Fatalf("release attempts = %d and successes = %d, want 2 and 1", attempts, releases)
	}
}

// TestDevinReleaseMethodChangingRedirect: net/http turns a 301, 302 or 303 of
// the release POST into a GET. SandRun does not follow it, so a 200 from the
// destination cannot confirm a release that never happened. A 307 or 308 sends
// the same POST and body to the destination, which can confirm the release.
func TestDevinReleaseMethodChangingRedirect(t *testing.T) {
	t.Parallel()

	const sid = "ses-release-moved"
	releasePath := "/opbeta/outposts/devins/" + sid + "/release"
	for _, tc := range []struct {
		status  int
		follows bool
	}{
		{http.StatusMovedPermanently, false},
		{http.StatusFound, false},
		{http.StatusSeeOther, false},
		{http.StatusTemporaryRedirect, true},
		{http.StatusPermanentRedirect, true},
	} {
		t.Run(fmt.Sprint(tc.status), func(t *testing.T) {
			t.Parallel()

			var redirect atomic.Bool
			var mu sync.Mutex
			var destination []string
			fake := devinfake.New(t, devinAPIToken, "sandrun-outpost")
			serveFake := fake.Server.Config.Handler
			// The front serves the fake and can answer the release with a
			// redirect to a destination on the same origin.
			front := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.URL.Path == releasePath && redirect.Load():
					w.Header().Set("Location", "/moved")
					w.WriteHeader(tc.status)
				case r.URL.Path == "/moved":
					body, err := io.ReadAll(r.Body)
					mu.Lock()
					destination = append(destination, r.Method+" "+string(body))
					mu.Unlock()
					if err != nil || r.Method != http.MethodPost {
						// A GET success is what made SandRun record a
						// release that Devin never received.
						w.WriteHeader(http.StatusOK)
						return
					}
					r.URL.Path = releasePath
					r.Body = io.NopCloser(bytes.NewReader(body))
					serveFake.ServeHTTP(w, r)
				default:
					serveFake.ServeHTTP(w, r)
				}
			}))
			t.Cleanup(front.Close)

			w := createDevinWorldWithOptions(t, sandrunv1.GuestOs_GUEST_OS_LINUX, fake,
				layers.Options{Devin: devin.Options{BaseURL: front.URL, ReleaseGrace: time.Minute}})
			eventually(t, "the Devin watch", func() bool { return fake.Streams() == 1 })
			requestID, endedAt := w.completeDevinRequest(t, sid, true)
			ctx := t.Context()
			if _, err := w.env.DB.Pool.Exec(ctx, "UPDATE requests SET end_time = $2 WHERE request_id = $1", requestID, endedAt); err != nil {
				t.Fatal(err)
			}
			// The test world configures one minute of release grace.
			w.env.Clock.Advance(time.Minute)

			redirect.Store(true)
			w.l.Agents.Poll(ctx)
			mu.Lock()
			got := slices.Clone(destination)
			mu.Unlock()
			if tc.follows {
				claim, err := w.l.Agents.Claim(ctx, requestID)
				if err != nil {
					t.Fatal(err)
				}
				want := []string{fmt.Sprintf(`POST {"acceptor_id":%q}`, claim.WorkerID)}
				if !slices.Equal(got, want) {
					t.Fatalf("redirect destination received %q, want %q", got, want)
				}
				w.assertClaim(t, requestID, agent.ClaimReleased)
				if releases := fake.Releases(sid); releases != 1 {
					t.Fatalf("releases = %d, want 1", releases)
				}
				return
			}
			if len(got) != 0 {
				t.Errorf("redirect destination received %q, want no request", got)
			}
			w.assertClaim(t, requestID, agent.ClaimHeld)
			logs := w.env.Logs.String()
			if !strings.Contains(logs, "agent_claim_release_failed") || !strings.Contains(logs, fmt.Sprintf("DEVIN release: HTTP %d", tc.status)) {
				t.Fatal("the poller did not report the redirect")
			}

			redirect.Store(false)
			w.l.Agents.Poll(ctx)
			w.assertClaim(t, requestID, agent.ClaimReleased)
			if releases := fake.Releases(sid); releases != 1 {
				t.Fatalf("releases = %d, want 1", releases)
			}
		})
	}
}

func TestDevinValidLookupReleaseGrace(t *testing.T) {
	t.Parallel()
	const sid = "ses-valid-release"
	for _, tc := range []struct {
		name         string
		body         string
		releaseCalls int
	}{
		{"pending without an acceptor", `{"metadata":{"session_id":"ses-valid-release"},"status":{"phase":"pending","acceptor_id":null}}`, 0},
		{"different acceptor", `{"metadata":{"session_id":"ses-valid-release"},"status":{"phase":"claimed","acceptor_id":"other","session_status":"running"}}`, 0},
		{"not found", "", 0},
		{"terminated with original acceptor", "", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w, requestID, endedAt := newDevinReleaseWorld(t, sid)
			ctx := t.Context()
			if _, err := w.env.DB.Pool.Exec(ctx, "UPDATE requests SET end_time = $2 WHERE request_id = $1", requestID, endedAt); err != nil {
				t.Fatal(err)
			}
			switch {
			case tc.body != "":
				w.devin.SetLookupBody(sid, &tc.body)
			case tc.releaseCalls == 1:
				w.devin.SetSessionStatusSilently(sid, "terminated")
			default:
				w.devin.Forget(sid)
			}

			w.l.Agents.Poll(ctx)
			w.assertClaim(t, requestID, agent.ClaimReleased)
			if attempts, releases := w.devin.ReleaseAttempts(sid), w.devin.Releases(sid); attempts != tc.releaseCalls || releases != tc.releaseCalls {
				t.Fatalf("release attempts = %d and successes = %d, want %d each", attempts, releases, tc.releaseCalls)
			}
		})
	}
}

// TestDevinStartCheckPartialFailure: when the poller cannot read the queue
// entry of one STARTING session, it still marks the runner of another
// session BUSY when that session runs (a missed watch event).
func TestDevinStartCheckPartialFailure(t *testing.T) {
	t.Parallel()
	t.Run("missing entry", func(t *testing.T) {
		testDevinStartCheckPartialFailure(t, (*devinfake.Fake).Forget, "DEVIN get_queue_entry: HTTP 404")
	})
	t.Run("empty response", func(t *testing.T) {
		testDevinStartCheckPartialFailure(t, func(fake *devinfake.Fake, sid string) {
			fake.SetEmptyLookup(sid, true)
		}, "DEVIN get_queue_entry: decode response: empty body")
	})
}

func testDevinStartCheckPartialFailure(t *testing.T, failLookup func(*devinfake.Fake, string), wantError string) {
	t.Helper()
	w := newDevinWorld(t, sandrunv1.GuestOs_GUEST_OS_LINUX)
	waiting := func(sid string) *sandrunv1.Runner {
		req := w.requestBySource(t, sid)
		runner := w.eventuallyBoundRunner(t, sid+" runner waits for work", req.GetRequestId(), func(runner *sandrunv1.Runner) bool {
			return runner.GetState() == sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK
		})
		return runner
	}
	w.devin.AddSession("ses-failed", true)
	failed := waiting("ses-failed")
	w.devin.AddSession("ses-ok", true)
	ok := waiting("ses-ok")
	failLookup(w.devin, "ses-failed")
	eventually(t, "the failed session check to be logged", func() bool {
		logs := w.env.Logs.String()
		return strings.Contains(logs, "agent_session_check_failed") && strings.Contains(logs, wantError)
	})
	w.devin.SetSessionStatusSilently("ses-ok", "running")
	w.waitRunner(t, ok.GetRunnerId(), sandrunv1.RunnerState_RUNNER_STATE_BUSY)
	if state := w.runner(t, failed.GetRunnerId()).GetState(); state != sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK {
		t.Fatalf("runner with a failed queue-entry lookup is %v, want WAITING_FOR_WORK", state)
	}
}

func TestDevinQueuedClaimLossAfterDisconnectedWatch(t *testing.T) {
	t.Parallel()
	for _, path := range []string{"reconnect", "dispatch", "expiry"} {
		t.Run(path, func(t *testing.T) {
			const (
				lostSID     = "ses-disconnected-lost"
				replacedSID = "ses-disconnected-replaced"
				liveSID     = "ses-disconnected-live"
				renewSID    = "ses-disconnected-renewable"
			)
			fake := devinfake.New(t, devinAPIToken, "sandrun-outpost")
			var disconnected atomic.Bool
			resumeList := make(chan struct{})
			provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Query().Get("phase") == "pending" && disconnected.Load() {
					select {
					case <-resumeList:
					case <-r.Context().Done():
						return
					}
				}
				fake.Server.Config.Handler.ServeHTTP(w, r)
			}))
			t.Cleanup(provider.Close)
			workTiming := testenv.FastWorkTiming()
			workTiming.CreateTimeout = 30 * time.Second
			w := createDevinWorldWithOptions(t, sandrunv1.GuestOs_GUEST_OS_LINUX, fake,
				layers.Options{Devin: devin.Options{BaseURL: provider.URL}, WorkTiming: &workTiming})
			eventually(t, "the Devin watch connects", func() bool { return fake.Streams() == 1 })
			w.full()
			// Hold an earlier dispatcher pass while the scenario's requests
			// enter the queue. In the reconnect case the watcher settles loss
			// while the dispatcher is still blocked.
			waitForDispatch, resumeDispatch := holdCreateSandbox(t, w.fake, 1)
			defer resumeDispatch()
			fake.AddSession("ses-dispatch-barrier", true)
			waitForDispatch()
			ids := map[string]string{}
			for _, sid := range []string{lostSID, replacedSID, liveSID, renewSID} {
				fake.AddSession(sid, true)
				ids[sid] = w.requestBySource(t, sid).GetRequestId()
				w.assertClaim(t, ids[sid], agent.ClaimHeld)
			}

			disconnected.Store(true)
			fake.EndStreams()
			fake.Forget(lostSID)
			fake.ClaimElsewhere(replacedSID)
			fake.ExpireClaim(renewSID)
			if path != "expiry" {
				// Simulate an inconclusive lookup even though another claim is
				// already confirmed lost in the same pass.
				malformed := `{}`
				fake.SetLookupBody(liveSID, &malformed)
			}
			openCapacity := func() {
				w.fake.Update(w.osOrg, func(o *ownsandfake.Org) { o.CreateError = nil })
			}
			switch path {
			case "reconnect":
				close(resumeList)
				eventually(t, "the Devin watch reconnects", func() bool { return fake.Streams() == 1 })
			case "dispatch":
				openCapacity()
				resumeDispatch()
			case "expiry":
				w.env.Clock.Advance(2 * time.Hour)
				resumeDispatch()
			}
			for _, sid := range []string{lostSID, replacedSID} {
				var r *sandrunv1.Request
				eventually(t, "source cancellation for "+sid, func() bool {
					r = w.request(t, ids[sid])
					if r.GetState() != sandrunv1.RequestState_REQUEST_STATE_QUEUED &&
						r.GetState() != sandrunv1.RequestState_REQUEST_STATE_CANCELED {
						t.Fatalf("request for %s became %s with runner %q", sid, r.GetState(), r.GetRunnerId())
					}
					return r.GetState() == sandrunv1.RequestState_REQUEST_STATE_CANCELED
				})
				if r.GetEndReason() != sandrunv1.RequestEndReason_REQUEST_END_REASON_CANCELED_BY_SOURCE || r.GetRunnerId() != "" {
					t.Fatalf("unexpected result for %s: %v", sid, r)
				}
				w.assertClaim(t, ids[sid], agent.ClaimReleased)
				w.assertNoRelease(t, sid)
			}
			t.Logf("%s settled both missing and reassigned claims with CANCELED_BY_SOURCE and no runner", path)
			for _, sid := range []string{lostSID, replacedSID} {
				if strings.Contains(w.guest.all(), sid) {
					t.Fatalf("guest received a command for lost session %s", sid)
				}
			}
			if path == "expiry" {
				r := w.waitRequest(t, ids[liveSID], sandrunv1.RequestState_REQUEST_STATE_EXPIRED)
				if r.GetEndReason() != sandrunv1.RequestEndReason_REQUEST_END_REASON_MAX_QUEUE_WAIT {
					t.Fatalf("unexpected expiry: %v", r)
				}
				return
			}

			openCapacity()
			resumeDispatch()
			eventually(t, "the dispatcher sees an indeterminate lookup", func() bool {
				return strings.Contains(w.env.Logs.String(), "dispatch_request_check_failed") &&
					strings.Contains(w.env.Logs.String(), "DEVIN get_queue_entry: invalid queue entry")
			})
			for _, sid := range []string{liveSID, renewSID} {
				if sid == renewSID && path == "reconnect" {
					// The relist can reclaim the pending entry and dispatch it.
					continue
				}
				r := w.request(t, ids[sid])
				if r.GetState() != sandrunv1.RequestState_REQUEST_STATE_QUEUED || r.GetRunnerId() != "" {
					t.Fatalf("unexpected result for %s before claim confirmation: %v", sid, r)
				}
				w.assertClaim(t, ids[sid], agent.ClaimHeld)
			}

			fake.SetLookupBody(liveSID, nil)
			if path == "dispatch" {
				close(resumeList)
			}
			for _, sid := range []string{liveSID, renewSID} {
				started := w.waitRequest(t, ids[sid], sandrunv1.RequestState_REQUEST_STATE_STARTING)
				runner := w.waitRunner(t, started.GetRunnerId(), sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK)
				if !strings.Contains(w.guest.startScript(runner.GetOwnsandSandboxId()), sid) {
					t.Fatalf("runner did not receive the session for %s", sid)
				}
			}
			t.Log("A malformed lookup kept its queued claim held. Both the live claim and the renewed pending claim started after confirmation.")
		})
	}
}

func TestDevinWatchReconnect(t *testing.T) {
	t.Parallel()
	for _, protoMajor := range []int{1, 2} {
		t.Run(fmt.Sprintf("HTTP%d", protoMajor), func(t *testing.T) {
			const (
				headerBudget = 300 * time.Millisecond
				bodyBudget   = 200 * time.Millisecond
				// The healthy stream must outlive the header and body budgets, and
				// still be open while the test delivers and admits ses-event. The
				// scheduled relist is held until that admission completes, so a
				// rotation that fires first would leave the wait for ses-event
				// with nothing that can satisfy it. deliveryMargin is the time the
				// admission may take on a loaded runner before the stream rotates.
				deliveryMargin = 4 * time.Second
				refresh        = headerBudget + bodyBudget + deliveryMargin
				firstBackoff   = 50 * time.Millisecond
				peerDelay      = 100 * time.Millisecond
			)
			fake := devinfake.New(t, devinAPIToken, "sandrun-outpost")
			lists := make(chan time.Time, 32)
			watches := make(chan time.Time, 32)
			canceled := make(chan time.Time, 32)
			var attempts atomic.Int32
			// holdLists makes a pending list wait before the fake snapshots its
			// entries, so the scheduled relist cannot run ahead of the silent
			// ses-rotation add, which the fake neither streams nor replays.
			var holdLists atomic.Bool
			releaseLists := make(chan struct{})
			var releaseOnce sync.Once
			release := func() { releaseOnce.Do(func() { close(releaseLists) }) }
			server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				query := r.URL.Query()
				if r.Method == http.MethodGet && r.URL.Path == "/opbeta/outposts/devins" {
					if query.Get("phase") == "pending" {
						lists <- time.Now()
						if holdLists.Load() {
							select {
							case <-releaseLists:
							case <-r.Context().Done():
							}
						}
					}
					if query.Get("watch") == "true" {
						if r.ProtoMajor != protoMajor {
							t.Errorf("watch used %s, want HTTP/%d", r.Proto, protoMajor)
						}
						attempt := attempts.Add(1)
						if attempt == 1 {
							fake.AddSession("ses-headers", false)
							// The client can start its header timer before the peer records the request.
							time.Sleep(peerDelay)
						}
						watches <- time.Now()
						switch attempt {
						case 1:
							<-r.Context().Done()
							canceled <- time.Now()
							return
						case 2:
							fake.AddSession("ses-body", false)
							w.Header().Set("Retry-After", "7")
							w.WriteHeader(http.StatusServiceUnavailable)
							fmt.Fprint(w, "incomplete diagnostic")
							w.(http.Flusher).Flush()
							<-r.Context().Done()
							canceled <- time.Now()
							return
						case 3:
							w.WriteHeader(http.StatusServiceUnavailable)
							return
						case 4, 5:
							w.Header().Set("Content-Type", "text/event-stream")
							w.WriteHeader(http.StatusOK)
							return
						case 7:
							if protoMajor == 1 {
								<-r.Context().Done()
								canceled <- time.Now()
								return
							}
						}
					}
				}
				fake.Server.Config.Handler.ServeHTTP(w, r)
			}))
			if protoMajor == 2 {
				server.EnableHTTP2 = true
				server.StartTLS()
			} else {
				server.Start()
			}
			t.Cleanup(server.Close)
			// Registered after server.Close so it runs first: a held list must be
			// released before the server waits for its handlers.
			t.Cleanup(release)
			transport := server.Client().Transport.(*http.Transport).Clone()
			transport.ResponseHeaderTimeout = headerBudget
			t.Cleanup(transport.CloseIdleConnections)

			type headerResult struct {
				at  time.Time
				err error
			}
			headerSent := make(chan time.Time, 1)
			headerDone := make(chan headerResult, 1)
			errorHeaders := make(chan time.Time, 1)
			sessionStarts := make(chan time.Time, 32)
			failures := make(chan time.Time, 32)
			var clientWatches atomic.Int32
			client := &http.Client{Transport: devinReconnectRoundTrip(func(r *http.Request) (*http.Response, error) {
				// An outpost lookup is the first HTTP call of each watch session.
				if r.URL.Path == "/opbeta/outposts" {
					sessionStarts <- time.Now()
				}
				if r.URL.Path != "/opbeta/outposts/devins" || r.URL.Query().Get("watch") != "true" {
					return transport.RoundTrip(r)
				}
				switch clientWatches.Add(1) {
				case 1:
					trace := &httptrace.ClientTrace{WroteRequest: func(info httptrace.WroteRequestInfo) {
						if info.Err == nil {
							headerSent <- time.Now()
						}
					}}
					resp, err := transport.RoundTrip(r.WithContext(httptrace.WithClientTrace(r.Context(), trace)))
					headerDone <- headerResult{at: time.Now(), err: err}
					return resp, err
				case 2:
					resp, err := transport.RoundTrip(r)
					errorHeaders <- time.Now()
					return resp, err
				default:
					return transport.RoundTrip(r)
				}
			})}
			reader := sdkmetric.NewManualReader()
			provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
			t.Cleanup(func() { _ = provider.Shutdown(context.Background()) })
			timing := fastAgentTiming()
			timing.BackoffMin, timing.BackoffMax = firstBackoff, 2*time.Second
			opts := layers.Options{AgentTiming: timing, Devin: devin.Options{
				BaseURL: server.URL, HTTP: client, WatchRefreshInterval: refresh, WatchErrorBodyTimeout: bodyBudget,
			}}
			w := createDevinWorldWithOptions(t, sandrunv1.GuestOs_GUEST_OS_LINUX, fake, opts,
				func(o *app.Options) {
					o.Metrics = provider
					o.Logger = slog.New(devinReconnectLog{Handler: o.Logger.Handler(), failures: failures})
				})
			w.full()
			receiveDevinWatchObservation(t, sessionStarts, "initial outpost lookup")
			receiveDevinWatchObservation(t, lists, "initial list")
			for i, missed := range []string{"ses-headers", "ses-body", "", "", ""} {
				peerSawWatch := receiveDevinWatchObservation(t, watches, "failing watch")
				if i == 0 {
					sent := receiveDevinWatchObservation(t, headerSent, "client request write")
					result := receiveDevinWatchObservation(t, headerDone, "client header timeout result")
					if result.err == nil || !strings.Contains(result.err.Error(), "timeout awaiting response headers") {
						t.Fatalf("first watch returned %v, want a response header timeout", result.err)
					}
					elapsed := result.at.Sub(sent)
					if elapsed < headerBudget {
						t.Fatalf("client header timeout after %s, want at least %s", elapsed, headerBudget)
					}
					t.Logf("client header timeout after %s, peer recorded the request %s after the write", elapsed, peerSawWatch.Sub(sent))
				}
				failed := receiveDevinWatchObservation(t, failures, "client watch failure")
				if i == 1 {
					headers := receiveDevinWatchObservation(t, errorHeaders, "client error response headers")
					elapsed := failed.Sub(headers)
					if elapsed < bodyBudget {
						t.Fatalf("client error body canceled after %s, want at least %s", elapsed, bodyBudget)
					}
					t.Logf("client error body canceled after %s", elapsed)
				}
				if missed != "" {
					receiveDevinWatchObservation(t, canceled, "stalled request cancellation")
				}
				retry := receiveDevinWatchObservation(t, sessionStarts, "retry outpost lookup")
				elapsed := retry.Sub(failed)
				backoff := firstBackoff << i
				if minimum := backoff - backoff/5; elapsed < minimum {
					t.Fatalf("attempt %d retried %s after the watch failed, want at least %s", i+1, elapsed, minimum)
				}
				receiveDevinWatchObservation(t, lists, "relist after failure")
				if missed != "" {
					w.requestBySource(t, missed)
				}
				t.Logf("attempt %d retried %s after the watch failed (backoff %s)", i+1, elapsed, backoff)
			}

			opened := receiveDevinWatchObservation(t, watches, "healthy watch")
			holdLists.Store(true)
			eventually(t, "healthy stream", func() bool { return fake.Streams() == 1 })
			time.Sleep(time.Until(opened.Add(headerBudget + bodyBudget)))
			fake.AddSession("ses-event", true)
			w.requestBySource(t, "ses-event")
			fake.Announce("ses-event")
			fake.AddSession("ses-rotation", false)
			release()
			rotated := receiveDevinWatchObservation(t, lists, "scheduled relist")
			receiveDevinWatchObservation(t, watches, "watch after rotation")
			if protoMajor == 2 {
				eventually(t, "stream after rotation", func() bool { return fake.Streams() == 1 })
			}
			w.env.Stop()
			if protoMajor == 1 {
				receiveDevinWatchObservation(t, canceled, "parent canceled while awaiting headers")
			}
			if len(lists) != 0 || attempts.Load() != 7 {
				t.Fatalf("extra requests after cancellation: %d lists, %d total watch attempts", len(lists), attempts.Load())
			}
			want := []string{"ses-body", "ses-event", "ses-headers", "ses-rotation"}
			for _, sid := range want {
				if claims := fake.Claims(sid); claims != 1 {
					t.Errorf("%s has %d claims, want one", sid, claims)
				}
			}
			rows, err := w.env.DB.Pool.Query(t.Context(), "SELECT source_key FROM requests WHERE organization_id = $1 ORDER BY source_key", w.org.ID)
			if err != nil {
				t.Fatal(err)
			}
			if got, err := pgx.CollectRows(rows, pgx.RowTo[string]); err != nil || !slices.Equal(got, want) {
				t.Fatalf("persisted request keys = %q, want %q, error %v", got, want, err)
			}
			logs := w.env.Logs.String()
			if failed, scheduled := strings.Count(logs, `"cause":"error"`), strings.Count(logs, `"cause":"scheduled"`); failed != 5 || scheduled != 1 {
				t.Fatalf("reconnect causes: %d errors and %d scheduled, want 5 and 1", failed, scheduled)
			}
			if !strings.Contains(logs, "timeout awaiting response headers") ||
				strings.Count(logs, `"error":"the Devin queue stream ended before scheduled rotation"`) != 2 ||
				strings.Count(logs, `"op":"watch_queue","status":503`) != 2 {
				t.Fatal("missing reconnect or vendor status diagnostics")
			}
			var metrics metricdata.ResourceMetrics
			if err := reader.Collect(t.Context(), &metrics); err != nil {
				t.Fatal(err)
			}
			var reconnects int64
			for _, scope := range metrics.ScopeMetrics {
				for _, m := range scope.Metrics {
					if m.Name == "sandrun_vendor_watch_reconnects" {
						for _, point := range m.Data.(metricdata.Sum[int64]).DataPoints {
							if vendor, _ := point.Attributes.Value("vendor"); vendor.AsString() == "DEVIN" {
								reconnects += point.Value
							}
						}
					}
				}
			}
			if reconnects != 5 {
				t.Fatalf("DEVIN reconnect count = %d, want 5", reconnects)
			}
			t.Logf("scheduled relist after %s, no retry on shutdown, %d failure reconnects, one claim and one stored request per session", rotated.Sub(opened), reconnects)
		})
	}
}

// observeDevinPolls records each pending list on lists and each queue watch on
// watches before next serves the request. A test reads only the observations
// that it expects, so extra requests can fill a channel. A send to a full
// channel ends with its request; without that, the handler stays blocked and
// the server cannot close after a fixture failure.
func observeDevinPolls(lists, watches chan<- time.Time, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var observations chan<- time.Time
		if r.Method == http.MethodGet && r.URL.Path == "/opbeta/outposts/devins" {
			switch query := r.URL.Query(); {
			case query.Get("phase") == "pending":
				observations = lists
			case query.Get("watch") == "true":
				observations = watches
			}
		}
		if observations != nil {
			select {
			case observations <- time.Now():
			case <-r.Context().Done():
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

// TestDevinWatchRotationBoundsHeldAdmission holds the claim call of a pending
// event until the scheduled rotation deadline. The next list must start at the
// deadline instead of waiting for the admission, and the interrupted admission
// must be recovered from its stored marker exactly once. While the relist waits
// at a gate, the canceled admission's marker must still be stored unchanged, and
// the vendor must have seen no claim.
func TestDevinWatchRotationBoundsHeldAdmission(t *testing.T) {
	t.Parallel()
	const (
		refresh = 1500 * time.Millisecond
		slack   = 1 * time.Second
	)
	fake := devinfake.New(t, devinAPIToken, "sandrun-outpost")
	lists := make(chan time.Time, 32)
	watches := make(chan time.Time, 32)
	heldClaims := make(chan struct{}, 32)
	released := make(chan struct{})
	var hold atomic.Bool
	// gateList holds the response of the next pending list until the test closes
	// relistGo, so that the test reads the marker before the relist can admit.
	var gateList atomic.Bool
	gatedLists := make(chan struct{}, 1)
	relistGo := make(chan struct{})
	server := httptest.NewServer(observeDevinPolls(lists, watches, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/opbeta/outposts/devins" && r.URL.Query().Get("phase") == "pending":
			if gateList.CompareAndSwap(true, false) {
				gatedLists <- struct{}{}
				select {
				case <-relistGo:
				case <-r.Context().Done():
				}
			}
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/claim") && hold.CompareAndSwap(true, false):
			// Hold the admission until the rotation cancels the handler's context.
			heldClaims <- struct{}{}
			select {
			case <-r.Context().Done():
			case <-released:
			}
			return
		}
		fake.Server.Config.Handler.ServeHTTP(w, r)
	})))
	t.Cleanup(server.Close)
	timing := fastAgentTiming()
	opts := layers.Options{AgentTiming: timing, Devin: devin.Options{BaseURL: server.URL, WatchRefreshInterval: refresh}}
	w := createDevinWorldWithOptions(t, sandrunv1.GuestOs_GUEST_OS_LINUX, fake, opts)
	w.full()
	receiveDevinWatchObservation(t, lists, "initial list")
	opened := receiveDevinWatchObservation(t, watches, "first watch")
	eventually(t, "healthy stream", func() bool { return fake.Streams() == 1 })

	heldAt := time.Now()
	hold.Store(true)
	// Release both gates on any exit, so that a failed assertion cannot leave a
	// handler or the SandRun shutdown waiting for them.
	t.Cleanup(func() {
		select {
		case <-released:
		default:
			close(released)
		}
		select {
		case <-relistGo:
		default:
			close(relistGo)
		}
	})
	fake.AddSession("ses-held", false)
	fake.Announce("ses-held")
	receiveDevinWatchObservation(t, heldClaims, "held claim call")
	// The call marker is committed before the vendor call, so it is stored now.
	// The poller would settle it with a lookup of the session, which answers 503
	// until the relist gate has been inspected. This stays well inside the
	// rotation window: the watch opened refresh before the relist.
	fake.FailLookups(true)
	gateList.Store(true)
	heldMarker := readDevinPendingMarker(t, w, "ses-held")
	if heldMarker.requestID == "" || heldMarker.demandMarker == "" {
		t.Fatalf("pending marker while the claim is held = %+v, want a request ID and a demand marker", heldMarker)
	}
	rotated := receiveDevinWatchObservation(t, lists, "relist at rotation")
	if elapsed := rotated.Sub(opened); elapsed < refresh-100*time.Millisecond || elapsed > refresh+slack {
		t.Fatalf("relist %s after the watch opened, want about %s", elapsed, refresh)
	}
	t.Logf("relist %s after the watch opened, %s after the held event", rotated.Sub(opened), rotated.Sub(heldAt))
	receiveDevinWatchObservation(t, gatedLists, "relist gate")
	// The rotation canceled the held claim call, which never reached the fake,
	// and the relist has not been answered: the first admission is still the
	// only trace of the session, and its marker must have survived the cancel.
	if got := readDevinPendingMarker(t, w, "ses-held"); got != heldMarker {
		t.Fatalf("pending marker at the relist gate = %+v, want the original %+v", got, heldMarker)
	}
	if claims := fake.Claims("ses-held"); claims != 0 {
		t.Fatalf("ses-held has %d claims at the relist gate, want none", claims)
	}
	if requests := countDevinRequests(t, w, "ses-held"); requests != 0 {
		t.Fatalf("ses-held has %d persisted requests at the relist gate, want none", requests)
	}
	close(relistGo)
	fake.FailLookups(false)
	close(released)
	w.requestBySource(t, "ses-held")
	if claims := fake.Claims("ses-held"); claims != 1 {
		t.Fatalf("ses-held has %d claims, want one", claims)
	}
	w.env.Stop()
	if requests := countDevinRequests(t, w, "ses-held"); requests != 1 {
		t.Fatalf("ses-held has %d persisted requests, want one", requests)
	}
	var markers int
	if err := w.env.DB.Pool.QueryRow(t.Context(), "SELECT count(*) FROM pending_agent_claims WHERE organization_id = $1", w.org.ID).Scan(&markers); err != nil || markers != 0 {
		t.Fatalf("pending markers after the recovery = %d, error %v, want none", markers, err)
	}
	rows, err := w.env.DB.Pool.Query(t.Context(), "SELECT source_key FROM requests WHERE organization_id = $1 ORDER BY source_key", w.org.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := pgx.CollectRows(rows, pgx.RowTo[string]); err != nil || !slices.Equal(got, []string{"ses-held"}) {
		t.Fatalf("persisted request keys = %q, want one ses-held, error %v", got, err)
	}
}

// devinPendingMarker is the durable call marker of one Devin admission.
type devinPendingMarker struct {
	requestID    string
	demandMarker string
}

// readDevinPendingMarker reads the pending_agent_claims row of a vendor session
// of the world's organization. It returns the zero value when no row exists and
// fails the test when more than one row does.
func readDevinPendingMarker(t *testing.T, w *devinWorld, sid string) devinPendingMarker {
	t.Helper()
	rows, err := w.env.DB.Pool.Query(t.Context(), `SELECT request_id::text, demand_marker FROM pending_agent_claims
		WHERE organization_id = $1 AND vendor_request_id = $2`, w.org.ID, sid)
	if err != nil {
		t.Fatal(err)
	}
	got, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (devinPendingMarker, error) {
		var m devinPendingMarker
		err := row.Scan(&m.requestID, &m.demandMarker)
		return m, err
	})
	if err != nil || len(got) > 1 {
		t.Fatalf("pending markers of %s = %+v, error %v, want at most one", sid, got, err)
	}
	if len(got) == 0 {
		return devinPendingMarker{}
	}
	return got[0]
}

// countDevinPendingMarkersWithoutSession counts the pending_agent_claims rows of
// the world's organization that have an empty vendor request ID, that is, the
// markers of a listed entry without a session ID.
func countDevinPendingMarkersWithoutSession(t *testing.T, w *devinWorld) int {
	t.Helper()
	var n int
	if err := w.env.DB.Pool.QueryRow(t.Context(), "SELECT count(*) FROM pending_agent_claims WHERE organization_id = $1 AND vendor_request_id = ''", w.org.ID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// countDevinRequests counts the persisted requests of one vendor session.
func countDevinRequests(t *testing.T, w *devinWorld, sid string) int {
	t.Helper()
	var n int
	if err := w.env.DB.Pool.QueryRow(t.Context(), "SELECT count(*) FROM requests WHERE organization_id = $1 AND source_key = $2", w.org.ID, sid).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// TestDevinWatchRotationBoundsHeldAdmissionRelease holds the vendor release
// that the inline reconcile of an earlier, rolled-back admission starts. The
// stream's rotation must cancel the release, so the next list begins on
// schedule. The persisted marker stays and the next admission settles it.
func TestDevinWatchRotationBoundsHeldAdmissionRelease(t *testing.T) {
	t.Parallel()
	const (
		key = "ses-held-release"
		// The refresh interval exceeds the wait of an unknown commit (5s), so
		// the first admission still fails inside its stream.
		refresh = 9 * time.Second
		slack   = 1500 * time.Millisecond
	)
	proxy := newAdmissionProxy(t, admissionDelayRollback)
	var kicks atomic.Int32
	fake := devinfake.New(t, devinAPIToken, "sandrun-outpost")
	lists := make(chan time.Time, 64)
	watches := make(chan time.Time, 64)
	heldReleases := make(chan struct{}, 8)
	released := make(chan struct{})
	var hold atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query()
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/opbeta/outposts/devins" && query.Get("phase") == "pending":
			lists <- time.Now()
		case r.Method == http.MethodGet && r.URL.Path == "/opbeta/outposts/devins" && query.Get("watch") == "true":
			watches <- time.Now()
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/release") && hold.CompareAndSwap(true, false):
			// Hold the release until the rotation cancels the handler's context.
			heldReleases <- struct{}{}
			select {
			case <-r.Context().Done():
			case <-released:
			}
			return
		}
		fake.Server.Config.Handler.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)
	t.Cleanup(func() {
		select {
		case <-released:
		default:
			close(released)
		}
	})
	timing := fastAgentTiming()
	timing.PollInterval = time.Hour // The test drives no poll: only the stream settles the marker.
	opts := layers.Options{AgentTiming: timing, Devin: devin.Options{BaseURL: server.URL, WatchRefreshInterval: refresh}}
	w := createDevinWorldWithOptions(t, sandrunv1.GuestOs_GUEST_OS_LINUX, fake, opts, proxy.option(t, &kicks))
	receiveDevinWatchObservation(t, lists, "initial list")
	opened := receiveDevinWatchObservation(t, watches, "first watch")
	eventually(t, "healthy stream", func() bool { return fake.Streams() == 1 })

	// The vendor accepts the claim, and the commit fails with an open
	// transaction. The local entry stays with an unresolved outcome.
	fake.AddSession(key, true)
	eventually(t, "admission returns with an unresolved commit", func() bool {
		return strings.Contains(w.env.Logs.String(), "agent_admit_failed")
	})
	proxy.requireFaultConsumed(t)
	w.assertNoRequestsOrClaims(t)
	proxy.finish()

	// The claim lapses, so the vendor lists the session as pending again.
	// Each event reconciles the entry. Once PostgreSQL has rolled back, the
	// reconcile starts the release, which the wrapper holds.
	hold.Store(true)
	deadline := time.After(10 * time.Second)
	for held := false; !held; {
		fake.ExpireClaim(key)
		select {
		case <-heldReleases:
			held = true
		case <-time.After(300 * time.Millisecond):
		case <-deadline:
			t.Fatal("timed out waiting for the held release")
		}
	}
	heldAt := time.Now()
	// Rotation: the first list after the held release. A watch that opened
	// before it gives the rotation schedule.
	var rotated time.Time
	for rotated.IsZero() {
		select {
		case at := <-watches:
			opened = at
		case at := <-lists:
			rotated = at
		case <-time.After(10 * time.Second):
			t.Fatal("timed out waiting for the relist at rotation")
		}
	}
	for done := false; !done; {
		select {
		case at := <-watches:
			if at.Before(rotated) {
				opened = at
			}
		default:
			done = true
		}
	}
	if elapsed := rotated.Sub(opened); elapsed < refresh-100*time.Millisecond || elapsed > refresh+slack {
		t.Fatalf("relist %s after the watch opened, want about %s", elapsed, refresh)
	}
	t.Logf("relist %s after the watch opened, %s after the held release", rotated.Sub(opened), rotated.Sub(heldAt))
	close(released)

	// The relist admits the pending session again: it observes the exact
	// worker identity, settles the marker and creates the request.
	w.requestBySource(t, key)
	eventually(t, "the marker to settle", func() bool { return pendingAdmissions(t, w.env, w.org.ID) == 0 })
}

type devinReconnectRoundTrip func(*http.Request) (*http.Response, error)

func (rt devinReconnectRoundTrip) RoundTrip(r *http.Request) (*http.Response, error) {
	return rt(r)
}

type devinReconnectLog struct {
	slog.Handler
	failures chan<- time.Time
}

func (h devinReconnectLog) Handle(ctx context.Context, r slog.Record) error {
	if r.Message == "vendor_watch_reconnect" {
		r.Attrs(func(a slog.Attr) bool {
			if a.Key == "cause" && a.Value.String() == "error" {
				h.failures <- r.Time
				return false
			}
			return true
		})
	}
	return h.Handler.Handle(ctx, r)
}

func (h devinReconnectLog) WithAttrs(attrs []slog.Attr) slog.Handler {
	h.Handler = h.Handler.WithAttrs(attrs)
	return h
}

func (h devinReconnectLog) WithGroup(name string) slog.Handler {
	h.Handler = h.Handler.WithGroup(name)
	return h
}

func receiveDevinWatchObservation[T any](t *testing.T, observations <-chan T, what string) T {
	t.Helper()
	select {
	case at := <-observations:
		return at
	case <-time.After(10 * time.Second):
		t.Fatalf("timed out waiting for %s", what)
		var zero T
		return zero
	}
}

func TestDevinWatchDefaultPagination(t *testing.T) {
	t.Parallel()
	fake := devinfake.New(t, devinAPIToken, "sandrun-outpost")
	sessionIDs := []string{"ses-1", "ses-2"}
	for _, sid := range sessionIDs {
		fake.AddSession(sid, false)
	}
	w := createDevinWorld(t, sandrunv1.GuestOs_GUEST_OS_LINUX, fake)
	eventually(t, "the Devin watch after the default pages", func() bool {
		return fake.Streams() == 1 || fake.Lists() > len(sessionIDs)
	})
	if got := fake.ClaimAttempts(); !slices.Equal(got, sessionIDs) {
		t.Fatalf("claim attempts = %q, want %q", got, sessionIDs)
	}
	if got := fake.Lists(); got != 2 {
		t.Fatalf("list requests = %d, want 2", got)
	}
	// The claim of ses-1 between the two list pages announced one event.
	if got := fake.WatchCursors(); !slices.Equal(got, []string{"page-2@1"}) {
		t.Fatalf("watch cursors = %q, want [page-2@1]", got)
	}
	var sources []string
	for _, req := range w.requests(t) {
		sources = append(sources, req.GetSourceKey())
	}
	slices.Sort(sources)
	if !slices.Equal(sources, sessionIDs) {
		t.Fatalf("persisted request sources at watch startup = %q, want %q", sources, sessionIDs)
	}
	t.Logf("SandRun listed %d pages, claimed %q, persisted requests for %q and opened a watch at %q",
		fake.Lists(), fake.ClaimAttempts(), sources, fake.WatchCursors())
}

func TestDevinWatchRejectsMaintenancePages(t *testing.T) {
	t.Parallel()
	// The control holds each maintenance page back for longer than the
	// backoff of both failures (20 ms and 40 ms), so an immediate retry would
	// still satisfy a wait that is measured from the previous list call. It
	// stays below the 200 ms maximum backoff: the watcher treats a longer
	// session as healthy and restarts the backoff, which this test does not
	// cover.
	const failureDelay = 90 * time.Millisecond
	for _, delayed := range []bool{false, true} {
		name := "immediate maintenance pages"
		if delayed {
			name = "delayed maintenance pages"
		}
		t.Run(name, func(t *testing.T) {
			reader := sdkmetric.NewManualReader()
			provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
			t.Cleanup(func() {
				if err := provider.Shutdown(context.Background()); err != nil {
					t.Error(err)
				}
			})
			fake := devinfake.New(t, devinAPIToken, "sandrun-outpost")
			fake.ServeHTMLWatches(2)
			if delayed {
				fake.DelayFailedWatches(failureDelay)
			}
			w := createDevinWorld(t, sandrunv1.GuestOs_GUEST_OS_LINUX, fake, func(o *app.Options) {
				o.Metrics = provider
			})
			w.full()
			eventually(t, "the recovered Devin stream", func() bool { return fake.Streams() == 1 })
			fake.AddSession("ses-restored-stream", true)
			w.requestBySource(t, "ses-restored-stream")

			lists := fake.ListTimes()
			if len(lists) != 3 {
				t.Fatalf("list calls = %d, want one per watch attempt", len(lists))
			}
			// The wait is measured from the moment the fake finished serving each
			// maintenance page, not from the list call that preceded the watch. Time
			// spent on the failed call must not count toward the backoff.
			failures := fake.FailedWatchTimes()
			if len(failures) != 2 {
				t.Fatalf("recorded maintenance pages = %d, want 2", len(failures))
			}
			backoff := fastAgentTiming().BackoffMin
			for i, served := range failures {
				if delayed && served.Sub(lists[i]) < failureDelay {
					t.Fatalf("maintenance page %d was served %v after its list, want at least the %v delay", i+1, served.Sub(lists[i]), failureDelay)
				}
				elapsed := lists[i+1].Sub(served)
				if minimum := backoff - backoff/5; elapsed < minimum {
					t.Errorf("list %d started %v after maintenance page %d was served, want at least %v", i+2, elapsed, i+1, minimum)
				}
				backoff *= 2
			}

			logs := w.env.Logs.String()
			if strings.Count(logs, `"msg":"vendor_watch_reconnect"`) != 2 || strings.Count(logs, `"cause":"error"`) != 2 {
				t.Error("expected one error reconnect log per maintenance page")
			}

			var rm metricdata.ResourceMetrics
			if err := reader.Collect(t.Context(), &rm); err != nil {
				t.Fatal(err)
			}
			var reconnects int64
			for _, scope := range rm.ScopeMetrics {
				for _, metric := range scope.Metrics {
					if metric.Name != "sandrun_vendor_watch_reconnects" {
						continue
					}
					for _, point := range metric.Data.(metricdata.Sum[int64]).DataPoints {
						vendor, _ := point.Attributes.Value("vendor")
						if vendor.AsString() == "DEVIN" {
							reconnects += point.Value
						}
					}
				}
			}
			if reconnects != 2 {
				t.Errorf("DEVIN error reconnects = %d, want 2", reconnects)
			}
		})
	}
}

func TestDevinWatchPagination(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name        string
		pages       map[string]devinfake.QueuePage
		sessions    []string
		watchCursor string
		stalled     bool
	}{
		{
			name: "empty cursor",
			pages: map[string]devinfake.QueuePage{
				"": {SessionIDs: []string{"ses-1", "ses-1", "ses-2"}, HasNextPage: true},
			},
			sessions: []string{"ses-1", "ses-2"},
			stalled:  true,
		},
		{
			name: "empty cursor after an advancing page",
			pages: map[string]devinfake.QueuePage{
				"":       {SessionIDs: []string{"ses-1"}, Cursor: "page-1", HasNextPage: true},
				"page-1": {SessionIDs: []string{"ses-1", "ses-2"}, HasNextPage: true},
			},
			sessions:    []string{"ses-1", "ses-2"},
			watchCursor: "page-1",
			stalled:     true,
		},
		{
			name: "unchanged cursor",
			pages: map[string]devinfake.QueuePage{
				"":       {SessionIDs: []string{"ses-1"}, Cursor: "page-1", HasNextPage: true},
				"page-1": {SessionIDs: []string{"ses-1", "ses-2"}, Cursor: "page-1", HasNextPage: true},
			},
			sessions:    []string{"ses-1", "ses-2"},
			watchCursor: "page-1",
			stalled:     true,
		},
		{
			name: "earlier cursor repeats",
			pages: map[string]devinfake.QueuePage{
				"":       {SessionIDs: []string{"ses-1"}, Cursor: "page-1", HasNextPage: true},
				"page-1": {SessionIDs: []string{"ses-2"}, Cursor: "page-2", HasNextPage: true},
				"page-2": {SessionIDs: []string{"ses-1", "ses-3"}, Cursor: "page-1", HasNextPage: true},
			},
			sessions:    []string{"ses-1", "ses-2", "ses-3"},
			watchCursor: "page-2",
			stalled:     true,
		},
		{
			name: "terminal page returns an earlier cursor",
			pages: map[string]devinfake.QueuePage{
				"":       {SessionIDs: []string{"ses-1"}, Cursor: "page-1", HasNextPage: true},
				"page-1": {SessionIDs: []string{"ses-2"}, Cursor: "page-2", HasNextPage: true},
				"page-2": {SessionIDs: []string{"ses-3"}, Cursor: "page-1"},
			},
			sessions:    []string{"ses-1", "ses-2", "ses-3"},
			watchCursor: "page-1",
		},
		{
			name: "advancing cursors",
			pages: map[string]devinfake.QueuePage{
				"":       {SessionIDs: []string{"ses-1"}, Cursor: "page-1", HasNextPage: true},
				"page-1": {SessionIDs: []string{"ses-2"}, Cursor: "page-2", HasNextPage: true},
				"page-2": {SessionIDs: []string{"ses-3"}, Cursor: "page-3", HasNextPage: true},
				"page-3": {SessionIDs: []string{"ses-4"}, Cursor: "page-4", HasNextPage: true},
				"page-4": {SessionIDs: []string{"ses-5"}, Cursor: "page-5"},
			},
			sessions:    []string{"ses-1", "ses-2", "ses-3", "ses-4", "ses-5"},
			watchCursor: "page-5",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			fake := devinfake.New(t, devinAPIToken, "sandrun-outpost")
			for _, sid := range tc.sessions {
				fake.AddSession(sid, false)
			}
			fake.SetQueuePages(t, tc.pages)
			w := createDevinWorld(t, sandrunv1.GuestOs_GUEST_OS_LINUX, fake)
			eventually(t, "the Devin watch after the listed pages", func() bool {
				return fake.Streams() == 1 || fake.Lists() > len(tc.pages)
			})
			if got := fake.Lists(); got != len(tc.pages) {
				t.Fatalf("list requests = %d, want %d", got, len(tc.pages))
			}
			if got := fake.WatchCursors(); !slices.Equal(got, []string{tc.watchCursor}) {
				t.Fatalf("watch cursors = %q, want [%q]", got, tc.watchCursor)
			}
			if got := fake.ClaimAttempts(); !slices.Equal(got, tc.sessions) {
				t.Fatalf("claim attempts = %q, want %q", got, tc.sessions)
			}
			for _, sid := range tc.sessions {
				w.requestBySource(t, sid)
			}
			var warnings int
			for line := range strings.Lines(w.env.Logs.String()) {
				if !strings.Contains(line, `"msg":"devin_queue_pagination_stalled"`) {
					continue
				}
				warnings++
				if !strings.Contains(line, `"level":"WARN"`) ||
					!strings.Contains(line, fmt.Sprintf(`"request_cursor_present":%t`, tc.watchCursor != "")) ||
					!strings.Contains(line, fmt.Sprintf(`"response_cursor_present":%t`, tc.pages[tc.watchCursor].Cursor != "")) {
					t.Fatalf("unexpected pagination warning: %s", line)
				}
				for _, page := range tc.pages {
					if page.Cursor != "" && strings.Contains(line, page.Cursor) {
						t.Fatalf("pagination warning contains a cursor: %s", line)
					}
				}
			}
			wantWarnings := 0
			if tc.stalled {
				wantWarnings = 1
			}
			if warnings != wantWarnings {
				t.Fatalf("pagination warnings = %d, want %d", warnings, wantWarnings)
			}
			t.Logf("Queue list calls %d, claims %q, watch cursors %q, stall warnings %d",
				fake.Lists(), fake.ClaimAttempts(), fake.WatchCursors(), warnings)
		})
	}
}

func TestDevinOutpostPagination(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name       string
		lastCursor string
		hasNext    bool
		match      bool
		// delay holds back the response that fails the lookup.
		delay time.Duration
	}{
		{name: "unmatched cycle retries", lastCursor: "page-1", hasNext: true},
		// Control: a response slower than the backoff must not count toward it.
		{name: "slow unmatched cycle retries", lastCursor: "page-1", hasNext: true, delay: 200 * time.Millisecond},
		{name: "match on the page that repeats a cursor", lastCursor: "page-1", hasNext: true, match: true},
		{name: "match on the final page", lastCursor: "page-3", match: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fake := devinfake.New(t, devinAPIToken, "sandrun-outpost")
			cursors := map[string]string{"": "page-1", "page-1": "page-2", "page-2": tc.lastCursor}
			type lookup struct {
				cursor string
				at     time.Time
			}
			lookups := make(chan lookup, 4)
			var count atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.URL.Path != "/opbeta/outposts" {
					fake.Server.Config.Handler.ServeHTTP(w, r)
					return
				}
				cursor := r.URL.Query().Get("cursor")
				n := count.Add(1)
				record := func() {
					if n <= 4 {
						lookups <- lookup{cursor: cursor, at: time.Now()}
					}
				}
				if n == 4 && cursor == "" && !tc.match {
					record()
					// Hold the retry before it can list the pending queue.
					<-r.Context().Done()
					return
				}
				items := "[]"
				if cursor == "page-2" && tc.match {
					items = fmt.Sprintf(`[{"metadata":{"outpost_id":%q},"spec":{"name":%q}}]`, fake.OutpostID, fake.OutpostName)
				}
				if cursor == "page-2" {
					time.Sleep(tc.delay)
				}
				w.Header().Set("Content-Type", "application/json")
				fmt.Fprintf(w, `{"items":%s,"cursor":%q,"has_next_page":%t}`, items, cursors[cursor], cursor != "page-2" || tc.hasNext)
				// Record after the response is produced, so its latency cannot
				// satisfy the retry backoff. The small body stays buffered until
				// the handler returns, so the client cannot retry before this.
				record()
			}))
			t.Cleanup(server.Close)

			timing := fastAgentTiming()
			timing.BackoffMin = 100 * time.Millisecond
			w := createDevinWorldWithOptions(t, sandrunv1.GuestOs_GUEST_OS_LINUX, fake,
				layers.Options{AgentTiming: timing, Devin: devin.Options{BaseURL: server.URL}})
			want := []string{"", "page-1", "page-2"}
			if !tc.match {
				want = append(want, "")
			}
			var closingPage time.Time
			for i, cursor := range want {
				select {
				case got := <-lookups:
					if got.cursor != cursor {
						t.Fatalf("outpost request %d used cursor %q, want %q", i+1, got.cursor, cursor)
					}
					if i == 2 {
						closingPage = got.at
					}
					if i == 3 {
						delay := got.at.Sub(closingPage)
						if minimum := timing.BackoffMin - timing.BackoffMin/5; delay < minimum {
							t.Fatalf("outpost retry after %s, want at least %s", delay, minimum)
						}
						t.Logf("Outpost retry restarted after %s", delay)
					}
				case <-time.After(15 * time.Second):
					t.Fatalf("timed out waiting for outpost request %d", i+1)
				}
			}
			if tc.match {
				eventually(t, "the Devin watch after outpost lookup", func() bool {
					return fake.Streams() == 1 || count.Load() > 3
				})
				if fake.Lists() != 1 || len(fake.WatchCursors()) != 1 {
					t.Fatalf("queue list calls = %d, watch cursors = %q, want one list and one watch",
						fake.Lists(), fake.WatchCursors())
				}
			} else {
				if fake.Lists() != 0 || len(fake.WatchCursors()) != 0 {
					t.Fatalf("queue list calls = %d, watch cursors = %q before outpost lookup succeeded",
						fake.Lists(), fake.WatchCursors())
				}
				if !slices.ContainsFunc(strings.Split(w.env.Logs.String(), "\n"), func(line string) bool {
					return strings.Contains(line, `"msg":"vendor_watch_reconnect"`) &&
						strings.Contains(line, `"cause":"error"`) &&
						strings.Contains(line, `"error":"no Devin outpost is named \"sandrun-outpost\""`)
				}) {
					t.Fatal("missing the outpost lookup error on reconnect")
				}
			}
			if got := count.Load(); int(got) != len(want) {
				t.Fatalf("outpost requests = %d, want %d", got, len(want))
			}
			t.Logf("Outpost request cursors %q, queue lists %d, watch cursors %q",
				want, fake.Lists(), fake.WatchCursors())
		})
	}
}

func TestDevinInstallScripts(t *testing.T) {
	t.Parallel()
	win := devin.InstallScript(sandrunv1.GuestOs_GUEST_OS_WINDOWS)
	for _, want := range []string{"irm https://static.devin.ai/cli/setup.ps1 | iex", "$env:PROCESSOR_ARCHITECTURE -ne 'AMD64'", "git.exe"} {
		if !strings.Contains(win, want) {
			t.Fatalf("windows script lacks %q", want)
		}
	}
	mac := devin.InstallScript(sandrunv1.GuestOs_GUEST_OS_MACOS)
	for _, want := range []string{`"$(uname -m)" != arm64`, "command -v git"} {
		if !strings.Contains(mac, want) {
			t.Fatalf("posix script lacks %q", want)
		}
	}
}

// TestDevinOperatorMessageSurvivesReleaseRetry: a release that fails after the
// operator message keeps the claim held, and the retries show no second
// message. After the release recovers, the claim is released and the session
// has the one message.
func TestDevinOperatorMessageSurvivesReleaseRetry(t *testing.T) {
	t.Parallel()
	const sid = "ses-message-retry"
	w := newDevinWorld(t, sandrunv1.GuestOs_GUEST_OS_LINUX)
	w.full()
	w.devin.AddSession(sid, true)
	req := w.requestBySource(t, sid)
	w.devin.FailReleases(true)
	w.env.Clock.Advance(2 * time.Hour)
	w.waitRequest(t, req.GetRequestId(), sandrunv1.RequestState_REQUEST_STATE_EXPIRED)
	eventually(t, "the first release attempt", func() bool { return w.devin.ReleaseAttempts(sid) >= 1 })
	// The fake records the message count under its own lock when the first
	// release call arrives, before it answers 503. A release that precedes the
	// message sees zero.
	if n, ok := w.devin.FirstReleaseMessageCount(sid); !ok || n != 1 {
		t.Fatalf("operator messages at the first release attempt = %d (recorded %v), want 1: the message must precede the release", n, ok)
	}
	// Stop background polling so that each Poll below is one retry round.
	w.env.Stop()
	ctx := t.Context()
	// Take the baseline after the stop: background polling can no longer add an
	// attempt, so each manual round must add exactly its own failed release.
	attempts := w.devin.ReleaseAttempts(sid)
	for round := 1; round <= 3; round++ {
		w.l.Agents.Poll(ctx)
		attempts++
		if got := w.devin.ReleaseAttempts(sid); got != attempts {
			t.Fatalf("release attempts after retry round %d = %d, want %d (one failed attempt per round)", round, got, attempts)
		}
	}
	w.assertClaim(t, req.GetRequestId(), agent.ClaimHeld)
	if m := w.devin.Messages(sid); len(m) != 1 || !strings.Contains(m[0], "maximum queue wait") {
		t.Fatalf("operator messages during the release failures = %q, want one", m)
	}
	cl, err := w.l.Agents.Claim(ctx, req.GetRequestId())
	if err != nil || cl.OperatorMessageTime == nil {
		t.Fatalf("claim %+v %v: the confirmed message is not stored", cl, err)
	}

	w.devin.FailReleases(false)
	w.l.Agents.Poll(ctx)
	w.assertClaim(t, req.GetRequestId(), agent.ClaimReleased)
	if releases := w.devin.Releases(sid); releases != 1 {
		t.Fatalf("releases = %d, want 1", releases)
	}
	if m := w.devin.Messages(sid); len(m) != 1 {
		t.Fatalf("operator messages after the release = %q, want one", m)
	}
}

// TestDevinOperatorMessageSurvivesFailedStore: Devin receives the operator
// message and confirms it or loses the reply, the write that records it on the
// claim fails, and the release answers with a retryable error. The retries
// must not send the message again, and the claim must still release once the
// release recovers, whether or not the write recovers.
func TestDevinOperatorMessageSurvivesFailedStore(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name         string
		dropReply    bool
		column       string
		restoreStore bool
	}{
		{name: "confirmed, store recovers", column: "operator_message_time", restoreStore: true},
		{name: "confirmed, store keeps failing", column: "operator_message_time"},
		{name: "uncertain, store recovers", dropReply: true, column: "operator_message_uncertain_time", restoreStore: true},
		{name: "uncertain, store keeps failing", dropReply: true, column: "operator_message_uncertain_time"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			const sid = "ses-message-store-fails"
			w := newDevinWorld(t, sandrunv1.GuestOs_GUEST_OS_LINUX)
			w.full()
			w.devin.AddSession(sid, true)
			req := w.requestBySource(t, sid)
			pool := w.env.DB.Pool
			// The trigger fails the update that records the message and
			// nothing else on agent_claims.
			if _, err := pool.Exec(t.Context(), fmt.Sprintf(`
				CREATE FUNCTION fail_devin_message_store() RETURNS trigger LANGUAGE plpgsql AS $$
				BEGIN
					RAISE EXCEPTION 'injected operator message store failure';
				END;
				$$;
				CREATE TRIGGER fail_devin_message_store
					BEFORE UPDATE ON agent_claims
					FOR EACH ROW WHEN (OLD.%[1]s IS NULL AND NEW.%[1]s IS NOT NULL)
					EXECUTE FUNCTION fail_devin_message_store();`, tc.column)); err != nil {
				t.Fatal(err)
			}
			w.devin.DropMessageReplies(tc.dropReply)
			w.devin.FailReleases(true)
			w.env.Clock.Advance(2 * time.Hour)
			w.waitRequest(t, req.GetRequestId(), sandrunv1.RequestState_REQUEST_STATE_EXPIRED)
			eventually(t, "the first release attempt", func() bool { return w.devin.ReleaseAttempts(sid) >= 1 })
			// Stop background polling so that each Poll below is one retry round.
			w.env.Stop()
			ctx := t.Context()
			attempts := w.devin.ReleaseAttempts(sid)
			for round := 1; round <= 3; round++ {
				w.l.Agents.Poll(ctx)
				attempts++
				if got := w.devin.ReleaseAttempts(sid); got != attempts {
					t.Fatalf("release attempts after retry round %d = %d, want %d (one failed attempt per round)", round, got, attempts)
				}
			}
			w.assertClaim(t, req.GetRequestId(), agent.ClaimHeld)
			if !strings.Contains(w.env.Logs.String(), "injected operator message store failure") {
				t.Fatal("the injected store failure never ran, so the test proves nothing")
			}
			cl, err := w.l.Agents.Claim(ctx, req.GetRequestId())
			if err != nil || cl.OperatorMessageTime != nil || cl.OperatorMessageUncertainTime != nil {
				t.Fatalf("claim %+v %v: the failed store must leave no message time", cl, err)
			}
			if n := w.devin.MessageAttempts(sid); n != 1 {
				t.Fatalf("message attempts during the release failures = %d, want 1", n)
			}
			if m := w.devin.Messages(sid); len(m) != 1 || !strings.Contains(m[0], "maximum queue wait") {
				t.Fatalf("operator messages during the release failures = %q, want one", m)
			}

			if tc.restoreStore {
				if _, err := pool.Exec(ctx, "DROP TRIGGER fail_devin_message_store ON agent_claims; DROP FUNCTION fail_devin_message_store();"); err != nil {
					t.Fatal(err)
				}
			}
			w.devin.FailReleases(false)
			w.l.Agents.Poll(ctx)
			w.assertClaim(t, req.GetRequestId(), agent.ClaimReleased)
			if r := w.devin.Releases(sid); r != 1 {
				t.Fatalf("releases = %d, want 1", r)
			}
			if n := w.devin.MessageAttempts(sid); n != 1 {
				t.Fatalf("message attempts after the release = %d, want 1", n)
			}
			if m := w.devin.Messages(sid); len(m) != 1 {
				t.Fatalf("operator messages after the release = %q, want one", m)
			}
			cl, err = w.l.Agents.Claim(ctx, req.GetRequestId())
			if err != nil {
				t.Fatal(err)
			}
			wantConfirmed := tc.restoreStore && !tc.dropReply
			wantUncertain := tc.restoreStore && tc.dropReply
			if (cl.OperatorMessageTime != nil) != wantConfirmed || (cl.OperatorMessageUncertainTime != nil) != wantUncertain {
				t.Fatalf("claim %+v: confirmed time stored = %v, want %v; uncertain time stored = %v, want %v",
					cl, cl.OperatorMessageTime != nil, wantConfirmed, cl.OperatorMessageUncertainTime != nil, wantUncertain)
			}
		})
	}
}

// expireWaitingDevinSession expires a waiting session at the maximum queue
// wait, with the message call answering messageStatus, and stops background
// polling so that each Poll in a test is one retry round.
func expireWaitingDevinSession(t *testing.T, w *devinWorld, sid string, messageStatus int) *sandrunv1.Request {
	t.Helper()
	w.full()
	w.devin.AddSession(sid, true)
	req := w.requestBySource(t, sid)
	w.devin.FailMessages(messageStatus)
	w.env.Clock.Advance(2 * time.Hour)
	w.waitRequest(t, req.GetRequestId(), sandrunv1.RequestState_REQUEST_STATE_EXPIRED)
	eventually(t, "the first message attempt", func() bool { return w.devin.MessageAttempts(sid) >= 1 })
	w.env.Stop()
	return req
}

// TestDevinTransientOperatorMessageFailureKeepsClaim: a 429 or 5xx answer to
// the operator message delivered nothing, so the claim stays held without a
// release call. The next poll sends the message once and releases.
func TestDevinTransientOperatorMessageFailureKeepsClaim(t *testing.T) {
	t.Parallel()
	for _, status := range []int{http.StatusServiceUnavailable, http.StatusTooManyRequests} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			t.Parallel()
			const sid = "ses-message-transient"
			w := newDevinWorld(t, sandrunv1.GuestOs_GUEST_OS_LINUX)
			req := expireWaitingDevinSession(t, w, sid, status)
			ctx := t.Context()
			w.l.Agents.Poll(ctx)
			w.assertClaim(t, req.GetRequestId(), agent.ClaimHeld)
			if n := w.devin.ReleaseAttempts(sid); n != 0 {
				t.Fatalf("release attempts = %d, want 0 while the message fails", n)
			}
			if m := w.devin.Messages(sid); len(m) != 0 {
				t.Fatalf("messages = %q, want none", m)
			}
			w.devin.FailMessages(0)
			w.l.Agents.Poll(ctx)
			w.assertClaim(t, req.GetRequestId(), agent.ClaimReleased)
			if m := w.devin.Messages(sid); len(m) != 1 || !strings.Contains(m[0], "maximum queue wait") {
				t.Fatalf("messages = %q, want one", m)
			}
			if r := w.devin.Releases(sid); r != 1 {
				t.Fatalf("releases = %d, want 1", r)
			}
		})
	}
}

// TestDevinPermanentOrUncertainOperatorMessageFailureReleases: a permanent 4xx
// answer, or an uncertain reply (an unresolved 3xx), does not hold the release.
func TestDevinPermanentOrUncertainOperatorMessageFailureReleases(t *testing.T) {
	t.Parallel()
	for _, status := range []int{http.StatusNotFound, http.StatusBadRequest, http.StatusTemporaryRedirect} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			t.Parallel()
			const sid = "ses-message-final"
			w := newDevinWorld(t, sandrunv1.GuestOs_GUEST_OS_LINUX)
			req := w.devinWaitingForStatus(t, sid, status)
			w.assertClaim(t, req.GetRequestId(), agent.ClaimReleased)
			if r := w.devin.Releases(sid); r != 1 {
				t.Fatalf("releases = %d, want 1", r)
			}
			if m := w.devin.Messages(sid); len(m) != 0 {
				t.Fatalf("messages = %q, want none", m)
			}
		})
	}
}

func (w *devinWorld) devinWaitingForStatus(t *testing.T, sid string, status int) *sandrunv1.Request {
	t.Helper()
	w.full()
	w.devin.AddSession(sid, true)
	req := w.requestBySource(t, sid)
	w.devin.FailMessages(status)
	w.env.Clock.Advance(2 * time.Hour)
	w.waitRequest(t, req.GetRequestId(), sandrunv1.RequestState_REQUEST_STATE_EXPIRED)
	eventually(t, "release despite the failed message", func() bool { return w.devin.Releases(sid) == 1 })
	eventually(t, "the claim is released", func() bool {
		cl, err := w.l.Agents.Claim(t.Context(), req.GetRequestId())
		return err == nil && cl.State == agent.ClaimReleased
	})
	return req
}

// TestDevinOperatorMessageRetryEndsAtReleaseGrace: a message call that keeps
// failing with 503 cannot hold the claim forever. Once the release grace has
// passed since the request ended, the release goes on without the message.
func TestDevinOperatorMessageRetryEndsAtReleaseGrace(t *testing.T) {
	t.Parallel()
	const sid = "ses-message-bound"
	w := newDevinWorld(t, sandrunv1.GuestOs_GUEST_OS_LINUX)
	req := expireWaitingDevinSession(t, w, sid, http.StatusServiceUnavailable)
	ctx := t.Context()
	w.l.Agents.Poll(ctx)
	w.assertClaim(t, req.GetRequestId(), agent.ClaimHeld)
	if n := w.devin.ReleaseAttempts(sid); n != 0 {
		t.Fatalf("release attempts = %d before the grace, want 0", n)
	}
	// The fixture configures a one-minute grace, below the two-minute default.
	// Observe just before and exactly at the configured cutoff, so that a
	// fallback to the default grace fails the test.
	w.env.Clock.Advance(time.Minute - time.Second)
	w.l.Agents.Poll(ctx)
	w.assertClaim(t, req.GetRequestId(), agent.ClaimHeld)
	if n := w.devin.ReleaseAttempts(sid); n != 0 {
		t.Fatalf("release attempts = %d before the grace, want 0", n)
	}
	w.env.Clock.Advance(time.Second)
	w.l.Agents.Poll(ctx)
	w.assertClaim(t, req.GetRequestId(), agent.ClaimReleased)
	if r := w.devin.Releases(sid); r != 1 {
		t.Fatalf("releases = %d, want 1", r)
	}
	if m := w.devin.Messages(sid); len(m) != 0 {
		t.Fatalf("messages = %q, want none", m)
	}
}

// TestDevinUncertainOperatorMessageSurvivesReleaseRetry: the operator message
// reaches Devin and its reply is lost, so SandRun cannot tell whether Devin
// delivered it. A release that then fails with 503 keeps the claim held, and
// the retries send no second message. The confirmed-message time stays empty,
// and the next release attempt completes.
func TestDevinUncertainOperatorMessageSurvivesReleaseRetry(t *testing.T) {
	t.Parallel()
	const sid = "ses-message-uncertain"
	w := newDevinWorld(t, sandrunv1.GuestOs_GUEST_OS_LINUX)
	w.full()
	w.devin.AddSession(sid, true)
	req := w.requestBySource(t, sid)
	w.devin.DropMessageReplies(true)
	w.devin.FailReleases(true)
	w.env.Clock.Advance(2 * time.Hour)
	w.waitRequest(t, req.GetRequestId(), sandrunv1.RequestState_REQUEST_STATE_EXPIRED)
	eventually(t, "the first release attempt", func() bool { return w.devin.ReleaseAttempts(sid) >= 1 })
	// Stop background polling so that each Poll below is one retry round.
	w.env.Stop()
	ctx := t.Context()
	attempts := w.devin.ReleaseAttempts(sid)
	for round := 1; round <= 3; round++ {
		w.l.Agents.Poll(ctx)
		attempts++
		if got := w.devin.ReleaseAttempts(sid); got != attempts {
			t.Fatalf("release attempts after retry round %d = %d, want %d (one failed attempt per round)", round, got, attempts)
		}
	}
	w.assertClaim(t, req.GetRequestId(), agent.ClaimHeld)
	if n := w.devin.MessageAttempts(sid); n != 1 {
		t.Fatalf("operator message attempts during the release failures = %d, want 1", n)
	}
	cl, err := w.l.Agents.Claim(ctx, req.GetRequestId())
	if err != nil || cl.OperatorMessageTime != nil || cl.OperatorMessageUncertainTime == nil {
		t.Fatalf("claim %+v %v: want an uncertain attempt and no confirmed message time", cl, err)
	}

	w.devin.FailReleases(false)
	w.l.Agents.Poll(ctx)
	w.assertClaim(t, req.GetRequestId(), agent.ClaimReleased)
	if n := w.devin.MessageAttempts(sid); n != 1 {
		t.Fatalf("operator message attempts after the release = %d, want 1", n)
	}
	if releases := w.devin.Releases(sid); releases != 1 {
		t.Fatalf("releases = %d, want 1", releases)
	}
	if got, want := w.devin.ReleaseAttempts(sid), attempts+1; got != want {
		t.Fatalf("release attempts = %d, want %d", got, want)
	}
	if m := w.devin.Messages(sid); len(m) != 1 {
		t.Fatalf("operator messages after the release = %q, want one", m)
	}
}

// TestDevinCanceledOperatorMessage: the caller context ends during the
// operator message. When Devin may have received it, SandRun stores the
// uncertain attempt although the context has ended, so the later release
// sends no second message. When the call never got a connection, it stores
// nothing and the later release sends the message.
func TestDevinCanceledOperatorMessage(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name      string
		delivered bool
	}{
		{name: "after delivery", delivered: true},
		{name: "before the call could reach Devin"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			const sid = "ses-message-canceled"
			transport := &stalledMessageTransport{}
			fake := devinfake.New(t, devinAPIToken, "sandrun-outpost")
			w := createDevinWorldWithOptions(t, sandrunv1.GuestOs_GUEST_OS_LINUX, fake, layers.Options{Devin: devin.Options{
				BaseURL: fake.Server.URL, ReleaseGrace: time.Minute, HTTP: &http.Client{Transport: transport}}})
			eventually(t, "the Devin watch", func() bool { return fake.Streams() == 1 })
			// The transient failure keeps the claim held without a message.
			req := expireWaitingDevinSession(t, w, sid, http.StatusServiceUnavailable)
			fake.FailMessages(0)
			baseline := fake.MessageAttempts(sid)

			var entered <-chan struct{}
			if tc.delivered {
				entered = fake.HoldMessageReply()
			} else {
				entered = transport.stallNextMessage()
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			go w.l.Agents.Poll(ctx)
			await(t, "the operator message call", entered)
			cancel()

			// A canceled Poll does not wait for its release round, and the next
			// Poll can join that round, so poll until a later round releases.
			eventually(t, "a later poll releases the claim", func() bool {
				w.l.Agents.Poll(t.Context())
				cl, err := w.l.Agents.Claim(t.Context(), req.GetRequestId())
				return err == nil && cl.State == agent.ClaimReleased
			})
			if m := fake.Messages(sid); len(m) != 1 {
				t.Fatalf("operator messages after the release = %q, want one", m)
			}
			// The stalled call never reaches the fake, so both cases count one.
			if got := fake.MessageAttempts(sid); got != baseline+1 {
				t.Fatalf("operator message attempts = %d, want %d", got, baseline+1)
			}
			cl, err := w.l.Agents.Claim(t.Context(), req.GetRequestId())
			if err != nil || (cl.OperatorMessageUncertainTime != nil) != tc.delivered || (cl.OperatorMessageTime != nil) == tc.delivered {
				t.Fatalf("claim %+v %v: want an uncertain attempt = %v and a confirmed message = %v", cl, err, tc.delivered, !tc.delivered)
			}
		})
	}
}

// stalledMessageTransport can hold one operator-message call before it gets a
// connection, until the caller gives up.
type stalledMessageTransport struct {
	mu      sync.Mutex
	stalled chan struct{}
}

func (s *stalledMessageTransport) stallNextMessage() <-chan struct{} {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stalled = make(chan struct{})
	return s.stalled
}

func (s *stalledMessageTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if strings.HasSuffix(r.URL.Path, "/operator-message") {
		s.mu.Lock()
		stalled := s.stalled
		s.stalled = nil
		s.mu.Unlock()
		if stalled != nil {
			close(stalled)
			<-r.Context().Done()
			return nil, r.Context().Err()
		}
	}
	return http.DefaultTransport.RoundTrip(r)
}

// TestDevinTransientMessageFailureLeavesNoUncertainMark: a 503 answer to the
// message delivered nothing, so it stores no uncertain attempt and the next
// poll retries the message.
func TestDevinTransientMessageFailureLeavesNoUncertainMark(t *testing.T) {
	t.Parallel()
	const sid = "ses-message-transient-mark"
	w := newDevinWorld(t, sandrunv1.GuestOs_GUEST_OS_LINUX)
	req := expireWaitingDevinSession(t, w, sid, http.StatusServiceUnavailable)
	ctx := t.Context()
	w.l.Agents.Poll(ctx)
	cl, err := w.l.Agents.Claim(ctx, req.GetRequestId())
	if err != nil || cl.OperatorMessageTime != nil || cl.OperatorMessageUncertainTime != nil {
		t.Fatalf("claim %+v %v: want no stored message attempt after a definitive 503", cl, err)
	}
	if n := w.devin.MessageAttempts(sid); n < 2 {
		t.Fatalf("operator message attempts = %d, want the retry of the transient failure", n)
	}
}

// TestDevinOperatorMessageCutover covers the rollout of the claim column
// operator_message_time (migration 00024). Older SandRun replicas post the
// operator message without storing a confirmation, so the rollout drains them
// before the stored time can deduplicate a retry.
func TestDevinOperatorMessageCutover(t *testing.T) {
	t.Parallel()
	// A claim that predates the migration has a NULL time and no message yet.
	// After the older instances have drained, the current replica posts the
	// message once, a retryable release failure keeps the claim held, and
	// every retry skips the stored message until the release succeeds.
	t.Run("drained cutover shows one message", func(t *testing.T) {
		t.Parallel()
		const sid = "ses-message-cutover"
		w := newDevinWorld(t, sandrunv1.GuestOs_GUEST_OS_LINUX)
		// A 503 from the message call delivers nothing and stores nothing, which
		// is the state of a claim row at the cutover.
		req := expireWaitingDevinSession(t, w, sid, http.StatusServiceUnavailable)
		ctx := t.Context()
		cl, err := w.l.Agents.Claim(ctx, req.GetRequestId())
		if err != nil || cl.OperatorMessageTime != nil {
			t.Fatalf("claim %+v %v: want a held claim without a stored message time", cl, err)
		}
		w.devin.FailMessages(0)
		w.devin.FailReleases(true)
		for round := 1; round <= 3; round++ {
			w.l.Agents.Poll(ctx)
			w.assertClaim(t, req.GetRequestId(), agent.ClaimHeld)
			if m := w.devin.Messages(sid); len(m) != 1 || !strings.Contains(m[0], "maximum queue wait") {
				t.Fatalf("operator messages after retry round %d = %q, want one", round, m)
			}
		}
		w.devin.FailReleases(false)
		w.l.Agents.Poll(ctx)
		w.assertClaim(t, req.GetRequestId(), agent.ClaimReleased)
		if r := w.devin.Releases(sid); r != 1 {
			t.Fatalf("releases = %d, want 1", r)
		}
		if m := w.devin.Messages(sid); len(m) != 1 {
			t.Fatalf("operator messages after the release = %q, want one", m)
		}
	})
	// An older replica that is still running posts the message and leaves the
	// time NULL, as the stub below emulates by clearing the stored time. The
	// current replica then cannot see the message. This pins the reason for the
	// drain requirement of the rollout: it is not a supported cutover.
	t.Run("undrained older writer is the unsupported case", func(t *testing.T) {
		t.Parallel()
		const sid = "ses-message-cutover-old"
		w := newDevinWorld(t, sandrunv1.GuestOs_GUEST_OS_LINUX)
		w.full()
		w.devin.AddSession(sid, true)
		req := w.requestBySource(t, sid)
		w.devin.FailReleases(true)
		w.env.Clock.Advance(2 * time.Hour)
		w.waitRequest(t, req.GetRequestId(), sandrunv1.RequestState_REQUEST_STATE_EXPIRED)
		eventually(t, "the first release attempt", func() bool { return w.devin.ReleaseAttempts(sid) >= 1 })
		w.env.Stop()
		ctx := t.Context()
		if m := w.devin.Messages(sid); len(m) != 1 {
			t.Fatalf("operator messages after the first release attempt = %q, want one", m)
		}
		// The older release path posts the message and stores nothing.
		if _, err := w.env.DB.Pool.Exec(ctx, "UPDATE agent_claims SET operator_message_time = NULL WHERE request_id = $1", req.GetRequestId()); err != nil {
			t.Fatalf("emulate the older writer: %v", err)
		}
		w.l.Agents.Poll(ctx)
		w.assertClaim(t, req.GetRequestId(), agent.ClaimHeld)
		if m := w.devin.Messages(sid); len(m) != 2 {
			t.Fatalf("operator messages with an undrained older writer = %q, want the duplicate that the drain requirement prevents", m)
		}
	})
}

// TestDevinRecoversPendingStartAfterLeaseHandoff: the driver that sends the
// Devin worker start loses its lease after OwnSand reports Started and before
// the start outcome commits. The successor must attach to the reserved exec in
// the original sandbox and must not write the credential or start a second
// worker.
func TestDevinRecoversPendingStartAfterLeaseHandoff(t *testing.T) {
	t.Parallel()
	w := newDevinWorld(t, sandrunv1.GuestOs_GUEST_OS_LINUX)
	type execRef struct{ sandboxID, execID string }
	starts := make(chan execRef, 8)
	attaches := make(chan execRef, 8)
	exit := make(chan struct{})
	var attempts atomic.Int32
	w.fake.SetExec(func(ctx context.Context, sandboxID string, p ownsand.ExecParams) (*ownsand.ExecResult, error) {
		code := int64(0)
		if !strings.Contains(p.Command[len(p.Command)-1], agent.LogFile) {
			return &ownsand.ExecResult{Kind: ownsand.ExecResultExited, ExitCode: &code}, nil
		}
		select {
		case starts <- execRef{sandboxID, p.ExecID}:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		now := time.Now()
		return nil, p.OnEvent(ownsand.ExecEvent{Kind: ownsand.ExecEventStarted, ExecID: p.ExecID, StartTime: &now})
	}, func(ctx context.Context, sandboxID, execID string, p ownsand.AttachParams) (*ownsand.ExecResult, error) {
		select {
		case attaches <- execRef{sandboxID, execID}:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		if attempts.Add(1) == 1 {
			return nil, connect.NewWireError(connect.CodeUnavailable, errors.New("injected attachment failure"))
		}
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
	})
	// Keep the start outcome from committing until the old driver stops.
	pool := w.env.DB.Pool
	if _, err := pool.Exec(t.Context(), `
		CREATE FUNCTION fail_devin_start() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN
			RAISE EXCEPTION 'injected Devin start commit failure' USING ERRCODE = '40001';
		END;
		$$;
		CREATE CONSTRAINT TRIGGER fail_devin_start
			AFTER UPDATE ON runners DEFERRABLE INITIALLY DEFERRED
			FOR EACH ROW WHEN (OLD.program_exec_id IS NULL AND NEW.program_exec_id IS NOT NULL)
			EXECUTE FUNCTION fail_devin_start();`); err != nil {
		t.Fatal(err)
	}
	w.devin.AddSession("ses-handoff", true)
	req := w.requestBySource(t, "ses-handoff")
	var start execRef
	select {
	case start = <-starts:
	case <-time.After(5 * time.Second):
		t.Fatal("the Devin worker start did not reach OwnSand")
	}
	eventually(t, "the failed start commit", func() bool {
		return strings.Contains(w.env.Logs.String(), "injected Devin start commit failure")
	})
	w.env.StopBackground()
	runnerID := w.request(t, req.GetRequestId()).GetRunnerId()
	runner := w.runner(t, runnerID)
	if runner.GetState() != sandrunv1.RunnerState_RUNNER_STATE_PREPARING || runner.GetOwnsandSandboxId() != start.sandboxID {
		t.Fatalf("runner after failed start commit = %v", runner)
	}
	execIDs := func() (pending, saved string) {
		t.Helper()
		if err := pool.QueryRow(t.Context(), `
			SELECT COALESCE(pending_program_exec_id::text, ''), COALESCE(program_exec_id::text, '')
			FROM runners WHERE runner_id = $1`, runnerID).Scan(&pending, &saved); err != nil {
			t.Fatal(err)
		}
		return pending, saved
	}
	if pending, saved := execIDs(); pending != start.execID || saved != "" {
		t.Fatalf("pending and saved exec IDs = %q and %q, want %q pending only", pending, saved, start.execID)
	}
	writes := w.fake.Calls("WriteFile")
	if _, err := pool.Exec(t.Context(), "DROP TRIGGER fail_devin_start ON runners; DROP FUNCTION fail_devin_start();"); err != nil {
		t.Fatal(err)
	}
	w.env.NewReplica(t, testenv.WithLayerOptions(layers.Options{
		OwnSand: w.fake, AgentTiming: fastAgentTiming(),
		Devin: devin.Options{BaseURL: w.devin.Server.URL, ReleaseGrace: time.Minute},
	}, &layers.Layers{}))

	// The first attach fails; the second one confirms the original start.
	for range 2 {
		select {
		case got := <-attaches:
			if got != start {
				t.Fatalf("AttachExec = %v, want the original %v", got, start)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("the successor did not attach to the original exec")
		}
	}
	w.waitRunner(t, runnerID, sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK)
	if pending, saved := execIDs(); pending != "" || saved != start.execID {
		t.Fatalf("pending and saved exec IDs = %q and %q, want %q saved only", pending, saved, start.execID)
	}
	if got := w.fake.Calls("WriteFile"); got != writes {
		t.Fatalf("credential writes = %d, want %d", got, writes)
	}
	close(exit)
	ended := w.waitRequest(t, req.GetRequestId(), sandrunv1.RequestState_REQUEST_STATE_ENDED)
	if ended.GetEndReason() != sandrunv1.RequestEndReason_REQUEST_END_REASON_COMPLETED {
		t.Fatalf("recovered request outcome = %v", ended)
	}
	select {
	case duplicate := <-starts:
		t.Fatalf("second worker start = %v", duplicate)
	default:
	}
}

// TestDevinWatchSkipsListEntriesWithoutSessionID checks that a listed entry
// without a session ID creates no admission record and no claim request, and
// that valid entries on the same and later pages are still admitted.
func TestDevinWatchSkipsListEntriesWithoutSessionID(t *testing.T) {
	t.Parallel()
	fake := devinfake.New(t, devinAPIToken, "sandrun-outpost")
	fake.AddSession("", false)
	fake.AddSession("ses-1", false)
	fake.AddSession("ses-2", false)
	fake.SetQueuePages(t, map[string]devinfake.QueuePage{
		"":       {SessionIDs: []string{"", "ses-1"}, Cursor: "page-1", HasNextPage: true},
		"page-1": {SessionIDs: []string{"ses-2", ""}, Cursor: "page-2"},
	})
	w := createDevinWorld(t, sandrunv1.GuestOs_GUEST_OS_LINUX, fake)
	eventually(t, "the Devin watch after the listed pages", func() bool { return fake.Streams() == 1 })
	w.requestBySource(t, "ses-1")
	w.requestBySource(t, "ses-2")

	// Observe the pre-call marker now: a later recovery pass could delete a
	// marker that a regression reserved for an entry without a session ID.
	if markers := countDevinPendingMarkersWithoutSession(t, w); markers != 0 {
		t.Fatalf("%d pending markers without a vendor request ID, want none", markers)
	}
	if got := fake.ClaimAttempts(); !slices.Equal(got, []string{"ses-1", "ses-2"}) {
		t.Fatalf("claim attempts = %q, want only the valid sessions", got)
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

// await fails the test when done does not close in time.
func await(t *testing.T, what string, done <-chan struct{}) {
	t.Helper()
	select {
	case <-done:
	case <-time.After(30 * time.Second):
		t.Fatalf("timed out waiting for %s", what)
	}
}
