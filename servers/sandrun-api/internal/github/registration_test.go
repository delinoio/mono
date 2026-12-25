// SPDX-License-Identifier: FSL-1.1-ALv2

package github_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/delinoio/mono/go/ownsand"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/api"
	"github.com/delinoio/mono/servers/sandrun-api/internal/app"
	appdb "github.com/delinoio/mono/servers/sandrun-api/internal/db"
	"github.com/delinoio/mono/servers/sandrun-api/internal/github"
	"github.com/delinoio/mono/servers/sandrun-api/internal/githubapi/githubfake"
	"github.com/delinoio/mono/servers/sandrun-api/internal/jobs"
	"github.com/delinoio/mono/servers/sandrun-api/internal/ownsandclient/ownsandfake"
	"github.com/delinoio/mono/servers/sandrun-api/internal/testenv"
)

func TestJITRegistrationRollback(t *testing.T) {
	t.Parallel()
	const writeError = "injected runner registration write failure"
	for _, tc := range []struct {
		name            string
		deleteStatus    int
		onCommit        bool
		commitUncertain bool
	}{
		{name: "deleted", deleteStatus: http.StatusNoContent},
		{name: "already absent", deleteStatus: http.StatusNotFound},
		{name: "delete failed", deleteStatus: http.StatusInternalServerError},
		{name: "commit rejected", deleteStatus: http.StatusNoContent, onCommit: true},
		{name: "commit uncertain", onCommit: true, commitUncertain: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// The gated JIT request keeps one application connection while the test
			// needs another.
			w := newGHWorld(t, worldOpts{}, testenv.WithPoolCapacityAtLeast(t, 2))
			w.link(t, 501, "acme")
			w.createProfile(t, ghProfile("linux", 0))

			jitEntered := make(chan struct{})
			release := make(chan struct{})
			releaseJIT := sync.OnceFunc(func() { close(release) })
			defer releaseJIT()
			w.gh.Update(func() {
				w.gh.JITGate = func() {
					close(jitEntered)
					<-release
				}
			})
			w.send(t, "workflow_job", job("queued", 501, 1, sandRunLinux, ""))
			select {
			case <-jitEntered:
			case <-time.After(10 * time.Second):
				t.Fatal("timed out waiting for the JIT request")
			}
			starting := w.runnersIn(t, sandrunv1.RunnerState_RUNNER_STATE_PREPARING)
			if len(starting) != 1 {
				t.Fatalf("got %d preparing runners, want 1", len(starting))
			}
			runnerID := starting[0].GetRunnerId()
			runnerName := "sandrun-" + runnerID
			// The queued job can trigger another start after the failure.
			// Hold it in the queue so observations cover only this sandbox.
			w.os.Update(w.osOrg, func(o *ownsandfake.Org) {
				o.CreateError = connect.NewWireError(connect.CodeUnavailable, errors.New("fixture has no spare capacity"))
			})

			trigger := "CREATE TRIGGER fail_registration BEFORE UPDATE OF github_runner_id ON github_runners"
			sqlState := "P0001"
			if tc.onCommit {
				trigger = "CREATE CONSTRAINT TRIGGER fail_registration AFTER UPDATE ON github_runners DEFERRABLE INITIALLY DEFERRED"
			}
			if tc.commitUncertain {
				sqlState = "40003" // statement_completion_unknown
			}
			if _, err := w.env.DB.Pool.Exec(t.Context(), fmt.Sprintf(`
				CREATE FUNCTION fail_registration() RETURNS trigger LANGUAGE plpgsql AS $$
				BEGIN
					RAISE EXCEPTION '%s' USING ERRCODE = '%s';
				END;
				$$;
				%s FOR EACH ROW WHEN (NEW.runner_id = '%s' AND NEW.github_runner_id IS NOT NULL)
				EXECUTE FUNCTION fail_registration();`, writeError, sqlState, trigger, runnerID)); err != nil {
				t.Fatal(err)
			}

			type deletion struct {
				id           int64
				registration githubfake.Runner
				sandboxCalls int
			}
			deletions := make(chan deletion, 1)
			w.gh.Update(func() {
				if tc.deleteStatus == http.StatusInternalServerError {
					w.gh.FailDelete = tc.deleteStatus
				}
				w.gh.DeleteGate = func(id int64) {
					reg, _ := w.gh.RunnerByName(runnerName)
					select {
					case deletions <- deletion{id, reg, w.os.Calls("DeleteSandbox")}:
					default:
					}
					if tc.deleteStatus == http.StatusNotFound {
						w.gh.ForgetRunner(reg.ID)
					}
				}
				w.gh.JITGate = nil
			})
			releaseJIT()
			eventually(t, "the sandbox deleted", func() bool { return w.os.Active(w.osOrg) == 0 })

			if r := w.runner(t, runnerID); r.GetState() != sandrunv1.RunnerState_RUNNER_STATE_FAILED ||
				r.GetEndReason() != sandrunv1.RunnerEndReason_RUNNER_END_REASON_START_FAILED {
				t.Fatalf("runner = %v, want FAILED with START_FAILED", r)
			}
			var storedID *int64
			if err := w.env.DB.Pool.QueryRow(t.Context(), "SELECT github_runner_id FROM github_runners WHERE runner_id = $1", runnerID).Scan(&storedID); err != nil {
				t.Fatal(err)
			}
			if storedID != nil {
				t.Error("the failed write left a registration ID in the database")
			}
			if w.os.Calls("WriteFile") != 0 || len(w.progs.all()) != 1 {
				t.Error("the guest received a file write or an exec after the installation check")
			}
			logs := w.env.Logs.String()
			var failedStart, failedDelete bool
			for line := range strings.SplitSeq(logs, "\n") {
				failedStart = failedStart || strings.Contains(line, `"msg":"runner_start_failed"`) && strings.Contains(line, writeError)
				failedDelete = failedDelete || strings.Contains(line, `"msg":"github_runner_removal_failed"`) && strings.Contains(line, "github delete_runner: HTTP 500")
			}
			if !failedStart || failedDelete != (tc.deleteStatus == http.StatusInternalServerError) {
				t.Errorf("start failure logged with the write error = %v, deletion failure logged with HTTP 500 = %v", failedStart, failedDelete)
			}

			reg, registered := w.gh.RunnerByName(runnerName)
			if tc.commitUncertain {
				if !registered || w.gh.Calls("delete_runner") != 0 {
					t.Fatal("an uncertain commit attempted to delete the GitHub registration")
				}
			} else {
				select {
				case d := <-deletions:
					if d.registration.ID == 0 || d.id != d.registration.ID || d.sandboxCalls != 0 || w.gh.Calls("delete_runner") != 1 {
						t.Errorf("GitHub DELETE targeted ID %d with registered ID %d after %d sandbox delete calls", d.id, d.registration.ID, d.sandboxCalls)
					}
					reg = d.registration
				default:
					t.Fatal("no GitHub DELETE for the rolled-back registration")
				}
				if registered != (tc.deleteStatus == http.StatusInternalServerError) {
					t.Errorf("registration still present = %v after HTTP %d", registered, tc.deleteStatus)
				}
				if tc.deleteStatus == http.StatusNotFound && !strings.Contains(w.ghLogs.String(), `"op":"delete_runner","status":404`) {
					t.Error("GitHub did not return 404 for the absent registration")
				}
			}
			if reg.JIT == "" || strings.Contains(logs, reg.JIT) || strings.Contains(w.ghLogs.String(), reg.JIT) {
				t.Error("the fixture did not generate a JIT configuration or it appeared in the logs")
			}
			if !tc.onCommit {
				// The first JIT attempt wrote no ID. A confirmed removal (an
				// accepted or already absent registration) commits the removal
				// marker with the reservation, so the label is free for another
				// profile. A failed DELETE keeps the reservation.
				released := tc.deleteStatus != http.StatusInternalServerError
				var marker bool
				var id *int64
				if err := w.env.DB.Pool.QueryRow(t.Context(), "SELECT registration_removed, github_runner_id FROM github_runners WHERE runner_id = $1", runnerID).Scan(&marker, &id); err != nil {
					t.Fatal(err)
				}
				if marker != released || id != nil {
					t.Fatalf("reservation: removal marker = %v, runner ID = %v, want marker %v and no ID", marker, id, released)
				}
				renameGitHubProfile(t, w, w.runner(t, runnerID).GetRunnerProfileId())
				_, err := claimLinuxLabel(t, w, "")
				if released && err != nil {
					t.Fatalf("claim of the label after a confirmed removal: %v", err)
				}
				if !released {
					wantCode(t, "claim of the label after a failed DELETE", err, connect.CodeUnavailable)
					if err := w.env.DB.Pool.QueryRow(t.Context(), "SELECT registration_removed FROM github_runners WHERE runner_id = $1", runnerID).Scan(&marker); err != nil || marker {
						t.Fatalf("the failed claim marked the reservation removed (%v, error %v)", marker, err)
					}
				}
			}
			if tc.commitUncertain {
				profileID := w.runner(t, runnerID).GetRunnerProfileId()
				renameGitHubProfile(t, w, profileID)
				if _, err := claimLinuxLabel(t, w, ""); err != nil {
					t.Fatal(err)
				}
				if _, exists := w.gh.RunnerByName(runnerName); exists || w.gh.Calls("list_runners") != 1 {
					t.Fatal("reuse did not recover and remove the registration with no stored ID")
				}
			}
		})
	}
}

func TestGitHubRunnerStartSandboxEnded(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		warm int32
	}{
		{name: "on demand"},
		{name: "warm", warm: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newGHWorld(t, worldOpts{})
			w.link(t, 501, "acme")
			start := github.StartCommand(sandrunv1.GuestOs_GUEST_OS_LINUX)
			var firstStart atomic.Bool
			w.os.SetExec(func(ctx context.Context, sandboxID string, p ownsand.ExecParams) (*ownsand.ExecResult, error) {
				if slices.Equal(p.Command, start) && firstStart.CompareAndSwap(false, true) {
					reason := ownsandv1.SandboxEndReason_SANDBOX_END_REASON_IDLE_TTL_EXPIRED
					w.os.EndSandbox(w.osOrg, sandboxID, reason, ownsandv1.SandboxState_SANDBOX_STATE_DELETED)
					return &ownsand.ExecResult{ExecID: p.ExecID, Kind: ownsand.ExecResultSandboxEnded, EndReason: reason}, nil
				}
				return w.progs.exec(ctx, sandboxID, p)
			}, w.progs.attach)
			w.gh.Update(func() { w.gh.FailDelete = http.StatusServiceUnavailable })
			profileID := w.createProfile(t, ghProfile("linux", tc.warm))
			if tc.warm == 0 {
				w.send(t, "workflow_job", job("queued", 501, 1, sandRunLinux, ""))
			}

			eventually(t, "repeated GitHub runner removal HTTP 503 responses", func() bool {
				return strings.Count(w.ghLogs.String(), `"op":"delete_runner","status":503`) >= 2
			})
			runners := w.runnersIn(t, sandrunv1.RunnerState_RUNNER_STATE_FAILED)
			if len(runners) != 1 || runners[0].GetEndReason() != sandrunv1.RunnerEndReason_RUNNER_END_REASON_START_FAILED {
				t.Fatalf("failed runners = %v, want one with START_FAILED", runners)
			}
			runnerID := runners[0].GetRunnerId()
			runnerName := "sandrun-" + runnerID
			runnerLog := `"runner_id":"` + runnerID + `"`
			var loggedFailure bool
			for line := range strings.SplitSeq(w.env.Logs.String(), "\n") {
				if !strings.Contains(line, runnerLog) {
					continue
				}
				if strings.Contains(line, `"state":"WAITING_FOR_WORK"`) {
					t.Fatal("the failed runner entered WAITING_FOR_WORK")
				}
				loggedFailure = loggedFailure || strings.Contains(line, `"msg":"runner_start_failed"`) &&
					strings.Contains(line, "SANDBOX_END_REASON_IDLE_TTL_EXPIRED")
			}
			if !loggedFailure {
				t.Fatal("missing runner_start_failed log with the OwnSand end reason")
			}

			readCleanup := func() (pending, removed bool) {
				t.Helper()
				var execID *string
				if err := w.env.DB.Pool.QueryRow(t.Context(), `SELECT r.sandbox_cleanup, g.registration_removed, r.program_exec_id
					FROM runners r JOIN github_runners g USING (runner_id) WHERE r.runner_id = $1`, runnerID).Scan(&pending, &removed, &execID); err != nil {
					t.Fatal(err)
				}
				if execID != nil {
					t.Fatalf("failed runner exec ID = %q, want SQL NULL", *execID)
				}
				return pending, removed
			}
			if pending, removed := readCleanup(); !pending || removed || w.os.Calls("DeleteSandbox") != 0 {
				t.Fatal("HTTP 503 did not preserve pending cleanup")
			}
			if _, ok := w.gh.RunnerByName(runnerName); !ok {
				t.Fatal("HTTP 503 did not preserve the GitHub registration")
			}
			w.gh.Update(func() { w.gh.FailDelete = 0 })
			eventually(t, "registration removed and pending cleanup cleared", func() bool {
				pending, removed := readCleanup()
				_, registered := w.gh.RunnerByName(runnerName)
				return !pending && removed && !registered
			})
			t.Log("SandRun recorded START_FAILED with a NULL exec ID. HTTP 503 preserved the cleanup mark and registration. The retry removed the registration and cleared the mark.")

			if tc.warm > 0 {
				var failures int
				var retryAfter *time.Time
				err := w.env.DB.Pool.QueryRow(t.Context(), "SELECT warm_failures, warm_retry_after FROM runner_profiles WHERE runner_profile_id = $1", profileID).Scan(&failures, &retryAfter)
				if err != nil || failures != 1 || retryAfter == nil || !retryAfter.After(w.env.Clock.Now()) {
					t.Fatalf("warm backoff: failures = %d, retry after = %v, err = %v", failures, retryAfter, err)
				}
				t.Log("The warm runner failure set a retry deadline and incremented the failure count.")
				return
			}

			eventually(t, "replacement runner waiting after Started", func() bool {
				runners := w.runnersIn(t, sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK)
				return len(runners) == 1 && runners[0].GetRunnerId() != runnerID
			})
			if req := w.requestOfJob(t, 1); req.GetState() != sandrunv1.RequestState_REQUEST_STATE_QUEUED {
				t.Fatalf("GitHub request state = %s, want QUEUED", req.GetState())
			}
			t.Log("The on-demand replacement reached WAITING_FOR_WORK after Started. The GitHub request stayed queued.")
		})
	}
}

func TestGitHubRunnerProgramSpawnFailure(t *testing.T) {
	t.Parallel()
	w := newGHWorld(t, worldOpts{})
	w.link(t, 501, "acme")
	command := github.StartCommand(sandrunv1.GuestOs_GUEST_OS_LINUX)
	var failedExec atomic.Pointer[string]
	w.os.SetExec(func(ctx context.Context, sandboxID string, p ownsand.ExecParams) (*ownsand.ExecResult, error) {
		if slices.Equal(p.Command, command) && failedExec.CompareAndSwap(nil, &p.ExecID) {
			now := time.Now()
			return nil, p.OnEvent(ownsand.ExecEvent{ExecID: p.ExecID, Kind: ownsand.ExecEventStarted, StartTime: &now})
		}
		return w.progs.exec(ctx, sandboxID, p)
	}, func(ctx context.Context, sandboxID, execID string, p ownsand.AttachParams) (*ownsand.ExecResult, error) {
		if id := failedExec.Load(); id != nil && *id == execID {
			return &ownsand.ExecResult{ExecID: execID, Kind: ownsand.ExecResultFailed,
				FailureReason: ownsandv1.ExecFailureReason_EXEC_FAILURE_REASON_PROGRAM_NOT_FOUND}, nil
		}
		return w.progs.attach(ctx, sandboxID, execID, p)
	})
	w.createProfile(t, ghProfile("linux", 0))
	w.send(t, "workflow_job", job("queued", 501, 1, sandRunLinux, ""))
	queued := w.requestOfJob(t, 1)

	eventually(t, "startup failure, cleanup, and replacement", func() bool {
		failed := w.runnersIn(t, sandrunv1.RunnerState_RUNNER_STATE_FAILED)
		if len(failed) != 1 || failed[0].GetEndReason() != sandrunv1.RunnerEndReason_RUNNER_END_REASON_START_FAILED {
			return false
		}
		_, registered := w.gh.RunnerByName("sandrun-" + failed[0].GetRunnerId())
		for _, sb := range w.os.Sandboxes(w.osOrg) {
			if sb.GetSandboxId() == failed[0].GetOwnsandSandboxId() && !ownsand.IsTerminal(sb.GetState()) {
				return false
			}
		}
		waiting := w.runnersIn(t, sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK)
		return !registered && len(waiting) == 1 && waiting[0].GetRunnerId() != failed[0].GetRunnerId()
	})
	current := w.requestOfJob(t, 1)
	if current.GetState() != sandrunv1.RequestState_REQUEST_STATE_QUEUED ||
		!current.GetQueuedAt().AsTime().Equal(queued.GetQueuedAt().AsTime()) {
		t.Fatalf("GitHub request after spawn failure = %v, want QUEUED at %v", current, queued.GetQueuedAt())
	}
}

func TestGitHubRunnerStartAlreadyExited(t *testing.T) {
	t.Parallel()
	w := newGHWorld(t, worldOpts{})
	w.link(t, 501, "acme")
	start := github.StartCommand(sandrunv1.GuestOs_GUEST_OS_LINUX)
	var firstStart atomic.Bool
	result := make(chan ownsand.ExecResult, 1)
	w.os.SetExec(func(ctx context.Context, sandboxID string, p ownsand.ExecParams) (*ownsand.ExecResult, error) {
		if slices.Equal(p.Command, start) && firstStart.CompareAndSwap(false, true) {
			code := int64(0)
			res := ownsand.ExecResult{ExecID: p.ExecID, Kind: ownsand.ExecResultExited, ExitCode: &code}
			result <- res
			return &res, nil
		}
		return w.progs.exec(ctx, sandboxID, p)
	}, func(ctx context.Context, sandboxID, execID string, p ownsand.AttachParams) (*ownsand.ExecResult, error) {
		select {
		case res := <-result:
			if res.ExecID != execID {
				t.Errorf("AttachExec ID = %q, want %q", execID, res.ExecID)
			}
			return &res, nil
		default:
			return w.progs.attach(ctx, sandboxID, execID, p)
		}
	})
	w.createProfile(t, ghProfile("linux", 0))
	w.send(t, "workflow_job", job("queued", 501, 1, sandRunLinux, ""))

	eventually(t, "already-exited runner deleted with WORK_DONE", func() bool {
		runners := w.runnersIn(t, sandrunv1.RunnerState_RUNNER_STATE_DELETED)
		if len(runners) != 1 {
			return false
		}
		r := runners[0]
		_, registered := w.gh.RunnerByName("sandrun-" + r.GetRunnerId())
		return r.GetEndReason() == sandrunv1.RunnerEndReason_RUNNER_END_REASON_WORK_DONE && !registered
	})
	t.Log("SandRun attached with the exited program's exec ID and removed the runner and GitHub registration.")
}

func TestRateLimitedRegistrationCleanup(t *testing.T) {
	t.Parallel()
	const waiting = sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK
	for _, tc := range []struct {
		name    string
		status  int
		headers http.Header
		message string
		retry   bool
		giveUp  bool
		// truncated announces a longer 403 body than the fake sends.
		truncated bool
	}{
		{name: "primary limit", status: http.StatusForbidden, headers: http.Header{"X-Ratelimit-Remaining": {"0"}}, retry: true},
		{name: "secondary limit header", status: http.StatusForbidden, headers: http.Header{"Retry-After": {"60"}}, retry: true},
		{name: "secondary limit body", status: http.StatusForbidden, headers: http.Header{"X-Ratelimit-Remaining": {"1"}},
			message: "You have exceeded a secondary rate limit. Please wait a few minutes before you try again.", retry: true},
		{name: "429", status: http.StatusTooManyRequests, retry: true},
		{name: "rejected token", status: http.StatusUnauthorized, retry: true},
		{name: "forbidden", status: http.StatusForbidden, headers: http.Header{"X-Ratelimit-Remaining": {"1"}, "Retry-After": {"invalid"}}},
		{name: "forbidden body", status: http.StatusForbidden, headers: http.Header{"X-Ratelimit-Remaining": {"1"}},
			message: "Resource not accessible by integration"},
		{name: "forbidden unreadable body", status: http.StatusForbidden, headers: http.Header{"X-Ratelimit-Remaining": {"1"}},
			truncated: true, retry: true},
		{name: "forbidden oversized body", status: http.StatusForbidden, headers: http.Header{"X-Ratelimit-Remaining": {"1"}},
			message: "You have exceeded a secondary rate limit." + strings.Repeat(" ", 16<<10), retry: true},
		{name: "not found", status: http.StatusNotFound},
		{name: "busy", status: http.StatusUnprocessableEntity},
		{name: "give up", status: http.StatusForbidden, headers: http.Header{"X-Ratelimit-Remaining": {"0"}}, retry: true, giveUp: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newGHWorld(t, worldOpts{})
			w.link(t, 501, "acme")
			w.createProfile(t, ghProfile("linux", 1))
			eventually(t, "one waiting runner", func() bool { return len(w.runnersIn(t, waiting)) == 1 })
			r := w.runnersIn(t, waiting)[0]
			runnerID, sandboxID := r.GetRunnerId(), r.GetOwnsandSandboxId()
			runnerName := "sandrun-" + runnerID
			if tc.status == http.StatusNotFound {
				reg, ok := w.gh.RunnerByName(runnerName)
				if !ok {
					t.Fatal("waiting runner has no GitHub registration")
				}
				w.gh.ForgetRunner(reg.ID)
			}
			w.gh.Update(func() {
				w.gh.FailDelete = tc.status
				w.gh.DeleteErrorHeaders = tc.headers
				w.gh.DeleteErrorMessage = tc.message
				w.gh.DeleteTruncateBody = tc.truncated
			})
			// Prevent a warm replacement from obscuring sandbox counts.
			w.os.Update(w.osOrg, func(o *ownsandfake.Org) {
				o.CreateError = connect.NewWireError(connect.CodeUnavailable, errors.New("fixture has no spare capacity"))
			})
			_, err := w.env.User(w.org.Admin).Work.DeleteRunner(t.Context(), connect.NewRequest(&sandrunv1.DeleteRunnerRequest{
				OrganizationId: w.org.ID, RunnerId: runnerID,
			}))
			if err != nil {
				t.Fatal(err)
			}

			if tc.retry {
				eventually(t, "repeated GitHub DELETE", func() bool { return w.gh.Calls("delete_runner") >= 2 })
				got := w.runner(t, runnerID)
				_, registered := w.gh.RunnerByName(runnerName)
				if got.GetState() != sandrunv1.RunnerState_RUNNER_STATE_DELETING || got.GetOwnsandSandboxId() != sandboxID ||
					!registered || w.os.Active(w.osOrg) != 1 || w.os.Calls("DeleteSandbox") != 0 {
					t.Fatal("retryable GitHub error did not retain the original registration and sandbox in DELETING")
				}
				if tc.giveUp {
					w.env.Clock.Advance(2 * time.Minute)
				} else {
					w.gh.Update(func() { w.gh.FailDelete, w.gh.DeleteTruncateBody = 0, false })
				}
			}

			eventually(t, "original runner and sandbox deleted", func() bool {
				return w.runner(t, runnerID).GetState() == sandrunv1.RunnerState_RUNNER_STATE_DELETED && w.os.Active(w.osOrg) == 0
			})
			_, registered := w.gh.RunnerByName(runnerName)
			if want := tc.giveUp || !tc.retry && tc.status != http.StatusNotFound; registered != want {
				t.Fatalf("registration present = %v, want %v", registered, want)
			}
			if tc.giveUp && !strings.Contains(w.env.Logs.String(), "github_runner_removal_given_up") {
				t.Fatal("the cleanup did not log that the deadline elapsed")
			}
		})
	}
}

func TestJITRegistrationCleanupAfterStartFailure(t *testing.T) {
	t.Parallel()
	// The environment clock starts at the current time and the job time is
	// about 31 days later. This POSIX zone rule keeps daylight saving time from
	// 29 days ago to 21 days from now, so the clock falls back between the
	// boundary row and the job time on every test date.
	julian := func(days int) string {
		return fmt.Sprintf("J%d", min(time.Now().UTC().AddDate(0, 0, days).YearDay(), 365))
	}
	dstZone := "XST0XDT," + julian(-29) + "," + julian(21)
	for _, tc := range []struct {
		initialStatus  int
		recoveryStatus int
		timeZone       string
		crossesDST     bool
	}{
		{http.StatusForbidden, http.StatusNoContent, "UTC", false},
		{http.StatusServiceUnavailable, http.StatusNotFound, dstZone, true},
	} {
		t.Run(http.StatusText(tc.recoveryStatus), func(t *testing.T) {
			nextRetention := make(chan struct{})
			// The application pool, which the retention job uses, with the
			// session time zone of this case.
			var appPool *pgxpool.Pool
			// The gated JIT request keeps one application connection while the test
			// needs another.
			w := newGHWorld(t, worldOpts{}, func(o *app.Options) {
				o.DailyJobInterval = 50 * time.Millisecond
				o.Extensions = append(o.Extensions, func(r *app.Registry) error {
					// Pause after the registered jobs so cleanup can finish
					// before the test allows the next retention pass.
					r.AddDailyJob(jobs.Job{Name: "test_retention_barrier", Run: func(ctx context.Context, _ time.Time) (int64, error) {
						select {
						case <-nextRetention:
							return 0, nil
						case <-ctx.Done():
							return 0, ctx.Err()
						}
					}})
					return nil
				})
			}, testenv.WithPoolCapacityAtLeast(t, 2), func(o *app.Options) {
				cfg := o.DB.Pool.Config()
				cfg.ConnConfig.RuntimeParams["timezone"] = tc.timeZone
				pool, err := pgxpool.NewWithConfig(t.Context(), cfg)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(pool.Close)
				appPool, o.DB = pool, &appdb.DB{Pool: pool}
			})
			runNextRetention := func() {
				t.Helper()
				select {
				case nextRetention <- struct{}{}:
				case <-time.After(10 * time.Second):
					t.Fatal("timed out waiting for the daily jobs")
				}
			}
			w.link(t, 501, "acme")
			w.createProfile(t, ghProfile("linux", 0))

			jitEntered, release := make(chan struct{}), make(chan struct{})
			releaseJIT := sync.OnceFunc(func() { close(release) })
			defer releaseJIT()
			w.gh.Update(func() {
				w.gh.JITGate = func() {
					close(jitEntered)
					<-release
				}
			})
			w.send(t, "workflow_job", job("queued", 501, 1, sandRunLinux, ""))
			select {
			case <-jitEntered:
			case <-time.After(10 * time.Second):
				t.Fatal("timed out waiting for JIT generation")
			}
			starting := w.runnersIn(t, sandrunv1.RunnerState_RUNNER_STATE_PREPARING)
			if len(starting) != 1 {
				t.Fatalf("preparing runners = %d, want 1", len(starting))
			}
			runnerID := starting[0].GetRunnerId()
			runnerName := "sandrun-" + runnerID
			deleteError := connect.NewWireError(connect.CodeUnavailable, errors.New("injected sandbox deletion failure"))
			w.os.Update(w.osOrg, func(o *ownsandfake.Org) {
				o.CreateError = connect.NewWireError(connect.CodeUnavailable, errors.New("fixture has no spare capacity"))
				o.FileError = errors.New("injected JIT file write failure")
				o.DeleteError = deleteError
			})
			var mu sync.Mutex
			var deletedIDs []int64
			w.gh.Update(func() {
				w.gh.JITGate = nil
				w.gh.FailDelete = tc.initialStatus
				w.gh.DeleteErrorHeaders = http.Header{"X-Ratelimit-Remaining": {"0"}}
				w.gh.DeleteGate = func(id int64) {
					mu.Lock()
					defer mu.Unlock()
					deletedIDs = append(deletedIDs, id)
				}
			})
			firstSandboxDelete := make(chan bool, 1)
			w.os.SetDeleteHook(func(context.Context) error {
				_, registered := w.gh.RunnerByName(runnerName)
				select {
				case firstSandboxDelete <- registered:
				default:
				}
				return nil
			})
			releaseJIT()

			eventually(t, "two failed GitHub deletion attempts", func() bool {
				return strings.Count(w.ghLogs.String(), fmt.Sprintf(`"op":"delete_runner","status":%d`, tc.initialStatus)) >= 2
			})
			readCleanup := func() (id int64, pending, removed bool) {
				t.Helper()
				if err := w.env.DB.Pool.QueryRow(t.Context(), `SELECT g.github_runner_id, r.sandbox_cleanup, g.registration_removed
					FROM runners r JOIN github_runners g USING (runner_id) WHERE r.runner_id = $1`, runnerID).Scan(&id, &pending, &removed); err != nil {
					t.Fatalf("read runner and its GitHub registration: %v", err)
				}
				return id, pending, removed
			}
			storedID, pending, removed := readCleanup()
			reg, registered := w.gh.RunnerByName(runnerName)
			if !registered || storedID != reg.ID || !pending || removed || w.os.Active(w.osOrg) != 1 || w.os.Calls("DeleteSandbox") != 0 {
				t.Fatal("retryable GitHub error failed to retain the registration, cleanup mark or sandbox")
			}

			// The give-up interval is for DELETING runners. Teardown of this
			// FAILED runner must retain the OwnSand link when GitHub still fails.
			w.env.Clock.Advance(2 * time.Minute)
			_, err := w.env.User(w.org.Admin).OwnSandLink.RemoveOwnSandLink(t.Context(), connect.NewRequest(&sandrunv1.RemoveOwnSandLinkRequest{
				OrganizationId: w.org.ID,
			}))
			if err == nil {
				t.Fatal("OwnSand link removal succeeded while GitHub was unavailable")
			}
			if _, pending, removed = readCleanup(); !pending || removed || w.os.Calls("DeleteSandbox") != 0 {
				t.Fatal("teardown lost the cleanup mark or began sandbox deletion")
			}
			t.Logf("GitHub returned HTTP %d on repeated deletion of the stored registration. SandRun kept the sandbox and cleanup mark. RemoveOwnSandLink returned %s.", tc.initialStatus, connect.CodeOf(err))

			endedAt := w.runner(t, runnerID).GetEndedAt()
			if endedAt == nil {
				t.Fatal("failed runner has no end time")
			}
			jobTime := endedAt.AsTime().Add(31 * 24 * time.Hour)
			w.env.Clock.Advance(jobTime.Sub(w.env.Clock.Now()))
			// The fixture uses the retention job's session time zone. Its hour
			// intervals give each row the same elapsed age in every zone.
			db := appPool
			ctx := t.Context()
			var crosses bool
			if err := db.QueryRow(ctx, "SELECT $1::timestamptz - interval '30 days' <> $1::timestamptz - interval '720 hours'", jobTime).Scan(&crosses); err != nil || crosses != tc.crossesDST {
				t.Fatalf("session %q: daylight-saving transition in the retention window = %v, want %v, err = %v", tc.timeZone, crosses, tc.crossesDST, err)
			}
			older, boundary, younger, active, expiredRequest := api.NewID(), api.NewID(), api.NewID(), api.NewID(), api.NewID()
			// The active control uses the existing fake sandbox so the reconciler
			// does not end it before the first retention pass.
			if tag, err := db.Exec(ctx, `
				INSERT INTO runners (runner_id, organization_id, runner_profile_id, kind, guest_os, state,
					idempotency_key, create_request, ownsand_sandbox_id, create_time, end_time, update_time)
				SELECT control.id, r.organization_id, r.runner_profile_id, r.kind, r.guest_os,
					CASE WHEN control.end_time IS NULL THEN $7::smallint ELSE r.state END,
					control.id, r.create_request, CASE WHEN control.end_time IS NULL THEN r.ownsand_sandbox_id END,
					r.create_time, control.end_time, r.update_time
				FROM runners r CROSS JOIN (VALUES
					($2::uuid, $6::timestamptz - interval '744 hours'),
					($3::uuid, $6::timestamptz - interval '720 hours'),
					($4::uuid, $6::timestamptz - interval '696 hours'),
					($5::uuid, NULL)
				) control(id, end_time)
				WHERE r.runner_id = $1`, runnerID, older, boundary, younger, active, jobTime,
				int16(sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK)); err != nil || tag.RowsAffected() != 4 {
				t.Fatalf("insert retention control runners: %v, %v", tag, err)
			}
			if tag, err := db.Exec(ctx, `
				INSERT INTO requests (request_id, organization_id, runner_profile_id, kind, source, source_key,
					state, priority, queue_time, queue_deadline, end_time, create_time, update_time)
				SELECT $2::uuid, organization_id, runner_profile_id, kind, source, $2::uuid::text,
					$3, priority, queue_time, queue_deadline, $4, create_time, update_time
				FROM requests WHERE organization_id = $1 LIMIT 1`, w.org.ID, expiredRequest,
				int16(sandrunv1.RequestState_REQUEST_STATE_FAILED), endedAt.AsTime()); err != nil || tag.RowsAffected() != 1 {
				t.Fatalf("insert expired request: %v, %v", tag, err)
			}
			rowsExist := func(query, id string) bool {
				t.Helper()
				var exists bool
				if err := db.QueryRow(ctx, query, id).Scan(&exists); err != nil {
					t.Fatal(err)
				}
				return exists
			}
			const runnerExists = "SELECT EXISTS (SELECT 1 FROM runners WHERE runner_id = $1)"
			runNextRetention()
			eventually(t, "unmarked 31-day-old runner deleted by retention", func() bool {
				return !rowsExist(runnerExists, older)
			})
			if id, pending, removed := readCleanup(); id != storedID || !pending || removed {
				t.Fatalf("after retention: GitHub ID = %d, cleanup pending = %v, registration removed = %v", id, pending, removed)
			}
			if !rowsExist(runnerExists, boundary) || !rowsExist(runnerExists, younger) ||
				!rowsExist("SELECT EXISTS (SELECT 1 FROM runners WHERE runner_id = $1 AND end_time IS NULL)", active) {
				t.Fatal("retention removed a runner at or below the cutoff or with no end time")
			}
			if rowsExist("SELECT EXISTS (SELECT 1 FROM requests WHERE request_id = $1)", expiredRequest) {
				t.Fatal("request retention kept an expired request")
			}
			t.Log("At 31 days, daily retention deleted the unmarked expired runner and request and kept the marked runner, registration, and all three runner controls.")

			if tc.recoveryStatus == http.StatusNotFound {
				w.gh.ForgetRunner(storedID)
			}
			w.gh.Update(func() { w.gh.FailDelete = 0 })
			select {
			case stillRegistered := <-firstSandboxDelete:
				if stillRegistered {
					t.Fatal("OwnSand received a delete while the runner was registered")
				}
			case <-time.After(5 * time.Second):
				t.Fatal("OwnSand did not receive a deletion after GitHub recovery")
			}
			// The hook runs before the fake reads DeleteError. Wait for the
			// driver to log the result before allowing the next delete to succeed.
			eventually(t, "OwnSand sandbox deletion failure for runner "+runnerID, func() bool {
				for line := range strings.SplitSeq(w.env.Logs.String(), "\n") {
					var entry struct {
						Message  string `json:"msg"`
						RunnerID string `json:"runner_id"`
						Error    string `json:"error"`
					}
					if json.Unmarshal([]byte(line), &entry) == nil &&
						entry.Message == "runner_sandbox_cleanup_failed" && entry.RunnerID == runnerID &&
						strings.Contains(entry.Error, deleteError.Error()) {
						return true
					}
				}
				return false
			})
			_, registered = w.gh.RunnerByName(runnerName)
			if _, pending, removed = readCleanup(); !pending || !removed || registered || w.os.Active(w.osOrg) != 1 {
				t.Fatal("failed OwnSand deletion did not retain the sandbox and completed registration removal")
			}

			githubDeletes := w.gh.Calls("delete_runner")
			failedDeleteCalls := w.os.Calls("DeleteSandbox")
			w.os.Update(w.osOrg, func(o *ownsandfake.Org) { o.DeleteError = nil })
			eventually(t, "cleanup mark cleared and sandbox deleted", func() bool {
				_, pending, removed := readCleanup()
				return !pending && removed && w.os.Active(w.osOrg) == 0
			})
			if got := w.os.Calls("DeleteSandbox"); got < 2 || got <= failedDeleteCalls {
				t.Fatalf("OwnSand deletions = %d, want a retry after %d calls with the error active", got, failedDeleteCalls)
			}
			if got := w.gh.Calls("delete_runner"); got != githubDeletes {
				t.Fatalf("GitHub deletions = %d, want %d after the registration was removed", got, githubDeletes)
			}
			mu.Lock()
			for _, id := range deletedIDs {
				if id != storedID {
					mu.Unlock()
					t.Fatalf("GitHub deletion targeted runner ID %d, want %d", id, storedID)
				}
			}
			mu.Unlock()
			if r := w.runner(t, runnerID); r.GetState() != sandrunv1.RunnerState_RUNNER_STATE_FAILED ||
				r.GetEndReason() != sandrunv1.RunnerEndReason_RUNNER_END_REASON_START_FAILED ||
				!r.GetEndedAt().AsTime().Equal(endedAt.AsTime()) {
				t.Fatalf("runner after cleanup = %v, want FAILED with START_FAILED and original end time %v", r, endedAt)
			}
			t.Logf("GitHub HTTP %d allowed OwnSand deletion. An OwnSand retry sent no additional GitHub deletion. GetRunner returned FAILED with START_FAILED after the mark cleared.", tc.recoveryStatus)
			runNextRetention()
			eventually(t, "expired runner deleted after cleanup", func() bool {
				return !rowsExist(runnerExists, runnerID)
			})
			if rowsExist("SELECT EXISTS (SELECT 1 FROM github_runners WHERE runner_id = $1)", runnerID) {
				t.Fatal("runner deletion did not cascade to its registration")
			}
			t.Log("At the same job time, the next retention pass deleted the cleaned-up runner and cascaded to its registration.")
		})
	}
}
