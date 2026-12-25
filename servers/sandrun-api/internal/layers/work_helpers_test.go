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
	return w.createProfileBeforeRewrite(t, p, nil)
}

// createProfileBeforeRewrite is createProfile with a hook that runs after the
// API stored a Windows profile as a Linux profile and before the fixture
// rewrites the row. The hook never runs for a Linux profile.
func (w *workWorld) createProfileBeforeRewrite(t *testing.T, p *sandrunv1.RunnerProfile, beforeRewrite func()) string {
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
		if beforeRewrite != nil {
			beforeRewrite()
		}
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
func waitObservedUntil(ctx context.Context, what string, cond observeCondition) error {
	return waitObservedUntilWithClock(ctx, what, time.Now, cond)
}

// waitObservedUntilWithClock is waitObservedUntil with the clock that judges a
// match supplied by the caller. A match counts only while now() is before the
// context deadline: the context publishes its cancellation from a timer
// goroutine, so ctx.Err() can still be nil after the clock reaches the deadline.
func waitObservedUntilWithClock(ctx context.Context, what string, now func() time.Time, cond observeCondition) error {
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
			if errors.Is(ctx.Err(), context.DeadlineExceeded) || (hasDeadline && !now().Before(deadline)) {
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

// pagedRequestWork is a Work service that answers ListRequests with fixed pages.
// It fails the page at failPage (1-based) when failPage is not zero.
type pagedRequestWork struct {
	sandrunv1connect.UnimplementedWorkServiceHandler
	pages    [][]*sandrunv1.Request
	failPage int
}

func (s *pagedRequestWork) ListRequests(_ context.Context, r *connect.Request[sandrunv1.ListRequestsRequest]) (*connect.Response[sandrunv1.ListRequestsResponse], error) {
	if r.Msg.GetOrganizationId() != "org" || !r.Msg.GetIncludeEnded() {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("want the organization and ended requests on every page"))
	}
	page := 0
	if token := r.Msg.GetPageToken(); token != "" {
		n, err := strconv.Atoi(token)
		if err != nil || n <= 0 || n >= len(s.pages) {
			return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("unknown page token"))
		}
		page = n
	}
	if page+1 == s.failPage {
		return nil, connect.NewError(connect.CodeUnavailable, errors.New("page unavailable"))
	}
	resp := &sandrunv1.ListRequestsResponse{Requests: s.pages[page]}
	if page+1 < len(s.pages) {
		resp.NextPageToken = strconv.Itoa(page + 1)
	}
	return connect.NewResponse(resp), nil
}

func pagedWorkClient(t *testing.T, work *pagedRequestWork) sandrunv1connect.WorkServiceClient {
	t.Helper()
	mux := http.NewServeMux()
	mux.Handle(sandrunv1connect.NewWorkServiceHandler(work))
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	return sandrunv1connect.NewWorkServiceClient(server.Client(), server.URL)
}

func TestListRequestsReadsEveryPage(t *testing.T) {
	t.Parallel()
	pages := [][]*sandrunv1.Request{
		{{RequestId: "req-1"}, {RequestId: "req-2", State: sandrunv1.RequestState_REQUEST_STATE_CANCELED}},
		{{RequestId: "req-3"}},
		{{RequestId: "req-4", SourceKey: "target"}},
	}
	requests, err := listRequests(t.Context(), pagedWorkClient(t, &pagedRequestWork{pages: pages}), "org")
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, r := range requests {
		ids = append(ids, r.GetRequestId())
	}
	if want := []string{"req-1", "req-2", "req-3", "req-4"}; !slices.Equal(ids, want) {
		t.Fatalf("request IDs = %v, want %v", ids, want)
	}
	if got := requests[3].GetSourceKey(); got != "target" {
		t.Fatalf("source key of the last request = %q, want target", got)
	}
}

func TestListRequestsReportsLaterPageError(t *testing.T) {
	t.Parallel()
	pages := [][]*sandrunv1.Request{{{RequestId: "req-1"}}, {{RequestId: "req-2"}}, {{RequestId: "req-3"}}}
	requests, err := listRequests(t.Context(), pagedWorkClient(t, &pagedRequestWork{pages: pages, failPage: 3}), "org")
	if connect.CodeOf(err) != connect.CodeUnavailable {
		t.Fatalf("list error = %v, want unavailable", err)
	}
	if requests != nil {
		t.Fatalf("requests = %v, want none on a failed page", requests)
	}
}

func TestWorkRequestDeadlineBoundsStalledWork(t *testing.T) {
	t.Parallel()
	work := stalledWorkClient(t)
	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	start := time.Now()
	req, err := workRequestFrom(ctx, work, "org", "req-stalled")
	if req != nil || err == nil {
		t.Fatalf("stalled get request = %v, %v, want a deadline error", req, err)
	}
	if !strings.Contains(err.Error(), "get request req-stalled") ||
		(!errors.Is(err, context.DeadlineExceeded) && connect.CodeOf(err) != connect.CodeDeadlineExceeded) {
		t.Fatalf("stalled get request error = %v, want the operation, request ID and a deadline", err)
	}
	if elapsed := time.Since(start); elapsed > 3*time.Second {
		t.Fatalf("stalled get request returned after %s, want it near the 300ms deadline", elapsed)
	}
}

func TestWorkRequestReturnsPromptResponse(t *testing.T) {
	t.Parallel()
	mux := http.NewServeMux()
	mux.Handle(sandrunv1connect.NewWorkServiceHandler(&requestWork{}))
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	work := sandrunv1connect.NewWorkServiceClient(server.Client(), server.URL)
	req, err := workRequestFrom(t.Context(), work, "org", "req-1")
	if err != nil {
		t.Fatal(err)
	}
	if req.GetRequestId() != "req-1" {
		t.Fatalf("request = %v, want req-1", req)
	}
}

// requestWork is a Work service that answers GetRequest at once with the
// requested ID.
type requestWork struct {
	sandrunv1connect.UnimplementedWorkServiceHandler
}

func (*requestWork) GetRequest(_ context.Context, r *connect.Request[sandrunv1.GetRequestRequest]) (*connect.Response[sandrunv1.GetRequestResponse], error) {
	return connect.NewResponse(&sandrunv1.GetRequestResponse{Request: &sandrunv1.Request{RequestId: r.Msg.GetRequestId()}}), nil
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

// runnerStallWork is a Work service whose GetRunner and ListRunners answer the
// first call after firstDelay with a valid CREATING runner and then hold every
// later call until its request context ends or the test ends. It counts the
// requests that reached it. It does not record request deadlines: Connect sends
// the remaining time and the server derives its own deadline from the arrival
// time, so deadlines read on the server differ by the request transit time.
type runnerStallWork struct {
	sandrunv1connect.UnimplementedWorkServiceHandler
	firstDelay time.Duration
	release    chan struct{}

	mu    sync.Mutex
	calls int
}

// answer reports whether the call may succeed: the first call after firstDelay.
func (h *runnerStallWork) answer(ctx context.Context) error {
	h.mu.Lock()
	h.calls++
	first := h.calls == 1
	h.mu.Unlock()
	if first {
		select {
		case <-time.After(h.firstDelay):
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	select {
	case <-ctx.Done():
		// Connect propagates the client deadline to the handler, so the request
		// context can end a moment before the client's own context does. Report
		// that end the way a real server reports it, as a deadline error, so the
		// reply that can reach the client first is still classified as a timeout
		// and not as an unrelated observation failure.
		return connect.NewError(connect.CodeDeadlineExceeded, ctx.Err())
	case <-h.release:
	}
	return errors.New("stalled call released")
}

func (h *runnerStallWork) GetRunner(ctx context.Context, _ *connect.Request[sandrunv1.GetRunnerRequest]) (*connect.Response[sandrunv1.GetRunnerResponse], error) {
	if err := h.answer(ctx); err != nil {
		return nil, err
	}
	return connect.NewResponse(&sandrunv1.GetRunnerResponse{Runner: &sandrunv1.Runner{RunnerId: "runner", State: sandrunv1.RunnerState_RUNNER_STATE_CREATING}}), nil
}

func (h *runnerStallWork) ListRunners(ctx context.Context, _ *connect.Request[sandrunv1.ListRunnersRequest]) (*connect.Response[sandrunv1.ListRunnersResponse], error) {
	if err := h.answer(ctx); err != nil {
		return nil, err
	}
	return connect.NewResponse(&sandrunv1.ListRunnersResponse{Runners: []*sandrunv1.Runner{{RunnerId: "runner", State: sandrunv1.RunnerState_RUNNER_STATE_CREATING}}}), nil
}

// requestCount returns the number of requests that reached the handler.
func (h *runnerStallWork) requestCount() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.calls
}

// recordDeadlines wraps cond to record the deadline of the context of each
// observation. The deadline is read on the client, where the wait sets it once,
// so it does not depend on when a request arrives at the server. The wait polls
// from one goroutine, so the record needs no lock.
func recordDeadlines(cond observeCondition) (observeCondition, *[]time.Time) {
	var deadlines []time.Time
	return func(ctx context.Context) (bool, error) {
		deadline, _ := ctx.Deadline()
		deadlines = append(deadlines, deadline)
		return cond(ctx)
	}, &deadlines
}

// assertSharedDeadline fails unless the first two recorded observations carried
// the same deadline, which is the one deadline of the whole wait.
func assertSharedDeadline(t *testing.T, deadlines []time.Time) {
	t.Helper()
	if len(deadlines) < 2 {
		t.Fatalf("%d observations recorded, want at least two", len(deadlines))
	}
	if deadlines[0].IsZero() || !deadlines[1].Equal(deadlines[0]) {
		t.Fatalf("polls carried deadlines %v and %v, want one shared deadline", deadlines[0], deadlines[1])
	}
}

// stalledRunnerWorkClient returns a Work client for a runnerStallWork server.
// The handler is released at cleanup so the server can close.
func stalledRunnerWorkClient(t *testing.T) (sandrunv1connect.WorkServiceClient, *runnerStallWork) {
	t.Helper()
	handler := &runnerStallWork{firstDelay: 100 * time.Millisecond, release: make(chan struct{})}
	mux := http.NewServeMux()
	mux.Handle(sandrunv1connect.NewWorkServiceHandler(handler))
	server := httptest.NewServer(mux)
	t.Cleanup(func() {
		close(handler.release)
		server.Close()
	})
	return sandrunv1connect.NewWorkServiceClient(server.Client(), server.URL), handler
}

// TestObservationDeadlineBoundsStalledRunnerRequests: a GetRunner or ListRunners
// call that stalls after a valid nonmatching answer returns control by the
// shared observation deadline and names the condition, and the successive
// polls of one wait carry that same deadline.
func TestObservationDeadlineBoundsStalledRunnerRequests(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		observe func(ctx context.Context, work sandrunv1connect.WorkServiceClient, state sandrunv1.RunnerState) (bool, error)
	}{
		{"GetRunner", func(ctx context.Context, work sandrunv1connect.WorkServiceClient, state sandrunv1.RunnerState) (bool, error) {
			runner, err := getRunner(ctx, work, "org", "runner")
			return runner.GetState() == state, err
		}},
		{"ListRunners", func(ctx context.Context, work sandrunv1connect.WorkServiceClient, state sandrunv1.RunnerState) (bool, error) {
			runners, err := listRunners(ctx, work, "org", state)
			return len(runners) > 0 && runners[0].GetState() == state, err
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			const budget = 600 * time.Millisecond
			work, handler := stalledRunnerWorkClient(t)
			start := time.Now()
			cond, deadlines := recordDeadlines(func(ctx context.Context) (bool, error) {
				return tc.observe(ctx, work, sandrunv1.RunnerState_RUNNER_STATE_WARM)
			})
			err := waitObserved(budget, "runner WARM", cond)
			if err == nil || !strings.Contains(err.Error(), "timed out waiting for runner WARM") {
				t.Fatalf("stalled wait error = %v, want a timeout naming the condition", err)
			}
			if elapsed := time.Since(start); elapsed > 3*time.Second {
				t.Fatalf("stalled wait returned after %s, want it near the %s deadline", elapsed, budget)
			}
			if calls := handler.requestCount(); calls != 2 {
				t.Fatalf("%d requests reached the server, want a nonmatching answer and a stalled poll", calls)
			}
			assertSharedDeadline(t, *deadlines)
		})
		t.Run(tc.name+"_stability", func(t *testing.T) {
			t.Parallel()
			work, handler := stalledRunnerWorkClient(t)
			start := time.Now()
			cond, deadlines := recordDeadlines(func(ctx context.Context) (bool, error) {
				return tc.observe(ctx, work, sandrunv1.RunnerState_RUNNER_STATE_CREATING)
			})
			err := holdObserved(500*time.Millisecond, 300*time.Millisecond, "runner CREATING", cond)
			if err == nil || !strings.Contains(err.Error(), "observing runner CREATING") {
				t.Fatalf("stalled stability check error = %v, want an observation error", err)
			}
			if elapsed := time.Since(start); elapsed > 3*time.Second {
				t.Fatalf("stalled stability check returned after %s, want it near the 800ms deadline", elapsed)
			}
			if calls := handler.requestCount(); calls < 2 {
				t.Fatalf("%d requests reached the server, want a timely answer and a stalled poll", calls)
			}
			assertSharedDeadline(t, *deadlines)
		})
	}
}

// runnerSequenceWork is a Work service whose GetRunner answers each call with the
// next state of states and repeats the last state after that.
type runnerSequenceWork struct {
	sandrunv1connect.UnimplementedWorkServiceHandler
	states []sandrunv1.RunnerState

	mu    sync.Mutex
	calls int
}

func (h *runnerSequenceWork) GetRunner(_ context.Context, r *connect.Request[sandrunv1.GetRunnerRequest]) (*connect.Response[sandrunv1.GetRunnerResponse], error) {
	h.mu.Lock()
	state := h.states[min(h.calls, len(h.states)-1)]
	h.calls++
	h.mu.Unlock()
	return connect.NewResponse(&sandrunv1.GetRunnerResponse{Runner: &sandrunv1.Runner{RunnerId: r.Msg.GetRunnerId(), State: state}}), nil
}

// sequenceRunnerWorkClient returns a Work client that answers GetRunner with
// states in order.
func sequenceRunnerWorkClient(t *testing.T, states ...sandrunv1.RunnerState) sandrunv1connect.WorkServiceClient {
	t.Helper()
	mux := http.NewServeMux()
	mux.Handle(sandrunv1connect.NewWorkServiceHandler(&runnerSequenceWork{states: states}))
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	return sandrunv1connect.NewWorkServiceClient(server.Client(), server.URL)
}

// TestRunnerWaitFailsByDeadlineWhenGetRunnerStalls: a runner-state wait that
// reads the runner through GetRunner reports the timeout by its observation
// deadline when a read stalls after a valid nonmatching answer, and a stalled
// stability check reports the stalled read.
func TestRunnerWaitFailsByDeadlineWhenGetRunnerStalls(t *testing.T) {
	t.Parallel()
	const budget = 600 * time.Millisecond
	warm := func(r *sandrunv1.Runner) bool { return r.GetState() == sandrunv1.RunnerState_RUNNER_STATE_WARM }
	creating := func(r *sandrunv1.Runner) bool { return r.GetState() == sandrunv1.RunnerState_RUNNER_STATE_CREATING }

	t.Run("wait", func(t *testing.T) {
		t.Parallel()
		work, handler := stalledRunnerWorkClient(t)
		start := time.Now()
		last, err := waitRunnerCond(budget, work, "org", "runner", "runner WARM", warm)
		if err == nil || !strings.Contains(err.Error(), "timed out waiting for runner WARM") {
			t.Fatalf("stalled wait error = %v, want a timeout naming the condition", err)
		}
		if elapsed := time.Since(start); elapsed > 3*time.Second {
			t.Fatalf("stalled wait returned after %s, want it near the %s deadline", elapsed, budget)
		}
		if calls := handler.requestCount(); calls != 2 {
			t.Fatalf("%d requests reached the server, want a nonmatching answer and a stalled poll", calls)
		}
		if last.GetState() != sandrunv1.RunnerState_RUNNER_STATE_CREATING {
			t.Fatalf("last observed runner = %v, want the nonmatching CREATING runner", last)
		}
	})

	t.Run("stability", func(t *testing.T) {
		t.Parallel()
		work, handler := stalledRunnerWorkClient(t)
		start := time.Now()
		err := holdRunnerCond(500*time.Millisecond, 300*time.Millisecond, work, "org", "runner", "runner CREATING", creating)
		if err == nil || !strings.Contains(err.Error(), "observing runner CREATING") {
			t.Fatalf("stalled stability check error = %v, want an observation error", err)
		}
		if elapsed := time.Since(start); elapsed > 3*time.Second {
			t.Fatalf("stalled stability check returned after %s, want it near the 800ms deadline", elapsed)
		}
		if calls := handler.requestCount(); calls < 2 {
			t.Fatalf("%d requests reached the server, want a timely answer and a stalled poll", calls)
		}
	})
}

// TestRunnerWaitSucceedsWhenRunnerReachesState: a runner that returns an
// intermediate state and then the expected state inside the window satisfies the
// wait, and a state that keeps holding satisfies the stability check.
func TestRunnerWaitSucceedsWhenRunnerReachesState(t *testing.T) {
	t.Parallel()
	work := sequenceRunnerWorkClient(t,
		sandrunv1.RunnerState_RUNNER_STATE_CREATING,
		sandrunv1.RunnerState_RUNNER_STATE_PREPARING,
		sandrunv1.RunnerState_RUNNER_STATE_WARM)
	last, err := waitRunnerCond(5*time.Second, work, "org", "runner-1", "runner WARM", func(r *sandrunv1.Runner) bool {
		return r.GetState() == sandrunv1.RunnerState_RUNNER_STATE_WARM
	})
	if err != nil {
		t.Fatalf("wait for the expected state = %v, want success", err)
	}
	if last.GetRunnerId() != "runner-1" || last.GetState() != sandrunv1.RunnerState_RUNNER_STATE_WARM {
		t.Fatalf("last observed runner = %v, want runner-1 in WARM", last)
	}

	err = holdRunnerCond(100*time.Millisecond, time.Second, work, "org", "runner-1", "runner WARM", func(r *sandrunv1.Runner) bool {
		return r.GetState() == sandrunv1.RunnerState_RUNNER_STATE_WARM
	})
	if err != nil {
		t.Fatalf("stability check of a held state = %v, want success", err)
	}
	err = holdRunnerCond(time.Second, time.Second, work, "org", "runner-1", "runner CREATING", func(r *sandrunv1.Runner) bool {
		return r.GetState() == sandrunv1.RunnerState_RUNNER_STATE_CREATING
	})
	if err == nil || !strings.Contains(err.Error(), "runner CREATING changed") {
		t.Fatalf("stability check of a changed state = %v, want a change report", err)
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

// TestObservationWaitChecksDeadlineBeforeCancellation: a match that the clock
// places at or after the context deadline is a timeout even while the context
// still reports no cancellation.
func TestObservationWaitChecksDeadlineBeforeCancellation(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		offset  time.Duration
		timeout bool
	}{
		{name: "one nanosecond before the deadline", offset: -time.Nanosecond},
		{name: "at the deadline", offset: 0, timeout: true},
		{name: "one nanosecond after the deadline", offset: time.Nanosecond, timeout: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(context.Background(), time.Second)
				defer cancel()
				var sampled time.Time
				now := func() time.Time { return sampled }
				err := waitObservedUntilWithClock(ctx, "fixture", now, func(ctx context.Context) (bool, error) {
					deadline, ok := ctx.Deadline()
					if !ok {
						t.Error("callback context has no deadline")
					}
					if ctx.Err() != nil {
						t.Errorf("callback context error = %v, want nil before the deadline is published", ctx.Err())
					}
					select {
					case <-ctx.Done():
						t.Error("callback context is done before the deadline is published")
					default:
					}
					sampled = deadline.Add(tc.offset)
					return true, nil
				})
				if !tc.timeout {
					if err != nil {
						t.Fatalf("match before the deadline = %v, want success", err)
					}
					return
				}
				if err == nil || err.Error() != "timed out waiting for fixture" {
					t.Fatalf("match at or after the deadline = %v, want %q", err, "timed out waiting for fixture")
				}
			})
		})
	}
}

// TestObservationHoldRejectsLateMatch: holdObserved accepts a match only while
// the observation budget (window plus grace) is still open.
func TestObservationHoldRejectsLateMatch(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		extra time.Duration
	}{
		{name: "at the deadline"},
		{name: "after the deadline", extra: time.Millisecond},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				err := holdObserved(100*time.Millisecond, 200*time.Millisecond, "steady", func(ctx context.Context) (bool, error) {
					<-ctx.Done()
					time.Sleep(tc.extra)
					return true, nil
				})
				if err == nil || err.Error() != "timed out observing steady" {
					t.Fatalf("late match = %v, want %q", err, "timed out observing steady")
				}
			})
		})
	}

	t.Run("match within grace", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			calls := 0
			err := holdObserved(100*time.Millisecond, 200*time.Millisecond, "steady", func(context.Context) (bool, error) {
				calls++
				time.Sleep(150 * time.Millisecond)
				return true, nil
			})
			if err != nil {
				t.Fatalf("match within grace = %v, want success", err)
			}
			if calls != 1 {
				t.Fatalf("callback ran %d times, want 1", calls)
			}
		})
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
