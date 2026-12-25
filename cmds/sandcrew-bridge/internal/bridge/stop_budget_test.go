// SPDX-License-Identifier: Apache-2.0

package bridge

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	sandcrewv1 "github.com/delinoio/mono/protos/delino/sandcrew/v1"

	"github.com/delinoio/mono/cmds/sandcrew-bridge/internal/acp"
	"github.com/delinoio/mono/cmds/sandcrew-bridge/internal/agent"
	"github.com/delinoio/mono/cmds/sandcrew-bridge/internal/eventlog"
)

// virtualStopTimer replaces Config.StopTimer. It records each requested
// duration and fires a timer only when the test says so, so the stop budget
// runs on virtual time and the tests need no real 15-second wait.
type virtualStopTimer struct {
	mu        sync.Mutex
	durations []time.Duration
	timers    []chan time.Time
	created   chan struct{}
}

func newVirtualStopTimer() *virtualStopTimer {
	return &virtualStopTimer{created: make(chan struct{}, 16)}
}

func (v *virtualStopTimer) after(d time.Duration) <-chan time.Time {
	ch := make(chan time.Time, 1)
	v.mu.Lock()
	v.durations = append(v.durations, d)
	v.timers = append(v.timers, ch)
	v.mu.Unlock()
	v.created <- struct{}{}
	return ch
}

// waitCreated waits until a timer exists and returns the number created.
func (v *virtualStopTimer) waitCreated(t *testing.T) {
	t.Helper()
	select {
	case <-v.created:
	case <-time.After(5 * time.Second):
		t.Fatal("the bridge did not wait for the adapter to stop")
	}
}

// fire expires the first timer.
func (v *virtualStopTimer) fire() {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.timers[0] <- time.Time{}
}

func (v *virtualStopTimer) requested() []time.Duration {
	v.mu.Lock()
	defer v.mu.Unlock()
	return slices.Clone(v.durations)
}

// stopBudgetAgent is an agent.Agent whose Done channel the test controls.
type stopBudgetAgent struct {
	// startErr is the Start result; nil returns a ready session.
	startErr error
	// blockStart makes Start wait for the context, as a held startup RPC.
	blockStart bool
	// exitOnStop closes Done as soon as the bridge calls Stop.
	exitOnStop bool
	exit       agent.Exit

	started   chan struct{}
	done      chan struct{}
	doneOnce  sync.Once
	stopCalls atomic.Int32
}

func newStopBudgetAgent() *stopBudgetAgent {
	return &stopBudgetAgent{started: make(chan struct{}), done: make(chan struct{})}
}

func (a *stopBudgetAgent) Start(ctx context.Context, _ string) (agent.Info, error) {
	close(a.started)
	if a.blockStart {
		<-ctx.Done()
		return agent.Info{}, ctx.Err()
	}
	if a.startErr != nil {
		return agent.Info{}, a.startErr
	}
	return agent.Info{SessionID: "fake-session", AgentName: "fake-agent", AgentVersion: "9.9.9"}, nil
}

func (a *stopBudgetAgent) Prompt(context.Context, string, func(bool), func(string, error)) {}
func (a *stopBudgetAgent) Cancel(context.Context) error                                    { return nil }
func (a *stopBudgetAgent) SetMode(context.Context, string) error                           { return nil }
func (a *stopBudgetAgent) SetConfigOption(context.Context, string, any) ([]json.RawMessage, acp.Sequence, error) {
	return nil, 0, errors.New("not supported")
}
func (a *stopBudgetAgent) InputClosed() bool     { return false }
func (a *stopBudgetAgent) Done() <-chan struct{} { return a.done }
func (a *stopBudgetAgent) Exit() agent.Exit      { <-a.done; return a.exit }
func (a *stopBudgetAgent) finish()               { a.doneOnce.Do(func() { close(a.done) }) }
func (a *stopBudgetAgent) Stop() {
	a.stopCalls.Add(1)
	if a.exitOnStop {
		a.finish()
	}
}

// stopBudgetHarness runs the bridge against a stopBudgetAgent and a virtual
// stop timer.
func stopBudgetHarness(t *testing.T, a *stopBudgetAgent) (*harness, *virtualStopTimer) {
	t.Helper()
	h := newHarness(t)
	timer := newVirtualStopTimer()
	h.cfg.StopTimer = timer.after
	h.cfg.StartAgent = func(context.Context, Launch) (agent.Agent, error) { return a, nil }
	// A fake that never ends must not leave the bridge goroutine behind.
	t.Cleanup(a.finish)
	return h, timer
}

func waitStarted(t *testing.T, a *stopBudgetAgent) {
	t.Helper()
	select {
	case <-a.started:
	case <-time.After(5 * time.Second):
		t.Fatal("the bridge did not start the agent")
	}
}

// TestStopBudgetIsSpentOnce checks that one Run waits at most one stopTimeout
// for the adapter, however many cleanup paths ask for the stop.
func TestStopBudgetIsSpentOnce(t *testing.T) {
	t.Parallel()

	type stage int
	const (
		stageStartupRPC stage = iota // the bridge stops during a startup RPC
		stageIdle                    // the bridge stops after the first IDLE
	)
	stages := map[stage]string{stageStartupRPC: "stop during a startup RPC", stageIdle: "stop after IDLE"}
	for _, at := range []stage{stageStartupRPC, stageIdle} {
		t.Run(stages[at]+"/adapter hangs", func(t *testing.T) {
			t.Parallel()

			a := newStopBudgetAgent()
			a.blockStart = at == stageStartupRPC
			h, timer := stopBudgetHarness(t, a)
			h.run()
			if at == stageIdle {
				h.waitIdle()
			} else {
				waitStarted(t, a)
			}
			h.cancel()
			timer.waitCreated(t)
			timer.fire()
			if code := h.wait(); code != ExitAgentExited {
				t.Fatalf("exit code %d, want %d", code, ExitAgentExited)
			}
			// The deferred cleanup of Run reused the result of the explicit stop.
			if got := timer.requested(); !slices.Equal(got, []time.Duration{stopTimeout}) {
				t.Fatalf("stop waits = %v, want exactly one of %v", got, stopTimeout)
			}
			if got := a.stopCalls.Load(); got != 1 {
				t.Fatalf("Stop calls = %d, want 1", got)
			}
			for _, e := range h.events() {
				if e.GetAgentExited() != nil {
					t.Fatalf("agent_exited after a stop timeout: %v", kinds(h.events()))
				}
			}
			h.checkLog()
		})

		t.Run(stages[at]+"/adapter exits in time", func(t *testing.T) {
			t.Parallel()

			a := newStopBudgetAgent()
			a.blockStart = at == stageStartupRPC
			a.exitOnStop = true
			a.exit = agent.Exit{Code: 7}
			h, timer := stopBudgetHarness(t, a)
			h.run()
			if at == stageIdle {
				h.waitIdle()
			} else {
				waitStarted(t, a)
			}
			if code := h.stop(); code != ExitAgentExited {
				t.Fatalf("exit code %d, want %d", code, ExitAgentExited)
			}
			var exits []*sandcrewv1.AgentExited
			for _, e := range h.events() {
				if exited := e.GetAgentExited(); exited != nil {
					exits = append(exits, exited)
				}
			}
			if len(exits) != 1 || exits[0].GetExitCode() != 7 {
				t.Fatalf("agent_exited events = %v, want one with exit code 7", exits)
			}
			if got := timer.requested(); !slices.Equal(got, []time.Duration{stopTimeout}) {
				t.Fatalf("stop waits = %v, want exactly one of %v", got, stopTimeout)
			}
			h.checkLog()
		})
	}
}

// TestStartupErrorStillStopsTheAdapter checks that a start failure with no
// explicit stop still asks the adapter to stop and waits once for it.
func TestStartupErrorStillStopsTheAdapter(t *testing.T) {
	t.Parallel()

	for _, hangs := range []bool{false, true} {
		name := "adapter exits"
		if hangs {
			name = "adapter hangs"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			a := newStopBudgetAgent()
			a.startErr = errors.New("initialize failed")
			a.exitOnStop = !hangs
			h, timer := stopBudgetHarness(t, a)
			h.run()
			if hangs {
				timer.waitCreated(t)
				timer.fire()
			}
			if code := h.wait(); code != ExitStartFailed {
				t.Fatalf("exit code %d, want %d", code, ExitStartFailed)
			}
			if got := a.stopCalls.Load(); got != 1 {
				t.Fatalf("Stop calls = %d, want 1", got)
			}
			if got := timer.requested(); !slices.Equal(got, []time.Duration{stopTimeout}) {
				t.Fatalf("stop waits = %v, want exactly one of %v", got, stopTimeout)
			}
			events := h.events()
			if got := kinds(events); !slices.Equal(got, []string{"hello", "session_state", "bridge_error"}) {
				t.Fatalf("events %v", got)
			}
			if kind := events[2].GetBridgeError().GetKind(); kind != sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_AGENT_START_FAILED {
				t.Fatalf("error kind %s, want AGENT_START_FAILED", kind)
			}
			h.checkLog()
		})
	}
}

// TestStopTimeoutReportsAnEventLogFailure checks that a stop timeout does not
// hide an event log failure that happened while the bridge waited.
func TestStopTimeoutReportsAnEventLogFailure(t *testing.T) {
	t.Parallel()

	a := newStopBudgetAgent()
	h, timer := stopBudgetHarness(t, a)
	var file *failingFile
	h.cfg.OpenEventLog = func(path string) (eventlog.File, error) {
		f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			return nil, err
		}
		file = &failingFile{file: f, limit: 1 << 30}
		return file, nil
	}
	var handler agent.Handler
	h.cfg.StartAgent = func(_ context.Context, launch Launch) (agent.Agent, error) {
		handler = launch.Handler
		return a, nil
	}
	h.run()
	h.waitIdle()
	h.cancel()
	// The bridge now waits for the adapter. The next append fails, as for a
	// late adapter event.
	timer.waitCreated(t)
	file.mu.Lock()
	file.limit = file.writes
	file.mu.Unlock()
	handler.ProtocolError(errors.New("late agent output"))
	timer.fire()
	if code := h.wait(); code != ExitEventLogFailed {
		t.Fatalf("exit code %d, want %d", code, ExitEventLogFailed)
	}
	if got := timer.requested(); !slices.Equal(got, []time.Duration{stopTimeout}) {
		t.Fatalf("stop waits = %v, want exactly one of %v", got, stopTimeout)
	}
	if got := a.stopCalls.Load(); got != 1 {
		t.Fatalf("Stop calls = %d, want 1", got)
	}
}
