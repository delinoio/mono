// SPDX-License-Identifier: FSL-1.1-ALv2

package layers_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/types/known/durationpb"

	"github.com/delinoio/mono/go/ownsand"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/protos/delino/sandrun/v1/sandrunv1connect"
	"github.com/delinoio/mono/servers/sandrun-api/internal/agent"
	"github.com/delinoio/mono/servers/sandrun-api/internal/api"
	"github.com/delinoio/mono/servers/sandrun-api/internal/layers"
	"github.com/delinoio/mono/servers/sandrun-api/internal/ownsandclient/ownsandfake"
	"github.com/delinoio/mono/servers/sandrun-api/internal/testenv"
	"github.com/delinoio/mono/servers/sandrun-api/internal/work"
)

// fastAgentTiming returns watcher and poller intervals for tests.
func fastAgentTiming() agent.Timing {
	return agent.Timing{SyncInterval: 50 * time.Millisecond, PollInterval: 50 * time.Millisecond, BackoffMin: 20 * time.Millisecond, BackoffMax: 200 * time.Millisecond}
}

// guestRecorder is the fake guest of agent session runners: setup scripts
// exit with 0, a runner program start script reports `started` and its
// program runs until the test ends it with exitProgram. It records every
// exec for the credential checks.
type guestRecorder struct {
	mu    sync.Mutex
	execs []ownsand.ExecParams
	// programs maps a sandbox ID to the exit channel of its program.
	programs map[string]chan int64
	started  map[string]string // sandbox ID -> start script
	// installCode is the exit code of install scripts (0: success).
	installCode int64
	// installTimedOut reports whether the install scripts exceeded their timeout.
	installTimedOut bool
	// holdProgramStart, when set, runs before a program exec reports Started,
	// so a test can keep the runner in PREPARING.
	holdProgramStart func(ctx context.Context, sandboxID string)
	// programAttach, when set, replaces the wait of an attach for the program
	// result, so a test can deliver a failure on the matching AttachExec stream.
	programAttach func(ctx context.Context, sandboxID, execID string) (*ownsand.ExecResult, error)
	// admitOnly, when set and true for a program exec, makes the exec report
	// Started without a guest start time, as OwnSand does for an admitted exec
	// in a paused sandbox.
	admitOnly func(sandboxID string) bool
	// attachStart, when set, chooses the Started event that an attach reports
	// before it waits for the program result.
	attachStart func(sandboxID, execID string) attachStartEvent
}

// attachStartEvent is the Started event of an attach to a program exec.
type attachStartEvent int

const (
	// attachNoStart reports no Started event.
	attachNoStart attachStartEvent = iota
	// attachAdmitted reports Started without a guest start time.
	attachAdmitted
	// attachStarted reports Started with a guest start time.
	attachStarted
)

func newGuestRecorder(fake *ownsandfake.Fake) *guestRecorder {
	g := &guestRecorder{programs: map[string]chan int64{}, started: map[string]string{}}
	fake.SetExec(func(ctx context.Context, sandboxID string, p ownsand.ExecParams) (*ownsand.ExecResult, error) {
		script := p.Command[len(p.Command)-1]
		g.mu.Lock()
		g.execs = append(g.execs, p)
		isProgram := strings.Contains(script, agent.LogFile)
		code := int64(0)
		timedOut := false
		if strings.Contains(script, "install") || strings.Contains(script, "irm ") {
			code = g.installCode
			timedOut = g.installTimedOut
		}
		if isProgram {
			g.started[sandboxID] = script
			if g.programs[sandboxID] == nil {
				g.programs[sandboxID] = make(chan int64, 1)
			}
		}
		g.mu.Unlock()
		if isProgram {
			g.mu.Lock()
			hold := g.holdProgramStart
			g.mu.Unlock()
			if hold != nil {
				hold(ctx, sandboxID)
			}
			// A real guest start carries its start time; a reserved exec
			// stays pending without it.
			started := ownsand.ExecEvent{Kind: ownsand.ExecEventStarted, ExecID: p.ExecID}
			g.mu.Lock()
			admitOnly := g.admitOnly != nil && g.admitOnly(sandboxID)
			g.mu.Unlock()
			if !admitOnly {
				now := time.Now()
				started.StartTime = &now
			}
			if err := p.OnEvent(started); err != nil {
				return nil, err
			}
		}
		return &ownsand.ExecResult{ExecID: p.ExecID, Kind: ownsand.ExecResultExited, ExitCode: &code, TimedOut: timedOut}, nil
	}, func(ctx context.Context, sandboxID, execID string, p ownsand.AttachParams) (*ownsand.ExecResult, error) {
		g.mu.Lock()
		ch := g.programs[sandboxID]
		attach := g.programAttach
		attachStart := g.attachStart
		g.mu.Unlock()
		if attachStart != nil {
			started := ownsand.ExecEvent{Kind: ownsand.ExecEventStarted, ExecID: execID}
			switch attachStart(sandboxID, execID) {
			case attachAdmitted:
				if err := p.OnEvent(started); err != nil {
					return nil, err
				}
			case attachStarted:
				now := time.Now()
				started.StartTime = &now
				if err := p.OnEvent(started); err != nil {
					return nil, err
				}
			}
		}
		if attach != nil {
			return attach(ctx, sandboxID, execID)
		}
		if ch == nil {
			<-ctx.Done()
			return nil, ctx.Err()
		}
		select {
		case code := <-ch:
			return &ownsand.ExecResult{ExecID: execID, Kind: ownsand.ExecResultExited, ExitCode: &code}, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	})
	return g
}

var (
	// errProgramNotRegistered reports an exit for a sandbox whose program start
	// the fake guest has not recorded.
	errProgramNotRegistered = errors.New("no program is registered for the sandbox")
	// errProgramExitQueued reports an exit for a sandbox whose program already
	// has a queued exit code that no attach has received.
	errProgramExitQueued = errors.New("a program exit is already queued for the sandbox")
)

// exitProgram queues the exit code of the program of a sandbox. It never
// blocks: it returns an error when the fake guest has not recorded a program
// start for the sandbox (errProgramNotRegistered), or when an earlier exit
// code is still queued (errProgramExitQueued). A failed send leaves the queued
// exit code intact.
func (g *guestRecorder) exitProgram(sandboxID string, code int64) error {
	g.mu.Lock()
	ch := g.programs[sandboxID]
	g.mu.Unlock()
	if ch == nil {
		return fmt.Errorf("exit program of sandbox %q: %w", sandboxID, errProgramNotRegistered)
	}
	select {
	case ch <- code:
		return nil
	default:
		return fmt.Errorf("exit program of sandbox %q: %w", sandboxID, errProgramExitQueued)
	}
}

// programStarts returns the exec IDs of the runner program starts that the
// guest received, in order.
func (g *guestRecorder) programStarts() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	var ids []string
	for _, p := range g.execs {
		if strings.Contains(p.Command[len(p.Command)-1], agent.LogFile) {
			ids = append(ids, p.ExecID)
		}
	}
	return ids
}

func (g *guestRecorder) startScript(sandboxID string) string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.started[sandboxID]
}

// all returns every exec command and environment value as one text.
func (g *guestRecorder) all() string {
	g.mu.Lock()
	defer g.mu.Unlock()
	var b strings.Builder
	for _, p := range g.execs {
		b.WriteString(strings.Join(p.Command, " "))
		for k, v := range p.Env {
			b.WriteString(" " + k + "=" + v)
		}
		b.WriteString("\n")
	}
	return b.String()
}

// agentWorld is an organization with an ACTIVE OwnSand link, the vendor
// fakes and the fake guest.
type agentWorld struct {
	*workWorld
	guest *guestRecorder
}

func newAgentWorld(t *testing.T, opts layers.Options, testOpts ...testenv.Option) *agentWorld {
	t.Helper()
	w := &world{fake: ownsandfake.New(), l: &layers.Layers{}}
	opts.OwnSand = w.fake
	if opts.AgentTiming == (agent.Timing{}) {
		opts.AgentTiming = fastAgentTiming()
	}
	w.env = testenv.New(t, append([]testenv.Option{testenv.WithLayerOptions(opts, w.l)}, testOpts...)...)
	w.org = w.env.NewOrg("alice")
	ww := &workWorld{world: w, osOrg: api.NewID()}
	w.fake.AddOrg(ww.osOrg, ownsandKey('a'))
	if _, err := w.setLink(w.org.Admin, ww.osOrg, ownsandKey('a')); err != nil {
		t.Fatal(err)
	}
	return &agentWorld{workWorld: ww, guest: newGuestRecorder(w.fake)}
}

func (w *agentWorld) createIntegration(t *testing.T, req *sandrunv1.CreateAgentIntegrationRequest) string {
	t.Helper()
	req.OrganizationId = w.org.ID
	resp, err := w.env.User(w.org.Admin).Integration.CreateAgentIntegration(context.Background(), connect.NewRequest(req))
	if err != nil {
		t.Fatal(err)
	}
	return resp.Msg.GetIntegration().GetAgentIntegrationId()
}

func agentProfileProto(name, integrationID string, guest sandrunv1.GuestOs, maxWait time.Duration) *sandrunv1.RunnerProfile {
	return &sandrunv1.RunnerProfile{
		Name: name, WorkloadKind: sandrunv1.WorkloadKind_WORKLOAD_KIND_AGENT_SESSION, AgentIntegrationId: integrationID,
		GuestOs: guest, Source: &sandrunv1.RunnerProfile_BaseImage{BaseImage: guest},
		Resources: &sandrunv1.Resources{VcpuCount: 2, MemoryMib: 2048, DiskGib: 10}, NetworkMode: sandrunv1.NetworkMode_NETWORK_MODE_OUTBOUND,
		IdleTtl: durationpb.New(time.Hour), MaxTtl: durationpb.New(4 * time.Hour), MaxQueueWait: durationpb.New(maxWait),
	}
}

// requests returns the requests of the organization, including ended ones.
func (w *agentWorld) requests(t *testing.T) []*sandrunv1.Request {
	t.Helper()
	requests, err := w.requestsCtx(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return requests
}

// requestsCtx is requests with a caller context, so a wait can bound the RPC and
// report its error from the test goroutine.
func (w *agentWorld) requestsCtx(ctx context.Context) ([]*sandrunv1.Request, error) {
	return listRequests(ctx, w.env.User(w.org.Owner).Work, w.org.ID)
}

// listRequests lists the requests of an organization, including ended ones. It
// reads every page and returns no requests when a page fails.
func listRequests(ctx context.Context, work sandrunv1connect.WorkServiceClient, organizationID string) ([]*sandrunv1.Request, error) {
	var requests []*sandrunv1.Request
	req := &sandrunv1.ListRequestsRequest{OrganizationId: organizationID, IncludeEnded: true}
	for {
		resp, err := work.ListRequests(ctx, connect.NewRequest(req))
		if err != nil {
			return nil, err
		}
		requests = append(requests, resp.Msg.GetRequests()...)
		req.PageToken = resp.Msg.GetNextPageToken()
		if req.PageToken == "" {
			return requests, nil
		}
	}
}

func (w *agentWorld) assertNoRequestsOrClaims(t *testing.T) {
	t.Helper()
	var requests, claims int
	if err := w.env.DB.Pool.QueryRow(t.Context(), `SELECT
		(SELECT count(*) FROM requests WHERE organization_id = $1),
		(SELECT count(*) FROM agent_claims WHERE organization_id = $1)`, w.org.ID).Scan(&requests, &claims); err != nil {
		t.Fatal(err)
	}
	if requests != 0 || claims != 0 {
		t.Fatalf("%d requests and %d claims, want none", requests, claims)
	}
}

// requestBySource waits for the request with a source key and returns it.
func (w *agentWorld) requestBySource(t *testing.T, key string) *sandrunv1.Request {
	t.Helper()
	var out *sandrunv1.Request
	eventuallyCtx(t, "request "+key, func(ctx context.Context) (bool, error) {
		requests, err := w.requestsCtx(ctx)
		if err != nil {
			return false, err
		}
		for _, r := range requests {
			if r.GetSourceKey() == key {
				out = r
				return true, nil
			}
		}
		return false, nil
	})
	return out
}

func (w *agentWorld) request(t *testing.T, id string) *sandrunv1.Request {
	t.Helper()
	r, err := getRequest(context.Background(), w.env.User(w.org.Owner).Work, w.org.ID, id)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// requestCtx reads a request under ctx so a stalled GetRequest returns the RPC
// error when the observation window ends.
func (w *agentWorld) requestCtx(ctx context.Context, id string) (*sandrunv1.Request, error) {
	return getRequest(ctx, w.env.User(w.org.Owner).Work, w.org.ID, id)
}

// eventuallyBoundRunner waits until the request is bound to a runner for which
// cond holds and returns that runner. Every read of the request and the runner
// runs under the deadline of the wait.
func (w *agentWorld) eventuallyBoundRunner(t *testing.T, what, requestID string, cond func(*sandrunv1.Runner) bool) *sandrunv1.Runner {
	t.Helper()
	var runner *sandrunv1.Runner
	eventuallyCtx(t, what, func(ctx context.Context) (bool, error) {
		request, err := w.requestCtx(ctx, requestID)
		if err != nil || request.GetRunnerId() == "" {
			return false, err
		}
		got, err := w.runnerCtx(ctx, request.GetRunnerId())
		if err != nil {
			return false, err
		}
		runner = got
		return cond(runner), nil
	})
	return runner
}

// getRequest reads one request. The caller context bounds the RPC, so a stalled
// server cannot outlive the deadline of a wait.
func getRequest(ctx context.Context, work sandrunv1connect.WorkServiceClient, organizationID, id string) (*sandrunv1.Request, error) {
	resp, err := work.GetRequest(ctx, connect.NewRequest(&sandrunv1.GetRequestRequest{OrganizationId: organizationID, RequestId: id}))
	if err != nil {
		return nil, err
	}
	return resp.Msg.GetRequest(), nil
}

// waitRequestState polls a request until it reaches state. Every read runs under
// ctx, the shared deadline of the wait, so a stalled GetRequest ends the wait
// with the expected-state timeout report instead of hanging the test.
func waitRequestState(ctx context.Context, work sandrunv1connect.WorkServiceClient, organizationID, id string, state sandrunv1.RequestState) (*sandrunv1.Request, error) {
	var r *sandrunv1.Request
	err := waitObservedUntil(ctx, "request "+state.String(), func(ctx context.Context) (bool, error) {
		got, err := getRequest(ctx, work, organizationID, id)
		if err != nil {
			return false, err
		}
		r = got
		return r.GetState() == state, nil
	})
	return r, err
}

func (w *agentWorld) waitRequest(t *testing.T, id string, state sandrunv1.RequestState) *sandrunv1.Request {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), observeBudget)
	defer cancel()
	r, err := waitRequestState(ctx, w.env.User(w.org.Owner).Work, w.org.ID, id, state)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// waitRunnerState polls a runner until it reaches state. Every read runs under
// ctx, the shared deadline of the wait, so a stalled GetRunner ends the wait
// with the expected-state timeout report instead of hanging the test.
func waitRunnerState(ctx context.Context, work sandrunv1connect.WorkServiceClient, organizationID, id string, state sandrunv1.RunnerState) (*sandrunv1.Runner, error) {
	var r *sandrunv1.Runner
	err := waitObservedUntil(ctx, "runner "+state.String(), func(ctx context.Context) (bool, error) {
		got, err := getRunner(ctx, work, organizationID, id)
		if err != nil {
			return false, err
		}
		r = got
		return r.GetState() == state, nil
	})
	return r, err
}

func (w *agentWorld) waitRunner(t *testing.T, id string, state sandrunv1.RunnerState) *sandrunv1.Runner {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), observeBudget)
	defer cancel()
	r, err := waitRunnerState(ctx, w.env.User(w.org.Owner).Work, w.org.ID, id, state)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func (w *agentWorld) cancel(t *testing.T, id string) {
	t.Helper()
	if _, err := w.env.User(w.org.Admin).Work.CancelRequest(context.Background(), connect.NewRequest(&sandrunv1.CancelRequestRequest{OrganizationId: w.org.ID, RequestId: id})); err != nil {
		t.Fatal(err)
	}
}

// endHeldRequest ends an open request without a release of its vendor claim,
// so the claim poller must release it.
func (w *agentWorld) endHeldRequest(ctx context.Context, id string, end work.RequestEnd) (*work.Request, error) {
	var ended *work.Request
	err := w.env.DB.InTx(ctx, func(tx pgx.Tx) error {
		var err error
		ended, err = w.l.Engine.EndRequestTx(ctx, tx, id, end)
		return err
	})
	return ended, err
}
