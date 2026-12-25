// SPDX-License-Identifier: Apache-2.0

package ownsand

import (
	"bytes"
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/delinoio/mono/go/ownsand/datapath"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// elapsedDeadlineCtx is a context whose deadline has passed while the timer
// that would cancel it has yet to run: Deadline reports a past time after
// elapse is called, and Err and Done stay pending. The Go runtime can be in
// this state for a moment before the timer goroutine cancels a deadline
// context, and a test cannot hold a real timer in it.
type elapsedDeadlineCtx struct {
	context.Context
	elapsed atomic.Bool
}

func (c *elapsedDeadlineCtx) elapse() { c.elapsed.Store(true) }

func (c *elapsedDeadlineCtx) Deadline() (time.Time, bool) {
	if c.elapsed.Load() {
		return time.Now().Add(-time.Second), true
	}
	return time.Now().Add(time.Hour), true
}

// TestSendElapsedDeadlineWritesNothingAndKeepsSession checks that a request
// whose deadline has passed while its context is not yet canceled writes no
// message, returns context.DeadlineExceeded and leaves the session reusable,
// both when it takes the send turn and when it reaches its first message after
// it waited for the send buffer.
func TestSendElapsedDeadlineWritesNothingAndKeepsSession(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		// waitForBuffer holds the send at the full send buffer until the
		// deadline passes.
		waitForBuffer bool
	}{
		{name: "send turn"},
		{name: "first message after the buffer wait", waitForBuffer: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			cp := newFakeCP(t)
			s := cp.handle(t, cp.client(t, TransportPeerToPeer))
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			sess, err := s.dp.route(ctx)
			if err != nil || sess == nil {
				t.Fatalf("route: %v, %v", sess, err)
			}
			// Build the frame here: a worker goroutine must not call t.Fatal.
			frame := multiFragmentFrame(t, sess, 1)
			reqCtx := &elapsedDeadlineCtx{Context: ctx}
			errc := make(chan error, 1)
			var workerDone <-chan error = errc
			if tc.waitForBuffer {
				var full atomic.Bool
				full.Store(true)
				waiting := make(chan struct{})
				var once atomic.Bool
				sess.sendTurn <- struct{}{}
				sess.bufferedAmount = func() uint64 {
					if !full.Load() {
						return 0
					}
					if once.CompareAndSwap(false, true) {
						close(waiting)
					}
					return maxBufferedAmount + 1
				}
				<-sess.sendTurn
				go func() { errc <- sess.send(reqCtx, frame) }()
				workerDone = requireReady(t, ctx, "the send waiting on the full buffer", closed(waiting), errc)
				// The deadline passes while the send waits, and the buffer
				// drains: the send reaches its first message with a live
				// context error and an elapsed deadline.
				reqCtx.elapse()
				full.Store(false)
			} else {
				reqCtx.elapse()
				go func() { errc <- sess.send(reqCtx, frame) }()
			}
			if err := requireWorker(t, ctx, "after the deadline passed", workerDone); !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("send: want context.DeadlineExceeded, got %v", err)
			}
			if reqCtx.Err() != nil {
				t.Fatalf("the test context ended with %v; the case needs a context that is not yet canceled", reqCtx.Err())
			}
			if sess.isDone() {
				t.Fatal("a send past its deadline before its first message ended the session")
			}

			sess.bufferedAmount = func() uint64 { return 0 }
			want := []byte("after the elapsed deadline")
			if err := s.WriteFileBytes(ctx, "/after", want, WriteOptions{}); err != nil {
				t.Fatalf("write on the same session: %v", err)
			}
			// The reply to the follow-up write confirms that the agent decoded
			// earlier bytes on this ordered channel, including a torn frame.
			if paths := cp.peerWritePaths(); len(paths) != 1 || paths[0] != "/after" {
				t.Fatalf("agent received peer writes with paths %q, want only /after", paths)
			}
			if got, _ := cp.agent.file("/after"); !bytes.Equal(got, want) {
				t.Fatalf("file %q", got)
			}
			if n := cp.openSessionCount(); n != 1 {
				t.Fatalf("%d sessions opened, want the original session only", n)
			}
		})
	}
}

// TestSendElapsedDeadlineYieldsToSessionEndAndCancellation checks that an
// elapsed deadline does not hide the error of a session that ended or of a
// context that was canceled: both keep priority.
func TestSendElapsedDeadlineYieldsToSessionEndAndCancellation(t *testing.T) {
	t.Parallel()
	cp := newFakeCP(t)
	s := cp.handle(t, cp.client(t, TransportPeerToPeer))
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	sess, err := s.dp.route(ctx)
	if err != nil || sess == nil {
		t.Fatalf("route: %v, %v", sess, err)
	}
	frame := multiFragmentFrame(t, sess, 1)

	canceledParent, cancelParent := context.WithCancel(ctx)
	cancelParent()
	canceledCtx := &elapsedDeadlineCtx{Context: canceledParent}
	canceledCtx.elapse()
	if err := sess.send(canceledCtx, frame); !errors.Is(err, context.Canceled) {
		t.Fatalf("send with a canceled context: want context.Canceled, got %v", err)
	}
	if sess.isDone() {
		t.Fatal("the canceled send ended the session")
	}

	endCause := errors.New("session ended for the test")
	sess.end(endCause)
	elapsedCtx := &elapsedDeadlineCtx{Context: ctx}
	elapsedCtx.elapse()
	if err := sess.send(elapsedCtx, frame); !errors.Is(err, endCause) {
		t.Fatalf("send on an ended session: want the session end error, got %v", err)
	}
}

// TestPeerReceiveErrorElapsedDeadline checks the order of the delivery check:
// a context error, including a deadline that has passed before its timer
// canceled the context, wins over the close of the handle, and a live
// context delivers no error.
func TestPeerReceiveErrorElapsedDeadline(t *testing.T) {
	t.Parallel()
	closedHandle := make(chan struct{})
	close(closedHandle)
	elapsed := func() context.Context {
		c := &elapsedDeadlineCtx{Context: context.Background()}
		c.elapse()
		return c
	}
	canceled := func() context.Context {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		return ctx
	}
	tests := []struct {
		name       string
		ctx        context.Context
		handleDone <-chan struct{}
		want       error
	}{
		{name: "live context", ctx: &elapsedDeadlineCtx{Context: context.Background()}},
		{name: "live context and closed handle", ctx: &elapsedDeadlineCtx{Context: context.Background()}, handleDone: closedHandle, want: errHandleClosed},
		{name: "elapsed deadline", ctx: elapsed(), want: context.DeadlineExceeded},
		{name: "elapsed deadline wins over the closed handle", ctx: elapsed(), handleDone: closedHandle, want: context.DeadlineExceeded},
		{name: "canceled context wins over the closed handle", ctx: canceled(), handleDone: closedHandle, want: context.Canceled},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if err := peerReceiveError(tt.ctx, tt.handleDone); !errors.Is(err, tt.want) || (tt.want == nil) != (err == nil) {
				t.Fatalf("peerReceiveError = %v, want %v", err, tt.want)
			}
		})
	}
}

// TestStreamRecvElapsedDeadline checks that a receive whose caller deadline
// has passed, while the timer has yet to cancel the context, returns
// context.DeadlineExceeded and no frame, leaves the queued frames in place,
// and that a caller with a live deadline still receives them in order.
func TestStreamRecvElapsedDeadline(t *testing.T) {
	t.Parallel()
	_, st, _ := newDispatchSession(t)
	handleDone := make(chan struct{})
	want := []*ownsandv1.DataFrame{
		datapath.MustNewFrame(st.id, "", &ownsandv1.ErrorDetail{Message: "one"}),
		datapath.MustNewFrame(st.id, "", &ownsandv1.ErrorDetail{Message: "two"}),
	}
	for _, f := range want {
		st.ch <- f
	}
	ctx := &elapsedDeadlineCtx{Context: t.Context()}
	f, err := st.recvUntilHandleClose(ctx, handleDone)
	if err != nil || f != want[0] {
		t.Fatalf("recv before the deadline = (%v, %v), want the first queued frame", f, err)
	}
	ctx.elapse()
	if ctx.Err() != nil {
		t.Fatalf("the test context ended with %v; the case needs a context that is not yet canceled", ctx.Err())
	}
	if f, err := st.recvUntilHandleClose(ctx, handleDone); f != nil || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("recv after the deadline = (%v, %v), want (nil, context.DeadlineExceeded)", f, err)
	}
	if f, err := st.recv(ctx); f != nil || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("recv without handle after the deadline = (%v, %v), want (nil, context.DeadlineExceeded)", f, err)
	}
	if got := len(st.ch); got != 1 {
		t.Fatalf("recv consumed a queued frame: %d left, want 1", got)
	}
	// The same frame is still delivered to a caller whose deadline is live.
	if f, err := st.recvUntilHandleClose(t.Context(), handleDone); err != nil || f != want[1] {
		t.Fatalf("recv with a live context = (%v, %v), want the second queued frame", f, err)
	}
}

// TestStreamRecvRejectsPeerEventsAfterElapsedDeadline checks that a peer frame
// that is queued when the caller deadline passes, before its timer cancels the
// context, reaches no exec callback, file writer or terminal result. The
// deadline passes after the receive took the frame and before the delivery
// check.
func TestStreamRecvRejectsPeerEventsAfterElapsedDeadline(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		payload proto.Message
	}{
		{name: "exec output", payload: &ownsandv1.ExecEvent{Event: &ownsandv1.ExecEvent_Stdout{
			Stdout: &ownsandv1.ExecOutput{Data: []byte("output")},
		}}},
		{name: "exec exit", payload: exitedEvent(0)},
		{name: "file chunk", payload: &ownsandv1.FileReadEvent{Event: &ownsandv1.FileReadEvent_Chunk{
			Chunk: &ownsandv1.FileChunk{Data: []byte("data")},
		}}},
		{name: "file end", payload: &ownsandv1.FileReadEvent{Event: &ownsandv1.FileReadEvent_End{
			End: &ownsandv1.FileReadEnd{},
		}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx, stop := context.WithTimeout(t.Context(), 10*time.Second)
			defer stop()
			cp := newFakeCP(t)
			waiting := make(chan struct{})
			cp.p2pScript = func(int) p2pAction {
				return p2pAction{raw: func(id uint64, sandboxID string) *ownsandv1.DataFrame {
					select {
					case <-waiting:
					case <-ctx.Done():
					}
					return datapath.MustNewFrame(id, sandboxID, tt.payload)
				}}
			}
			s := cp.handle(t, cp.client(t, TransportPeerToPeer))
			sess, err := s.dp.route(ctx)
			if err != nil || sess == nil {
				t.Fatalf("open peer session: %v", err)
			}
			callCtx := &elapsedDeadlineCtx{Context: ctx}
			waitingToSend := true
			gated := &recvTestContext{Context: callCtx, beforeDone: func() {
				// The send turn also checks Done. Let the request go out first.
				if waitingToSend {
					waitingToSend = false
					return
				}
				if callCtx.elapsed.Load() {
					return
				}
				close(waiting)
				requireReady(t, ctx, "peer frame queued", func() bool {
					sess.mu.Lock()
					defer sess.mu.Unlock()
					st := sess.streams[1]
					return st != nil && len(st.ch) > 0
				}, nil)
				// The deadline passes with the frame queued; its timer has
				// yet to cancel the context.
				callCtx.elapse()
			}}

			switch tt.payload.(type) {
			case *ownsandv1.ExecEvent:
				calls := 0
				result, err := s.Exec(gated, ExecParams{Command: []string{"run"}, OnEvent: func(ExecEvent) error {
					calls++
					return nil
				}})
				if result != nil || calls != 0 || !errors.Is(err, context.DeadlineExceeded) {
					t.Fatalf("Exec = (%+v, %v), callbacks = %d; want context.DeadlineExceeded and no result or callback", result, err, calls)
				}
			case *ownsandv1.FileReadEvent:
				var output bytes.Buffer
				n, err := s.ReadFile(gated, "/file", &output)
				if n != 0 || output.Len() != 0 || !errors.Is(err, context.DeadlineExceeded) {
					t.Fatalf("ReadFile = (%d, %v), output = %q; want context.DeadlineExceeded and no output", n, err, output.Bytes())
				}
			}
			if callCtx.Err() != nil {
				t.Fatalf("the test context ended with %v; the case needs a context that is not yet canceled", callCtx.Err())
			}
		})
	}
}
