// SPDX-License-Identifier: Apache-2.0

package ownsand

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	"github.com/delinoio/mono/go/ownsand/datapath"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

func peerExecReply(payload proto.Message) p2pAction {
	return p2pAction{raw: func(id uint64, sandboxID string) *ownsandv1.DataFrame {
		return datapath.MustNewFrame(id, sandboxID, payload)
	}}
}

func scriptPausedPeerAttach(cp *fakeCP) {
	cp.p2pScript = func(n int) p2pAction {
		if n == 1 {
			return peerExecReply(&ownsandv1.ExecEvent{Event: &ownsandv1.ExecEvent_Paused{Paused: &ownsandv1.ExecPaused{}}})
		}
		return p2pAction{}
	}
}

func TestPeerExecNotFoundOutcome(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name        string
		suppliedID  bool
		attach      bool
		priorSend   bool
		prefix      proto.Message
		wantUnknown bool
	}{
		{name: "fresh ID"},
		{name: "supplied ID", suppliedID: true, wantUnknown: true},
		{name: "attach only", attach: true, wantUnknown: true},
		{name: "prior ambiguous send", priorSend: true, wantUnknown: true},
		{name: "accepted before status", prefix: &ownsandv1.RequestAccepted{}, wantUnknown: true},
		{name: "started before status", prefix: &ownsandv1.ExecEvent{Event: &ownsandv1.ExecEvent_Started{Started: &ownsandv1.ExecStarted{}}}, wantUnknown: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const message = "operation expired, or the caller's clock may be behind"
			cp := newFakeCP(t)
			cp.p2pScript = func(n int) p2pAction {
				if tc.priorSend {
					switch n {
					case 1:
						return peerExecReply(&ownsandv1.ErrorDetail{
							Code: ownsandv1.ErrorCode_ERROR_CODE_UNAVAILABLE, Message: "exec outcome not yet available",
						})
					case 2:
						return p2pAction{} // No exec record, so AttachExec returns not_found.
					}
				}
				act := peerExecReply(&ownsandv1.ErrorDetail{Code: ownsandv1.ErrorCode_ERROR_CODE_NOT_FOUND, Message: message})
				act.rawPrefix = tc.prefix
				return act
			}
			s := cp.handle(t, cp.client(t, TransportPeerToPeer))
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			var result *ExecResult
			var err error
			if tc.attach {
				result, err = s.AttachExec(ctx, mustID(t), AttachParams{})
			} else {
				params := ExecParams{Command: []string{"x"}}
				if tc.suppliedID {
					params.ExecID = mustID(t)
				}
				result, err = s.Exec(ctx, params)
			}
			var dp *DataPathError
			var status *connect.Error
			if result != nil || !errors.As(err, &dp) || dp.OutcomeUnknown != tc.wantUnknown ||
				!errors.As(err, &status) || status.Code() != connect.CodeNotFound || status.Message() != message {
				t.Fatalf("result = %+v, error = %v, want not_found with OutcomeUnknown=%t", result, err, tc.wantUnknown)
			}
			wantRequests := 1
			if tc.priorSend {
				wantRequests = 3
			}
			cp.mu.Lock()
			defer cp.mu.Unlock()
			if cp.p2pRequests != wantRequests || len(cp.relayLog) != 0 {
				t.Errorf("peer requests = %d, relay calls = %v, want %d peer requests", cp.p2pRequests, cp.relayLog, wantRequests)
			}
		})
	}
}

func TestPausedPeerExecCloseCancelsPoll(t *testing.T) {
	t.Parallel()
	for _, method := range []string{"AttachExec", "Exec after failed precondition"} {
		t.Run(method, func(t *testing.T) {
			cp := newFakeCP(t)
			var wantPolls int32 = 1
			if method == "AttachExec" {
				scriptPausedPeerAttach(cp)
			} else {
				wantPolls = 2 // The first GetSandbox is the advisory lookup.
				cp.p2pScript = func(int) p2pAction {
					return peerExecReply(&ownsandv1.ErrorDetail{Code: ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION})
				}
			}
			var polls atomic.Int32
			entered, canceled := make(chan struct{}), make(chan struct{})
			cp.beforeGetSandbox = func(ctx context.Context) error {
				cp.setState(ownsandv1.SandboxState_SANDBOX_STATE_PAUSED)
				if polls.Add(1) != wantPolls {
					return nil
				}
				close(entered)
				<-ctx.Done()
				close(canceled)
				return ctx.Err()
			}
			s := cp.handle(t, cp.client(t, TransportPeerToPeer))
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			id := mustID(t)
			done := make(chan execResult, 1)
			go func() {
				if method == "AttachExec" {
					result, err := s.AttachExec(ctx, id, AttachParams{})
					done <- execResult{res: result, err: err}
				} else {
					result, err := s.Exec(ctx, ExecParams{Command: []string{"x"}})
					done <- execResult{res: result, err: err}
				}
			}()
			select {
			case <-entered:
			case got := <-done:
				t.Fatalf("operation ended before the resume poll: %+v", got)
			case <-ctx.Done():
				t.Fatal("resume poll did not start")
			}
			_ = s.Close()
			limit := time.NewTimer(3 * time.Second)
			defer limit.Stop()
			select {
			case <-canceled:
			case <-limit.C:
				t.Fatal("Close did not cancel the GetSandbox RPC")
			}
			select {
			case got := <-done:
				if got.res != nil || got.err != errHandleClosed {
					t.Fatalf("result = %+v, error = %v, want closed handle", got.res, got.err)
				}
			case <-limit.C:
				t.Fatal("operation did not return after Close")
			}
			cp.mu.Lock()
			defer cp.mu.Unlock()
			if polls.Load() != wantPolls || cp.p2pRequests != 1 || len(cp.relayLog) != 0 {
				t.Errorf("after Close: %d GetSandbox calls, %d peer requests, relay calls %v", polls.Load(), cp.p2pRequests, cp.relayLog)
			}
		})
	}
}

func TestPausedPeerAttachResumesAtRequestedOffset(t *testing.T) {
	t.Parallel()
	cp := newFakeCP(t)
	scriptPausedPeerAttach(cp)
	var polls atomic.Int32
	cp.beforeGetSandbox = func(context.Context) error {
		if polls.Add(1) == 1 {
			return connect.NewError(connect.CodeUnavailable, errors.New("temporary poll failure"))
		}
		return nil
	}
	cp.agent.run = func(_ []string, e *fakeExec) {
		e.write(0, []byte("beforeafter"))
		e.finish(exitedEvent(0))
	}
	id := mustID(t)
	cp.agent.startExec(cp, &ownsandv1.ExecRequest{ExecId: id, Command: []string{"x"}})
	s := cp.handle(t, cp.client(t, TransportPeerToPeer))
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	var output []byte
	result, err := s.AttachExec(ctx, id, AttachParams{StdoutOffset: 6, OnEvent: func(e ExecEvent) error {
		if e.Kind == ExecEventStdout {
			if e.Offset != int64(6+len(output)) {
				t.Errorf("stdout offset = %d, want %d", e.Offset, 6+len(output))
			}
			output = append(output, e.Data...)
		}
		return nil
	}})
	if err != nil || result == nil || result.Kind != ExecResultExited || string(output) != "after" || polls.Load() != 2 {
		t.Fatalf("result = %+v, error = %v, output = %q, polls = %d", result, err, output, polls.Load())
	}
	// The local output reader trims bytes that were already delivered, so the
	// callback alone cannot show that the resumed request asked the peer for
	// the requested offsets instead of replaying stdout from the start. The
	// fake answers the first request with the scripted paused event before it
	// records the request, so the recorded attach is the resume.
	cp.mu.Lock()
	requests := cp.p2pRequests
	attaches := append([]*ownsandv1.AttachExecRequest(nil), cp.p2pAttaches...)
	cp.mu.Unlock()
	if requests != 2 || len(attaches) != 1 {
		t.Fatalf("peer requests = %d, recorded AttachExec requests = %d, want 2 (initial and resume after the pause) and 1 (the resume)", requests, len(attaches))
	}
	if req := attaches[0]; req.GetExecId() != id || req.GetStdoutOffset() != 6 || req.GetStderrOffset() != 0 {
		t.Errorf("resumed AttachExec: exec ID %q, stdout offset %d, stderr offset %d, want %q, 6 and 0", req.GetExecId(), req.GetStdoutOffset(), req.GetStderrOffset(), id)
	}
}

// TestPausedPeerAttachResetsConsecutiveSessionFailures checks that a paused
// event ends a run of failed peer sessions: the failures before the paused
// event and those after the resume are not consecutive, so an attach that
// loses five sessions, pauses, resumes and loses one more session completes,
// while six failed sessions in a row still end it with a data path error.
func TestPausedPeerAttachResetsConsecutiveSessionFailures(t *testing.T) {
	t.Parallel()
	const failedBeforePause = 5
	for _, tc := range []struct {
		name   string
		paused bool
		// wantSessions is the number of peer sessions the attach opens. The
		// paused session stays open, serves the request that follows the
		// resume and retires there, so it counts as the sixth session.
		wantSessions int
		wantErr      bool
	}{
		{name: "pause between the failures", paused: true, wantSessions: failedBeforePause + 2},
		{name: "six consecutive failures", paused: false, wantSessions: failedBeforePause + 1, wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			cp := newFakeCP(t)
			cp.agent.run = func(_ []string, e *fakeExec) {
				e.write(0, []byte("after"))
				e.finish(exitedEvent(0))
			}
			id := mustID(t)
			cp.agent.startExec(cp, &ownsandv1.ExecRequest{ExecId: id, Command: []string{"x"}})
			s := cp.handle(t, cp.client(t, TransportPeerToPeer))
			retire := retireInstalledSession(s)
			cp.p2pScript = func(n int) p2pAction {
				switch {
				case n <= failedBeforePause:
					// The session retires before the agent serves the attach.
					return p2pAction{onRequest: retire}
				case n == failedBeforePause+1 && tc.paused:
					return peerExecReply(&ownsandv1.ExecEvent{Event: &ownsandv1.ExecEvent_Paused{Paused: &ownsandv1.ExecPaused{}}})
				case n == failedBeforePause+1:
					return p2pAction{onRequest: retire}
				case n == failedBeforePause+2:
					return p2pAction{onRequest: retire}
				}
				return p2pAction{}
			}
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
			defer cancel()
			var output []byte
			result, err := s.AttachExec(ctx, id, AttachParams{OnEvent: func(e ExecEvent) error {
				if e.Kind == ExecEventStdout {
					output = append(output, e.Data...)
				}
				return nil
			}})
			if tc.wantErr {
				var dp *DataPathError
				if result != nil || !errors.As(err, &dp) {
					t.Fatalf("result = %+v, error = %v, want a data path error", result, err)
				}
			} else if err != nil || result == nil || result.Kind != ExecResultExited || string(output) != "after" {
				t.Fatalf("result = %+v, error = %v, output = %q", result, err, output)
			}
			if got := cp.openSessionCount(); got != tc.wantSessions {
				t.Errorf("%d sessions, want %d", got, tc.wantSessions)
			}
		})
	}
}

func TestPausedPeerAttachCloseBetweenPolls(t *testing.T) {
	t.Parallel()
	cp := newFakeCP(t)
	scriptPausedPeerAttach(cp)
	var polls atomic.Int32
	cp.beforeGetSandbox = func(context.Context) error {
		polls.Add(1)
		cp.setState(ownsandv1.SandboxState_SANDBOX_STATE_PAUSED)
		return nil
	}
	c := cp.client(t, TransportPeerToPeer)
	c.timing.pollInterval = time.Hour
	s := cp.handle(t, c)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	id := mustID(t)
	done := make(chan execResult, 1)
	go func() {
		result, err := s.AttachExec(ctx, id, AttachParams{})
		done <- execResult{res: result, err: err}
	}()
	ticker := time.NewTicker(time.Millisecond)
	defer ticker.Stop()
	for !isPaused(s.Info()) {
		select {
		case <-ticker.C:
		case got := <-done:
			t.Fatalf("AttachExec ended before accepting the paused poll: %+v", got)
		case <-ctx.Done():
			t.Fatal("the first poll was not accepted")
		}
	}
	_ = s.Close()
	select {
	case got := <-done:
		if got.res != nil || got.err != errHandleClosed || polls.Load() != 1 {
			t.Fatalf("result = %+v, error = %v, polls = %d, want closed handle after one poll", got.res, got.err, polls.Load())
		}
	case <-time.After(3 * time.Second):
		t.Fatal("AttachExec did not stop waiting between polls")
	}
}

func TestSandboxPollReplyAdmission(t *testing.T) {
	t.Parallel()
	const running = ownsandv1.SandboxState_SANDBOX_STATE_RUNNING
	const deleted = ownsandv1.SandboxState_SANDBOX_STATE_DELETED
	for _, tc := range []struct {
		name      string
		attach    bool
		transport Transport
		state     ownsandv1.SandboxState
		cancel    bool
		close     bool
		wantErr   error
	}{
		{name: "stable running", state: running},
		{name: "stable canceled running", state: running, cancel: true, wantErr: context.Canceled},
		{name: "stable canceled deleted", state: deleted, cancel: true, wantErr: context.Canceled},
		{name: "peer resume accepts deleted", attach: true, transport: TransportPeerToPeer, state: deleted},
		{name: "peer resume canceled deleted", attach: true, transport: TransportPeerToPeer, state: deleted, cancel: true, wantErr: context.Canceled},
		{name: "peer resume closed before deleted", attach: true, transport: TransportPeerToPeer, state: deleted, close: true, wantErr: errHandleClosed},
		{name: "peer resume canceled and closed", attach: true, transport: TransportPeerToPeer, state: deleted, cancel: true, close: true, wantErr: context.Canceled},
		{name: "relay resume accepts deleted after close", attach: true, transport: TransportRelay, state: deleted, close: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cp := newFakeCP(t)
			id := mustID(t)
			tr := TransportRelay
			if tc.attach {
				tr = tc.transport
				if tr == TransportPeerToPeer {
					scriptPausedPeerAttach(cp)
				} else {
					cp.setState(ownsandv1.SandboxState_SANDBOX_STATE_PAUSED)
					cp.agent.run = func([]string, *fakeExec) {}
					cp.agent.startExec(cp, &ownsandv1.ExecRequest{ExecId: id, Command: []string{"x"}})
				}
			}
			cp.beforeGetSandbox = func(context.Context) error {
				cp.setState(tc.state)
				return nil
			}
			gate := &rpcLogGate{
				Handler: slog.NewTextHandler(io.Discard, &slog.HandlerOptions{Level: slog.LevelDebug}),
				method:  "GetSandbox",
				entered: make(chan struct{}),
				release: make(chan struct{}),
				once:    new(sync.Once),
			}
			release := sync.OnceFunc(func() { close(gate.release) })
			defer release()
			c := cp.client(t, tr)
			c.logger = slog.New(gate)
			s := cp.handle(t, c)
			prior := s.Info()
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			type outcome struct {
				sandbox *ownsandv1.Sandbox
				exec    *ExecResult
				err     error
			}
			done := make(chan outcome, 1)
			go func() {
				if tc.attach {
					result, err := s.AttachExec(ctx, id, AttachParams{})
					done <- outcome{exec: result, err: err}
				} else {
					result, err := s.WaitStable(ctx)
					done <- outcome{sandbox: result, err: err}
				}
			}()
			select {
			case <-gate.entered:
			case got := <-done:
				t.Fatalf("operation ended before GetSandbox logged a reply: %+v", got)
			case <-ctx.Done():
				t.Fatal("decoded GetSandbox reply was not logged")
			}
			if tc.cancel {
				cancel()
			}
			if tc.close {
				_ = s.Close()
			}
			release()
			select {
			case got := <-done:
				switch {
				case tc.wantErr != nil:
					if got.err != tc.wantErr || got.exec != nil || got.sandbox != nil || !proto.Equal(s.Info(), prior) {
						t.Fatalf("outcome = %+v, state = %v, want %v and original cache", got, s.Info().GetState(), tc.wantErr)
					}
				case tc.attach:
					if got.err != nil || got.exec == nil || got.exec.Kind != ExecResultSandboxEnded || s.Info().GetState() != tc.state {
						t.Fatalf("outcome = %+v, state = %v, want sandbox ended with a cached reply", got, s.Info().GetState())
					}
				default:
					if got.err != nil || got.sandbox.GetState() != tc.state || s.Info().GetState() != tc.state {
						t.Fatalf("outcome = %+v, state = %v, want %v", got, s.Info().GetState(), tc.state)
					}
				}
			case <-time.After(3 * time.Second):
				t.Fatal("operation did not finish after the decoded reply was released")
			}
		})
	}
}

// TestSandboxEndedReportsAttemptTransport checks that the synthetic
// sandbox-ended result reports the transport of the operation's own last
// attempt, even when another operation moves the shared handle route to the
// relay while this one waits for the sandbox to resume.
func TestSandboxEndedReportsAttemptTransport(t *testing.T) {
	t.Parallel()
	cp := newFakeCP(t)
	id := mustID(t)
	scriptPausedPeerAttach(cp)
	cp.beforeGetSandbox = func(context.Context) error {
		cp.setState(ownsandv1.SandboxState_SANDBOX_STATE_DELETED)
		return nil
	}
	c := cp.client(t, TransportPeerToPeer)
	s := cp.handle(t, c)
	// Simulate another operation that falls back to the relay between the
	// paused event and the terminal state poll.
	prev := cp.beforeGetSandbox
	cp.beforeGetSandbox = func(ctx context.Context) error {
		s.dp.mu.Lock()
		s.dp.relay = true
		s.dp.mu.Unlock()
		return prev(ctx)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	res, err := s.AttachExec(ctx, id, AttachParams{})
	if err != nil {
		t.Fatalf("AttachExec error = %v", err)
	}
	if res == nil || res.Kind != ExecResultSandboxEnded || res.Transport != ownsandv1.DataPathTransport_DATA_PATH_TRANSPORT_PEER_TO_PEER {
		t.Fatalf("result = %+v, want sandbox ended on the peer-to-peer transport", res)
	}
	if n := len(cp.relayExecs) + len(cp.relayAttaches); n != 0 {
		t.Fatalf("relay requests = %d, want none", n)
	}
}
