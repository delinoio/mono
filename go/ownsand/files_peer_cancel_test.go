// SPDX-License-Identifier: Apache-2.0

package ownsand

import (
	"context"
	"errors"
	"testing"

	"github.com/delinoio/mono/go/ownsand/datapath"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// TestStreamRecvWriteResultPreservesResultOnContextEnd checks that an already
// received write result survives caller cancellation while a closed handle
// still discards it, and that the general receive keeps its no-frame contract.
func TestStreamRecvWriteResultPreservesResultOnContextEnd(t *testing.T) {
	t.Parallel()
	newResult := func(st *p2pStream) *ownsandv1.DataFrame {
		return datapath.MustNewFrame(st.id, "", &ownsandv1.WriteFileResponse{
			WriteId: "0192f4b6-7c3a-7def-8abc-0123456789ad",
			Offset:  0,
			Length:  2,
		})
	}
	t.Run("queued result with canceled caller", func(t *testing.T) {
		t.Parallel()
		_, st, _ := newDispatchSession(t)
		frame := newResult(st)
		st.ch <- frame
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if f, err := st.recvWriteResult(ctx, nil); f != frame || err != nil {
			t.Fatalf("recvWriteResult = (%v, %v), want the queued result", f, err)
		}
	})
	t.Run("absent result with canceled caller", func(t *testing.T) {
		t.Parallel()
		_, st, _ := newDispatchSession(t)
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if f, err := st.recvWriteResult(ctx, nil); f != nil || !errors.Is(err, context.Canceled) {
			t.Fatalf("recvWriteResult = (%v, %v), want (nil, context.Canceled)", f, err)
		}
	})
	t.Run("result removed before cancellation", func(t *testing.T) {
		t.Parallel()
		_, st, _ := newDispatchSession(t)
		frame := newResult(st)
		st.ch <- frame
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		entered := false
		gated := &recvTestContext{Context: ctx, beforeErr: func() {
			if entered {
				cancel()
			}
			entered = true
		}}
		if f, err := st.recvWriteResult(gated, nil); f != frame || err != nil {
			t.Fatalf("recvWriteResult = (%v, %v), want the received result", f, err)
		}
		if !errors.Is(ctx.Err(), context.Canceled) {
			t.Fatalf("caller context error = %v, want context.Canceled", ctx.Err())
		}
	})
	t.Run("general receive discards removed result", func(t *testing.T) {
		t.Parallel()
		_, st, _ := newDispatchSession(t)
		st.ch <- newResult(st)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		entered := false
		gated := &recvTestContext{Context: ctx, beforeErr: func() {
			if entered {
				cancel()
			}
			entered = true
		}}
		if f, err := st.recvUntilHandleClose(gated, nil); f != nil || !errors.Is(err, context.Canceled) {
			t.Fatalf("recvUntilHandleClose = (%v, %v), want (nil, context.Canceled)", f, err)
		}
	})
	t.Run("closed handle discards queued result", func(t *testing.T) {
		t.Parallel()
		_, st, _ := newDispatchSession(t)
		st.ch <- newResult(st)
		handleDone := make(chan struct{})
		close(handleDone)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		if f, err := st.recvWriteResult(ctx, handleDone); f != nil || !errors.Is(err, errHandleClosed) {
			t.Fatalf("recvWriteResult with active caller = (%v, %v), want (nil, errHandleClosed)", f, err)
		}
		cancel()
		if f, err := st.recvWriteResult(ctx, handleDone); f != nil || !errors.Is(err, context.Canceled) {
			t.Fatalf("recvWriteResult with canceled caller = (%v, %v), want (nil, context.Canceled)", f, err)
		}
	})
}

// TestStreamRecvWriteResultRechecksQueueAfterBlockingSelect checks that a write
// result queued after recvNext's initial queue check is not lost when the
// blocking select picks the context end. The Done hook queues the frame and
// cancels the context while the select operands are evaluated, so both cases
// are ready and select picks either; repeating covers both choices.
func TestStreamRecvWriteResultRechecksQueueAfterBlockingSelect(t *testing.T) {
	t.Parallel()
	newResult := func(st *p2pStream) *ownsandv1.DataFrame {
		return datapath.MustNewFrame(st.id, "", &ownsandv1.WriteFileResponse{
			WriteId: "0192f4b6-7c3a-7def-8abc-0123456789ad",
			Offset:  0,
			Length:  2,
		})
	}
	for i := range 200 {
		_, st, _ := newDispatchSession(t)
		frame := newResult(st)
		ctx, cancel := context.WithCancel(t.Context())
		fired := false
		gated := &recvTestContext{Context: ctx, beforeDone: func() {
			if fired {
				return
			}
			fired = true
			st.ch <- frame
			cancel()
		}}
		f, err := st.recvWriteResult(gated, nil)
		cancel()
		if f != frame || err != nil {
			t.Fatalf("iteration %d: recvWriteResult = (%v, %v), want the queued result", i, f, err)
		}
	}
}

// TestStreamRecvWriteResultRechecksQueueAfterContextError checks the ordered
// path where recvNext has already returned the context error and a write result
// arrives before recvWriteResult honors it. The second Err call runs after
// recvNext returned and before the queue check.
func TestStreamRecvWriteResultRechecksQueueAfterContextError(t *testing.T) {
	t.Parallel()
	_, st, _ := newDispatchSession(t)
	frame := datapath.MustNewFrame(st.id, "", &ownsandv1.WriteFileResponse{
		WriteId: "0192f4b6-7c3a-7def-8abc-0123456789ad",
		Offset:  0,
		Length:  2,
	})
	ctx, cancel := context.WithCancel(t.Context())
	checks := 0
	gated := &recvTestContext{Context: ctx, beforeDone: cancel, beforeErr: func() {
		checks++
		if checks == 2 {
			st.ch <- frame
		}
	}}
	f, err := st.recvWriteResult(gated, nil)
	cancel()
	if f != frame || err != nil {
		t.Fatalf("recvWriteResult = (%v, %v), want the queued result", f, err)
	}
}

// TestStreamRecvWriteResultRechecksHandleCloseAfterQueueCheck checks that a
// write result queued after Close runs is not delivered when Close observes
// the handle open at the initial queue check and the close lands before the
// dequeue. The hook runs after the initial closure check.
func TestStreamRecvWriteResultRechecksHandleCloseAfterQueueCheck(t *testing.T) {
	t.Parallel()
	_, st, _ := newDispatchSession(t)
	frame := datapath.MustNewFrame(st.id, "", &ownsandv1.WriteFileResponse{
		WriteId: "0192f4b6-7c3a-7def-8abc-0123456789ad",
		Offset:  0,
		Length:  2,
	})
	handleDone := make(chan struct{})
	st.afterQueueOpenCheck = func() {
		close(handleDone)
		st.ch <- frame
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	f, err := st.recvWriteResult(ctx, handleDone)
	if f != nil || !errors.Is(err, context.Canceled) {
		t.Fatalf("recvWriteResult = (%v, %v), want (nil, context.Canceled)", f, err)
	}
}

// TestWriteChunkPeerAckQueuedAtReceiveContextEnd checks that a peer write
// acknowledgement that arrives after recvNext's initial queue check is
// returned with the caller cancellation when the blocking select picks the
// context end. It repeats because both select cases can be ready.
func TestWriteChunkPeerAckQueuedAtReceiveContextEnd(t *testing.T) {
	t.Parallel()
	for range 16 {
		t.Run("iteration", func(t *testing.T) {
			cp := newFakeCP(t)
			c := cp.client(t, TransportPeerToPeer)
			c.timing.writeAttemptDeadline = agentGateTimeout
			gate := make(chan struct{})
			cp.p2pScript = func(int) p2pAction {
				return p2pAction{writeReplyGate: gate}
			}
			s := cp.handle(t, c)
			callerCtx, cancel := context.WithCancel(t.Context())
			defer cancel()
			sess, err := s.dp.route(callerCtx)
			if err != nil || sess == nil {
				t.Fatalf("open peer session: %v", err)
			}
			streamID := uint64(1)
			doneCalls := 0
			fired := false
			var attemptCancel context.CancelFunc
			c.timing.attemptContext = func(parent context.Context) (context.Context, context.CancelFunc) {
				attemptCtx, cancelAttempt := context.WithCancel(parent)
				attemptCancel = cancelAttempt
				gated := &recvTestContext{Context: attemptCtx, beforeDone: func() {
					// The first Done call is openStream acquiring the send turn.
					// The second is recvNext's blocking select.
					if fired {
						return
					}
					doneCalls++
					if doneCalls != 2 {
						return
					}
					fired = true
					close(gate)
					requireReady(t, t.Context(), "peer write acknowledgement queued", func() bool {
						sess.mu.Lock()
						defer sess.mu.Unlock()
						st := sess.streams[streamID]
						return st != nil && len(st.ch) > 0
					}, nil)
					cancel()
				}}
				return gated, cancelAttempt
			}
			fw, err := s.OpenFileWrite(FileWriteParams{WriteID: mustID(t), Path: "/f"})
			if err != nil {
				t.Fatal(err)
			}
			res, err := fw.WriteChunk(callerCtx, 0, []byte("ab"))
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("write returned %v, want context.Canceled", err)
			}
			if res == nil || res.GetOffset() != 0 || res.GetLength() != 2 || res.GetFinished() {
				t.Fatalf("write returned acknowledgement %v, want offset 0 length 2 unfinished", res)
			}
			if attemptCancel == nil {
				t.Fatal("attempt context was not used")
			}
			attemptCancel()
		})
	}
}

// TestWriteChunkPeerInvalidAckWithCancellation checks that a queued
// acknowledgement with a different write ID does not become a response when
// the caller cancels: validation still rejects it and returns no response.
func TestWriteChunkPeerInvalidAckWithCancellation(t *testing.T) {
	t.Parallel()
	cp := newFakeCP(t)
	c := cp.client(t, TransportPeerToPeer)
	c.timing.writeAttemptDeadline = agentGateTimeout
	cp.agent.mutateWriteReply = func(_ int, res *ownsandv1.WriteFileResponse) {
		res.WriteId = "0192f4b6-7c3a-7def-8abc-0123456789ae"
	}
	s := cp.handle(t, c)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	sess, err := s.dp.route(ctx)
	if err != nil || sess == nil {
		t.Fatalf("open peer session: %v", err)
	}
	resume := holdPeerWriteReply(t, sess, 1)
	defer resume()
	fw, err := s.OpenFileWrite(FileWriteParams{WriteID: mustID(t), Path: "/f"})
	if err != nil {
		t.Fatal(err)
	}
	result := make(chan peerFileResult, 1)
	go func() {
		var r peerFileResult
		r.ack, r.err = fw.WriteChunk(ctx, 0, []byte("ab"))
		result <- r
	}()
	waitForPeerFileQueue(t, sess, 1, 1)
	cancel()
	resume()
	r := waitPeerFileResult(t, result)
	if r.ack != nil || !errors.Is(r.err, context.Canceled) {
		t.Fatalf("write returned (%v, %v), want (nil, context.Canceled)", r.ack, r.err)
	}
}

// TestWriteChunkPeerLateAckAfterContextEnd checks that FileWrite.WriteChunk
// and Finish return a validated acknowledgement that the peer already queued
// when the caller context ends before the SDK handles it.
func TestWriteChunkPeerLateAckAfterContextEnd(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		finish bool
		cancel bool
	}{
		{name: "canceled chunk", cancel: true},
		{name: "canceled finish", finish: true, cancel: true},
		{name: "elapsed deadline chunk"},
		{name: "elapsed deadline finish", finish: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			cp := newFakeCP(t)
			c := cp.client(t, TransportPeerToPeer)
			c.timing.writeAttemptDeadline = agentGateTimeout
			if !tc.cancel {
				// Let the attempt context inherit the caller's elapsed deadline
				// instead of capturing it at attempt start.
				c.timing.attemptContext = func(parent context.Context) (context.Context, context.CancelFunc) {
					return context.WithCancel(parent)
				}
			}
			s := cp.handle(t, c)
			var (
				ctx    context.Context
				stop   context.CancelFunc
				elapse func()
			)
			if tc.cancel {
				cancelCtx, cancel := context.WithCancel(t.Context())
				ctx, stop = cancelCtx, cancel
			} else {
				elapsedCtx := &elapsedDeadlineCtx{Context: t.Context()}
				ctx, stop, elapse = elapsedCtx, func() {}, elapsedCtx.elapse
			}
			defer stop()
			sess, err := s.dp.route(ctx)
			if err != nil || sess == nil {
				t.Fatalf("open peer session: %v", err)
			}
			streamID := uint64(1)
			resume := holdPeerWriteReply(t, sess, streamID)
			defer resume()
			fw, err := s.OpenFileWrite(FileWriteParams{WriteID: mustID(t), Path: "/f"})
			if err != nil {
				t.Fatal(err)
			}
			result := make(chan peerFileResult, 1)
			go func() {
				var r peerFileResult
				if tc.finish {
					r.ack, r.err = fw.Finish(ctx, 0, []byte("ab"), 2, 0o644)
				} else {
					r.ack, r.err = fw.WriteChunk(ctx, 0, []byte("ab"))
				}
				result <- r
			}()
			waitForPeerFileQueue(t, sess, streamID, 1)
			if tc.cancel {
				stop()
			} else {
				elapse()
			}
			resume()
			r := waitPeerFileResult(t, result)
			wantErr := context.DeadlineExceeded
			if tc.cancel {
				wantErr = context.Canceled
			}
			if !errors.Is(r.err, wantErr) {
				t.Fatalf("write returned %v, want %v", r.err, wantErr)
			}
			if r.ack == nil || r.ack.GetOffset() != 0 || r.ack.GetLength() != 2 || r.ack.GetFinished() != tc.finish || (tc.finish && r.ack.GetSizeBytes() != 2) {
				t.Fatalf("write returned acknowledgement %v, want offset 0 length 2 finished %t", r.ack, tc.finish)
			}
			if !tc.cancel && ctx.Err() != nil {
				t.Fatalf("the test context ended with %v; the case needs a context that is not yet canceled", ctx.Err())
			}
		})
	}
}
