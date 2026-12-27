// SPDX-License-Identifier: Apache-2.0

package ownsand

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

func TestExecCallsOnPausedOncePerWait(t *testing.T) {
	t.Parallel()
	cp := newFakeCP(t)
	cp.agent.run = lineRun(1, 0)
	cp.setState(ownsandv1.SandboxState_SANDBOX_STATE_PAUSED)
	var calls, pausedPolls atomic.Int64
	// The sandbox resumes only after the callback ran and the SDK then polled
	// it paused again, so one wait observes PAUSED more than once. The fake
	// calls onGetSandbox with its lock held, so the resume runs beside it.
	cp.onGetSandbox = func(sb *ownsandv1.Sandbox) {
		if isPaused(sb) && calls.Load() > 0 && pausedPolls.Add(1) == 2 {
			go cp.setState(ownsandv1.SandboxState_SANDBOX_STATE_RUNNING)
		}
	}
	s := cp.handle(t, cp.client(t, TransportRelay))
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	r := &recorder{}
	res, err := s.Exec(ctx, ExecParams{Command: []string{"x"}, OnEvent: r.on, OnPaused: func() {
		if n := cp.agent.totalRuns(); n != 0 {
			t.Errorf("command ran %d times before the resume", n)
		}
		calls.Add(1)
	}})
	if err != nil {
		t.Fatalf("exec: %v", err)
	}
	checkLines(t, res, r, 1)
	if n := calls.Load(); n != 1 {
		t.Fatalf("OnPaused called %d times, want 1", n)
	}
}

func TestExecCallsOnPausedForEachPause(t *testing.T) {
	t.Parallel()
	cp := newFakeCP(t)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()

	// received[i] closes when the SDK delivered output i, after which the
	// relay ends that stream and the sandbox is paused. resumed[i] closes at
	// the resume of pause i.
	var received, resumed [2]chan struct{}
	for i := range received {
		received[i], resumed[i] = make(chan struct{}), make(chan struct{})
	}
	cp.agent.run = func(_ []string, e *fakeExec) {
		for i, line := range []string{"a\n", "b\n"} {
			e.write(0, []byte(line))
			select {
			case <-ctx.Done():
				return
			case <-resumed[i]:
			}
		}
		e.finish(exitedEvent(0))
	}
	cp.relayScript = func(method string, n int) relayAction {
		switch {
		case method == "Exec":
			return relayAction{abortAfter: 1, execAbortGate: received[0]}
		case method == "AttachExec" && n == 2:
			// The first AttachExec saw the first pause; this one follows the
			// first resume.
			return relayAction{abortAfter: 1, execAbortGate: received[1]}
		}
		return relayAction{}
	}
	s := cp.handle(t, cp.client(t, TransportRelay))
	outputs, calls := 0, 0
	stdout := ""
	res, err := s.Exec(ctx, ExecParams{
		Command: []string{"x"},
		OnEvent: func(ev ExecEvent) error {
			if ev.Kind != ExecEventStdout {
				return nil
			}
			stdout += string(ev.Data)
			cp.setState(ownsandv1.SandboxState_SANDBOX_STATE_PAUSED)
			close(received[outputs])
			outputs++
			return nil
		},
		OnPaused: func() {
			cp.setState(ownsandv1.SandboxState_SANDBOX_STATE_RUNNING)
			close(resumed[calls])
			calls++
		},
	})
	if err != nil {
		t.Fatalf("exec: %v", err)
	}
	if calls != 2 || stdout != "a\nb\n" || res.ExitCode == nil || *res.ExitCode != 0 {
		t.Fatalf("OnPaused calls %d, stdout %q, result %+v", calls, stdout, res)
	}
}

func TestAttachExecCallsOnPaused(t *testing.T) {
	t.Parallel()
	cp := newFakeCP(t)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	finish := make(chan struct{})
	cp.agent.run = func(_ []string, e *fakeExec) {
		select {
		case <-ctx.Done():
		case <-finish:
			e.finish(exitedEvent(0))
		}
	}
	s := cp.handle(t, cp.client(t, TransportRelay))

	// Start an exec and leave it running in the sandbox.
	firstCtx, stopFirst := context.WithCancel(ctx)
	defer stopFirst()
	var execID string
	if _, err := s.Exec(firstCtx, ExecParams{Command: []string{"x"}, OnEvent: func(ev ExecEvent) error {
		execID = ev.ExecID
		stopFirst()
		return nil
	}}); err == nil || execID == "" {
		t.Fatalf("exec %q: %v, want a canceled exec", execID, err)
	}

	cp.setState(ownsandv1.SandboxState_SANDBOX_STATE_PAUSED)
	calls := 0
	resume := sync.OnceFunc(func() {
		cp.setState(ownsandv1.SandboxState_SANDBOX_STATE_RUNNING)
		close(finish)
	})
	res, err := s.AttachExec(ctx, execID, AttachParams{OnPaused: func() {
		calls++
		resume()
	}})
	if err != nil {
		t.Fatalf("attach: %v", err)
	}
	if calls != 1 || res.ExitCode == nil || *res.ExitCode != 0 {
		t.Fatalf("OnPaused calls %d, result %+v", calls, res)
	}
}

// TestWaitForResumeSkipsOnPausedWhenRunning covers the moment in which the
// agent already reported the pause and the control plane still reports RUNNING.
func TestWaitForResumeSkipsOnPausedWhenRunning(t *testing.T) {
	t.Parallel()
	cp := newFakeCP(t)
	s := cp.handle(t, cp.client(t, TransportRelay))
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if err := s.waitForResume(ctx, nil, func() { t.Error("OnPaused called for a running sandbox") }); err != nil {
		t.Fatal(err)
	}
}
