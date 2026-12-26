// SPDX-License-Identifier: FSL-1.1-ALv2

package layers_test

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"testing"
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
// rewrites the row, like a profile saved before the rejection existed. The
// rewrite also replaces warm_revision, like every profile update: a dispatcher
// pass that read the profile list before the rewrite checks that revision
// before it creates a runner, and without the new value it would create a
// Linux runner for a session of the rewritten profile.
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
		if _, err := w.env.DB.Pool.Exec(context.Background(), "UPDATE runner_profiles SET guest_os = $2, base_image = NULL, ownsand_template_id = $3, workspace_path = $4, warm_revision = gen_random_uuid() WHERE runner_profile_id = $1",
			id, int16(sandrunv1.GuestOs_GUEST_OS_WINDOWS), windowsTemplate, windowsPath); err != nil {
			t.Fatal(err)
		}
	}
	return id
}

// runner reads a runner once for an assertion. A condition that polls a runner
// uses runnerCtx, eventuallyRunner or staysRunner so that the wait deadline
// bounds the RPC: eventually and stays cannot cancel a read that stalls inside
// their predicate.
func (w *workWorld) runner(t *testing.T, id string) *sandrunv1.Runner {
	t.Helper()
	runner, err := w.runnerCtx(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return runner
}

// runnerCtx reads a runner under ctx so a stalled GetRunner returns the RPC
// error when the observation window ends.
func (w *workWorld) runnerCtx(ctx context.Context, id string) (*sandrunv1.Runner, error) {
	return getRunner(ctx, w.env.User(w.org.Owner).Work, w.org.ID, id)
}

// eventuallyRunner waits until cond holds for the runner and returns the runner
// of the last observation. Every read runs under the deadline of the wait, so a
// stalled GetRunner fails the test at that deadline with a timeout that names
// what.
func (w *workWorld) eventuallyRunner(t *testing.T, what, id string, cond func(*sandrunv1.Runner) bool) *sandrunv1.Runner {
	t.Helper()
	runner, err := waitRunnerCond(observeBudget, w.env.User(w.org.Owner).Work, w.org.ID, id, what, cond)
	if err != nil {
		t.Fatal(err)
	}
	return runner
}

// staysRunner checks that cond keeps holding for the runner for a while
// (several dispatcher passes). Every read runs under the window plus a grace
// period, so a stalled GetRunner fails the test instead of hanging it.
func (w *workWorld) staysRunner(t *testing.T, what, id string, cond func(*sandrunv1.Runner) bool) {
	t.Helper()
	if err := holdRunnerCond(700*time.Millisecond, 5*time.Second, w.env.User(w.org.Owner).Work, w.org.ID, id, what, cond); err != nil {
		t.Fatal(err)
	}
}

// runnerObservation reads the runner id through work under the observation
// context and reports whether cond holds. It stores the runner of each read in
// last, which the caller reads after the wait ends.
func runnerObservation(work sandrunv1connect.WorkServiceClient, orgID, id string, last **sandrunv1.Runner, cond func(*sandrunv1.Runner) bool) observeCondition {
	return func(ctx context.Context) (bool, error) {
		runner, err := getRunner(ctx, work, orgID, id)
		if err != nil {
			return false, err
		}
		*last = runner
		return cond(runner), nil
	}
}

// waitRunnerCond polls the runner id until cond holds or budget ends, and
// returns the runner of the last read. A GetRunner call that stalls ends with the
// deadline of the wait, not at the end of the test binary.
func waitRunnerCond(budget time.Duration, work sandrunv1connect.WorkServiceClient, orgID, id, what string, cond func(*sandrunv1.Runner) bool) (*sandrunv1.Runner, error) {
	var last *sandrunv1.Runner
	err := waitObserved(budget, what, runnerObservation(work, orgID, id, &last, cond))
	return last, err
}

// holdRunnerCond checks that cond keeps holding for the runner id for duration.
// A GetRunner call that stalls ends with duration plus grace.
func holdRunnerCond(duration, grace time.Duration, work sandrunv1connect.WorkServiceClient, orgID, id, what string, cond func(*sandrunv1.Runner) bool) error {
	var last *sandrunv1.Runner
	return holdObserved(duration, grace, what, runnerObservation(work, orgID, id, &last, cond))
}

// getRunner reads one runner through work under ctx.
func getRunner(ctx context.Context, work sandrunv1connect.WorkServiceClient, orgID, id string) (*sandrunv1.Runner, error) {
	resp, err := work.GetRunner(ctx, connect.NewRequest(&sandrunv1.GetRunnerRequest{OrganizationId: orgID, RunnerId: id}))
	if err != nil {
		return nil, err
	}
	return resp.Msg.GetRunner(), nil
}

// listRunners lists the runners of an organization in the given states through
// work under ctx. It lists every runner when states is empty.
func listRunners(ctx context.Context, work sandrunv1connect.WorkServiceClient, orgID string, states ...sandrunv1.RunnerState) ([]*sandrunv1.Runner, error) {
	resp, err := work.ListRunners(ctx, connect.NewRequest(&sandrunv1.ListRunnersRequest{OrganizationId: orgID, States: states}))
	if err != nil {
		return nil, err
	}
	return resp.Msg.GetRunners(), nil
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
	return waitObservedUntil(ctx, what, cond)
}

// waitObservedUntil is waitObserved with the shared deadline supplied as a
// context. A test that must end the wait at a precise point in the scenario,
// not after a wall-clock budget, passes a context that expires at that point.
// A match counts only while the clock is before the context deadline: the
// context publishes its cancellation from a timer goroutine, so ctx.Err() can
// still be nil after the clock reaches the deadline.
func waitObservedUntil(ctx context.Context, what string, cond observeCondition) error {
	deadline, hasDeadline := ctx.Deadline()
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
			if errors.Is(ctx.Err(), context.DeadlineExceeded) || (hasDeadline && !time.Now().Before(deadline)) {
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
	deadline, _ := ctx.Deadline()
	until := time.Now().Add(duration)
	for time.Now().Before(until) {
		ok, err := cond(ctx)
		if err != nil {
			return fmt.Errorf("observing %s: %w", what, err)
		}
		if !ok {
			return fmt.Errorf("%s changed", what)
		}
		// The context publishes its cancellation from a timer goroutine, so a
		// match evaluated at or after the deadline is not a timely observation
		// even when ctx.Err() is still nil.
		if !time.Now().Before(deadline) {
			return fmt.Errorf("timed out observing %s", what)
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

func getRequest(ctx context.Context, work sandrunv1connect.WorkServiceClient, organizationID, id string) (*sandrunv1.Request, error) {
	resp, err := work.GetRequest(ctx, connect.NewRequest(&sandrunv1.GetRequestRequest{OrganizationId: organizationID, RequestId: id}))
	if err != nil {
		return nil, err
	}
	return resp.Msg.GetRequest(), nil
}
