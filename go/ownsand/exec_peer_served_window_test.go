// SPDX-License-Identifier: Apache-2.0

package ownsand

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/delinoio/mono/go/ownsand/datapath"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// peerCapacityFrame answers a peer request with the resource_exhausted status
// that an agent at its stream capacity returns.
func peerCapacityFrame(id uint64, sandboxID string) *ownsandv1.DataFrame {
	return datapath.MustNewFrame(id, sandboxID, &ownsandv1.ErrorDetail{
		Code:    ownsandv1.ErrorCode(connect.CodeResourceExhausted),
		Message: "agent at stream capacity",
	})
}

// TestAttachExecServedPeerAttemptEndsCapacityRetryWindow checks that a peer
// attempt that the agent served ends the retry window that an earlier capacity
// rejection started. The served attempt stays quiet (a started event and
// keepalives, no output) for longer than the whole window. A channel failure
// then moves the exec to the relay, where a fresh recovery continues the same
// exec from the delivered offsets. The stale window must neither stop the
// grant renewal nor replace the failure.
func TestAttachExecServedPeerAttemptEndsCapacityRetryWindow(t *testing.T) {
	t.Parallel()
	const window = 300 * time.Millisecond
	cp := newFakeCP(t)
	gate := make(chan struct{})
	releaseGate := sync.OnceFunc(func() { close(gate) })
	t.Cleanup(releaseGate)
	cp.agent.run = func(_ []string, e *fakeExec) {
		<-gate
		e.write(0, []byte("late output\n"))
		e.finish(exitedEvent(7))
	}
	const execID = "019c7aa6-e577-7c23-a0fa-6b1f02f04895"
	cp.agent.startExec(cp, &ownsandv1.ExecRequest{ExecId: execID, Command: []string{"quiet"}})
	c := cp.client(t, TransportAuto)
	c.timing.recoveryWindow = window
	s := cp.handle(t, c)
	cp.p2pScript = func(n int) p2pAction {
		if n == 1 {
			return p2pAction{raw: peerCapacityFrame}
		}
		// The second request is served: after the started event reaches the
		// client, the attempt stays open past the whole window and then the
		// data channel fails. Release the command once the client moved to the relay, so
		// that its output can only arrive on the relay.
		sess := s.installedSession()
		started := tapStartedEvent(t, s, 0)
		return p2pAction{afterStarted: func() {
			select {
			case <-started:
			case <-time.After(10 * time.Second):
				t.Error("the client did not receive the started event before the timeout")
			}
			time.Sleep(2 * window)
			sess.end(&errP2PFailed{cause: errors.New("test data channel failure")})
			// sess.end closes the peer connection in the background, so the
			// agent could still deliver the output and the exit on the
			// closing channel if the command ran now. Release the command
			// only after the client moved to the relay, which is the first
			// relay AttachExec request.
			deadline := time.After(10 * time.Second)
			for {
				cp.mu.Lock()
				moved := len(cp.relayAttaches) > 0
				cp.mu.Unlock()
				if moved {
					break
				}
				select {
				case <-deadline:
					t.Error("the client did not continue the exec on the relay before the timeout")
					releaseGate()
					return
				case <-time.After(time.Millisecond):
				}
			}
			releaseGate()
		}}
	}
	r := &recorder{}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	res, err := s.AttachExec(ctx, execID, AttachParams{OnEvent: r.on})
	if err != nil {
		t.Fatalf("AttachExec error = %v, want the result of the relay continuation", err)
	}
	if res == nil || res.ExitCode == nil || *res.ExitCode != 7 || res.Transport != ownsandv1.DataPathTransport_DATA_PATH_TRANSPORT_RELAY {
		t.Fatalf("result = %+v, want exit code 7 on the relay", res)
	}
	cp.mu.Lock()
	attaches := cp.relayAttaches
	cp.mu.Unlock()
	if len(attaches) != 1 || attaches[0].GetExecId() != execID || attaches[0].GetStdoutOffset() != 0 || attaches[0].GetStderrOffset() != 0 {
		t.Errorf("relay AttachExec requests = %v, want one for exec %s from offsets 0 and 0", attaches, execID)
	}
	if got := cp.agent.totalRuns(); got != 1 {
		t.Errorf("command ran %d times, want once", got)
	}
}

// TestAttachExecRepeatedPeerCapacityRejectionsEndAtRetryDeadline checks the
// bound that the served-attempt rule keeps: a peer that rejects every attempt
// at capacity and never serves one ends the exec at the original retry
// window, with the capacity failure in the error chain.
func TestAttachExecRepeatedPeerCapacityRejectionsEndAtRetryDeadline(t *testing.T) {
	t.Parallel()
	const window = 300 * time.Millisecond
	cp := newFakeCP(t)
	cp.agent.run = func(_ []string, e *fakeExec) {}
	const execID = "019c7aa6-e577-7c23-a0fa-6b1f02f04896"
	cp.agent.startExec(cp, &ownsandv1.ExecRequest{ExecId: execID, Command: []string{"quiet"}})
	c := cp.client(t, TransportAuto)
	c.timing.recoveryWindow = window
	s := cp.handle(t, c)
	cp.p2pScript = func(int) p2pAction { return p2pAction{raw: peerCapacityFrame} }
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	begin := time.Now()
	res, err := s.AttachExec(ctx, execID, AttachParams{})
	elapsed := time.Since(begin)
	var dp *DataPathError
	var last *connect.Error
	if res != nil || !errors.As(err, &dp) || !errors.Is(err, errRecoveryDeadline) ||
		!errors.As(err, &last) || last.Code() != connect.CodeResourceExhausted {
		t.Fatalf("result = %+v, error = %v, want a DataPathError with the recovery deadline and the capacity failure", res, err)
	}
	if elapsed < window || elapsed > 10*window {
		t.Errorf("AttachExec ended after %v, want about the window of %v", elapsed, window)
	}
	if len(cp.authRequests()) != 0 {
		t.Errorf("AuthorizeRelay called %d times, want none", len(cp.authRequests()))
	}
}
