// SPDX-License-Identifier: Apache-2.0

package ownsand

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/delinoio/mono/go/ownsand/datapath"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/pion/webrtc/v4"
)

// holdSendAt makes the session report a full send buffer from the n-th check
// of the buffered amount on (1-based), so a send stops at fragment n-1 and
// waits for the buffer to drain. The returned channel closes at the first
// check that reports the full buffer, which is when the send is waiting.
func holdSendAt(sess *p2pSession, n int64) <-chan struct{} {
	waiting := make(chan struct{})
	var calls atomic.Int64
	sess.sendTurn <- struct{}{}
	defer func() { <-sess.sendTurn }()
	sess.bufferedAmount = func() uint64 {
		call := calls.Add(1)
		if call < n {
			return 0
		}
		if call == n {
			close(waiting)
		}
		return maxBufferedAmount + 1
	}
	return waiting
}

// multiFragmentFrame returns a frame that the SDK splits into three data
// channel messages.
func multiFragmentFrame(t *testing.T, sess *p2pSession, id uint64) *ownsandv1.DataFrame {
	t.Helper()
	f := datapath.MustNewFrame(id, sess.sandboxID, &ownsandv1.WriteFileRequest{
		WriteId: mustID(t),
		Path:    "/torn",
		Data:    bytes.Repeat([]byte("x"), 2*datapath.MaxDataChannelMessageSize+100),
	})
	msgs, err := datapath.EncodeMessages(f)
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) < 3 {
		t.Fatalf("frame has %d messages, want at least 3", len(msgs))
	}
	return f
}

// readyPoll is how often awaitReady re-checks its condition. The wait is
// bounded by the caller's context, not by this interval.
const readyPoll = time.Millisecond

// awaitReady waits until ready reports true and returns the channel for the
// subsequent worker wait. It checks readiness again when the worker finishes
// or ctx ends. If the worker result was already received, the returned channel
// holds that result. If readiness is still false, the error names the phase.
func awaitReady(ctx context.Context, phase string, ready func() bool, done <-chan error) (<-chan error, error) {
	tick := time.NewTicker(readyPoll)
	defer tick.Stop()
	for {
		if ready() {
			return done, nil
		}
		select {
		case err := <-done:
			if ready() {
				result := make(chan error, 1)
				result <- err
				return result, nil
			}
			return nil, fmt.Errorf("the worker exited before %s: %v", phase, err)
		case <-ctx.Done():
			if ready() {
				return done, nil
			}
			return nil, fmt.Errorf("%s never arrived: %w", phase, ctx.Err())
		case <-tick.C:
		}
	}
}

// awaitWorker returns the result of the worker on done, or an error that names
// the phase when ctx ends first.
func awaitWorker(ctx context.Context, phase string, done <-chan error) (error, error) {
	select {
	case err := <-done:
		return err, nil
	case <-ctx.Done():
		return nil, fmt.Errorf("the worker did not finish %s: %w", phase, ctx.Err())
	}
}

// closed reports whether ch is closed, without blocking.
func closed(ch <-chan struct{}) func() bool {
	return func() bool {
		select {
		case <-ch:
			return true
		default:
			return false
		}
	}
}

// requireReady returns the channel for the worker wait or fails the test with
// the phase-specific diagnostic of awaitReady.
func requireReady(t *testing.T, ctx context.Context, phase string, ready func() bool, done <-chan error) <-chan error {
	t.Helper()
	workerDone, err := awaitReady(ctx, phase, ready, done)
	if err != nil {
		t.Fatal(err)
	}
	return workerDone
}

// requireWorker returns the worker result or fails the test with the
// phase-specific diagnostic of awaitWorker.
func requireWorker(t *testing.T, ctx context.Context, phase string, done <-chan error) error {
	t.Helper()
	res, err := awaitWorker(ctx, phase, done)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

// streamCount returns the number of streams that the session has registered.
func streamCount(sess *p2pSession) int {
	sess.mu.Lock()
	defer sess.mu.Unlock()
	return len(sess.streams)
}

// errManualExpiry is the cancellation cause that expire records. Err reports
// context.DeadlineExceeded only for this cause, so the first cancellation of
// the context decides the error and no later one changes it.
var errManualExpiry = errors.New("manual deadline expired")

// manualDeadlineCtx is a context that reports context.DeadlineExceeded after
// expire is called. A test uses it where a real timer would race with the
// observation of the state that the deadline interrupts: it expires the
// context only after the test observed that state. It ends with its parent
// as well, and then reports the parent's error. Like every context, it keeps
// the first error: a later expire, parent end or cancel does not change it.
type manualDeadlineCtx struct {
	context.Context
	// cancel ends the context without a deadline. It does nothing once the
	// context has ended.
	cancel      context.CancelFunc
	cancelCause context.CancelCauseFunc
}

func newManualDeadlineCtx(parent context.Context) *manualDeadlineCtx {
	inner, cancelCause := context.WithCancelCause(parent)
	return &manualDeadlineCtx{
		Context:     inner,
		cancel:      func() { cancelCause(nil) },
		cancelCause: cancelCause,
	}
}

// expire ends the context with context.DeadlineExceeded unless it has ended
// already. The cancellation itself records the cause, so a reader that sees
// Done closed sees the final error.
func (c *manualDeadlineCtx) expire() {
	c.cancelCause(errManualExpiry)
}

func (c *manualDeadlineCtx) Err() error {
	err := c.Context.Err()
	if err != nil && errors.Is(context.Cause(c.Context), errManualExpiry) {
		return context.DeadlineExceeded
	}
	return err
}

// TestSendCancelledBeforeFirstFragmentKeepsSession checks that a cancelled
// send that wrote nothing leaves the session usable: the next frame is
// decoded by the peer.
func TestSendCancelledBeforeFirstFragmentKeepsSession(t *testing.T) {
	t.Parallel()
	cp := newFakeCP(t)
	s := cp.handle(t, cp.client(t, TransportPeerToPeer))
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	sess, err := s.dp.route(ctx)
	if err != nil || sess == nil {
		t.Fatalf("route: %v, %v", sess, err)
	}
	waiting := holdSendAt(sess, 1)

	// Build the frame here: a worker goroutine must not call t.Fatal.
	frame := multiFragmentFrame(t, sess, 1)
	sendCtx, cancelSend := context.WithCancel(ctx)
	defer cancelSend()
	errc := make(chan error, 1)
	go func() { errc <- sess.send(sendCtx, frame) }()
	workerDone := requireReady(t, ctx, "the send waiting on the full buffer", closed(waiting), errc)
	cancelSend()
	if err := requireWorker(t, ctx, "after the send was canceled", workerDone); !errors.Is(err, context.Canceled) {
		t.Fatalf("send: want context.Canceled, got %v", err)
	}
	if sess.isDone() {
		t.Fatal("a send cancelled before its first fragment ended the session")
	}

	holdSendAt(sess, 1<<62)
	want := []byte("after the cancelled send")
	if err := s.WriteFileBytes(ctx, "/after", want, WriteOptions{}); err != nil {
		t.Fatalf("write on the same session: %v", err)
	}
	if got, _ := cp.agent.file("/after"); !bytes.Equal(got, want) {
		t.Fatalf("file %q", got)
	}
	if n := cp.openSessionCount(); n != 1 {
		t.Fatalf("%d sessions opened, want the original session only", n)
	}
}

// TestSendCancelledAfterFirstFragmentRetiresSession checks that a cancelled
// send that already wrote a fragment retires the session: the peer would read
// the next frame as the tail of the torn one. The next operation opens a new
// session on the peer-to-peer path and its frames decode.
func TestSendCancelledAfterFirstFragmentRetiresSession(t *testing.T) {
	t.Parallel()
	cp := newFakeCP(t)
	s := cp.handle(t, cp.client(t, TransportAuto))
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	sess, err := s.dp.route(ctx)
	if err != nil || sess == nil {
		t.Fatalf("route: %v, %v", sess, err)
	}
	waiting := holdSendAt(sess, 2)

	// Build the frame here: a worker goroutine must not call t.Fatal.
	frame := multiFragmentFrame(t, sess, 1)
	sendCtx, cancelSend := context.WithCancel(ctx)
	defer cancelSend()
	errc := make(chan error, 1)
	go func() { errc <- sess.send(sendCtx, frame) }()
	workerDone := requireReady(t, ctx, "the send waiting on the full buffer", closed(waiting), errc)
	cancelSend()
	if err := requireWorker(t, ctx, "after the send was canceled", workerDone); !errors.Is(err, context.Canceled) {
		t.Fatalf("send: want context.Canceled, got %v", err)
	}
	if !sess.isDone() {
		t.Fatal("a send cancelled after its first fragment left the session reusable")
	}
	var retired *errSessionRetired
	if !errors.As(sess.endErr, &retired) {
		t.Fatalf("session end error %v, want errSessionRetired", sess.endErr)
	}
	// A concurrent stream of the retired session handles the error like a
	// session end: the handle forgets the session and does not move to the
	// relay.
	if !s.dp.handleSessionError(sess, sess.endErr) {
		t.Fatal("handleSessionError did not treat the retirement as a session end")
	}

	want := bytes.Repeat([]byte("y"), 3*datapath.MaxDataChannelMessageSize)
	if err := s.WriteFileBytes(ctx, "/after", want, WriteOptions{}); err != nil {
		t.Fatalf("write on a new session: %v", err)
	}
	if got, _ := cp.agent.file("/after"); !bytes.Equal(got, want) {
		t.Fatalf("file has %d bytes, want %d", len(got), len(want))
	}
	if n := cp.openSessionCount(); n != 2 {
		t.Fatalf("%d sessions opened, want a second one", n)
	}
	if got := s.Transport(); got != ownsandv1.DataPathTransport_DATA_PATH_TRANSPORT_PEER_TO_PEER {
		t.Fatalf("transport %v, want peer-to-peer", got)
	}
}

// TestSendContextDoneWhileWaitingForSendTurnWritesNothing checks that a
// request that is canceled or past its deadline while it waits for the send
// turn writes no message when the send buffer has room, removes its stream and
// keeps the session usable.
func TestSendContextDoneWhileWaitingForSendTurnWritesNothing(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		want error
		// end makes the request context done after the request waits for the
		// send turn.
		end func(cancel context.CancelFunc, deadline *manualDeadlineCtx)
	}{
		{"canceled", context.Canceled, func(cancel context.CancelFunc, _ *manualDeadlineCtx) { cancel() }},
		{"deadline", context.DeadlineExceeded, func(_ context.CancelFunc, deadline *manualDeadlineCtx) { deadline.expire() }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cp := newFakeCP(t)
			s := cp.handle(t, cp.client(t, TransportPeerToPeer))
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			sess, err := s.dp.route(ctx)
			if err != nil || sess == nil {
				t.Fatalf("route: %v, %v", sess, err)
			}
			// Hold the send turn like a stalled sender, so the request queues.
			sess.sendTurn <- struct{}{}
			held := true
			releaseTurn := func() {
				if held {
					held = false
					<-sess.sendTurn
				}
			}
			defer releaseTurn()
			// Both contexts end only on the test's signal, after the request
			// registered its stream. A real timer could expire before the
			// registration is observed and remove the stream between polls.
			cancelCtx, cancelReq := context.WithCancel(ctx)
			defer cancelReq()
			deadlineCtx := newManualDeadlineCtx(ctx)
			defer deadlineCtx.cancel()
			reqCtx := context.Context(cancelCtx)
			if tc.want == context.DeadlineExceeded {
				reqCtx = deadlineCtx
			}
			// Build the request here: a worker goroutine must not call t.Fatal.
			req := &ownsandv1.WriteFileRequest{WriteId: mustID(t), Path: "/never", Data: []byte("x")}
			errc := make(chan error, 1)
			go func() {
				_, err := sess.openStream(reqCtx, req)
				errc <- err
			}()
			// Wait until the stream is registered, then make the context done
			// while the request still waits for the send turn.
			workerDone := requireReady(t, ctx, "the request registering its stream", func() bool { return streamCount(sess) == 1 }, errc)
			tc.end(cancelReq, deadlineCtx)
			// The request must return while the turn is still held: it
			// observes its own context and does not wait for the sender.
			if err := requireWorker(t, ctx, "while the send turn was held", workerDone); !errors.Is(err, tc.want) {
				t.Fatalf("openStream: want %v, got %v", tc.want, err)
			}
			releaseTurn()
			if sess.isDone() {
				t.Fatal("the session ended")
			}
			if n := streamCount(sess); n != 0 {
				t.Fatalf("%d streams left", n)
			}
			want := []byte("after")
			if err := s.WriteFileBytes(ctx, "/after", want, WriteOptions{}); err != nil {
				t.Fatalf("write on the same session: %v", err)
			}
			// The follow-up reply confirms that the agent decoded earlier writes
			// on this ordered channel, including any unfinished write.
			if paths := cp.peerWritePaths(); len(paths) != 1 || paths[0] != "/after" {
				t.Fatalf("agent received peer writes with paths %q, want only /after", paths)
			}
			if got, _ := cp.agent.file("/after"); !bytes.Equal(got, want) {
				t.Fatalf("file %q", got)
			}
			if n := cp.openSessionCount(); n != 1 {
				t.Fatalf("%d sessions opened, want 1", n)
			}
		})
	}
}

// doneObservedCtx calls observe when a caller asks for Done. The peer send
// does that only when it starts to wait, so a test learns that the send
// reached the wait for a held send turn.
type doneObservedCtx struct {
	context.Context
	observe func()
}

func (c doneObservedCtx) Done() <-chan struct{} {
	c.observe()
	return c.Context.Done()
}

func TestWriteAttemptDeadlineDuringPeerSend(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		fragment int64
	}{
		{name: "send turn"},
		{name: "before first fragment", fragment: 1},
		{name: "after first fragment", fragment: 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cp := newFakeCP(t)
			s := cp.handle(t, cp.client(t, TransportPeerToPeer))
			setupCtx, cancelSetup := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancelSetup()
			sess, err := s.dp.route(setupCtx)
			if err != nil || sess == nil {
				t.Fatalf("route: %v, %v", sess, err)
			}

			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			// The attempt deadline is a manual expiry: the test ends the
			// attempt after it observed the send at its gate, so neither a
			// slow start nor message preparation consumes the deadline.
			expiries := make(chan context.CancelCauseFunc, 1)
			waitingForTurn := make(chan struct{})
			signalWaitingForTurn := sync.OnceFunc(func() { close(waitingForTurn) })
			s.c.timing.attemptContext = func(parent context.Context) (context.Context, context.CancelFunc) {
				actx, cancelCause := context.WithCancelCause(parent)
				expiries <- cancelCause
				cancelAttempt := func() { cancelCause(context.Canceled) }
				if tc.fragment == 0 {
					return doneObservedCtx{Context: actx, observe: signalWaitingForTurn}, cancelAttempt
				}
				return actx, cancelAttempt
			}
			var waiting <-chan struct{}
			phase := "the send waiting on a full buffer"
			if tc.fragment == 0 {
				sess.sendTurn <- struct{}{}
				waiting, phase = waitingForTurn, "the send waiting for the send turn"
			} else {
				waiting = holdSendAt(sess, tc.fragment)
			}
			fw, err := s.OpenFileWrite(FileWriteParams{WriteID: mustID(t), Path: "/blocked"})
			if err != nil {
				t.Fatal(err)
			}
			req := &ownsandv1.WriteFileRequest{
				OrganizationId: s.org,
				SandboxId:      s.id,
				WriteId:        fw.op.id,
				Path:           fw.path,
				BindingSalt:    fw.salt,
				Data:           bytes.Repeat([]byte("x"), 2*datapath.MaxDataChannelMessageSize),
			}
			done := make(chan error, 1)
			go func() {
				_, err := fw.op.p2pAttempt(ctx, sess, req)
				done <- err
			}()
			workerDone := requireReady(t, setupCtx, phase, closed(waiting), done)
			// The attempt context exists: the worker passed it to the send.
			expireAttempt := <-expiries
			expireAttempt(errAttemptDeadline)
			err = requireWorker(t, setupCtx, "with the send still blocked", workerDone)
			if tc.fragment == 0 {
				sess.releaseSendTurn()
			}
			if !errors.Is(err, errAttemptDeadline) || ctx.Err() != nil {
				t.Fatalf("attempt: got %v with caller error %v, want errAttemptDeadline with a live caller", err, ctx.Err())
			}
			if kind, _ := classify(ctx, err); kind != failInterrupted {
				t.Fatalf("classification = %v, want failInterrupted", kind)
			}
			if n := streamCount(sess); n != 0 {
				t.Fatalf("%d streams left after the deadline", n)
			}

			wantSessions := 1
			if tc.fragment == 2 {
				var retired *errSessionRetired
				if !sess.isDone() || !errors.As(sess.endErr, &retired) {
					t.Fatal("the deadline did not retire the session with a partial frame")
				}
				wantSessions = 2
			} else {
				if sess.isDone() {
					t.Fatal("the deadline ended the session before any fragment was sent")
				}
				if tc.fragment > 0 {
					holdSendAt(sess, 1<<62)
				}
			}

			// The follow-up write uses the production attempt context again.
			s.c.timing.attemptContext = nil
			want := []byte("after the deadline")
			if err := s.WriteFileBytes(setupCtx, "/after", want, WriteOptions{}); err != nil {
				t.Fatalf("write after the deadline: %v", err)
			}
			if got, _ := cp.agent.file("/after"); !bytes.Equal(got, want) {
				t.Fatalf("file %q, want %q", got, want)
			}
			if writes := cp.agent.writeRequests(); len(writes) != 1 || writes[0].GetPath() != "/after" {
				t.Fatalf("agent saw %d writes, want only the follow-up write", len(writes))
			}
			if n := cp.openSessionCount(); n != wantSessions {
				t.Fatalf("%d sessions opened, want %d", n, wantSessions)
			}
		})
	}
}

func TestWriteAttemptDeadlineIncludesPeerReplyWait(t *testing.T) {
	t.Parallel()
	cp := newFakeCP(t)
	cp.agentGate = make(chan struct{})
	defer close(cp.agentGate)
	cp.agentHits = make(chan string, 1)
	s := cp.handle(t, cp.client(t, TransportPeerToPeer))
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	sess, err := s.dp.route(ctx)
	if err != nil || sess == nil {
		t.Fatalf("route: %v, %v", sess, err)
	}
	// The attempt deadline is a manual expiry: the test ends the attempt
	// after it observed both phases, so no timer races with the observation.
	recorder := &attemptRecorder{}
	s.c.timing.attemptContext = recorder.attemptContext
	sess.sendTurn <- struct{}{}
	release := sync.OnceFunc(sess.releaseSendTurn)
	defer release()

	op := &writeOp{s: s}
	req := &ownsandv1.WriteFileRequest{WriteId: mustID(t), Path: "/wait", Data: []byte("x")}
	done := make(chan error, 1)
	go func() {
		_, err := op.p2pAttempt(ctx, sess, req)
		done <- err
	}()
	workerDone := requireReady(t, ctx, "the write waiting for the send turn", func() bool { return streamCount(sess) == 1 }, done)
	release()
	select {
	case kind := <-cp.agentHits:
		if kind != "write" {
			t.Fatalf("agent received %q, want write", kind)
		}
	case err := <-workerDone:
		t.Fatalf("the attempt ended before the agent received the write: %v", err)
	case <-ctx.Done():
		t.Fatalf("the agent did not receive the write: %v", ctx.Err())
	}
	// Both phases are observed: the send was admitted and the reply is held.
	attempt, expireAttempt, err := recorder.single()
	if err != nil {
		t.Fatal(err)
	}
	if err := attempt.Err(); err != nil {
		t.Fatalf("the attempt context ended before the reply wait: %v", err)
	}
	select {
	case err := <-workerDone:
		t.Fatalf("the attempt returned %v while the reply was held", err)
	default:
	}
	expireAttempt(errAttemptDeadline)
	if err := requireWorker(t, ctx, "with the reply still held", workerDone); !errors.Is(err, errAttemptDeadline) {
		t.Fatalf("attempt: got %v, want errAttemptDeadline", err)
	}
}

// attemptRecorder is an attemptContext seam that records each context it
// creates and ends it only when the test expires it or the attempt cancels it.
type attemptRecorder struct {
	mu       sync.Mutex
	attempts []context.Context
	expire   context.CancelCauseFunc
}

func (r *attemptRecorder) attemptContext(parent context.Context) (context.Context, context.CancelFunc) {
	actx, cancel := context.WithCancelCause(parent)
	r.mu.Lock()
	defer r.mu.Unlock()
	r.attempts = append(r.attempts, actx)
	r.expire = cancel
	return actx, func() { cancel(context.Canceled) }
}

// single returns the recorded context and its expiry function. It returns an
// error that reports the count unless exactly one context was created, so a
// bypassed or repeated factory call fails the test instead of panicking.
func (r *attemptRecorder) single() (context.Context, context.CancelCauseFunc, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if n := len(r.attempts); n != 1 {
		return nil, nil, fmt.Errorf("%d attempt contexts for the send and the reply wait, want one shared by both", n)
	}
	return r.attempts[0], r.expire, nil
}

// TestWriteAttemptRecorderReportsContextCount checks that the recorder reports
// an omitted or repeated factory call, and returns the context of a single one.
func TestWriteAttemptRecorderReportsContextCount(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		calls int
		want  string
	}{
		{name: "factory omitted", calls: 0, want: "0 attempt contexts"},
		{name: "one call", calls: 1},
		{name: "repeated call", calls: 2, want: "2 attempt contexts"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			recorder := &attemptRecorder{}
			var created context.Context
			for range tc.calls {
				actx, cancel := recorder.attemptContext(t.Context())
				defer cancel()
				created = actx
			}
			attempt, expire, err := recorder.single()
			if tc.want != "" {
				if err == nil || !strings.Contains(err.Error(), tc.want) || attempt != nil || expire != nil {
					t.Fatalf("got %v, %v, want an error with %q and no context", attempt, err, tc.want)
				}
				return
			}
			if err != nil || attempt != created || expire == nil {
				t.Fatalf("got %v, %v, want the created context", attempt, err)
			}
			expire(errAttemptDeadline)
			if cause := context.Cause(attempt); !errors.Is(cause, errAttemptDeadline) {
				t.Fatalf("cause = %v, want errAttemptDeadline", cause)
			}
		})
	}
}

// TestWriteAttemptWorkerEarlyReturnIsReportedPromptly checks that the
// fixture waits fail at once, not at the outer timeout, when the worker
// returns before a phase is reached.
func TestWriteAttemptWorkerEarlyReturnIsReportedPromptly(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), time.Hour)
		defer cancel()
		done := make(chan error, 1)
		done <- errAttemptDeadline
		start := time.Now()
		if _, err := awaitReady(ctx, "the write waiting for the send turn", func() bool { return false }, done); err == nil || ctx.Err() != nil {
			t.Fatalf("awaitReady: got %v with context error %v, want a worker-exit error", err, ctx.Err())
		}
		done <- errAttemptDeadline
		if got, err := awaitWorker(ctx, "with the reply still held", done); err != nil || !errors.Is(got, errAttemptDeadline) {
			t.Fatalf("awaitWorker: got %v, %v", got, err)
		}
		if elapsed := time.Since(start); elapsed >= readyPoll {
			t.Fatalf("the early return took %s of fake time, want no wait", elapsed)
		}
	})
}

func TestWriteChunkCallerCancellationWhileWaitingToSend(t *testing.T) {
	t.Parallel()
	cp := newFakeCP(t)
	s := cp.handle(t, cp.client(t, TransportPeerToPeer))
	setupCtx, cancelSetup := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancelSetup()
	sess, err := s.dp.route(setupCtx)
	if err != nil || sess == nil {
		t.Fatalf("route: %v, %v", sess, err)
	}
	s.c.timing.writeAttemptDeadline = 10 * time.Second
	sess.sendTurn <- struct{}{}
	defer sess.releaseSendTurn()

	fw, err := s.OpenFileWrite(FileWriteParams{WriteID: mustID(t), Path: "/canceled"})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(setupCtx)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := fw.WriteChunk(ctx, 0, []byte("x"))
		done <- err
	}()
	workerDone := requireReady(t, setupCtx, "the chunk waiting for the send turn", func() bool { return streamCount(sess) == 1 }, done)
	cancel()
	if err := requireWorker(t, setupCtx, "after the caller canceled", workerDone); err != context.Canceled {
		t.Fatalf("WriteChunk: got %v, want context.Canceled", err)
	}
}

// TestAwaitReadyDiagnostics checks readiness precedence, worker result
// handoff, and the phase diagnostics when a fixture wait fails.
func TestAwaitReadyDiagnostics(t *testing.T) {
	t.Parallel()
	never := func() bool { return false }
	live, cancelLive := context.WithCancel(context.Background())
	defer cancelLive()
	ended, cancelEnded := context.WithCancel(context.Background())
	cancelEnded()

	t.Run("ready wins over an exited worker and an ended context", func(t *testing.T) {
		done := make(chan error, 1)
		done <- errors.New("worker failed")
		workerDone, err := awaitReady(ended, "phase-a", func() bool { return true }, done)
		if err != nil {
			t.Fatalf("ready phase: %v", err)
		}
		if workerDone != done {
			t.Fatal("readiness on the first check changed the worker completion channel")
		}
	})
	for _, tc := range []struct {
		name string
		want error
	}{
		{name: "worker error", want: errors.New("result")},
		{name: "nil worker result"},
	} {
		t.Run(tc.name+" arrives after a false readiness sample", func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(t.Context(), time.Second)
				defer cancel()
				waiting := make(chan struct{})
				done := make(chan error, 1)
				isReady := closed(waiting)
				workerDone, err := awaitReady(ctx, "phase", func() bool {
					sampled := isReady()
					if !sampled {
						close(waiting)
						done <- tc.want
					}
					return sampled
				}, done)
				if err != nil {
					t.Fatalf("ready phase: %v", err)
				}
				if got := requireWorker(t, ctx, "after readiness", workerDone); got != tc.want {
					t.Fatalf("worker result: got %v, want %v", got, tc.want)
				}
			})
		})
	}
	t.Run("context ends after a false readiness sample", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			waiting := make(chan struct{})
			done := make(chan error, 1)
			isReady := closed(waiting)
			workerDone, err := awaitReady(ctx, "phase", func() bool {
				sampled := isReady()
				if !sampled {
					close(waiting)
					cancel()
				}
				return sampled
			}, done)
			if err != nil {
				t.Fatalf("ready phase: %v", err)
			}
			if workerDone != done {
				t.Fatal("context completion changed the worker completion channel")
			}
		})
	})
	t.Run("worker exits before readiness", func(t *testing.T) {
		done := make(chan error, 1)
		done <- errors.New("boom")
		_, err := awaitReady(live, "phase-b", never, done)
		if err == nil || !strings.Contains(err.Error(), "worker exited before phase-b") || !strings.Contains(err.Error(), "boom") {
			t.Fatalf("got %v, want the early exit with the worker error", err)
		}
	})
	t.Run("readiness never arrives", func(t *testing.T) {
		_, err := awaitReady(ended, "phase-c", never, make(chan error))
		if err == nil || !strings.Contains(err.Error(), "phase-c never arrived") || !errors.Is(err, context.Canceled) {
			t.Fatalf("got %v, want the missing milestone", err)
		}
	})
	t.Run("worker does not finish", func(t *testing.T) {
		_, err := awaitWorker(ended, "phase-d", make(chan error))
		if err == nil || !strings.Contains(err.Error(), "did not finish phase-d") {
			t.Fatalf("got %v, want the unfinished worker", err)
		}
	})
	t.Run("worker finishes", func(t *testing.T) {
		done := make(chan error, 1)
		want := errors.New("result")
		done <- want
		got, err := awaitWorker(live, "phase-e", done)
		if err != nil || got != want {
			t.Fatalf("got %v, %v, want the worker result", got, err)
		}
	})
}

// TestManualDeadlineCtx checks that the context reports the deadline error
// only after expire, and that the first ending decides the error whatever
// ends the context later.
func TestManualDeadlineCtx(t *testing.T) {
	t.Parallel()
	errCustom := errors.New("custom cause")
	// Each case ends the context with first and then, when later is set,
	// acts on the ended context; Err must stay want. A parent that is
	// already past its deadline ends the context at creation.
	type action func(cancelParent context.CancelFunc, c *manualDeadlineCtx)
	expire := func(_ context.CancelFunc, c *manualDeadlineCtx) { c.expire() }
	cleanup := func(_ context.CancelFunc, c *manualDeadlineCtx) { c.cancel() }
	endParent := func(cancelParent context.CancelFunc, _ *manualDeadlineCtx) { cancelParent() }
	cancelableParent := func() (context.Context, context.CancelFunc) {
		return context.WithCancel(context.Background())
	}
	cases := []struct {
		name   string
		parent func() (context.Context, context.CancelFunc)
		first  action
		later  action
		want   error
	}{
		{"expire alone", cancelableParent, expire, nil, context.DeadlineExceeded},
		{"parent alone", cancelableParent, endParent, nil, context.Canceled},
		{"cleanup alone", cancelableParent, cleanup, nil, context.Canceled},
		{"parent then expire", cancelableParent, endParent, expire, context.Canceled},
		{"cleanup then expire", cancelableParent, cleanup, expire, context.Canceled},
		{"expire then parent", cancelableParent, expire, endParent, context.DeadlineExceeded},
		{"expire then cleanup", cancelableParent, expire, cleanup, context.DeadlineExceeded},
		{"expire twice", cancelableParent, expire, expire, context.DeadlineExceeded},
		{"parent deadline then expire", func() (context.Context, context.CancelFunc) {
			return context.WithDeadline(context.Background(), time.Now().Add(-time.Hour))
		}, nil, expire, context.DeadlineExceeded},
		{"parent custom cause then expire", func() (context.Context, context.CancelFunc) {
			parent, cancel := context.WithCancelCause(context.Background())
			return parent, func() { cancel(errCustom) }
		}, endParent, expire, context.Canceled},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			parent, cancelParent := tc.parent()
			defer cancelParent()
			c := newManualDeadlineCtx(parent)
			defer c.cancel()
			if tc.first != nil {
				if err := c.Err(); err != nil {
					t.Fatalf("before the first ending: %v", err)
				}
				tc.first(cancelParent, c)
			}
			<-c.Done()
			if err := c.Err(); !errors.Is(err, tc.want) {
				t.Fatalf("after the first ending: %v, want %v", err, tc.want)
			}
			if tc.later != nil {
				tc.later(cancelParent, c)
				if err := c.Err(); !errors.Is(err, tc.want) {
					t.Fatalf("after the later action: %v, want %v", err, tc.want)
				}
			}
		})
	}
}

// TestSendQueuedBehindHeldTurnCancelsIndependently checks that, with the send
// turn held, a canceled request returns at once and sends nothing, while an
// older request that stays queued still sends its frame after the turn is
// released, and that a canceled request does not change the session.
func TestSendQueuedBehindHeldTurnCancelsIndependently(t *testing.T) {
	t.Parallel()
	cp := newFakeCP(t)
	s := cp.handle(t, cp.client(t, TransportPeerToPeer))
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	sess, err := s.dp.route(ctx)
	if err != nil || sess == nil {
		t.Fatalf("route: %v, %v", sess, err)
	}
	sess.sendTurn <- struct{}{}
	held := true
	releaseTurn := func() {
		if held {
			held = false
			<-sess.sendTurn
		}
	}
	defer releaseTurn()

	write := func(path string) *ownsandv1.WriteFileRequest {
		return &ownsandv1.WriteFileRequest{
			WriteId: mustID(t), Path: path, Data: []byte("x"),
			Finish: &ownsandv1.WriteFileFinish{SizeBytes: 1, Mode: 0o644},
		}
	}
	streamCount := func() int {
		sess.mu.Lock()
		defer sess.mu.Unlock()
		return len(sess.streams)
	}
	waitStreams := func(n int) {
		for deadline := time.Now().Add(15 * time.Second); streamCount() != n; time.Sleep(time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("%d streams registered, want %d", streamCount(), n)
			}
		}
	}

	keepCtx, keepCancel := context.WithCancel(ctx)
	defer keepCancel()
	keepErr := make(chan error, 1)
	var kept *p2pStream
	go func() {
		st, err := sess.openStream(keepCtx, write("/kept"))
		kept = st
		keepErr <- err
	}()
	waitStreams(1)
	dropCtx, dropCancel := context.WithCancel(ctx)
	dropErr := make(chan error, 1)
	go func() {
		_, err := sess.openStream(dropCtx, write("/dropped"))
		dropErr <- err
	}()
	waitStreams(2)

	dropCancel()
	select {
	case err := <-dropErr:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("canceled request: want context.Canceled, got %v", err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("the canceled request did not return while the send turn was held")
	}
	waitStreams(1)
	select {
	case err := <-keepErr:
		t.Fatalf("the queued request returned while the turn was held: %v", err)
	default:
	}

	releaseTurn()
	select {
	case err := <-keepErr:
		if err != nil {
			t.Fatalf("queued request: %v", err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("the queued request did not send after the turn was released")
	}
	defer kept.close()
	for deadline := time.Now().Add(15 * time.Second); ; time.Sleep(time.Millisecond) {
		if _, ok := cp.agent.file("/kept"); ok {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the agent did not receive the queued request")
		}
	}
	if _, ok := cp.agent.file("/dropped"); ok {
		t.Fatal("the agent received the canceled request")
	}
	if sess.isDone() {
		t.Fatal("the session ended")
	}
	if err := s.WriteFileBytes(ctx, "/after", []byte("after"), WriteOptions{}); err != nil {
		t.Fatalf("write on the same session: %v", err)
	}
	if n := cp.openSessionCount(); n != 1 {
		t.Fatalf("%d sessions opened, want 1", n)
	}
}

// TestSendWaitingForSendTurnObservesSessionEnd checks that a request that waits
// for the send turn returns the session's end error when the session ends.
func TestSendWaitingForSendTurnObservesSessionEnd(t *testing.T) {
	t.Parallel()
	cp := newFakeCP(t)
	s := cp.handle(t, cp.client(t, TransportPeerToPeer))
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	sess, err := s.dp.route(ctx)
	if err != nil || sess == nil {
		t.Fatalf("route: %v, %v", sess, err)
	}
	sess.sendTurn <- struct{}{}
	defer func() { <-sess.sendTurn }()
	errc := make(chan error, 1)
	go func() {
		_, err := sess.openStream(ctx, &ownsandv1.WriteFileRequest{WriteId: mustID(t), Path: "/never", Data: []byte("x")})
		errc <- err
	}()
	for deadline := time.Now().Add(15 * time.Second); ; time.Sleep(time.Millisecond) {
		sess.mu.Lock()
		n := len(sess.streams)
		sess.mu.Unlock()
		if n == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the request did not register its stream")
		}
	}
	sess.close()
	select {
	case err := <-errc:
		var closed *errSessionClosedByCaller
		if !errors.As(err, &closed) {
			t.Fatalf("want the session end error, got %v", err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("the request did not return when the session ended")
	}
}

// newDispatchSession returns a session with open streams 1 and 2 for tests
// that call dispatch directly.
func newDispatchSession(t *testing.T) (*p2pSession, *p2pStream, *p2pStream) {
	pc, err := webrtc.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pc.Close() })
	s := &p2pSession{
		pc:           pc,
		streams:      map[uint64]*p2pStream{},
		done:         make(chan struct{}),
		queueTimeout: time.Second,
	}
	mk := func(id uint64) *p2pStream {
		st := &p2pStream{s: s, id: id, ch: make(chan *ownsandv1.DataFrame, 4), closed: make(chan struct{}), failed: make(chan struct{})}
		s.streams[id] = st
		return st
	}
	return s, mk(1), mk(2)
}

func TestDispatchInvalidSessionEndDoesNotEndSession(t *testing.T) {
	t.Parallel()
	s, st1, st2 := newDispatchSession(t)

	// A session-end kind without its payload fails only its open stream.
	s.dispatch(&ownsandv1.DataFrame{StreamId: 1, Kind: ownsandv1.DataFrameKind_DATA_FRAME_KIND_SESSION_END})
	select {
	case <-st1.failed:
		var inv *errInvalidFrame
		if !errors.As(st1.failErr, &inv) {
			t.Fatalf("stream 1 error = %v, want errInvalidFrame", st1.failErr)
		}
	default:
		t.Fatal("stream 1 was not failed")
	}
	if s.isDone() {
		t.Fatal("an invalid session-end frame ended the session")
	}

	// A session-end kind on stream 0 and on an unopened stream is ignored.
	s.dispatch(&ownsandv1.DataFrame{Kind: ownsandv1.DataFrameKind_DATA_FRAME_KIND_SESSION_END})
	s.dispatch(&ownsandv1.DataFrame{StreamId: 9, Kind: ownsandv1.DataFrameKind_DATA_FRAME_KIND_SESSION_END})
	if s.isDone() {
		t.Fatal("an ignored invalid session-end frame ended the session")
	}

	// Another stream keeps receiving frames.
	f := datapath.MustNewFrame(2, "", &ownsandv1.ErrorDetail{Message: "x"})
	s.dispatch(f)
	select {
	case got := <-st2.ch:
		if got != f {
			t.Fatal("stream 2 received another frame")
		}
	default:
		t.Fatal("stream 2 did not receive its frame")
	}
}

func TestDispatchValidSessionEndEndsSession(t *testing.T) {
	t.Parallel()
	s, _, _ := newDispatchSession(t)
	s.dispatch(datapath.MustNewFrame(1, "", &ownsandv1.SessionEnd{Reason: ownsandv1.SessionEndReason_SESSION_END_REASON_EXPIRED}))
	if !s.isDone() {
		t.Fatal("a valid session-end frame did not end the session")
	}
	var ended *errSessionEnded
	if !errors.As(s.endErr, &ended) || ended.reason != ownsandv1.SessionEndReason_SESSION_END_REASON_EXPIRED {
		t.Fatalf("end error = %v, want errSessionEnded with the reason", s.endErr)
	}
}
