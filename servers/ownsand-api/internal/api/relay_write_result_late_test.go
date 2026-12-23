// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	"github.com/delinoio/mono/go/ownsand/datapath"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/app"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

// holdWriteResponse pauses the handler after it dequeues an agent response
// until the call context ends. The channel signals that the handler paused.
func holdWriteResponse(t *testing.T, c *writeResultCall) <-chan struct{} {
	t.Helper()
	reached := make(chan struct{})
	plane := c.env.App.Plane
	plane.SetAfterWriteResponseDequeuedForTest(func(_, call context.Context) {
		close(reached)
		<-call.Done()
	})
	t.Cleanup(func() { plane.SetAfterWriteResponseDequeuedForTest(nil) })
	return reached
}

func (c *writeResultCall) requireNoResultCreditReturn(t *testing.T, waiting <-chan struct{}) {
	t.Helper()
	select {
	case <-waiting:
		t.Fatalf("stream %d: credit return for the late result reached the full outbound queue", c.stream)
	default:
	}
	c.requireCallFrames(t, 0)
	for _, f := range c.relay.Frames() {
		if f.GetStreamId() == c.stream && f.GetRelayWindowUpdate() != nil {
			t.Fatalf("stream %d: received a window update for the late result", c.stream)
		}
	}
}

type writeContexts struct {
	caller, call context.Context
}

// holdExpiredWriteResult starts a WriteFile call, pauses the handler after it
// dequeued the write result, fills the outbound queue of the agent connection
// and waits for the call deadline. The handler stays paused until resume
// runs, and waiting signals a credit return that waits for the full queue.
//
// The queue is filled only after the dequeue: the call deadline runs from the
// stream allocation, so a slow queue setup before the dequeue would let the
// handler end without ever taking the result.
func holdExpiredWriteResult(t *testing.T) (c *writeResultCall, ctxs writeContexts, waiting <-chan struct{}, resume func()) {
	t.Helper()
	// The response write deadline also runs from the stream allocation. A
	// large allowance keeps a slow queue setup from resetting the stream
	// before the call can report its status.
	c = startWriteCall(t, 4*time.Second, 8<<20, func(o *app.Options) {
		o.RelayTiming.UnaryResponseWriteAllowance = 5 * time.Minute
	})
	c.relay.WaitFrame("write chunk", func(f *ownsandv1.DataFrame) bool { return f.GetStreamId() == c.stream && f.GetFileWriteChunk() != nil })

	dequeued := make(chan writeContexts, 1)
	resumeHandler := make(chan struct{})
	resume = sync.OnceFunc(func() { close(resumeHandler) })
	plane := c.env.App.Plane
	plane.SetAfterWriteResponseDequeuedForTest(func(caller, call context.Context) {
		dequeued <- writeContexts{caller: caller, call: call}
		<-resumeHandler
	})
	t.Cleanup(func() {
		resume()
		plane.SetAfterWriteResponseDequeuedForTest(nil)
	})

	c.releaseWriteResult()
	select {
	case ctxs = <-dequeued:
	case <-time.After(10 * time.Second):
		t.Fatal("the handler never took the write result off the queue")
	}
	waiting = fillOutboundQueue(t, c).WatchWindowUpdateWaitForTest(c.stream)
	select {
	case <-ctxs.call.Done():
	case <-time.After(10 * time.Second):
		t.Fatal("the server call context did not expire")
	}
	if err := ctxs.call.Err(); err != context.DeadlineExceeded {
		t.Fatalf("server call context error = %v, want deadline exceeded", err)
	}
	return c, ctxs, waiting, resume
}

// TestRelayWriteFileLateResultIsRejected checks that a write result that is
// already queued when the call budget expires does not end the call with
// success: the call fails with deadline_exceeded, the stream close frame
// reaches the agent, and the expired result is neither counted in the call
// record nor consumed (no window update returns its credit).
func TestRelayWriteFileLateResultIsRejected(t *testing.T) {
	t.Parallel()
	c, _, waiting, resume := holdExpiredWriteResult(t)
	resume()
	err := c.waitDone(t, 10*time.Second)
	if testenv.Code(err) != connect.CodeDeadlineExceeded {
		t.Fatalf("WriteFile = %v, want deadline_exceeded", err)
	}
	waitRelayRPC(t, c.env, c.grant, connect.CodeDeadlineExceeded)
	c.relay.ResumeReads()
	c.waitStreamClose(t)
	c.requireNoResultCreditReturn(t, waiting)
}

// TestRelayWriteFileLateResultCallerCancelWins checks that a caller that left
// before the handler looked at the queued result keeps its precedence over the
// expired call deadline.
func TestRelayWriteFileLateResultCallerCancelWins(t *testing.T) {
	t.Parallel()
	c, ctxs, waiting, resume := holdExpiredWriteResult(t)
	if err := ctxs.caller.Err(); err != nil {
		t.Fatalf("server caller context error at the call deadline = %v, want nil", err)
	}

	c.cancel()
	select {
	case <-ctxs.caller.Done():
	case <-time.After(10 * time.Second):
		t.Fatal("the server caller context did not end after client cancellation")
	}
	if err := ctxs.caller.Err(); err != context.Canceled {
		t.Fatalf("server caller context error = %v, want canceled", err)
	}
	if err := ctxs.call.Err(); err != context.DeadlineExceeded {
		t.Fatalf("server call context error after client cancellation = %v, want deadline exceeded", err)
	}
	resume()

	if err := c.waitDone(t, 10*time.Second); testenv.Code(err) != connect.CodeCanceled {
		t.Fatalf("WriteFile = %v, want canceled", err)
	}
	waitRelayRPC(t, c.env, c.grant, connect.CodeCanceled)
	c.relay.ResumeReads()
	c.waitStreamClose(t)
	c.requireNoResultCreditReturn(t, waiting)
}

// TestRelayWriteFileLateTerminalResponse checks that local cancellation and
// expiry take precedence over both types of queued terminal agent frame.
func TestRelayWriteFileLateTerminalResponse(t *testing.T) {
	t.Parallel()
	for _, terminal := range writeTerminalResponses() {
		for _, code := range []connect.Code{connect.CodeDeadlineExceeded, connect.CodeCanceled} {
			t.Run(terminal.name+"/"+code.String(), func(t *testing.T) {
				c := startWriteResultCall(t, 3*time.Second)
				defer c.releaseWriteResult()
				reached := holdWriteResponse(t, c)
				c.relay.SendFrame(datapath.MustNewFrame(c.stream, c.sandboxID, terminal.payload))
				select {
				case <-reached:
				case <-time.After(5 * time.Second):
					t.Fatal("the handler never dequeued the terminal frame")
				}
				if code == connect.CodeCanceled {
					c.cancel()
				}
				err := c.waitDone(t, 5*time.Second)
				if testenv.Code(err) != code || errDetail(err) != nil {
					t.Fatalf("WriteFile = %v, detail %v, want local %s", err, errDetail(err), code)
				}
				waitRelayRPC(t, c.env, c.grant, code)
				c.relay.WaitFrame("stream close", func(f *ownsandv1.DataFrame) bool {
					return f.GetStreamId() == c.stream && f.GetRelayStreamClose() != nil
				})
			})
		}
	}
}

type writeTerminalResponse struct {
	name    string
	payload proto.Message
}

func writeTerminalResponses() []writeTerminalResponse {
	return []writeTerminalResponse{
		{"error", &ownsandv1.ErrorDetail{Code: ownsandv1.ErrorCode_ERROR_CODE_PERMISSION_DENIED, Message: "the write was rejected"}},
		{"session_end", &ownsandv1.SessionEnd{Reason: ownsandv1.SessionEndReason_SESSION_END_REASON_GRANT_INVALID}},
	}
}
