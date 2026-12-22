// SPDX-License-Identifier: FSL-1.1-ALv2

package github_test

import (
	"context"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	"google.golang.org/protobuf/types/known/durationpb"

	"github.com/delinoio/mono/go/ownsand"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/api"
	"github.com/delinoio/mono/servers/sandrun-api/internal/app"
	"github.com/delinoio/mono/servers/sandrun-api/internal/github"
	"github.com/delinoio/mono/servers/sandrun-api/internal/githubapi"
	"github.com/delinoio/mono/servers/sandrun-api/internal/githubapi/githubfake"
	"github.com/delinoio/mono/servers/sandrun-api/internal/layers"
	"github.com/delinoio/mono/servers/sandrun-api/internal/lease"
	"github.com/delinoio/mono/servers/sandrun-api/internal/ownsandclient/ownsandfake"
	"github.com/delinoio/mono/servers/sandrun-api/internal/testenv"
)

type runningProgram struct {
	execID string
	exited chan struct{}
}

// programs is the fake guest: the installation exec exits with 0, and a
// start exec (run.sh or run.cmd) runs until the test ends it with exit.
type programs struct {
	mu       sync.Mutex
	commands [][]string
	running  map[string]*runningProgram // sandbox ID -> runner program
	// gate, when set, holds each start exec (the registration is recorded
	// and the runner is still PREPARING) until it is closed; entered gets
	// the sandbox ID of a held start.
	gate    chan struct{}
	entered chan string
}

// hold holds the start execs until gate is closed.
func (p *programs) hold(gate chan struct{}, entered chan string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.gate, p.entered = gate, entered
}

func (p *programs) exec(ctx context.Context, sandboxID string, e ownsand.ExecParams) (*ownsand.ExecResult, error) {
	p.mu.Lock()
	p.commands = append(p.commands, e.Command)
	p.mu.Unlock()
	joined := strings.Join(e.Command, " ")
	if strings.Contains(joined, "--jitconfig") {
		p.mu.Lock()
		gate, entered := p.gate, p.entered
		p.mu.Unlock()
		if gate != nil {
			select {
			case entered <- sandboxID:
			default:
			}
			select {
			case <-gate:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		p.mu.Lock()
		if p.running[sandboxID] == nil {
			p.running[sandboxID] = &runningProgram{execID: e.ExecID, exited: make(chan struct{})}
		}
		p.mu.Unlock()
		if e.OnEvent != nil {
			now := time.Now()
			if err := e.OnEvent(ownsand.ExecEvent{Kind: ownsand.ExecEventStarted, ExecID: e.ExecID, StartTime: &now}); err != nil {
				return nil, err
			}
		}
		<-ctx.Done()
		return nil, ctx.Err()
	}
	code := int64(0)
	return &ownsand.ExecResult{ExecID: e.ExecID, Kind: ownsand.ExecResultExited, ExitCode: &code}, nil
}

func (p *programs) attach(ctx context.Context, sandboxID, execID string, ap ownsand.AttachParams) (*ownsand.ExecResult, error) {
	p.mu.Lock()
	program := p.running[sandboxID]
	p.mu.Unlock()
	if program == nil || program.execID != execID {
		return nil, connect.NewError(connect.CodeNotFound, nil)
	}
	if ap.OnEvent != nil {
		// OwnSand replays the started event of a running exec on attach.
		now := time.Now()
		if err := ap.OnEvent(ownsand.ExecEvent{Kind: ownsand.ExecEventStarted, ExecID: execID, StartTime: &now}); err != nil {
			return nil, err
		}
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-program.exited:
	}
	code := int64(0)
	return &ownsand.ExecResult{ExecID: program.execID, Kind: ownsand.ExecResultExited, ExitCode: &code}, nil
}

// exit ends the runner program of a sandbox.
func (p *programs) exit(sandboxID string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if program := p.running[sandboxID]; program != nil {
		select {
		case <-program.exited:
		default:
			close(program.exited)
		}
	}
}

func (p *programs) all() [][]string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([][]string(nil), p.commands...)
}

type ghWorld struct {
	// stopReconciler stops the reconciler that unlinkWorld runs.
	stopReconciler      func()
	manualRedelivery    bool
	labelClaimTimeout   time.Duration
	surplusAckTimeout   time.Duration
	surplusCloseTimeout time.Duration
	warmReclaimBudget   time.Duration
	env                 *testenv.Env
	os                  *ownsandfake.Fake
	gh                  *githubfake.Fake
	l                   *layers.Layers
	org                 testenv.Org
	osOrg               string
	progs               *programs
	reader              *sdkmetric.ManualReader
	ghLogs              *testenv.SafeBuffer
}

type worldOpts struct {
	unconfigured   bool
	manualDispatch bool
	warm           int32
	// labelClaimTimeout overrides the label claim cleanup budget when set.
	labelClaimTimeout time.Duration
	// surplusAckTimeout overrides the surplus acknowledgment budget when set.
	surplusAckTimeout time.Duration
	// surplusCloseTimeout overrides the surplus session close budget when set.
	surplusCloseTimeout time.Duration
	// warmReclaimTimeout overrides the provider call budget of a warm reclaim when set.
	warmReclaimTimeout time.Duration
	// createTimeout overrides the work engine's CreateSandbox budget when
	// set. A fixture that holds the fake CreateSandbox call open raises it
	// above the fixture's own deadline, so the engine's inner budget (one
	// second in testenv.FastWorkTiming) cannot end the held call first.
	createTimeout time.Duration
	// windowsGuests lets saved WINDOWS profiles route work (a fake OwnSand
	// stands in for the Windows OUTBOUND support that production lacks).
	windowsGuests bool
	// manualRedelivery turns off the redelivery lease component (a negative
	// RedeliveryInterval), so the scan that runs when the instance gets
	// the lease cannot redeliver staged deliveries and the test starts the
	// only scan itself with RedeliverOnce. Other lease components keep running.
	manualRedelivery bool
}

func newGHWorld(t *testing.T, o worldOpts, extra ...testenv.Option) *ghWorld {
	t.Helper()
	w := &ghWorld{os: ownsandfake.New(), l: &layers.Layers{}, progs: &programs{running: map[string]*runningProgram{}}, reader: sdkmetric.NewManualReader(),
		ghLogs: &testenv.SafeBuffer{}, manualRedelivery: o.manualRedelivery, labelClaimTimeout: o.labelClaimTimeout, surplusAckTimeout: o.surplusAckTimeout, surplusCloseTimeout: o.surplusCloseTimeout, warmReclaimBudget: o.warmReclaimTimeout}
	// The fake GitHub and the client use the clock of the control plane,
	// which exists only after testenv.New.
	var clock atomic.Pointer[testenv.Clock]
	now := func() time.Time {
		if c := clock.Load(); c != nil {
			return c.Now()
		}
		return time.Now()
	}
	w.gh = githubfake.New(now)
	t.Cleanup(w.gh.Server.Close)
	w.os.SetExec(w.progs.exec, w.progs.attach)
	opts := layers.Options{OwnSand: w.os, WindowsGuests: o.windowsGuests}
	if o.createTimeout > 0 {
		timing := testenv.FastWorkTiming()
		timing.CreateTimeout = o.createTimeout
		opts.WorkTiming = &timing
	}
	if !o.unconfigured {
		opts.GitHub = w.githubOptions(now)
	}
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(w.reader))
	options := []testenv.Option{testenv.WithLayerOptions(opts, w.l), func(ao *app.Options) {
		ao.Metrics = provider
		if o.manualDispatch {
			// Hold the lease elsewhere so only explicit passes run in the test.
			if _, err := ao.DB.Pool.Exec(t.Context(), "INSERT INTO instance_leases (lease_name, holder, expire_time) VALUES ($1, $2, $3)",
				lease.Name, "manual-dispatch", ao.Now().Add(time.Hour)); err != nil {
				t.Fatal(err)
			}
		}
	}}
	w.env = testenv.New(t, append(options, extra...)...)
	clock.Store(w.env.Clock)
	t.Cleanup(func() {
		if t.Failed() {
			for _, line := range strings.Split(w.env.Logs.String(), "\n") {
				if strings.Contains(line, `"level":"WARN"`) || strings.Contains(line, `"level":"ERROR"`) || strings.Contains(line, "state_changed") || strings.Contains(line, "github") {
					t.Log(line)
				}
			}
		}
	})
	w.gh.Target = w.env.Server.URL + "/webhooks/github"
	w.gh.TargetClient = w.env.Server.Client()
	w.org = w.env.NewOrg("alice")
	w.osOrg = api.NewID()
	key := "osk_" + strings.Repeat("a", 43)
	w.os.AddOrg(w.osOrg, key)
	if _, err := w.env.User(w.org.Admin).OwnSandLink.SetOwnSandLink(context.Background(), connect.NewRequest(&sandrunv1.SetOwnSandLinkRequest{
		OrganizationId: w.org.ID, OwnsandOrganizationId: w.osOrg, OwnsandApiKey: key})); err != nil {
		t.Fatal(err)
	}
	return w
}

func (w *ghWorld) githubOptions(now func() time.Time) github.Options {
	interval := time.Hour
	if w.manualRedelivery {
		interval = -1
	}
	return github.Options{
		Client:        githubapi.New(w.gh.Config(), nil, slog.New(slog.NewJSONHandler(w.ghLogs, nil)), now),
		WebhookSecret: w.gh.WebhookSecret,
		Timing:        github.Timing{SurplusInterval: 50 * time.Millisecond, RedeliveryInterval: interval, RedeliveryWindow: 24 * time.Hour, PrepareTimeout: time.Minute, RegistrationGiveUp: time.Minute, LabelClaimTimeout: w.labelClaimTimeout, SurplusAckTimeout: w.surplusAckTimeout, SurplusCloseTimeout: w.surplusCloseTimeout, WarmReclaimRemovalTimeout: w.warmReclaimBudget},
	}
}

func wantCode(t *testing.T, what string, err error, want connect.Code) {
	t.Helper()
	if got := testenv.Code(err); got != want {
		t.Fatalf("%s: code %v (%v), want %v", what, got, err, want)
	}
}

// pollT is the part of *testing.T that the polling helpers use. A test can
// stand in a recorder to observe the diagnostic of a failed poll.
type pollT interface {
	Helper()
	Fatalf(format string, args ...any)
	Context() context.Context
}

const (
	eventuallyWindow = 15 * time.Second
	staysWindow      = 700 * time.Millisecond
	// staysCallGrace is how long one observation call of stays may run past
	// the window before the call counts as stalled.
	staysCallGrace = 2 * time.Second
)

// pollState carries the context of the observation call that is running for
// a test, so the ghWorld observation helpers are bounded by the polling
// deadline without changing the signature of the callers of eventually/stays.
type pollState struct {
	ctx  context.Context
	what string
}

var pollStates sync.Map // pollT -> *pollState

// observeCtx returns the context an RPC observation must use: the polling
// context while eventually/stays runs the condition, the test context
// otherwise.
func observeCtx(t pollT) context.Context {
	if v, ok := pollStates.Load(t); ok {
		return v.(*pollState).ctx
	}
	return t.Context()
}

// observeFatal reports a failed RPC observation. Inside a polling helper the
// message names the fixture condition.
func observeFatal(t pollT, err error) {
	t.Helper()
	if v, ok := pollStates.Load(t); ok {
		t.Fatalf("observing %s: %v", v.(*pollState).what, err)
	}
	t.Fatalf("observation failed: %v", err)
}

// poll runs cond once with a context that ends at deadline.
func poll(t pollT, what string, deadline time.Time, cond func() bool) bool {
	t.Helper()
	ctx, cancel := context.WithDeadline(t.Context(), deadline)
	defer cancel()
	pollStates.Store(t, &pollState{ctx: ctx, what: what})
	defer pollStates.Delete(t)
	return cond()
}

func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	eventuallyWithin(t, eventuallyWindow, what, cond)
}

// eventuallyWithin polls cond until it reports true within window. A true
// observation that finishes after the deadline does not count: the fixture
// condition must hold inside the budget, so a late success is reported as the
// same timeout as a condition that never held.
func eventuallyWithin(t pollT, window time.Duration, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(window)
	for {
		var observedAt time.Time
		ok := poll(t, what, deadline, func() bool {
			held := cond()
			observedAt = time.Now()
			return held
		})
		if observedAt.After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		if ok {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func stays(t *testing.T, what string, cond func() bool) {
	t.Helper()
	staysWithin(t, staysWindow, staysCallGrace, what, cond)
}

// staysWithin requires cond to hold for the whole window. It samples cond
// every 50ms and takes one last sample at the end of the window (the final
// sleep is shortened to land on it), so a change in the last interval is
// reported instead of slipping past the loop exit.
func staysWithin(t pollT, window, grace time.Duration, what string, cond func() bool) {
	t.Helper()
	until := time.Now().Add(window)
	for {
		if !poll(t, what, until.Add(grace), cond) {
			t.Fatalf("%s changed", what)
		}
		remaining := time.Until(until)
		if remaining <= 0 {
			return
		}
		time.Sleep(min(50*time.Millisecond, remaining))
	}
}

// link installs the app on a GitHub organization and links it through
// the RPCs, as the console does.
func (w *ghWorld) link(t *testing.T, ghID int64, login string) *sandrunv1.GitHubInstallation {
	t.Helper()
	w.gh.AddInstallation(ghID, login, "Organization", "octo")
	state := w.installState(t, w.org.Admin)
	code := "code-" + strconv.FormatInt(ghID, 10)
	w.gh.AddCode(code, "octo")
	resp, err := w.env.User(w.org.Admin).GitHub.LinkGitHubInstallation(context.Background(), connect.NewRequest(&sandrunv1.LinkGitHubInstallationRequest{
		OrganizationId: w.org.ID, GithubInstallationId: ghID, Code: code, State: state}))
	if err != nil {
		t.Fatal(err)
	}
	return resp.Msg.GetInstallation()
}

func (w *ghWorld) installState(t *testing.T, user string) string {
	t.Helper()
	resp, err := w.env.User(user).GitHub.CreateGitHubInstallUrl(context.Background(), connect.NewRequest(&sandrunv1.CreateGitHubInstallUrlRequest{OrganizationId: w.org.ID}))
	if err != nil {
		t.Fatal(err)
	}
	_, state, ok := strings.Cut(resp.Msg.GetUrl(), "?state=")
	if !ok || state == "" {
		t.Fatalf("url %s", resp.Msg.GetUrl())
	}
	return state
}

func ghProfile(name string, warm int32) *sandrunv1.RunnerProfile {
	return &sandrunv1.RunnerProfile{
		Name: name, WorkloadKind: sandrunv1.WorkloadKind_WORKLOAD_KIND_GITHUB_JOB, GuestOs: sandrunv1.GuestOs_GUEST_OS_LINUX,
		Source:    &sandrunv1.RunnerProfile_BaseImage{BaseImage: sandrunv1.GuestOs_GUEST_OS_LINUX},
		Resources: &sandrunv1.Resources{VcpuCount: 2, MemoryMib: 2048, DiskGib: 10}, NetworkMode: sandrunv1.NetworkMode_NETWORK_MODE_OUTBOUND,
		IdleTtl: durationpb.New(time.Hour), MaxTtl: durationpb.New(4 * time.Hour), MaxQueueWait: durationpb.New(time.Hour), WarmCount: warm,
	}
}

func (w *ghWorld) createProfile(t *testing.T, p *sandrunv1.RunnerProfile) string {
	t.Helper()
	resp, err := w.env.User(w.org.Admin).Profile.CreateRunnerProfile(context.Background(), connect.NewRequest(&sandrunv1.CreateRunnerProfileRequest{OrganizationId: w.org.ID, Profile: p}))
	if err != nil {
		t.Fatal(err)
	}
	return resp.Msg.GetProfile().GetRunnerProfileId()
}

// job builds a workflow_job payload.
func job(action string, ghInstID, jobID int64, labels []string, runnerName string) map[string]any {
	wj := map[string]any{"id": jobID, "run_id": jobID * 10, "name": "build", "labels": labels, "status": action, "runner_name": nil}
	if runnerName != "" {
		wj["runner_name"] = runnerName
	}
	return map[string]any{"action": action, "installation": map[string]any{"id": ghInstID}, "repository": map[string]any{"full_name": "acme/app"},
		"sender": map[string]any{"login": "octo"}, "workflow_job": wj}
}

func installationEvent(action string, ghInstID int64, login string) map[string]any {
	return map[string]any{"action": action, "installation": map[string]any{"id": ghInstID, "account": map[string]any{"login": login, "type": "Organization"},
		"target_type": "Organization"}, "sender": map[string]any{"login": "octo"}}
}

func (w *ghWorld) send(t *testing.T, event string, payload any) string {
	t.Helper()
	guid, status := w.gh.Send(event, payload)
	if status != 204 {
		t.Fatalf("delivery of %s: status %d", event, status)
	}
	return guid
}

func (w *ghWorld) requests(t *testing.T) []*sandrunv1.Request {
	t.Helper()
	resp, err := w.env.User(w.org.Owner).Work.ListRequests(observeCtx(t), connect.NewRequest(&sandrunv1.ListRequestsRequest{OrganizationId: w.org.ID, IncludeEnded: true}))
	if err != nil {
		observeFatal(t, err)
	}
	return resp.Msg.GetRequests()
}

func (w *ghWorld) requestOfJob(t *testing.T, jobID int64) *sandrunv1.Request {
	t.Helper()
	for _, r := range w.requests(t) {
		if r.GetSourceKey() == strconv.FormatInt(jobID, 10) {
			return r
		}
	}
	return nil
}

func (w *ghWorld) runners(t *testing.T) []*sandrunv1.Runner {
	t.Helper()
	resp, err := w.env.User(w.org.Owner).Work.ListRunners(observeCtx(t), connect.NewRequest(&sandrunv1.ListRunnersRequest{OrganizationId: w.org.ID, IncludeEnded: true}))
	if err != nil {
		observeFatal(t, err)
	}
	return resp.Msg.GetRunners()
}

func (w *ghWorld) runner(t *testing.T, id string) *sandrunv1.Runner {
	t.Helper()
	resp, err := w.env.User(w.org.Owner).Work.GetRunner(observeCtx(t), connect.NewRequest(&sandrunv1.GetRunnerRequest{OrganizationId: w.org.ID, RunnerId: id}))
	if err != nil {
		observeFatal(t, err)
	}
	return resp.Msg.GetRunner()
}

func (w *ghWorld) runnersIn(t *testing.T, state sandrunv1.RunnerState) []*sandrunv1.Runner {
	t.Helper()
	var out []*sandrunv1.Runner
	for _, r := range w.runners(t) {
		if r.GetState() == state {
			out = append(out, r)
		}
	}
	return out
}

// warmSnapshot holds the runner counts that one ListRunners response
// yields. A poll that compares several counts derives all of them from one
// snapshot: separate reads can straddle a state change and then report a
// combination that never existed at one moment.
type warmSnapshot struct {
	// waitingByInstallation counts the WAITING_FOR_WORK runners per GitHub
	// installation.
	waitingByInstallation map[int64]int
	// waiting counts the WAITING_FOR_WORK runners of all installations.
	waiting int
	// total counts every runner in the response, ended runners included.
	total int
}

// newWarmSnapshot derives the counts from one ListRunners response.
func newWarmSnapshot(runners []*sandrunv1.Runner) warmSnapshot {
	s := warmSnapshot{waitingByInstallation: map[int64]int{}, total: len(runners)}
	for _, r := range runners {
		if r.GetState() == sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK {
			s.waitingByInstallation[r.GetGithubInstallationId()]++
			s.waiting++
		}
	}
	return s
}

// hasPools reports whether installations 501 and 502 hold exactly the given
// numbers of waiting runners and no other installation holds one.
func (s warmSnapshot) hasPools(want501, want502 int) bool {
	return s.waitingByInstallation[501] == want501 && s.waitingByInstallation[502] == want502 &&
		s.waiting == want501+want502
}

// runnerSnapshot reads the runner list once and derives every count from that
// single response.
func (w *ghWorld) runnerSnapshot(t *testing.T) warmSnapshot {
	t.Helper()
	return newWarmSnapshot(w.runners(t))
}

// webhookCounts returns sandrun_webhook_deliveries_total by result.
func (w *ghWorld) webhookCounts(t *testing.T) map[string]int64 {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := w.reader.Collect(context.Background(), &rm); err != nil {
		t.Fatal(err)
	}
	got := map[string]int64{}
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != "sandrun_webhook_deliveries" {
				continue
			}
			for _, dp := range m.Data.(metricdata.Sum[int64]).DataPoints {
				sender, _ := dp.Attributes.Value("sender")
				result, _ := dp.Attributes.Value("result")
				if sender.AsString() == "github" {
					got[result.AsString()] = dp.Value
				}
			}
		}
	}
	return got
}
