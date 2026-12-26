// SPDX-License-Identifier: FSL-1.1-ALv2

package work

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/api"
	"github.com/delinoio/mono/servers/sandrun-api/internal/db"
)

// pacingAdapter is a DEV_SESSION adapter whose preparation and start fail with
// the configured errors. It leaves every other method to the nil interface.
type pacingAdapter struct {
	Adapter
	prepareErr error
	startErr   error
}

func (pacingAdapter) Kind() sandrunv1.WorkloadKind {
	return sandrunv1.WorkloadKind_WORKLOAD_KIND_DEV_SESSION
}
func (pacingAdapter) BindsAtDispatch() bool { return true }
func (a pacingAdapter) Prepare(context.Context, *Guest) error {
	return a.prepareErr
}
func (a pacingAdapter) Start(context.Context, *Guest) (StartResult, error) {
	return StartResult{}, a.startErr
}

// newPacingEngine returns an engine whose pool is closed, so every runner
// failure write is rejected without PostgreSQL. The sandbox poll interval is
// the wait that a rejected write must produce.
func newPacingEngine(t *testing.T, timing Timing, logs *bytes.Buffer, adapters ...Adapter) *Engine {
	t.Helper()
	e := New(&api.Service{DB: &db.DB{Pool: newClosedPool(t)}, Logger: slog.New(slog.NewTextHandler(logs, nil)), Now: time.Now},
		nil, nil, nil, timing)
	for _, a := range adapters {
		e.RegisterAdapter(a)
	}
	return e
}

// TestStartFailureWriteRejectedPacing checks that every startup step that
// records a failure waits one sandbox poll interval after a rejected write.
// An immediate repeat would call OwnSand and the adapter again and retry the
// rejected transaction in a tight loop.
func TestStartFailureWriteRejectedPacing(t *testing.T) { //nolint:paralleltest // Not parallel: newClosedPool sets process environment variables with t.Setenv.
	const poll = 10 * time.Second
	running := &ownsandv1.Sandbox{SandboxId: "sandbox", State: ownsandv1.SandboxState_SANDBOX_STATE_RUNNING}
	ended := &ownsandv1.Sandbox{SandboxId: "sandbox", State: ownsandv1.SandboxState_SANDBOX_STATE_FAILED}
	prepareFailed := errors.New("install failed")
	startFailed := errors.New("start failed")
	for _, tc := range []struct {
		name     string
		state    sandrunv1.RunnerState
		sandbox  *ownsandv1.Sandbox
		adapters []Adapter
		run      func(ctx context.Context, e *Engine, c getSandboxClient, r *Runner) time.Duration
		// wantFailure is the number of rejected failure writes in one step.
		wantFailure int
		// wantWait is the wait that the step returns.
		wantWait time.Duration
	}{
		{
			name: "terminal sandbox while creating", state: runCreating, sandbox: ended,
			run: startupWait, wantFailure: 1, wantWait: poll,
		},
		{
			name: "terminal sandbox before start", state: runWarm, sandbox: ended,
			run: startupWait, wantFailure: 1, wantWait: poll,
		},
		{
			name: "no adapter", state: runPrep, sandbox: running,
			run: stepPreparingWait, wantFailure: 1, wantWait: poll,
		},
		{
			name: "prepare failed", state: runPrep, sandbox: running, adapters: []Adapter{pacingAdapter{prepareErr: prepareFailed}},
			run: stepPreparingWait, wantFailure: 1, wantWait: poll,
		},
		{
			name: "start failed", state: runWarm, sandbox: running, adapters: []Adapter{pacingAdapter{startErr: startFailed}},
			run: stepStartWait, wantFailure: 1, wantWait: poll,
		},
		{
			// A program start whose outcome is unknown keeps its exec and records
			// no failure: the recovery path is unchanged and waits for nothing.
			name: "uncertain pending start", state: runWarm, sandbox: running,
			adapters: []Adapter{pacingAdapter{startErr: ErrStartUnconfirmed}},
			run: func(ctx context.Context, e *Engine, c getSandboxClient, r *Runner) time.Duration {
				r.pendingProgramExecID = "exec"
				return stepStartWait(ctx, e, c, r)
			},
			wantFailure: 0, wantWait: 0,
		},
	} {
		t.Run(tc.name, func(t *testing.T) { //nolint:paralleltest // Not parallel: the parent test sets process environment variables.
			var logs bytes.Buffer
			e := newPacingEngine(t, Timing{SandboxPoll: poll, StartTimeout: time.Hour, CreateTimeout: time.Second}, &logs, tc.adapters...)
			synctest.Test(t, func(t *testing.T) {
				r := &Runner{ID: "runner", SandboxID: "sandbox", Kind: sandrunv1.WorkloadKind_WORKLOAD_KIND_DEV_SESSION,
					State: tc.state, CreateTime: time.Now(), UpdateTime: time.Now()}
				client := getSandboxClient{get: func(context.Context) (*ownsandv1.Sandbox, error) { return tc.sandbox, nil }}
				start := time.Now()
				got := tc.run(t.Context(), e, client, r)
				if got != tc.wantWait {
					t.Fatalf("wait after the step = %v, want %v\n%s", got, tc.wantWait, logs.String())
				}
				if elapsed := time.Since(start); elapsed != 0 {
					t.Fatalf("step blocked for %v, want it to return the wait to the driver", elapsed)
				}
				if n := strings.Count(logs.String(), "runner_start_failure_update_failed"); n != tc.wantFailure {
					t.Fatalf("rejected failure writes = %d, want %d\n%s", n, tc.wantFailure, logs.String())
				}
			})
		})
	}
}

func startupWait(ctx context.Context, e *Engine, c getSandboxClient, r *Runner) time.Duration {
	sb, next := e.startupSandbox(ctx, c, r)
	if sb != nil {
		return -1
	}
	return next
}

func stepPreparingWait(ctx context.Context, e *Engine, c getSandboxClient, r *Runner) time.Duration {
	return e.stepPreparing(ctx, c, r)
}

func stepStartWait(ctx context.Context, e *Engine, c getSandboxClient, r *Runner) time.Duration {
	return e.stepStart(ctx, c, r)
}
