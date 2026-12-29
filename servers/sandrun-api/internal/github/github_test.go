// SPDX-License-Identifier: FSL-1.1-ALv2

package github_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/fieldmaskpb"

	"github.com/delinoio/mono/go/ownsand"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/protos/delino/sandrun/v1/sandrunv1connect"
	"github.com/delinoio/mono/servers/sandrun-api/internal/api"
	"github.com/delinoio/mono/servers/sandrun-api/internal/app"
	"github.com/delinoio/mono/servers/sandrun-api/internal/db"
	"github.com/delinoio/mono/servers/sandrun-api/internal/github"
	"github.com/delinoio/mono/servers/sandrun-api/internal/githubapi"
	"github.com/delinoio/mono/servers/sandrun-api/internal/githubapi/githubfake"
	"github.com/delinoio/mono/servers/sandrun-api/internal/layers"
	"github.com/delinoio/mono/servers/sandrun-api/internal/lease"
	"github.com/delinoio/mono/servers/sandrun-api/internal/ownsandclient/ownsandfake"
	"github.com/delinoio/mono/servers/sandrun-api/internal/testenv"
	"github.com/delinoio/mono/servers/sandrun-api/internal/webhook"
)

var sandRunLinux = []string{"self-hosted", "sandrun-linux"}

type githubClients = sandrunv1connect.GitHubServiceClient

// TestJobLifecycle runs one GITHUB_JOB from the queued event to the
// completed event with the fake GitHub API and the fake OwnSand.
func TestJobLifecycle(t *testing.T) {
	t.Parallel()
	w := newGHWorld(t, worldOpts{})
	inst := w.link(t, 501, "acme")
	if inst.GetState() != sandrunv1.GitHubInstallationState_GIT_HUB_INSTALLATION_STATE_ACTIVE || inst.GetGithubRunnerGroupId() != 1 || inst.GetRunnerGroupName() != "Default" ||
		inst.GetGithubAccountLogin() != "acme" {
		t.Fatalf("installation %v", inst)
	}
	profileID := w.createProfile(t, ghProfile("linux", 0))

	queued := job("queued", 501, 9001, sandRunLinux, "")
	guid := w.send(t, "workflow_job", queued)
	req := w.requestOfJob(t, 9001)
	if req == nil || req.GetState() != sandrunv1.RequestState_REQUEST_STATE_QUEUED || req.GetRunnerProfileId() != profileID {
		t.Fatalf("request %v", req)
	}
	if j := req.GetGithubJob(); j.GetGithubJobId() != 9001 || j.GetGithubInstallationId() != 501 || j.GetRepositoryFullName() != "acme/app" ||
		j.GetGithubWorkflowRunId() != 90010 || j.GetJobName() != "build" {
		t.Fatalf("github job %v", j)
	}
	// A repeated delivery and a new delivery of the same job create no
	// second request.
	body, _ := json.Marshal(queued)
	if status := w.gh.SendRaw(w.gh.Headers("workflow_job", guid, body), body); status != http.StatusNoContent {
		t.Fatalf("duplicate: %d", status)
	}
	w.send(t, "workflow_job", queued)
	if n := len(w.requests(t)); n != 1 {
		t.Fatalf("%d requests", n)
	}

	eventually(t, "a waiting runner", func() bool { return len(w.runnersIn(t, sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK)) == 1 })
	r := w.runnersIn(t, sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK)[0]
	if r.GetGithubInstallationId() != 501 || r.GetRequestId() != "" {
		t.Fatalf("runner %v", r)
	}
	reg, ok := w.gh.RunnerByName("sandrun-" + r.GetRunnerId())
	if !ok || reg.RunnerGroupID != 1 || !slices.Contains(reg.Labels, "sandrun-linux") || reg.Org != "acme" {
		t.Fatalf("registration %+v", reg)
	}
	jit, ok := w.os.File(w.osOrg, r.GetOwnsandSandboxId(), github.JITFilePath(sandrunv1.GuestOs_GUEST_OS_LINUX))
	if !ok || string(jit) != reg.JIT {
		t.Fatalf("jit file %q", jit)
	}
	var install, start bool
	for _, cmd := range w.progs.all() {
		joined := strings.Join(cmd, " ")
		if strings.Contains(joined, reg.JIT) {
			t.Fatal("a command contains the JIT configuration")
		}
		install = install || strings.Contains(joined, "actions-runner-linux-$arch-"+github.RunnerVersion+".tar.gz") &&
			strings.Contains(joined, `if [ "$actual" != "$sum" ]; then`)
		start = start || strings.Contains(joined, "./run.sh --jitconfig") && strings.Contains(joined, github.LogFilePath(sandrunv1.GuestOs_GUEST_OS_LINUX))
	}
	if !install || !start {
		t.Fatalf("install %v start %v: %v", install, start, w.progs.all())
	}

	w.send(t, "workflow_job", job("in_progress", 501, 9001, sandRunLinux, "sandrun-"+r.GetRunnerId()))
	req = w.requestOfJob(t, 9001)
	if req.GetState() != sandrunv1.RequestState_REQUEST_STATE_RUNNING || req.GetRunnerId() != r.GetRunnerId() ||
		w.runner(t, r.GetRunnerId()).GetState() != sandrunv1.RunnerState_RUNNER_STATE_BUSY {
		t.Fatalf("request %v runner %v", req, w.runner(t, r.GetRunnerId()))
	}
	// The JIT runner exits after its job: SandRun deletes the sandbox and keeps
	// the request until the completed event.
	restore := w.env.FailProgramExitCommits()
	eventually(t, "one AttachExec call", func() bool { return w.os.Calls("AttachExec") == 1 })
	w.progs.exit(r.GetOwnsandSandboxId())
	eventually(t, "PostgreSQL rejecting the exit commit", func() bool {
		return strings.Contains(w.env.Logs.String(), "injected program exit commit failure")
	})
	if w.runner(t, r.GetRunnerId()).GetState() != sandrunv1.RunnerState_RUNNER_STATE_BUSY ||
		w.requestOfJob(t, 9001).GetState() != sandrunv1.RequestState_REQUEST_STATE_RUNNING || w.os.Active(w.osOrg) != 1 {
		t.Fatal("the failed exit commit changed the runner or request")
	}
	restore()
	eventually(t, "runner deleted", func() bool {
		return w.runner(t, r.GetRunnerId()).GetState() == sandrunv1.RunnerState_RUNNER_STATE_DELETED
	})
	if got := w.runner(t, r.GetRunnerId()); got.GetEndReason() != sandrunv1.RunnerEndReason_RUNNER_END_REASON_WORK_DONE ||
		w.requestOfJob(t, 9001).GetState() != sandrunv1.RequestState_REQUEST_STATE_RUNNING || w.os.Active(w.osOrg) != 0 || w.os.Calls("AttachExec") != 1 {
		t.Fatalf("runner %v", got)
	}
	w.send(t, "workflow_job", job("completed", 501, 9001, sandRunLinux, "sandrun-"+r.GetRunnerId()))
	w.l.GitHub.Wait()
	if req = w.requestOfJob(t, 9001); req.GetState() != sandrunv1.RequestState_REQUEST_STATE_ENDED ||
		req.GetEndReason() != sandrunv1.RequestEndReason_REQUEST_END_REASON_COMPLETED || req.GetRunnerId() != r.GetRunnerId() {
		t.Fatalf("request %v", req)
	}
	stays(t, "no new runner", func() bool { return len(w.runners(t)) == 1 })

	counts := w.webhookCounts(t)
	if counts[string(webhook.ResultDuplicate)] != 1 || counts[string(webhook.ResultProcessed)] < 4 {
		t.Fatalf("metric %v", counts)
	}
	for _, logs := range []string{w.env.Logs.String(), w.ghLogs.String()} {
		if strings.Contains(logs, reg.JIT) || strings.Contains(logs, "ghs_fake") || strings.Contains(logs, "ghu_fake") {
			t.Fatal("logs contain a secret")
		}
	}
	if !hasDeliveryLog(w.env.Logs.String(), 9001, guid) {
		t.Fatal("no delivery log record carries both the job and delivery ID")
	}
}

func TestJITRegistrationSkipsStartWhenWindowsACLPreparationFails(t *testing.T) {
	t.Parallel()
	w := newGHWorld(t, worldOpts{windowsGuests: true})
	guest := sandrunv1.GuestOs_GUEST_OS_WINDOWS
	w.os.SetExec(func(ctx context.Context, sandboxID string, p ownsand.ExecParams) (*ownsand.ExecResult, error) {
		if !strings.Contains(strings.Join(p.Command, " "), "runner directory ACL verification failed after repair") {
			return w.progs.exec(ctx, sandboxID, p)
		}
		code := int64(1)
		return &ownsand.ExecResult{ExecID: p.ExecID, Kind: ownsand.ExecResultExited, ExitCode: &code}, nil
	}, w.progs.attach)
	w.link(t, 501, "acme")
	// Profile validation rejects a WINDOWS guest (OwnSand needs NONE networking
	// for Windows guests, SandRun needs OUTBOUND). Save a Linux profile and rewrite
	// its row, like a profile saved before the rejection existed. The world lets
	// WINDOWS profiles route work, because this test covers Windows preparation.
	templateID := api.NewID()
	w.os.SetTemplate(w.osOrg, templateID, ownsandv1.GuestOs_GUEST_OS_WINDOWS)
	profileID := w.createProfile(t, ghProfile("windows", 0))
	if _, err := w.env.DB.Pool.Exec(t.Context(), "UPDATE runner_profiles SET guest_os = $2, base_image = NULL, ownsand_template_id = $3 WHERE runner_profile_id = $1",
		profileID, int16(guest), templateID); err != nil {
		t.Fatal(err)
	}
	w.send(t, "workflow_job", job("queued", 501, 9001, []string{"self-hosted", "sandrun-windows"}, ""))
	if req := w.requestOfJob(t, 9001); req.GetRunnerProfileId() != profileID {
		t.Fatalf("queued request did not match the Windows profile: %v", req)
	}

	failed := sandrunv1.RunnerState_RUNNER_STATE_FAILED
	eventually(t, "Windows runner preparation failure", func() bool { return len(w.runnersIn(t, failed)) > 0 })
	if r := w.runnersIn(t, failed)[0]; r.GetEndReason() != sandrunv1.RunnerEndReason_RUNNER_END_REASON_START_FAILED {
		t.Fatalf("runner end reason = %v", r.GetEndReason())
	}
	if jit, writes, execs := w.gh.Calls("generate_jitconfig"), w.os.Calls("WriteFile"), w.os.Calls("Exec"); jit != 0 || writes != 0 || execs == 0 || len(w.progs.all()) != 0 {
		t.Fatalf("JIT configurations = %d, file writes = %d, execs = %d; want no JIT request, file write, or exec other than Windows preparation", jit, writes, execs)
	}
	t.Log("SandRun reported a prep failure through the runner RPC after the Windows preparation exec, with no JIT request, file write, or start exec")
}

// A saved WINDOWS profile cannot route work: its job is ignored, no request is
// stored, and OwnSand gets no create call, with or without a warm count.
func TestLegacyWindowsProfileIgnoresJobs(t *testing.T) {
	t.Parallel()
	w := newGHWorld(t, worldOpts{})
	w.link(t, 501, "acme")
	templateID := api.NewID()
	w.os.SetTemplate(w.osOrg, templateID, ownsandv1.GuestOs_GUEST_OS_WINDOWS)
	profileID := w.createProfile(t, ghProfile("windows", 0))
	// Rewrite the row like a profile saved before WINDOWS was rejected.
	if _, err := w.env.DB.Pool.Exec(t.Context(), "UPDATE runner_profiles SET guest_os = $2, base_image = NULL, ownsand_template_id = $3, warm_count = 1 WHERE runner_profile_id = $1",
		profileID, int16(sandrunv1.GuestOs_GUEST_OS_WINDOWS), templateID); err != nil {
		t.Fatal(err)
	}
	w.send(t, "workflow_job", job("queued", 501, 9001, []string{"self-hosted", "sandrun-windows"}, ""))
	if req := w.requestOfJob(t, 9001); req != nil {
		t.Fatalf("a job of a WINDOWS profile created a request: %v", req)
	}
	if got := w.webhookCounts(t)[string(webhook.ResultIgnored)]; got != 1 {
		t.Fatalf("ignored deliveries = %d, want 1", got)
	}
	if !strings.Contains(w.env.Logs.String(), "github_job_profile_guest_os_unsupported") || !strings.Contains(w.env.Logs.String(), "runner profile guest OS is not supported") {
		t.Fatal("the delivery log lacks the diagnostic")
	}
	stays(t, "no OwnSand create for the WINDOWS profile", func() bool {
		return w.os.Calls("CreateSandbox") == 0 && len(w.runners(t)) == 0
	})
}

func TestJITRegistrationSkipsStartWhenPreparationTimesOutWithZeroExit(t *testing.T) {
	t.Parallel()
	w := newGHWorld(t, worldOpts{})
	install := github.InstallCommand(sandrunv1.GuestOs_GUEST_OS_LINUX)
	w.os.SetExec(func(ctx context.Context, sandboxID string, p ownsand.ExecParams) (*ownsand.ExecResult, error) {
		if !slices.Equal(p.Command, install) {
			return w.progs.exec(ctx, sandboxID, p)
		}
		code := int64(0)
		return &ownsand.ExecResult{ExecID: p.ExecID, Kind: ownsand.ExecResultExited, ExitCode: &code, TimedOut: true}, nil
	}, w.progs.attach)
	w.link(t, 501, "acme")
	w.createProfile(t, ghProfile("linux", 0))
	w.send(t, "workflow_job", job("queued", 501, 9001, sandRunLinux, ""))

	failed := sandrunv1.RunnerState_RUNNER_STATE_FAILED
	eventually(t, "runner preparation failure", func() bool { return len(w.runnersIn(t, failed)) > 0 })
	r := w.runnersIn(t, failed)[0]
	if r.GetEndReason() != sandrunv1.RunnerEndReason_RUNNER_END_REASON_START_FAILED {
		t.Fatalf("runner end reason = %v, want START_FAILED", r.GetEndReason())
	}
	eventually(t, "preparation error and start failure logs for the runner", func() bool {
		logs := w.env.Logs.String()
		runner := `"runner_id":"` + r.GetRunnerId() + `"`
		return strings.Contains(logs, `"msg":"runner_prepare_failed",`+runner+`,"error":"the GitHub Actions runner installation timed out"`) &&
			strings.Contains(logs, `"msg":"runner_start_failure",`+runner+`,"organization_id":"`+w.org.ID+`","cause":"prepare_failed"`)
	})
	if jit, writes, otherExecs := w.gh.Calls("generate_jitconfig"), w.os.Calls("WriteFile"), len(w.progs.all()); jit != 0 || writes != 0 || otherExecs != 0 {
		t.Fatalf("JIT configurations = %d, file writes = %d, non-install execs = %d; want all zero", jit, writes, otherExecs)
	}
}

func TestJobNoEligibleDevice(t *testing.T) {
	t.Parallel()
	w := newGHWorld(t, worldOpts{manualDispatch: true})
	w.link(t, 501, "acme")
	w.createProfile(t, ghProfile("linux", 0))
	w.os.Update(w.osOrg, func(o *ownsandfake.Org) {
		o.CreateError = connect.NewWireError(connect.CodeFailedPrecondition, errors.New("no eligible device"))
	})
	jobs := []int64{9001, 9002}
	for _, id := range jobs {
		w.send(t, "workflow_job", job("queued", 501, id, sandRunLinux, ""))
		if req := w.requestOfJob(t, id); req.GetState() != sandrunv1.RequestState_REQUEST_STATE_QUEUED {
			t.Fatalf("job %d before dispatch: %v", id, req)
		}
	}

	w.l.Engine.Pass(t.Context(), w.org.ID)
	for _, id := range jobs {
		if req := w.requestOfJob(t, id); req.GetState() != sandrunv1.RequestState_REQUEST_STATE_FAILED ||
			req.GetEndReason() != sandrunv1.RequestEndReason_REQUEST_END_REASON_NO_ELIGIBLE_DEVICE || req.GetStartAttempts() != 0 {
			t.Fatalf("job %d after dispatch: %v", id, req)
		}
	}
	for _, r := range w.runners(t) {
		if r.GetState() != sandrunv1.RunnerState_RUNNER_STATE_FAILED || r.GetEndReason() != sandrunv1.RunnerEndReason_RUNNER_END_REASON_START_FAILED ||
			r.GetRequestId() != "" || r.GetGithubInstallationId() != 501 {
			t.Fatalf("failed pool runner: %v", r)
		}
	}

	w.l.Engine.Pass(t.Context(), w.org.ID)
	if calls, rows := w.os.Calls("CreateSandbox"), len(w.runners(t)); calls != len(jobs) || rows != len(jobs) {
		t.Fatalf("got %d CreateSandbox calls and %d runner rows for %d jobs", calls, rows, len(jobs))
	}
}

func TestJobSandboxCreateRejected(t *testing.T) {
	t.Parallel()
	for _, code := range []connect.Code{connect.CodeUnavailable, connect.CodeInvalidArgument, connect.CodeNotFound, connect.CodePermissionDenied} {
		t.Run(code.String(), func(t *testing.T) {
			w := newGHWorld(t, worldOpts{manualDispatch: true})
			w.link(t, 501, "acme")
			w.createProfile(t, ghProfile("linux", 0))
			w.os.Update(w.osOrg, func(o *ownsandfake.Org) {
				o.CreateError = connect.NewWireError(code, errors.New("sandbox rejected"))
			})
			w.send(t, "workflow_job", job("queued", 501, 9001, sandRunLinux, ""))
			w.l.Engine.Pass(t.Context(), w.org.ID)
			if req := w.requestOfJob(t, 9001); req.GetState() != sandrunv1.RequestState_REQUEST_STATE_QUEUED || req.GetStartAttempts() != 0 {
				t.Fatalf("job after rejected create: %v", req)
			}
			runners := w.runners(t)
			if code == connect.CodeUnavailable {
				if len(runners) != 0 {
					t.Fatalf("unavailable create left a runner: %v", runners)
				}
				w.os.Update(w.osOrg, func(o *ownsandfake.Org) { o.CreateError = nil })
				w.l.Engine.Pass(t.Context(), w.org.ID)
				runners = w.runners(t)
				if len(runners) != 1 || runners[0].GetOwnsandSandboxId() == "" || w.os.Calls("CreateSandbox") != 2 {
					t.Fatalf("retry did not create a sandbox: %v", runners)
				}
			} else if len(runners) != 1 || runners[0].GetState() != sandrunv1.RunnerState_RUNNER_STATE_FAILED ||
				runners[0].GetEndReason() != sandrunv1.RunnerEndReason_RUNNER_END_REASON_START_FAILED {
				t.Fatalf("rejected create did not record a start failure: %v", runners)
			}
		})
	}
}

// heldCreateTimeout is the CreateSandbox budget of the fixtures that hold the
// fake create call open. It exceeds each fixture's own deadline, so the held
// call ends only when the test releases it or the fixture context ends.
const heldCreateTimeout = time.Minute

func TestJobCanceledDuringNoEligibleDeviceCreate(t *testing.T) {
	t.Parallel()
	// The held create outlasts the engine's default one-second CreateSandbox
	// budget, so the configured rejection, not the call deadline, ends it.
	w := newGHWorld(t, worldOpts{manualDispatch: true, createTimeout: heldCreateTimeout})
	w.link(t, 501, "acme")
	// Keep the in-flight runner through the completion webhook's surplus check.
	w.createProfile(t, ghProfile("linux", 1))
	w.os.Update(w.osOrg, func(o *ownsandfake.Org) {
		o.CreateError = connect.NewWireError(connect.CodeFailedPrecondition, errors.New("no eligible device"))
	})
	entered, release := make(chan struct{}), make(chan struct{})
	w.os.SetCreateHook(func(ctx context.Context) error {
		close(entered)
		select {
		case <-release:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	})
	w.send(t, "workflow_job", job("queued", 501, 9001, sandRunLinux, ""))
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	passed := make(chan struct{})
	go func() {
		defer close(passed)
		w.l.Engine.Pass(ctx, w.org.ID)
	}()
	t.Cleanup(func() {
		cancel()
		<-passed
	})
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal("dispatcher did not call CreateSandbox")
	}
	w.send(t, "workflow_job", job("completed", 501, 9001, sandRunLinux, ""))
	w.l.GitHub.Wait()
	canceled := w.requestOfJob(t, 9001)
	if canceled.GetState() != sandrunv1.RequestState_REQUEST_STATE_CANCELED ||
		canceled.GetEndReason() != sandrunv1.RequestEndReason_REQUEST_END_REASON_CANCELED_BY_SOURCE {
		t.Fatalf("job after completion webhook: %v", canceled)
	}
	w.env.Clock.Advance(time.Minute)
	select {
	case <-passed:
		t.Fatal("dispatcher pass ended before the test released the held create")
	default:
	}
	close(release)
	<-passed
	if req := w.requestOfJob(t, 9001); req.GetState() != canceled.GetState() || req.GetEndReason() != canceled.GetEndReason() ||
		!req.GetEndedAt().AsTime().Equal(canceled.GetEndedAt().AsTime()) {
		t.Fatalf("rejected create changed a canceled job: %v", req)
	}
	if runners := w.runnersIn(t, sandrunv1.RunnerState_RUNNER_STATE_FAILED); len(runners) != 1 {
		t.Fatalf("rejected create left %d failed runners, want 1", len(runners))
	}
}

// TestJobMatching: only jobs whose labels are exactly one sandrun-<profile>
// of an existing GITHUB_JOB profile (optionally with self-hosted) create
// requests.
func TestJobMatching(t *testing.T) {
	t.Parallel()
	w := newGHWorld(t, worldOpts{})
	w.link(t, 501, "acme")
	w.createProfile(t, ghProfile("linux", 0))
	for i, labels := range [][]string{
		{"sandrun-linux", "gpu"},
		{"ubuntu-latest"},
		{"self-hosted"},
		{"sandrun-macos"},
		{"sandrun-linux", "sandrun-other"},
		{"self-hosted", "linux", "sandrun-linux"},
		{" sandrun-linux "},
		{"sandrun-linux\t"},
		{" self-hosted ", "sandrun-linux"},
		{"self-hosted", "sandrun-linux\n"},
	} {
		w.send(t, "workflow_job", job("queued", 501, int64(100+i), labels, ""))
	}
	// An installation that is not linked, and a waiting job, are ignored.
	w.send(t, "workflow_job", job("queued", 999, 200, sandRunLinux, ""))
	w.send(t, "workflow_job", job("waiting", 501, 201, sandRunLinux, ""))
	if n := len(w.requests(t)); n != 0 {
		t.Fatalf("%d requests from non-matching jobs", n)
	}
	w.send(t, "workflow_job", job("queued", 501, 300, []string{"Self-Hosted", "SANDRUN-LINUX"}, ""))
	w.send(t, "workflow_job", job("queued", 501, 301, []string{"sandrun-linux"}, ""))
	if n := len(w.requests(t)); n != 2 {
		t.Fatalf("%d requests from matching jobs", n)
	}
}

func TestMatchProfileName(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		labels []string
		want   string
	}{
		{[]string{"sandrun-linux"}, "linux"},
		{[]string{"self-hosted", "sandrun-linux"}, "linux"},
		{[]string{"sandrun-linux", "sandrun-linux"}, "linux"},
		{[]string{"Self-Hosted", "SANDRUN-Linux"}, "linux"},
		{[]string{" sandrun-linux "}, ""},
		{[]string{"sandrun-linux\t"}, ""},
		{[]string{"self-hosted", "sandrun-linux\n"}, ""},
		{[]string{" self-hosted ", "sandrun-linux"}, ""},
		{[]string{"sandrun-linux", "sandrun-linux "}, ""},
		{[]string{"sandrun-linux", "x64"}, ""},
		{[]string{"sandrun-"}, ""},
		{[]string{"self-hosted"}, ""},
		{nil, ""},
	} {
		got, ok := github.MatchProfileName(tc.labels)
		if got != tc.want || ok != (tc.want != "") {
			t.Errorf("%v = %q %v", tc.labels, got, ok)
		}
	}
}

// TestPoolsPerInstallation: each installation is its own runner pool; a
// runner of one pool never takes the request of another.
func TestPoolsPerInstallation(t *testing.T) {
	t.Parallel()
	w := newGHWorld(t, worldOpts{})
	w.link(t, 501, "acme")
	w.link(t, 502, "beta")
	w.createProfile(t, ghProfile("linux", 0))
	w.send(t, "workflow_job", job("queued", 501, 1, sandRunLinux, ""))
	w.send(t, "workflow_job", job("queued", 502, 2, sandRunLinux, ""))
	w.send(t, "workflow_job", job("queued", 502, 3, sandRunLinux, ""))
	eventually(t, "three runners", func() bool { return len(w.runnersIn(t, sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK)) == 3 })
	pools := map[int64]int{}
	var inA, inB string
	for _, r := range w.runnersIn(t, sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK) {
		pools[r.GetGithubInstallationId()]++
		if r.GetGithubInstallationId() == 501 {
			inA = r.GetRunnerId()
		} else {
			inB = r.GetRunnerId()
		}
	}
	if pools[501] != 1 || pools[502] != 2 {
		t.Fatalf("pools %v", pools)
	}
	stays(t, "covered pools", func() bool { return len(w.runners(t)) == 3 })
	if reg, _ := w.gh.RunnerByName("sandrun-" + inB); reg.Org != "beta" {
		t.Fatalf("runner of pool 502 registered in %q", reg.Org)
	}
	// GitHub never reports a runner of another organization, but a payload
	// that names one does not bind it.
	w.send(t, "workflow_job", job("in_progress", 502, 2, sandRunLinux, "sandrun-"+inA))
	if w.requestOfJob(t, 2).GetState() != sandrunv1.RequestState_REQUEST_STATE_QUEUED || w.runner(t, inA).GetState() != sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK {
		t.Fatal("a runner of another pool was bound")
	}
}

// TestCanceledJobSurplus: a job that never started ends with CANCELED, the
// newest surplus runner loses its registration and its sandbox, and a
// runner whose removal GitHub refuses (it took a job) stays.
func TestCanceledJobSurplus(t *testing.T) {
	t.Parallel()
	w := newGHWorld(t, worldOpts{})
	w.link(t, 501, "acme")
	w.createProfile(t, ghProfile("linux", 0))
	w.send(t, "workflow_job", job("queued", 501, 1, sandRunLinux, ""))
	eventually(t, "first runner", func() bool { return len(w.runnersIn(t, sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK)) == 1 })
	first := w.runnersIn(t, sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK)[0]
	w.send(t, "workflow_job", job("queued", 501, 2, sandRunLinux, ""))
	eventually(t, "second runner", func() bool { return len(w.runnersIn(t, sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK)) == 2 })
	var second *sandrunv1.Runner
	for _, r := range w.runnersIn(t, sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK) {
		if r.GetRunnerId() != first.GetRunnerId() {
			second = r
		}
	}

	w.send(t, "workflow_job", job("completed", 501, 1, sandRunLinux, ""))
	w.l.GitHub.Wait()
	if req := w.requestOfJob(t, 1); req.GetState() != sandrunv1.RequestState_REQUEST_STATE_CANCELED || req.GetEndReason() != sandrunv1.RequestEndReason_REQUEST_END_REASON_CANCELED_BY_SOURCE {
		t.Fatalf("request %v", req)
	}
	eventually(t, "surplus runner deleted", func() bool {
		return w.runner(t, second.GetRunnerId()).GetState() == sandrunv1.RunnerState_RUNNER_STATE_DELETED
	})
	if r := w.runner(t, second.GetRunnerId()); r.GetEndReason() != sandrunv1.RunnerEndReason_RUNNER_END_REASON_SURPLUS {
		t.Fatalf("surplus runner %v", r)
	}
	if _, ok := w.gh.RunnerByName("sandrun-" + second.GetRunnerId()); ok {
		t.Fatal("the surplus registration was not removed")
	}
	if w.runner(t, first.GetRunnerId()).GetState() != sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK {
		t.Fatal("the covering runner was removed")
	}

	// The remaining runner took a job meanwhile (GitHub knows, SandRun not
	// yet): GitHub refuses the removal, and the runner stays.
	w.gh.SetBusy("sandrun-"+first.GetRunnerId(), true)
	w.send(t, "workflow_job", job("completed", 501, 2, sandRunLinux, ""))
	w.l.GitHub.Wait()
	eventually(t, "GitHub runner removal refused for "+first.GetRunnerId(), func() bool {
		for line := range strings.Lines(w.env.Logs.String()) {
			if strings.Contains(line, `"msg":"github_runner_removal_refused"`) &&
				strings.Contains(line, `"runner_id":"`+first.GetRunnerId()+`"`) {
				return true
			}
		}
		return false
	})
	stays(t, "refused runner", func() bool {
		return w.runner(t, first.GetRunnerId()).GetState() == sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK
	})
	if _, ok := w.gh.RunnerByName("sandrun-" + first.GetRunnerId()); !ok {
		t.Fatal("the busy registration was removed")
	}
}

func TestCanceledJobSurplusReserve(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name       string
		failLookup bool
		retained   int
	}{
		{name: "profile read fails", failLookup: true, retained: 2},
		{name: "reserve of one", retained: 1},
		{name: "explicit zero", retained: 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newGHWorld(t, worldOpts{manualDispatch: true})
			// Start the runner drivers without starting the automatic dispatcher.
			ctx, stop := context.WithCancel(t.Context())
			done := make(chan struct{})
			go func() {
				defer close(done)
				_ = w.l.Engine.RunReconciler(ctx)
			}()
			defer func() {
				stop()
				<-done
			}()
			w.link(t, 501, "acme")
			profileID := w.createProfile(t, ghProfile("linux", 1))
			waiting := sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK
			w.l.Engine.Pass(t.Context(), w.org.ID)
			eventually(t, "the warm runner", func() bool { return len(w.runnersIn(t, waiting)) == 1 })
			oldest := w.runnersIn(t, waiting)[0]
			w.env.Clock.Advance(time.Second)
			w.send(t, "workflow_job", job("queued", 501, 1, sandRunLinux, ""))
			w.l.GitHub.Wait()
			w.l.Engine.Pass(t.Context(), w.org.ID)
			eventually(t, "two idle runners", func() bool { return len(w.runnersIn(t, waiting)) == 2 })
			idle := w.runnersIn(t, waiting)
			if idle[0].GetRunnerId() != oldest.GetRunnerId() {
				idle[0], idle[1] = idle[1], idle[0]
			}
			var registrationIDs [2]int64
			for i, r := range idle {
				reg, ok := w.gh.RunnerByName("sandrun-" + r.GetRunnerId())
				if !ok {
					t.Fatalf("runner %s has no registration", r.GetRunnerId())
				}
				registrationIDs[i] = reg.ID
			}
			if req := w.requestOfJob(t, 1); req.GetState() != sandrunv1.RequestState_REQUEST_STATE_QUEUED {
				t.Fatalf("request before completion: %v", req)
			}
			if tc.retained == 0 {
				if _, err := w.env.User(w.org.Admin).Profile.UpdateRunnerProfile(t.Context(), connect.NewRequest(&sandrunv1.UpdateRunnerProfileRequest{
					OrganizationId: w.org.ID, RunnerProfileId: profileID, Profile: &sandrunv1.RunnerProfile{WarmCount: 0},
					UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"warm_count"}},
				})); err != nil {
					t.Fatal(err)
				}
			}
			if tc.failLookup {
				// The injected failure counts every read of the view, so only the
				// surplus check may read it. The runner drivers also load runner
				// rows, and a load that overlaps the replacement below can still run
				// the original runner_label_stale, which reads the view. That load
				// would take the first read and move the injected failure from the
				// profile lock to the renamed-runner lookup, which logs a different
				// event. Stop the reconciler and wait for its drivers first. Nothing
				// below needs a driver: the runners only have to stay as they are.
				stop()
				<-done
				if _, err := w.env.DB.Pool.Exec(t.Context(), `
					CREATE SEQUENCE surplus_profile_reads;
					CREATE FUNCTION read_warm_count(stored_count integer) RETURNS integer LANGUAGE plpgsql AS $$
					BEGIN
						IF nextval('surplus_profile_reads') = 2 THEN
							RAISE EXCEPTION 'injected surplus profile read failure' USING ERRCODE = '40001';
						END IF;
						RETURN stored_count;
					END;
					$$;
					ALTER TABLE runner_profiles RENAME COLUMN warm_count TO stored_warm_count;
					ALTER TABLE runner_profiles RENAME TO stored_runner_profiles;
					CREATE VIEW runner_profiles AS
						SELECT p.*, read_warm_count(stored_warm_count) AS warm_count FROM stored_runner_profiles p;
					-- The runner column list reads the profile name through
					-- runner_label_stale. Point it at the stored table, so that
					-- loading runners does not count as a profile read.
					CREATE OR REPLACE FUNCTION runner_label_stale(p_runner_id uuid) RETURNS boolean LANGUAGE sql STABLE AS $f$
						SELECT COALESCE((SELECT lower(g.github_label) <> lower('sandrun-' || p.name)
							FROM github_runners g
							JOIN runners r ON r.runner_id = g.runner_id
							JOIN stored_runner_profiles p ON p.runner_profile_id = r.runner_profile_id
							WHERE g.runner_id = p_runner_id), false)
					$f$;`); err != nil {
					t.Fatal(err)
				}
			}

			w.send(t, "workflow_job", job("completed", 501, 1, sandRunLinux, ""))
			// The webhook runs its follow-up work after the HTTP answer. Join it, so
			// that the surplus check below is the only reader of the profile view.
			w.l.GitHub.Wait()
			w.l.GitHub.CheckSurplusOnce(t.Context())
			if !tc.failLookup {
				eventually(t, "surplus sandbox cleanup", func() bool {
					return len(w.runnersIn(t, sandrunv1.RunnerState_RUNNER_STATE_DELETED)) == len(idle)-tc.retained
				})
			}
			if req := w.requestOfJob(t, 1); req.GetState() != sandrunv1.RequestState_REQUEST_STATE_CANCELED || req.GetEndReason() != sandrunv1.RequestEndReason_REQUEST_END_REASON_CANCELED_BY_SOURCE {
				t.Fatalf("request after completion: %v", req)
			}
			t.Log("completion webhook returned HTTP 204 and the request RPC returned CANCELED/CANCELED_BY_SOURCE")
			sandboxStates := map[string]ownsandv1.SandboxState{}
			for _, s := range w.os.Sandboxes(w.osOrg) {
				sandboxStates[s.GetSandboxId()] = s.GetState()
			}
			for i, before := range idle {
				id, sandboxID := before.GetRunnerId(), before.GetOwnsandSandboxId()
				r := w.runner(t, id)
				reg, registered := w.gh.RunnerByName("sandrun-" + id)
				if i < tc.retained {
					if r.GetState() != waiting || r.GetOwnsandSandboxId() != sandboxID || !registered || reg.ID != registrationIDs[i] ||
						sandboxStates[sandboxID] != ownsandv1.SandboxState_SANDBOX_STATE_RUNNING {
						t.Fatalf("runner %s did not keep its registration %d and sandbox %s", id, registrationIDs[i], sandboxID)
					}
					t.Logf("retained runner %s, registration %d and sandbox %s", id, reg.ID, sandboxID)
				} else {
					if r.GetState() != sandrunv1.RunnerState_RUNNER_STATE_DELETED || r.GetEndReason() != sandrunv1.RunnerEndReason_RUNNER_END_REASON_SURPLUS ||
						registered || sandboxStates[sandboxID] != ownsandv1.SandboxState_SANDBOX_STATE_DELETED {
						t.Fatalf("surplus runner %s, registration %d or sandbox %s survived cleanup", id, registrationIDs[i], sandboxID)
					}
					t.Logf("removed surplus runner %s, registration %d and sandbox %s", id, registrationIDs[i], sandboxID)
				}
			}
			if tc.failLookup {
				// CheckSurplusOnce returns after it logged the failure, so the record
				// exists now. A missing record means another reader consumed the
				// injected failure: report the read count and the logged warnings.
				logs := w.env.Logs.String()
				if !strings.Contains(logs, `"msg":"github_surplus_profile_read_failed"`) || !strings.Contains(logs, "injected surplus profile read failure") {
					var reads int64
					if err := w.env.DB.Pool.QueryRow(t.Context(), "SELECT last_value FROM surplus_profile_reads").Scan(&reads); err != nil {
						t.Fatal(err)
					}
					t.Fatalf("missing surplus profile read failure log after %d profile reads; the injected failure was not taken by the surplus profile lock. Warnings:\n%s",
						reads, warningLines(logs))
				}
				t.Log("SandRun logged the injected PostgreSQL error during the surplus profile read")
			}
		})
	}
}

func TestJobSponsorLeavesQueueBeforeReservation(t *testing.T) {
	t.Parallel()
	for _, remove := range []bool{false, true} {
		name := "canceled"
		if remove {
			name = "missing"
		}
		t.Run(name, func(t *testing.T) {
			gate := newPoolReservationGate(t, func(sql string) bool {
				return strings.Contains(sql, "FROM requests WHERE request_id = $1 FOR UPDATE") ||
					strings.HasPrefix(sql, "INSERT INTO runners")
			})
			w := newGHWorld(t, worldOpts{manualDispatch: true}, gate.option(t))
			w.link(t, 501, "acme")
			profileID := w.createProfile(t, ghProfile("linux", 0))
			w.send(t, "workflow_job", job("queued", 501, 1, sandRunLinux, ""))
			sponsorID := w.requestOfJob(t, 1).GetRequestId()
			var calls atomic.Int32
			w.os.SetCreateHook(func(context.Context) error {
				calls.Add(1)
				return nil
			})

			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()
			observer := newGitHubLockObserver(t, ctx, w)
			barrier := beginGitHubTestBarrier(t, ctx, w, "profile barrier")
			defer rollbackGitHubTestBarrier(t, barrier)
			if _, err := barrier.Exec(ctx, "SELECT 1 FROM runner_profiles WHERE runner_profile_id = $1 FOR UPDATE", profileID); err != nil {
				t.Fatal(err)
			}
			done := gate.start(ctx, w)
			_, query := waitForInstallationTestBlock(t, ctx, observer, barrier.Conn().PgConn().PID(), "dispatch at the profile lock")
			if !strings.Contains(query, "FROM runner_profiles") || !strings.Contains(query, "FOR SHARE") {
				t.Fatalf("dispatch waited on %q, want the profile share lock", query)
			}

			w.send(t, "workflow_job", job("completed", 501, 1, sandRunLinux, ""))
			if req := w.requestOfJob(t, 1); req.GetState() != sandrunv1.RequestState_REQUEST_STATE_CANCELED ||
				req.GetEndReason() != sandrunv1.RequestEndReason_REQUEST_END_REASON_CANCELED_BY_SOURCE {
				t.Fatalf("request after completion: %v", req)
			}
			if pendingSurplusGeneration(t, w) == "" {
				t.Fatal("completion did not record a surplus check")
			}
			// Surplus also takes the profile share lock. Release the
			// exclusive lock and keep dispatch paused before its next query.
			if err := barrier.Commit(ctx); err != nil {
				t.Fatal(err)
			}
			awaitUnlinkStep(t, "dispatch after the profile lock", gate.entered)
			w.l.GitHub.CheckSurplusOnce(ctx)
			if got := pendingSurplusGeneration(t, w); got != "" {
				t.Fatalf("surplus check did not clear generation %q", got)
			}
			if remove {
				if _, err := w.env.DB.Pool.Exec(ctx, "DELETE FROM requests WHERE request_id = $1", sponsorID); err != nil {
					t.Fatal(err)
				}
			}
			gate.release()
			awaitUnlinkStep(t, "dispatch completion", done)
			if runners, creates := len(w.runners(t)), calls.Load(); runners != 0 || creates != 0 {
				t.Fatalf("runner rows = %d, OwnSand creates = %d, want zero for both", runners, creates)
			}
			t.Logf("surplus cleared before reservation for the %s sponsor, with zero runner rows and zero OwnSand creates", name)
		})
	}
}

func TestJobSponsorCancellationWaitsForReservation(t *testing.T) {
	t.Parallel()
	gate := newPoolReservationGate(t, func(sql string) bool { return strings.HasPrefix(sql, "INSERT INTO runners") })
	// The first create stays held through the surplus check; the engine's
	// default one-second CreateSandbox budget must not end it first.
	w := newGHWorld(t, worldOpts{manualDispatch: true, createTimeout: heldCreateTimeout}, gate.option(t))
	w.link(t, 501, "acme")
	w.createProfile(t, ghProfile("linux", 0))
	w.send(t, "workflow_job", job("queued", 501, 1, sandRunLinux, ""))
	sponsorID := w.requestOfJob(t, 1).GetRequestId()
	firstCreate, reply := make(chan struct{}), make(chan struct{})
	unblock := sync.OnceFunc(func() { close(reply) })
	defer unblock()
	var calls atomic.Int32
	w.os.SetCreateHook(func(ctx context.Context) error {
		if calls.Add(1) == 1 {
			close(firstCreate)
		}
		select {
		case <-reply:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	})
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	observer := newGitHubLockObserver(t, ctx, w)
	done := gate.start(ctx, w)
	dispatchPID := awaitUnlinkStep(t, "dispatch before runner insert", gate.entered)
	completed := make(chan int, 1)
	go func() {
		_, status := w.gh.Send("workflow_job", job("completed", 501, 1, sandRunLinux, ""))
		completed <- status
	}()
	_, query := waitForInstallationTestBlock(t, ctx, observer, dispatchPID, "completion at the sponsor lock")
	if !strings.Contains(query, "FROM requests") || !strings.Contains(query, "FOR UPDATE") {
		t.Fatalf("completion waited on %q, want the request update lock", query)
	}
	gate.release()
	awaitUnlinkStep(t, "first OwnSand create", firstCreate)
	if status := awaitUnlinkStep(t, "completion delivery", completed); status != http.StatusNoContent {
		t.Fatalf("completion status = %d, want %d", status, http.StatusNoContent)
	}
	runners := w.runnersIn(t, sandrunv1.RunnerState_RUNNER_STATE_CREATING)
	if len(runners) != 1 || runners[0].GetRequestId() != "" {
		t.Fatalf("expected one committed, unbound reservation during the first create: %v", runners)
	}
	runnerID := runners[0].GetRunnerId()
	var pool, sponsor string
	if err := observer.QueryRow(ctx, "SELECT pool_key, sponsor_request_id::text FROM runners WHERE runner_id = $1", runnerID).Scan(&pool, &sponsor); err != nil {
		t.Fatal(err)
	}
	if pool != "501" || sponsor != sponsorID {
		t.Fatalf("runner pool = %q, sponsor = %q, want 501 and %s", pool, sponsor, sponsorID)
	}
	w.l.GitHub.CheckSurplusOnce(ctx)
	runner := w.runner(t, runnerID)
	if runner.GetState() != sandrunv1.RunnerState_RUNNER_STATE_DELETING ||
		runner.GetEndReason() != sandrunv1.RunnerEndReason_RUNNER_END_REASON_SURPLUS {
		t.Fatalf("surplus check did not retire the committed reservation: %v", runner)
	}
	if got := pendingSurplusGeneration(t, w); got != "" {
		t.Fatalf("surplus check did not clear generation %q", got)
	}
	select {
	case <-done:
		t.Fatal("dispatch pass ended before the test released the first create")
	default:
	}
	unblock()
	awaitUnlinkStep(t, "dispatch completion", done)
	if got := calls.Load(); got != 1 {
		t.Fatalf("OwnSand creates = %d, want 1", got)
	}
	t.Log("completion waited for the sponsor lock, then surplus retired the committed unbound runner during its first OwnSand create")
}

type poolReservationGate struct {
	match   func(string) bool
	entered chan uint32
	resume  chan struct{}
	release func()
}

type poolReservationGateKey struct{}

func newPoolReservationGate(t *testing.T, match func(string) bool) *poolReservationGate {
	gate := &poolReservationGate{match: match, entered: make(chan uint32, 1), resume: make(chan struct{})}
	gate.release = sync.OnceFunc(func() { close(gate.resume) })
	// The caller cancels the dispatch context before the fixture cleans up.
	t.Cleanup(gate.release)
	return gate
}

// poolReservationGateConns is the application pool capacity that the gate
// fixtures need. The paused dispatch pass keeps one connection while the
// completion webhook and the surplus check each need another one, and the
// test URL can set pool_max_conns=1.
const poolReservationGateConns = 3

func (g *poolReservationGate) option(t *testing.T) testenv.Option {
	return func(o *app.Options) {
		cfg := o.DB.Pool.Config()
		cfg.MaxConns = max(cfg.MaxConns, poolReservationGateConns)
		cfg.ConnConfig.Tracer = g
		pool, err := pgxpool.NewWithConfig(t.Context(), cfg)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(pool.Close)
		o.DB = &db.DB{Pool: pool}
	}
}

func (g *poolReservationGate) start(ctx context.Context, w *ghWorld) <-chan struct{} {
	done := make(chan struct{})
	go func() {
		defer close(done)
		w.l.Engine.Pass(context.WithValue(ctx, poolReservationGateKey{}, g), w.org.ID)
	}()
	return done
}

func (g *poolReservationGate) TraceQueryStart(ctx context.Context, conn *pgx.Conn, q pgx.TraceQueryStartData) context.Context {
	if ctx.Value(poolReservationGateKey{}) == g && g.match(q.SQL) {
		select {
		case g.entered <- conn.PgConn().PID():
		default:
		}
		select {
		case <-g.resume:
		case <-ctx.Done():
		}
	}
	return ctx
}

func (*poolReservationGate) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

// TestSurplusWhileStarting: the surplus removal decides on the current
// state of a runner that was still starting in its snapshot. A runner with
// a recorded registration keeps it while GitHub refuses the removal (it
// took a job), and a runner deleted before its registration was recorded
// removes the registration and never starts the runner program.
func TestSurplusWhileStarting(t *testing.T) {
	t.Parallel()
	waitFor := func(t *testing.T, what string, ch <-chan string) {
		t.Helper()
		select {
		case <-ch:
		case <-time.After(15 * time.Second):
			t.Fatalf("timed out waiting for %s", what)
		}
	}
	t.Run("registered", func(t *testing.T) {
		w := newGHWorld(t, worldOpts{})
		w.link(t, 501, "acme")
		w.createProfile(t, ghProfile("linux", 0))
		gate, entered := make(chan struct{}), make(chan string, 1)
		w.progs.hold(gate, entered)
		defer close(gate)
		w.send(t, "workflow_job", job("queued", 501, 1, sandRunLinux, ""))
		waitFor(t, "the start exec", entered)
		starting := w.runnersIn(t, sandrunv1.RunnerState_RUNNER_STATE_PREPARING)
		if len(starting) != 1 {
			t.Fatalf("%d starting runners", len(starting))
		}
		id := starting[0].GetRunnerId()
		// GitHub gave the runner a job; its in_progress event has not come.
		w.gh.SetBusy("sandrun-"+id, true)
		w.send(t, "workflow_job", job("completed", 501, 1, sandRunLinux, ""))
		eventually(t, "GitHub runner removal refused", func() bool {
			return hasRemovalRefusedLog(w.env.Logs.String(), id)
		})
		if got := w.runner(t, id).GetState(); got != sandrunv1.RunnerState_RUNNER_STATE_PREPARING {
			t.Fatalf("the busy runner changed to %v", got)
		}
		if _, ok := w.gh.RunnerByName("sandrun-" + id); !ok {
			t.Fatal("the busy registration was removed")
		}
	})
	t.Run("not registered", func(t *testing.T) {
		// The gated JIT request keeps one application connection while the test
		// needs another.
		w := newGHWorld(t, worldOpts{}, testenv.WithPoolCapacityAtLeast(t, 2))
		w.link(t, 501, "acme")
		w.createProfile(t, ghProfile("linux", 0))
		release, entered := make(chan struct{}), make(chan string, 1)
		w.gh.Update(func() {
			w.gh.JITGate = func() {
				select {
				case entered <- "":
				default:
				}
				<-release
			}
		})
		released := false
		defer func() {
			if !released {
				close(release)
			}
		}()
		w.send(t, "workflow_job", job("queued", 501, 1, sandRunLinux, ""))
		waitFor(t, "the JIT configuration call", entered)
		starting := w.runnersIn(t, sandrunv1.RunnerState_RUNNER_STATE_PREPARING)
		if len(starting) != 1 {
			t.Fatalf("%d starting runners", len(starting))
		}
		id := starting[0].GetRunnerId()
		w.send(t, "workflow_job", job("completed", 501, 1, sandRunLinux, ""))
		eventually(t, "unregistered surplus runner marked for deletion", func() bool {
			return w.runner(t, id).GetState() == sandrunv1.RunnerState_RUNNER_STATE_DELETING
		})
		runnerName := "sandrun-" + id
		type deletion struct {
			requestedID  int64
			registration githubfake.Runner
			registered   bool
		}
		deletions := make(chan deletion, 1)
		w.gh.Update(func() {
			w.gh.DeleteGate = func(requestedID int64) {
				reg, registered := w.gh.RunnerByName(runnerName)
				select {
				case deletions <- deletion{requestedID, reg, registered}:
				default:
				}
			}
			w.gh.JITGate = nil
		})
		close(release)
		released = true
		select {
		case d := <-deletions:
			if !d.registered || d.requestedID != d.registration.ID {
				t.Fatalf("GitHub DELETE targeted ID %d, want ID %d of runner %q (registered: %t)",
					d.requestedID, d.registration.ID, runnerName, d.registered)
			}
		case <-time.After(15 * time.Second):
			t.Fatal("timed out waiting for the late GitHub registration delete request")
		}
		eventually(t, "the late registration removed", func() bool {
			_, registered := w.gh.RunnerByName(runnerName)
			return !registered
		})
		eventually(t, "surplus runner sandbox deleted", func() bool {
			r := w.runner(t, id)
			return r.GetState() == sandrunv1.RunnerState_RUNNER_STATE_DELETED && r.GetEndReason() == sandrunv1.RunnerEndReason_RUNNER_END_REASON_SURPLUS
		})
		if calls := w.gh.Calls("generate_jitconfig"); calls != 1 {
			t.Errorf("generated %d JIT configurations, want 1", calls)
		}
		stays(t, "no runner program", func() bool {
			for _, cmd := range w.progs.all() {
				if strings.Contains(strings.Join(cmd, " "), "--jitconfig") {
					return false
				}
			}
			return true
		})
	})
}

// TestInProgressBeforeStartReturns: an in_progress event that marks the
// runner BUSY before Start returned keeps the program exec ID, so SandRun
// follows the program and deletes the sandbox when it exits.
func TestInProgressBeforeStartReturns(t *testing.T) {
	t.Parallel()
	w := newGHWorld(t, worldOpts{})
	w.link(t, 501, "acme")
	w.createProfile(t, ghProfile("linux", 0))
	gate, entered := make(chan struct{}), make(chan string, 1)
	w.progs.hold(gate, entered)
	released := false
	defer func() {
		if !released {
			close(gate)
		}
	}()
	w.send(t, "workflow_job", job("queued", 501, 1, sandRunLinux, ""))
	select {
	case <-entered:
	case <-time.After(15 * time.Second):
		t.Fatal("timed out waiting for the start exec")
	}
	starting := w.runnersIn(t, sandrunv1.RunnerState_RUNNER_STATE_PREPARING)
	if len(starting) != 1 {
		t.Fatalf("%d starting runners", len(starting))
	}
	r := starting[0]
	w.send(t, "workflow_job", job("in_progress", 501, 1, sandRunLinux, "sandrun-"+r.GetRunnerId()))
	if got := w.runner(t, r.GetRunnerId()); got.GetState() != sandrunv1.RunnerState_RUNNER_STATE_BUSY {
		t.Fatalf("runner %v", got)
	}
	close(gate)
	released = true
	w.progs.exit(r.GetOwnsandSandboxId())
	eventually(t, "the busy runner deleted after its program exit", func() bool {
		got := w.runner(t, r.GetRunnerId())
		if got.GetState() == sandrunv1.RunnerState_RUNNER_STATE_BUSY {
			// The program may have exited before the follower attached.
			w.progs.exit(r.GetOwnsandSandboxId())
		}
		return got.GetState() == sandrunv1.RunnerState_RUNNER_STATE_DELETED && got.GetEndReason() == sandrunv1.RunnerEndReason_RUNNER_END_REASON_WORK_DONE
	})
}

// TestWarmRunnerPerPool: a warm count keeps idle runners per ACTIVE
// installation, and the surplus rule keeps them.
func TestWarmRunnerPerPool(t *testing.T) {
	t.Parallel()
	w := newGHWorld(t, worldOpts{})
	w.link(t, 501, "acme")
	w.createProfile(t, ghProfile("linux", 1))
	eventually(t, "a warm runner", func() bool { return len(w.runnersIn(t, sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK)) == 1 })
	stays(t, "one warm runner", func() bool { return len(w.runners(t)) == 1 })
	w.send(t, "workflow_job", job("queued", 501, 1, sandRunLinux, ""))
	eventually(t, "a second runner", func() bool { return len(w.runnersIn(t, sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK)) == 2 })
	w.send(t, "workflow_job", job("completed", 501, 1, sandRunLinux, ""))
	w.l.GitHub.Wait()
	eventually(t, "one surplus runner removed", func() bool { return len(w.runnersIn(t, sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK)) == 1 })
	stays(t, "the warm runner stays", func() bool { return len(w.runnersIn(t, sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK)) == 1 })
}

// TestWarmRunnerCountPerInstallation: the warm count applies to every active
// installation separately. A reserve shared by all installations of the
// profile would hold one runner in total and fail the per-installation
// counts.
func TestWarmRunnerCountPerInstallation(t *testing.T) {
	t.Parallel()
	w := newGHWorld(t, worldOpts{})
	w.link(t, 501, "acme")
	w.link(t, 502, "beta")
	w.createProfile(t, ghProfile("linux", 1))
	// Each poll reads the runner list once and checks every count against that
	// one response.
	hasPools := func(want501, want502 int) bool {
		return w.runnerSnapshot(t).hasPools(want501, want502)
	}
	eventually(t, "one warm runner per installation", func() bool { return hasPools(1, 1) })
	stays(t, "one warm runner per installation and two in total", func() bool {
		s := w.runnerSnapshot(t)
		return s.hasPools(1, 1) && s.total == 2
	})

	// A job for installation 501 only adds a runner to the pool of 501.
	w.send(t, "workflow_job", job("queued", 501, 1, sandRunLinux, ""))
	eventually(t, "an extra runner in pool 501 only", func() bool { return hasPools(2, 1) })
	stays(t, "pool 502 keeps its single warm runner", func() bool { return hasPools(2, 1) })

	w.send(t, "workflow_job", job("completed", 501, 1, sandRunLinux, ""))
	w.l.GitHub.Wait()
	eventually(t, "each pool back to one warm runner", func() bool { return hasPools(1, 1) })
	stays(t, "each pool keeps one warm runner", func() bool { return hasPools(1, 1) })
}

func TestWarmPoolCooldownDoesNotDelayGitHubDemand(t *testing.T) {
	t.Parallel()
	w := newGHWorld(t, worldOpts{})
	w.link(t, 501, "acme")
	w.os.Update(w.osOrg, func(o *ownsandfake.Org) {
		o.CreateError = connect.NewWireError(connect.CodeNotFound, errors.New("rejected"))
	})
	w.createProfile(t, ghProfile("linux", 1))
	eventually(t, "one failed warm runner", func() bool {
		return len(w.runnersIn(t, sandrunv1.RunnerState_RUNNER_STATE_FAILED)) == 1
	})

	w.os.Update(w.osOrg, func(o *ownsandfake.Org) { o.CreateError = nil })
	w.send(t, "workflow_job", job("queued", 501, 1, sandRunLinux, ""))
	eventually(t, "a runner for the job during the warm cooldown", func() bool {
		return len(w.runnersIn(t, sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK)) == 1
	})
	stays(t, "the demand runner does not clear the warm cooldown", func() bool {
		return w.os.Calls("CreateSandbox") == 2
	})
}

// TestWarmRunnerReclaim: when OwnSand has no capacity for a job, the
// dispatcher reclaims a warm runner of a lower priority GITHUB_JOB pool. A
// warm runner whose registration removal GitHub refuses took a job and
// stays.
func TestWarmRunnerReclaim(t *testing.T) {
	t.Parallel()
	w := newGHWorld(t, worldOpts{})
	w.os.Update(w.osOrg, func(o *ownsandfake.Org) { o.MaxSandboxes = 1 })
	w.link(t, 501, "acme")
	low := ghProfile("linux", 1)
	low.Priority = sandrunv1.Priority_PRIORITY_LOW
	w.createProfile(t, low)
	eventually(t, "a warm runner", func() bool { return len(w.runnersIn(t, sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK)) == 1 })
	warm := w.runnersIn(t, sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK)[0]
	high := ghProfile("big", 0)
	high.Priority = sandrunv1.Priority_PRIORITY_HIGH
	highID := w.createProfile(t, high)

	// GitHub gave the warm runner a job meanwhile: it stays.
	w.gh.SetBusy("sandrun-"+warm.GetRunnerId(), true)
	w.send(t, "workflow_job", job("queued", 501, 1, []string{"sandrun-big"}, ""))
	// Wait until GitHub refused the removal of this runner, so the checks
	// below observe a refused reclaim and not the state before the job ran.
	eventually(t, "GitHub runner removal refused for "+warm.GetRunnerId(), func() bool {
		for line := range strings.Lines(w.env.Logs.String()) {
			if strings.Contains(line, `"msg":"github_runner_removal_refused"`) &&
				strings.Contains(line, `"runner_id":"`+warm.GetRunnerId()+`"`) {
				return true
			}
		}
		return false
	})
	stays(t, "the busy warm runner", func() bool {
		return w.runner(t, warm.GetRunnerId()).GetState() == sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK
	})
	if _, ok := w.gh.RunnerByName("sandrun-" + warm.GetRunnerId()); !ok {
		t.Fatal("the busy registration was removed")
	}

	w.gh.SetBusy("sandrun-"+warm.GetRunnerId(), false)
	w.send(t, "workflow_job", job("queued", 501, 2, []string{"sandrun-big"}, ""))
	eventually(t, "the warm runner reclaimed", func() bool {
		r := w.runner(t, warm.GetRunnerId())
		return r.GetState() == sandrunv1.RunnerState_RUNNER_STATE_DELETED && r.GetEndReason() == sandrunv1.RunnerEndReason_RUNNER_END_REASON_WARM_RECLAIMED
	})
	if _, ok := w.gh.RunnerByName("sandrun-" + warm.GetRunnerId()); ok {
		t.Fatal("the reclaimed registration was not removed")
	}
	eventually(t, "a runner of the high priority profile", func() bool {
		for _, r := range w.runnersIn(t, sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK) {
			if r.GetRunnerProfileId() == highID {
				return true
			}
		}
		return false
	})
}

// TestRenamedProfile: after a profile rename, the runners that wait with
// the old label are replaced, so a job with the new label starts.
func TestRenamedProfile(t *testing.T) {
	t.Parallel()
	w := newGHWorld(t, worldOpts{})
	w.link(t, 501, "acme")
	profileID := w.createProfile(t, ghProfile("linux", 1))
	eventually(t, "a warm runner", func() bool { return len(w.runnersIn(t, sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK)) == 1 })
	old := w.runnersIn(t, sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK)[0]
	if _, err := w.env.User(w.org.Admin).Profile.UpdateRunnerProfile(context.Background(), connect.NewRequest(&sandrunv1.UpdateRunnerProfileRequest{
		OrganizationId: w.org.ID, RunnerProfileId: profileID, Profile: &sandrunv1.RunnerProfile{Name: "linux2"}, UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"name"}},
	})); err != nil {
		t.Fatal(err)
	}
	w.send(t, "workflow_job", job("queued", 501, 1, []string{"sandrun-linux2"}, ""))
	eventually(t, "deletion of the old-label runner", func() bool {
		return w.runner(t, old.GetRunnerId()).GetState() == sandrunv1.RunnerState_RUNNER_STATE_DELETED
	})
	if r := w.runner(t, old.GetRunnerId()); r.GetState() != sandrunv1.RunnerState_RUNNER_STATE_DELETED || r.GetEndReason() != sandrunv1.RunnerEndReason_RUNNER_END_REASON_CLEAN_UP {
		t.Fatalf("runner with the old label %v", r)
	}
	if _, ok := w.gh.RunnerByName("sandrun-" + old.GetRunnerId()); ok {
		t.Fatal("the old registration was not removed")
	}
	// The job and the warm count get runners with the new label.
	eventually(t, "runners with the new label", func() bool { return len(w.runnersIn(t, sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK)) == 2 })
	for _, r := range w.runnersIn(t, sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK) {
		reg, ok := w.gh.RunnerByName("sandrun-" + r.GetRunnerId())
		if !ok || !slices.Contains(reg.Labels, "sandrun-linux2") {
			t.Fatalf("registration %+v", reg)
		}
	}
}

// TestLostDeliveries: a delivery that GitHub could not deliver is
// redelivered by the redelivery job and then processed once.
func TestLostDeliveries(t *testing.T) {
	t.Parallel()
	w := newGHWorld(t, worldOpts{manualRedelivery: true})
	w.link(t, 501, "acme")
	w.createProfile(t, ghProfile("linux", 0))
	w.gh.SendLost("workflow_job", job("queued", 501, 7, sandRunLinux, ""))
	if len(w.requests(t)) != 0 {
		t.Fatal("a lost delivery created a request")
	}
	// A delivery that SandRun processed although GitHub recorded a failure
	// (for example a slow answer) is not redelivered.
	guid := w.send(t, "workflow_job", job("queued", 501, 8, sandRunLinux, ""))
	w.gh.MarkFailed(guid)
	if n := w.l.GitHub.RedeliverOnce(context.Background()); n != 1 {
		t.Fatalf("%d redeliveries", n)
	}
	eventually(t, "redelivered request", func() bool { return w.requestOfJob(t, 7) != nil })
	if n := w.l.GitHub.RedeliverOnce(context.Background()); n != 0 {
		t.Fatalf("%d redeliveries after success", n)
	}
	if w.gh.Calls("redeliver_hook_delivery") != 1 {
		t.Fatalf("%d redelivery calls", w.gh.Calls("redeliver_hook_delivery"))
	}
	// The in_progress delivery of a job whose queued delivery is lost
	// creates the request and binds it.
	eventually(t, "runners", func() bool { return len(w.runnersIn(t, sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK)) == 2 })
	r := w.runnersIn(t, sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK)[0]
	w.send(t, "workflow_job", job("in_progress", 501, 9, sandRunLinux, "sandrun-"+r.GetRunnerId()))
	if req := w.requestOfJob(t, 9); req == nil || req.GetState() != sandrunv1.RequestState_REQUEST_STATE_RUNNING || req.GetRunnerId() != r.GetRunnerId() {
		t.Fatalf("request %v", req)
	}
	// A completed event that arrives first preserves the named runner in
	// request history. The late in_progress delivery leaves that history intact.
	runnerID := w.runnersIn(t, sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK)[0].GetRunnerId()
	runnerName := "sandrun-" + runnerID
	w.send(t, "workflow_job", job("completed", 501, 8, sandRunLinux, runnerName))
	ended := w.requestOfJob(t, 8)
	if ended.GetState() != sandrunv1.RequestState_REQUEST_STATE_ENDED ||
		ended.GetEndReason() != sandrunv1.RequestEndReason_REQUEST_END_REASON_COMPLETED ||
		ended.GetRunnerId() != runnerID || ended.GetStartedAt() != nil {
		t.Fatalf("request %v, want completed with runner %s and no start time", ended, runnerID)
	}
	w.send(t, "workflow_job", job("in_progress", 501, 8, sandRunLinux, runnerName))
	if got := w.requestOfJob(t, 8); !proto.Equal(got, ended) {
		t.Fatalf("late in_progress changed the request: got %v, want %v", got, ended)
	}
	w.l.GitHub.Wait()
}

func TestCompletionWithoutMatchingRunner(t *testing.T) {
	t.Parallel()
	w := newGHWorld(t, worldOpts{})
	w.link(t, 501, "acme")
	w.createProfile(t, ghProfile("linux", 1))
	w.createProfile(t, ghProfile("other", 0))
	waiting := sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK
	eventually(t, "a warm GitHub runner waiting for work", func() bool { return len(w.runnersIn(t, waiting)) == 1 })
	runnerName := "sandrun-" + w.runnersIn(t, waiting)[0].GetRunnerId()

	// No queued or in_progress delivery was received for either job.
	w.send(t, "workflow_job", job("completed", 501, 1, sandRunLinux, ""))
	if req := w.requestOfJob(t, 1); req.GetState() != sandrunv1.RequestState_REQUEST_STATE_CANCELED ||
		req.GetEndReason() != sandrunv1.RequestEndReason_REQUEST_END_REASON_CANCELED_BY_SOURCE || req.GetRunnerId() != "" {
		t.Fatalf("request without runner %v", req)
	}
	w.send(t, "workflow_job", job("completed", 501, 2, []string{"sandrun-other"}, runnerName))
	if req := w.requestOfJob(t, 2); req.GetState() != sandrunv1.RequestState_REQUEST_STATE_ENDED ||
		req.GetEndReason() != sandrunv1.RequestEndReason_REQUEST_END_REASON_COMPLETED || req.GetRunnerId() != "" {
		t.Fatalf("request with a runner from another profile %v", req)
	}
	w.l.GitHub.Wait()
}

func TestLostDeliveriesBeyondPage100(t *testing.T) {
	t.Parallel()
	w := newGHWorld(t, worldOpts{manualDispatch: true})
	w.link(t, 501, "acme")
	w.createProfile(t, ghProfile("linux", 0))
	ctx := t.Context()

	w.env.Clock.Advance(-24 * time.Hour)
	w.gh.SendLost("workflow_job", job("queued", 501, 7, sandRunLinux, ""))
	w.env.Clock.Advance(24 * time.Hour)
	now := w.env.Clock.Now()
	recorded := make([]string, 0, 10_000)
	for range 10_000 {
		recorded = append(recorded, w.gh.SendLost("workflow_job", nil))
	}
	if _, err := w.env.DB.Pool.Exec(ctx, `INSERT INTO webhook_deliveries (sender, delivery_id, receive_time)
		SELECT $1, guid, $2 FROM unnest($3::text[]) AS guid`, int16(webhook.SenderGitHub), now, recorded); err != nil {
		t.Fatal(err)
	}

	if n := w.l.GitHub.RedeliverOnce(ctx); n != 1 {
		t.Fatalf("requested %d redeliveries, want 1", n)
	}
	if calls := w.gh.Calls("list_hook_deliveries"); calls != 101 {
		t.Errorf("listed %d pages, want 101", calls)
	}
	if calls := w.gh.Calls("redeliver_hook_delivery"); calls != 1 {
		t.Errorf("sent %d redelivery requests, want 1", calls)
	}
	eventually(t, "redelivered request", func() bool { return w.requestOfJob(t, 7) != nil })
}

func TestRedeliverySkipsSuccessfulAttemptsAcrossPages(t *testing.T) {
	t.Parallel()

	f := githubfake.New(nil)
	t.Cleanup(f.Server.Close)
	var cutoff time.Time
	var pages, attempts []string
	var mu sync.Mutex
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.Method == http.MethodPost {
			attempts = append(attempts, r.URL.Path)
			w.WriteHeader(http.StatusAccepted)
			return
		}

		cursor := r.URL.Query().Get("cursor")
		pages = append(pages, cursor)
		var deliveries []githubapi.Delivery
		var next string
		switch cursor {
		case "":
			deliveries = []githubapi.Delivery{
				{ID: 9, GUID: "recovered", DeliveredAt: cutoff.Add(9 * time.Hour), StatusCode: 204},
				{ID: 8, GUID: "failed-only", DeliveredAt: cutoff.Add(8 * time.Hour), StatusCode: 500},
				{ID: 7, GUID: "previously-succeeded", DeliveredAt: cutoff.Add(7 * time.Hour), StatusCode: 500},
			}
			next = "2"
		case "2":
			deliveries = []githubapi.Delivery{
				{ID: 6, GUID: "recorded-locally", DeliveredAt: cutoff.Add(6 * time.Hour), StatusCode: 500},
				{ID: 5, GUID: "failed-only", DeliveredAt: cutoff.Add(5 * time.Hour), StatusCode: 500},
				{ID: 4, GUID: "recovered", DeliveredAt: cutoff.Add(4 * time.Hour), StatusCode: 500},
			}
			next = "3"
		case "3":
			deliveries = []githubapi.Delivery{
				{ID: 3, GUID: "previously-succeeded", DeliveredAt: cutoff.Add(time.Hour), Status: "OK"},
				{ID: 2, GUID: "at-cutoff", DeliveredAt: cutoff, StatusCode: 500},
				{ID: 1, GUID: "outside-window", DeliveredAt: cutoff.Add(-time.Second), StatusCode: 500},
			}
			next = "4"
		default:
			t.Errorf("unexpected cursor %q", cursor)
			http.Error(w, "unexpected page", http.StatusBadRequest)
			return
		}
		query := r.URL.Query()
		if query.Get("status") == "failure" {
			deliveries = slices.DeleteFunc(deliveries, githubapi.Delivery.Succeeded)
		}
		query.Set("cursor", next)
		w.Header().Set("Link", fmt.Sprintf(`<http://%s/app/hook/deliveries?%s>; rel="next"`, r.Host, query.Encode()))
		if err := json.NewEncoder(w).Encode(deliveries); err != nil {
			t.Errorf("encode deliveries: %v", err)
		}
	}))
	t.Cleanup(upstream.Close)

	cfg := f.Config()
	cfg.APIOrigin = upstream.URL
	opts := layers.Options{GitHub: github.Options{
		Client:        githubapi.New(cfg, upstream.Client(), slog.New(slog.DiscardHandler), nil),
		WebhookSecret: f.WebhookSecret,
	}}
	var registered layers.Layers
	env := testenv.New(t, testenv.WithLayerOptions(opts, &registered), func(ao *app.Options) {
		now := ao.Now()
		mu.Lock()
		cutoff = now.Add(-24 * time.Hour)
		mu.Unlock()
		if _, err := ao.DB.Pool.Exec(t.Context(), `INSERT INTO webhook_deliveries (sender, delivery_id, receive_time) VALUES ($1, $2, $3)`,
			int16(webhook.SenderGitHub), "recorded-locally", now); err != nil {
			t.Fatal(err)
		}
	})
	eventually(t, "lease holder finished redelivery scan", func() bool {
		return strings.Contains(env.Logs.String(), "github_redelivery_done")
	})

	mu.Lock()
	defer mu.Unlock()
	if want := []string{"", "2", "3"}; !slices.Equal(pages, want) {
		t.Errorf("listed page cursors %q, want %q", pages, want)
	}
	if want := []string{"/app/hook/deliveries/8/attempts", "/app/hook/deliveries/2/attempts"}; !slices.Equal(attempts, want) {
		t.Errorf("redelivery requests %q, want %q", attempts, want)
	}
	t.Logf("listed page cursors %q and requested redeliveries %q", pages, attempts)
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestLostDeliveriesIncompleteListing(t *testing.T) {
	t.Parallel()
	const (
		responseHeaderTimeout = 3 * time.Second
		handlerWaitTimeout    = 6 * time.Second
	)
	f := githubfake.New(nil)
	t.Cleanup(f.Server.Close)
	// "empty page" is the control: an empty array ends a complete listing, so
	// the job requests the redelivery that the other modes must not request.
	for _, mode := range []string{"http error", "canceled", "null page", "empty page"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var pages, attempts atomic.Int32
			pageTwoCanceled := make(chan bool, 1)
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodPost {
					attempts.Add(1)
					w.WriteHeader(http.StatusAccepted)
					return
				}
				page := pages.Add(1)
				if page == 1 {
					w.Header().Set("Link", fmt.Sprintf(`<http://%s/app/hook/deliveries?cursor=2>; rel="next"`, r.Host))
					err := json.NewEncoder(w).Encode([]githubapi.Delivery{{ID: 1, GUID: "unseen", DeliveredAt: time.Now(), StatusCode: 500}})
					if err != nil {
						t.Errorf("encode deliveries: %v", err)
					}
					return
				}
				if mode == "canceled" && page == 2 {
					deadline := time.Now().Add(handlerWaitTimeout)
					timer := time.NewTimer(time.Until(deadline))
					defer timer.Stop()
					cancel()
					select {
					case <-r.Context().Done():
						pageTwoCanceled <- time.Now().Before(deadline)
					case <-timer.C:
						pageTwoCanceled <- false
						http.Error(w, "request cancellation timed out", http.StatusGatewayTimeout)
					}
					return
				}
				switch mode {
				case "null page":
					_, _ = w.Write([]byte("null"))
				case "empty page":
					_, _ = w.Write([]byte("[]"))
				default:
					http.Error(w, "listing failed", http.StatusBadGateway)
				}
			}))
			t.Cleanup(upstream.Close)
			transport := &http.Transport{ResponseHeaderTimeout: responseHeaderTimeout}
			t.Cleanup(transport.CloseIdleConnections)
			client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				resp, err := transport.RoundTrip(r)
				// A client timeout also cancels the server request.
				if errors.Is(err, context.DeadlineExceeded) {
					t.Errorf("HTTP client timed out waiting %s for GitHub response headers: %v", responseHeaderTimeout, err)
				}
				return resp, err
			})}
			cfg := f.Config()
			cfg.APIOrigin = upstream.URL
			opts := layers.Options{GitHub: github.Options{
				Client:        githubapi.New(cfg, client, slog.New(slog.DiscardHandler), nil),
				WebhookSecret: f.WebhookSecret,
			}}
			var l layers.Layers
			env := testenv.New(t, testenv.WithLayerOptions(opts, &l), func(ao *app.Options) {
				// Hold the lease elsewhere so only the explicit pass runs.
				if _, err := ao.DB.Pool.Exec(t.Context(), "INSERT INTO instance_leases (lease_name, holder, expire_time) VALUES ($1, $2, $3)",
					lease.Name, "manual-redelivery", ao.Now().Add(time.Hour)); err != nil {
					t.Fatal(err)
				}
			})

			wantRedeliveries := 0
			if mode == "empty page" {
				wantRedeliveries = 1
			}
			if n := l.GitHub.RedeliverOnce(ctx); n != wantRedeliveries || attempts.Load() != int32(wantRedeliveries) || pages.Load() != 2 {
				t.Errorf("requested %d redeliveries after %d page requests and %d attempts", n, pages.Load(), attempts.Load())
			}
			if mode == "canceled" {
				upstream.Close() // Wait for the page-two handler before reading its result.
				select {
				case canceled := <-pageTwoCanceled:
					if !canceled {
						t.Errorf("page-two handler timed out after %s waiting for request cancellation", handlerWaitTimeout)
					}
				default:
					t.Error("page-two handler did not report request cancellation")
				}
			}
			if (mode == "http error" || mode == "null page") && !strings.Contains(env.Logs.String(), "github_redelivery_list_failed") {
				t.Error("the later page failure did not take the listing-error path")
			}
		})
	}
}

// TestCompletedBeforeQueued: a completed event of a job without a request
// (its queued delivery failed and waits for the redelivery) stores an
// ended request, so the late queued and in_progress deliveries start
// nothing.
func TestCompletedBeforeQueued(t *testing.T) {
	t.Parallel()
	w := newGHWorld(t, worldOpts{})
	w.link(t, 501, "acme")
	w.createProfile(t, ghProfile("linux", 0))
	w.send(t, "workflow_job", job("completed", 501, 40, sandRunLinux, ""))
	w.l.GitHub.Wait()
	req := w.requestOfJob(t, 40)
	if req == nil || req.GetState() != sandrunv1.RequestState_REQUEST_STATE_CANCELED || req.GetEndReason() != sandrunv1.RequestEndReason_REQUEST_END_REASON_CANCELED_BY_SOURCE {
		t.Fatalf("request %v", req)
	}
	w.send(t, "workflow_job", job("queued", 501, 40, sandRunLinux, ""))
	w.send(t, "workflow_job", job("in_progress", 501, 40, sandRunLinux, "sandrun-"+api.NewID()))
	stays(t, "no runner", func() bool { return len(w.runners(t)) == 0 })
	if got := w.requestOfJob(t, 40); got.GetRequestId() != req.GetRequestId() || got.GetState() != sandrunv1.RequestState_REQUEST_STATE_CANCELED || len(w.requests(t)) != 1 {
		t.Fatalf("request after the late deliveries %v", got)
	}
	// A completed event of a job that matches no profile stores nothing.
	w.send(t, "workflow_job", job("completed", 501, 41, []string{"ubuntu-latest"}, ""))
	if w.requestOfJob(t, 41) != nil {
		t.Fatal("a request for a job that matches no profile")
	}
}

// TestJobWaitsForDeactivation: a queued delivery that arrives while a
// deactivation of the installation holds the link waits for it and then
// stores no request for the inactive installation.
func TestJobWaitsForDeactivation(t *testing.T) {
	t.Parallel()
	w := newGHWorld(t, worldOpts{manualDispatch: true})
	w.link(t, 501, "acme")
	w.createProfile(t, ghProfile("linux", 0))
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	observer := newGitHubLockObserver(t, ctx, w)
	// The barrier runs on its own connection, so a pool_max_conns=1 test URL
	// leaves the only application connection to the delivery under test.
	tx := beginGitHubTestBarrier(t, ctx, w, "installation barrier")
	defer rollbackGitHubTestBarrier(t, tx)
	if _, err := tx.Exec(ctx, "SELECT 1 FROM github_installations WHERE github_installation_id = 501 FOR UPDATE"); err != nil {
		t.Fatal(err)
	}
	done := make(chan int, 1)
	go func() {
		_, status := w.gh.Send("workflow_job", job("queued", 501, 60, sandRunLinux, ""))
		done <- status
	}()
	waitForWorkflowJobRowLock(t, ctx, observer, tx.Conn().PgConn().PID(), done,
		" FROM github_installations WHERE github_installation_id = $1 FOR SHARE")
	if _, err := tx.Exec(ctx, "UPDATE github_installations SET state = $1 WHERE github_installation_id = 501",
		int16(sandrunv1.GitHubInstallationState_GIT_HUB_INSTALLATION_STATE_SUSPENDED)); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if status := waitForWorkflowJobResponse(t, ctx, done); status != http.StatusNoContent {
		t.Fatalf("status %d", status)
	}
	if n := len(w.requests(t)); n != 0 {
		t.Fatalf("%d requests for a suspended installation", n)
	}
}

func TestJobWaitsForProfileChange(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, action, change string
	}{
		{"queued after delete", "queued", "DELETE FROM runner_profiles WHERE runner_profile_id = $1"},
		{"in progress after delete", "in_progress", "DELETE FROM runner_profiles WHERE runner_profile_id = $1"},
		{"completed after delete", "completed", "DELETE FROM runner_profiles WHERE runner_profile_id = $1"},
		{"queued after rename", "queued", "UPDATE runner_profiles SET name = 'renamed' WHERE runner_profile_id = $1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newGHWorld(t, worldOpts{manualDispatch: true})
			w.link(t, 501, "acme")
			profileID := w.createProfile(t, ghProfile("linux", 0))
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			observer := newGitHubLockObserver(t, ctx, w)
			tx := beginGitHubTestBarrier(t, ctx, w, "profile barrier")
			defer rollbackGitHubTestBarrier(t, tx)
			if _, err := tx.Exec(ctx, "SELECT 1 FROM runner_profiles WHERE runner_profile_id = $1 FOR UPDATE", profileID); err != nil {
				t.Fatal(err)
			}
			done := make(chan int, 1)
			go func() {
				_, status := w.gh.Send("workflow_job", job(tc.action, 501, 60, sandRunLinux, ""))
				done <- status
			}()
			waitForWorkflowJobRowLock(t, ctx, observer, tx.Conn().PgConn().PID(), done,
				" FROM runner_profiles WHERE organization_id = $1 AND runner_profile_id = $2 FOR SHARE")
			if _, err := tx.Exec(ctx, tc.change, profileID); err != nil {
				t.Fatal(err)
			}
			if err := tx.Commit(ctx); err != nil {
				t.Fatal(err)
			}
			if status := waitForWorkflowJobResponse(t, ctx, done); status != http.StatusNoContent {
				t.Fatalf("status %d, want %d", status, http.StatusNoContent)
			}
			if !strings.Contains(w.env.Logs.String(), `"detail":"labels match no runner profile"`) {
				t.Error("delivery did not report that the labels match no runner profile")
			}
			if got := len(w.requests(t)); got != 0 {
				t.Errorf("%d requests, want none", got)
			}
			var jobs int
			if err := w.env.DB.Pool.QueryRow(ctx, "SELECT count(*) FROM github_jobs WHERE organization_id = $1", w.org.ID).Scan(&jobs); err != nil || jobs != 0 {
				t.Errorf("%d GitHub jobs, want none (query error %v)", jobs, err)
			}
		})
	}
}

func waitForWorkflowJobRowLock(t *testing.T, ctx context.Context, observer *pgx.Conn, blocker uint32, done <-chan int, querySuffix string) {
	t.Helper()
	_, query, err := observeGitHubTestBlock(ctx, observer, 0, blocker)
	if err != nil {
		select {
		case status := <-done:
			t.Fatalf("workflow job returned status %d before the row lock wait was observed: %v", status, err)
		default:
			t.Fatalf("observe workflow job row lock wait: %v", err)
		}
	}
	if !strings.HasPrefix(query, "SELECT ") || !strings.HasSuffix(query, querySuffix) {
		t.Fatalf("workflow job waited on %q, want a SELECT ending in %q", query, querySuffix)
	}
}

func waitForWorkflowJobResponse(t *testing.T, ctx context.Context, done <-chan int) int {
	t.Helper()
	select {
	case status := <-done:
		return status
	case <-ctx.Done():
		t.Fatalf("wait for workflow job response: %v", ctx.Err())
		return 0
	}
}

func TestQueuedJobsShareProfileLock(t *testing.T) {
	t.Parallel()
	w := newGHWorld(t, worldOpts{manualDispatch: true})
	w.link(t, 501, "acme")
	profileID := w.createProfile(t, ghProfile("linux", 0))
	ctx := t.Context()
	// Hold the shared lock on a dedicated connection: both deliveries need the
	// application pool, which can have a single connection.
	tx := beginGitHubTestBarrier(t, ctx, w, "profile share barrier")
	defer rollbackGitHubTestBarrier(t, tx)
	if _, err := tx.Exec(ctx, "SELECT 1 FROM runner_profiles WHERE runner_profile_id = $1 FOR SHARE", profileID); err != nil {
		t.Fatal(err)
	}
	done := make(chan int, 2)
	for _, id := range []int64{60, 61} {
		go func() {
			_, status := w.gh.Send("workflow_job", job("queued", 501, id, sandRunLinux, ""))
			done <- status
		}()
	}
	timeout := time.After(10 * time.Second)
	for range 2 {
		select {
		case status := <-done:
			if status != http.StatusNoContent {
				t.Fatalf("status %d, want %d", status, http.StatusNoContent)
			}
		case <-timeout:
			t.Fatal("queued jobs did not finish while a shared profile lock was held")
		}
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := w.env.User(w.org.Admin).Profile.DeleteRunnerProfile(ctx, connect.NewRequest(&sandrunv1.DeleteRunnerProfileRequest{
		OrganizationId: w.org.ID, RunnerProfileId: profileID,
	})); err != nil {
		t.Fatal(err)
	}
	requests := w.requests(t)
	if len(requests) != 2 {
		t.Fatalf("%d requests, want 2", len(requests))
	}
	for _, r := range requests {
		if r.GetState() != sandrunv1.RequestState_REQUEST_STATE_CANCELED || r.GetEndReason() != sandrunv1.RequestEndReason_REQUEST_END_REASON_PROFILE_DELETED {
			t.Errorf("request state %v and end reason %v, want CANCELED and PROFILE_DELETED", r.GetState(), r.GetEndReason())
		}
	}
}

// TestInstallationSuspendedAndDeleted: suspend and deleted make the link
// inactive, cancel its queued requests and delete its waiting runners;
// unsuspend makes it ACTIVE again.
func TestInstallationSuspendedAndDeleted(t *testing.T) {
	t.Parallel()
	w := newGHWorld(t, worldOpts{})
	installationID := w.link(t, 501, "acme").GetInstallationId()
	if installationID == "" {
		t.Fatal("LinkGitHubInstallation returned no installation ID")
	}
	member := w.env.User(w.org.Member).GitHub
	assertInstallationState := func(event string, want sandrunv1.GitHubInstallationState) {
		t.Helper()
		list, err := member.ListGitHubInstallations(context.Background(), connect.NewRequest(&sandrunv1.ListGitHubInstallationsRequest{OrganizationId: w.org.ID}))
		if err != nil {
			t.Fatalf("ListGitHubInstallations after %s: %v", event, err)
		}
		if list == nil || list.Msg == nil {
			t.Fatalf("ListGitHubInstallations after %s returned no response message", event)
		}
		installations := list.Msg.GetInstallations()
		if len(installations) != 1 {
			t.Fatalf("ListGitHubInstallations after %s returned %d installations, want 1", event, len(installations))
		}
		installation := installations[0]
		if got := installation.GetInstallationId(); got != installationID {
			t.Fatalf("ListGitHubInstallations after %s returned installation ID %q, want %q", event, got, installationID)
		}
		if got := installation.GetState(); got != want {
			t.Fatalf("installation %q state after %s = %v, want %v", installationID, event, got, want)
		}
	}
	w.createProfile(t, ghProfile("linux", 0))
	w.send(t, "workflow_job", job("queued", 501, 1, sandRunLinux, ""))
	eventually(t, "a waiting runner", func() bool { return len(w.runnersIn(t, sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK)) == 1 })
	// A second job runs on a busy runner while the installation is
	// suspended.
	r := w.runnersIn(t, sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK)[0]
	w.send(t, "workflow_job", job("in_progress", 501, 1, sandRunLinux, "sandrun-"+r.GetRunnerId()))
	w.send(t, "workflow_job", job("queued", 501, 2, sandRunLinux, ""))
	eventually(t, "a second runner", func() bool { return len(w.runnersIn(t, sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK)) == 1 })
	waiting := w.runnersIn(t, sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK)[0]

	w.gh.SetSuspended(501, true)
	w.send(t, "installation", installationEvent("suspend", 501, "acme"))
	assertInstallationState("suspend", sandrunv1.GitHubInstallationState_GIT_HUB_INSTALLATION_STATE_SUSPENDED)
	if q := w.requestOfJob(t, 2); q.GetState() != sandrunv1.RequestState_REQUEST_STATE_CANCELED || q.GetEndReason() != sandrunv1.RequestEndReason_REQUEST_END_REASON_INTEGRATION_REMOVED {
		t.Fatalf("queued request %v", q)
	}
	if b := w.requestOfJob(t, 1); b.GetState() != sandrunv1.RequestState_REQUEST_STATE_ENDED || b.GetEndReason() != sandrunv1.RequestEndReason_REQUEST_END_REASON_INTEGRATION_REMOVED {
		t.Fatalf("running request %v", b)
	}
	eventually(t, "waiting runner deleted", func() bool {
		return w.runner(t, waiting.GetRunnerId()).GetState() == sandrunv1.RunnerState_RUNNER_STATE_DELETED
	})
	if w.runner(t, r.GetRunnerId()).GetState() != sandrunv1.RunnerState_RUNNER_STATE_BUSY {
		t.Fatal("the busy runner was deleted")
	}
	// No new demand while suspended.
	w.send(t, "workflow_job", job("queued", 501, 3, sandRunLinux, ""))
	if w.requestOfJob(t, 3) != nil {
		t.Fatal("a suspended installation created a request")
	}
	w.gh.SetSuspended(501, false)
	w.send(t, "installation", installationEvent("unsuspend", 501, "acme"))
	w.send(t, "workflow_job", job("queued", 501, 4, sandRunLinux, ""))
	if w.requestOfJob(t, 4) == nil {
		t.Fatal("an unsuspended installation created no request")
	}
	w.send(t, "installation", installationEvent("deleted", 501, "acme"))
	assertInstallationState("deleted", sandrunv1.GitHubInstallationState_GIT_HUB_INSTALLATION_STATE_DELETED)
	if q := w.requestOfJob(t, 4); q.GetState() != sandrunv1.RequestState_REQUEST_STATE_CANCELED {
		t.Fatalf("request %v", q)
	}
	w.send(t, "installation", installationEvent("unsuspend", 501, "acme"))
	assertInstallationState("unsuspend after deletion", sandrunv1.GitHubInstallationState_GIT_HUB_INSTALLATION_STATE_DELETED)
	w.l.GitHub.Wait()
}

// TestWebhookSignature: deliveries without a valid signature get 401 and
// change nothing; oversized and malformed deliveries are rejected.
func TestWebhookSignature(t *testing.T) {
	t.Parallel()
	w := newGHWorld(t, worldOpts{})
	w.link(t, 501, "acme")
	w.createProfile(t, ghProfile("linux", 0))
	body, _ := json.Marshal(job("queued", 501, 1, sandRunLinux, ""))
	headers := w.gh.Headers("workflow_job", "guid-1", body)
	for name, mutate := range map[string]func(h map[string]string){
		"missing":   func(h map[string]string) { delete(h, "X-Hub-Signature-256") },
		"wrong":     func(h map[string]string) { h["X-Hub-Signature-256"] = githubapi.Sign([]byte("another secret"), body) },
		"sha1 only": func(h map[string]string) { delete(h, "X-Hub-Signature-256"); h["X-Hub-Signature"] = "sha1=00" },
		"other body": func(h map[string]string) {
			h["X-Hub-Signature-256"] = githubapi.Sign([]byte(w.gh.WebhookSecret), []byte("{}"))
		},
	} {
		h := map[string]string{}
		for k, v := range headers {
			h[k] = v
		}
		mutate(h)
		if status := w.gh.SendRaw(h, body); status != http.StatusUnauthorized {
			t.Errorf("%s: status %d", name, status)
		}
	}
	if len(w.requests(t)) != 0 {
		t.Fatal("an unsigned delivery created a request")
	}
	if seen := w.webhookCounts(t)[string(webhook.ResultInvalidSignature)]; seen != 4 {
		t.Fatalf("invalid_signature = %d", seen)
	}
	// The unsigned delivery recorded no delivery ID: the signed one with the
	// same ID is processed.
	if status := w.gh.SendRaw(headers, body); status != http.StatusNoContent || len(w.requests(t)) != 1 {
		t.Fatalf("signed delivery: %d", status)
	}
	// One byte over the documented 1 MiB limit; a literal, so that a change of
	// webhook.MaxBodyBytes fails this test instead of moving the fixture.
	big := bytes.Repeat([]byte(" "), 1048576+1)
	if status := w.gh.SendRaw(w.gh.Headers("workflow_job", "guid-2", big), big); status != http.StatusRequestEntityTooLarge {
		t.Fatalf("large body: %d", status)
	}
	noID := w.gh.Headers("workflow_job", "", body)
	if status := w.gh.SendRaw(noID, body); status != http.StatusBadRequest {
		t.Fatalf("no delivery id: %d", status)
	}
	bad := []byte("{not json")
	if status := w.gh.SendRaw(w.gh.Headers("workflow_job", "guid-3", bad), bad); status != http.StatusBadRequest {
		t.Fatalf("bad json: %d", status)
	}
	if strings.Contains(w.env.Logs.String(), `"labels"`) {
		t.Fatal("a webhook body was logged")
	}
}

// TestNotConfigured: without a GitHub App, the RPCs that need GitHub fail
// with failed_precondition and the webhook answers 503.
func TestNotConfigured(t *testing.T) {
	t.Parallel()
	w := newGHWorld(t, worldOpts{unconfigured: true})
	ctx := context.Background()
	_, err := w.env.User(w.org.Admin).GitHub.CreateGitHubInstallUrl(ctx, connect.NewRequest(&sandrunv1.CreateGitHubInstallUrlRequest{OrganizationId: w.org.ID}))
	wantCode(t, "install url", err, connect.CodeFailedPrecondition)
	_, err = w.env.User(w.org.Admin).GitHub.LinkGitHubInstallation(ctx, connect.NewRequest(&sandrunv1.LinkGitHubInstallationRequest{OrganizationId: w.org.ID,
		GithubInstallationId: 1, Code: "c", State: "s"}))
	wantCode(t, "link", err, connect.CodeFailedPrecondition)
	if _, err := w.env.User(w.org.Member).GitHub.ListGitHubInstallations(ctx, connect.NewRequest(&sandrunv1.ListGitHubInstallationsRequest{OrganizationId: w.org.ID})); err != nil {
		t.Fatal(err)
	}
	// Authorization comes first: an outsider gets not_found.
	_, err = w.env.User("mallory").GitHub.CreateGitHubInstallUrl(ctx, connect.NewRequest(&sandrunv1.CreateGitHubInstallUrlRequest{OrganizationId: w.org.ID}))
	wantCode(t, "outsider", err, connect.CodeNotFound)
	body := []byte(`{}`)
	if status := w.gh.SendRaw(w.gh.Headers("workflow_job", "g", body), body); status != http.StatusServiceUnavailable {
		t.Fatalf("webhook: %d", status)
	}
	if w.webhookCounts(t)[string(webhook.ResultNotConfigured)] != 1 {
		t.Fatal("metric")
	}
}

// TestDisabledAppSkipsQueuedProvisioning: a replica without the GitHub App
// neither reserves a runner nor creates a sandbox for a queued request, and
// the request still expires at its maximum queue wait.
func TestDisabledAppSkipsQueuedProvisioning(t *testing.T) {
	t.Parallel()
	w := newGHWorld(t, worldOpts{manualDispatch: true})
	w.link(t, 501, "acme")
	w.createProfile(t, ghProfile("linux", 0))
	const jobID = 9101
	w.send(t, "workflow_job", job("queued", 501, jobID, sandRunLinux, ""))
	if req := w.requestOfJob(t, jobID); req.GetState() != sandrunv1.RequestState_REQUEST_STATE_QUEUED {
		t.Fatalf("job before dispatch: %v", req)
	}
	var disabled layers.Layers
	replica := w.env.NewReplica(t, testenv.WithLayerOptions(layers.Options{OwnSand: w.os}, &disabled))
	if disabled.GitHub.Configured() {
		t.Fatal("the replica has the GitHub App")
	}
	disabled.Engine.Pass(t.Context(), w.org.ID)
	if calls, rows := w.os.Calls("CreateSandbox"), len(w.runners(t)); calls != 0 || rows != 0 {
		t.Fatalf("got %d CreateSandbox calls and %d runner rows with the App disabled", calls, rows)
	}
	if req := w.requestOfJob(t, jobID); req.GetState() != sandrunv1.RequestState_REQUEST_STATE_QUEUED {
		t.Fatalf("job after dispatch: %v", req)
	}
	// Expiry is not held back: advance past the profile's one-hour wait.
	replica.Clock.Advance(time.Hour + time.Minute)
	disabled.Engine.Pass(t.Context(), w.org.ID)
	if req := w.requestOfJob(t, jobID); req.GetState() != sandrunv1.RequestState_REQUEST_STATE_EXPIRED ||
		req.GetEndReason() != sandrunv1.RequestEndReason_REQUEST_END_REASON_MAX_QUEUE_WAIT {
		t.Fatalf("job after the queue wait: %v", req)
	}
	if calls := w.os.Calls("CreateSandbox"); calls != 0 {
		t.Fatalf("got %d CreateSandbox calls after expiry", calls)
	}
}

// TestLinkFlow covers the state, the code exchange and the installation
// checks of LinkGitHubInstallation, the runner group update and the unlink.
func TestLinkFlow(t *testing.T) {
	t.Parallel()
	w := newGHWorld(t, worldOpts{})
	ctx := context.Background()
	admin := w.env.User(w.org.Admin).GitHub
	const (
		noError          = connect.Code(0)
		unknownStateCode = "test-link-flow-unknown-state-code"
		badCode          = "test-link-flow-rejected-oauth-code"
		stateCheckCode   = "oauthcode1"
		personalCode     = "oauthcode2"
		inaccessibleCode = "oauthcode3"
		firstLinkCode    = "oauthcode4"
		duplicateCode    = "oauthcode5"
		crossOrgCode     = "oauthcode6"
		relinkCode       = "oauthcode7"
	)
	type linkAttempt struct {
		label string
		code  string
	}
	var attempts []linkAttempt
	link := func(label string, org testenv.Org, state, code string, id int64, want connect.Code) error {
		t.Helper()
		attempts = append(attempts, linkAttempt{label: label, code: code})
		_, err := w.env.User(org.Admin).GitHub.LinkGitHubInstallation(ctx, connect.NewRequest(&sandrunv1.LinkGitHubInstallationRequest{
			OrganizationId: org.ID, GithubInstallationId: id, Code: code, State: state,
		}))
		wantCode(t, label, err, want)
		return err
	}
	w.gh.AddInstallation(501, "acme", "Organization", "octo")
	w.gh.AddInstallation(502, "octo", "User", "octo")
	w.gh.AddInstallation(503, "other", "Organization", "someone")

	resp, err := admin.CreateGitHubInstallUrl(ctx, connect.NewRequest(&sandrunv1.CreateGitHubInstallUrlRequest{OrganizationId: w.org.ID}))
	if err != nil || !strings.HasPrefix(resp.Msg.GetUrl(), w.gh.Server.URL+"/apps/sandrun-test/installations/new?state=") ||
		resp.Msg.GetExpireTime().AsTime().Sub(w.env.Clock.Now()) != 10*time.Minute {
		t.Fatalf("url %v %v", resp, err)
	}
	link("unknown state", w.org, "nope", unknownStateCode, 501, connect.CodeInvalidArgument)
	// A state of another user (the owner) does not work for the admin.
	ownerState := w.installState(t, w.org.Owner)
	w.gh.AddCode(stateCheckCode, "octo")
	link("state of another user", w.org, ownerState, stateCheckCode, 501, connect.CodeInvalidArgument)
	// Expired after 10 minutes.
	expired := w.installState(t, w.org.Admin)
	w.env.Clock.Advance(11 * time.Minute)
	link("expired state", w.org, expired, stateCheckCode, 501, connect.CodeInvalidArgument)
	// A bad code consumes the state.
	state := w.installState(t, w.org.Admin)
	link("bad code", w.org, state, badCode, 501, connect.CodeInvalidArgument)
	link("used state", w.org, state, stateCheckCode, 501, connect.CodeInvalidArgument)
	// Personal accounts and installations that the user cannot access fail.
	w.gh.AddCode(personalCode, "octo")
	link("personal account", w.org, w.installState(t, w.org.Admin), personalCode, 502, connect.CodeFailedPrecondition)
	w.gh.AddCode(inaccessibleCode, "octo")
	link("not the user's installation", w.org, w.installState(t, w.org.Admin), inaccessibleCode, 503, connect.CodePermissionDenied)
	w.gh.AddCode(firstLinkCode, "octo")
	link("first link", w.org, w.installState(t, w.org.Admin), firstLinkCode, 501, noError)
	w.gh.AddCode(duplicateCode, "octo")
	wantLinkErrorMessage(t, link("linked twice", w.org, w.installState(t, w.org.Admin), duplicateCode, 501, connect.CodeAlreadyExists),
		"the installation is already linked to this organization")

	// Another SandRun organization cannot link the same installation.
	other := w.env.NewOrg("bob")
	st, err := w.env.User(other.Admin).GitHub.CreateGitHubInstallUrl(ctx, connect.NewRequest(&sandrunv1.CreateGitHubInstallUrlRequest{OrganizationId: other.ID}))
	if err != nil {
		t.Fatal(err)
	}
	_, s, _ := strings.Cut(st.Msg.GetUrl(), "?state=")
	w.gh.AddCode(crossOrgCode, "octo")
	wantLinkErrorMessage(t, link("another organization", other, s, crossOrgCode, 501, connect.CodeAlreadyExists),
		"the installation is linked to another SandRun organization")

	list, err := admin.ListGitHubInstallations(ctx, connect.NewRequest(&sandrunv1.ListGitHubInstallationsRequest{OrganizationId: w.org.ID}))
	if err != nil || len(list.Msg.GetInstallations()) != 1 {
		t.Fatalf("list %v %v", list, err)
	}
	inst := list.Msg.GetInstallations()[0]
	groups, err := admin.ListGitHubRunnerGroups(ctx, connect.NewRequest(&sandrunv1.ListGitHubRunnerGroupsRequest{OrganizationId: w.org.ID, InstallationId: inst.GetInstallationId()}))
	if err != nil || len(groups.Msg.GetRunnerGroups()) != 2 || !groups.Msg.GetRunnerGroups()[0].GetIsDefault() {
		t.Fatalf("groups %v %v", groups, err)
	}
	_, err = admin.UpdateGitHubInstallation(ctx, connect.NewRequest(&sandrunv1.UpdateGitHubInstallationRequest{OrganizationId: w.org.ID, InstallationId: inst.GetInstallationId(), GithubRunnerGroupId: 99}))
	wantCode(t, "unknown group", err, connect.CodeInvalidArgument)
	up, err := admin.UpdateGitHubInstallation(ctx, connect.NewRequest(&sandrunv1.UpdateGitHubInstallationRequest{OrganizationId: w.org.ID, InstallationId: inst.GetInstallationId(), GithubRunnerGroupId: 7}))
	if err != nil || up.Msg.GetInstallation().GetGithubRunnerGroupId() != 7 || up.Msg.GetInstallation().GetRunnerGroupName() != "sandrun" {
		t.Fatalf("update %v %v", up, err)
	}

	// New runners register in the selected group; unlink removes the
	// registration of the waiting runner, deletes it and cancels the job.
	w.createProfile(t, ghProfile("linux", 0))
	w.send(t, "workflow_job", job("queued", 501, 1, sandRunLinux, ""))
	eventually(t, "a waiting runner", func() bool { return len(w.runnersIn(t, sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK)) == 1 })
	r := w.runnersIn(t, sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK)[0]
	if reg, _ := w.gh.RunnerByName("sandrun-" + r.GetRunnerId()); reg.RunnerGroupID != 7 {
		t.Fatalf("runner group %d", reg.RunnerGroupID)
	}
	if _, err := admin.UnlinkGitHubInstallation(ctx, connect.NewRequest(&sandrunv1.UnlinkGitHubInstallationRequest{OrganizationId: w.org.ID, InstallationId: inst.GetInstallationId()})); err != nil {
		t.Fatal(err)
	}
	if _, ok := w.gh.RunnerByName("sandrun-" + r.GetRunnerId()); ok {
		t.Fatal("registration not removed")
	}
	if q := w.requestOfJob(t, 1); q.GetState() != sandrunv1.RequestState_REQUEST_STATE_CANCELED || q.GetEndReason() != sandrunv1.RequestEndReason_REQUEST_END_REASON_INTEGRATION_REMOVED {
		t.Fatalf("request %v", q)
	}
	eventually(t, "runner deleted", func() bool {
		return w.runner(t, r.GetRunnerId()).GetState() == sandrunv1.RunnerState_RUNNER_STATE_DELETED
	})
	for action, want := range map[sandrunv1.AuditAction]int{
		sandrunv1.AuditAction_AUDIT_ACTION_GITHUB_INSTALLATION_LINKED:   1,
		sandrunv1.AuditAction_AUDIT_ACTION_GITHUB_INSTALLATION_UPDATED:  1,
		sandrunv1.AuditAction_AUDIT_ACTION_GITHUB_INSTALLATION_UNLINKED: 1,
	} {
		var n int
		if err := w.env.DB.Pool.QueryRow(ctx, "SELECT count(*) FROM audit_events WHERE organization_id = $1 AND action = $2", w.org.ID, int16(action)).Scan(&n); err != nil || n != want {
			t.Errorf("audit %v = %d, %v", action, n, err)
		}
	}
	// After the unlink, the installation can be linked again.
	w.gh.AddCode(relinkCode, "octo")
	link("relink", w.org, w.installState(t, w.org.Admin), relinkCode, 501, noError)
	for _, log := range []struct {
		name string
		text string
	}{
		{name: "control-plane", text: w.env.Logs.String()},
		{name: "GitHub API client", text: w.ghLogs.String()},
	} {
		for _, attempt := range attempts {
			if strings.Contains(log.text, attempt.code) {
				t.Errorf("%s: synthetic OAuth code found in %s log", attempt.label, log.name)
			}
		}
	}
}

// upstreamTimeoutOutcome records what one run of the upstream-timeout fixture
// observed, so that the control case can assert on a failing run.
type upstreamTimeoutOutcome struct {
	err error
	// outerErr is the error of the fixture-local outer deadline after the RPC
	// returned. It is non-nil when the RPC outlived the fixture limit.
	outerErr error
	elapsed  time.Duration
	// reached reports that the fake GitHub handler arrived at its wait.
	reached bool
	// sawCancel reports that the handler saw the cancellation of the request
	// and not the release.
	sawCancel bool
	// handlerExited reports that the handler returned within the cleanup bound.
	handlerExited bool
}

// problem returns why the run does not show a bounded upstream timeout, or nil
// when it does.
func (o upstreamTimeoutOutcome) problem() error {
	switch {
	case o.outerErr != nil:
		return fmt.Errorf("the RPC outlived the fixture limit after %v: %w", o.elapsed, o.outerErr)
	case !o.reached:
		return errors.New("the fake GitHub handler never reached its wait")
	case testenv.Code(o.err) != connect.CodeUnavailable:
		return fmt.Errorf("GitHub client timeout: code %v (%v), want %v", testenv.Code(o.err), o.err, connect.CodeUnavailable)
	case !connect.IsWireError(o.err):
		return fmt.Errorf("expected an RPC response, got %v", o.err)
	case !o.sawCancel:
		return errors.New("the fake GitHub handler did not see the request cancellation")
	case !o.handlerExited:
		return errors.New("the fake GitHub handler did not exit")
	}
	return nil
}

// runUpstreamTimeoutFixture links a GitHub installation against a fake OAuth
// endpoint that never answers, with the given timeout on the GitHub API
// client (zero disables it).
//
// The fixture bounds itself and does not rely on the code under test: the RPC
// runs under an outer deadline of limit, and an independent timer releases the
// fake handler after limit plus a grace period, so a regression of the client
// timeout fails the run in bounded time and leaves no handler behind.
func runUpstreamTimeoutFixture(t *testing.T, clientTimeout, limit time.Duration) upstreamTimeoutOutcome {
	t.Helper()
	const releaseGrace = time.Second
	var (
		reached   atomic.Bool
		sawCancel atomic.Bool
		release   = make(chan struct{})
		exited    = make(chan struct{})
		once      sync.Once
		releaseFn = func() { once.Do(func() { close(release) }) }
	)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/login/oauth/access_token" {
			t.Errorf("unexpected GitHub request %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if err := r.ParseForm(); err != nil {
			t.Errorf("parse OAuth form: %v", err)
			return
		}
		reached.Store(true)
		defer close(exited)
		select {
		case <-r.Context().Done():
			sawCancel.Store(true)
		case <-release:
		}
	}))
	// releaseTimer is armed only after the environment is set up, so that the
	// release is measured from the same point as the outer deadline. Cleanups
	// run on the test goroutine after the test body, so the plain variable is
	// safe here.
	var releaseTimer *time.Timer
	t.Cleanup(func() {
		if releaseTimer != nil {
			releaseTimer.Stop()
		}
		releaseFn()
		upstream.Close()
	})
	fake := githubfake.New(nil)
	t.Cleanup(fake.Server.Close)
	cfg := fake.Config()
	cfg.WebOrigin = upstream.URL
	client := upstream.Client()
	client.Timeout = clientTimeout
	opts := layers.Options{GitHub: github.Options{
		Client:        githubapi.New(cfg, client, slog.New(slog.DiscardHandler), nil),
		WebhookSecret: fake.WebhookSecret,
	}}
	var registered layers.Layers
	env := testenv.New(t, testenv.WithLayerOptions(opts, &registered))
	w := &ghWorld{env: env, org: env.NewOrg("alice")}
	state := w.installState(t, w.org.Admin)

	// Arm the independent release and the outer deadline together, after all
	// setup. The setup creates a database environment and takes an unbounded
	// amount of time when other tests of the package run in parallel; a timer
	// armed before it could release the handler before the RPC even started,
	// or before the outer deadline expired, and the fixture would then measure
	// its own setup instead of the client timeout. The release does not depend
	// on the RPC returning.
	releaseTimer = time.AfterFunc(limit+releaseGrace, releaseFn)
	ctx, cancel := context.WithTimeout(t.Context(), limit)
	defer cancel()
	start := time.Now()
	_, err := env.User(w.org.Admin).GitHub.LinkGitHubInstallation(ctx, connect.NewRequest(&sandrunv1.LinkGitHubInstallationRequest{
		OrganizationId: w.org.ID, GithubInstallationId: 501, Code: "test-code", State: state,
	}))
	out := upstreamTimeoutOutcome{err: err, outerErr: ctx.Err(), elapsed: time.Since(start), reached: reached.Load()}
	// The deadline travels to the server as a timeout, and the server can
	// answer deadline_exceeded a moment before the local context timer
	// publishes ctx.Err() when the process is loaded. A deadline_exceeded
	// reply is the expiry of the outer deadline: the GitHub client timeout
	// maps to unavailable, never to deadline_exceeded.
	if out.outerErr == nil && testenv.Code(err) == connect.CodeDeadlineExceeded {
		out.outerErr = context.DeadlineExceeded
	}
	// When the RPC outlived the limit, release the handler now instead of
	// waiting for the timer, and wait for it to exit within a bound.
	if out.outerErr != nil {
		releaseFn()
	}
	select {
	case <-exited:
		out.handlerExited = true
	case <-time.After(limit + 2*releaseGrace):
	}
	out.sawCancel = sawCancel.Load()
	return out
}

func TestLinkGitHubInstallationUpstreamTimeout(t *testing.T) {
	t.Parallel()
	out := runUpstreamTimeoutFixture(t, 500*time.Millisecond, 5*time.Second)
	if err := out.problem(); err != nil {
		t.Fatal(err)
	}
}

// TestLinkGitHubInstallationUpstreamTimeoutControl proves that the fixture
// detects a regression: with the timeout of the GitHub API client disabled the
// RPC hangs on the unanswered request, and the fixture must report it within
// its own limit and clean up the handler.
func TestLinkGitHubInstallationUpstreamTimeoutControl(t *testing.T) {
	t.Parallel()
	const limit = 2 * time.Second
	out := runUpstreamTimeoutFixture(t, 0, limit)
	if out.problem() == nil {
		t.Fatal("control: the fixture passed without the GitHub client timeout")
	}
	if out.outerErr == nil {
		t.Errorf("control: the outer deadline did not expire (err %v)", out.err)
	}
	if !out.reached {
		t.Error("control: the fake GitHub handler never reached its wait")
	}
	if !out.handlerExited {
		t.Error("control: the fake GitHub handler was not cleaned up")
	}
	if out.elapsed > limit+time.Second {
		t.Errorf("control: the RPC returned after %v, want within about %v", out.elapsed, limit)
	}
}

func TestLinkGitHubInstallationAppID(t *testing.T) {
	t.Parallel()
	w := newGHWorld(t, worldOpts{manualDispatch: true})
	const installationID = 501
	inst := w.gh.AddInstallation(installationID, "acme", "Organization", "octo")
	assertLinkCount := func(t *testing.T, want int) {
		t.Helper()
		var count int
		if err := w.env.DB.Pool.QueryRow(t.Context(), "SELECT count(*) FROM github_installations").Scan(&count); err != nil {
			t.Fatal(err)
		}
		if count != want {
			t.Fatalf("installation rows: got %d, want %d", count, want)
		}
	}

	for _, tc := range []struct {
		name  string
		appID json.RawMessage
	}{
		{name: "absent"},
		{name: "null", appID: json.RawMessage(`null`)},
		{name: "zero", appID: json.RawMessage(`0`)},
		{name: "different", appID: fmt.Appendf(nil, "%d", w.gh.AppID+1)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w.gh.Update(func() { inst.UserInstallationsAppID = &tc.appID })
			client, req := newGitHubLinkAttempt(t, t.Context(), w, w.org, installationID, "app-id-"+tc.name)
			_, err := client.LinkGitHubInstallation(t.Context(), req)
			wantCode(t, "link installation", err, connect.CodePermissionDenied)
			assertLinkCount(t, 0)
		})
	}
	t.Run("matching", func(t *testing.T) {
		linked := w.link(t, installationID, "acme")
		if got := linked.GetGithubInstallationId(); got != installationID {
			t.Fatalf("linked GitHub installation ID: got %d, want %d", got, installationID)
		}
		assertLinkCount(t, 1)
	})
}

func TestLinkGitHubInstallationStateExpiry(t *testing.T) {
	t.Parallel()
	w := newGHWorld(t, worldOpts{manualDispatch: true})
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()

	const code = "test-install-state-expiry-code"
	const invalidState = "invalid state: unknown, expired, already used or created by another user or organization; start the installation again"
	w.gh.AddInstallation(501, "acme", "Organization", "octo")
	w.gh.AddCode(code, "octo")
	link := func(user, state string) error {
		_, err := w.env.User(user).GitHub.LinkGitHubInstallation(ctx, connect.NewRequest(&sandrunv1.LinkGitHubInstallationRequest{
			OrganizationId: w.org.ID, GithubInstallationId: 501, Code: code, State: state,
		}))
		return err
	}
	rejected := func(label string, err error, wantExchanges int) {
		t.Helper()
		wantCode(t, label, err, connect.CodeInvalidArgument)
		wantLinkErrorMessage(t, err, invalidState)
		if got := w.gh.Calls("exchange_oauth_code"); got != wantExchanges {
			t.Fatalf("%s: OAuth exchanges = %d, want %d", label, got, wantExchanges)
		}
	}
	pool := w.env.DB.Pool
	assertStateStored := func(state string) {
		t.Helper()
		hash := sha256.Sum256([]byte(state))
		var exists bool
		if err := pool.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM github_install_states WHERE state_hash = $1)", hash[:]).Scan(&exists); err != nil || !exists {
			t.Fatalf("expired state still stored = %v, error = %v", exists, err)
		}
	}
	beforeExpiry := w.installState(t, w.org.Admin)
	atExpiry := w.installState(t, w.org.Admin)
	w.env.Clock.Advance(10*time.Minute - time.Microsecond)
	rejected("wrong user", link(w.org.Owner, beforeExpiry), 0)
	if err := link(w.org.Admin, beforeExpiry); err != nil {
		t.Fatalf("one microsecond before expiry: %v", err)
	}
	rejected("replay", link(w.org.Admin, beforeExpiry), 1)
	w.env.Clock.Advance(time.Microsecond)
	rejected("at expiry", link(w.org.Admin, atExpiry), 1)
	assertStateStored(atExpiry)

	waiting := w.installState(t, w.org.Admin)
	hash := sha256.Sum256([]byte(waiting))
	observer := newGitHubLockObserver(t, ctx, w)
	// The row lock runs on a dedicated connection, so the waiting link keeps
	// the only application connection when the test URL sets pool_max_conns=1.
	tx := beginGitHubTestBarrier(t, ctx, w, "install state barrier")
	defer rollbackGitHubTestBarrier(t, tx)
	var blocker int32
	if err := tx.QueryRow(ctx, "SELECT pg_backend_pid() FROM github_install_states WHERE state_hash = $1 FOR UPDATE", hash[:]).Scan(&blocker); err != nil {
		t.Fatal(err)
	}
	w.env.Clock.Advance(10*time.Minute - time.Microsecond)
	result := make(chan error, 1)
	go func() { result <- link(w.org.Admin, waiting) }()
	waitForGitHubTestLockMatchingSQL(t, ctx, observer, []int32{blocker}, "%github_install_states%")
	w.env.Clock.Advance(2 * time.Microsecond)
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-result:
		rejected("expired while waiting for row lock", err, 1)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	assertStateStored(waiting)
}

func TestLinkGitHubInstallationContention(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		crossOrg bool
		remove   bool
		message  string
	}{
		{name: "same organization", message: "the installation is already linked to this organization"},
		{name: "different organizations", crossOrg: true, message: "the installation is linked to another SandRun organization"},
		{name: "winning link removed", remove: true, message: "the installation was linked by a concurrent request; start the installation again"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Both links wait at INSERT at the same time, and each holds an
			// application connection while it waits.
			w := newGHWorld(t, worldOpts{manualDispatch: true}, testenv.WithPoolCapacityAtLeast(t, 2))
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			pool := w.env.DB.Pool
			// Stop both requests at INSERT after their lookups found no existing row.
			if _, err := pool.Exec(ctx, `CREATE FUNCTION wait_before_link_insert() RETURNS trigger LANGUAGE plpgsql AS $$
				BEGIN
					PERFORM pg_advisory_xact_lock_shared(1);
					RETURN NEW;
				END $$;
				CREATE TRIGGER wait_before_link_insert BEFORE INSERT ON github_installations
					FOR EACH ROW EXECUTE FUNCTION wait_before_link_insert()`); err != nil {
				t.Fatal(err)
			}
			// Use one dedicated session to hold and observe the barriers without
			// borrowing connections from the server pool.
			barrier, err := pgx.ConnectConfig(ctx, pool.Config().ConnConfig.Copy())
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = barrier.Close(context.Background()) }()
			if _, err := barrier.Exec(ctx, "SELECT pg_advisory_lock(1)"); err != nil {
				t.Fatal(err)
			}
			if tc.remove {
				// Pause the losing statement after PostgreSQL detects the conflict,
				// so a separate transaction can delete the winner before the next read.
				if _, err := pool.Exec(ctx, `CREATE FUNCTION wait_after_link_conflict() RETURNS trigger LANGUAGE plpgsql AS $$
					BEGIN
						IF NOT EXISTS (SELECT 1 FROM inserted) THEN
							PERFORM pg_advisory_xact_lock_shared(2);
						END IF;
						RETURN NULL;
					END $$;
					CREATE TRIGGER wait_after_link_conflict AFTER INSERT ON github_installations
						REFERENCING NEW TABLE AS inserted FOR EACH STATEMENT EXECUTE FUNCTION wait_after_link_conflict()`); err != nil {
					t.Fatal(err)
				}
				if _, err := barrier.Exec(ctx, "SELECT pg_advisory_lock(2)"); err != nil {
					t.Fatal(err)
				}
			}

			const githubID = 501
			w.gh.AddInstallation(githubID, "acme", "Organization", "octo")
			secondOrg := w.org
			if tc.crossOrg {
				secondOrg = w.env.NewOrg("bob")
			}
			type result struct {
				orgID string
				resp  *connect.Response[sandrunv1.LinkGitHubInstallationResponse]
				err   error
			}
			results := make(chan result, 2)
			for i, org := range []testenv.Org{w.org, secondOrg} {
				code := fmt.Sprintf("concurrent-link-%d", i)
				client, req := newGitHubLinkAttempt(t, ctx, w, org, githubID, code)
				go func() {
					resp, err := client.LinkGitHubInstallation(ctx, req)
					results <- result{org.ID, resp, err}
				}()
			}
			waitForLinkInsert(t, ctx, barrier, 2)
			if _, err := barrier.Exec(ctx, "SELECT pg_advisory_unlock(1)"); err != nil {
				t.Fatal(err)
			}

			if tc.remove {
				waitForLinkInsert(t, ctx, barrier, 1)
				tag, err := barrier.Exec(ctx, "DELETE FROM github_installations WHERE github_installation_id = $1", githubID)
				if err != nil || tag.RowsAffected() != 1 {
					t.Fatalf("delete winning link: rows %d, error %v", tag.RowsAffected(), err)
				}
				if _, err := barrier.Exec(ctx, "SELECT pg_advisory_unlock(2)"); err != nil {
					t.Fatal(err)
				}
			}

			var winner *sandrunv1.GitHubInstallation
			var conflicts int
			for range 2 {
				select {
				case got := <-results:
					if got.err != nil {
						wantCode(t, "contending link", got.err, connect.CodeAlreadyExists)
						wantLinkErrorMessage(t, got.err, tc.message)
						conflicts++
						continue
					}
					winner = got.resp.Msg.GetInstallation()
					if winner.GetOrganizationId() != got.orgID || winner.GetGithubInstallationId() != githubID {
						t.Fatalf("link response has incorrect ownership: %v", winner)
					}
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				}
			}
			if winner == nil || conflicts != 1 {
				t.Fatalf("expected one successful link and one conflict, got winner %v and %d conflicts", winner, conflicts)
			}

			wantRows := 1
			if tc.remove {
				wantRows = 0
			}
			var rows, matching int
			if err := pool.QueryRow(ctx, `SELECT count(*),
				count(*) FILTER (WHERE installation_id = $1 AND organization_id = $2)
				FROM github_installations WHERE github_installation_id = $3`,
				winner.GetInstallationId(), winner.GetOrganizationId(), githubID).Scan(&rows, &matching); err != nil {
				t.Fatal(err)
			}
			if rows != wantRows || matching != wantRows {
				t.Fatalf("installation rows: got %d (%d match winner), want %d matching winner", rows, matching, wantRows)
			}
			assertLinkAudit(t, ctx, w, winner)
		})
	}
}

func TestLinkGitHubInstallationUnrelatedUniqueViolation(t *testing.T) {
	t.Parallel()
	w := newGHWorld(t, worldOpts{manualDispatch: true})
	ctx := t.Context()
	first := w.link(t, 501, "acme")
	if _, err := w.env.DB.Pool.Exec(ctx, "ALTER TABLE github_installations ADD UNIQUE (github_account_login)"); err != nil {
		t.Fatal(err)
	}
	w.gh.AddInstallation(502, "acme", "Organization", "octo")
	client, req := newGitHubLinkAttempt(t, ctx, w, w.org, 502, "unrelated-conflict")
	_, err := client.LinkGitHubInstallation(ctx, req)
	wantCode(t, "unrelated unique violation", err, connect.CodeInternal)
	wantLinkErrorMessage(t, err, "internal error")
	var rows int
	if err := w.env.DB.Pool.QueryRow(ctx, "SELECT count(*) FROM github_installations").Scan(&rows); err != nil || rows != 1 {
		t.Fatalf("installation rows: got %d, want 1 (%v)", rows, err)
	}
	assertLinkAudit(t, ctx, w, first)
}

func newGitHubLinkAttempt(t *testing.T, ctx context.Context, w *ghWorld, org testenv.Org, id int64, code string) (githubClients, *connect.Request[sandrunv1.LinkGitHubInstallationRequest]) {
	t.Helper()
	client := w.env.User(org.Admin).GitHub
	resp, err := client.CreateGitHubInstallUrl(ctx, connect.NewRequest(&sandrunv1.CreateGitHubInstallUrlRequest{OrganizationId: org.ID}))
	if err != nil {
		t.Fatal(err)
	}
	_, state, ok := strings.Cut(resp.Msg.GetUrl(), "?state=")
	if !ok || state == "" {
		t.Fatal("install URL missing state")
	}
	w.gh.AddCode(code, "octo")
	return client, connect.NewRequest(&sandrunv1.LinkGitHubInstallationRequest{
		OrganizationId: org.ID, GithubInstallationId: id, Code: code, State: state,
	})
}

func waitForLinkInsert(t *testing.T, ctx context.Context, barrier *pgx.Conn, want int) {
	t.Helper()
	pid := barrier.PgConn().PID()
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
	for {
		var waiting int
		if err := barrier.QueryRow(ctx, `SELECT count(*) FROM pg_stat_activity
			WHERE datname = current_database() AND wait_event_type = 'Lock' AND wait_event = 'advisory'
				AND starts_with(query, 'INSERT INTO github_installations ') AND $1 = ANY(pg_blocking_pids(pid))`, pid).Scan(&waiting); err != nil {
			t.Fatalf("observe link insert barrier: %v", err)
		}
		if waiting == want {
			return
		}
		select {
		case <-ctx.Done():
			t.Fatalf("wait for link insert barrier: got %d blocked requests, want %d (%v)", waiting, want, ctx.Err())
		case <-ticker.C:
		}
	}
}

func assertLinkAudit(t *testing.T, ctx context.Context, w *ghWorld, winner *sandrunv1.GitHubInstallation) {
	t.Helper()
	var count, matching int
	if err := w.env.DB.Pool.QueryRow(ctx, `SELECT count(*),
		count(*) FILTER (WHERE organization_id = $2 AND target_id = $3)
		FROM audit_events WHERE action = $1`,
		int16(sandrunv1.AuditAction_AUDIT_ACTION_GITHUB_INSTALLATION_LINKED), winner.GetOrganizationId(), winner.GetInstallationId()).Scan(&count, &matching); err != nil {
		t.Fatal(err)
	}
	if count != 1 || matching != 1 {
		t.Fatalf("successful link audit events: got %d (%d match winner), want 1 matching event", count, matching)
	}
}

func wantLinkErrorMessage(t *testing.T, err error, want string) {
	t.Helper()
	var rpcErr *connect.Error
	if !errors.As(err, &rpcErr) || rpcErr.Message() != want {
		t.Fatalf("got %v, want message %q", err, want)
	}
}

func TestLinkFlowSuspension(t *testing.T) {
	t.Parallel()
	w := newGHWorld(t, worldOpts{})
	admin := w.env.User(w.org.Admin).GitHub
	const activeID, suspendedID = 501, 502
	w.gh.AddInstallation(activeID, "active", "Organization", "octo")
	w.gh.AddInstallation(suspendedID, "acme", "Organization", "octo")
	link := func(id int64, code string) (*connect.Response[sandrunv1.LinkGitHubInstallationResponse], error) {
		w.gh.AddCode(code, "octo")
		return admin.LinkGitHubInstallation(t.Context(), connect.NewRequest(&sandrunv1.LinkGitHubInstallationRequest{
			OrganizationId: w.org.ID, GithubInstallationId: id, Code: code, State: w.installState(t, w.org.Admin),
		}))
	}
	wantCalls := func(tokens, groups int) {
		t.Helper()
		if got := w.gh.Calls("create_installation_token"); got != tokens {
			t.Errorf("installation token requests = %d, want %d", got, tokens)
		}
		if got := w.gh.Calls("list_runner_groups"); got != groups {
			t.Errorf("runner group requests = %d, want %d", got, groups)
		}
	}
	wantLinked := func(id int64, code string) {
		t.Helper()
		resp, err := link(id, code)
		if err != nil {
			t.Fatalf("link installation %d: %v", id, err)
		}
		inst := resp.Msg.GetInstallation()
		if inst.GetGithubInstallationId() != id || inst.GetState() != sandrunv1.GitHubInstallationState_GIT_HUB_INSTALLATION_STATE_ACTIVE ||
			inst.GetGithubRunnerGroupId() != 1 {
			t.Fatalf("linked installation = %v, want installation %d active with the default runner group", inst, id)
		}
	}

	wantLinked(activeID, "active-code")
	wantCalls(1, 1)

	w.gh.SetSuspended(suspendedID, true)
	_, err := link(suspendedID, "suspended-code")
	wantCode(t, "suspended installation", err, connect.CodeFailedPrecondition)
	var connectErr *connect.Error
	if !errors.As(err, &connectErr) || connectErr.Message() != "the installation is suspended in GitHub; unsuspend it first" {
		t.Fatalf("suspended installation error = %v", err)
	}
	wantCalls(1, 1)

	w.gh.SetSuspended(suspendedID, false)
	wantLinked(suspendedID, "unsuspended-code")
	wantCalls(2, 2)
}

func TestLinkFlowOrganizationRecovery(t *testing.T) {
	t.Parallel()
	w := newGHWorld(t, worldOpts{})
	issuer := w.env.NewOrg("issuer")
	w.env.Join(issuer.ID, issuer.Owner, w.org.Admin, sandrunv1.Role_ROLE_ADMIN)
	client := w.env.User(w.org.Admin).GitHub
	ctx := t.Context()
	w.gh.AddInstallation(501, "recovery", "Organization", "octo")
	w.gh.AddCode("recovery-code", "octo")
	w.gh.AddInstallation(502, "concurrent", "Organization", "octo")
	w.gh.AddCode("concurrent-code", "octo")

	issue := func(user string) string {
		t.Helper()
		res, err := w.env.User(user).GitHub.CreateGitHubInstallUrl(ctx, connect.NewRequest(&sandrunv1.CreateGitHubInstallUrlRequest{OrganizationId: issuer.ID}))
		if err != nil {
			t.Fatal(err)
		}
		_, state, _ := strings.Cut(res.Msg.GetUrl(), "?state=")
		return state
	}
	link := func(orgID, state, code string, installationID int64) error {
		_, err := client.LinkGitHubInstallation(ctx, connect.NewRequest(&sandrunv1.LinkGitHubInstallationRequest{
			OrganizationId: orgID, GithubInstallationId: installationID, Code: code, State: state,
		}))
		return err
	}
	assertFailure := func(label string, err error, mismatch bool) {
		t.Helper()
		wantCode(t, label, err, connect.CodeInvalidArgument)
		var failure *connect.Error
		if !errors.As(err, &failure) {
			t.Fatalf("%s: expected a Connect error", label)
		}
		details := failure.Details()
		if !mismatch {
			if len(details) != 0 {
				t.Fatalf("%s: received %d details for terminal state", label, len(details))
			}
			return
		}
		if len(details) != 1 || len(details[0].Bytes()) != 0 {
			t.Fatalf("%s: expected one empty mismatch detail", label)
		}
		value, err := details[0].Value()
		if _, ok := value.(*sandrunv1.GitHubInstallOrganizationMismatch); err != nil || !ok {
			t.Fatalf("%s: expected mismatch detail, got %T (%v)", label, value, err)
		}
	}
	list := func(orgID string) []*sandrunv1.GitHubInstallation {
		t.Helper()
		res, err := client.ListGitHubInstallations(ctx, connect.NewRequest(&sandrunv1.ListGitHubInstallationsRequest{OrganizationId: orgID}))
		if err != nil {
			t.Fatal(err)
		}
		return res.Msg.GetInstallations()
	}
	assertExchanges := func(want int) {
		t.Helper()
		if got := w.gh.Calls("exchange_oauth_code"); got != want {
			t.Fatalf("GitHub code exchanges = %d, want %d", got, want)
		}
	}

	expired := issue(w.org.Admin)
	w.env.Clock.Advance(10 * time.Minute)
	state := issue(w.org.Admin)
	assertFailure("unknown state", link(w.org.ID, "unknown", "recovery-code", 501), false)
	assertFailure("expired state", link(w.org.ID, expired, "recovery-code", 501), false)
	assertFailure("other user's state", link(w.org.ID, issue(issuer.Owner), "recovery-code", 501), false)
	assertFailure("wrong organization", link(w.org.ID, state, "recovery-code", 501), true)
	assertExchanges(0)
	if len(list(w.org.ID)) != 0 || len(list(issuer.ID)) != 0 {
		t.Fatal("the wrong organization choice created a link")
	}

	wantCode(t, "correct organization", link(issuer.ID, state, "recovery-code", 501), 0)
	assertFailure("replay in wrong organization", link(w.org.ID, state, "recovery-code", 501), false)
	assertExchanges(1)
	linked := list(issuer.ID)
	if len(linked) != 1 || linked[0].GetGithubInstallationId() != 501 || len(list(w.org.ID)) != 0 {
		t.Fatal("the corrected choice did not link only the issuing organization")
	}

	concurrentState := issue(w.org.Admin)
	start := make(chan struct{})
	results := make(chan error, 2)
	for range 2 {
		go func() {
			<-start
			results <- link(issuer.ID, concurrentState, "concurrent-code", 502)
		}()
	}
	close(start)
	first, second := <-results, <-results
	if first != nil {
		first, second = second, first
	}
	wantCode(t, "winning concurrent request", first, 0)
	assertFailure("losing concurrent request", second, false)
	assertExchanges(2)
	if len(list(issuer.ID)) != 2 {
		t.Fatal("the concurrent attempts did not create exactly one additional link")
	}

	postExchangeFailure := issue(w.org.Admin)
	assertFailure("bad code after consumption", link(issuer.ID, postExchangeFailure, "rejected-code", 501), false)
	assertFailure("wrong organization after code rejection", link(w.org.ID, postExchangeFailure, "recovery-code", 501), false)
	assertExchanges(3)

	// Refill the per-user limit for the membership change scenario.
	w.env.Clock.Advance(time.Minute)
	revoked := issue(w.org.Admin)
	_, err := w.env.User(issuer.Owner).Member.UpdateMemberRole(ctx, connect.NewRequest(&sandrunv1.UpdateMemberRoleRequest{
		OrganizationId: issuer.ID, UserId: w.org.Admin, Role: sandrunv1.Role_ROLE_MEMBER,
	}))
	if err != nil {
		t.Fatal(err)
	}
	assertFailure("issuer access lost", link(w.org.ID, revoked, "recovery-code", 501), false)
	assertExchanges(3)
}

func TestUpdateGitHubInstallationAfterLifecycleChange(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		action    string
		wantCode  connect.Code
		wantState sandrunv1.GitHubInstallationState
	}{
		{"suspend", connect.CodeFailedPrecondition, sandrunv1.GitHubInstallationState_GIT_HUB_INSTALLATION_STATE_SUSPENDED},
		{"deleted", connect.CodeFailedPrecondition, sandrunv1.GitHubInstallationState_GIT_HUB_INSTALLATION_STATE_DELETED},
		{"unlink", connect.CodeNotFound, sandrunv1.GitHubInstallationState_GIT_HUB_INSTALLATION_STATE_UNSPECIFIED},
	} {
		t.Run(tc.action, func(t *testing.T) {
			w := newGHWorld(t, worldOpts{})
			inst := w.link(t, 501, "acme")
			admin := w.env.User(w.org.Admin).GitHub
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()

			entered, release := make(chan struct{}), make(chan struct{})
			w.gh.Update(func() {
				w.gh.RunnerGroupsGate = func() {
					close(entered)
					select {
					case <-release:
					case <-ctx.Done():
					}
				}
			})
			result := make(chan error, 1)
			go func() {
				_, err := admin.UpdateGitHubInstallation(ctx, connect.NewRequest(&sandrunv1.UpdateGitHubInstallationRequest{
					OrganizationId: w.org.ID, InstallationId: inst.GetInstallationId(), GithubRunnerGroupId: 7,
				}))
				result <- err
			}()
			select {
			case <-entered:
			case err := <-result:
				t.Fatalf("update returned before the GitHub group listing: %v", err)
			case <-ctx.Done():
				t.Fatal("update did not reach the GitHub group listing")
			}
			if tc.action == "unlink" {
				if _, err := admin.UnlinkGitHubInstallation(ctx, connect.NewRequest(&sandrunv1.UnlinkGitHubInstallationRequest{
					OrganizationId: w.org.ID, InstallationId: inst.GetInstallationId(),
				})); err != nil {
					t.Fatal(err)
				}
			} else {
				if tc.action == "suspend" {
					w.gh.SetSuspended(501, true)
				}
				w.send(t, "installation", installationEvent(tc.action, 501, "acme"))
				if tc.action == "suspend" {
					// Restore GitHub before it answers the group listing.
					// SandRun still has a suspended link until the unsuspend delivery.
					w.gh.SetSuspended(501, false)
				}
			}
			close(release)
			wantCode(t, "update after "+tc.action, <-result, tc.wantCode)

			if tc.action == "unlink" {
				if installationPresent(t, w, inst.GetInstallationId()) {
					t.Fatal("unlinked installation still exists")
				}
			} else {
				var state int16
				var groupID int64
				var groupName string
				err := w.env.DB.Pool.QueryRow(ctx, `SELECT state, github_runner_group_id, runner_group_name
					FROM github_installations WHERE installation_id = $1`, inst.GetInstallationId()).Scan(&state, &groupID, &groupName)
				if err != nil {
					t.Fatal(err)
				}
				if state != int16(tc.wantState) || groupID != inst.GetGithubRunnerGroupId() || groupName != inst.GetRunnerGroupName() {
					t.Fatalf("installation after %s has state %d and group %d (%q)", tc.action, state, groupID, groupName)
				}
			}
			var count int
			if err := w.env.DB.Pool.QueryRow(ctx, "SELECT count(*) FROM audit_events WHERE organization_id = $1 AND action = $2",
				w.org.ID, int16(sandrunv1.AuditAction_AUDIT_ACTION_GITHUB_INSTALLATION_UPDATED)).Scan(&count); err != nil || count != 0 {
				t.Fatalf("update audit count = %d, err = %v", count, err)
			}
		})
	}
}

// TestAuthz: installation management needs owner or admin; members read
// the links; personal API keys and outsiders get nothing.
func TestAuthz(t *testing.T) {
	t.Parallel()
	w := newGHWorld(t, worldOpts{})
	inst := w.link(t, 501, "acme")
	ctx := context.Background()
	_, apiKey := w.env.NewAPIKey(w.org.ID, w.org.Member)
	type call func(c githubClients) error
	cases := map[string]call{
		"CreateGitHubInstallUrl": func(c githubClients) error {
			_, err := c.CreateGitHubInstallUrl(ctx, connect.NewRequest(&sandrunv1.CreateGitHubInstallUrlRequest{OrganizationId: w.org.ID}))
			return err
		},
		"LinkGitHubInstallation": func(c githubClients) error {
			_, err := c.LinkGitHubInstallation(ctx, connect.NewRequest(&sandrunv1.LinkGitHubInstallationRequest{OrganizationId: w.org.ID, GithubInstallationId: 1, Code: "x", State: "y"}))
			return err
		},
		"ListGitHubRunnerGroups": func(c githubClients) error {
			_, err := c.ListGitHubRunnerGroups(ctx, connect.NewRequest(&sandrunv1.ListGitHubRunnerGroupsRequest{OrganizationId: w.org.ID, InstallationId: inst.GetInstallationId()}))
			return err
		},
		"UpdateGitHubInstallation": func(c githubClients) error {
			_, err := c.UpdateGitHubInstallation(ctx, connect.NewRequest(&sandrunv1.UpdateGitHubInstallationRequest{OrganizationId: w.org.ID, InstallationId: inst.GetInstallationId(), GithubRunnerGroupId: 1}))
			return err
		},
		"UnlinkGitHubInstallation": func(c githubClients) error {
			_, err := c.UnlinkGitHubInstallation(ctx, connect.NewRequest(&sandrunv1.UnlinkGitHubInstallationRequest{OrganizationId: w.org.ID, InstallationId: "01900000-0000-7000-8000-000000000000"}))
			return err
		},
	}
	for name, fn := range cases {
		wantCode(t, name+" member", fn(w.env.User(w.org.Member).GitHub), connect.CodePermissionDenied)
		wantCode(t, name+" api key", fn(w.env.Bearer(apiKey).GitHub), connect.CodePermissionDenied)
		wantCode(t, name+" outsider", fn(w.env.User("mallory").GitHub), connect.CodeNotFound)
		if name != "LinkGitHubInstallation" && name != "UnlinkGitHubInstallation" {
			if err := fn(w.env.User(w.org.Owner).GitHub); err != nil {
				t.Errorf("%s owner: %v", name, err)
			}
		}
	}
	list := func(c githubClients) error {
		_, err := c.ListGitHubInstallations(ctx, connect.NewRequest(&sandrunv1.ListGitHubInstallationsRequest{OrganizationId: w.org.ID}))
		return err
	}
	if err := list(w.env.User(w.org.Member).GitHub); err != nil {
		t.Fatal(err)
	}
	wantCode(t, "list api key", list(w.env.Bearer(apiKey).GitHub), connect.CodePermissionDenied)
	wantCode(t, "list outsider", list(w.env.User("mallory").GitHub), connect.CodeNotFound)
	wantCode(t, "unlink unknown", cases["UnlinkGitHubInstallation"](w.env.User(w.org.Owner).GitHub), connect.CodeNotFound)
}

// TestOrganizationDeletion: deleting the organization removes the GitHub
// registrations of its runners before the sandboxes go, and the links with
// the organization.
func TestOrganizationDeletion(t *testing.T) {
	t.Parallel()
	w := newGHWorld(t, worldOpts{})
	w.link(t, 501, "acme")
	w.createProfile(t, ghProfile("linux", 0))
	w.send(t, "workflow_job", job("queued", 501, 1, sandRunLinux, ""))
	eventually(t, "a waiting runner", func() bool { return len(w.runnersIn(t, sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK)) == 1 })
	r := w.runnersIn(t, sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK)[0]
	runnerName := "sandrun-" + r.GetRunnerId()
	sandboxID := r.GetOwnsandSandboxId()
	if _, registered := w.gh.RunnerByName(runnerName); !registered {
		t.Fatalf("runner %s has no GitHub registration before organization deletion", runnerName)
	}

	var sawSandboxDelete, registrationPresentAtDelete atomic.Bool
	w.os.SetDeleteRequestHook(func(_ context.Context, id string) error {
		if id == sandboxID {
			if _, registered := w.gh.RunnerByName(runnerName); registered {
				registrationPresentAtDelete.Store(true)
			}
			sawSandboxDelete.Store(true)
		}
		return nil
	})
	if _, err := w.env.User(w.org.Owner).Organization.DeleteOrganization(context.Background(), connect.NewRequest(&sandrunv1.DeleteOrganizationRequest{OrganizationId: w.org.ID})); err != nil {
		t.Fatal(err)
	}
	if !sawSandboxDelete.Load() {
		t.Fatalf("no OwnSand delete call for sandbox %s", sandboxID)
	}
	if registrationPresentAtDelete.Load() {
		t.Fatalf("GitHub runner %s was still registered when OwnSand received the delete call for sandbox %s", runnerName, sandboxID)
	}
	if _, ok := w.gh.RunnerByName(runnerName); ok {
		t.Fatal("registration not removed")
	}
	var n int
	if err := w.env.DB.Pool.QueryRow(context.Background(), "SELECT count(*) FROM github_installations").Scan(&n); err != nil || n != 0 {
		t.Fatalf("%d links left, %v", n, err)
	}
	// Deliveries of the installation are ignored now: the delivery is recorded
	// as ignored, not processed.
	before := w.webhookCounts(t)
	w.send(t, "workflow_job", job("queued", 501, 2, sandRunLinux, ""))
	after := w.webhookCounts(t)
	if got := after[string(webhook.ResultIgnored)] - before[string(webhook.ResultIgnored)]; got != 1 {
		t.Fatalf("ignored deliveries grew by %d after the organization was deleted, want 1", got)
	}
	if got := after[string(webhook.ResultProcessed)] - before[string(webhook.ResultProcessed)]; got != 0 {
		t.Fatalf("processed deliveries grew by %d after the organization was deleted, want 0", got)
	}
}

// TestRepeatedInProgressIgnoresRunningRequestWithoutRunnerLock: a repeated
// in_progress delivery (new delivery ID) for a RUNNING request returns 204 and
// records its delivery while another transaction holds the bound runner row
// lock. Teardown locks the runner before the request, so the delivery must not
// wait on the runner while it holds the request lock. The completed event
// still ends the request.
func TestRepeatedInProgressIgnoresRunningRequestWithoutRunnerLock(t *testing.T) {
	t.Parallel()
	w := newGHWorld(t, worldOpts{})
	w.link(t, 501, "acme")
	w.createProfile(t, ghProfile("linux", 0))
	w.send(t, "workflow_job", job("queued", 501, 1, sandRunLinux, ""))
	eventually(t, "a waiting runner", func() bool { return len(w.runnersIn(t, sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK)) == 1 })
	r := w.runnersIn(t, sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK)[0]
	name := "sandrun-" + r.GetRunnerId()
	w.send(t, "workflow_job", job("in_progress", 501, 1, sandRunLinux, name))
	if req := w.requestOfJob(t, 1); req == nil || req.GetState() != sandrunv1.RequestState_REQUEST_STATE_RUNNING {
		t.Fatalf("request %v", req)
	}

	ctx := t.Context()
	// The barrier and the observer run on their own connections, so a
	// pool_max_conns=1 test URL leaves the only application connection to the
	// delivery under test.
	observer := newGitHubLockObserver(t, ctx, w)
	lockTx := beginGitHubTestBarrier(t, ctx, w, "runner barrier")
	defer rollbackGitHubTestBarrier(t, lockTx)
	var lockPID int32
	if err := lockTx.QueryRow(ctx, "SELECT pg_backend_pid()").Scan(&lockPID); err != nil {
		t.Fatal(err)
	}
	if _, err := lockTx.Exec(ctx, "SELECT 1 FROM runners WHERE runner_id = $1 FOR UPDATE", r.GetRunnerId()); err != nil {
		t.Fatal(err)
	}

	repeated := job("in_progress", 501, 1, sandRunLinux, name)
	body, _ := json.Marshal(repeated)
	guid := "repeated-in-progress-delivery"
	status := make(chan int, 1)
	go func() { status <- w.gh.SendRaw(w.gh.Headers("workflow_job", guid, body), body) }()
	select {
	case got := <-status:
		if got != http.StatusNoContent {
			t.Fatalf("repeated in_progress: status %d", got)
		}
	case <-time.After(10 * time.Second):
		pid, query := waitForGitHubTestLockMatchingSQL(t, ctx, observer, []int32{lockPID}, "%")
		t.Fatalf("repeated in_progress waits on the runner lock held by backend %d: backend %d runs %s", lockPID, pid, query)
	}
	var n int
	if err := w.env.DB.Pool.QueryRow(ctx, "SELECT count(*) FROM webhook_deliveries WHERE delivery_id = $1", guid).Scan(&n); err != nil || n != 1 {
		t.Fatalf("delivery rows %d, err %v", n, err)
	}
	if err := lockTx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	if req := w.requestOfJob(t, 1); req.GetState() != sandrunv1.RequestState_REQUEST_STATE_RUNNING || req.GetRunnerId() != r.GetRunnerId() {
		t.Fatalf("request %v", req)
	}
	w.send(t, "workflow_job", job("completed", 501, 1, sandRunLinux, name))
	if req := w.requestOfJob(t, 1); req.GetState() != sandrunv1.RequestState_REQUEST_STATE_ENDED ||
		req.GetEndReason() != sandrunv1.RequestEndReason_REQUEST_END_REASON_COMPLETED {
		t.Fatalf("request %v, want completed", req)
	}
}

// TestInProgressBindingChecksForFreshRequests: the first in_progress still
// creates a request whose queued delivery was lost, and a runner of another
// profile leaves the request queued.
func TestInProgressBindingChecksForFreshRequests(t *testing.T) {
	t.Parallel()
	w := newGHWorld(t, worldOpts{})
	w.link(t, 501, "acme")
	w.createProfile(t, ghProfile("linux", 1))
	eventually(t, "a warm runner", func() bool { return len(w.runnersIn(t, sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK)) == 1 })
	r := w.runnersIn(t, sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK)[0]
	// The queued delivery of job 2 is lost.
	w.send(t, "workflow_job", job("in_progress", 501, 2, sandRunLinux, "sandrun-"+r.GetRunnerId()))
	if req := w.requestOfJob(t, 2); req == nil || req.GetState() != sandrunv1.RequestState_REQUEST_STATE_RUNNING || req.GetRunnerId() != r.GetRunnerId() {
		t.Fatalf("request %v", req)
	}
	// A job that names a runner that is not a SandRun runner stays queued.
	w.send(t, "workflow_job", job("queued", 501, 3, sandRunLinux, ""))
	w.send(t, "workflow_job", job("in_progress", 501, 3, sandRunLinux, "other-runner"))
	if req := w.requestOfJob(t, 3); req == nil || req.GetState() != sandrunv1.RequestState_REQUEST_STATE_QUEUED || req.GetRunnerId() != "" {
		t.Fatalf("request %v", req)
	}
}

// TestRunnerGroupSwitchStopsOldGroupCoverage proves that a waiting runner
// registered under the former runner group no longer covers a queued job
// after UpdateGitHubInstallation switches the group, and that the runner is
// neither removed nor registered again.
func TestRunnerGroupSwitchStopsOldGroupCoverage(t *testing.T) {
	t.Parallel()
	w := newGHWorld(t, worldOpts{})
	inst := w.link(t, 501, "acme")
	w.createProfile(t, ghProfile("linux", 0))
	w.send(t, "workflow_job", job("queued", 501, 1, sandRunLinux, ""))
	eventually(t, "the old-group runner", func() bool { return len(w.runnersIn(t, sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK)) == 1 })
	old := w.runnersIn(t, sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK)[0]
	if reg, _ := w.gh.RunnerByName("sandrun-" + old.GetRunnerId()); reg.RunnerGroupID != 1 {
		t.Fatalf("old runner group %d", reg.RunnerGroupID)
	}

	if _, err := w.env.User(w.org.Admin).GitHub.UpdateGitHubInstallation(t.Context(), connect.NewRequest(&sandrunv1.UpdateGitHubInstallationRequest{
		OrganizationId: w.org.ID, InstallationId: inst.GetInstallationId(), GithubRunnerGroupId: 7})); err != nil {
		t.Fatal(err)
	}
	// The next job reaches the dispatcher. The old-group runner covers
	// neither job, so the pool needs a new-group runner for each of them.
	w.send(t, "workflow_job", job("queued", 501, 2, sandRunLinux, ""))
	eventually(t, "a new-group runner for each job", func() bool {
		n := 0
		for _, r := range w.runnersIn(t, sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK) {
			if reg, ok := w.gh.RunnerByName("sandrun-" + r.GetRunnerId()); ok && reg.RunnerGroupID == 7 {
				n++
			}
		}
		return n == 2
	})
	if r := w.runner(t, old.GetRunnerId()); r.GetState() != sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK {
		t.Fatalf("the old-group runner was changed: %v", r)
	}
	if _, ok := w.gh.RunnerByName("sandrun-" + old.GetRunnerId()); !ok {
		t.Fatal("the old-group registration was removed")
	}
}

// warningLines returns the warning and error records of a captured JSON log.
func warningLines(logs string) string {
	var out []string
	for line := range strings.Lines(logs) {
		if strings.Contains(line, `"level":"WARN"`) || strings.Contains(line, `"level":"ERROR"`) {
			out = append(out, strings.TrimSpace(line))
		}
	}
	return strings.Join(out, "\n")
}

// TestLinkGitHubInstallationOrganizationAdmin checks that visibility of an
// installation alone creates no link. GitHub must also confirm that the user
// has admin access to the organization.
func TestLinkGitHubInstallationOrganizationAdmin(t *testing.T) {
	t.Parallel()
	w := newGHWorld(t, worldOpts{manualDispatch: true})
	const installationID = 501
	inst := w.gh.AddInstallation(installationID, "acme", "Organization", "octo")
	assertCounts := func(t *testing.T, want int) {
		t.Helper()
		var links, audits int
		if err := w.env.DB.Pool.QueryRow(t.Context(), `SELECT
			(SELECT count(*) FROM github_installations),
			(SELECT count(*) FROM audit_events WHERE action = $1)`,
			int16(sandrunv1.AuditAction_AUDIT_ACTION_GITHUB_INSTALLATION_LINKED)).Scan(&links, &audits); err != nil {
			t.Fatal(err)
		}
		if links != want || audits != want {
			t.Fatalf("got %d installation links and %d link audit events, want %d of each", links, audits, want)
		}
	}

	for _, tc := range []struct {
		name      string
		nonAdmins []string
		retry     bool
		status    int
		headers   http.Header
		message   string
		want      connect.Code
	}{
		{name: "visibility only", nonAdmins: []string{"octo"}, retry: true, want: connect.CodePermissionDenied},
		{name: "organization not found", status: http.StatusNotFound, want: connect.CodePermissionDenied},
		{name: "primary rate limit", status: http.StatusForbidden, headers: http.Header{"X-Ratelimit-Remaining": {"0"}}, want: connect.CodeUnavailable},
		{name: "secondary rate limit", status: http.StatusForbidden, message: "You have exceeded a secondary rate limit.", want: connect.CodeUnavailable},
		{name: "unclassified refusal", status: http.StatusForbidden, message: strings.Repeat("x", 16<<10), want: connect.CodeUnavailable},
		{name: "too many requests", status: http.StatusTooManyRequests, want: connect.CodeUnavailable},
		{name: "rejected token", status: http.StatusUnauthorized, want: connect.CodeUnavailable},
		{name: "server error", status: http.StatusBadGateway, want: connect.CodeUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w.gh.Update(func() {
				inst.NonAdmins = tc.nonAdmins
				w.gh.FailAdminCheck, w.gh.AdminCheckErrorHeaders, w.gh.AdminCheckErrorMessage = tc.status, tc.headers, tc.message
			})
			ctx := t.Context()
			code := "admin-check-" + tc.name
			client, req := newGitHubLinkAttempt(t, ctx, w, w.org, installationID, code)
			checks := w.gh.Calls("check_organization_admin")
			_, err := client.LinkGitHubInstallation(ctx, req)
			wantCode(t, "link installation", err, tc.want)
			if got := w.gh.Calls("check_organization_admin"); got != checks+1 {
				t.Fatalf("administrator checks: got %d, want %d", got, checks+1)
			}
			if tc.retry {
				const freshCode = "admin-check-retry-with-used-state"
				w.gh.AddCode(freshCode, "octo")
				_, err := client.LinkGitHubInstallation(ctx, connect.NewRequest(&sandrunv1.LinkGitHubInstallationRequest{
					OrganizationId: w.org.ID, GithubInstallationId: installationID, Code: freshCode, State: req.Msg.GetState(),
				}))
				wantCode(t, "retry with used state", err, connect.CodeInvalidArgument)
			}
			assertCounts(t, 0)
			for _, logs := range []string{w.env.Logs.String(), w.ghLogs.String()} {
				if strings.Contains(logs, code) || strings.Contains(logs, "ghu_fake_") {
					t.Fatal("logs contain an OAuth credential")
				}
			}
		})
	}
	// The same user links after GitHub grants admin access.
	w.gh.Update(func() { inst.NonAdmins, w.gh.FailAdminCheck = nil, 0 })
	ctx := t.Context()
	client, req := newGitHubLinkAttempt(t, ctx, w, w.org, installationID, "admin-check-authorized")
	resp, err := client.LinkGitHubInstallation(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	linked := resp.Msg.GetInstallation()
	if linked.GetGithubRunnerGroupId() != 1 || linked.GetRunnerGroupName() != "Default" {
		t.Fatalf("runner group = %q (%d), want Default (1)", linked.GetRunnerGroupName(), linked.GetGithubRunnerGroupId())
	}
	assertCounts(t, 1)
}

// TestLinkGitHubInstallationRenameAfterAdminCheck checks that an
// administrator check of one organization login does not authorize a link
// after the installation's account takes another login.
func TestLinkGitHubInstallationRenameAfterAdminCheck(t *testing.T) {
	t.Parallel()
	w := newGHWorld(t, worldOpts{manualDispatch: true})
	const installationID = 501
	w.gh.AddInstallation(installationID, "acme", "Organization", "octo")
	// The installation lookup follows the administrator check.
	w.gh.Update(func() {
		w.gh.InstallationLookupGate = func() { w.gh.SetAccountLogin(installationID, "renamed") }
	})
	client, req := newGitHubLinkAttempt(t, t.Context(), w, w.org, installationID, "rename")
	_, err := client.LinkGitHubInstallation(t.Context(), req)
	wantCode(t, "link installation", err, connect.CodeFailedPrecondition)
	var count int
	if err := w.env.DB.Pool.QueryRow(t.Context(), "SELECT count(*) FROM github_installations").Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("installation rows: got %d, want 0", count)
	}
}
