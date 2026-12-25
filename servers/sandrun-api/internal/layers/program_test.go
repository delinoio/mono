// SPDX-License-Identifier: FSL-1.1-ALv2

package layers_test

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"

	"github.com/delinoio/mono/go/ownsand"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/agent"
	"github.com/delinoio/mono/servers/sandrun-api/internal/api"
	"github.com/delinoio/mono/servers/sandrun-api/internal/app"
	"github.com/delinoio/mono/servers/sandrun-api/internal/layers"
	"github.com/delinoio/mono/servers/sandrun-api/internal/ownsandclient/ownsandfake"
	"github.com/delinoio/mono/servers/sandrun-api/internal/testenv"
	"github.com/delinoio/mono/servers/sandrun-api/internal/work"
)

// programAdapter is a test AGENT_SESSION adapter that starts a runner
// program, as the vendor layers will.
type programAdapter struct {
	work.BaseAdapter
	started chan string
}

func (programAdapter) Kind() sandrunv1.WorkloadKind {
	return sandrunv1.WorkloadKind_WORKLOAD_KIND_AGENT_SESSION
}
func (programAdapter) BindsAtDispatch() bool                      { return true }
func (programAdapter) Prepare(context.Context, *work.Guest) error { return nil }
func (programAdapter) ProgramExited(req *work.Request, res *ownsand.ExecResult) (work.RequestEnd, bool) {
	return new(agent.Adapter).ProgramExited(req, res)
}
func (a programAdapter) Start(ctx context.Context, g *work.Guest) (work.StartResult, error) {
	execID := g.ProgramExecID
	if execID == "" {
		execID = api.NewID()
	}
	if _, err := g.Client.Exec(ctx, g.Runner.SandboxID, ownsand.ExecParams{ExecID: execID, Command: []string{"agent", "worker", "start"}}); err != nil {
		return work.StartResult{}, err
	}
	a.started <- g.Runner.ID
	return work.StartResult{ProgramExecID: execID}, nil
}

// execTarget is the sandbox and exec that one OwnSand call addresses.
type execTarget struct{ sandboxID, execID string }

// programTargets records the target of the original Exec call and of every
// AttachExec call. The fake calls its callbacks on the follower's goroutine, so
// the callbacks only record. The test goroutine calls check and fails the test,
// because a callback must not fail it after the test ended.
type programTargets struct {
	mu       sync.Mutex
	execs    []execTarget
	attaches []execTarget
}

func (p *programTargets) recordExec(t execTarget) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.execs = append(p.execs, t)
}

func (p *programTargets) recordAttach(t execTarget) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.attaches = append(p.attaches, t)
}

// check reports the first attach whose sandbox or exec differs from the one the
// original Exec call observed. It compares every attach with the Exec call
// rather than with the first attach, so an attach that is wrong in the same
// way each time still fails.
func (p *programTargets) check() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.execs) != 1 {
		return fmt.Errorf("observed %d Exec calls (%+v), want one original Exec call", len(p.execs), p.execs)
	}
	original := p.execs[0]
	for i, attach := range p.attaches {
		if attach != original {
			return fmt.Errorf("attach %d targeted sandbox %q exec %q, but the original Exec call observed sandbox %q exec %q",
				i+1, attach.sandboxID, attach.execID, original.sandboxID, original.execID)
		}
	}
	return nil
}

// original returns the target of the original Exec call.
func (p *programTargets) original() (execTarget, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.execs) == 0 {
		return execTarget{}, false
	}
	return p.execs[0], true
}

// programExitSettled is one runner_program_exit_settled log: a program exit
// transaction that committed.
type programExitSettled struct {
	RunnerID    string `json:"runner_id"`
	SandboxID   string `json:"sandbox_id"`
	ExecID      string `json:"exec_id"`
	ResultKind  string `json:"result_kind"`
	RunnerState string `json:"runner_state"`
	ExitCode    *int64 `json:"exit_code"`
}

// programExitSettledLogs returns the committed program exit transactions that
// the logs record. Only a transaction that committed logs one, so neither an
// attach nor a rejected commit shows up here.
func programExitSettledLogs(logs string) []programExitSettled {
	var settled []programExitSettled
	scanner := bufio.NewScanner(strings.NewReader(logs))
	scanner.Buffer(nil, 1<<20)
	for scanner.Scan() {
		var line struct {
			Msg string `json:"msg"`
			programExitSettled
		}
		if json.Unmarshal(scanner.Bytes(), &line) == nil && line.Msg == "runner_program_exit_settled" {
			settled = append(settled, line.programExitSettled)
		}
	}
	return settled
}

// eventuallyProgramExitSettled waits for the log of a committed program exit
// transaction that equals want. It fails with the settled logs that it saw, so
// a follower that never completed the retry shows as such.
func eventuallyProgramExitSettled(t *testing.T, logs func() string, want programExitSettled) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for {
		settled := programExitSettledLogs(logs())
		for _, got := range settled {
			if got.RunnerID == want.RunnerID && got.SandboxID == want.SandboxID && got.ExecID == want.ExecID &&
				got.ResultKind == want.ResultKind && got.RunnerState == want.RunnerState &&
				got.ExitCode != nil && want.ExitCode != nil && *got.ExitCode == *want.ExitCode {
				return
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("the program exit retry did not commit its exit transaction for runner %s sandbox %s exec %s (%s, exit code %d) while the runner was %s; committed exit transactions: %+v",
				want.RunnerID, want.SandboxID, want.ExecID, want.ResultKind, *want.ExitCode, want.RunnerState, settled)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestProgramExitSettledLogs(t *testing.T) {
	t.Parallel()
	logs := strings.Join([]string{
		`{"msg":"runner_program_exit_failed","runner_id":"r1"}`,
		`{"msg":"runner_state_changed","runner_id":"r1","sandbox_id":"s1","state":"DELETING"}`,
		`not json`,
		`{"msg":"runner_program_exit_settled","runner_id":"r1","sandbox_id":"s1","exec_id":"e1","result_kind":"exited","runner_state":"DELETING","exit_code":7}`,
		`{"msg":"runner_program_exit_settled","runner_id":"r2","sandbox_id":"s2","exec_id":"e2","result_kind":"failed","runner_state":"BUSY"}`,
	}, "\n")
	code := int64(7)
	want := []programExitSettled{
		{RunnerID: "r1", SandboxID: "s1", ExecID: "e1", ResultKind: "exited", RunnerState: "DELETING", ExitCode: &code},
		{RunnerID: "r2", SandboxID: "s2", ExecID: "e2", ResultKind: "failed", RunnerState: "BUSY"},
	}
	got := programExitSettledLogs(logs)
	if len(got) != len(want) {
		t.Fatalf("settled logs = %+v, want %+v", got, want)
	}
	for i := range want {
		if got[i].RunnerID != want[i].RunnerID || got[i].SandboxID != want[i].SandboxID || got[i].ExecID != want[i].ExecID ||
			got[i].ResultKind != want[i].ResultKind || got[i].RunnerState != want[i].RunnerState || (got[i].ExitCode == nil) != (want[i].ExitCode == nil) ||
			(got[i].ExitCode != nil && *got[i].ExitCode != *want[i].ExitCode) {
			t.Fatalf("settled log %d = %+v, want %+v", i, got[i], want[i])
		}
	}
}

func TestProgramTargetsCheck(t *testing.T) {
	t.Parallel()
	original := execTarget{"sandbox-1", "exec-1"}
	wrongExec := execTarget{"sandbox-1", "exec-2"}
	wrongSandbox := execTarget{"sandbox-2", "exec-1"}
	for _, tc := range []struct {
		name     string
		execs    []execTarget
		attaches []execTarget
		wantErr  string
	}{
		{name: "matching attach and retry", execs: []execTarget{original}, attaches: []execTarget{original, original}},
		{name: "no attach yet", execs: []execTarget{original}},
		{name: "wrong exec on every attach", execs: []execTarget{original}, attaches: []execTarget{wrongExec, wrongExec},
			wantErr: `attach 1 targeted sandbox "sandbox-1" exec "exec-2", but the original Exec call observed sandbox "sandbox-1" exec "exec-1"`},
		{name: "wrong exec on the retry", execs: []execTarget{original}, attaches: []execTarget{original, wrongExec},
			wantErr: `attach 2 targeted sandbox "sandbox-1" exec "exec-2", but the original Exec call observed sandbox "sandbox-1" exec "exec-1"`},
		{name: "wrong sandbox", execs: []execTarget{original}, attaches: []execTarget{wrongSandbox},
			wantErr: `attach 1 targeted sandbox "sandbox-2" exec "exec-1", but the original Exec call observed sandbox "sandbox-1" exec "exec-1"`},
		{name: "no original exec", attaches: []execTarget{original}, wantErr: "observed 0 Exec calls"},
		{name: "second exec", execs: []execTarget{original, original}, wantErr: "observed 2 Exec calls"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var p programTargets
			for _, e := range tc.execs {
				p.recordExec(e)
			}
			for _, a := range tc.attaches {
				p.recordAttach(a)
			}
			err := p.check()
			switch {
			case tc.wantErr == "" && err != nil:
				t.Fatalf("unexpected mismatch: %v", err)
			case tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)):
				t.Fatalf("check = %v, want an error containing %q", err, tc.wantErr)
			}
		})
	}
}

type programAttachScenario int

const (
	attachOnce programAttachScenario = iota
	attachAfterKeyRotation
	attachAfterInactiveLink
	attachNotFound
	attachIntermediaryNotFound
)

type runnerProgramCase struct {
	name         string
	exitCode     int64
	spawnFailure bool
	runnerReason sandrunv1.RunnerEndReason
	requestEnd   work.RequestEnd
	endRequest   bool
	deleteRunner bool
	attach       programAttachScenario
}

func TestRunnerProgramLifecycle(t *testing.T) {
	t.Parallel()
	for _, tc := range []runnerProgramCase{
		{
			name: "successful exit", runnerReason: sandrunv1.RunnerEndReason_RUNNER_END_REASON_WORK_DONE,
			requestEnd: work.RequestEnd{State: sandrunv1.RequestState_REQUEST_STATE_ENDED, Reason: sandrunv1.RequestEndReason_REQUEST_END_REASON_COMPLETED},
		},
		{
			name: "key rotation during attach", attach: attachAfterKeyRotation,
			runnerReason: sandrunv1.RunnerEndReason_RUNNER_END_REASON_WORK_DONE,
			requestEnd:   work.RequestEnd{State: sandrunv1.RequestState_REQUEST_STATE_ENDED, Reason: sandrunv1.RequestEndReason_REQUEST_END_REASON_COMPLETED},
		},
		{
			name: "temporarily inactive link", attach: attachAfterInactiveLink,
			runnerReason: sandrunv1.RunnerEndReason_RUNNER_END_REASON_WORK_DONE,
			requestEnd:   work.RequestEnd{State: sandrunv1.RequestState_REQUEST_STATE_ENDED, Reason: sandrunv1.RequestEndReason_REQUEST_END_REASON_COMPLETED},
		},
		{
			name: "exec not found", attach: attachNotFound,
		},
		{
			// An intermediary's 404 is not an answer from OwnSand, so the
			// follower keeps the exec ID and records the later exit.
			name: "intermediary not found", attach: attachIntermediaryNotFound,
			runnerReason: sandrunv1.RunnerEndReason_RUNNER_END_REASON_WORK_DONE,
			requestEnd:   work.RequestEnd{State: sandrunv1.RequestState_REQUEST_STATE_ENDED, Reason: sandrunv1.RequestEndReason_REQUEST_END_REASON_COMPLETED},
		},
		{
			name: "nonzero exit", exitCode: 7, runnerReason: sandrunv1.RunnerEndReason_RUNNER_END_REASON_WORK_DONE,
			requestEnd: work.RequestEnd{State: sandrunv1.RequestState_REQUEST_STATE_FAILED, Reason: sandrunv1.RequestEndReason_REQUEST_END_REASON_RUNNER_LOST},
		},
		{
			name: "spawn failure after work assignment", spawnFailure: true,
			runnerReason: sandrunv1.RunnerEndReason_RUNNER_END_REASON_WORK_DONE,
			requestEnd:   work.RequestEnd{State: sandrunv1.RequestState_REQUEST_STATE_FAILED, Reason: sandrunv1.RequestEndReason_REQUEST_END_REASON_RUNNER_LOST},
		},
		{
			name: "request ends during retry", endRequest: true, runnerReason: sandrunv1.RunnerEndReason_RUNNER_END_REASON_WORK_DONE,
			requestEnd: work.RequestEnd{State: sandrunv1.RequestState_REQUEST_STATE_CANCELED, Reason: sandrunv1.RequestEndReason_REQUEST_END_REASON_CANCELED_BY_USER},
		},
		{
			name: "runner deletion during retry", deleteRunner: true, runnerReason: sandrunv1.RunnerEndReason_RUNNER_END_REASON_DELETED_BY_USER,
			requestEnd: work.RequestEnd{State: sandrunv1.RequestState_REQUEST_STATE_FAILED, Reason: sandrunv1.RequestEndReason_REQUEST_END_REASON_RUNNER_LOST},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			testRunnerProgramExit(t, tc)
		})
	}
}

func testRunnerProgramExit(t *testing.T, tc runnerProgramCase) {
	t.Helper()
	fake := ownsandfake.New()
	l := &layers.Layers{}
	adapter := programAdapter{started: make(chan string, 1)}
	env := testenv.New(t, testenv.WithLayerOptions(layers.Options{OwnSand: fake}, l), testenv.WithExtension(func(r *app.Registry) error {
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
	firstAttach := make(chan execTarget, 1)
	allowRetry := make(chan struct{})
	exit := make(chan struct{})
	first := true // Only the program follower calls AttachExec.
	// The exec callback is the original Exec boundary: it records the sandbox
	// and exec ID that the adapter sent, and otherwise acts like the fake's
	// default exec.
	exec := func(_ context.Context, sandboxID string, p ownsand.ExecParams) (*ownsand.ExecResult, error) {
		targets.recordExec(execTarget{sandboxID, p.ExecID})
		code := int64(0)
		return &ownsand.ExecResult{ExecID: p.ExecID, Kind: ownsand.ExecResultExited, ExitCode: &code}, nil
	}
	fake.SetExec(exec, func(ctx context.Context, sandboxID, execID string, _ ownsand.AttachParams) (*ownsand.ExecResult, error) {
		target := execTarget{sandboxID, execID}
		targets.recordAttach(target)
		if first {
			first = false
			firstAttach <- target
			switch tc.attach {
			case attachNotFound:
				return nil, connect.NewWireError(connect.CodeNotFound, errors.New("exec not found"))
			case attachIntermediaryNotFound:
				// A non-wire error is what the SDK returns when an intermediary
				// 404 outlasts its recovery window.
				return nil, connect.NewError(connect.CodeNotFound, errors.New("relay authorization returned HTTP 404"))
			case attachAfterKeyRotation, attachAfterInactiveLink:
				select {
				case <-allowRetry:
				case <-ctx.Done():
					return nil, ctx.Err()
				}
				if tc.attach == attachAfterKeyRotation {
					return nil, connect.NewWireError(connect.CodeUnauthenticated, errors.New("old key revoked"))
				}
				return nil, connect.NewError(connect.CodeUnavailable, errors.New("attach interrupted"))
			}
		}
		select {
		case <-exit:
			if tc.spawnFailure {
				return &ownsand.ExecResult{ExecID: execID, Kind: ownsand.ExecResultFailed}, nil
			}
			return &ownsand.ExecResult{ExecID: execID, Kind: ownsand.ExecResultExited, ExitCode: &tc.exitCode}, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	})
	in, err := env.User(w.org.Admin).Integration.CreateAgentIntegration(ctx, connect.NewRequest(&sandrunv1.CreateAgentIntegrationRequest{OrganizationId: w.org.ID,
		Vendor: sandrunv1.AgentVendor_AGENT_VENDOR_CURSOR, Name: "cursor",
		Settings:    &sandrunv1.CreateAgentIntegrationRequest_Cursor{Cursor: &sandrunv1.CursorSettings{PoolName: "pool"}},
		Credentials: &sandrunv1.CreateAgentIntegrationRequest_CursorCredentials{CursorCredentials: &sandrunv1.CursorCredentials{ServiceAccountApiKey: "k"}}}))
	if err != nil {
		t.Fatal(err)
	}
	pp := devProfileProto("agent", 0, 0)
	pp.WorkloadKind, pp.WorkspacePath, pp.AgentIntegrationId = sandrunv1.WorkloadKind_WORKLOAD_KIND_AGENT_SESSION, "", in.Msg.GetIntegration().GetAgentIntegrationId()
	profileID := w.createProfile(t, pp)
	p, err := l.Profiles.Get(ctx, env.DB.Pool, w.org.ID, profileID)
	if err != nil {
		t.Fatal(err)
	}
	var req *work.Request
	err = env.DB.InTx(ctx, func(tx pgx.Tx) error {
		var created bool
		req, created, err = l.Engine.CreateRequest(ctx, tx, work.NewRequest{Profile: p, Source: work.SourceCursor, SourceKey: "cursor-req-1"})
		if err == nil && !created {
			err = errors.New("not created")
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	// A repeated claim does not create a second request.
	err = env.DB.InTx(ctx, func(tx pgx.Tx) error {
		again, created, err := l.Engine.CreateRequest(ctx, tx, work.NewRequest{Profile: p, Source: work.SourceCursor, SourceKey: "cursor-req-1"})
		if err == nil && (created || again.ID != req.ID) {
			err = errors.New("second request")
		}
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
	w.eventuallyRunner(t, "WAITING_FOR_WORK", runnerID, func(r *sandrunv1.Runner) bool {
		return r.GetState() == sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK
	})
	if err := l.Engine.MarkBusy(ctx, w.org.ID, runnerID, ""); err != nil {
		t.Fatal(err)
	}
	select {
	case <-firstAttach:
	case <-time.After(15 * time.Second):
		t.Fatal("the follower did not attach")
	}
	// Check the first attach before a scenario can return early.
	if err := targets.check(); err != nil {
		t.Fatal(err)
	}
	active := sandrunv1.OwnSandLinkState_OWN_SAND_LINK_STATE_ACTIVE
	switch tc.attach {
	case attachAfterKeyRotation:
		fake.AddOrg(w.osOrg, ownsandKey('b'))
		replacement, err := w.setLink(w.org.Admin, w.osOrg, ownsandKey('b'))
		if err != nil || replacement.GetState() != active {
			t.Fatalf("replace the OwnSand key: %v, %v", replacement, err)
		}
		close(allowRetry)
	case attachAfterInactiveLink:
		const setLinkState = "UPDATE ownsand_links SET state = $2 WHERE organization_id = $1"
		if _, err := env.DB.Pool.Exec(ctx, setLinkState, w.org.ID, int16(sandrunv1.OwnSandLinkState_OWN_SAND_LINK_STATE_INVALID)); err != nil {
			t.Fatal(err)
		}
		close(allowRetry)
		eventually(t, "the interrupted attach", func() bool {
			return strings.Contains(env.Logs.String(), `"rpc":"AttachExec","code":"unavailable"`)
		})
		stays(t, "attach count while the link is inactive", func() bool { return fake.Calls("AttachExec") == 1 })
		if _, err := env.DB.Pool.Exec(ctx, setLinkState, w.org.ID, int16(active)); err != nil {
			t.Fatal(err)
		}
	case attachIntermediaryNotFound:
		eventually(t, "the retried attach", func() bool { return fake.Calls("AttachExec") >= 2 })
	case attachNotFound:
		w.staysRunner(t, "busy runner with one attach after not_found", runnerID, func(r *sandrunv1.Runner) bool {
			return fake.Calls("AttachExec") == 1 && r.GetState() == sandrunv1.RunnerState_RUNNER_STATE_BUSY
		})
		if err := targets.check(); err != nil {
			t.Fatal(err)
		}
		return
	}
	restore := env.FailProgramExitCommits()
	close(exit)
	eventually(t, "PostgreSQL rejecting the exit commit", func() bool {
		return strings.Contains(env.Logs.String(), "injected program exit commit failure")
	})
	got, err := l.Engine.GetRequest(ctx, env.DB.Pool, w.org.ID, req.ID)
	if err != nil || got.State != sandrunv1.RequestState_REQUEST_STATE_RUNNING || got.StartTime == nil ||
		w.runner(t, runnerID).GetState() != sandrunv1.RunnerState_RUNNER_STATE_BUSY || fake.Active(w.osOrg) != 1 {
		t.Fatalf("after failed commit: request %+v, error %v", got, err)
	}
	// The attach that returned the exit result was recorded before it returned.
	if err := targets.check(); err != nil {
		t.Fatal(err)
	}
	if tc.attach == attachAfterKeyRotation {
		lk, err := env.User(w.org.Admin).OwnSandLink.GetOwnSandLink(ctx, connect.NewRequest(&sandrunv1.GetOwnSandLinkRequest{OrganizationId: w.org.ID}))
		if err != nil || lk.Msg.GetLink().GetState() != active {
			t.Fatalf("late rejection of the old key affected the active link: %v, %v", lk, err)
		}
	}
	if tc.endRequest {
		if _, err := l.Engine.EndRequest(ctx, w.org.ID, req.ID, tc.requestEnd); err != nil {
			t.Fatal(err)
		}
	}
	if tc.deleteRunner {
		// Keep the runner in DELETING while the follower retries the exit.
		fake.Update(w.osOrg, func(o *ownsandfake.Org) { o.DeleteError = errors.New("sandbox deletion temporarily unavailable") })
		resp, err := env.User(w.org.Admin).Work.DeleteRunner(ctx, connect.NewRequest(&sandrunv1.DeleteRunnerRequest{
			OrganizationId: w.org.ID, RunnerId: runnerID,
		}))
		if err != nil || resp.Msg.GetRunner().GetState() != sandrunv1.RunnerState_RUNNER_STATE_DELETING {
			t.Fatalf("start concurrent deletion: %v, %v", resp, err)
		}
	}
	restore()
	if tc.deleteRunner {
		// The user's deletion alone makes the runner DELETING with the
		// DELETED_BY_USER reason, so the state cannot show that the follower
		// finished the retry. Wait for the committed exit transaction of the
		// original exec and result, which runs under the runner's lock while
		// the runner is DELETING. The injected failure rejected every earlier
		// attempt, and a repeated attach does not log one. Fake sandbox
		// deletion stays blocked until then.
		original, ok := targets.original()
		if !ok {
			t.Fatal("the original Exec call was not observed")
		}
		wantExit := programExitSettled{
			RunnerID: runnerID, SandboxID: original.sandboxID, ExecID: original.execID,
			ResultKind: ownsand.ExecResultExited.String(), RunnerState: "DELETING", ExitCode: &tc.exitCode,
		}
		eventuallyProgramExitSettled(t, env.Logs.String, wantExit)
		w.staysRunner(t, "the user's deletion", runnerID, func(r *sandrunv1.Runner) bool {
			return r.GetState() == sandrunv1.RunnerState_RUNNER_STATE_DELETING && r.GetEndReason() == tc.runnerReason
		})
		fake.Update(w.osOrg, func(o *ownsandfake.Org) { o.DeleteError = nil })
	}
	w.eventuallyRunner(t, "runner deleted", runnerID, func(r *sandrunv1.Runner) bool {
		return r.GetState() == sandrunv1.RunnerState_RUNNER_STATE_DELETED
	})
	r := w.runner(t, runnerID)
	got, err = l.Engine.GetRequest(ctx, env.DB.Pool, w.org.ID, req.ID)
	if err != nil || r.GetEndReason() != tc.runnerReason || got.State != tc.requestEnd.State || got.EndReason != tc.requestEnd.Reason || fake.Active(w.osOrg) != 0 {
		t.Fatalf("after exit: runner %v request %+v active %d error %v", r, got, fake.Active(w.osOrg), err)
	}
	wantAttach := 1
	if tc.attach != attachOnce {
		wantAttach = 2
	}
	if attach, exec := fake.Calls("AttachExec"), fake.Calls("Exec"); attach != wantAttach || exec != 1 {
		t.Fatalf("program used %d attach calls and %d execs, want %d attach calls and one exec", attach, exec, wantAttach)
	}
	if err := targets.check(); err != nil {
		t.Fatal(err)
	}
}
