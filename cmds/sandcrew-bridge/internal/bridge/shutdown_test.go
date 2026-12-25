// SPDX-License-Identifier: Apache-2.0

package bridge

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/delinoio/mono/cmds/sandcrew-bridge/internal/acp"
	"github.com/delinoio/mono/cmds/sandcrew-bridge/internal/agent"
	"github.com/delinoio/mono/cmds/sandcrew-bridge/internal/eventlog"
	sandcrewv1 "github.com/delinoio/mono/protos/delino/sandcrew/v1"
)

func TestClosedAgentStdoutStopsPromptAdmission(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.agent.killDelay = 100 * time.Millisecond
	h.run()
	idle := h.waitIdle()
	h.write(prompt("close stdout"))
	h.waitState(idle, sandcrewv1.AgentActivity_AGENT_ACTIVITY_WORKING)
	queued := h.write(prompt("queued before stdout closed"))
	accepted := h.waitAccepted(idle, queued)
	close(h.agent.release)

	// The pending prompt returns when the ACP reader observes EOF,
	// before the agent has had time to complete its stop.
	h.waitKind(accepted, "turn_ended")
	laterID := h.write(prompt("after stdout closed"))

	if code := h.wait(); code != ExitAgentExited {
		t.Fatalf("bridge exit code %d, want %d", code, ExitAgentExited)
	}
	events := h.events()
	// The transport error comes from the watcher's own timer and turn_ended
	// from the pending prompt callback, so either may come first. Require
	// exactly one of each after the accepted prompt, both before the
	// terminal agent_exited.
	var turnEnds, failures int
	for _, e := range events[accepted:] {
		if e.GetTurnEnded() != nil {
			turnEnds++
		}
		if e.GetBridgeError().GetKind() == sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_ACP_PROTOCOL_ERROR {
			failures++
		}
	}
	if turnEnds != 1 || failures != 1 {
		t.Fatalf("expected one ended turn and one protocol error after the accepted prompt: %v", kinds(events))
	}
	exited := len(events) - 1
	if events[exited].GetAgentExited() == nil || events[exited].GetAgentExited().GetSignal() != "killed" {
		t.Fatalf("expected the agent to stop and agent_exited to be last: %v", kinds(events))
	}
	for _, e := range events {
		if e.GetInputAccepted().GetInputId() == laterID {
			t.Fatal("the bridge accepted a prompt after stdout closed")
		}
		if e.GetUserMessageChunk().GetContent().GetText() == "queued before stdout closed" {
			t.Fatal("the bridge started a queued turn after stdout closed")
		}
	}
	if !slices.Contains(inboxFiles(t, h.stateDir), laterID+".json") {
		t.Fatal("the bridge removed the unaccepted prompt")
	}
	h.checkLog()
}

func TestClosedAgentStdinStopsPromptAdmission(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.agent.killDelay = 100 * time.Millisecond
	h.run()
	idle := h.waitIdle()
	h.write(prompt("close stdin"))
	h.waitState(idle, sandcrewv1.AgentActivity_AGENT_ACTIVITY_WORKING)
	queued := h.write(prompt("queued before stdin closed"))
	h.waitAccepted(idle, queued)
	close(h.agent.release)

	h.waitFor(idle, "ACP transport error", func(e *sandcrewv1.BridgeEvent) bool {
		return e.GetBridgeError().GetKind() == sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_ACP_PROTOCOL_ERROR
	})
	laterID := h.write(prompt("after stdin write failed"))
	if code := h.wait(); code != ExitAgentExited {
		t.Fatalf("bridge exit code %d, want %d", code, ExitAgentExited)
	}
	events := h.events()
	var failures, exits, turnEnds int
	for _, e := range events {
		if e.GetBridgeError().GetKind() == sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_ACP_PROTOCOL_ERROR {
			failures++
		}
		if e.GetAgentExited() != nil {
			exits++
		}
		if e.GetTurnEnded() != nil {
			turnEnds++
		}
		if e.GetInputAccepted().GetInputId() == laterID {
			t.Fatal("the bridge accepted a prompt after the write failed")
		}
		if e.GetUserMessageChunk().GetContent().GetText() == "queued before stdin closed" {
			t.Fatal("the bridge started a queued turn after the write failed")
		}
	}
	if failures != 1 || exits != 1 || turnEnds != 1 || events[len(events)-1].GetAgentExited().GetSignal() != "killed" {
		t.Fatalf("expected one protocol error, one ended turn, and one terminal exit: %v", kinds(events))
	}
	// The queued prompt was accepted but never written to the agent, so its
	// file stays for the next bridge process, like the unaccepted prompt.
	if files := inboxFiles(t, h.stateDir); !slices.Equal(files, []string{queued + ".json", laterID + ".json"}) {
		t.Fatalf("inbox files = %v, want the queued prompt and the unaccepted prompt", files)
	}
	h.checkLog()
}

func TestAgentExitEndsTheBridge(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.run()
	idle := h.waitIdle()
	h.write(prompt("exit"))
	if code := h.wait(); code != ExitAgentExited {
		t.Fatalf("exit code %d", code)
	}
	final := h.waitFor(idle, "final update", func(e *sandcrewv1.BridgeEvent) bool {
		return e.GetAgentMessageChunk().GetContent().GetText() == "final update"
	})
	exited := h.waitKind(final+1, "agent_exited")
	for _, event := range h.events() {
		if event.GetBridgeError() != nil {
			t.Fatalf("ordinary exit emitted a bridge error: %v", event.GetBridgeError())
		}
	}
	if code := h.events()[exited].GetAgentExited().GetExitCode(); code != 7 {
		t.Fatalf("agent exit code %d", code)
	}
	if got := h.events()[exited].GetAgentExited(); got.ExitCodeUnsigned == nil || got.GetExitCodeUnsigned() != 7 {
		t.Fatalf("agent exit code unsigned = %v, want 7", got)
	}
	if exited != len(h.events())-1 {
		t.Fatalf("agent_exited is not the last event: %v", kinds(h.events()))
	}
	h.checkLog()
}

type heldGroupShutdown struct {
	agent.Process
	started chan struct{}
	done    <-chan struct{}
}

func (p heldGroupShutdown) Kill() <-chan struct{} {
	p.Process.Kill()
	close(p.started)
	return p.done
}

func TestBridgeWaitsForGroupShutdownAfterAdapterExit(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	started, done := make(chan struct{}), make(chan struct{})
	release := sync.OnceFunc(func() { close(done) })
	defer release()
	h.cfg.StartAgent = func(_ context.Context, launch Launch) (agent.Agent, error) {
		process := heldGroupShutdown{Process: h.agent, started: started, done: done}
		return agent.NewACPAgent(process, agent.ACPOptions{Handler: launch.Handler}), nil
	}
	h.run()
	idle := h.waitIdle()
	h.write(prompt("exit"))
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("group shutdown did not start after adapter exit")
	}
	select {
	case code := <-h.done:
		h.done <- code
		t.Fatal("the bridge returned before group shutdown completed")
	case <-time.After(50 * time.Millisecond):
	}
	for _, event := range h.events()[idle:] {
		if event.GetAgentExited() != nil {
			t.Fatal("the bridge reported the adapter exit before group shutdown completed")
		}
	}

	release()
	if code := h.wait(); code != ExitAgentExited {
		t.Fatalf("bridge exit code = %d, want %d", code, ExitAgentExited)
	}
	events := h.events()
	if exit := events[len(events)-1].GetAgentExited(); exit == nil || exit.GetExitCode() != 7 {
		t.Fatalf("expected final agent_exited with adapter exit code 7: %v", kinds(events))
	}
	h.checkLog()
}

type observedAdapterExit struct {
	agent.Process
	exited chan struct{}
}

func (p observedAdapterExit) Wait() agent.Exit {
	exit := p.Process.Wait()
	close(p.exited)
	return exit
}

type heldPromptResult struct {
	agent.Agent
	ready   chan struct{}
	release <-chan struct{}
	onStop  func()
}

func (a heldPromptResult) Prompt(ctx context.Context, text string, sent func(bool), complete func(string, error)) {
	a.Agent.Prompt(ctx, text, sent, func(reason string, err error) {
		close(a.ready)
		<-a.release
		complete(reason, err)
	})
}

func (a heldPromptResult) Stop() {
	a.onStop()
	a.Agent.Stop()
}

func TestBridgeRecordsPromptResultOnAdapterExit(t *testing.T) {
	t.Parallel()

	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("adapter fixture needs sh")
	}
	const adapter = `
IFS= read -r line || exit 1
echo '{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":1}}'
IFS= read -r line || exit 1
echo '{"jsonrpc":"2.0","id":2,"result":{"sessionId":"fixture"}}'
IFS= read -r line || exit 1
if [ -n "$2" ]; then
  while [ ! -f "$2" ]; do sleep 0.01; done
fi
case "$1" in
  success) echo '{"jsonrpc":"2.0","id":3,"result":{"stopReason":"end_turn"}}' ;;
  error) echo '{"jsonrpc":"2.0","id":3,"error":{"code":-32603,"message":"fixture"}}' ;;
esac
exit 7
`
	for _, tc := range []struct {
		name, reply string
		queued      bool
		stopBridge  bool
		want        sandcrewv1.StopReason
	}{
		{"success", "success", false, false, sandcrewv1.StopReason_STOP_REASON_END_TURN},
		{"RPC error", "error", false, false, sandcrewv1.StopReason_STOP_REASON_UNSPECIFIED},
		{"no reply", "", false, false, sandcrewv1.StopReason_STOP_REASON_UNSPECIFIED},
		{"queued follow-up", "success", true, false, sandcrewv1.StopReason_STOP_REASON_END_TURN},
		{"bridge stops before result delivery", "success", true, true, sandcrewv1.StopReason_STOP_REASON_END_TURN},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			h := newHarness(t)
			exited, ready := make(chan struct{}), make(chan struct{})
			released, stopped := make(chan struct{}), make(chan struct{})
			started := make(chan agent.Agent, 1)
			release := sync.OnceFunc(func() { close(released) })
			defer release()
			gate := ""
			if tc.queued {
				gate = filepath.Join(h.stateDir, "reply-gate")
			}
			h.cfg.StartAgent = func(_ context.Context, launch Launch) (agent.Agent, error) {
				process, err := agent.ExecProcess(sh, []string{"-c", adapter, "adapter", tc.reply, filepath.ToSlash(gate)}, launch.Dir, launch.Env, launch.Stderr)
				if err != nil {
					return nil, err
				}
				a := agent.NewACPAgent(observedAdapterExit{process, exited}, agent.ACPOptions{Handler: launch.Handler})
				started <- a
				return heldPromptResult{a, ready, released, sync.OnceFunc(func() { close(stopped) })}, nil
			}
			wait := func(ch <-chan struct{}, what string) {
				t.Helper()
				select {
				case <-ch:
				case <-time.After(5 * time.Second):
					t.Fatalf("timed out waiting for %s", what)
				}
			}
			h.run()
			idle := h.waitIdle()
			h.write(prompt("first"))
			h.waitState(idle, sandcrewv1.AgentActivity_AGENT_ACTIVITY_WORKING)
			if tc.queued {
				id := h.write(prompt("second"))
				h.waitAccepted(idle, id)
				if err := os.WriteFile(gate, nil, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			wait(ready, "prompt result")
			wait(exited, "adapter exit")
			exitedAt := time.Now()
			a := <-started
			for !a.InputClosed() {
				if time.Since(exitedAt) >= time.Second {
					t.Fatal("the agent did not close input after exit")
				}
				time.Sleep(time.Millisecond)
			}
			if tc.stopBridge {
				// Force loop to enter stopAndReportExit while completion is
				// held, so only agentExited can consume the prompt result.
				h.cancel()
				wait(stopped, "bridge shutdown")
			}
			release()
			if code := h.wait(); code != ExitAgentExited {
				t.Fatalf("bridge exit code = %d, want %d", code, ExitAgentExited)
			}
			if elapsed := time.Since(exitedAt); elapsed > 4*time.Second {
				t.Fatalf("bridge took %s to settle the prompt after the adapter exited", elapsed)
			}
			events := h.events()
			want := []string{"input_accepted", "user_message_chunk", "session_state", "turn_ended", "agent_exited"}
			if tc.queued {
				want = slices.Insert(want, 3, "input_accepted")
			}
			if tc.reply == "error" {
				want = slices.Insert(want, 3, "bridge_error")
			}
			if got := kinds(events[idle+1:]); !slices.Equal(got, want) {
				t.Fatalf("events = %v, want %v", got, want)
			}
			if tc.reply == "error" {
				if got := events[idle+4].GetBridgeError().GetKind(); got != sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_ACP_PROTOCOL_ERROR {
					t.Fatalf("bridge error = %s, want ACP_PROTOCOL_ERROR", got)
				}
			}
			if got := events[len(events)-2].GetTurnEnded().GetStopReason(); got != tc.want {
				t.Fatalf("stop reason = %s, want %s", got, tc.want)
			}
			if got := events[len(events)-1].GetAgentExited().GetExitCode(); got != 7 {
				t.Fatalf("adapter exit code = %d, want 7", got)
			}
			h.checkLog()
			t.Logf("stdout and events.jsonl match: %v, stop reason %s, exit latency %s", want, tc.want, time.Since(exitedAt))
		})
	}
}

// TestCanceledByStop checks which option change errors count as a bridge
// stop: only a cancellation while the Run context is canceled.
func TestCanceledByStop(t *testing.T) {
	t.Parallel()

	live, liveCancel := context.WithCancel(context.Background())
	// Cleanup runs after the parallel subtests; a defer would cancel live first.
	t.Cleanup(liveCancel)
	stopped, stop := context.WithCancel(context.Background())
	stop()
	adapterError := errors.New("adapter rejected")
	tests := []struct {
		name string
		ctx  context.Context
		err  error
		want bool
	}{
		{"cancellation by a stop", stopped, fmt.Errorf("call: %w", context.Canceled), true},
		{"cancellation without a stop", live, context.Canceled, false},
		{"call deadline", live, context.DeadlineExceeded, false},
		{"call deadline during a stop", stopped, context.DeadlineExceeded, false},
		{"adapter rejection during a stop", stopped, adapterError, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			b := &Bridge{ctx: tt.ctx}
			if got := b.canceledByStop(tt.err); got != tt.want {
				t.Fatalf("canceledByStop(%v) = %v, want %v", tt.err, got, tt.want)
			}
		})
	}
}

// exitCallbackBarrier holds the unsupported-method callback until after EOF.
type exitCallbackBarrier struct {
	agent.Handler
	protocolStarted chan struct{}
	releaseProtocol <-chan struct{}
	protocolDone    chan struct{}
	permissionDone  chan acp.PermissionOutcome
	releaseWait     <-chan struct{}
}

type heldPermissionWait struct {
	context.Context
	release <-chan struct{}
}

func (c heldPermissionWait) Done() <-chan struct{} {
	// Hold the callback at its select until the ACP context is canceled
	// and the test has let turn cleanup or a user answer settle the request.
	done := c.Context.Done()
	<-done
	<-c.release
	return done
}

func (h exitCallbackBarrier) ProtocolError(err error) {
	close(h.protocolStarted)
	<-h.releaseProtocol
	h.Handler.ProtocolError(err)
	close(h.protocolDone)
}

func (h exitCallbackBarrier) RequestPermission(ctx context.Context, request acp.RequestPermissionRequest) (acp.PermissionOutcome, error) {
	if h.releaseWait != nil {
		ctx = heldPermissionWait{Context: ctx, release: h.releaseWait}
	}
	outcome, err := h.Handler.RequestPermission(ctx, request)
	h.permissionDone <- outcome
	return outcome, err
}

func TestBridgeSettlesACPCallbacksOnAdapterExit(t *testing.T) {
	t.Parallel()

	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("adapter fixture needs sh")
	}
	const adapter = `
IFS= read -r line || exit 1
echo '{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":1}}'
IFS= read -r line || exit 1
echo '{"jsonrpc":"2.0","id":2,"result":{"sessionId":"fixture"}}'
IFS= read -r line || exit 1
if [ "$1" != clean ]; then
  echo '{"jsonrpc":"2.0","id":"ask","method":"session/request_permission","params":{"sessionId":"fixture","toolCall":{"toolCallId":"fixture"},"options":[{"optionId":"once","name":"Allow once","kind":"allow_once"}]}}'
  echo '{"jsonrpc":"2.0","id":"unsupported","method":"fixture/unsupported"}'
  while [ ! -f "$2" ]; do sleep 0.01; done
fi
exit 7
`

	for _, name := range []string{"buffered", "deadline", "turn-first", "answered", "clean"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h := newHarness(t, askMode)
			started := make(chan struct{})
			released := make(chan struct{})
			protocolDone := make(chan struct{})
			permissionDone := make(chan acp.PermissionOutcome, 1)
			release := sync.OnceFunc(func() { close(released) })
			promptReady, promptReleased := make(chan struct{}), make(chan struct{})
			releasePrompt := sync.OnceFunc(func() { close(promptReleased) })
			waitReleased := make(chan struct{})
			releaseWait := sync.OnceFunc(func() { close(waitReleased) })
			defer release()
			defer releasePrompt()
			defer releaseWait()
			exitGate := filepath.Join(h.stateDir, "exit-gate")
			h.cfg.StartAgent = func(ctx context.Context, launch Launch) (agent.Agent, error) {
				launch.Name = sh
				launch.Args = []string{"-c", adapter, "adapter", name, filepath.ToSlash(exitGate)}
				handler := exitCallbackBarrier{
					Handler: launch.Handler, protocolStarted: started,
					releaseProtocol: released, protocolDone: protocolDone, permissionDone: permissionDone,
				}
				if name == "turn-first" || name == "answered" {
					handler.releaseWait = waitReleased
				}
				launch.Handler = handler
				a, err := startProcessAgent(ctx, launch)
				if err != nil {
					return nil, err
				}
				if name == "buffered" || name == "deadline" {
					a = heldPromptResult{Agent: a, ready: promptReady, release: promptReleased, onStop: func() {}}
				}
				return a, nil
			}
			h.run()
			idle := h.waitIdle()
			startedAt := time.Now()
			h.write(prompt("exit"))
			wantOutcome := acp.PermissionOutcome{Outcome: acp.OutcomeCancelled}
			wantResponse := &sandcrewv1.PermissionResponse{Outcome: sandcrewv1.PermissionOutcome_PERMISSION_OUTCOME_CANCELLED}
			if name != "clean" {
				select {
				case <-started:
				case <-time.After(5 * time.Second):
					t.Fatal("the unsupported-method callback did not start")
				}
				request := h.waitKind(idle, "permission_request")
				waiting := h.waitState(request, sandcrewv1.AgentActivity_AGENT_ACTIVITY_WAITING_FOR_PERMISSION)
				wantResponse.PermissionRequestId = h.events()[request].GetPermissionRequest().GetPermissionRequestId()
				if name == "answered" {
					wantOutcome = acp.PermissionOutcome{Outcome: acp.OutcomeSelected, OptionID: "once"}
					wantResponse.Outcome = sandcrewv1.PermissionOutcome_PERMISSION_OUTCOME_SELECTED
					wantResponse.OptionId = wantOutcome.OptionID
					h.write(&sandcrewv1.BridgeInput{Input: &sandcrewv1.BridgeInput_PermissionAnswer{PermissionAnswer: &sandcrewv1.PermissionAnswerInput{
						PermissionRequestId: wantResponse.PermissionRequestId, OptionId: wantResponse.OptionId,
					}}})
					h.waitKind(waiting, "permission_response")
				}
				if err := os.WriteFile(exitGate, nil, 0o600); err != nil {
					t.Fatal(err)
				}
				if name == "turn-first" || name == "answered" {
					h.waitKind(waiting, "turn_ended")
					releaseWait()
				}
				select {
				case outcome := <-permissionDone:
					if outcome != wantOutcome {
						t.Fatalf("permission callback outcome = %+v, want %+v", outcome, wantOutcome)
					}
				case <-time.After(5 * time.Second):
					t.Fatal("permission callback did not settle after adapter EOF")
				}
				releasePrompt()
			}
			if name == "buffered" {
				// The reader has canceled the ASK wait. The bridge must
				// still wait for the accepted unsupported-method callback.
				select {
				case code := <-h.done:
					h.done <- code
					t.Fatal("the bridge exited while the protocol callback was still held")
				case <-time.After(50 * time.Millisecond):
				}
			}
			if name != "deadline" {
				release()
			}
			if code := h.wait(); code != ExitAgentExited {
				t.Fatalf("bridge exit code %d", code)
			}
			if name == "deadline" {
				release()
				select {
				case <-protocolDone:
				case <-time.After(5 * time.Second):
					t.Fatal("the delayed protocol callback did not return")
				}
			}
			events := h.events()
			if got := events[len(events)-1].GetAgentExited(); got == nil || got.GetExitCode() != 7 {
				t.Fatalf("expected a final agent_exited with exit code 7: %v", kinds(events))
			}
			exits, requests, responses, protocolErrors := 0, 0, 0, 0
			turnEnded := false
			for _, event := range events[idle:] {
				switch {
				case event.GetAgentExited() != nil:
					exits++
				case event.GetPermissionRequest().GetToolCallId() == "fixture":
					requests++
				case event.GetPermissionResponse() != nil:
					responses++
					if response := event.GetPermissionResponse(); turnEnded || !proto.Equal(response, wantResponse) {
						t.Fatalf("permission_response = %v, want %v before turn_ended: %v", response, wantResponse, kinds(events))
					}
				case event.GetTurnEnded() != nil:
					turnEnded = true
				case event.GetBridgeError().GetKind() == sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_ACP_PROTOCOL_ERROR &&
					strings.Contains(event.GetBridgeError().GetMessage(), "fixture/unsupported"):
					protocolErrors++
				}
			}
			wantRequests, wantErrors := 0, 0
			if name != "clean" {
				wantRequests = 1
			}
			if name != "clean" && name != "deadline" {
				wantErrors = 1
			}
			if !turnEnded || exits != 1 || requests != wantRequests || responses != wantRequests || protocolErrors != wantErrors {
				t.Fatalf("unexpected events: %v", kinds(events))
			}
			h.checkLog()
			t.Logf("bridge completed in %s with matching stdout and disk event order: %v", time.Since(startedAt), kinds(events[idle:]))
		})
	}
}

// A Windows process can end with an exit code above math.MaxInt32, for
// example 0xC0000005. The event keeps the wrapped legacy exit_code and
// carries the full code in exit_code_unsigned, also in the logged JSON.
func TestAgentExitWithAWindowsStatusCodeKeepsTheUnsignedCode(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.run()
	h.waitIdle()
	h.write(prompt("exit access violation"))
	if code := h.wait(); code != ExitAgentExited {
		t.Fatalf("bridge exit code %d, want %d", code, ExitAgentExited)
	}
	events := h.events()
	last := events[len(events)-1]
	exited := last.GetAgentExited()
	if exited == nil {
		t.Fatalf("last event is %s, want agent_exited", kind(last))
	}
	if exited.ExitCodeUnsigned == nil || exited.GetExitCodeUnsigned() != 3221225477 {
		t.Fatalf("exit_code_unsigned = %v, want 3221225477", exited)
	}
	if exited.GetExitCode() != -1073741819 {
		t.Fatalf("legacy exit_code = %d, want -1073741819", exited.GetExitCode())
	}
	// The logged line decodes to the same values.
	_, logLines := h.loggedLines()
	decoded, err := eventlog.Decode([]byte(logLines[len(logLines)-1]))
	if err != nil {
		t.Fatal(err)
	}
	if got := decoded.GetAgentExited().GetExitCodeUnsigned(); got != 3221225477 {
		t.Fatalf("logged exit_code_unsigned = %d, want 3221225477", got)
	}
	if !strings.Contains(logLines[len(logLines)-1], `"exitCodeUnsigned":3221225477`) {
		t.Fatalf("logged line lacks exitCodeUnsigned: %s", logLines[len(logLines)-1])
	}
	h.checkLog()
}

func TestAgentExitedEvent(t *testing.T) {
	t.Parallel()

	unsigned := func(v uint32) *uint32 { return &v }
	tests := []struct {
		name         string
		exit         agent.Exit
		wantCode     int32
		wantSignal   string
		wantUnsigned *uint32
	}{
		{name: "zero", exit: agent.Exit{Code: 0}, wantCode: 0, wantUnsigned: unsigned(0)},
		{name: "small code", exit: agent.Exit{Code: 7}, wantCode: 7, wantUnsigned: unsigned(7)},
		{name: "largest signed code", exit: agent.Exit{Code: 2147483647}, wantCode: 2147483647, wantUnsigned: unsigned(2147483647)},
		{name: "smallest wrapped code", exit: agent.Exit{Code: 2147483648}, wantCode: -2147483648, wantUnsigned: unsigned(2147483648)},
		{name: "windows access violation", exit: agent.Exit{Code: 3221225477}, wantCode: -1073741819, wantUnsigned: unsigned(3221225477)},
		{name: "largest unsigned code", exit: agent.Exit{Code: 4294967295}, wantCode: -1, wantUnsigned: unsigned(4294967295)},
		{name: "signal", exit: agent.Exit{Code: -1, Signal: "terminated"}, wantSignal: "terminated"},
		{name: "negative code without a signal", exit: agent.Exit{Code: -1}, wantCode: -1},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			event := agentExitedEvent(tc.exit)
			if tc.wantSignal != "" {
				if event.GetSignal() != tc.wantSignal || event.GetResult() == nil || event.ExitCodeUnsigned != nil {
					t.Fatalf("event = %v, want only signal %q", event, tc.wantSignal)
				}
				if _, isCode := event.GetResult().(*sandcrewv1.AgentExited_ExitCode); isCode {
					t.Fatalf("a signal exit sets exit_code: %v", event)
				}
				return
			}
			if _, isCode := event.GetResult().(*sandcrewv1.AgentExited_ExitCode); !isCode || event.GetExitCode() != tc.wantCode {
				t.Fatalf("exit_code = %v, want %d", event, tc.wantCode)
			}
			if tc.wantUnsigned == nil {
				if event.ExitCodeUnsigned != nil {
					t.Fatalf("exit_code_unsigned is set: %v", event)
				}
				return
			}
			if event.ExitCodeUnsigned == nil || event.GetExitCodeUnsigned() != *tc.wantUnsigned {
				t.Fatalf("exit_code_unsigned = %v, want %d", event, *tc.wantUnsigned)
			}
		})
	}
}
