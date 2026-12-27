// SPDX-License-Identifier: FSL-1.1-ALv2

package layers_test

import (
	"context"
	"errors"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"

	"github.com/delinoio/mono/go/ownsand"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/api"
	"github.com/delinoio/mono/servers/sandrun-api/internal/app"
	"github.com/delinoio/mono/servers/sandrun-api/internal/layers"
	"github.com/delinoio/mono/servers/sandrun-api/internal/ownsandclient/ownsandfake"
	"github.com/delinoio/mono/servers/sandrun-api/internal/testenv"
	"github.com/delinoio/mono/servers/sandrun-api/internal/work"
)

// exitCommitProbe observes the COMMIT of the program exit transaction. That
// transaction writes no row for a runner that left its active states, so no
// trigger can reject it. While reject is set, the probe fails a statement in
// the transaction first, so PostgreSQL rolls it back at COMMIT.
type exitCommitProbe struct {
	reject              atomic.Bool
	rejected, committed atomic.Int32
}

type exitCommitKey struct{}

func (p *exitCommitProbe) TraceQueryStart(ctx context.Context, conn *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	if data.SQL != "commit" || !calledFrom("/internal/work.(*Engine).programExited") {
		return ctx
	}
	if p.reject.Load() {
		// The error is the point: it aborts the open transaction. PgConn
		// sends the statement without the tracer.
		_, _ = conn.PgConn().Exec(ctx, "SELECT 1/0").ReadAll()
	}
	return context.WithValue(ctx, exitCommitKey{}, true)
}

func (p *exitCommitProbe) TraceQueryEnd(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryEndData) {
	if ctx.Value(exitCommitKey{}) == nil {
		return
	}
	if data.Err == nil && data.CommandTag.String() == "COMMIT" {
		p.committed.Add(1)
		return
	}
	p.rejected.Add(1)
}

// calledFrom reports whether a function whose name ends with suffix is on the
// stack of the calling goroutine.
func calledFrom(suffix string) bool {
	pc := make([]uintptr, 64)
	frames := runtime.CallersFrames(pc[:runtime.Callers(2, pc)])
	for {
		frame, more := frames.Next()
		if strings.HasSuffix(frame.Function, suffix) {
			return true
		}
		if !more {
			return false
		}
	}
}

// TestPendingProgramExitAfterRunnerLeftActiveStates covers the exit of a
// reserved exec that stayed pending until the user deleted the runner.
func TestPendingProgramExitAfterRunnerLeftActiveStates(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		// change moves the deleting runner away from what the follower
		// followed. It is empty when the runner still matches.
		change string
	}{
		{name: "pending exec"},
		{name: "other exec", change: "UPDATE runners SET pending_program_exec_id = gen_random_uuid() WHERE runner_id = $1"},
		{name: "other sandbox", change: "UPDATE runners SET ownsand_sandbox_id = gen_random_uuid() WHERE runner_id = $1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			testPendingProgramExit(t, tc.change)
		})
	}
}

func testPendingProgramExit(t *testing.T, change string) {
	t.Helper()
	fake := ownsandfake.New()
	l := &layers.Layers{}
	probe := &exitCommitProbe{}
	adapter := programAdapter{started: make(chan string, 1), unconfirmed: true}
	env := testenv.New(t, testenv.WithLayerOptions(layers.Options{OwnSand: fake}, l), testenv.WithQueryTracer(t, probe),
		testenv.WithExtension(func(r *app.Registry) error {
			l.Engine.RegisterAdapter(adapter)
			return nil
		}))
	w := &workWorld{world: &world{env: env, fake: fake, l: l, org: env.NewOrg("alice")}, osOrg: api.NewID()}
	fake.AddOrg(w.osOrg, ownsandKey('a'))
	if _, err := w.setLink(w.org.Admin, w.osOrg, ownsandKey('a')); err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	var targets programTargets
	attached := make(chan struct{}, 1)
	exit := make(chan struct{})
	code := int64(7)
	fake.SetExec(func(_ context.Context, sandboxID string, p ownsand.ExecParams) (*ownsand.ExecResult, error) {
		targets.recordExec(execTarget{sandboxID, p.ExecID})
		return &ownsand.ExecResult{ExecID: p.ExecID, Kind: ownsand.ExecResultExited, ExitCode: &code}, nil
	}, func(ctx context.Context, sandboxID, execID string, _ ownsand.AttachParams) (*ownsand.ExecResult, error) {
		targets.recordAttach(execTarget{sandboxID, execID})
		select {
		case attached <- struct{}{}:
		default:
		}
		select {
		case <-exit:
			return &ownsand.ExecResult{ExecID: execID, Kind: ownsand.ExecResultExited, ExitCode: &code}, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	})
	pp := devProfileProto("worker-test", 0, 0)
	pp.WorkloadKind, pp.WorkspacePath = sandrunv1.WorkloadKind_WORKLOAD_KIND_GITHUB_JOB, ""
	p, err := l.Profiles.Get(ctx, env.DB.Pool, w.org.ID, w.createProfile(t, pp))
	if err != nil {
		t.Fatal(err)
	}
	err = env.DB.InTx(ctx, func(tx pgx.Tx) error {
		_, _, err := l.Engine.CreateRequest(ctx, tx, work.NewRequest{Profile: p, Source: work.SourceGitHub, SourceKey: "test-req-1"})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	env.App.Service.WorkChanged(w.org.ID)
	var runnerID string
	select {
	case runnerID = <-adapter.started:
	case <-time.After(15 * time.Second):
		t.Fatal("the program did not start")
	}
	select {
	case <-attached:
	case <-time.After(15 * time.Second):
		t.Fatal("the follower did not attach")
	}
	if err := targets.check(); err != nil {
		t.Fatal(err)
	}
	original, ok := targets.original()
	if !ok {
		t.Fatal("the original Exec call was not observed")
	}

	// Keep the runner in DELETING while the follower settles the exit. The
	// hook runs before the fake looks up the sandbox, so it also holds the
	// deletion after a change moved the runner to an unknown sandbox.
	fake.SetDeleteHook(func(context.Context) error {
		return errors.New("sandbox deletion temporarily unavailable")
	})
	resp, err := env.User(w.org.Admin).Work.DeleteRunner(ctx, connect.NewRequest(&sandrunv1.DeleteRunnerRequest{
		OrganizationId: w.org.ID, RunnerId: runnerID,
	}))
	if err != nil || resp.Msg.GetRunner().GetState() != sandrunv1.RunnerState_RUNNER_STATE_DELETING {
		t.Fatalf("delete the runner: %v, %v", resp, err)
	}
	var saved, pending string
	err = env.DB.Pool.QueryRow(ctx, "SELECT COALESCE(program_exec_id::text, ''), COALESCE(pending_program_exec_id::text, '') FROM runners WHERE runner_id = $1", runnerID).
		Scan(&saved, &pending)
	if err != nil || saved != "" || pending != original.execID {
		t.Fatalf("deleting runner: saved exec %q, pending exec %q, want only the pending exec %q; error %v", saved, pending, original.execID, err)
	}
	if change != "" {
		if _, err := env.DB.Pool.Exec(ctx, change, runnerID); err != nil {
			t.Fatal(err)
		}
	}
	unchanged := func(r *sandrunv1.Runner) bool {
		return r.GetState() == sandrunv1.RunnerState_RUNNER_STATE_DELETING &&
			r.GetEndReason() == sandrunv1.RunnerEndReason_RUNNER_END_REASON_DELETED_BY_USER
	}

	probe.reject.Store(true)
	close(exit)
	eventually(t, "PostgreSQL rejecting the exit commit", func() bool { return probe.rejected.Load() > 0 })
	if settled := programExitSettledLogs(env.Logs.String()); len(settled) != 0 || probe.committed.Load() != 0 {
		t.Fatalf("a rejected exit commit settled the exit: %+v, %d commits", settled, probe.committed.Load())
	}
	probe.reject.Store(false)
	eventually(t, "the exit commit", func() bool { return probe.committed.Load() > 0 })

	if change != "" {
		w.staysRunner(t, "no settled log for a runner that the follower did not follow", runnerID, func(r *sandrunv1.Runner) bool {
			return unchanged(r) && len(programExitSettledLogs(env.Logs.String())) == 0
		})
		return
	}
	eventuallyProgramExitSettled(t, env.Logs.String, programExitSettled{
		RunnerID: runnerID, SandboxID: original.sandboxID, ExecID: original.execID,
		ResultKind: ownsand.ExecResultExited.String(), RunnerState: "DELETING", ExitCode: &code,
	})
	w.staysRunner(t, "the user's deletion", runnerID, unchanged)
	if settled := programExitSettledLogs(env.Logs.String()); len(settled) != 1 {
		t.Fatalf("settled exit logs: %+v, want one", settled)
	}
}
