// SPDX-License-Identifier: FSL-1.1-ALv2

package layers_test

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/protos/delino/sandrun/v1/sandrunv1connect"
	"github.com/delinoio/mono/servers/sandrun-api/internal/api"
	"github.com/delinoio/mono/servers/sandrun-api/internal/github"
	"github.com/delinoio/mono/servers/sandrun-api/internal/githubapi"
	"github.com/delinoio/mono/servers/sandrun-api/internal/githubapi/githubfake"
)

// workWorld is an organization with an ACTIVE OwnSand link.
type workWorld struct {
	*world
	osOrg string
}

func devProfileProto(name string, warm int32, priority sandrunv1.Priority) *sandrunv1.RunnerProfile {
	return &sandrunv1.RunnerProfile{
		Name: name, WorkloadKind: sandrunv1.WorkloadKind_WORKLOAD_KIND_DEV_SESSION, WorkspacePath: "/home/dev/work",
		GuestOs: sandrunv1.GuestOs_GUEST_OS_LINUX, Source: &sandrunv1.RunnerProfile_BaseImage{BaseImage: sandrunv1.GuestOs_GUEST_OS_LINUX},
		Resources: &sandrunv1.Resources{VcpuCount: 2, MemoryMib: 2048, DiskGib: 10}, NetworkMode: sandrunv1.NetworkMode_NETWORK_MODE_OUTBOUND,
		IdleTtl: durationpb.New(time.Hour), MaxTtl: durationpb.New(4 * time.Hour), MaxQueueWait: durationpb.New(time.Hour),
		WarmCount: warm, Priority: priority,
	}
}

// useFakeWindowsTemplate allows tests to exercise Windows guest behavior
// against the fake OwnSand backend. Profile validation rejects a Windows
// template, so createProfile stores such a profile as a Linux profile and then
// rewrites the row, like a profile saved before the rejection existed.
func (w *workWorld) useFakeWindowsTemplate(p *sandrunv1.RunnerProfile) {
	id := api.NewID()
	w.fake.SetTemplate(w.osOrg, id, ownsandv1.GuestOs_GUEST_OS_WINDOWS)
	p.Source = &sandrunv1.RunnerProfile_OwnsandTemplateId{OwnsandTemplateId: id}
}

func (w *workWorld) createProfile(t *testing.T, p *sandrunv1.RunnerProfile) string {
	t.Helper()
	windowsTemplate, windowsPath := "", p.GetWorkspacePath()
	if p.GetGuestOs() == sandrunv1.GuestOs_GUEST_OS_WINDOWS && p.GetOwnsandTemplateId() != "" {
		windowsTemplate = p.GetOwnsandTemplateId()
		p = proto.CloneOf(p)
		p.GuestOs = sandrunv1.GuestOs_GUEST_OS_LINUX
		p.Source = &sandrunv1.RunnerProfile_BaseImage{BaseImage: sandrunv1.GuestOs_GUEST_OS_LINUX}
		if windowsPath != "" {
			p.WorkspacePath = "/work"
		}
	}
	resp, err := w.env.User(w.org.Admin).Profile.CreateRunnerProfile(context.Background(), connect.NewRequest(&sandrunv1.CreateRunnerProfileRequest{OrganizationId: w.org.ID, Profile: p}))
	if err != nil {
		t.Fatal(err)
	}
	id := resp.Msg.GetProfile().GetRunnerProfileId()
	if windowsTemplate != "" {
		if _, err := w.env.DB.Pool.Exec(context.Background(), "UPDATE runner_profiles SET guest_os = $2, base_image = NULL, ownsand_template_id = $3, workspace_path = $4 WHERE runner_profile_id = $1",
			id, int16(sandrunv1.GuestOs_GUEST_OS_WINDOWS), windowsTemplate, windowsPath); err != nil {
			t.Fatal(err)
		}
	}
	return id
}

func (w *workWorld) runner(t *testing.T, id string) *sandrunv1.Runner {
	t.Helper()
	resp, err := w.env.User(w.org.Owner).Work.GetRunner(context.Background(), connect.NewRequest(&sandrunv1.GetRunnerRequest{OrganizationId: w.org.ID, RunnerId: id}))
	if err != nil {
		t.Fatal(err)
	}
	return resp.Msg.GetRunner()
}

func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// stays checks that cond holds for a while (several dispatcher passes).
func stays(t *testing.T, what string, cond func() bool) {
	t.Helper()
	until := time.Now().Add(700 * time.Millisecond)
	for time.Now().Before(until) {
		if !cond() {
			t.Fatalf("%s changed", what)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// observeBudget is the whole time an eventuallyCtx wait may take.
const observeBudget = 15 * time.Second

// observeCondition is one observation of the system under test. It must pass
// ctx to every RPC so a stalled server cannot outlive the wait deadline.
type observeCondition func(ctx context.Context) (bool, error)

// waitObserved polls cond until it holds, it fails or budget ends. Each
// observation runs under a context whose deadline is the end of the budget, so a
// stalled RPC returns at that deadline instead of hanging the test. A match that
// is reported after the deadline has passed counts as a timeout: the observation
// may have run against a context that was already done.
func waitObserved(budget time.Duration, what string, cond observeCondition) error {
	ctx, cancel := context.WithTimeout(context.Background(), budget)
	defer cancel()
	for {
		ok, err := cond(ctx)
		if err != nil {
			// Connect propagates the deadline to the server, which may report
			// DeadlineExceeded just before the client context itself expires.
			if errors.Is(ctx.Err(), context.DeadlineExceeded) || connect.CodeOf(err) == connect.CodeDeadlineExceeded {
				return fmt.Errorf("timed out waiting for %s: %w", what, err)
			}
			return fmt.Errorf("observing %s: %w", what, err)
		}
		if ok {
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				return fmt.Errorf("timed out waiting for %s", what)
			}
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("timed out waiting for %s", what)
		case <-time.After(20 * time.Millisecond):
		}
	}
}

// holdObserved checks that cond keeps holding for duration. A stalled RPC is
// reported as an error when ctx, which ends at the same time as the window plus
// grace, expires.
func holdObserved(duration, grace time.Duration, what string, cond observeCondition) error {
	ctx, cancel := context.WithTimeout(context.Background(), duration+grace)
	defer cancel()
	until := time.Now().Add(duration)
	for time.Now().Before(until) {
		ok, err := cond(ctx)
		if err != nil {
			return fmt.Errorf("observing %s: %w", what, err)
		}
		if !ok {
			return fmt.Errorf("%s changed", what)
		}
		time.Sleep(50 * time.Millisecond)
	}
	return nil
}

// eventuallyCtx is eventually for conditions that call RPCs: each observation
// receives a context bounded by the wait deadline and reports RPC errors.
func eventuallyCtx(t *testing.T, what string, cond observeCondition) {
	t.Helper()
	if err := waitObserved(observeBudget, what, cond); err != nil {
		t.Fatal(err)
	}
}

// staysCtx is stays for conditions that call RPCs, with a bounded context.
func staysCtx(t *testing.T, what string, cond observeCondition) {
	t.Helper()
	if err := holdObserved(700*time.Millisecond, 5*time.Second, what, cond); err != nil {
		t.Fatal(err)
	}
}

// stalledServer starts a server that accepts requests and never answers them
// until the client gives up or the test ends.
func stalledServer(t *testing.T) *httptest.Server {
	t.Helper()
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	t.Cleanup(func() {
		close(release)
		server.Close()
	})
	return server
}

// stalledWorkClient returns a Work client whose server accepts requests and never
// answers them until the client gives up or the test ends.
func stalledWorkClient(t *testing.T) sandrunv1connect.WorkServiceClient {
	t.Helper()
	server := stalledServer(t)
	return sandrunv1connect.NewWorkServiceClient(server.Client(), server.URL)
}

// stalledDevSessionClient is stalledWorkClient for the DevSession service.
func stalledDevSessionClient(t *testing.T) sandrunv1connect.DevSessionServiceClient {
	t.Helper()
	server := stalledServer(t)
	return sandrunv1connect.NewDevSessionServiceClient(server.Client(), server.URL)
}

func TestObservationDeadlineBoundsStalledListRequests(t *testing.T) {
	t.Parallel()
	work := stalledWorkClient(t)
	start := time.Now()
	err := waitObserved(300*time.Millisecond, "request src", func(ctx context.Context) (bool, error) {
		requests, err := listRequests(ctx, work, "org")
		return len(requests) > 0, err
	})
	if err == nil || !strings.Contains(err.Error(), "timed out waiting for request src") {
		t.Fatalf("stalled wait error = %v, want a timeout report", err)
	}
	if elapsed := time.Since(start); elapsed > 3*time.Second {
		t.Fatalf("stalled wait returned after %s, want it near the 300ms deadline", elapsed)
	}

	start = time.Now()
	err = holdObserved(300*time.Millisecond, 200*time.Millisecond, "one request", func(ctx context.Context) (bool, error) {
		requests, err := listRequests(ctx, work, "org")
		return len(requests) == 1, err
	})
	if err == nil || !strings.Contains(err.Error(), "observing one request") {
		t.Fatalf("stalled stability check error = %v, want an observation error", err)
	}
	if elapsed := time.Since(start); elapsed > 3*time.Second {
		t.Fatalf("stalled stability check returned after %s, want it near the 500ms deadline", elapsed)
	}
}

func TestObservationDeadlineBoundsStalledDevSessionRequests(t *testing.T) {
	t.Parallel()
	client := stalledDevSessionClient(t)
	observe := func(ctx context.Context) (bool, error) {
		session, err := getDevSession(ctx, client, "org", "session")
		return session.GetState() == sandrunv1.RequestState_REQUEST_STATE_QUEUED, err
	}
	start := time.Now()
	err := waitObserved(300*time.Millisecond, "dev session QUEUED", observe)
	if err == nil || !strings.Contains(err.Error(), "timed out waiting for dev session QUEUED") {
		t.Fatalf("stalled wait error = %v, want a timeout report", err)
	}
	if elapsed := time.Since(start); elapsed > 3*time.Second {
		t.Fatalf("stalled wait returned after %s, want it near the 300ms deadline", elapsed)
	}

	start = time.Now()
	err = holdObserved(300*time.Millisecond, 200*time.Millisecond, "queued session", observe)
	if err == nil || !strings.Contains(err.Error(), "observing queued session") {
		t.Fatalf("stalled stability check error = %v, want an observation error", err)
	}
	if elapsed := time.Since(start); elapsed > 3*time.Second {
		t.Fatalf("stalled stability check returned after %s, want it near the 500ms deadline", elapsed)
	}
}

func TestObservationHelpersDistinguishMatchingFromMissing(t *testing.T) {
	t.Parallel()
	polls := 0
	if err := waitObserved(5*time.Second, "third poll", func(context.Context) (bool, error) {
		polls++
		return polls == 3, nil
	}); err != nil || polls != 3 {
		t.Fatalf("wait = %v after %d polls, want success on the third", err, polls)
	}
	err := waitObserved(100*time.Millisecond, "never", func(context.Context) (bool, error) { return false, nil })
	if err == nil || !strings.Contains(err.Error(), "timed out waiting for never") {
		t.Fatalf("missing wait error = %v", err)
	}
	if err := holdObserved(100*time.Millisecond, time.Second, "steady", func(context.Context) (bool, error) { return true, nil }); err != nil {
		t.Fatalf("steady stability check = %v", err)
	}
	if err := holdObserved(time.Second, time.Second, "flip", func(context.Context) (bool, error) { return false, nil }); err == nil || !strings.Contains(err.Error(), "flip changed") {
		t.Fatalf("changed stability check = %v", err)
	}
}

func TestObservationWaitReportsLateMatchAsTimeout(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		if err := waitObserved(time.Second, "immediate match", func(context.Context) (bool, error) { return true, nil }); err != nil {
			t.Fatalf("immediate match = %v, want success", err)
		}

		err := waitObserved(time.Second, "late match", func(ctx context.Context) (bool, error) {
			<-ctx.Done()
			return true, nil
		})
		if err == nil || !strings.Contains(err.Error(), "timed out waiting for late match") {
			t.Fatalf("late match error = %v, want a timeout naming the condition", err)
		}
	})
}

// githubAppOptions configures the GitHub App layer against a fake GitHub. The
// GITHUB_JOB adapter holds queued requests back without the App
// (CheckDispatch), so a layer test that dispatches a GITHUB_JOB request needs it.
func githubAppOptions(t *testing.T) github.Options {
	t.Helper()
	gh := githubfake.New(time.Now)
	t.Cleanup(gh.Server.Close)
	return github.Options{
		Client:        githubapi.New(gh.Config(), nil, slog.New(slog.DiscardHandler), time.Now),
		WebhookSecret: gh.WebhookSecret,
	}
}
