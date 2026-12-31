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

// recv is recvUntilHandleClose for a stream without a handle to close.
func (st *p2pStream) recv(ctx context.Context) (*ownsandv1.DataFrame, error) {
	return st.recvUntilHandleClose(ctx, nil)
}

// recvTestContext lets a test coordinate cancellation with a receive check.
type recvTestContext struct {
	context.Context
	beforeDone func()
	beforeErr  func()
}

func (c *recvTestContext) Done() <-chan struct{} {
	if c.beforeDone != nil {
		c.beforeDone()
	}
	return c.Context.Done()
}

func (c *recvTestContext) Err() error {
	if c.beforeErr != nil {
		c.beforeErr()
	}
	return c.Context.Err()
}

func TestStreamRecvContextWinsAtHandoff(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		ready func(s *p2pSession, st *p2pStream)
	}{
		{name: "queued frame", ready: func(_ *p2pSession, st *p2pStream) {
			st.ch <- datapath.MustNewFrame(st.id, "", &ownsandv1.ErrorDetail{Message: "queued"})
		}},
		{name: "stream failure", ready: func(_ *p2pSession, st *p2pStream) {
			st.fail(errors.New("stream failed"))
		}},
		{name: "session end", ready: func(s *p2pSession, _ *p2pStream) {
			s.endErr = errors.New("session ended")
			close(s.done)
		}},
		{name: "failed stream and ended session with queued frame", ready: func(s *p2pSession, st *p2pStream) {
			st.ch <- datapath.MustNewFrame(st.id, "", &ownsandv1.ErrorDetail{Message: "queued"})
			st.fail(&errInvalidFrame{cause: datapath.ErrMalformedFrame})
			s.end(&errSessionEnded{})
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s, st, _ := newDispatchSession(t)
			tt.ready(s, st)
			ctx := newExpiringContext()
			entered := false
			gated := &recvTestContext{Context: ctx, beforeErr: func() {
				if entered {
					ctx.expire()
				}
				entered = true
			}}
			if f, err := st.recv(gated); f != nil || !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("recv = (%v, %v), want (nil, context.DeadlineExceeded)", f, err)
			}
		})
	}
}

func TestStreamRecvCancelWithReadyFrame(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		end  func(st *p2pStream)
	}{
		{name: "active stream", end: func(*p2pStream) {}},
		{name: "failed stream", end: func(st *p2pStream) { st.fail(errors.New("stream failed")) }},
		{name: "ended session", end: func(st *p2pStream) {
			st.s.endErr = errors.New("session ended")
			close(st.s.done)
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Done runs after the fast queue check. Repeat so select can take
			// the frame directly or drain it after a failure or session end.
			for i := range 32 {
				_, st, _ := newDispatchSession(t)
				ctx, cancel := context.WithCancel(t.Context())
				gated := &recvTestContext{Context: ctx, beforeDone: func() {
					st.ch <- datapath.MustNewFrame(st.id, "", &ownsandv1.ErrorDetail{Message: "queued"})
					tt.end(st)
					cancel()
				}}
				f, err := st.recv(gated)
				cancel()
				if f != nil || !errors.Is(err, context.Canceled) {
					t.Fatalf("iteration %d: recv = (%v, %v), want (nil, context.Canceled)", i, f, err)
				}
			}
		})
	}
}

func TestStreamRecvRejectsLatePeerEvents(t *testing.T) {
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
			callCtx, cancel := context.WithCancel(ctx)
			defer cancel()
			waitingToSend := true
			atReceive := false
			gated := &recvTestContext{Context: callCtx, beforeDone: func() {
				// The send turn also checks Done. Let the request go out first.
				if waitingToSend {
					waitingToSend = false
					return
				}
				close(waiting)
				requireReady(t, ctx, "peer frame queued", func() bool {
					sess.mu.Lock()
					defer sess.mu.Unlock()
					st := sess.streams[1]
					return st != nil && len(st.ch) > 0
				}, nil)
				atReceive = true
			}, beforeErr: func() {
				// Let select take the frame, then cancel at the handoff check.
				if atReceive {
					cancel()
				}
			}}

			switch tt.payload.(type) {
			case *ownsandv1.ExecEvent:
				calls := 0
				result, err := s.Exec(gated, ExecParams{Command: []string{"run"}, OnEvent: func(ExecEvent) error {
					calls++
					return nil
				}})
				if result != nil || calls != 0 || !errors.Is(err, context.Canceled) {
					t.Fatalf("Exec = (%+v, %v), callbacks = %d; want context.Canceled and no result or callback", result, err, calls)
				}
			case *ownsandv1.FileReadEvent:
				var output bytes.Buffer
				n, err := s.ReadFile(gated, "/file", &output)
				if n != 0 || output.Len() != 0 || !errors.Is(err, context.Canceled) {
					t.Fatalf("ReadFile = (%d, %v), output = %q; want context.Canceled and no output", n, err, output.Bytes())
				}
			}
		})
	}
}

// TestStreamRecvCanceledContextSkipsQueuedFrames checks that a caller whose
// context is done receives its context error and no queued frame, even when
// the queue still holds frames and when the stream has failed or the session
// has ended.
func TestStreamRecvCanceledContextSkipsQueuedFrames(t *testing.T) {
	t.Parallel()
	queued := func(st *p2pStream) {
		st.ch <- datapath.MustNewFrame(st.id, "", &ownsandv1.ErrorDetail{Message: "queued"})
	}
	tests := []struct {
		name  string
		setup func(s *p2pSession, st *p2pStream)
	}{
		{name: "active stream", setup: func(s *p2pSession, st *p2pStream) {}},
		{name: "failed stream", setup: func(s *p2pSession, st *p2pStream) { st.fail(errors.New("stream failed")) }},
		{name: "ended session", setup: func(s *p2pSession, st *p2pStream) {
			s.endErr = errors.New("session ended")
			close(s.done)
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s, st, _ := newDispatchSession(t)
			queued(st)
			queued(st)
			tt.setup(s, st)
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			f, err := st.recv(ctx)
			if f != nil || !errors.Is(err, context.Canceled) {
				t.Fatalf("recv = (%v, %v), want (nil, context.Canceled)", f, err)
			}
			if got := len(st.ch); got != 2 {
				t.Fatalf("recv consumed a queued frame: %d left, want 2", got)
			}
		})
	}
}

// TestStreamRecvDrainsQueuedFramesForActiveContext checks that a caller with a
// live context still receives the frames that were queued before a stream
// failure or the end of the session, and then the failure or end error.
func TestStreamRecvDrainsQueuedFramesForActiveContext(t *testing.T) {
	t.Parallel()
	failErr := &errInvalidFrame{cause: errors.New("invalid response")}
	endErr := &errSessionEnded{}
	closedErr := &errP2PFailed{cause: errors.New("channel closed")}
	tests := []struct {
		name      string
		streamErr error
		endErr    error
		wantErr   error
	}{
		{name: "failed stream", streamErr: failErr, wantErr: failErr},
		{name: "ended session", endErr: endErr, wantErr: endErr},
		{name: "failed stream and ended session", streamErr: failErr, endErr: endErr, wantErr: failErr},
		{name: "failed stream and closed channel", streamErr: failErr, endErr: closedErr, wantErr: failErr},
		{name: "closed channel only", endErr: closedErr, wantErr: closedErr},
		{name: "stream overrun", streamErr: errStreamOverrun, wantErr: errStreamOverrun},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s, st, _ := newDispatchSession(t)
			handleDone := make(chan struct{})
			want := []*ownsandv1.DataFrame{
				datapath.MustNewFrame(st.id, "", &ownsandv1.ErrorDetail{Message: "one"}),
				datapath.MustNewFrame(st.id, "", &ownsandv1.ErrorDetail{Message: "two"}),
			}
			for _, f := range want {
				st.ch <- f
			}
			if tt.streamErr != nil {
				st.fail(tt.streamErr)
			}
			if tt.endErr != nil {
				s.end(tt.endErr)
			}
			for i, w := range want {
				f, err := st.recvUntilHandleClose(t.Context(), handleDone)
				if err != nil || f != w {
					t.Fatalf("recv %d = (%v, %v), want the queued frame", i, f, err)
				}
			}
			for i := range 32 {
				if f, err := st.recvUntilHandleClose(t.Context(), handleDone); f != nil || err != tt.wantErr {
					t.Fatalf("recv after drain %d = (%v, %v), want (nil, %v)", i, f, err, tt.wantErr)
				}
			}
		})
	}
}

// TestStreamRecvDrainsFrameQueuedAfterInitialPoll checks that a caller whose
// context stays active receives a frame that arrives after the initial queue
// check, and then the terminal error, when the stream fails or the session
// ends in the same step. The Done hook runs when recvNext enters its blocking
// select, so the frame and the terminal state are both ready there and only
// the drain inside the failed and session-done branches can deliver the frame
// before the error. select picks a ready case at random, so the test repeats.
func TestStreamRecvDrainsFrameQueuedAfterInitialPoll(t *testing.T) {
	t.Parallel()
	failErr := &errInvalidFrame{cause: errors.New("invalid response")}
	endErr := &errSessionEnded{}
	closedErr := &errP2PFailed{cause: errors.New("channel closed")}
	tests := []struct {
		name      string
		streamErr error
		endErr    error
		wantErr   error
	}{
		{name: "failed stream", streamErr: failErr, wantErr: failErr},
		{name: "ended session", endErr: endErr, wantErr: endErr},
		{name: "failed stream and closed channel", streamErr: failErr, endErr: closedErr, wantErr: failErr},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			for i := range 200 {
				s, st, _ := newDispatchSession(t)
				want := datapath.MustNewFrame(st.id, "", &ownsandv1.ErrorDetail{Message: "late"})
				fired := false
				gated := &recvTestContext{Context: t.Context(), beforeDone: func() {
					if fired {
						return
					}
					fired = true
					st.ch <- want
					if tt.streamErr != nil {
						st.fail(tt.streamErr)
					}
					if tt.endErr != nil {
						s.end(tt.endErr)
					}
				}}
				f, err := st.recv(gated)
				if err != nil || f != want {
					t.Fatalf("iteration %d: recv = (%v, %v), want the queued frame", i, f, err)
				}
				if f, err := st.recv(gated); f != nil || err != tt.wantErr {
					t.Fatalf("iteration %d: recv after drain = (%v, %v), want (nil, %v)", i, f, err, tt.wantErr)
				}
			}
		})
	}
}

// TestStreamRecvCancelStopsDrainingRefilledQueue checks that a consumer that
// reads a queue which a producer keeps full stops at the next receive after
// its context is canceled, instead of reading on while frames are available.
func TestStreamRecvCancelStopsDrainingRefilledQueue(t *testing.T) {
	t.Parallel()
	_, st, _ := newDispatchSession(t)
	refill := func() {
		for len(st.ch) < cap(st.ch) {
			st.ch <- datapath.MustNewFrame(st.id, "", &ownsandv1.ErrorDetail{Message: "x"})
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	refill()
	received := 0
	for {
		f, err := st.recv(ctx)
		if err != nil {
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("recv error = %v, want context.Canceled", err)
			}
			break
		}
		if f == nil {
			t.Fatal("recv returned a nil frame without an error")
		}
		received++
		refill()
		if received == 3 {
			cancel()
		}
		if received > 3 {
			t.Fatalf("recv returned frame %d after the cancellation", received)
		}
	}
	if received != 3 {
		t.Fatalf("received %d frames, want exactly 3 (none after the cancellation)", received)
	}
}

// TestExecPeerStopsDeliveringQueuedEventsAfterCancel checks that a peer exec
// whose caller cancels inside the event callback gets no further callback for
// the events that are already queued on its stream.
func TestExecPeerStopsDeliveringQueuedEventsAfterCancel(t *testing.T) {
	t.Parallel()
	cp := newFakeCP(t)
	const first = "first\n"
	var streamID atomic.Uint64
	cp.p2pScript = func(int) p2pAction {
		return p2pAction{raw: func(id uint64, sandboxID string) *ownsandv1.DataFrame {
			streamID.Store(id)
			return datapath.MustNewFrame(id, sandboxID, &ownsandv1.ExecEvent{Event: &ownsandv1.ExecEvent_Stdout{
				Stdout: &ownsandv1.ExecOutput{Data: []byte(first)},
			}})
		}}
	}
	s := cp.handle(t, cp.client(t, TransportPeerToPeer))
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	execCtx, cancelExec := context.WithCancel(ctx)
	defer cancelExec()

	calls := 0
	result, err := s.Exec(execCtx, ExecParams{Command: []string{"run"}, OnEvent: func(ev ExecEvent) error {
		calls++
		if calls > 1 {
			return nil
		}
		if ev.Kind != ExecEventStdout || ev.Offset != 0 || string(ev.Data) != first {
			t.Fatalf("fixture: first event = (%v, %d, %q), want stdout at offset 0 with %q", ev.Kind, ev.Offset, ev.Data, first)
		}
		sess := s.installedSession()
		if sess == nil {
			t.Fatal("fixture: missing peer session for the active exec stream")
		}
		id := streamID.Load()
		sess.mu.Lock()
		st := sess.streams[id]
		sess.mu.Unlock()
		if st == nil {
			t.Fatalf("fixture: missing active exec stream %d", id)
		}
		offset := ev.Offset + int64(len(ev.Data))
		followUp := datapath.MustNewFrame(id, s.id, &ownsandv1.ExecEvent{Event: &ownsandv1.ExecEvent_Stdout{
			Stdout: &ownsandv1.ExecOutput{Offset: offset, Data: []byte("later\n")},
		}})
		// Exec waits for this callback before reading the stream again.
		// Check the queued frame, then put it back for the next receive.
		sess.dispatch(followUp)
		select {
		case queued := <-st.ch:
			if queued != followUp {
				t.Fatalf("fixture: exec stream %d has the wrong frame, want follow-up stdout at offset %d", id, offset)
			}
			st.ch <- queued
		default:
			t.Fatalf("fixture: exec stream %d is missing queued follow-up stdout at offset %d", id, offset)
		}
		cancelExec()
		return nil
	}})
	if result != nil || !errors.Is(err, context.Canceled) {
		t.Fatalf("Exec = (%+v, %v), want (nil, context.Canceled)", result, err)
	}
	if calls != 1 {
		t.Fatalf("Exec callbacks = %d, want exactly one before cancellation", calls)
	}
}

func TestPeerCloseDuringOperationWakesDetachedReceive(t *testing.T) {
	t.Parallel()
	_, st, _ := newDispatchSession(t)
	receiving := make(chan struct{})
	d := newDataPath(nil)
	ctx := &recvTestContext{Context: t.Context(), beforeDone: func() { close(receiving) }}
	done := make(chan error, 1)
	go func() {
		_, err := st.recvUntilHandleClose(ctx, d.done)
		done <- err
	}()
	select {
	case <-receiving:
	case <-time.After(10 * time.Second):
		t.Fatal("stream did not start waiting for a frame")
	}
	// This stream is outside the handle's current session. Its own end
	// signal stays open when the handle closes.
	d.close()
	requireHandleClosed(t, waitOpErr(t, done))
}

func TestPeerCloseQueuedReceiveChecksDeliveryBoundary(t *testing.T) {
	t.Parallel()
	for _, cancelCaller := range []bool{false, true} {
		_, st, _ := newDispatchSession(t)
		st.ch <- datapath.MustNewFrame(st.id, "", exitedEvent(0))
		d := newDataPath(nil)
		ctx, cancel := context.WithCancel(t.Context())
		t.Cleanup(cancel)
		checks := 0
		gated := &recvTestContext{Context: ctx, beforeErr: func() {
			checks++
			if checks == 2 {
				d.close()
				if cancelCaller {
					cancel()
				}
			}
		}}
		want := errHandleClosed
		if cancelCaller {
			want = context.Canceled
		}
		if f, err := st.recvUntilHandleClose(gated, d.done); f != nil || err != want {
			t.Fatalf("recv with caller canceled = %v: got (%v, %v), want (nil, %v)", cancelCaller, f, err, want)
		}
	}
}

func TestPeerExecCloseWithQueuedOutputAndExit(t *testing.T) {
	t.Parallel()
	for _, tr := range []Transport{TransportAuto, TransportPeerToPeer} {
		for _, cc := range closeCases {
			for _, attach := range []bool{false, true} {
				op := "Exec"
				if attach {
					op = "AttachExec"
				}
				t.Run(tr.String()+"/"+cc.name+"/"+op, func(t *testing.T) {
					cp := newFakeCP(t)
					cp.p2pScript = func(int) p2pAction { return p2pAction{omitKeepalives: true} }
					s := cp.handle(t, cp.client(t, tr))
					queue := make(chan struct{})
					cp.agent.run = func(_ []string, e *fakeExec) {
						e.write(0, []byte("first\n"))
						select {
						case <-queue:
							e.write(0, []byte("queued\n"))
							e.finish(exitedEvent(0))
						case <-t.Context().Done():
						}
					}
					const id = "01900000-0000-7000-8000-000000000001"
					if attach {
						cp.agent.startExec(cp, &ownsandv1.ExecRequest{ExecId: id, Command: []string{"run"}})
					}
					entered, release := make(chan struct{}), make(chan struct{})
					defer close(release)
					out := make(chan execResult, 1)
					var stdout []string
					onEvent := func(ev ExecEvent) error {
						if ev.Kind == ExecEventStdout {
							stdout = append(stdout, string(ev.Data))
							if len(stdout) == 1 {
								close(entered)
								<-release
							}
						}
						return nil
					}
					go func() {
						var res *ExecResult
						var err error
						if attach {
							res, err = s.AttachExec(t.Context(), id, AttachParams{OnEvent: onEvent})
						} else {
							res, err = s.Exec(t.Context(), ExecParams{ExecID: id, Command: []string{"run"}, OnEvent: onEvent})
						}
						out <- execResult{res: res, err: err}
					}()
					select {
					case <-entered:
					case r := <-out:
						t.Fatalf("operation ended before stdout: %+v", r)
					case <-time.After(10 * time.Second):
						t.Fatal("first stdout did not reach the callback")
					}
					// Auto may fall back to the relay; then there is no peer session
					// and the queued-output setup below cannot hold.
					sess := s.installedSession()
					if sess == nil || s.Transport() != p2pTransport || len(cp.authRequests()) != 0 {
						t.Fatalf("fixture: peer session installed = %t, transport = %v, AuthorizeRelay calls = %d; want stdout over a peer session", sess != nil, s.Transport(), len(cp.authRequests()))
					}
					close(queue)
					waitFor(t, "queued stdout and exit", func() bool {
						sess.mu.Lock()
						defer sess.mu.Unlock()
						for _, st := range sess.streams {
							if len(st.ch) == 2 {
								return true
							}
						}
						return false
					})
					cc.close(t, s)
					release <- struct{}{}
					r := waitExec(t, out)
					requireHandleClosed(t, r.err)
					if r.res != nil || len(stdout) != 1 || stdout[0] != "first\n" {
						t.Fatalf("result = %+v, stdout = %q", r.res, stdout)
					}
					if s.Transport() != p2pTransport || len(cp.authRequests()) != 0 || cp.agent.totalRuns() != 1 {
						t.Fatalf("transport = %v, AuthorizeRelay calls = %d, runs = %d", s.Transport(), len(cp.authRequests()), cp.agent.totalRuns())
					}
				})
			}
		}
	}
}

func TestPostDrainSessionEnd(t *testing.T) {
	t.Parallel()
	invalid := &errInvalidFrame{cause: errors.New("invalid response")}
	closed := &errP2PFailed{cause: errors.New("channel closed")}
	other := errors.New("stream failed")
	open := make(chan struct{})
	shut := make(chan struct{})
	close(shut)
	tests := []struct {
		name    string
		failed  <-chan struct{}
		failErr error
		endErr  error
		want    error
	}{
		{name: "invalid frame wins over channel closure", failed: shut, failErr: invalid, endErr: closed, want: invalid},
		{name: "invalid frame wins over normal end", failed: shut, failErr: invalid, endErr: &errSessionEnded{}, want: invalid},
		{name: "channel closure only", failed: open, endErr: closed, want: closed},
		{name: "non-validation failure keeps end error", failed: shut, failErr: other, endErr: closed, want: closed},
		{name: "failed stream without error keeps end error", failed: shut, endErr: closed, want: closed},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := postDrainSessionEnd(tt.failed, func() error { return tt.failErr }, tt.endErr); got != tt.want {
				t.Fatalf("postDrainSessionEnd = %v, want %v", got, tt.want)
			}
		})
	}
}

// TestPostDrainSessionEndReadsFailErrAfterFailed pins the ordering that makes
// the failure error safe to read: the stream writes it before it closes
// failed, so the read must wait for a receive from failed.
func TestPostDrainSessionEndReadsFailErrAfterFailed(t *testing.T) {
	t.Parallel()
	closed := &errP2PFailed{cause: errors.New("channel closed")}
	reads := 0
	failErr := func() error {
		reads++
		return nil
	}
	if got := postDrainSessionEnd(make(chan struct{}), failErr, closed); got != closed || reads != 0 {
		t.Fatalf("open failed: got %v with %d failErr reads, want %v with none", got, reads, closed)
	}
	shut := make(chan struct{})
	close(shut)
	if got := postDrainSessionEnd(shut, failErr, closed); got != closed || reads != 1 {
		t.Fatalf("closed failed: got %v with %d failErr reads, want %v with one", got, reads, closed)
	}
}

// TestStreamRecvSessionEndRacesStreamFailure shuts the session down while the
// receive callback concurrently fails the stream. The session-done branch must
// not read the failure error before it observes failed closed: under -race an
// unordered read is reported as a data race. Either outcome of the race is a
// valid classification; a published validation error is then always kept.
func TestStreamRecvSessionEndRacesStreamFailure(t *testing.T) {
	t.Parallel()
	invalid := &errInvalidFrame{cause: datapath.ErrMalformedFrame}
	ended := &errP2PFailed{cause: errors.New("channel closed")}
	for i := 0; i < 500; i++ {
		s := &p2pSession{done: make(chan struct{}), endErr: ended}
		close(s.done)
		st := &p2pStream{s: s, id: 1, ch: make(chan *ownsandv1.DataFrame, 1), closed: make(chan struct{}), failed: make(chan struct{})}
		gate := make(chan struct{})
		finished := make(chan struct{})
		go func() {
			defer close(finished)
			<-gate
			st.fail(invalid)
		}()
		close(gate)
		f, err := st.recvNext(t.Context(), nil)
		if f != nil || (err != error(invalid) && err != error(ended)) {
			t.Fatalf("iteration %d: recvNext = (%v, %v), want (nil, invalid frame or session end)", i, f, err)
		}
		<-finished
		// Once the failure is published, it keeps precedence over the session
		// end after the queue drains.
		if f, err := st.recvNext(t.Context(), nil); f != nil || (err != error(invalid) && err != error(ended)) {
			t.Fatalf("iteration %d: recvNext after fail = (%v, %v)", i, f, err)
		}
		if got := postDrainSessionEnd(st.failed, func() error { return st.failErr }, ended); got != error(invalid) {
			t.Fatalf("iteration %d: published failure = %v, want the invalid frame error", i, got)
		}
	}
}
